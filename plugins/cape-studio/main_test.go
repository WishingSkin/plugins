package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	if len(presets.Dyes) != 16 || len(presets.Patterns) < 24 || len(presets.Emblems) < 8 {
		t.Fatalf("unexpected presets counts dyes=%d patterns=%d emblems=%d", len(presets.Dyes), len(presets.Patterns), len(presets.Emblems))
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
			name:      "legacy_block_entity_tag_numeric_color",
			command:   `/give @p blue_banner{BlockEntityTag:{Patterns:[{Pattern:"bo",Color:4},{Pattern:"moj",Color:0}]}} 1`,
			wantBase:  "blue",
			wantCount: 2,
			wantFirst: "border",
		},
		{
			name:      "shorthand",
			command:   `purple:gradient-magenta,skull-white,border-yellow`,
			wantBase:  "purple",
			wantCount: 3,
			wantFirst: "gradient",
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

func TestCapeRenderBannerAndGradientBayerAllResolutions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload map[string]any
		wantW   int
		wantH   int
	}{
		{
			name: "banner_64x32",
			payload: map[string]any{
				"mode":       "banner",
				"resolution": "64x32",
				"baseColor":  "blue",
				"layers": []bannerLayer{
					{Pattern: "gradient_up", Color: "cyan"},
					{Pattern: "border", Color: "yellow"},
					{Pattern: "creeper", Color: "white"},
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
			}
			_ = json.Unmarshal(resp.Body, &out)
			if out.Width != tc.wantW || out.Height != tc.wantH || out.CapePreviewBase64 == "" || out.ElytraPreview == "" {
				t.Fatalf("unexpected metadata: %dx%d previews empty=%v/%v", out.Width, out.Height, out.CapePreviewBase64 == "", out.ElytraPreview == "")
			}
			raw, _ := base64.StdEncoding.DecodeString(out.PNGBase64)
			img, err := skinpng.DecodePNG(raw)
			if err != nil {
				t.Fatalf("decode png: %v", err)
			}
			if img.Bounds().Dx() != tc.wantW || img.Bounds().Dy() != tc.wantH {
				t.Fatalf("decoded bounds=%v, want %dx%d", img.Bounds(), tc.wantW, tc.wantH)
			}
			// Verify cape front face & elytra wings contain opaque pixels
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
