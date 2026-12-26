package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

func TestTemplatesAndAIConfig(t *testing.T) {
	tplRespAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "GET",
		Path:      "/templates",
		Principal: sdk.Principal{ID: 1},
	})
	if err != nil {
		t.Fatalf("/templates error: %v", err)
	}
	tplResp := tplRespAny.(sdk.RuntimeResponse)
	if tplResp.Status != 200 {
		t.Fatalf("status=%d", tplResp.Status)
	}
	var tplData struct {
		Templates []skinTemplate `json:"templates"`
	}
	_ = json.Unmarshal(tplResp.Body, &tplData)
	if len(tplData.Templates) < 4 {
		t.Fatalf("expected >= 4 templates including cape starter, got %d", len(tplData.Templates))
	}
	hasCape := false
	for _, tpl := range tplData.Templates {
		if tpl.Kind == "cape" {
			hasCape = true
		}
	}
	if !hasCape {
		t.Fatalf("expected cape template in /templates")
	}

	cfgRespAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "GET",
		Path:      "/ai/config",
		Principal: sdk.Principal{ID: 1},
		Settings: map[string]any{
			"ai_api_url": "https://api.example.com/v1/images/edits",
			"ai_api_key": "super-secret-never-leak",
			"ai_model":   "gpt-image-1",
			"allow_byok": true,
		},
	})
	if err != nil {
		t.Fatalf("/ai/config error: %v", err)
	}
	cfgResp := cfgRespAny.(sdk.RuntimeResponse)
	if cfgResp.Status != 200 || strings.Contains(string(cfgResp.Body), "super-secret-never-leak") {
		t.Fatalf("invalid /ai/config response: status=%d body=%s", cfgResp.Status, cfgResp.Body)
	}
}

func TestAIRedrawStrictMaskPreservationAndSSRF(t *testing.T) {
	allowEditorBYOKLoopbackForTest = true
	defer func() { allowEditorBYOKLoopbackForTest = false }()

	// Upstream returns solid red 128x128 patch
	patchImg := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := range 128 {
		for x := range 128 {
			patchImg.SetNRGBA(x, y, color.NRGBA{R: 220, G: 38, B: 38, A: 255})
		}
	}
	patchBytes, _ := skinpng.EncodePNG(patchImg)
	patchB64 := base64.StdEncoding.EncodeToString(patchBytes)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			http.Error(w, `{"error":"bad key sk-editor-byok-secret"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + patchB64 + `"}]}`))
	}))
	defer srv.Close()

	// Build 64x64 skin with known pattern
	srcSkin := buildMannequinTemplate(false)
	// Add transparent outer area + distinct non-zero pixels everywhere to verify preservation
	srcRaw, _ := skinpng.EncodePNG(srcSkin)
	srcB64 := base64.StdEncoding.EncodeToString(srcRaw)

	rect := redrawRect{X: 8, Y: 8, W: 8, H: 8}
	body, _ := json.Marshal(map[string]any{
		"kind":      "skin",
		"pngBase64": srcB64,
		"rect":      rect,
		"prompt":    "把头顶正脸换成红色盔甲",
		"byok": map[string]any{
			"enabled":   true,
			"apiUrl":    srv.URL + "/v1/images/edits",
			"apiKey":    "sk-editor-byok-secret",
			"apiFormat": "openai_images",
		},
	})

	respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/ai/redraw",
		Body:      body,
		Principal: sdk.Principal{ID: 77},
		Settings:  map[string]any{"allow_byok": true},
	})
	if err != nil {
		t.Fatalf("/ai/redraw error: %v", err)
	}
	resp := respAny.(sdk.RuntimeResponse)
	if resp.Status != 200 {
		t.Fatalf("expected 200, got %d body=%s", resp.Status, resp.Body)
	}
	var out struct {
		PNGBase64 string `json:"pngBase64"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	outRaw, err := base64.StdEncoding.DecodeString(out.PNGBase64)
	if err != nil {
		t.Fatalf("decode output png: %v", err)
	}
	dstImg, err := skinpng.DecodePNG(outRaw)
	if err != nil {
		t.Fatalf("decode output image: %v", err)
	}

	// Verify inside rect changed to red (220,38,38), and EVERY pixel outside rect is byte-identical!
	for y := range 64 {
		for x := range 64 {
			inside := x >= rect.X && x < rect.X+rect.W && y >= rect.Y && y < rect.Y+rect.H
			got := dstImg.NRGBAAt(x, y)
			orig := srcSkin.NRGBAAt(x, y)
			if inside {
				if got.R != 220 || got.G != 38 || got.B != 38 || got.A != 255 {
					t.Fatalf("inside (%d,%d) not redrawn: got=%+v", x, y, got)
				}
			} else if got != orig {
				t.Fatalf("outside pixel (%d,%d) mutated: orig=%+v got=%+v", x, y, orig, got)
			}
		}
	}

	// Verify BYOK SSRF rejection
	ssrfBody, _ := json.Marshal(map[string]any{
		"kind":      "cape",
		"pngBase64": base64.StdEncoding.EncodeToString(func() []byte { b, _ := skinpng.EncodePNG(buildStarterCapeTemplate()); return b }()),
		"rect":      redrawRect{X: 1, Y: 1, W: 8, H: 8},
		"prompt":    "金色边缘",
		"byok": map[string]any{
			"enabled": true,
			"apiUrl":  "http://10.0.0.5/v1/images/edits",
			"apiKey":  "sk-private",
		},
	})
	ssrfResp := func() sdk.RuntimeResponse {
		r, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
			Kind: "route", Method: "POST", Path: "/ai/redraw", Body: ssrfBody,
			Principal: sdk.Principal{ID: 77}, Settings: map[string]any{"allow_byok": true, "allow_private_api": true},
		})
		return r.(sdk.RuntimeResponse)
	}()
	if ssrfResp.Status != 400 {
		t.Fatalf("expected 400 SSRF block for BYOK private IP, got %d", ssrfResp.Status)
	}

	// Verify upstream secret redaction
	failBody, _ := json.Marshal(map[string]any{
		"kind":      "skin",
		"pngBase64": srcB64,
		"rect":      rect,
		"prompt":    "红色",
		"byok": map[string]any{
			"enabled": true,
			"apiUrl":  srv.URL + "/fail",
			"apiKey":  "sk-editor-byok-secret",
		},
	})
	failResp := func() sdk.RuntimeResponse {
		r, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
			Kind: "route", Method: "POST", Path: "/ai/redraw", Body: failBody,
			Principal: sdk.Principal{ID: 77}, Settings: map[string]any{"allow_byok": true},
		})
		return r.(sdk.RuntimeResponse)
	}()
	if strings.Contains(string(failResp.Body), "sk-editor-byok-secret") {
		t.Fatalf("BYOK secret leaked in error: %s", failResp.Body)
	}
}

func TestAIConfigPresetsAndSanitized400SizeFallback(t *testing.T) {
	cfgResp := routeAIConfig(sdk.RuntimeRequest{
		Settings: map[string]any{
			"ai_api_url":          "https://api.example/v1/images/edits",
			"ai_reasoning_effort": "low",
		},
	})
	var cfgBody struct {
		ReasoningEffort string           `json:"reasoningEffort"`
		Presets         []map[string]any `json:"presets"`
	}
	if err := json.Unmarshal(cfgResp.Body, &cfgBody); err != nil {
		t.Fatal(err)
	}
	if cfgBody.ReasoningEffort != "low" || len(cfgBody.Presets) != 3 {
		t.Fatalf("expected reasoningEffort=low and 3 presets, got %+v", cfgBody)
	}

	allowEditorBYOKLoopbackForTest = true
	defer func() { allowEditorBYOKLoopbackForTest = false }()

	var calls atomic.Int32
	green := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			green.SetNRGBA(x, y, color.NRGBA{0, 200, 60, 255})
		}
	}
	greenPNG, _ := skinpng.EncodePNG(green)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			w.WriteHeader(500)
			return
		}
		if n == 1 {
			if r.FormValue("size") != "1024x1024" {
				t.Errorf("expected initial call to carry size=1024x1024, got %q", r.FormValue("size"))
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"上游拒绝了本次请求：请求参数不被接受"}}`))
			return
		}
		if r.FormValue("size") != "" {
			t.Errorf("expected retry call to drop size, got %q", r.FormValue("size"))
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(greenPNG)
	}))
	defer srv.Close()

	src := buildMannequinTemplate(false)
	srcPNG, _ := skinpng.EncodePNG(src)
	reqBody, _ := json.Marshal(map[string]any{
		"kind":      "skin",
		"pngBase64": base64.StdEncoding.EncodeToString(srcPNG),
		"rect":      redrawRect{X: 8, Y: 8, W: 4, H: 4},
		"prompt":    "改为亮绿色",
		"byok": map[string]any{
			"enabled":   true,
			"apiUrl":    srv.URL + "/v1/images/edits",
			"apiKey":    "sk-test-fallback",
			"apiFormat": "openai_images",
		},
	})
	resp := routeAIRedraw(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 9},
		Settings:  map[string]any{"allow_byok": true},
		Body:      reqBody,
	})
	if resp.Status != 200 || calls.Load() != 2 {
		t.Fatalf("expected 200 with 2 calls, got status=%d calls=%d body=%s", resp.Status, calls.Load(), string(resp.Body))
	}
	var out struct {
		PNGBase64 string `json:"pngBase64"`
	}
	_ = json.Unmarshal(resp.Body, &out)
	rawOut, _ := base64.StdEncoding.DecodeString(out.PNGBase64)
	dst, _ := skinpng.DecodePNG(rawOut)
	if dst.NRGBAAt(9, 9).G < 180 {
		t.Fatalf("expected redrawn pixel to turn green, got %+v", dst.NRGBAAt(9, 9))
	}
	if dst.NRGBAAt(0, 0) != src.NRGBAAt(0, 0) {
		t.Fatalf("expected outside pixel untouched")
	}
}

func TestAIModelsAndTestEndpoints(t *testing.T) {
	allowEditorBYOKLoopbackForTest = true
	defer func() { allowEditorBYOKLoopbackForTest = false }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-editor-ok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid sk-editor-ok"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-image-1"},{"id":"gemini-2.5-flash-image"}]}`))
	}))
	defer srv.Close()

	// POST /ai/models succeeds with valid BYOK.
	mResp := routeAIModels(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 12},
		Settings:  map[string]any{"allow_byok": true},
		Body: mustJSON(map[string]any{
			"byok": map[string]any{
				"enabled":   true,
				"apiUrl":    srv.URL + "/v1/images/edits",
				"apiKey":    "sk-editor-ok",
				"apiFormat": "openai_images",
			},
		}),
	})
	if mResp.Status != 200 || !strings.Contains(string(mResp.Body), "gpt-image-1") {
		t.Fatalf("expected /ai/models 200 with gpt-image-1, got %d %s", mResp.Status, string(mResp.Body))
	}

	// POST /ai/test returns ok=true with modelCount=2.
	tResp := routeAITest(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 12},
		Settings:  map[string]any{"allow_byok": true},
		Body: mustJSON(map[string]any{
			"byok": map[string]any{
				"enabled":   true,
				"apiUrl":    srv.URL + "/v1/images/edits",
				"apiKey":    "sk-editor-ok",
				"apiFormat": "openai_images",
			},
		}),
	})
	if tResp.Status != 200 || !strings.Contains(string(tResp.Body), `"ok":true`) || !strings.Contains(string(tResp.Body), `"modelCount":2`) {
		t.Fatalf("expected /ai/test ok, got %d %s", tResp.Status, string(tResp.Body))
	}

	// Secret redaction & non-admin site config restriction.
	denyResp := routeAIModels(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 12, Admin: false},
		Settings:  map[string]any{"ai_api_url": srv.URL, "ai_api_key": "sk-site"},
	})
	if denyResp.Status != 403 {
		t.Fatalf("expected non-admin site discovery 403, got %d", denyResp.Status)
	}
	failResp := routeAITest(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 12},
		Settings:  map[string]any{"allow_byok": true},
		Body: mustJSON(map[string]any{
			"byok": map[string]any{
				"enabled": true,
				"apiUrl":  srv.URL + "/v1/images/edits",
				"apiKey":  "sk-wrong",
			},
		}),
	})
	if strings.Contains(string(failResp.Body), "sk-wrong") || !strings.Contains(string(failResp.Body), `"ok":false`) {
		t.Fatalf("expected redacted ok=false from /ai/test, got %s", string(failResp.Body))
	}
}

func TestStructuredLLMPixelGridRedrawAndConfig(t *testing.T) {
	allowEditorBYOKLoopbackForTest = true
	defer func() { allowEditorBYOKLoopbackForTest = false }()

	// Verify GET /ai/config returns both engines.
	cfgResp := routeAIConfig(sdk.RuntimeRequest{
		Settings: map[string]any{
			"default_engine": "structured_llm",
			"llm_api_url":    "https://relay.example/v1/chat/completions",
			"llm_api_key":    "sk-llm",
		},
	})
	var cfgPayload struct {
		DefaultEngine string               `json:"defaultEngine"`
		Configured    bool                 `json:"configured"`
		Engines       []engineAvailability `json:"engines"`
	}
	if err := json.Unmarshal(cfgResp.Body, &cfgPayload); err != nil {
		t.Fatal(err)
	}
	if !cfgPayload.Configured || cfgPayload.DefaultEngine != engineStructuredLLM || len(cfgPayload.Engines) != 2 {
		t.Fatalf("unexpected unified /ai/config: %+v", cfgPayload)
	}

	// Mock LLM returning a 4x4 grid with red border and transparent inner pixel, plus JSON ping test.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		rawReq, _ := json.Marshal(req)
		if strings.Contains(string(rawReq), `"ping"`) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
			return
		}
		reply := `{"palette":{".":"transparent","R":"#FF0000","G":"#00FF00"},"rows":["RRRR","R..R","RGG.","RRRR"]}`
		b, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": reply}}},
		})
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	// POST /ai/test for structured_llm.
	pingResp := routeAITest(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 5},
		Settings:  map[string]any{"allow_byok": true},
		Body: mustJSON(map[string]any{
			"engine": "structured_llm",
			"byok": map[string]any{
				"enabled":   true,
				"apiUrl":    srv.URL + "/v1/chat/completions",
				"apiKey":    "sk-llm-test",
				"apiFormat": "openai_chat",
			},
		}),
	})
	if pingResp.Status != 200 || !strings.Contains(string(pingResp.Body), `"ok":true`) {
		t.Fatalf("expected structured_llm /ai/test ok, got %d %s", pingResp.Status, string(pingResp.Body))
	}

	src := buildMannequinTemplate(false)
	srcPNG, _ := skinpng.EncodePNG(src)
	redrawResp := routeAIRedraw(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 5},
		Settings:  map[string]any{"allow_byok": true},
		Body: mustJSON(map[string]any{
			"engine":    "structured_llm",
			"kind":      "skin",
			"pngBase64": base64.StdEncoding.EncodeToString(srcPNG),
			"rect":      redrawRect{X: 8, Y: 8, W: 4, H: 4},
			"prompt":    "绘制红框绿点徽记",
			"byok": map[string]any{
				"enabled":   true,
				"apiUrl":    srv.URL + "/v1/chat/completions",
				"apiKey":    "sk-llm-test",
				"apiFormat": "openai_chat",
			},
		}),
	})
	if redrawResp.Status != 200 {
		t.Fatalf("expected structured_llm redraw 200, got %d %s", redrawResp.Status, string(redrawResp.Body))
	}
	var out struct {
		Engine    string `json:"engine"`
		PNGBase64 string `json:"pngBase64"`
	}
	_ = json.Unmarshal(redrawResp.Body, &out)
	if out.Engine != engineStructuredLLM {
		t.Fatalf("expected engine=%s, got %q", engineStructuredLLM, out.Engine)
	}
	rawOut, _ := base64.StdEncoding.DecodeString(out.PNGBase64)
	dst, _ := skinpng.DecodePNG(rawOut)
	if dst.NRGBAAt(8, 8) != (color.NRGBA{255, 0, 0, 255}) {
		t.Fatalf("expected red corner pixel, got %+v", dst.NRGBAAt(8, 8))
	}
	if dst.NRGBAAt(9, 9).A != 0 {
		t.Fatalf("expected transparent inner pixel, got %+v", dst.NRGBAAt(9, 9))
	}
	if dst.NRGBAAt(9, 10) != (color.NRGBA{0, 255, 0, 255}) {
		t.Fatalf("expected green pixel, got %+v", dst.NRGBAAt(9, 10))
	}
	if dst.NRGBAAt(0, 0) != src.NRGBAAt(0, 0) || dst.NRGBAAt(12, 12) != src.NRGBAAt(12, 12) {
		t.Fatal("expected pixels outside rect untouched")
	}

	// Oversized region (>1024 px) rejected clearly.
	tooBigResp := routeAIRedraw(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 5},
		Settings:  map[string]any{"allow_byok": true},
		Body: mustJSON(map[string]any{
			"engine":    "structured_llm",
			"kind":      "skin",
			"pngBase64": base64.StdEncoding.EncodeToString(srcPNG),
			"rect":      redrawRect{X: 0, Y: 0, W: 64, H: 64},
			"prompt":    "重绘全身",
			"byok": map[string]any{
				"enabled": true,
				"apiUrl":  srv.URL + "/v1/chat/completions",
				"apiKey":  "sk-llm-test",
			},
		}),
	})
	if tooBigResp.Status != 400 || !strings.Contains(string(tooBigResp.Body), "1024") {
		t.Fatalf("expected >1024px rejection, got %d %s", tooBigResp.Status, string(tooBigResp.Body))
	}
}

func buildFakePNGHeader(width, height uint32) []byte {
	var buf bytes.Buffer
	// PNG signature
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	// IHDR chunk (13 bytes)
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ihdr)))
	buf.Write(lenBuf[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("IHDR"))
	_, _ = crc.Write(ihdr[:])
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
	buf.Write(crcBuf[:])
	return buf.Bytes()
}

func TestDecodeBoundedImageRejectsOversizedDimensions(t *testing.T) {
	// 5000x5000 decompression bomb header must be rejected during DecodeConfig before allocating pixel memory.
	bomb := buildFakePNGHeader(5000, 5000)
	if _, err := decodeBoundedImage(bomb); err == nil || !strings.Contains(err.Error(), "尺寸超出安全限制") {
		t.Fatalf("expected dimension limit error for 5000x5000 PNG, got %v", err)
	}
	wide := buildFakePNGHeader(4097, 4)
	if _, err := decodeBoundedImage(wide); err == nil || !strings.Contains(err.Error(), "尺寸超出安全限制") {
		t.Fatalf("expected dimension limit error for 4097x4 PNG, got %v", err)
	}

	// Valid small PNG decodes cleanly.
	okImg := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	okPNG, _ := skinpng.EncodePNG(okImg)
	decoded, err := decodeBoundedImage(okPNG)
	if err != nil || decoded.Bounds().Dx() != 8 || decoded.Bounds().Dy() != 8 {
		t.Fatalf("expected valid 8x8 PNG to decode, got err=%v", err)
	}

	// End-to-end: routeAIRedraw rejects oversized upstream image with 502.
	allowEditorBYOKLoopbackForTest = true
	defer func() { allowEditorBYOKLoopbackForTest = false }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(bomb)
	}))
	defer srv.Close()

	src := buildMannequinTemplate(false)
	srcPNG, _ := skinpng.EncodePNG(src)
	resp := routeAIRedraw(context.Background(), sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 15},
		Settings:  map[string]any{"allow_byok": true},
		Body: mustJSON(map[string]any{
			"engine":    "image_api",
			"kind":      "skin",
			"pngBase64": base64.StdEncoding.EncodeToString(srcPNG),
			"rect":      redrawRect{X: 8, Y: 8, W: 4, H: 4},
			"prompt":    "测试像素炸弹拦截",
			"byok": map[string]any{
				"enabled":   true,
				"apiUrl":    srv.URL + "/v1/images/edits",
				"apiKey":    "sk-bomb-test",
				"apiFormat": "openai_images",
			},
		}),
	})
	if resp.Status != 502 || !strings.Contains(string(resp.Body), "尺寸超出安全限制") {
		t.Fatalf("expected 502 dimension limit error from routeAIRedraw, got status=%d body=%s", resp.Status, string(resp.Body))
	}
}

func TestParseEditorAIConfigTimeoutClampedTo85s(t *testing.T) {
	if got := parseEditorAIConfig(nil).Timeout; got != 85*time.Second {
		t.Fatalf("default timeout = %v, want 85s", got)
	}
	if got := parseEditorAIConfig(map[string]any{"timeout_seconds": float64(5)}).Timeout; got != 15*time.Second {
		t.Fatalf("small timeout = %v, want 15s", got)
	}
	if got := parseEditorAIConfig(map[string]any{"timeout_seconds": float64(60)}).Timeout; got != 60*time.Second {
		t.Fatalf("mid timeout = %v, want 60s", got)
	}
	if got := parseEditorAIConfig(map[string]any{"timeout_seconds": float64(120)}).Timeout; got != 85*time.Second {
		t.Fatalf("120s timeout = %v, want clamped 85s", got)
	}
	if got := parseEditorAIConfig(map[string]any{"timeout_seconds": float64(300)}).Timeout; got != 85*time.Second {
		t.Fatalf("300s timeout = %v, want clamped 85s", got)
	}
}
