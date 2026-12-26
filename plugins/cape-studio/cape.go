package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

type emblemPreset struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var pixelEmblems = []emblemPreset{
	{ID: "none", Label: "无徽章（纯渐变/边框）"},
	{ID: "crown", Label: "皇冠 (Crown)"},
	{ID: "star", Label: "星辰 (Star)"},
	{ID: "sword", Label: "圣剑 (Sword)"},
	{ID: "heart", Label: "红心 (Heart)"},
	{ID: "wings", Label: "羽翼 (Wings)"},
	{ID: "diamond", Label: "钻石 (Diamond)"},
	{ID: "flame", Label: "烈焰 (Flame)"},
	{ID: "moon", Label: "新月 (Moon)"},
}

var emblemBitmaps = map[string][16]string{
	"crown": {
		"..........", "..........", "..........", "..........",
		".#..##..#.", ".##.##.##.", ".########.", ".########.",
		".########.", "..........", "..........", "..........",
		"..........", "..........", "..........", "..........",
	},
	"star": {
		"..........", "..........", "....##....", "....##....",
		".########.", "..######..", "...####...", "..##..##..",
		".##....##.", "..........", "..........", "..........",
		"..........", "..........", "..........", "..........",
	},
	"sword": {
		"..........", "..........", "....##....", "....##....",
		"....##....", "....##....", "....##....", "..######..",
		"....##....", "....##....", "...####...", "..........",
		"..........", "..........", "..........", "..........",
	},
	"heart": {
		"..........", "..........", "..........", "..##..##..",
		".########.", ".########.", ".########.", "..######..",
		"...####...", "....##....", "..........", "..........",
		"..........", "..........", "..........", "..........",
	},
	"wings": {
		"..........", "..........", ".#......#.", ".##....##.",
		".###..###.", ".########.", "..######..", "..##..##..",
		".#......#.", "..........", "..........", "..........",
		"..........", "..........", "..........", "..........",
	},
	"diamond": {
		"..........", "..........", "...####...", "..######..",
		".########.", ".########.", "..######..", "...####...",
		"....##....", "..........", "..........", "..........",
		"..........", "..........", "..........", "..........",
	},
	"flame": {
		"..........", "....#.....", "...##.....", "...###....",
		"..#####...", ".##.###...", ".######...", ".######...",
		"..####....", "...##.....", "..........", "..........",
		"..........", "..........", "..........", "..........",
	},
	"moon": {
		"..........", "..........", "...####...", "..#####...",
		".####.....", ".###......", ".###......", ".####.....",
		"..#####...", "...####...", "..........", "..........",
		"..........", "..........", "..........", "..........",
	},
}

func handleRequest(_ context.Context, req sdk.RuntimeRequest) (any, error) {
	if req.Kind != "route" {
		return errResp(400, "unsupported request"), nil
	}
	switch {
	case req.Method == http.MethodGet && req.Path == "/presets":
		return routePresets(), nil
	case req.Method == http.MethodPost && req.Path == "/parse-banner":
		return routeParseBanner(req), nil
	case req.Method == http.MethodPost && req.Path == "/render":
		return routeRenderCape(req), nil
	default:
		return errResp(404, "not found"), nil
	}
}

func routePresets() sdk.RuntimeResponse {
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"dyes":        vanillaDyes,
			"patterns":    buildPatternPresets(),
			"emblems":     pixelEmblems,
			"resolutions": []string{"64x32", "128x64", "256x128"},
		}),
	}
}

func routeParseBanner(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	var body struct {
		Command string `json:"command"`
	}
	if len(req.Body) == 0 || json.Unmarshal(req.Body, &body) != nil {
		return errResp(400, "请求参数无效")
	}
	baseColor, layers, err := parseBannerCommand(body.Command)
	if err != nil {
		return errResp(400, err.Error())
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"baseColor": baseColor,
			"layers":    layers,
		}),
	}
}

func routeRenderCape(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	var body struct {
		Mode         string        `json:"mode"`       // "banner" | "gradient_emblem"
		Resolution   string        `json:"resolution"` // "64x32" | "128x64" | "256x128"
		BaseColor    string        `json:"baseColor"`
		Layers       []bannerLayer `json:"layers"`
		ClothTexture *bool         `json:"clothTexture"`
		ColorTop     string        `json:"colorTop"`
		ColorBottom  string        `json:"colorBottom"`
		Direction    string        `json:"direction"` // "vertical" | "horizontal" | "diagonal"
		BayerDither  bool          `json:"bayerDither"`
		BorderStyle  string        `json:"borderStyle"` // "none" | "solid" | "double" | "corner"
		BorderColor  string        `json:"borderColor"`
		Emblem       string        `json:"emblem"`
		EmblemColor  string        `json:"emblemColor"`
	}
	if len(req.Body) == 0 || json.Unmarshal(req.Body, &body) != nil {
		return errResp(400, "请求参数无效")
	}

	dstW, dstH, normRes := parseCapeRes(body.Resolution)
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode != "gradient_emblem" {
		mode = "banner"
	}

	clothTexture := true
	if body.ClothTexture != nil {
		clothTexture = *body.ClothTexture
	}

	var front *image.NRGBA
	var bannerPreviewBase64 string
	var cmd121, cmdLegacy string
	if mode == "banner" {
		if len(body.Layers) > maxBannerLayers {
			return errResp(400, fmt.Sprintf("旗帜图案最多支持 %d 层", maxBannerLayers))
		}
		banner20 := renderBanner20x40(body.BaseColor, body.Layers, clothTexture)
		front = downsampleBanner20x40(banner20, dstW)
		bannerPrev, _ := skinpng.EncodePNG(skinpng.ScaleNearest(banner20, 80, 160))
		bannerPreviewBase64 = base64.StdEncoding.EncodeToString(bannerPrev)
		cmd121, cmdLegacy = formatBannerGiveCommands(body.BaseColor, body.Layers)
	} else {
		front = renderGradientEmblemFront(
			dstW,
			parseHexDefault(body.ColorTop, color.NRGBA{37, 99, 235, 255}),
			parseHexDefault(body.ColorBottom, color.NRGBA{15, 23, 42, 255}),
			body.Direction,
			body.BayerDither,
			body.BorderStyle,
			parseHexDefault(body.BorderColor, color.NRGBA{29, 29, 33, 255}),
			body.Emblem,
			parseHexDefault(body.EmblemColor, color.NRGBA{248, 250, 252, 255}),
		)
	}

	cape := assembleCapeAndElytraSheet(front, dstW, dstH)
	pngBytes, err := skinpng.EncodePNG(cape)
	if err != nil {
		return errResp(500, "编码披风 PNG 失败")
	}
	capePrev, _ := skinpng.EncodePNG(renderCapeFrontThumb(cape, 120))
	elytraPrev, _ := skinpng.EncodePNG(renderElytraWingsThumb(cape, 5))

	resp := map[string]any{
		"resolution":          normRes,
		"width":               dstW,
		"height":              dstH,
		"pngBase64":           base64.StdEncoding.EncodeToString(pngBytes),
		"capePreviewBase64":   base64.StdEncoding.EncodeToString(capePrev),
		"elytraPreviewBase64": base64.StdEncoding.EncodeToString(elytraPrev),
	}
	if mode == "banner" {
		resp["bannerPreviewBase64"] = bannerPreviewBase64
		resp["giveCommand121"] = cmd121
		resp["giveCommandLegacy"] = cmdLegacy
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(resp),
	}
}

func parseCapeRes(raw string) (int, int, string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "128x64":
		return 128, 64, "128x64"
	case "256x128":
		return 256, 128, "256x128"
	default:
		return 64, 32, "64x32"
	}
}

func parseHexDefault(raw string, fallback color.NRGBA) color.NRGBA {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) != 6 {
		return fallback
	}
	r, err1 := strconv.ParseUint(s[0:2], 16, 8)
	g, err2 := strconv.ParseUint(s[2:4], 16, 8)
	b, err3 := strconv.ParseUint(s[4:6], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return fallback
	}
	return color.NRGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 255}
}

var bayer4x4 = [4][4]float64{
	{0.0 / 16.0, 8.0 / 16.0, 2.0 / 16.0, 10.0 / 16.0},
	{12.0 / 16.0, 4.0 / 16.0, 14.0 / 16.0, 6.0 / 16.0},
	{3.0 / 16.0, 11.0 / 16.0, 1.0 / 16.0, 9.0 / 16.0},
	{15.0 / 16.0, 7.0 / 16.0, 13.0 / 16.0, 5.0 / 16.0},
}

func renderGradientEmblemFront(dstW int, topC, botC color.NRGBA, dir string, bayer bool, borderStyle string, borderC color.NRGBA, emblem string, emblemC color.NRGBA) *image.NRGBA {
	s := max(1, dstW/64)
	fw, fh := 10*s, 16*s
	front := image.NewNRGBA(image.Rect(0, 0, fw, fh))

	for py := range fh {
		for px := range fw {
			var t float64
			switch strings.ToLower(strings.TrimSpace(dir)) {
			case "horizontal":
				t = float64(px) / float64(max(1, fw-1))
			case "diagonal":
				t = 0.5 * (float64(px)/float64(max(1, fw-1)) + float64(py)/float64(max(1, fh-1)))
			default:
				t = float64(py) / float64(max(1, fh-1))
			}

			var c color.NRGBA
			if bayer {
				// 4x4 ordered Bayer dithering quantized into 4 crisp palette bands
				const steps = 3.0
				threshold := bayer4x4[py%4][px%4] - 0.5
				qt := min(1, max(0, math.Floor(t*steps+0.5+threshold)/steps))
				c = mixNRGBA(topC, botC, qt)
			} else {
				c = mixNRGBA(topC, botC, t)
			}
			front.SetNRGBA(px, py, c)
		}
	}

	bw := s
	switch strings.ToLower(strings.TrimSpace(borderStyle)) {
	case "solid":
		for py := range fh {
			for px := range fw {
				if px < bw || px >= fw-bw || py < bw || py >= fh-bw {
					front.SetNRGBA(px, py, borderC)
				}
			}
		}
	case "double":
		for py := range fh {
			for px := range fw {
				outer := px < bw || px >= fw-bw || py < bw || py >= fh-bw
				inner := (px >= 2*bw && px < 3*bw && py >= 2*bw && py < fh-2*bw) ||
					(px >= fw-3*bw && px < fw-2*bw && py >= 2*bw && py < fh-2*bw) ||
					(py >= 2*bw && py < 3*bw && px >= 2*bw && px < fw-2*bw) ||
					(py >= fh-3*bw && py < fh-2*bw && px >= 2*bw && px < fw-2*bw)
				if outer || inner {
					front.SetNRGBA(px, py, borderC)
				}
			}
		}
	case "corner":
		cs := 3 * bw
		for py := range fh {
			for px := range fw {
				if (px < cs && py < bw) || (px < bw && py < cs) ||
					(px >= fw-cs && py < bw) || (px >= fw-bw && py < cs) ||
					(px < cs && py >= fh-bw) || (px < bw && py >= fh-cs) ||
					(px >= fw-cs && py >= fh-bw) || (px >= fw-bw && py >= fh-cs) {
					front.SetNRGBA(px, py, borderC)
				}
			}
		}
	}

	if rows, ok := emblemBitmaps[strings.ToLower(strings.TrimSpace(emblem))]; ok {
		for py := range fh {
			uy := min(15, (py*16)/fh)
			row := rows[uy]
			for px := range fw {
				ux := min(9, (px*10)/fw)
				if row[ux] == '#' {
					front.SetNRGBA(px, py, emblemC)
				}
			}
		}
	}
	return front
}

// Exact official Minecraft 64x32 Elytra UV mask for x=22..45, y=0..21:
// - x=24..33, y=2..21 (uvFront / inner underside) stays transparent just like official Mojang capes.
// - x=36..45, y=2..21 (uvBack / outer visible wing face) holds the tilted wing silhouette.
// - x=22 (y=11..21), x=34..35 (y=2..10), y=0 (x=31..39), y=1 (x=32..33) hold the 3D thickness rims.
var elytraUVMask24x22 = [22]string{
	".........#########......", // y=00: x=31..39
	"..........##............", // y=01: x=32..33
	"............########....", // y=02: x=34..41
	"............#########...", // y=03: x=34..42
	".............#########..", // y=04: x=35..43
	".............#########..", // y=05: x=35..43
	".............#########..", // y=06: x=35..43
	".............##########.", // y=07: x=35..44
	".............##########.", // y=08: x=35..44
	".............##########.", // y=09: x=35..44
	".............##########.", // y=10: x=35..44
	"#.............##########", // y=11: x=22, x=36..45
	"#.............##########", // y=12: x=22, x=36..45
	"#.............##########", // y=13: x=22, x=36..45
	"#.............##########", // y=14: x=22, x=36..45
	"#.............##########", // y=15: x=22, x=36..45
	"#..............#########", // y=16: x=22, x=37..45
	"#..............#########", // y=17: x=22, x=37..45
	"#..............#########", // y=18: x=22, x=37..45
	"#...............########", // y=19: x=22, x=38..45
	"#...............########", // y=20: x=22, x=38..45
	"#................#######", // y=21: x=22, x=39..45
}

func isElytraWingOuterBorder(mx, my int) bool {
	if mx == 14 || mx == 23 || my == 2 || my == 21 {
		return true
	}
	return elytraUVMask24x22[my-1][mx] != '#' ||
		elytraUVMask24x22[my+1][mx] != '#' ||
		elytraUVMask24x22[my][mx-1] != '#' ||
		elytraUVMask24x22[my][mx+1] != '#'
}

func assembleCapeAndElytraSheet(front *image.NRGBA, dstW, dstH int) *image.NRGBA {
	s := max(1, dstW/64)
	fw, fh := 10*s, 16*s
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	if front.Bounds().Dx() != fw || front.Bounds().Dy() != fh {
		front = skinpng.ScaleNearest(front, fw, fh)
	}

	// Cape front (1,1,10,16) + back (12,1,10,16) with gentle MC-like face shading
	for py := range fh {
		for px := range fw {
			c := front.NRGBAAt(px, py)
			c.A = 255
			dst.SetNRGBA(1*s+px, 1*s+py, c)
			dst.SetNRGBA(12*s+(fw-1-px), 1*s+py, scaleBrightness(c, 0.84))
		}
	}
	// Top & bottom
	for px := range fw {
		tc := scaleBrightness(front.NRGBAAt(px, 0), 0.90)
		bc := scaleBrightness(front.NRGBAAt(px, fh-1), 0.86)
		for row := range s {
			dst.SetNRGBA(1*s+px, row, tc)
			dst.SetNRGBA(11*s+px, row, bc)
		}
	}
	// Right & left sides
	for py := range fh {
		rc := scaleBrightness(front.NRGBAAt(0, py), 0.88)
		lc := scaleBrightness(front.NRGBAAt(fw-1, py), 0.88)
		for col := range s {
			dst.SetNRGBA(col, 1*s+py, rc)
			dst.SetNRGBA(11*s+col, 1*s+py, lc)
		}
	}

	// Matching Elytra wings using official Mojang 64x32 UV layout (22*s..46*s, 0..22*s).
	for y := range 22 * s {
		my := y / s
		for x := range 24 * s {
			mx := x / s
			if elytraUVMask24x22[my][mx] != '#' {
				continue
			}
			var c color.NRGBA
			if mx >= 14 && my >= 2 {
				wx := x - 14*s
				wy := y - 2*s
				sx := min(fw-1, max(0, (wx*fw)/(10*s)))
				sy := min(fh-1, max(0, (wy*fh)/(20*s)))
				c = front.NRGBAAt(sx, sy)
				if isElytraWingOuterBorder(mx, my) {
					c = scaleBrightness(c, 0.86)
				}
			} else {
				var sx, sy int
				if my <= 1 {
					sx = min(fw-1, max(0, ((mx-9)*fw)/10))
					sy = 0
				} else if mx == 0 {
					sx = 0
					sy = min(fh-1, max(0, ((y-2*s)*fh)/(20*s)))
				} else {
					sx = fw - 1
					sy = min(fh-1, max(0, ((y-2*s)*fh)/(20*s)))
				}
				c = scaleBrightness(front.NRGBAAt(sx, sy), 0.82)
			}
			c.A = 255
			dst.SetNRGBA(22*s+x, y, c)
		}
	}
	return dst
}

func renderCapeFrontThumb(cape *image.NRGBA, targetW int) *image.NRGBA {
	s := max(1, cape.Bounds().Dx()/64)
	front := image.NewNRGBA(image.Rect(0, 0, 10*s, 16*s))
	for y := range 16 * s {
		for x := range 10 * s {
			front.SetNRGBA(x, y, cape.NRGBAAt(1*s+x, 1*s+y))
		}
	}
	return skinpng.ScaleNearest(front, targetW, (targetW*16)/10)
}

// renderElytraWingsThumb renders the outer visible Elytra wing (x=36..45, y=2..21)
// tilted at Minecraft's resting angle (0.2618 rad ≈ 15°) as a symmetrical rear twin-wing view.
func renderElytraWingsThumb(cape *image.NRGBA, scale int) *image.NRGBA {
	s := max(1, cape.Bounds().Dx()/64)
	const theta = 0.2617994
	cosT := math.Cos(theta)
	sinT := math.Sin(theta)
	cw, ch := 24*scale, 22*scale
	canvas := image.NewNRGBA(image.Rect(0, 0, cw, ch))
	for dy := range ch {
		wy := 1.0 - float64(dy)/float64(scale)
		for dx := range 12 * scale {
			wx := float64(12*scale-dx)/float64(scale) - 5.0
			lx := wx*cosT + wy*sinT
			ly := -wx*sinT + wy*cosT
			u := (1.0 - lx) / 12.0
			v := (1.0 - ly) / 22.0
			if u < 0 || u >= 1 || v < 0 || v >= 1 {
				continue
			}
			tx := 36*s + min(10*s-1, max(0, int(math.Floor(u*float64(10*s)))))
			ty := 2*s + min(20*s-1, max(0, int(math.Floor(v*float64(20*s)))))
			c := cape.NRGBAAt(tx, ty)
			if c.A > 0 {
				canvas.SetNRGBA(dx, dy, c)
				canvas.SetNRGBA(cw-1-dx, dy, c)
			}
		}
	}
	return canvas
}

func mixNRGBA(a, b color.NRGBA, t float64) color.NRGBA {
	t = min(1, max(0, t))
	return color.NRGBA{
		R: uint8(math.Round(float64(a.R)*(1-t) + float64(b.R)*t)),
		G: uint8(math.Round(float64(a.G)*(1-t) + float64(b.G)*t)),
		B: uint8(math.Round(float64(a.B)*(1-t) + float64(b.B)*t)),
		A: 255,
	}
}

func scaleBrightness(c color.NRGBA, factor float64) color.NRGBA {
	return color.NRGBA{
		R: uint8(min(255, max(0, math.Round(float64(c.R)*factor)))),
		G: uint8(min(255, max(0, math.Round(float64(c.G)*factor)))),
		B: uint8(min(255, max(0, math.Round(float64(c.B)*factor)))),
		A: c.A,
	}
}

func errResp(status int, msg string) sdk.RuntimeResponse {
	return sdk.RuntimeResponse{Status: status, Body: mustJSON(map[string]string{"error": msg})}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return json.RawMessage(b)
}
