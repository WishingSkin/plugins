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
	// Verify every pattern ships a non-empty PNG thumbnail and 34 loom / 8 item split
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
	if loomCount != 34 || itemCount != 8 {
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

	// square_top_left must cover exact 10x10 top-left quadrant on 20x40 banner
	img := renderBanner20x40("white", []bannerLayer{{Pattern: "square_top_left", Color: "black"}}, false)
	for y := range 40 {
		for x := range 20 {
			got := img.NRGBAAt(x, y)
			want := whiteDye.Color
			if x < 10 && y < 10 {
				want = blackDye.Color
			}
			if got != want {
				t.Fatalf("square_top_left (%d,%d)=%v want %v", x, y, got, want)
			}
		}
	}

	// small_stripes must be 4 symmetric 2px vertical stripes at x={0..1,6..7,12..13,18..19}
	stripes := renderBanner20x40("white", []bannerLayer{{Pattern: "small_stripes", Color: "black"}}, false)
	for x := range 20 {
		got := stripes.NRGBAAt(x, 20)
		isStripe := x < 2 || (x >= 6 && x <= 7) || (x >= 12 && x <= 13) || x >= 18
		want := whiteDye.Color
		if isStripe {
			want = blackDye.Color
		}
		if got != want {
			t.Fatalf("small_stripes x=%d got=%v want=%v", x, got, want)
		}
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
				Width             int    `json:"width"`
				Height            int    `json:"height"`
				PNGBase64         string `json:"pngBase64"`
				CapePreviewBase64 string `json:"capePreviewBase64"`
				ElytraPreview     string `json:"elytraPreviewBase64"`
				GiveCommand121    string `json:"giveCommand121"`
				GiveCommandLegacy string `json:"giveCommandLegacy"`
			}
			_ = json.Unmarshal(resp.Body, &out)
			if out.Width != tc.wantW || out.Height != tc.wantH || out.CapePreviewBase64 == "" || out.ElytraPreview == "" {
				t.Fatalf("unexpected metadata: %dx%d previews empty=%v/%v", out.Width, out.Height, out.CapePreviewBase64 == "", out.ElytraPreview == "")
			}
			if tc.payload["mode"] == "banner" && (out.GiveCommand121 == "" || out.GiveCommandLegacy == "") {
				t.Fatalf("expected give commands in banner mode")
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
			elytraFound := false
			for y := 2 * s; y < 20*s && !elytraFound; y++ {
				for x := 24 * s; x < 34*s; x++ {
					if img.NRGBAAt(x, y).A == 255 {
						elytraFound = true
						break
					}
				}
			}
			if !elytraFound {
				t.Fatalf("expected non-empty elytra wing pixels")
			}
		})
	}
}
