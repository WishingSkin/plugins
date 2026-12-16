package main

import (
	"errors"
	"image"
	"image/color"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type dyeColorInfo struct {
	ID    string      `json:"id"`
	Label string      `json:"label"`
	Hex   string      `json:"hex"`
	NumID int         `json:"numId"`
	Color color.NRGBA `json:"-"`
}

type bannerPatternInfo struct {
	ID        string `json:"id"`
	ShortCode string `json:"shortCode"`
	Label     string `json:"label"`
}

type bannerLayer struct {
	Pattern string `json:"pattern"`
	Color   string `json:"color"`
}

var vanillaDyes = []dyeColorInfo{
	{ID: "white", Label: "白色", Hex: "#F9FFFE", NumID: 0, Color: color.NRGBA{249, 255, 254, 255}},
	{ID: "orange", Label: "橙色", Hex: "#F9801D", NumID: 1, Color: color.NRGBA{249, 128, 29, 255}},
	{ID: "magenta", Label: "品红色", Hex: "#C74EBD", NumID: 2, Color: color.NRGBA{199, 78, 189, 255}},
	{ID: "light_blue", Label: "淡蓝色", Hex: "#3AB3DA", NumID: 3, Color: color.NRGBA{58, 179, 218, 255}},
	{ID: "yellow", Label: "黄色", Hex: "#FED83D", NumID: 4, Color: color.NRGBA{254, 216, 61, 255}},
	{ID: "lime", Label: "黄绿色", Hex: "#80C71F", NumID: 5, Color: color.NRGBA{128, 199, 31, 255}},
	{ID: "pink", Label: "粉红色", Hex: "#F38BAA", NumID: 6, Color: color.NRGBA{243, 139, 170, 255}},
	{ID: "gray", Label: "灰色", Hex: "#474F52", NumID: 7, Color: color.NRGBA{71, 79, 82, 255}},
	{ID: "light_gray", Label: "淡灰色", Hex: "#9D9D97", NumID: 8, Color: color.NRGBA{157, 157, 151, 255}},
	{ID: "cyan", Label: "青色", Hex: "#169C9C", NumID: 9, Color: color.NRGBA{22, 156, 156, 255}},
	{ID: "purple", Label: "紫色", Hex: "#8932B8", NumID: 10, Color: color.NRGBA{137, 50, 184, 255}},
	{ID: "blue", Label: "蓝色", Hex: "#3C44AA", NumID: 11, Color: color.NRGBA{60, 68, 170, 255}},
	{ID: "brown", Label: "棕色", Hex: "#835432", NumID: 12, Color: color.NRGBA{131, 84, 50, 255}},
	{ID: "green", Label: "绿色", Hex: "#5E7C16", NumID: 13, Color: color.NRGBA{94, 124, 22, 255}},
	{ID: "red", Label: "红色", Hex: "#B02E26", NumID: 14, Color: color.NRGBA{176, 46, 38, 255}},
	{ID: "black", Label: "黑色", Hex: "#1D1D21", NumID: 15, Color: color.NRGBA{29, 29, 33, 255}},
}

var vanillaPatterns = []bannerPatternInfo{
	{ID: "border", ShortCode: "bo", Label: "边框 (Border)"},
	{ID: "curly_border", ShortCode: "cbo", Label: "锯齿边框 (Curly Border)"},
	{ID: "stripe_top", ShortCode: "ts", Label: "顶部横条 (Top Stripe)"},
	{ID: "stripe_bottom", ShortCode: "bs", Label: "底部横条 (Bottom Stripe)"},
	{ID: "stripe_left", ShortCode: "ls", Label: "左侧竖条 (Left Stripe)"},
	{ID: "stripe_right", ShortCode: "rs", Label: "右侧竖条 (Right Stripe)"},
	{ID: "stripe_center", ShortCode: "cs", Label: "中轴竖条 (Center Stripe)"},
	{ID: "stripe_middle", ShortCode: "ms", Label: "居中横条 (Middle Stripe)"},
	{ID: "stripe_downright", ShortCode: "drs", Label: "左上至右下斜条"},
	{ID: "stripe_downleft", ShortCode: "dls", Label: "右上至左下斜条"},
	{ID: "small_stripes", ShortCode: "ss", Label: "细竖条纹 (Paly)"},
	{ID: "cross", ShortCode: "cr", Label: "斜十字 (Saltire)"},
	{ID: "straight_cross", ShortCode: "sc", Label: "正十字 (Cross)"},
	{ID: "diagonal_left", ShortCode: "ld", Label: "左上斜分 (Per Bend Sinister)"},
	{ID: "diagonal_right", ShortCode: "rd", Label: "右上斜分 (Per Bend)"},
	{ID: "diagonal_up_left", ShortCode: "lud", Label: "左下斜分"},
	{ID: "diagonal_up_right", ShortCode: "rud", Label: "右下斜分"},
	{ID: "half_horizontal", ShortCode: "hh", Label: "上半平分 (Top Half)"},
	{ID: "half_horizontal_bottom", ShortCode: "hhb", Label: "下半平分 (Bottom Half)"},
	{ID: "half_vertical", ShortCode: "vh", Label: "左半平分 (Left Half)"},
	{ID: "half_vertical_right", ShortCode: "vhr", Label: "右半平分 (Right Half)"},
	{ID: "square_top_left", ShortCode: "tl", Label: "左上角方块"},
	{ID: "square_top_right", ShortCode: "tr", Label: "右上角方块"},
	{ID: "square_bottom_left", ShortCode: "bl", Label: "左下角方块"},
	{ID: "square_bottom_right", ShortCode: "br", Label: "右下角方块"},
	{ID: "triangle_bottom", ShortCode: "bt", Label: "底部三角"},
	{ID: "triangle_top", ShortCode: "tt", Label: "顶部三角"},
	{ID: "triangles_bottom", ShortCode: "bts", Label: "底部波浪锯齿"},
	{ID: "triangles_top", ShortCode: "tts", Label: "顶部波浪锯齿"},
	{ID: "gradient", ShortCode: "gra", Label: "顶部渐变 (Gradient Down)"},
	{ID: "gradient_up", ShortCode: "gru", Label: "底部渐变 (Gradient Up)"},
	{ID: "bricks", ShortCode: "bri", Label: "砖墙纹理 (Bricks)"},
	{ID: "circle", ShortCode: "mc", Label: "圆形徽章 (Roundel)"},
	{ID: "rhombus", ShortCode: "mr", Label: "菱形中心 (Lozenge)"},
	{ID: "creeper", ShortCode: "cre", Label: "苦力怕图腾 (Creeper)"},
	{ID: "skull", ShortCode: "sku", Label: "骷髅图腾 (Skull)"},
	{ID: "flower", ShortCode: "flo", Label: "雏菊花朵图腾 (Flower)"},
	{ID: "mojang", ShortCode: "moj", Label: "Mojang 徽章 (Thing)"},
	{ID: "globe", ShortCode: "glb", Label: "地球图腾 (Globe)"},
	{ID: "piglin", ShortCode: "pig", Label: "猪灵鼻纹图腾 (Snout)"},
}

func dyeByKeyOrNum(raw string) (dyeColorInfo, bool) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimPrefix(clean, "minecraft:")
	if n, err := strconv.Atoi(clean); err == nil {
		for _, d := range vanillaDyes {
			if d.NumID == n {
				return d, true
			}
		}
	}
	for _, d := range vanillaDyes {
		if d.ID == clean {
			return d, true
		}
	}
	return dyeColorInfo{}, false
}

func normalizePatternID(raw string) (string, bool) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimPrefix(clean, "minecraft:")
	for _, p := range vanillaPatterns {
		if p.ID == clean || p.ShortCode == clean {
			return p.ID, true
		}
	}
	return "", false
}

var (
	reGiveBannerColor = regexp.MustCompile(`(?i)\b(?:minecraft:)?([a-z_]+)_banner\b`)
	reCompPatternObj  = regexp.MustCompile(`\{[^}]*\}`)
	reKVPattern       = regexp.MustCompile(`(?i)pattern\s*:\s*"?([a-z0-9_:]+)"?`)
	reKVColor         = regexp.MustCompile(`(?i)color\s*:\s*"?([a-z0-9_:]+)"?`)
)

func parseBannerCommand(raw string) (string, []bannerLayer, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, errors.New("请输入旗帜 /give 指令或简写序列")
	}

	baseColor := "white"
	if m := reGiveBannerColor.FindStringSubmatch(trimmed); len(m) == 2 {
		if d, ok := dyeByKeyOrNum(m[1]); ok {
			baseColor = d.ID
		}
	} else if !strings.Contains(trimmed, "{") && !strings.Contains(trimmed, "[") && strings.Contains(trimmed, ":") {
		// Shorthand: e.g. blue:border-yellow,creeper-white
		parts := strings.SplitN(trimmed, ":", 2)
		if d, ok := dyeByKeyOrNum(parts[0]); ok {
			baseColor = d.ID
		} else {
			return "", nil, errors.New("无法识别的底色名称：" + parts[0])
		}
		var layers []bannerLayer
		for _, tok := range strings.Split(parts[1], ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			pair := strings.SplitN(tok, "-", 2)
			if len(pair) != 2 {
				continue
			}
			patID, okP := normalizePatternID(pair[0])
			dye, okC := dyeByKeyOrNum(pair[1])
			if okP && okC {
				layers = append(layers, bannerLayer{Pattern: patID, Color: dye.ID})
			}
		}
		if len(layers) == 0 && strings.TrimSpace(parts[1]) != "" {
			return "", nil, errors.New("简写指令中未解析到有效图案层（格式如 blue:border-yellow,creeper-white）")
		}
		return baseColor, layers, nil
	}

	// Extract inner Patterns / banner_patterns array or brace objects
	searchText := trimmed
	if idx := strings.Index(strings.ToLower(trimmed), "banner_patterns"); idx >= 0 {
		searchText = trimmed[idx:]
	} else if idx := strings.Index(strings.ToLower(trimmed), "patterns"); idx >= 0 {
		searchText = trimmed[idx:]
	}

	objs := reCompPatternObj.FindAllString(searchText, 32)
	layers := make([]bannerLayer, 0, len(objs))
	for _, obj := range objs {
		mp := reKVPattern.FindStringSubmatch(obj)
		mc := reKVColor.FindStringSubmatch(obj)
		if len(mp) != 2 || len(mc) != 2 {
			continue
		}
		patID, okP := normalizePatternID(mp[1])
		dye, okC := dyeByKeyOrNum(mc[1])
		if okP && okC {
			layers = append(layers, bannerLayer{Pattern: patID, Color: dye.ID})
		}
	}

	if baseColor == "white" && len(layers) == 0 && !reGiveBannerColor.MatchString(trimmed) {
		return "", nil, errors.New("未识别到 Minecraft 旗帜指令或图案标签")
	}
	return baseColor, layers, nil
}

// renderBanner10x16 renders base dye + stacked layers onto canonical 10x16 cape front.
func renderBanner10x16(baseColorID string, layers []bannerLayer) *image.NRGBA {
	canvas := image.NewNRGBA(image.Rect(0, 0, 10, 16))
	baseDye, ok := dyeByKeyOrNum(baseColorID)
	if !ok {
		baseDye = vanillaDyes[0]
	}
	for y := range 16 {
		for x := range 10 {
			canvas.SetNRGBA(x, y, baseDye.Color)
		}
	}
	for _, layer := range layers {
		patID, okP := normalizePatternID(layer.Pattern)
		dye, okC := dyeByKeyOrNum(layer.Color)
		if !okP || !okC {
			continue
		}
		applyBannerPatternLayer(canvas, patID, dye.Color)
	}
	return canvas
}

func blendCapePixel(dst *image.NRGBA, x, y int, c color.NRGBA, alpha float64) {
	if x < 0 || x >= 10 || y < 0 || y >= 16 || alpha <= 0 {
		return
	}
	alpha = min(1, alpha)
	dc := dst.NRGBAAt(x, y)
	r := uint8(min(255, max(0, math.Round(float64(c.R)*alpha+float64(dc.R)*(1-alpha)))))
	g := uint8(min(255, max(0, math.Round(float64(c.G)*alpha+float64(dc.G)*(1-alpha)))))
	b := uint8(min(255, max(0, math.Round(float64(c.B)*alpha+float64(dc.B)*(1-alpha)))))
	dst.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
}

func stampBitmapMask(dst *image.NRGBA, rows [16]string, c color.NRGBA) {
	for y := range 16 {
		row := rows[y]
		for x := 0; x < 10 && x < len(row); x++ {
			if row[x] == '#' {
				blendCapePixel(dst, x, y, c, 1)
			}
		}
	}
}

func applyBannerPatternLayer(dst *image.NRGBA, patternID string, col color.NRGBA) {
	for y := range 16 {
		for x := range 10 {
			alpha := 0.0
			switch patternID {
			case "border":
				if x == 0 || x == 9 || y == 0 || y == 15 {
					alpha = 1
				}
			case "curly_border":
				if (x == 0 || x == 9 || y == 0 || y == 15) || ((x == 1 || x == 8) && y%2 == 1) || ((y == 1 || y == 14) && x%2 == 1) {
					alpha = 1
				}
			case "stripe_top":
				if y < 4 {
					alpha = 1
				}
			case "stripe_bottom":
				if y >= 12 {
					alpha = 1
				}
			case "stripe_left":
				if x < 3 {
					alpha = 1
				}
			case "stripe_right":
				if x >= 7 {
					alpha = 1
				}
			case "stripe_center":
				if x >= 4 && x <= 5 {
					alpha = 1
				}
			case "stripe_middle":
				if y >= 6 && y <= 9 {
					alpha = 1
				}
			case "stripe_downright":
				fx := float64(x) / 9.0
				fy := float64(y) / 15.0
				if math.Abs(fx-fy) <= 0.16 {
					alpha = 1
				}
			case "stripe_downleft":
				fx := 1.0 - float64(x)/9.0
				fy := float64(y) / 15.0
				if math.Abs(fx-fy) <= 0.16 {
					alpha = 1
				}
			case "small_stripes":
				if x%2 == 0 {
					alpha = 1
				}
			case "cross":
				fx1 := float64(x) / 9.0
				fx2 := 1.0 - fx1
				fy := float64(y) / 15.0
				if math.Abs(fx1-fy) <= 0.16 || math.Abs(fx2-fy) <= 0.16 {
					alpha = 1
				}
			case "straight_cross":
				if (x >= 4 && x <= 5) || (y >= 6 && y <= 8) {
					alpha = 1
				}
			case "diagonal_left":
				if float64(x)/9.0+float64(y)/15.0 <= 1.02 {
					alpha = 1
				}
			case "diagonal_right":
				if float64(x)/9.0 >= float64(y)/15.0 {
					alpha = 1
				}
			case "diagonal_up_left":
				if float64(x)/9.0 <= float64(y)/15.0 {
					alpha = 1
				}
			case "diagonal_up_right":
				if float64(x)/9.0+float64(y)/15.0 >= 0.98 {
					alpha = 1
				}
			case "half_horizontal":
				if y < 8 {
					alpha = 1
				}
			case "half_horizontal_bottom":
				if y >= 8 {
					alpha = 1
				}
			case "half_vertical":
				if x < 5 {
					alpha = 1
				}
			case "half_vertical_right":
				if x >= 5 {
					alpha = 1
				}
			case "square_top_left":
				if x < 4 && y < 6 {
					alpha = 1
				}
			case "square_top_right":
				if x >= 6 && y < 6 {
					alpha = 1
				}
			case "square_bottom_left":
				if x < 4 && y >= 10 {
					alpha = 1
				}
			case "square_bottom_right":
				if x >= 6 && y >= 10 {
					alpha = 1
				}
			case "triangle_bottom":
				dist := math.Abs(float64(x) - 4.5)
				if y >= 10+int(math.Round(dist*1.1)) {
					alpha = 1
				}
			case "triangle_top":
				dist := math.Abs(float64(x) - 4.5)
				if y <= 5-int(math.Round(dist*1.1)) {
					alpha = 1
				}
			case "triangles_bottom":
				if y >= 13+(x%2) || (y == 14 && x%2 == 1) {
					alpha = 1
				}
			case "triangles_top":
				if y <= 2-(x%2) {
					alpha = 1
				}
			case "gradient":
				alpha = max(0, 1.0-float64(y)/15.0)
			case "gradient_up":
				alpha = max(0, float64(y)/15.0)
			case "bricks":
				row := y / 3
				offset := 0
				if row%2 == 1 {
					offset = 2
				}
				if y%3 != 2 && (x+offset)%4 != 0 {
					alpha = 1
				}
			case "circle":
				dx := float64(x) - 4.5
				dy := (float64(y) - 7.5) * 0.78
				if dx*dx+dy*dy <= 7.8 {
					alpha = 1
				}
			case "rhombus":
				dx := math.Abs(float64(x)-4.5) / 4.2
				dy := math.Abs(float64(y)-7.5) / 6.2
				if dx+dy <= 1.0 {
					alpha = 1
				}
			}
			if alpha > 0 {
				blendCapePixel(dst, x, y, col, alpha)
			}
		}
	}

	switch patternID {
	case "creeper":
		stampBitmapMask(dst, [16]string{
			"..........", "..........", "..........",
			".###..###.", ".###..###.", ".###..###.",
			"....##....", "...####...", "...####...",
			"...#..#...", "...#..#...", "..........",
			"..........", "..........", "..........", "..........",
		}, col)
	case "skull":
		stampBitmapMask(dst, [16]string{
			"..........", "..........", "..######..",
			".########.", ".##.##.##.", ".########.",
			"..##..##..", "..######..", "...####...",
			"...#..#...", "..#.##.#..", "..........",
			"..........", "..........", "..........", "..........",
		}, col)
	case "flower":
		stampBitmapMask(dst, [16]string{
			"..........", "..........", "....##....",
			"..#.##.#..", ".########.", ".###..###.",
			".###..###.", ".########.", "..#.##.#..",
			"....##....", "....##....", "..........",
			"..........", "..........", "..........", "..........",
		}, col)
	case "mojang":
		stampBitmapMask(dst, [16]string{
			"..........", "..........", "....###...",
			"..######..", ".##....##.", ".##..####.",
			".##..####.", ".###..###.", "..######..",
			"...###....", "..........", "..........",
			"..........", "..........", "..........", "..........",
		}, col)
	case "globe":
		stampBitmapMask(dst, [16]string{
			"..........", "..........", "...####...",
			".###..###.", ".#.#..#.#.", ".########.",
			".#.#..#.#.", ".#.#..#.#.", ".########.",
			"..######..", "...####...", "..........",
			"..........", "..........", "..........", "..........",
		}, col)
	case "piglin":
		stampBitmapMask(dst, [16]string{
			"..........", "..........", "..........",
			"..######..", ".########.", ".#..##..#.",
			".#..##..#.", ".########.", "..######..",
			"..........", "..........", "..........",
			"..........", "..........", "..........", "..........",
		}, col)
	}
}
