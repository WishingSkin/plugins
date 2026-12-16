package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"math"
	"strings"

	"github.com/WishingSkin/plugins/shared/skinpng"
)

const (
	assetKindSkin = "skin"
	assetKindCape = "cape"
)

func parseCapeResolution(raw string) (int, int, string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "128x64":
		return 128, 64, "128x64"
	case "256x128":
		return 256, 128, "256x128"
	default:
		return 64, 32, "64x32"
	}
}

func validateCapeDimensions(w, h int) error {
	if w != 64 && w != 128 && w != 256 {
		return errors.New("披风宽度仅支持 64、128 或 256 像素")
	}
	if h*2 != w {
		return errors.New("披风尺寸必须为 2:1（如 64×32、128×64、256×128）")
	}
	return nil
}

// BuildLocalDemoCape synthesizes a deterministic Minecraft cape + elytra 2:1 sheet from text keywords.
func BuildLocalDemoCape(prompt, style string, dstW, dstH int) (*image.NRGBA, string) {
	w, h, _ := dstW, dstH, ""
	if validateCapeDimensions(w, h) != nil {
		w, h = 64, 32
	}
	s := max(1, w/64)
	frontW, frontH := 10*s, 16*s

	hv := fnv.New32a()
	_, _ = hv.Write([]byte(strings.ToLower(prompt + "|" + style)))
	seed := hv.Sum32()

	low := strings.ToLower(prompt + " " + style)
	type capePal struct {
		top, bottom, border, emblem, accent color.NRGBA
	}
	pal := capePal{
		top:    color.NRGBA{37, 99, 235, 255},
		bottom: color.NRGBA{30, 41, 59, 255},
		border: color.NRGBA{250, 204, 21, 255},
		emblem: color.NRGBA{248, 250, 252, 255},
		accent: color.NRGBA{56, 189, 248, 255},
	}
	switch {
	case containsAny(low, "红", "flame", "fire", "crimson", "暗红", "龙"):
		pal = capePal{
			top:    color.NRGBA{185, 28, 28, 255},
			bottom: color.NRGBA{69, 10, 10, 255},
			border: color.NRGBA{251, 191, 36, 255},
			emblem: color.NRGBA{254, 243, 199, 255},
			accent: color.NRGBA{249, 115, 22, 255},
		}
	case containsAny(low, "绿", "森", "emerald", "forest", "自然"):
		pal = capePal{
			top:    color.NRGBA{21, 128, 61, 255},
			bottom: color.NRGBA{6, 78, 59, 255},
			border: color.NRGBA{167, 243, 208, 255},
			emblem: color.NRGBA{236, 253, 245, 255},
			accent: color.NRGBA{250, 204, 21, 255},
		}
	case containsAny(low, "紫", "星", "夜", "void", "galaxy", "银河"):
		pal = capePal{
			top:    color.NRGBA{109, 40, 217, 255},
			bottom: color.NRGBA{24, 24, 54, 255},
			border: color.NRGBA{196, 181, 253, 255},
			emblem: color.NRGBA{245, 243, 255, 255},
			accent: color.NRGBA{244, 114, 182, 255},
		}
	case containsAny(low, "白", "圣", "金", "knight", "paladin", "angel"):
		pal = capePal{
			top:    color.NRGBA{241, 245, 249, 255},
			bottom: color.NRGBA{148, 163, 184, 255},
			border: color.NRGBA{234, 179, 8, 255},
			emblem: color.NRGBA{37, 99, 235, 255},
			accent: color.NRGBA{250, 204, 21, 255},
		}
	}

	front := image.NewNRGBA(image.Rect(0, 0, frontW, frontH))
	for py := range frontH {
		t := float64(py) / float64(max(1, frontH-1))
		base := lerpNRGBA(pal.top, pal.bottom, t)
		for px := range frontW {
			front.SetNRGBA(px, py, base)
		}
	}

	// Ornate border
	bw := max(1, s)
	for py := range frontH {
		for px := range frontW {
			if px < bw || px >= frontW-bw || py < bw || py >= frontH-bw {
				front.SetNRGBA(px, py, pal.border)
			}
		}
	}

	// Central emblem silhouette scaled from canonical 10x16 pattern
	pattern := [16]string{
		"..........",
		"..........",
		"....##....",
		"...####...",
		"..######..",
		"..##@@##..",
		"..##@@##..",
		"...####...",
		"....##....",
		"...#..#...",
		"..#.##.#..",
		"....##....",
		"..........",
		"..........",
		"..........",
		"..........",
	}
	if seed%2 == 1 {
		pattern = [16]string{
			"..........",
			"..........",
			"..........",
			"..#.##.#..",
			"..######..",
			"..##@@##..",
			"..######..",
			"...####...",
			"....##....",
			"...####...",
			"..#....#..",
			"..........",
			"..........",
			"..........",
			"..........",
			"..........",
		}
	}
	for py := range frontH {
		uy := min(15, (py*16)/frontH)
		row := pattern[uy]
		for px := range frontW {
			ux := min(9, (px*10)/frontW)
			switch row[ux] {
			case '#':
				front.SetNRGBA(px, py, pal.emblem)
			case '@':
				front.SetNRGBA(px, py, pal.accent)
			}
		}
	}

	cape := assembleCapeSheetFromFront(front, dstW, dstH)
	return cape, fmt.Sprintf("本地合成披风与鞘翅（%d×%d）", dstW, dstH)
}

func generateStructuredLLMCape(ctx context.Context, cfg aiConfig, modelName string, in aiGenerateInput) (aiGenerateOutput, error) {
	systemPrompt := `You are a Minecraft pixel-art cape designer. Output ONLY a single valid JSON object (no markdown fences) with keys:
- "summary": concise Chinese description (<= 36 chars)
- "palette": map of 4 to 14 single-character keys -> "#RRGGBB"
- "front": array of 16 strings, each string EXACTLY 10 characters using only palette keys (represents the 10x16 front face of the Minecraft cape)
- "elytraStyle": optional one of "matching", "feathered", "gradient"`

	userPrompt := fmt.Sprintf("Design a cohesive, symmetrical high-contrast Minecraft cape and matching elytra texture.\nPrompt: %s\nStyle hint: %s", in.Prompt, in.Style)
	rawContent, err := callStructuredLLMText(ctx, cfg, modelName, systemPrompt, userPrompt, in.ReferenceImage, nil)
	if err != nil {
		return aiGenerateOutput{}, err
	}
	jsonText := extractJSONObject(rawContent)
	if jsonText == "" {
		return aiGenerateOutput{}, errors.New("文本模型未返回有效披风 JSON（未扣费）")
	}

	var spec struct {
		Summary     string            `json:"summary"`
		Palette     map[string]string `json:"palette"`
		Front       []string          `json:"front"`
		ElytraStyle string            `json:"elytraStyle"`
	}
	if err := json.Unmarshal([]byte(jsonText), &spec); err != nil {
		return aiGenerateOutput{}, errors.New("无法解析 AI 返回的披风 JSON（未扣费）")
	}
	if len(spec.Front) != 16 {
		return aiGenerateOutput{}, errors.New("AI 返回披风高度不是 16 行（未扣费）")
	}
	pal := map[byte]color.NRGBA{}
	var fallback color.NRGBA
	for k, hexStr := range spec.Palette {
		if len(k) != 1 {
			continue
		}
		if c, ok := tryParseHex(hexStr); ok {
			pal[k[0]] = c
			if fallback.A == 0 {
				fallback = c
			}
		}
	}
	if len(pal) < 2 {
		return aiGenerateOutput{}, errors.New("AI 披风调色板有效颜色过少（未扣费）")
	}
	grid10x16 := image.NewNRGBA(image.Rect(0, 0, 10, 16))
	for y, row := range spec.Front {
		runes := []rune(row)
		if len(runes) != 10 {
			return aiGenerateOutput{}, fmt.Errorf("AI 返回披风第 %d 行长度不是 10（未扣费）", y+1)
		}
		for x := range 10 {
			ch := byte(runes[x])
			c, ok := pal[ch]
			if !ok {
				c = fallback
			}
			c.A = 255
			grid10x16.SetNRGBA(x, y, c)
		}
	}

	dstW, dstH := in.CapeWidth, in.CapeHeight
	if validateCapeDimensions(dstW, dstH) != nil {
		dstW, dstH = 64, 32
	}
	s := dstW / 64
	frontScaled := skinpng.ScaleNearest(grid10x16, 10*s, 16*s)
	cape := assembleCapeSheetFromFront(frontScaled, dstW, dstH)
	summary := strings.TrimSpace(spec.Summary)
	if summary == "" {
		summary = "AI 披风生成：" + truncateRunes(in.Prompt, 30)
	}
	return aiGenerateOutput{
		Image:   cape,
		Summary: summary,
	}, nil
}

func buildCapeImagePrompt(in aiGenerateInput) string {
	prompt := fmt.Sprintf("Crisp flat orthographic 2D pixel-art vertical Minecraft cape banner emblem illustration (tall 10:16 portrait aspect ratio banner centered cleanly on pure solid #00FF00 background), symmetrical heraldic crisp unaliased pixels, vivid pixel borders and central emblem, no 3D folds, no character body, no text or watermarks: %s", in.Prompt)
	if in.Style != "" {
		prompt += ", style: " + in.Style
	}
	return prompt
}

// SanitizeAndValidateCape normalizes either a raw cape UV sheet or artwork image into dstW x dstH Cape+Elytra UV.
func SanitizeAndValidateCape(src *image.NRGBA, dstW, dstH int) (*image.NRGBA, error) {
	if src == nil {
		return nil, errors.New("生成披风图像为空（未扣费）")
	}
	if err := validateCapeDimensions(dstW, dstH); err != nil {
		dstW, dstH = 64, 32
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw < 10 || sh < 16 {
		return nil, errors.New("生成披风图像尺寸过小（未扣费）")
	}

	// Case 1: Input already has valid Minecraft 2:1 cape UV dimensions AND empty unused dead zone (x>=46/64, y>=22/32).
	if sw == sh*2 && sw >= 64 && isCapeUVSheetLayout(src) {
		scaled := resampleNRGBANearest(src, dstW, dstH)
		cleanCapeSheetDeadZones(scaled, dstW, dstH)
		if !capeElytraHasPixels(scaled, dstW) {
			s := dstW / 64
			frontCrop := cropNRGBA(scaled, 1*s, 1*s, 11*s, 17*s)
			scaled = assembleCapeSheetFromFront(frontCrop, dstW, dstH)
		}
		if err := validateCapeFrontCoverage(scaled, dstW); err != nil {
			return nil, err
		}
		return scaled, nil
	}

	// Case 2: General artwork or banner image -> strip uniform/chroma border, crop 10:16 aspect, quantize to cape front.
	trimmed := stripUniformOrGreenBorder(src)
	tb := trimmed.Bounds()
	tw, th := tb.Dx(), tb.Dy()
	if tw < 6 || th < 8 {
		trimmed = src
		tw, th = sw, sh
	}

	// Fit 10:16 aspect center crop
	targetW, targetH := tw, th
	if float64(tw)/float64(th) > 10.0/16.0 {
		targetW = max(1, (th*10)/16)
	} else {
		targetH = max(1, (tw*16)/10)
	}
	cx := (tw - targetW) / 2
	cy := (th - targetH) / 2
	cropped := cropNRGBA(trimmed, cx, cy, cx+targetW, cy+targetH)

	s := dstW / 64
	front := resampleOpaque(cropped, 10*s, 16*s)
	// Force opaque cape pixels
	for py := range 16 * s {
		for px := range 10 * s {
			c := front.NRGBAAt(px, py)
			if c.A < 32 {
				c = color.NRGBA{30, 41, 59, 255}
			} else {
				c.A = 255
			}
			front.SetNRGBA(px, py, c)
		}
	}
	front = quantizeMedianCutNoDither(front, 40)
	cape := assembleCapeSheetFromFront(front, dstW, dstH)
	if err := validateCapeFrontCoverage(cape, dstW); err != nil {
		return nil, err
	}
	return cape, nil
}

func isCapeUVSheetLayout(img *image.NRGBA) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	xDead := (46 * w) / 64
	yDead := (22 * h) / 32
	total := 0
	transparent := 0
	for y := yDead; y < h; y++ {
		for x := xDead; x < w; x++ {
			total++
			if img.NRGBAAt(x, y).A < 16 {
				transparent++
			}
		}
	}
	if total == 0 {
		return false
	}
	return float64(transparent)/float64(total) >= 0.85
}

func capeElytraHasPixels(cape *image.NRGBA, w int) bool {
	s := max(1, w/64)
	for y := 2 * s; y < 22*s; y++ {
		for x := 22 * s; x < 44*s; x++ {
			if cape.NRGBAAt(x, y).A > 32 {
				return true
			}
		}
	}
	return false
}

func cleanCapeSheetDeadZones(cape *image.NRGBA, w, h int) {
	s := max(1, w/64)
	inCape := func(x, y int) bool {
		return x >= 0 && x < 22*s && y >= 0 && y < 17*s
	}
	inElytra := func(x, y int) bool {
		return x >= 22*s && x < 46*s && y >= 0 && y < 22*s
	}
	for y := range h {
		for x := range w {
			if !inCape(x, y) && !inElytra(x, y) {
				cape.SetNRGBA(x, y, color.NRGBA{})
			}
		}
	}
}

func validateCapeFrontCoverage(cape *image.NRGBA, w int) error {
	s := max(1, w/64)
	opaque := 0
	total := 10 * s * 16 * s
	colors := map[uint32]struct{}{}
	for y := s; y < 17*s; y++ {
		for x := s; x < 11*s; x++ {
			c := cape.NRGBAAt(x, y)
			if c.A >= 32 {
				opaque++
				q := (uint32(c.R>>4) << 8) | (uint32(c.G>>4) << 4) | uint32(c.B>>4)
				colors[q] = struct{}{}
			}
		}
	}
	if opaque*5 < total*3 || len(colors) < 2 {
		return errors.New("生成披风内容有效像素过少或为纯色，未扣费，请调整描述后重试")
	}
	return nil
}

// assembleCapeSheetFromFront builds a complete dstW x dstH Cape + Elytra 2:1 sheet from a (10*s x 16*s) front face.
func assembleCapeSheetFromFront(front *image.NRGBA, dstW, dstH int) *image.NRGBA {
	s := max(1, dstW/64)
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	fw := 10 * s
	fh := 16 * s
	if front.Bounds().Dx() != fw || front.Bounds().Dy() != fh {
		front = resampleNRGBANearest(front, fw, fh)
	}

	// Cape front (1,1,10,16)
	for py := range fh {
		for px := range fw {
			c := front.NRGBAAt(px, py)
			c.A = 255
			dst.SetNRGBA(1*s+px, 1*s+py, c)
			// Shaded cape lining back face (12,1,10,16)
			backC := shadeNRGBA(c, 0.72)
			dst.SetNRGBA(12*s+(fw-1-px), 1*s+py, backC)
		}
	}
	// Cape top (1,0,10,1) and bottom (11,0,10,1)
	for px := range fw {
		topC := shadeNRGBA(front.NRGBAAt(px, 0), 0.85)
		botC := shadeNRGBA(front.NRGBAAt(px, fh-1), 0.75)
		for row := range s {
			dst.SetNRGBA(1*s+px, row, topC)
			dst.SetNRGBA(11*s+px, row, botC)
		}
	}
	// Cape right side (0,1,1,16) and left side (11,1,1,16)
	for py := range fh {
		rC := shadeNRGBA(front.NRGBAAt(0, py), 0.80)
		lC := shadeNRGBA(front.NRGBAAt(fw-1, py), 0.80)
		for col := range s {
			dst.SetNRGBA(col, 1*s+py, rC)
			dst.SetNRGBA(11*s+col, 1*s+py, lC)
		}
	}

	// Elytra wings UV in (22*s..46*s, 0..22*s) derived symmetrically from cape front pattern.
	for ey := range 20 * s {
		for ex := range 10 * s {
			// Angled wing silhouette mask
			ny := float64(ey) / float64(max(1, 20*s-1))
			nx := float64(ex) / float64(max(1, 10*s-1))
			if nx < (1.0-ny)*0.18 || (ny > 0.82 && nx > 1.0-(ny-0.82)*3.5) {
				continue
			}
			sx := min(fw-1, max(0, (ex*fw)/(10*s)))
			sy := min(fh-1, max(0, (ey*fh)/(20*s)))
			c := front.NRGBAAt(sx, sy)
			// Add dark feather rim near outer edges
			if ex == 0 || ex >= 10*s-s || ey < s || ey >= 19*s {
				c = shadeNRGBA(c, 0.72)
			}
			c.A = 255
			// Elytra front UV starts at x=24*s, y=2*s (with mirrored top/edge trim)
			dst.SetNRGBA(24*s+ex, 2*s+ey, c)
			dst.SetNRGBA(36*s+min(9*s-1, ex), 2*s+ey, shadeNRGBA(c, 0.88))
		}
	}
	// Elytra top trim bar (24..34, 0..2)
	for ey := range 2 * s {
		for ex := range 10 * s {
			c := shadeNRGBA(front.NRGBAAt(min(fw-1, ex), 0), 0.78)
			c.A = 255
			dst.SetNRGBA(24*s+ex, ey, c)
		}
	}
	return dst
}

// RenderCapeFrontPreview renders the 10:16 cape front face scaled up cleanly for thumbnail previews.
func RenderCapeFrontPreview(cape *image.NRGBA, targetW int) *image.NRGBA {
	if cape == nil {
		return image.NewNRGBA(image.Rect(0, 0, max(20, targetW), max(32, (targetW*16)/10)))
	}
	s := max(1, cape.Bounds().Dx()/64)
	front := cropNRGBA(cape, 1*s, 1*s, 11*s, 17*s)
	outW := max(40, targetW)
	outH := (outW * 16) / 10
	return skinpng.ScaleNearest(front, outW, outH)
}

// RenderCapeElytraPreview renders mirrored left + right elytra wings side by side for back/elytra previews.
func RenderCapeElytraPreview(cape *image.NRGBA, scale int) *image.NRGBA {
	if scale < 2 {
		scale = 4
	}
	if cape == nil {
		return image.NewNRGBA(image.Rect(0, 0, 24*scale, 22*scale))
	}
	s := max(1, cape.Bounds().Dx()/64)
	wing := cropNRGBA(cape, 22*s, 0, 34*s, 22*s)
	canvas := image.NewNRGBA(image.Rect(0, 0, 24*scale, 22*scale))
	leftWing := skinpng.ScaleNearest(wing, 12*scale, 22*scale)
	rightWing := flipNRGBAHorizontal(leftWing)
	for py := range 22 * scale {
		for px := range 12 * scale {
			if c := leftWing.NRGBAAt(px, py); c.A > 0 {
				canvas.SetNRGBA(px, py, c)
			}
			if c := rightWing.NRGBAAt(px, py); c.A > 0 {
				canvas.SetNRGBA(12*scale+px, py, c)
			}
		}
	}
	return canvas
}

func resampleNRGBANearest(src *image.NRGBA, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := range dstH {
		sy := b.Min.Y + min(sh-1, (y*sh)/max(1, dstH))
		for x := range dstW {
			sx := b.Min.X + min(sw-1, (x*sw)/max(1, dstW))
			dst.SetNRGBA(x, y, src.NRGBAAt(sx, sy))
		}
	}
	return dst
}

func stripUniformOrGreenBorder(src *image.NRGBA) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 16 || h < 16 {
		return src
	}
	tl := src.NRGBAAt(b.Min.X, b.Min.Y)
	isBg := func(c color.NRGBA) bool {
		if c.A < 32 {
			return true
		}
		if isOrthoBgBase(c) || isChromaGreenPixel(c) {
			return true
		}
		return tl.A >= 32 && rgbDistance(c, tl) < 22
	}
	minX, minY, maxX, maxY := w, h, -1, -1
	for y := range h {
		for x := range w {
			c := src.NRGBAAt(b.Min.X+x, b.Min.Y+y)
			if !isBg(c) {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX <= minX || maxY <= minY {
		return src
	}
	return cropNRGBA(src, minX, minY, maxX+1, maxY+1)
}

func lerpNRGBA(a, b color.NRGBA, t float64) color.NRGBA {
	t = min(1, max(0, t))
	return color.NRGBA{
		R: uint8(math.Round(float64(a.R)*(1-t) + float64(b.R)*t)),
		G: uint8(math.Round(float64(a.G)*(1-t) + float64(b.G)*t)),
		B: uint8(math.Round(float64(a.B)*(1-t) + float64(b.B)*t)),
		A: 255,
	}
}

func shadeNRGBA(c color.NRGBA, factor float64) color.NRGBA {
	return color.NRGBA{
		R: uint8(min(255, max(0, math.Round(float64(c.R)*factor)))),
		G: uint8(min(255, max(0, math.Round(float64(c.G)*factor)))),
		B: uint8(min(255, max(0, math.Round(float64(c.B)*factor)))),
		A: c.A,
	}
}
