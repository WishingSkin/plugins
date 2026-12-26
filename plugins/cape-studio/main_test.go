package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

func TestPresetsAndBannerParsingFormats(t *testing.T) {
	preRespAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "GET",
		Path:      "/presets",
		Principal: sdk.Principal{ID: 1},
	})
	if err != nil {
		t.Fatalf("/presets error: %v", err)
	}
	preResp := preRespAny.(sdk.RuntimeResponse)
	if preResp.Status != 200 {
		t.Fatalf("status=%d", preResp.Status)
	}
	var presets struct {
		Dyes     []dyeColorInfo      `json:"dyes"`
		Patterns []bannerPatternInfo `json:"patterns"`
		Emblems  []emblemPreset      `json:"emblems"`
	}
	_ = json.Unmarshal(preResp.Body, &presets)
	if len(presets.Dyes) != 16 || len(presets.Patterns) != 42 || len(presets.Emblems) < 8 {
		t.Fatalf("unexpected presets counts dyes=%d patterns=%d emblems=%d", len(presets.Dyes), len(presets.Patterns), len(presets.Emblems))
	}
	// Verify every pattern ships a non-empty PNG thumbnail and official Wiki 32 loom / 10 item split
	loomCount, itemCount := 0, 0
	for _, p := range presets.Patterns {
		if p.PreviewBase64 == "" {
			t.Fatalf("pattern %s missing previewBase64", p.ID)
		}
		if p.Category == "item" {
			itemCount++
		} else {
			loomCount++
		}
	}
	if loomCount != 32 || itemCount != 10 {
		t.Fatalf("unexpected category split loom=%d item=%d", loomCount, itemCount)
	}

	for _, tc := range []struct {
		name      string
		command   string
		wantBase  string
		wantCount int
		wantFirst string
	}{
		{
			name:      "mc_1_20_5_data_components",
			command:   `/give @p minecraft:red_banner[minecraft:banner_patterns=[{pattern:"minecraft:creeper",color:"yellow"},{pattern:"border",color:"black"}]]`,
			wantBase:  "red",
			wantCount: 2,
			wantFirst: "creeper",
		},
		{
			name:      "mc_1_21_flow_and_guster",
			command:   `/give @p minecraft:cyan_banner[minecraft:banner_patterns=[{pattern:"minecraft:flow",color:"white"},{pattern:"guster",color:"light_gray"}]]`,
			wantBase:  "cyan",
			wantCount: 2,
			wantFirst: "flow",
		},
		{
			name:      "legacy_block_entity_tag_numeric_color_silver_alias",
			command:   `/give @p silver_banner{BlockEntityTag:{Patterns:[{Pattern:"bo",Color:4},{Pattern:"moj",Color:0}]}} 1`,
			wantBase:  "light_gray",
			wantCount: 2,
			wantFirst: "border",
		},
		{
			name:      "shorthand_with_alias",
			command:   `purple:square_cross-magenta,skull-white,chevron-yellow`,
			wantBase:  "purple",
			wantCount: 3,
			wantFirst: "straight_cross",
		},
		{
			name:      "needcoolshoes_url",
			command:   `https://www.needcoolshoes.com/banner?=epflwabo`,
			wantBase:  "blue",
			wantCount: 2,
			wantFirst: "flow",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqBody, _ := json.Marshal(map[string]string{"command": tc.command})
			respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
				Kind:      "route",
				Method:    "POST",
				Path:      "/parse-banner",
				Body:      reqBody,
				Principal: sdk.Principal{ID: 1},
			})
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			resp := respAny.(sdk.RuntimeResponse)
			if resp.Status != 200 {
				t.Fatalf("status=%d body=%s", resp.Status, resp.Body)
			}
			var out struct {
				BaseColor string        `json:"baseColor"`
				Layers    []bannerLayer `json:"layers"`
			}
			_ = json.Unmarshal(resp.Body, &out)
			if out.BaseColor != tc.wantBase || len(out.Layers) != tc.wantCount || out.Layers[0].Pattern != tc.wantFirst {
				t.Fatalf("got base=%s layers=%+v", out.BaseColor, out.Layers)
			}
		})
	}
}

func TestBannerGeometryAndExactDyeColors(t *testing.T) {
	whiteDye, _ := dyeByKeyOrNum("white")
	blackDye, _ := dyeByKeyOrNum("black")

	// square_top_left per Wiki: x=0..8,y=0..12 solid; x=9,y=0..13 and y=13,x=0..9 at 0.75; outside white
	img := renderBanner20x40("white", []bannerLayer{{Pattern: "square_top_left", Color: "black"}}, false)
	for y := range 40 {
		for x := range 20 {
			got := img.NRGBAAt(x, y)
			if x <= 8 && y <= 12 {
				if got != blackDye.Color {
					t.Fatalf("square_top_left solid (%d,%d)=%v want %v", x, y, got, blackDye.Color)
				}
			} else if x <= 9 && y <= 13 {
				if got == whiteDye.Color || got == blackDye.Color {
					t.Fatalf("square_top_left edge (%d,%d)=%v expected blended", x, y, got)
				}
			} else if got != whiteDye.Color {
				t.Fatalf("square_top_left outside (%d,%d)=%v want %v", x, y, got, whiteDye.Color)
			}
		}
	}

	// small_stripes per Wiki: solid cores at {2,7,12,17}, soft edges at {1,3,6,8,11,13,16,18}, untouched white elsewhere
	stripes := renderBanner20x40("white", []bannerLayer{{Pattern: "small_stripes", Color: "black"}}, false)
	for x := range 20 {
		got := stripes.NRGBAAt(x, 20)
		switch x {
		case 2, 7, 12, 17:
			if got != blackDye.Color {
				t.Fatalf("small_stripes core x=%d got=%v want=%v", x, got, blackDye.Color)
			}
		case 1, 3, 6, 8, 11, 13, 16, 18:
			if got == whiteDye.Color || got == blackDye.Color {
				t.Fatalf("small_stripes edge x=%d got=%v expected blended", x, got)
			}
		default:
			if got != whiteDye.Color {
				t.Fatalf("small_stripes gap x=%d got=%v want=%v", x, got, whiteDye.Color)
			}
		}
	}

	// triangle_top reaches y=19 with blended tip at x=9..10
	tri := renderBanner20x40("white", []bannerLayer{{Pattern: "triangle_top", Color: "black"}}, false)
	if tri.NRGBAAt(9, 19) == whiteDye.Color || tri.NRGBAAt(10, 19) == whiteDye.Color {
		t.Fatalf("triangle_top tip at y=19 should be tinted")
	}

	// piglin snout has hollow nostril interior: (2,16)=black, (6,19)=black, (4,19)=white
	pig := renderBanner20x40("white", []bannerLayer{{Pattern: "piglin", Color: "black"}}, false)
	if pig.NRGBAAt(2, 16) != blackDye.Color || pig.NRGBAAt(6, 19) != blackDye.Color || pig.NRGBAAt(4, 19) != whiteDye.Color {
		t.Fatalf("piglin snout mismatch: (2,16)=%v (6,19)=%v (4,19)=%v", pig.NRGBAAt(2, 16), pig.NRGBAAt(6, 19), pig.NRGBAAt(4, 19))
	}

	// Wiki short codes: diagonal_right=rud, diagonal_up_right=rd (+ round-trip legacy NBT)
	diagLayers := []bannerLayer{
		{Pattern: "diagonal_right", Color: "red"},
		{Pattern: "diagonal_up_right", Color: "yellow"},
	}
	diag121, diagLegacy := formatBannerGiveCommands("white", diagLayers)
	if !strings.Contains(diagLegacy, `Pattern:"rud"`) || !strings.Contains(diagLegacy, `Pattern:"rd"`) {
		t.Fatalf("unexpected diagonal shortCodes in legacy cmd: %s", diagLegacy)
	}
	if _, parsedDiag, err := parseBannerCommand(diagLegacy); err != nil || len(parsedDiag) != 2 || parsedDiag[0].Pattern != "diagonal_right" || parsedDiag[1].Pattern != "diagonal_up_right" {
		t.Fatalf("legacy diagonal round-trip failed: err=%v parsed=%+v (121=%s)", err, parsedDiag, diag121)
	}

	// Bidirectional /give formatting + round-trip
	layers := []bannerLayer{
		{Pattern: "border", Color: "yellow"},
		{Pattern: "flow", Color: "white"},
		{Pattern: "guster", Color: "cyan"},
	}
	cmd121, cmdLegacy := formatBannerGiveCommands("blue", layers)
	if !strings.Contains(cmd121, `"minecraft:flow"`) || !strings.Contains(cmd121, `"minecraft:guster"`) {
		t.Fatalf("cmd121 missing 1.21 patterns: %s", cmd121)
	}
	if strings.Contains(cmdLegacy, "flw") || strings.Contains(cmdLegacy, "gus") {
		t.Fatalf("cmdLegacy must exclude 1.21 patterns: %s", cmdLegacy)
	}
	base, parsed, err := parseBannerCommand(cmd121)
	if err != nil || base != "blue" || len(parsed) != 3 || parsed[1].Pattern != "flow" {
		t.Fatalf("round-trip failed: err=%v base=%s parsed=%+v", err, base, parsed)
	}
}

func TestCapeRenderBannerAndGradientBayerAllResolutions(t *testing.T) {
	clothFalse := false
	for _, tc := range []struct {
		name    string
		payload map[string]any
		wantW   int
		wantH   int
	}{
		{
			name: "banner_64x32_exact_rgb_no_cloth",
			payload: map[string]any{
				"mode":         "banner",
				"resolution":   "64x32",
				"baseColor":    "blue",
				"clothTexture": clothFalse,
				"layers": []bannerLayer{
					{Pattern: "gradient_up", Color: "cyan"},
					{Pattern: "border", Color: "yellow"},
					{Pattern: "flow", Color: "white"},
				},
			},
			wantW: 64,
			wantH: 32,
		},
		{
			name: "gradient_bayer_emblem_128x64",
			payload: map[string]any{
				"mode":        "gradient_emblem",
				"resolution":  "128x64",
				"colorTop":    "#2563eb",
				"colorBottom": "#0f172a",
				"direction":   "diagonal",
				"bayerDither": true,
				"borderStyle": "double",
				"borderColor": "#facc15",
				"emblem":      "crown",
				"emblemColor": "#f8fafc",
			},
			wantW: 128,
			wantH: 64,
		},
		{
			name: "gradient_256x128",
			payload: map[string]any{
				"mode":        "gradient_emblem",
				"resolution":  "256x128",
				"colorTop":    "#b91c1c",
				"colorBottom": "#450a0a",
				"bayerDither": true,
				"borderStyle": "corner",
				"borderColor": "#fbbf24",
				"emblem":      "flame",
				"emblemColor": "#fef3c7",
			},
			wantW: 256,
			wantH: 128,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqBody, _ := json.Marshal(tc.payload)
			respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
				Kind:      "route",
				Method:    "POST",
				Path:      "/render",
				Body:      reqBody,
				Principal: sdk.Principal{ID: 1},
			})
			if err != nil {
				t.Fatalf("/render error: %v", err)
			}
			resp := respAny.(sdk.RuntimeResponse)
			if resp.Status != 200 {
				t.Fatalf("status=%d body=%s", resp.Status, resp.Body)
			}
			var out struct {
				Width               int    `json:"width"`
				Height              int    `json:"height"`
				PNGBase64           string `json:"pngBase64"`
				BannerPreviewBase64 string `json:"bannerPreviewBase64"`
				CapePreviewBase64   string `json:"capePreviewBase64"`
				ElytraPreview       string `json:"elytraPreviewBase64"`
				GiveCommand121      string `json:"giveCommand121"`
				GiveCommandLegacy   string `json:"giveCommandLegacy"`
			}
			_ = json.Unmarshal(resp.Body, &out)
			if out.Width != tc.wantW || out.Height != tc.wantH || out.CapePreviewBase64 == "" || out.ElytraPreview == "" {
				t.Fatalf("unexpected metadata: %dx%d previews empty=%v/%v", out.Width, out.Height, out.CapePreviewBase64 == "", out.ElytraPreview == "")
			}
			if tc.payload["mode"] == "banner" && (out.GiveCommand121 == "" || out.GiveCommandLegacy == "" || out.BannerPreviewBase64 == "") {
				t.Fatalf("expected give commands and bannerPreviewBase64 in banner mode")
			}
			raw, _ := base64.StdEncoding.DecodeString(out.PNGBase64)
			img, err := skinpng.DecodePNG(raw)
			if err != nil {
				t.Fatalf("decode png: %v", err)
			}
			if img.Bounds().Dx() != tc.wantW || img.Bounds().Dy() != tc.wantH {
				t.Fatalf("decoded bounds=%v, want %dx%d", img.Bounds(), tc.wantW, tc.wantH)
			}
			s := tc.wantW / 64
			if img.NRGBAAt(2*s, 2*s).A != 255 {
				t.Fatalf("cape front pixel transparent")
			}
			// Verify official Mojang Elytra UV silhouette:
			// uvFront underside (24..33, 2..21) stays 100% transparent
			for y := 2 * s; y < 22*s; y++ {
				for x := 24 * s; x < 34*s; x++ {
					if img.NRGBAAt(x, y).A != 0 {
						t.Fatalf("expected transparent Elytra underside at (%d,%d), got alpha=%d", x, y, img.NRGBAAt(x, y).A)
					}
				}
			}
			// uvBack outer visible wing face (36..45, 2..21) matches exact cut corners + left outer rim
			if img.NRGBAAt(36*s, 2*s).A != 255 || img.NRGBAAt(45*s, 2*s).A != 0 ||
				img.NRGBAAt(36*s, 21*s).A != 0 || img.NRGBAAt(45*s, 21*s).A != 255 ||
				img.NRGBAAt(22*s, 12*s).A != 255 {
				t.Fatalf("Elytra UV silhouette mismatch: (36,2)=%d (45,2)=%d (36,21)=%d (45,21)=%d (22,12)=%d",
					img.NRGBAAt(36*s, 2*s).A, img.NRGBAAt(45*s, 2*s).A, img.NRGBAAt(36*s, 21*s).A, img.NRGBAAt(45*s, 21*s).A, img.NRGBAAt(22*s, 12*s).A)
			}
			// Verify 2D twin-wing Elytra preview is non-empty and symmetrical across both halves
			epRaw, _ := base64.StdEncoding.DecodeString(out.ElytraPreview)
			epImg, err := skinpng.DecodePNG(epRaw)
			if err != nil {
				t.Fatalf("decode elytra preview png: %v", err)
			}
			ew, eh := epImg.Bounds().Dx(), epImg.Bounds().Dy()
			leftOpaque, rightOpaque := 0, 0
			for y := range eh {
				for x := range ew / 2 {
					if epImg.NRGBAAt(x, y).A == 255 {
						leftOpaque++
					}
					if epImg.NRGBAAt(ew-1-x, y).A == 255 {
						rightOpaque++
					}
				}
			}
			if leftOpaque == 0 || leftOpaque != rightOpaque {
				t.Fatalf("expected non-empty symmetrical Elytra preview, left=%d right=%d", leftOpaque, rightOpaque)
			}
		})
	}
}

func TestBannerMaxLayersLimit(t *testing.T) {
	makeLayers := func(n int) []bannerLayer {
		out := make([]bannerLayer, n)
		for i := range n {
			out[i] = bannerLayer{Pattern: "border", Color: "black"}
		}
		return out
	}

	// /render allows 16 layers and rejects 17 layers with 400.
	okBody, _ := json.Marshal(map[string]any{
		"mode":      "banner",
		"baseColor": "white",
		"layers":    makeLayers(16),
	})
	okRespAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/render", Body: okBody, Principal: sdk.Principal{ID: 1},
	})
	if err != nil || okRespAny.(sdk.RuntimeResponse).Status != 200 {
		t.Fatalf("expected 16 layers to render 200, got err=%v resp=%+v", err, okRespAny)
	}

	overBody, _ := json.Marshal(map[string]any{
		"mode":      "banner",
		"baseColor": "white",
		"layers":    makeLayers(17),
	})
	overRespAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/render", Body: overBody, Principal: sdk.Principal{ID: 1},
	})
	if err != nil {
		t.Fatalf("/render 17 layers err=%v", err)
	}
	overResp := overRespAny.(sdk.RuntimeResponse)
	if overResp.Status != 400 || !strings.Contains(string(overResp.Body), "16") {
		t.Fatalf("expected 400 with 16-layer message, got status=%d body=%s", overResp.Status, string(overResp.Body))
	}

	// /parse-banner: 16 layers pass and 17 layers rejected across shorthand, /give 1.21, legacy NBT, and NeedCoolShoes URL.
	shorthand16 := "blue:" + strings.TrimSuffix(strings.Repeat("border-white,", 16), ",")
	shorthand17 := "blue:" + strings.TrimSuffix(strings.Repeat("border-white,", 17), ",")
	comp16 := `/give @p minecraft:blue_banner[minecraft:banner_patterns=[` + strings.TrimSuffix(strings.Repeat(`{pattern:"border",color:"white"},`, 16), ",") + `]]`
	comp17 := `/give @p minecraft:blue_banner[minecraft:banner_patterns=[` + strings.TrimSuffix(strings.Repeat(`{pattern:"border",color:"white"},`, 17), ",") + `]]`
	ncs16 := "https://www.needcoolshoes.com/banner?=e" + strings.Repeat("pbo", 16)
	ncs17 := "https://www.needcoolshoes.com/banner?=e" + strings.Repeat("pbo", 17)

	for _, tc := range []struct {
		name       string
		cmd        string
		wantStatus int
	}{
		{"shorthand_16", shorthand16, 200},
		{"shorthand_17", shorthand17, 400},
		{"give121_16", comp16, 200},
		{"give121_17", comp17, 400},
		{"ncs_16", ncs16, 200},
		{"ncs_17", ncs17, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqBody, _ := json.Marshal(map[string]string{"command": tc.cmd})
			respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
				Kind: "route", Method: "POST", Path: "/parse-banner", Body: reqBody, Principal: sdk.Principal{ID: 1},
			})
			if err != nil {
				t.Fatalf("parse error: %v", err)
			}
			rt := respAny.(sdk.RuntimeResponse)
			if rt.Status != tc.wantStatus {
				t.Fatalf("%s: expected status %d, got %d body=%s", tc.name, tc.wantStatus, rt.Status, string(rt.Body))
			}
		})
	}
}
