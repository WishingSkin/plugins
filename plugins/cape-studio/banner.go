package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/WishingSkin/plugins/shared/skinpng"
)

type dyeColorInfo struct {
	ID    string      `json:"id"`
	Label string      `json:"label"`
	Hex   string      `json:"hex"`
	NumID int         `json:"numId"`
	Color color.NRGBA `json:"-"`
}

type bannerPatternInfo struct {
	ID            string `json:"id"`
	ShortCode     string `json:"shortCode"`
	Label         string `json:"label"`
	Category      string `json:"category"` // "loom" | "item"
	PreviewBase64 string `json:"previewBase64,omitempty"`
}

type bannerLayer struct {
	Pattern string `json:"pattern"`
	Color   string `json:"color"`
}

// Official Java Edition 1.14–1.21+ DyeColor.textureDiffuseColor ordered to match the Loom grid.
// NumID preserves legacy 1.12 numeric wool/banner color IDs (0=white .. 15=black).
var vanillaDyes = []dyeColorInfo{
	{ID: "white", Label: "白色", Hex: "#F9FFFE", NumID: 0, Color: color.NRGBA{249, 255, 254, 255}},
	{ID: "light_gray", Label: "淡灰色", Hex: "#9D9D97", NumID: 8, Color: color.NRGBA{157, 157, 151, 255}},
	{ID: "gray", Label: "灰色", Hex: "#474F52", NumID: 7, Color: color.NRGBA{71, 79, 82, 255}},
	{ID: "black", Label: "黑色", Hex: "#1D1D21", NumID: 15, Color: color.NRGBA{29, 29, 33, 255}},
	{ID: "brown", Label: "棕色", Hex: "#835432", NumID: 12, Color: color.NRGBA{131, 84, 50, 255}},
	{ID: "red", Label: "红色", Hex: "#B02E26", NumID: 14, Color: color.NRGBA{176, 46, 38, 255}},
	{ID: "orange", Label: "橙色", Hex: "#F9801D", NumID: 1, Color: color.NRGBA{249, 128, 29, 255}},
	{ID: "yellow", Label: "黄色", Hex: "#FED83D", NumID: 4, Color: color.NRGBA{254, 216, 61, 255}},
	{ID: "lime", Label: "黄绿色", Hex: "#80C71F", NumID: 5, Color: color.NRGBA{128, 199, 31, 255}},
	{ID: "green", Label: "绿色", Hex: "#5E7C16", NumID: 13, Color: color.NRGBA{94, 124, 22, 255}},
	{ID: "cyan", Label: "青色", Hex: "#169C9C", NumID: 9, Color: color.NRGBA{22, 156, 156, 255}},
	{ID: "light_blue", Label: "淡蓝色", Hex: "#3AB3DA", NumID: 3, Color: color.NRGBA{58, 179, 218, 255}},
	{ID: "blue", Label: "蓝色", Hex: "#3C44AA", NumID: 11, Color: color.NRGBA{60, 68, 170, 255}},
	{ID: "purple", Label: "紫色", Hex: "#8932B8", NumID: 10, Color: color.NRGBA{137, 50, 184, 255}},
	{ID: "magenta", Label: "品红色", Hex: "#C74EBD", NumID: 2, Color: color.NRGBA{199, 78, 189, 255}},
	{ID: "pink", Label: "粉红色", Hex: "#F38BAA", NumID: 6, Color: color.NRGBA{243, 139, 170, 255}},
}

// Official Java Edition 1.21+ 42 addable banner patterns (34 loom + 8 item-unlocked).
var vanillaPatterns = []bannerPatternInfo{
	{ID: "border", ShortCode: "bo", Label: "边框", Category: "loom"},
	{ID: "curly_border", ShortCode: "cbo", Label: "锯齿边框", Category: "loom"},
	{ID: "stripe_top", ShortCode: "ts", Label: "顶部横条", Category: "loom"},
	{ID: "stripe_bottom", ShortCode: "bs", Label: "底部横条", Category: "loom"},
	{ID: "stripe_left", ShortCode: "ls", Label: "左侧竖条", Category: "loom"},
	{ID: "stripe_right", ShortCode: "rs", Label: "右侧竖条", Category: "loom"},
	{ID: "stripe_center", ShortCode: "cs", Label: "中轴竖条", Category: "loom"},
	{ID: "stripe_middle", ShortCode: "ms", Label: "居中横条", Category: "loom"},
	{ID: "stripe_downright", ShortCode: "drs", Label: "左上至右下斜条", Category: "loom"},
	{ID: "stripe_downleft", ShortCode: "dls", Label: "右上至左下斜条", Category: "loom"},
	{ID: "small_stripes", ShortCode: "ss", Label: "细竖条纹", Category: "loom"},
	{ID: "cross", ShortCode: "cr", Label: "斜十字", Category: "loom"},
	{ID: "straight_cross", ShortCode: "sc", Label: "正十字", Category: "loom"},
	{ID: "diagonal_left", ShortCode: "ld", Label: "左上斜分", Category: "loom"},
	{ID: "diagonal_right", ShortCode: "rd", Label: "右上斜分", Category: "loom"},
	{ID: "diagonal_up_left", ShortCode: "lud", Label: "左下斜分", Category: "loom"},
	{ID: "diagonal_up_right", ShortCode: "rud", Label: "右下斜分", Category: "loom"},
	{ID: "half_horizontal", ShortCode: "hh", Label: "上半平分", Category: "loom"},
	{ID: "half_horizontal_bottom", ShortCode: "hhb", Label: "下半平分", Category: "loom"},
	{ID: "half_vertical", ShortCode: "vh", Label: "左半平分", Category: "loom"},
	{ID: "half_vertical_right", ShortCode: "vhr", Label: "右半平分", Category: "loom"},
	{ID: "square_top_left", ShortCode: "tl", Label: "左上角方块", Category: "loom"},
	{ID: "square_top_right", ShortCode: "tr", Label: "右上角方块", Category: "loom"},
	{ID: "square_bottom_left", ShortCode: "bl", Label: "左下角方块", Category: "loom"},
	{ID: "square_bottom_right", ShortCode: "br", Label: "右下角方块", Category: "loom"},
	{ID: "triangle_bottom", ShortCode: "bt", Label: "底部三角", Category: "loom"},
	{ID: "triangle_top", ShortCode: "tt", Label: "顶部三角", Category: "loom"},
	{ID: "triangles_bottom", ShortCode: "bts", Label: "底部锯齿", Category: "loom"},
	{ID: "triangles_top", ShortCode: "tts", Label: "顶部锯齿", Category: "loom"},
	{ID: "gradient", ShortCode: "gra", Label: "顶部渐变", Category: "loom"},
	{ID: "gradient_up", ShortCode: "gru", Label: "底部渐变", Category: "loom"},
	{ID: "bricks", ShortCode: "bri", Label: "砖墙纹理", Category: "loom"},
	{ID: "circle", ShortCode: "mc", Label: "圆形徽章", Category: "loom"},
	{ID: "rhombus", ShortCode: "mr", Label: "菱形徽章", Category: "loom"},
	{ID: "creeper", ShortCode: "cre", Label: "苦力怕", Category: "item"},
	{ID: "skull", ShortCode: "sku", Label: "骷髅", Category: "item"},
	{ID: "flower", ShortCode: "flo", Label: "花朵", Category: "item"},
	{ID: "mojang", ShortCode: "moj", Label: "Mojang 徽章", Category: "item"},
	{ID: "globe", ShortCode: "glb", Label: "地球", Category: "item"},
	{ID: "piglin", ShortCode: "pig", Label: "猪灵鼻纹", Category: "item"},
	{ID: "flow", ShortCode: "flw", Label: "涌流 (1.21)", Category: "item"},
	{ID: "guster", ShortCode: "gus", Label: "旋风 (1.21)", Category: "item"},
}

var patternAliases = map[string]string{
	"square_cross":        "straight_cross",
	"diagonal_down_left":  "diagonal_up_left",
	"diagonal_down_right": "diagonal_right",
	"chevron":             "triangle_bottom",
	"inverted_chevron":    "triangle_top",
}

var legacyOnlyExcluded = map[string]bool{
	"flow":   true,
	"guster": true,
}

var (
	patternPresetsOnce sync.Once
	patternPresetsList []bannerPatternInfo
)

func buildPatternPresets() []bannerPatternInfo {
	patternPresetsOnce.Do(func() {
		out := make([]bannerPatternInfo, len(vanillaPatterns))
		for i, p := range vanillaPatterns {
			img := renderBanner20x40("light_gray", []bannerLayer{{Pattern: p.ID, Color: "black"}}, false)
			pngBytes, _ := skinpng.EncodePNG(img)
			p.PreviewBase64 = base64.StdEncoding.EncodeToString(pngBytes)
			out[i] = p
		}
		patternPresetsList = out
	})
	copied := make([]bannerPatternInfo, len(patternPresetsList))
	copy(copied, patternPresetsList)
	return copied
}

func dyeByKeyOrNum(raw string) (dyeColorInfo, bool) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimPrefix(clean, "minecraft:")
	if clean == "silver" {
		clean = "light_gray"
	}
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

func patternInfoByID(raw string) (bannerPatternInfo, bool) {
	id, ok := normalizePatternID(raw)
	if !ok {
		return bannerPatternInfo{}, false
	}
	for _, p := range vanillaPatterns {
		if p.ID == id {
			return p, true
		}
	}
	return bannerPatternInfo{}, false
}

func normalizePatternID(raw string) (string, bool) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimPrefix(clean, "minecraft:")
	if mapped, ok := patternAliases[clean]; ok {
		clean = mapped
	}
	for _, p := range vanillaPatterns {
		if p.ID == clean || p.ShortCode == clean {
			return p.ID, true
		}
	}
	return "", false
}

func dyeByNeedCoolShoesChar(ch byte) (dyeColorInfo, bool) {
	if ch >= 'A' && ch <= 'P' {
		ch = ch + ('a' - 'A')
	}
	if ch < 'a' || ch > 'p' {
		return dyeColorInfo{}, false
	}
	// NeedCoolShoes uses a=black(15) .. p=white(0).
	numID := 15 - int(ch-'a')
	return dyeByKeyOrNum(strconv.Itoa(numID))
}

func parseNeedCoolShoesCode(code string) (string, []bannerLayer, bool) {
	s := strings.TrimSpace(code)
	if len(s) == 0 {
		return "", nil, false
	}
	baseDye, ok := dyeByNeedCoolShoesChar(s[0])
	if !ok {
		return "", nil, false
	}
	if len(s) == 1 {
		return baseDye.ID, nil, true
	}
	rest := strings.ToLower(s[1:])
	layers := make([]bannerLayer, 0, 16)
	pos := 0
	for pos < len(rest) && len(layers) < 16 {
		// Try <colorChar><3-char shortCode> then <colorChar><2-char shortCode>.
		dye, okC := dyeByNeedCoolShoesChar(rest[pos])
		if !okC {
			return "", nil, false
		}
		pos++
		matched := false
		for _, length := range []int{3, 2} {
			if pos+length <= len(rest) {
				if patID, okP := normalizePatternID(rest[pos : pos+length]); okP {
					layers = append(layers, bannerLayer{Pattern: patID, Color: dye.ID})
					pos += length
					matched = true
					break
				}
			}
		}
		if !matched {
			return "", nil, false
		}
	}
	if pos != len(rest) {
		return "", nil, false
	}
	return baseDye.ID, layers, true
}

func parseBannerShareURL(trimmed string) (string, []bannerLayer, bool, error) {
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", nil, false, nil
	}
	rawQuery := u.RawQuery
	if strings.HasPrefix(rawQuery, "=") {
		if base, layers, ok := parseNeedCoolShoesCode(rawQuery[1:]); ok {
			return base, layers, true, nil
		}
		return "", nil, true, errors.New("无法解析该旗帜分享链接中的图案编码")
	}
	q := u.Query()
	for _, key := range []string{"code", "patterns", "banner"} {
		val := strings.TrimSpace(q.Get(key))
		if val == "" {
			continue
		}
		if strings.Contains(val, ":") {
			base, layers, pErr := parseBannerShorthand(val)
			return base, layers, true, pErr
		}
		if base, layers, ok := parseNeedCoolShoesCode(val); ok {
			return base, layers, true, nil
		}
		// Comma-separated pattern-color list without base color
		base, layers, pErr := parseBannerShorthand("white:" + val)
		if pErr == nil {
			return base, layers, true, nil
		}
	}
	if strings.Contains(strings.ToLower(u.Host), "needcoolshoes") {
		return "", nil, true, errors.New("未在链接中找到有效的旗帜编码参数（如 ?=e...）")
	}
	return "", nil, false, nil
}

func parseBannerShorthand(trimmed string) (string, []bannerLayer, error) {
	parts := strings.SplitN(trimmed, ":", 2)
	d, ok := dyeByKeyOrNum(parts[0])
	if !ok {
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
	return d.ID, layers, nil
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
		return "", nil, errors.New("请输入旗帜 /give 指令、分享链接或简写序列")
	}

	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		base, layers, matched, err := parseBannerShareURL(trimmed)
		if matched {
			return base, layers, err
		}
	}

	baseColor := "white"
	if m := reGiveBannerColor.FindStringSubmatch(trimmed); len(m) == 2 {
		if d, ok := dyeByKeyOrNum(m[1]); ok {
			baseColor = d.ID
		}
	} else if !strings.Contains(trimmed, "{") && !strings.Contains(trimmed, "[") && strings.Contains(trimmed, ":") {
		return parseBannerShorthand(trimmed)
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
		return "", nil, errors.New("未识别到 Minecraft 旗帜指令、分享链接或图案标签")
	}
	return baseColor, layers, nil
}

// formatBannerGiveCommands returns bidirectional /give commands for MC 1.20.5–1.21+ and 1.13–1.20.4.
// Patterns introduced in 1.21 (flow, guster) are excluded from the legacy NBT command.
func formatBannerGiveCommands(baseColorID string, layers []bannerLayer) (cmd121, cmdLegacy string) {
	baseDye, ok := dyeByKeyOrNum(baseColorID)
	if !ok {
		baseDye = vanillaDyes[0]
	}
	compParts := make([]string, 0, len(layers))
	nbtParts := make([]string, 0, len(layers))
	for _, layer := range layers {
		pInfo, okP := patternInfoByID(layer.Pattern)
		dye, okC := dyeByKeyOrNum(layer.Color)
		if !okP || !okC {
			continue
		}
		compParts = append(compParts, fmt.Sprintf(`{pattern:"minecraft:%s",color:"%s"}`, pInfo.ID, dye.ID))
		if !legacyOnlyExcluded[pInfo.ID] {
			nbtParts = append(nbtParts, fmt.Sprintf(`{Pattern:"%s",Color:%d}`, pInfo.ShortCode, dye.NumID))
		}
	}
	if len(compParts) == 0 {
		cmd121 = fmt.Sprintf(`/give @p minecraft:%s_banner`, baseDye.ID)
	} else {
		cmd121 = fmt.Sprintf(`/give @p minecraft:%s_banner[minecraft:banner_patterns=[%s]]`, baseDye.ID, strings.Join(compParts, ","))
	}
	if len(nbtParts) == 0 {
		cmdLegacy = fmt.Sprintf(`/give @p minecraft:%s_banner 1`, baseDye.ID)
	} else {
		cmdLegacy = fmt.Sprintf(`/give @p minecraft:%s_banner{BlockEntityTag:{Patterns:[%s]}} 1`, baseDye.ID, strings.Join(nbtParts, ","))
	}
	return cmd121, cmdLegacy
}

const (
	bannerW = 20
	bannerH = 40
)

// renderBanner20x40 renders base dye + stacked layers on Minecraft's native 20x40 banner face grid.
func renderBanner20x40(baseColorID string, layers []bannerLayer, clothTexture bool) *image.NRGBA {
	canvas := image.NewNRGBA(image.Rect(0, 0, bannerW, bannerH))
	baseDye, ok := dyeByKeyOrNum(baseColorID)
	if !ok {
		baseDye = vanillaDyes[0]
	}
	for y := range bannerH {
		for x := range bannerW {
			canvas.SetNRGBA(x, y, baseDye.Color)
		}
	}
	for _, layer := range layers {
		patID, okP := normalizePatternID(layer.Pattern)
		dye, okC := dyeByKeyOrNum(layer.Color)
		if !okP || !okC {
			continue
		}
		applyBannerPatternLayer20x40(canvas, patID, dye.Color)
	}
	if clothTexture {
		applyClothWeave(canvas)
	}
	return canvas
}

// applyClothWeave modulates pixel brightness gently (0.93..1.0) to evoke vanilla wool banner cloth.
func applyClothWeave(img *image.NRGBA) {
	for y := range bannerH {
		for x := range bannerW {
			// Deterministic linen grain: subtle cross-hatch without heavy noise
			h := ((x*37 + y*17) ^ (x * y * 7)) & 7
			factor := 0.93 + float64(h)*0.01 // 0.93 .. 1.00
			if (x+y)%2 == 0 {
				factor = min(1.0, factor+0.01)
			}
			c := img.NRGBAAt(x, y)
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(min(255, max(0, math.Round(float64(c.R)*factor)))),
				G: uint8(min(255, max(0, math.Round(float64(c.G)*factor)))),
				B: uint8(min(255, max(0, math.Round(float64(c.B)*factor)))),
				A: 255,
			})
		}
	}
}

// renderBannerToCapeFront converts a 20x40 banner into the cape front region matching output resolution.
func renderBannerToCapeFront(baseColorID string, layers []bannerLayer, clothTexture bool, dstW int) *image.NRGBA {
	src := renderBanner20x40(baseColorID, layers, clothTexture)
	switch dstW {
	case 128:
		return downsampleBoxNRGBA(src, 20, 32)
	case 256:
		return skinpng.ScaleNearest(downsampleBoxNRGBA(src, 20, 32), 40, 64)
	default:
		return downsampleBoxNRGBA(src, 10, 16)
	}
}

func downsampleBoxNRGBA(src *image.NRGBA, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for dy := range dstH {
		y0 := (dy * sh) / dstH
		y1 := ((dy + 1) * sh) / dstH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for dx := range dstW {
			x0 := (dx * sw) / dstW
			x1 := ((dx + 1) * sw) / dstW
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var rSum, gSum, bSum, count float64
			for sy := y0; sy < y1 && sy < sh; sy++ {
				for sx := x0; sx < x1 && sx < sw; sx++ {
					c := src.NRGBAAt(sx, sy)
					rSum += float64(c.R)
					gSum += float64(c.G)
					bSum += float64(c.B)
					count++
				}
			}
			if count > 0 {
				dst.SetNRGBA(dx, dy, color.NRGBA{
					R: uint8(min(255, max(0, math.Round(rSum/count)))),
					G: uint8(min(255, max(0, math.Round(gSum/count)))),
					B: uint8(min(255, max(0, math.Round(bSum/count)))),
					A: 255,
				})
			}
		}
	}
	return dst
}

func blendBannerPixel(dst *image.NRGBA, x, y int, c color.NRGBA, alpha float64) {
	if x < 0 || x >= bannerW || y < 0 || y >= bannerH || alpha <= 0 {
		return
	}
	alpha = min(1, alpha)
	dc := dst.NRGBAAt(x, y)
	r := uint8(min(255, max(0, math.Round(float64(c.R)*alpha+float64(dc.R)*(1-alpha)))))
	g := uint8(min(255, max(0, math.Round(float64(c.G)*alpha+float64(dc.G)*(1-alpha)))))
	b := uint8(min(255, max(0, math.Round(float64(c.B)*alpha+float64(dc.B)*(1-alpha)))))
	dst.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
}

func stampMask20x40(dst *image.NRGBA, rows [bannerH]string, c color.NRGBA) {
	for y := range bannerH {
		row := rows[y]
		for x := 0; x < bannerW && x < len(row); x++ {
			if row[x] == '#' {
				blendBannerPixel(dst, x, y, c, 1)
			}
		}
	}
}

func stampCenteredRows20(dst *image.NRGBA, yOffset int, rows []string, c color.NRGBA) {
	for i, row := range rows {
		y := yOffset + i
		for x := 0; x < bannerW && x < len(row); x++ {
			if row[x] == '#' {
				blendBannerPixel(dst, x, y, c, 1)
			}
		}
	}
}

func applyBannerPatternLayer20x40(dst *image.NRGBA, patternID string, col color.NRGBA) {
	// Handle 3-peak crisp sawtooth rows first
	if patternID == "triangles_bottom" {
		stampCenteredRows20(dst, 34, []string{
			"...#.....##.....#...",
			"..###...####...###..",
			".#####.######.#####.",
			"####################",
			"####################",
			"####################",
		}, col)
		return
	}
	if patternID == "triangles_top" {
		stampCenteredRows20(dst, 0, []string{
			"####################",
			"####################",
			"####################",
			".#####.######.#####.",
			"..###...####...###..",
			"...#.....##.....#...",
		}, col)
		return
	}

	// Handle 8 official 20x40 totem bitmaps
	if rows, ok := totemBitmaps20x40[patternID]; ok {
		stampMask20x40(dst, rows, col)
		return
	}

	for y := range bannerH {
		for x := range bannerW {
			alpha := 0.0
			switch patternID {
			case "border":
				if x < 2 || x >= 18 || y < 2 || y >= 38 {
					alpha = 1
				}
			case "curly_border":
				ux := min(x, 19-x)
				uy := min(y, 39-y)
				if ux < 2 || uy < 2 ||
					(ux < 4 && uy < 4) ||
					(ux == 2 && uy%4 < 3) ||
					(ux == 3 && (uy%4 == 0 || uy%4 == 1)) ||
					(uy == 2 && ux%4 < 3) ||
					(uy == 3 && (ux%4 == 0 || ux%4 == 1)) {
					alpha = 1
				}
			case "stripe_top":
				if y < 10 {
					alpha = 1
				}
			case "stripe_bottom":
				if y >= 30 {
					alpha = 1
				}
			case "stripe_left":
				if x < 6 {
					alpha = 1
				}
			case "stripe_right":
				if x >= 14 {
					alpha = 1
				}
			case "stripe_center":
				if x >= 7 && x <= 12 {
					alpha = 1
				}
			case "stripe_middle":
				if y >= 17 && y <= 22 {
					alpha = 1
				}
			case "stripe_downright":
				if math.Abs(float64(y)-(float64(x)*39.0/19.0)) <= 4.5 {
					alpha = 1
				}
			case "stripe_downleft":
				mx := 19 - x
				if math.Abs(float64(y)-(float64(mx)*39.0/19.0)) <= 4.5 {
					alpha = 1
				}
			case "small_stripes":
				if x < 2 || (x >= 6 && x <= 7) || (x >= 12 && x <= 13) || x >= 18 {
					alpha = 1
				}
			case "cross":
				mx := 19 - x
				if math.Abs(float64(y)-(float64(x)*39.0/19.0)) <= 4.5 ||
					math.Abs(float64(y)-(float64(mx)*39.0/19.0)) <= 4.5 {
					alpha = 1
				}
			case "straight_cross":
				if (x >= 7 && x <= 12) || (y >= 17 && y <= 22) {
					alpha = 1
				}
			case "diagonal_left":
				if (float64(x)+0.5)+(float64(y)+0.5)*0.5 < 20.0 {
					alpha = 1
				}
			case "diagonal_right":
				if (float64(x)+0.5)*2.0 >= float64(y)+0.5 {
					alpha = 1
				}
			case "diagonal_up_left":
				if (float64(x)+0.5)*2.0 < float64(y)+0.5 {
					alpha = 1
				}
			case "diagonal_up_right":
				if (float64(x)+0.5)+(float64(y)+0.5)*0.5 >= 20.0 {
					alpha = 1
				}
			case "half_horizontal":
				if y < 20 {
					alpha = 1
				}
			case "half_horizontal_bottom":
				if y >= 20 {
					alpha = 1
				}
			case "half_vertical":
				if x < 10 {
					alpha = 1
				}
			case "half_vertical_right":
				if x >= 10 {
					alpha = 1
				}
			case "square_top_left":
				if x < 10 && y < 10 {
					alpha = 1
				}
			case "square_top_right":
				if x >= 10 && y < 10 {
					alpha = 1
				}
			case "square_bottom_left":
				if x < 10 && y >= 30 {
					alpha = 1
				}
			case "square_bottom_right":
				if x >= 10 && y >= 30 {
					alpha = 1
				}
			case "triangle_bottom":
				if y >= 30 && float64(y-30) >= math.Abs(float64(x)-9.5)-0.5 {
					alpha = 1
				}
			case "triangle_top":
				if y < 10 && float64(9-y) >= math.Abs(float64(x)-9.5)-0.5 {
					alpha = 1
				}
			case "gradient":
				if y < 30 {
					alpha = max(0, 1.0-float64(y)/30.0)
				}
			case "gradient_up":
				if y >= 10 {
					alpha = max(0, float64(y-10)/29.0)
				}
			case "bricks":
				row := y / 5
				offset := 0
				if row%2 == 1 {
					offset = 5
				}
				if y%5 != 4 && (x+offset)%10 != 9 {
					alpha = 1
				}
			case "circle":
				dx := float64(x) - 9.5
				dy := float64(y) - 19.5
				if dx*dx+dy*dy <= 26.0 {
					alpha = 1
				}
			case "rhombus":
				dx := math.Abs(float64(x)-9.5) / 6.5
				dy := math.Abs(float64(y)-19.5) / 10.5
				if dx+dy <= 1.0 {
					alpha = 1
				}
			}
			if alpha > 0 {
				blendBannerPixel(dst, x, y, col, alpha)
			}
		}
	}
}

// 8 official item-unlocked banner pattern bitmaps at exact 20x40 resolution.
var totemBitmaps20x40 = map[string][bannerH]string{
	"creeper": {
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
		"..######....######..",
		"..######....######..",
		"..######....######..",
		"..######....######..",
		"..######....######..",
		"..######....######..",
		"........####........",
		"........####........",
		"......########......",
		"......########......",
		"......########......",
		"......########......",
		"......###..###......",
		"......###..###......",
		"......##....##......",
		"......##....##......",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
	},
	"skull": {
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................",
		"......########......",
		"....############....",
		"...##############...",
		"..################..",
		"..################..",
		"..###...####...###..",
		"..###...####...###..",
		"..###...####...###..",
		"...######..######...",
		"...#####....#####...",
		"....####.##.####....",
		".....##########.....",
		"......########......",
		"......##.##.##......",
		"......##.##.##......",
		"....................",
		"...##..........##...",
		"..####........####..",
		"...####......####...",
		".....####..####.....",
		".......######.......",
		".....####..####.....",
		"...####......####...",
		"..####........####..",
		"...##..........##...",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
	},
	"flower": {
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"........####........",
		".......######.......",
		"....#..######..#....",
		"...###..####..###...",
		"..#####..##..#####..",
		"..######.##.######..",
		"...#####....#####...",
		"....###..##..###....",
		".......######.......",
		"......###..###......",
		".....####..####.....",
		".....####..####.....",
		"......###..###......",
		".......######.......",
		"....###..##..###....",
		"...#####....#####...",
		"..######.##.######..",
		"..#####..##..#####..",
		"...###..####..###...",
		"....#..######..#....",
		".......######.......",
		"........####........",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
	},
	"mojang": {
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
		".......######.......",
		".....##########.....",
		"...######..######...",
		"...####......####...",
		"..####........####..",
		"..###...####...###..",
		"..###..######..###..",
		"..###..###.##..###..",
		"..###..######..###..",
		"..###...####...###..",
		"..####...##...####..",
		"...####..##..####...",
		"...####......####...",
		"....#####..#####....",
		".....##########.....",
		".......######.......",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
	},
	"globe": {
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
		"......########......",
		"....####.##.####....",
		"...##..#.###...##...",
		"..###..######..###..",
		"..###.###..###.###..",
		"..##..###..###..##..",
		"..##.####..####.##..",
		"..##.####..####.##..",
		"..################..",
		"..####..####..####..",
		"..##...######...##..",
		"..##...######...##..",
		"..###.###..###.###..",
		"...###.##..##.###...",
		"....####.##.####....",
		"......########......",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
	},
	"piglin": {
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
		"....................",
		"....############....",
		"...##############...",
		"..################..",
		"..################..",
		"..##...######...##..",
		"..##...######...##..",
		"..##...######...##..",
		"..##...######...##..",
		"..##...######...##..",
		"..##...######...##..",
		"..################..",
		"..################..",
		"...##############...",
		"....############....",
		"....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
	},
	// Minecraft 1.21 Trial Chambers "Flow" swirling wind charge emblem.
	"flow": {
		"....................", "....................", "....................", "....................",
		"....................",
		".....####..####.....",
		"...##...####...##...",
		"..##..########..##..",
		"..##.##......##.##..",
		"...###...##...###...",
		".....###.##.###.....",
		"....####....####....",
		"..###..######..###..",
		".##..###....###..##.",
		".##.##...##...##.##.",
		"..###..######..###..",
		"...####..##..####...",
		".....####..####.....",
		"..#####..##..#####..",
		".##...###..###...##.",
		".##.##..####..##.##.",
		"..###.###..###.###..",
		"...####..##..####...",
		".....###.##.###.....",
		"....##..####..##....",
		"...##.##....##.##...",
		"...##..######..##...",
		"....###..##..###....",
		".....####..####.....",
		".......######.......",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
	},
	// Minecraft 1.21 Trial Chambers "Guster" Breeze face & vortex emblem.
	"guster": {
		"....................", "....................", "....................", "....................",
		"....................", "....................",
		"....############....",
		"..###..........###..",
		".##..###....###..##.",
		".##.#####..#####.##.",
		"..##.###.##.###.##..",
		"...##..######..##...",
		"..####........####..",
		"..##..########..##..",
		"...###..####..###...",
		"....####.##.####....",
		"......########......",
		"...#####....#####...",
		"..##...######...##..",
		"...###..####..###...",
		".....##########.....",
		"....##..####..##....",
		".....###....###.....",
		"......########......",
		".....##..##..##.....",
		"......###..###......",
		".......######.......",
		"........####........",
		".........##.........",
		"....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................", "....................", "....................",
		"....................", "....................",
	},
}
