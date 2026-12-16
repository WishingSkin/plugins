package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"testing"

	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

func makeTestSkinB64(t *testing.T, slim bool) string {
	t.Helper()
	skin := defaultMannequinSkin(slim)
	// Ensure head front and outer torso have distinct opaque pixels.
	for y := 8; y < 16; y++ {
		for x := 8; x < 16; x++ {
			skin.SetNRGBA(x, y, color.NRGBA{R: 220, G: 160, B: 120, A: 255})
		}
	}
	raw, err := skinpng.EncodePNG(skin)
	if err != nil {
		t.Fatalf("encode skin: %v", err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func makeTestCapeB64(t *testing.T) string {
	t.Helper()
	cape := image.NewNRGBA(image.Rect(0, 0, 64, 32))
	for y := 1; y < 17; y++ {
		for x := 1; x < 11; x++ {
			cape.SetNRGBA(x, y, color.NRGBA{R: 185, G: 28, B: 28, A: 255})
		}
	}
	raw, err := skinpng.EncodePNG(cape)
	if err != nil {
		t.Fatalf("encode cape: %v", err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestRoutePosterTransparentPNGAndViews(t *testing.T) {
	skinB64 := makeTestSkinB64(t, false)
	capeB64 := makeTestCapeB64(t)

	for _, tc := range []struct {
		name      string
		payload   posterRequest
		wantMinW  int
		checkCape bool
	}{
		{
			name: "both_with_cape_and_badge",
			payload: posterRequest{
				SkinPngBase64: skinB64,
				CapePngBase64: capeB64,
				Model:         "default",
				View:          "both",
				Scale:         8,
				Title:         "TEST-01",
				ShowTitle:     true,
			},
			wantMinW:  300,
			checkCape: true,
		},
		{
			name: "front_only_slim",
			payload: posterRequest{
				SkinPngBase64: skinB64,
				Model:         "slim",
				View:          "front",
				Scale:         10,
			},
			wantMinW: 160,
		},
		{
			name: "cape_only_fallback_mannequin",
			payload: posterRequest{
				CapePngBase64: capeB64,
				View:          "back",
				Scale:         8,
			},
			wantMinW:  128,
			checkCape: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(tc.payload)
			respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
				Kind:   "route",
				Method: "POST",
				Path:   "/poster",
				Body:   body,
			})
			if err != nil {
				t.Fatalf("handleRequest: %v", err)
			}
			resp := respAny.(sdk.RuntimeResponse)
			if resp.Status != 200 || resp.ContentType != "image/png" {
				t.Fatalf("unexpected response status=%d type=%s", resp.Status, resp.ContentType)
			}
			rawPNG, err := base64.StdEncoding.DecodeString(resp.BodyBase64)
			if err != nil {
				t.Fatalf("decode bodyBase64: %v", err)
			}
			img, err := skinpng.DecodePNG(rawPNG)
			if err != nil {
				t.Fatalf("decode poster png: %v", err)
			}
			b := img.Bounds()
			if b.Dx() < tc.wantMinW {
				t.Fatalf("poster width = %d, want >= %d", b.Dx(), tc.wantMinW)
			}
			// Corners must remain transparent (A == 0).
			for _, pt := range [][2]int{{0, 0}, {b.Dx() - 1, 0}, {0, b.Dy() - 1}, {b.Dx() - 1, b.Dy() - 1}} {
				if c := img.NRGBAAt(pt[0], pt[1]); c.A != 0 {
					t.Fatalf("corner (%d,%d) not transparent: %+v", pt[0], pt[1], c)
				}
			}
			if tc.checkCape {
				foundRed := false
				for y := 0; y < b.Dy() && !foundRed; y++ {
					for x := 0; x < b.Dx(); x++ {
						c := img.NRGBAAt(x, y)
						if c.R == 185 && c.G == 28 && c.B == 28 && c.A == 255 {
							foundRed = true
							break
						}
					}
				}
				if !foundRed {
					t.Fatalf("expected red cape pixels on poster")
				}
			}
		})
	}
}
