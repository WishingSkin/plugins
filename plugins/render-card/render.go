package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/WishingSkin/plugins/shared/hostclient"
	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

var charNamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)

type renderConfig struct {
	CacheMaxAge       int
	DefaultTheme      string
	ShowVerifiedBadge bool
}

func handleRequest(ctx context.Context, req sdk.RuntimeRequest) (any, error) {
	if req.Kind != "route" {
		return errResp(400, "unsupported request"), nil
	}
	cfg := parseRenderConfig(req.Settings)
	switch {
	case req.Method == http.MethodGet && req.Path == "/avatar":
		return routeAvatar(ctx, cfg, req), nil
	case req.Method == http.MethodGet && req.Path == "/body":
		return routeBody(ctx, cfg, req), nil
	case req.Method == http.MethodGet && req.Path == "/card":
		return routeCard(ctx, cfg, req), nil
	case req.Method == http.MethodGet && req.Path == "/info":
		return routeInfo(ctx, cfg), nil
	case req.Method == http.MethodPost && req.Path == "/poster":
		return routePoster(ctx, req), nil
	default:
		return errResp(404, "not found"), nil
	}
}

func parseRenderConfig(settings map[string]any) renderConfig {
	cfg := renderConfig{
		CacheMaxAge:       300,
		DefaultTheme:      "light",
		ShowVerifiedBadge: true,
	}
	if settings == nil {
		return cfg
	}
	if v, ok := settings["cache_max_age"].(float64); ok && v >= 0 && v <= 86400 {
		cfg.CacheMaxAge = int(v)
	}
	if v, ok := settings["default_theme"].(string); ok {
		if t := normalizeTheme(v); t != "" {
			cfg.DefaultTheme = t
		}
	}
	if v, ok := settings["show_verified_badge"].(bool); ok {
		cfg.ShowVerifiedBadge = v
	}
	return cfg
}

func normalizeTheme(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "light", "dark", "emerald":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func loadCharacterAndSkin(ctx context.Context, queryRaw string) (hostclient.CharacterInfo, *image.NRGBA, url.Values, *sdk.RuntimeResponse) {
	q, _ := url.ParseQuery(queryRaw)
	name := strings.TrimSpace(q.Get("name"))
	if !charNamePattern.MatchString(name) {
		r := errResp(400, "invalid character name")
		return hostclient.CharacterInfo{}, nil, q, &r
	}
	hc, err := hostclient.FromEnv()
	if err != nil {
		r := errResp(503, "host api unavailable")
		return hostclient.CharacterInfo{}, nil, q, &r
	}
	ch, err := hc.CharacterByName(ctx, name)
	if err != nil {
		var apiErr *hostclient.APIError
		if errors.As(err, &apiErr) {
			r := errResp(apiErr.Status, apiErr.Message)
			return hostclient.CharacterInfo{}, nil, q, &r
		}
		r := errResp(503, "unable to fetch character")
		return hostclient.CharacterInfo{}, nil, q, &r
	}
	var skin *image.NRGBA
	if ch.SkinHash != "" {
		if rawPNG, err := hc.TextureBytes(ctx, ch.SkinHash, 0); err == nil {
			if decoded, err := skinpng.DecodePNG(rawPNG); err == nil {
				skin = decoded
			}
		}
	}
	if skin == nil {
		skin = defaultMannequinSkin(ch.Model == "slim")
	}
	return ch, skin, q, nil
}

func defaultMannequinSkin(slim bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	skinTone := color.NRGBA{230, 188, 156, 255}
	hair := color.NRGBA{72, 54, 44, 255}
	shirt := color.NRGBA{56, 152, 188, 255}
	pants := color.NRGBA{68, 76, 132, 255}
	eye := color.NRGBA{48, 86, 148, 255}
	fill := func(x, y, w, h int, c color.NRGBA) {
		for py := range h {
			for px := range w {
				img.SetNRGBA(x+px, y+py, c)
			}
		}
	}
	fill(8, 0, 24, 8, hair)
	fill(0, 8, 32, 8, skinTone)
	fill(8, 8, 8, 2, hair)
	img.SetNRGBA(10, 12, eye)
	img.SetNRGBA(13, 12, eye)
	fill(16, 16, 24, 16, shirt)
	fill(0, 16, 16, 16, pants)
	fill(16, 48, 16, 16, pants)
	armW := 4
	if slim {
		armW = 3
	}
	fill(44, 20, armW, 4, shirt)
	fill(44, 24, armW, 8, skinTone)
	fill(36, 52, armW, 4, shirt)
	fill(36, 56, armW, 8, skinTone)
	return img
}

func makeETag(payload []byte) string {
	sum := sha256.Sum256(payload)
	return `"rc-` + hex.EncodeToString(sum[:8]) + `"`
}

func routeAvatar(ctx context.Context, cfg renderConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	_, skin, q, errR := loadCharacterAndSkin(ctx, req.Query)
	if errR != nil {
		return *errR
	}
	size := 128
	if parsed, err := strconv.Atoi(q.Get("size")); err == nil && parsed > 0 {
		size = min(512, max(16, parsed))
	}
	withHat := q.Get("hat") != "0"
	avatar := skinpng.RenderHead(skin, size, withHat)
	raw, err := skinpng.EncodePNG(avatar)
	if err != nil {
		return errResp(500, "encode failed")
	}
	return sdk.RuntimeResponse{
		Status:       200,
		ContentType:  "image/png",
		BodyBase64:   base64.StdEncoding.EncodeToString(raw),
		CacheControl: fmt.Sprintf("public, max-age=%d", cfg.CacheMaxAge),
		ETag:         makeETag(raw),
	}
}

func routeBody(ctx context.Context, cfg renderConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	ch, skin, q, errR := loadCharacterAndSkin(ctx, req.Query)
	if errR != nil {
		return *errR
	}
	scale := 6
	if parsed, err := strconv.Atoi(q.Get("scale")); err == nil && parsed > 0 {
		scale = min(16, max(2, parsed))
	}
	withOuter := q.Get("outer") != "0"
	slim := ch.Model == "slim"
	var bodyImg *image.NRGBA
	if strings.EqualFold(q.Get("side"), "back") {
		bodyImg = skinpng.RenderBodyBack(skin, scale, slim, withOuter)
	} else {
		bodyImg = skinpng.RenderBodyFront(skin, scale, slim, withOuter)
	}
	raw, err := skinpng.EncodePNG(bodyImg)
	if err != nil {
		return errResp(500, "encode failed")
	}
	return sdk.RuntimeResponse{
		Status:       200,
		ContentType:  "image/png",
		BodyBase64:   base64.StdEncoding.EncodeToString(raw),
		CacheControl: fmt.Sprintf("public, max-age=%d", cfg.CacheMaxAge),
		ETag:         makeETag(raw),
	}
}

func routeCard(ctx context.Context, cfg renderConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	ch, skin, q, errR := loadCharacterAndSkin(ctx, req.Query)
	if errR != nil {
		return *errR
	}
	theme := normalizeTheme(q.Get("theme"))
	if theme == "" {
		theme = cfg.DefaultTheme
	}
	siteName := "WishingSkin"
	if hc, err := hostclient.FromEnv(); err == nil {
		if info, err := hc.Site(ctx); err == nil && strings.TrimSpace(info.Name) != "" {
			siteName = info.Name
		}
	}

	head8 := skinpng.RenderHead(skin, 8, true)
	var avatarBuf strings.Builder
	avatarBuf.WriteString(`<g shape-rendering="crispEdges">`)
	for py := range 8 {
		for px := range 8 {
			c := head8.NRGBAAt(px, py)
			if c.A == 0 {
				continue
			}
			if c.A == 255 {
				fmt.Fprintf(&avatarBuf, `<rect x="%d" y="%d" width="9" height="9" fill="#%02x%02x%02x"/>`, 30+px*9, 34+py*9, c.R, c.G, c.B)
			} else {
				fmt.Fprintf(&avatarBuf, `<rect x="%d" y="%d" width="9" height="9" fill="#%02x%02x%02x" fill-opacity="%.3f"/>`, 30+px*9, 34+py*9, c.R, c.G, c.B, float64(c.A)/255.0)
			}
		}
	}
	avatarBuf.WriteString(`</g>`)

	bg, border, fg, muted, pillBg, pillFg := cardPalette(theme)
	modelLabel := "Classic (Steve)"
	if ch.Model == "slim" {
		modelLabel = "Slim (Alex)"
	}

	verifiedBadge := ""
	if cfg.ShowVerifiedBadge && ch.VerifiedMinecraft {
		verifiedBadge = fmt.Sprintf(`<rect x="310" y="24" width="110" height="24" rx="12" fill="%s"/><text x="365" y="40" text-anchor="middle" font-family="system-ui,-apple-system,sans-serif" font-size="11" font-weight="600" fill="%s">正版 Minecraft</text>`, pillBg, pillFg)
	}

	cleanUUID := strings.ReplaceAll(strings.TrimSpace(ch.UUID), "-", "")
	shortUUID := ch.UUID
	if len(cleanUUID) > 16 {
		shortUUID = cleanUUID[:8] + "-" + cleanUUID[8:12] + "-" + cleanUUID[12:16] + "..."
	}

	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="440" height="140" viewBox="0 0 440 140" role="img" aria-label="%s">
<rect x="0.5" y="0.5" width="439" height="139" rx="14" fill="%s" stroke="%s"/>
<rect x="20" y="24" width="92" height="92" rx="12" fill="%s" stroke="%s"/>
%s
<text x="128" y="46" font-family="system-ui,-apple-system,sans-serif" font-size="20" font-weight="700" fill="%s">%s</text>
%s
<text x="128" y="72" font-family="system-ui,-apple-system,sans-serif" font-size="12" fill="%s">模型: %s  站点: %s</text>
<text x="128" y="96" font-family="ui-monospace,SFMono-Regular,Consolas,monospace" font-size="11" fill="%s">UUID: %s</text>
<text x="128" y="116" font-family="system-ui,-apple-system,sans-serif" font-size="11" fill="%s">Powered by WishingSkin</text>
</svg>`,
		html.EscapeString(ch.Name),
		bg, border,
		pillBg, border, avatarBuf.String(),
		fg, html.EscapeString(ch.Name),
		verifiedBadge,
		muted, html.EscapeString(modelLabel), html.EscapeString(siteName),
		muted, html.EscapeString(shortUUID),
		muted,
	)

	svgBytes := []byte(svg)
	return sdk.RuntimeResponse{
		Status:       200,
		ContentType:  "image/svg+xml",
		BodyBase64:   base64.StdEncoding.EncodeToString(svgBytes),
		CacheControl: fmt.Sprintf("public, max-age=%d", cfg.CacheMaxAge),
		ETag:         makeETag(svgBytes),
	}
}

func cardPalette(theme string) (bg, border, fg, muted, pillBg, pillFg string) {
	switch theme {
	case "dark":
		return "#18181b", "#2e2e34", "#f4f4f5", "#a1a1aa", "#27272a", "#4ade80"
	case "emerald":
		return "#0d1f17", "#1c3d2d", "#ecfdf5", "#a7f3d0", "#14532d", "#86efac"
	default:
		return "#ffffff", "#e4e4e7", "#18181b", "#52525b", "#eff6ff", "#1d4ed8"
	}
}

func routeInfo(ctx context.Context, cfg renderConfig) sdk.RuntimeResponse {
	var publicURL, siteName string
	if hc, err := hostclient.FromEnv(); err == nil {
		if info, err := hc.Site(ctx); err == nil {
			publicURL = strings.TrimRight(info.PublicURL, "/")
			siteName = info.Name
		}
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"publicUrl":         publicURL,
			"siteName":          siteName,
			"defaultTheme":      cfg.DefaultTheme,
			"showVerifiedBadge": cfg.ShowVerifiedBadge,
		}),
	}
}

func errResp(status int, msg string) sdk.RuntimeResponse {
	return sdk.RuntimeResponse{Status: status, Body: mustJSON(map[string]string{"error": msg})}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return json.RawMessage(b)
}

type posterRequest struct {
	SkinPngBase64 string `json:"skinPngBase64"`
	CapePngBase64 string `json:"capePngBase64"`
	CharacterName string `json:"characterName"`
	Model         string `json:"model"`
	View          string `json:"view"`
	Scale         int    `json:"scale"`
	Title         string `json:"title"`
	ShowTitle     bool   `json:"showTitle"`
	WithOuter     *bool  `json:"withOuter"`
}

func decodeBase64PNG(raw string) (*image.NRGBA, error) {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.Index(trimmed, "base64,"); idx >= 0 && strings.HasPrefix(strings.ToLower(trimmed[:idx]), "data:") {
		trimmed = trimmed[idx+7:]
	}
	if trimmed == "" {
		return nil, errors.New("empty png payload")
	}
	if len(trimmed) > 3*1024*1024 {
		return nil, errors.New("png payload exceeds limit")
	}
	b, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, errors.New("invalid base64 png")
	}
	return skinpng.DecodePNG(b)
}

func validateCapeImageDimensions(w, h int) error {
	if w < 64 || w > 1024 || (w&(w-1)) != 0 || h != w/2 {
		return errors.New("披风尺寸须为 64 到 1024 之间 2 的幂宽度且比例为 2:1")
	}
	return nil
}

func routePoster(ctx context.Context, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	var in posterRequest
	if len(req.Body) == 0 || json.Unmarshal(req.Body, &in) != nil {
		return errResp(400, "请求 JSON 无效")
	}

	view := strings.ToLower(strings.TrimSpace(in.View))
	switch view {
	case "", "both":
		view = "both"
	case "front", "back":
	default:
		return errResp(400, "view 仅支持 front、back 或 both")
	}

	scale := in.Scale
	if scale == 0 {
		scale = 12
	}
	scale = min(24, max(6, scale))

	withOuter := true
	if in.WithOuter != nil {
		withOuter = *in.WithOuter
	}

	model := strings.ToLower(strings.TrimSpace(in.Model))
	if model != "" && model != "default" && model != "slim" {
		return errResp(400, "model 仅支持 default 或 slim")
	}

	var skin *image.NRGBA
	var cape *image.NRGBA
	var title string

	if strings.TrimSpace(in.SkinPngBase64) != "" {
		decoded, err := decodeBase64PNG(in.SkinPngBase64)
		if err != nil {
			return errResp(400, "皮肤 PNG 解析失败: "+err.Error())
		}
		if err := skinpng.ValidateSkinDimensions(decoded.Bounds().Dx(), decoded.Bounds().Dy()); err != nil {
			return errResp(400, err.Error())
		}
		skin = decoded
	}

	if strings.TrimSpace(in.CapePngBase64) != "" {
		decoded, err := decodeBase64PNG(in.CapePngBase64)
		if err != nil {
			return errResp(400, "披风 PNG 解析失败: "+err.Error())
		}
		if err := validateCapeImageDimensions(decoded.Bounds().Dx(), decoded.Bounds().Dy()); err != nil {
			return errResp(400, err.Error())
		}
		cape = decoded
	}

	if charName := strings.TrimSpace(in.CharacterName); charName != "" && (skin == nil || cape == nil) {
		if !charNamePattern.MatchString(charName) {
			return errResp(400, "invalid character name")
		}
		hc, err := hostclient.FromEnv()
		if err != nil {
			return errResp(503, "host api unavailable")
		}
		ch, err := hc.CharacterByName(ctx, charName)
		if err != nil {
			var apiErr *hostclient.APIError
			if errors.As(err, &apiErr) {
				return errResp(apiErr.Status, apiErr.Message)
			}
			return errResp(503, "unable to fetch character")
		}
		if model == "" && ch.Model == "slim" {
			model = "slim"
		}
		if title == "" {
			title = ch.Name
		}
		if skin == nil && ch.SkinHash != "" {
			if rawPNG, err := hc.TextureBytes(ctx, ch.SkinHash, 0); err == nil {
				if decoded, err := skinpng.DecodePNG(rawPNG); err == nil {
					skin = decoded
				}
			}
		}
		if cape == nil && ch.CapeHash != "" {
			if rawPNG, err := hc.TextureBytes(ctx, ch.CapeHash, 0); err == nil {
				if decoded, err := skinpng.DecodePNG(rawPNG); err == nil {
					if validateCapeImageDimensions(decoded.Bounds().Dx(), decoded.Bounds().Dy()) == nil {
						cape = decoded
					}
				}
			}
		}
	}

	if skin == nil && cape == nil {
		return errResp(400, "请提供角色名或材质 PNG 数据")
	}

	slim := model == "slim"
	if skin == nil {
		skin = defaultMannequinSkin(slim)
	}
	if strings.TrimSpace(in.Title) != "" {
		title = strings.TrimSpace(in.Title)
	}

	poster := composeCharacterPoster(skin, cape, slim, withOuter, view, scale, title, in.ShowTitle)
	raw, err := skinpng.EncodePNG(poster)
	if err != nil {
		return errResp(500, "海报编码失败")
	}
	return sdk.RuntimeResponse{
		Status:       200,
		ContentType:  "image/png",
		BodyBase64:   base64.StdEncoding.EncodeToString(raw),
		CacheControl: "no-store",
		ETag:         makeETag(raw),
	}
}

func composeCharacterPoster(skin, cape *image.NRGBA, slim, withOuter bool, view string, scale int, title string, showTitle bool) *image.NRGBA {
	bodyW := 16 * scale
	bodyH := 32 * scale
	pad := scale * 2
	gap := scale * 3

	badgeText := ""
	if showTitle {
		badgeText = sanitizePosterASCII(title)
	}
	badgeScale := max(1, scale/4)
	badgeH := 0
	badgeW := 0
	if badgeText != "" {
		glyphCols := len(badgeText)*6 - 1
		badgeW = glyphCols*badgeScale + scale*3
		badgeH = 7*badgeScale + scale*2
	}

	contentW := bodyW
	if view == "both" {
		contentW = bodyW*2 + gap
	}
	canvasW := pad*2 + max(contentW, badgeW)
	extraBottom := 0
	if badgeH > 0 {
		extraBottom = scale + badgeH
	}
	canvasH := pad*2 + bodyH + extraBottom
	canvas := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))

	renderPanel := func(back bool) *image.NRGBA {
		panel := image.NewNRGBA(image.Rect(0, 0, bodyW, bodyH))
		if back {
			body := skinpng.RenderBodyBack(skin, scale, slim, withOuter)
			blitImageOver(panel, body, 0, 0)
			if cape != nil {
				cs := max(1, cape.Bounds().Dx()/64)
				blitSubScaledOver(panel, cape, 3*scale, 8*scale, 10*scale, 16*scale, 1*cs, 1*cs, 10*cs, 16*cs)
			}
			return panel
		}
		if cape != nil {
			cs := max(1, cape.Bounds().Dx()/64)
			blitSubScaledOver(panel, cape, 3*scale, 8*scale, 10*scale, 16*scale, 1*cs, 1*cs, 10*cs, 16*cs)
		}
		body := skinpng.RenderBodyFront(skin, scale, slim, withOuter)
		blitImageOver(panel, body, 0, 0)
		return panel
	}

	startX := (canvasW - contentW) / 2
	switch view {
	case "front":
		blitImageOver(canvas, renderPanel(false), startX, pad)
	case "back":
		blitImageOver(canvas, renderPanel(true), startX, pad)
	default:
		blitImageOver(canvas, renderPanel(false), startX, pad)
		blitImageOver(canvas, renderPanel(true), startX+bodyW+gap, pad)
	}

	if badgeText != "" && badgeH > 0 {
		bx := (canvasW - badgeW) / 2
		by := pad + bodyH + scale
		drawPosterBadge(canvas, bx, by, badgeW, badgeH, badgeScale, badgeText)
	}
	return canvas
}

func blitImageOver(dst, src *image.NRGBA, dx, dy int) {
	b := src.Bounds()
	for py := range b.Dy() {
		for px := range b.Dx() {
			c := src.NRGBAAt(b.Min.X+px, b.Min.Y+py)
			if c.A != 0 {
				blendPixelOver(dst, dx+px, dy+py, c)
			}
		}
	}
}

func blitSubScaledOver(dst, src *image.NRGBA, dx, dy, dw, dh, sx, sy, sw, sh int) {
	if dw <= 0 || dh <= 0 || sw <= 0 || sh <= 0 {
		return
	}
	for py := range dh {
		uy := sy + (py*sh)/dh
		for px := range dw {
			ux := sx + (px*sw)/dw
			c := src.NRGBAAt(ux, uy)
			if c.A != 0 {
				blendPixelOver(dst, dx+px, dy+py, c)
			}
		}
	}
}

func blendPixelOver(dst *image.NRGBA, x, y int, sc color.NRGBA) {
	if !image.Pt(x, y).In(dst.Bounds()) || sc.A == 0 {
		return
	}
	dc := dst.NRGBAAt(x, y)
	if sc.A == 255 || dc.A == 0 {
		dst.SetNRGBA(x, y, sc)
		return
	}
	sa := uint32(sc.A)
	da := uint32(dc.A)
	outANum := sa*255 + da*(255-sa)
	outA := uint8((outANum + 127) / 255)
	if outA == 0 {
		dst.SetNRGBA(x, y, color.NRGBA{})
		return
	}
	r := (uint32(sc.R)*sa*255 + uint32(dc.R)*da*(255-sa) + outANum/2) / outANum
	g := (uint32(sc.G)*sa*255 + uint32(dc.G)*da*(255-sa) + outANum/2) / outANum
	b := (uint32(sc.B)*sa*255 + uint32(dc.B)*da*(255-sa) + outANum/2) / outANum
	dst.SetNRGBA(x, y, color.NRGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: outA})
}

var posterFont5x7 = map[rune][7]uint8{
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x12, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
}

func sanitizePosterASCII(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if _, ok := posterFont5x7[r]; ok {
			b.WriteRune(r)
			if b.Len() >= 20 {
				break
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func drawPosterBadge(dst *image.NRGBA, x, y, w, h, scale int, text string) {
	bg := color.NRGBA{R: 15, G: 23, B: 42, A: 215}
	fg := color.NRGBA{R: 248, G: 250, B: 252, A: 255}
	for py := range h {
		for px := range w {
			if (px == 0 || px == w-1) && (py == 0 || py == h-1) {
				continue
			}
			blendPixelOver(dst, x+px, y+py, bg)
		}
	}
	textW := (len(text)*6 - 1) * scale
	startX := x + (w-textW)/2
	startY := y + (h-7*scale)/2
	for idx, r := range text {
		glyph := posterFont5x7[r]
		gx := startX + idx*6*scale
		for row := range 7 {
			bits := glyph[row]
			for col := range 5 {
				if (bits>>(4-col))&1 == 0 {
					continue
				}
				for sy := range scale {
					for sx := range scale {
						blendPixelOver(dst, gx+col*scale+sx, startY+row*scale+sy, fg)
					}
				}
			}
		}
	}
}
