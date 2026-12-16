package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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

func TestModelListingUserBYOKAndAdmin(t *testing.T) {
	allowBYOKLoopbackForTest = true
	defer func() { allowBYOKLoopbackForTest = false }()

	var seenOpenAIAuth, seenGeminiKey, seenAnthropicKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			seenOpenAIAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"},{"id":"gpt-4o"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/models":
			seenGeminiKey = r.Header.Get("x-goog-api-key")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash"},{"name":"models/gemini-2.5-pro"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/anthropic/v1/models":
			seenAnthropicKey = r.Header.Get("x-api-key")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-20250514"}]}`))
		default:
			http.Error(w, `{"error":{"message":"unauthorized with key sk-secret-999"}}`, http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	resetJobManagerForTest()

	// 1. User BYOK /models with OpenAI format
	body, _ := json.Marshal(map[string]any{
		"engine": engineStructuredLLM,
		"byok": map[string]any{
			"apiUrl":    srv.URL + "/v1/chat/completions",
			"apiKey":    "sk-byok-openai-secret",
			"apiFormat": "openai_chat",
		},
	})
	respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/models",
		Body:      body,
		Principal: sdk.Principal{ID: 101},
		Settings:  map[string]any{"allow_byok": true, "cooldown_seconds": float64(0)},
	})
	if err != nil {
		t.Fatalf("handleRequest OpenAI models: %v", err)
	}
	resp := respAny.(sdk.RuntimeResponse)
	if resp.Status != 200 {
		t.Fatalf("OpenAI models status = %d body=%s", resp.Status, resp.Body)
	}
	if seenOpenAIAuth != "Bearer sk-byok-openai-secret" {
		t.Fatalf("unexpected OpenAI Authorization header: %q", seenOpenAIAuth)
	}
	var resPayload struct {
		Models []string `json:"models"`
	}
	_ = json.Unmarshal(resp.Body, &resPayload)
	if len(resPayload.Models) != 2 || resPayload.Models[0] != "gpt-4o" || resPayload.Models[1] != "gpt-4o-mini" {
		t.Fatalf("unexpected deduplicated sorted models: %+v", resPayload.Models)
	}

	// 2. Gemini model listing sends x-goog-api-key header
	bodyG, _ := json.Marshal(map[string]any{
		"engine": engineStructuredLLM,
		"byok": map[string]any{
			"apiUrl":    srv.URL,
			"apiKey":    "gem-key-secret",
			"apiFormat": "gemini",
		},
	})
	respAny, _ = handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/models",
		Body:      bodyG,
		Principal: sdk.Principal{ID: 102},
		Settings:  map[string]any{"allow_byok": true, "cooldown_seconds": float64(0)},
	})
	resp = respAny.(sdk.RuntimeResponse)
	if resp.Status != 200 || seenGeminiKey != "gem-key-secret" {
		t.Fatalf("Gemini models failed status=%d header=%q body=%s", resp.Status, seenGeminiKey, resp.Body)
	}
	_ = json.Unmarshal(resp.Body, &resPayload)
	if len(resPayload.Models) != 2 || resPayload.Models[0] != "gemini-2.5-flash" {
		t.Fatalf("unexpected Gemini models: %+v", resPayload.Models)
	}

	// 3. SSRF block in BYOK mode (private LAN IP disallowed even if allow_private_worker is true)
	bodySSRF, _ := json.Marshal(map[string]any{
		"engine": engineStructuredLLM,
		"byok": map[string]any{
			"apiUrl":    "http://192.168.1.10:8080/v1/chat/completions",
			"apiKey":    "sk-local",
			"apiFormat": "openai_chat",
		},
	})
	respAny, _ = handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/models",
		Body:      bodySSRF,
		Principal: sdk.Principal{ID: 103},
		Settings:  map[string]any{"allow_byok": true, "allow_private_worker": true},
	})
	if respAny.(sdk.RuntimeResponse).Status != 400 {
		t.Fatalf("expected SSRF private URL rejection, got %d", respAny.(sdk.RuntimeResponse).Status)
	}

	// 4. Secret redaction on upstream error
	bodyRed, _ := json.Marshal(map[string]any{
		"engine": engineStructuredLLM,
		"byok": map[string]any{
			"apiUrl":    srv.URL + "/badpath/v1/chat/completions",
			"apiKey":    "sk-secret-999",
			"apiFormat": "openai_chat",
		},
	})
	respAny, _ = handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/models",
		Body:      bodyRed,
		Principal: sdk.Principal{ID: 104},
		Settings:  map[string]any{"allow_byok": true, "cooldown_seconds": float64(0)},
	})
	resp = respAny.(sdk.RuntimeResponse)
	if strings.Contains(string(resp.Body), "sk-secret-999") {
		t.Fatalf("secret leaked in error response: %s", resp.Body)
	}

	// 5. Admin /admin/models uses Anthropic config cleanly
	bodyAdmin, _ := json.Marshal(map[string]any{"target": "llm"})
	respAny, _ = handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/admin/models",
		Body:      bodyAdmin,
		Principal: sdk.Principal{ID: 1, Admin: true},
		Settings: map[string]any{
			"llm_api_url":    srv.URL + "/anthropic/v1/messages",
			"llm_api_key":    "ant-admin-secret",
			"llm_api_format": "anthropic",
		},
	})
	resp = respAny.(sdk.RuntimeResponse)
	if resp.Status != 200 || seenAnthropicKey != "ant-admin-secret" {
		t.Fatalf("admin models failed status=%d header=%q body=%s", resp.Status, seenAnthropicKey, resp.Body)
	}
}

func TestCapeGenerationAcrossResolutionsAndEngines(t *testing.T) {
	resetJobManagerForTest()

	// 1. Local Demo Cape at 128x64
	capeImg, sum := BuildLocalDemoCape("黑金龙纹披风", "高对比", 128, 64)
	if capeImg.Bounds().Dx() != 128 || capeImg.Bounds().Dy() != 64 || sum == "" {
		t.Fatalf("unexpected local demo cape: bounds=%v summary=%q", capeImg.Bounds(), sum)
	}
	cleaned, err := SanitizeAndValidateCape(capeImg, 128, 64)
	if err != nil {
		t.Fatalf("SanitizeAndValidateCape: %v", err)
	}
	if !capeElytraHasPixels(cleaned, 128) {
		t.Fatalf("expected non-empty elytra pixels on generated cape")
	}

	// 2. Arbitrary 1:1 artwork sanitized into 64x32 cape+elytra UV
	art := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := range 128 {
		for x := range 128 {
			c := color.NRGBA{0, 255, 0, 255}
			if x >= 24 && x < 104 && y >= 16 && y < 112 {
				c = color.NRGBA{180, 40, 40, 255}
				if x >= 44 && x < 84 && y >= 36 && y < 92 {
					c = color.NRGBA{245, 200, 40, 255}
				}
			}
			art.SetNRGBA(x, y, c)
		}
	}
	cape64, err := SanitizeAndValidateCape(art, 64, 32)
	if err != nil {
		t.Fatalf("SanitizeAndValidateCape(1:1 art): %v", err)
	}
	if cape64.Bounds().Dx() != 64 || cape64.Bounds().Dy() != 32 {
		t.Fatalf("got %v, want 64x32", cape64.Bounds())
	}
	if !capeElytraHasPixels(cape64, 64) {
		t.Fatalf("expected auto-synthesized elytra wings")
	}

	// 3. End-to-end /generate -> /jobs for local_demo cape 256x128
	genBody, _ := json.Marshal(map[string]any{
		"assetKind":      "cape",
		"capeResolution": "256x128",
		"engine":         engineLocalDemo,
		"prompt":         "紫色星空披风",
	})
	respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/generate",
		Body:      genBody,
		Principal: sdk.Principal{ID: 201},
		Settings:  map[string]any{"allow_local_fallback": true, "cooldown_seconds": float64(0)},
	})
	if err != nil {
		t.Fatalf("generate cape: %v", err)
	}
	resp := respAny.(sdk.RuntimeResponse)
	if resp.Status != 202 {
		t.Fatalf("generate cape status=%d body=%s", resp.Status, resp.Body)
	}
	var queued struct {
		JobID     string `json:"jobId"`
		AssetKind string `json:"assetKind"`
	}
	_ = json.Unmarshal(resp.Body, &queued)
	if queued.AssetKind != "cape" || queued.JobID == "" {
		t.Fatalf("unexpected queued response: %s", resp.Body)
	}

	var completed aiJob
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		jr, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
			Kind:      "route",
			Method:    "GET",
			Path:      "/jobs",
			Query:     "id=" + queued.JobID,
			Principal: sdk.Principal{ID: 201},
		})
		_ = json.Unmarshal(jr.(sdk.RuntimeResponse).Body, &completed)
		if completed.Status == "succeeded" || completed.Status == "failed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if completed.Status != "succeeded" || completed.AssetKind != "cape" {
		t.Fatalf("cape job did not succeed: status=%s err=%s", completed.Status, completed.Error)
	}
	raw, _ := base64.StdEncoding.DecodeString(completed.PNGBase64)
	decoded, err := skinpng.DecodePNG(raw)
	if err != nil || decoded.Bounds().Dx() != 256 || decoded.Bounds().Dy() != 128 {
		t.Fatalf("expected 256x128 cape PNG, got bounds=%v err=%v", decoded, err)
	}
}

func makeOrthoMockImageBytes(t *testing.T) []byte {
	t.Helper()
	skin := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 8; y < 16; y++ {
		for x := 8; x < 16; x++ {
			skin.SetNRGBA(x, y, color.NRGBA{235, 195, 160, 255})
		}
	}
	for y := 20; y < 32; y++ {
		for x := 16; x < 40; x++ {
			skin.SetNRGBA(x, y, color.NRGBA{45, 95, 180, 255})
		}
	}
	for y := 20; y < 32; y++ {
		for x := 0; x < 16; x++ {
			skin.SetNRGBA(x, y, color.NRGBA{40, 45, 70, 255})
		}
		for x := 40; x < 56; x++ {
			skin.SetNRGBA(x, y, color.NRGBA{235, 195, 160, 255})
		}
	}
	upgraded := skinpng.Upgrade64x32To64x64(skin)
	return RenderOrthoTurnaroundSheet(upgraded, false)
}

func TestMultiCandidateSelectionSinglePointSettlement(t *testing.T) {
	resetJobManagerForTest()

	orthoPNG := makeOrthoMockImageBytes(t)
	orthoB64 := base64.StdEncoding.EncodeToString(orthoPNG)

	var spendCalls atomic.Int32
	hostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/site"):
			_, _ = w.Write([]byte(`{"name":"TestSite","pointsEnabled":true}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/users/301"):
			_, _ = w.Write([]byte(`{"id":301,"nickname":"Tester","score":"50"}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/points/spend"):
			spendCalls.Add(1)
			_, _ = w.Write([]byte(`{"balance":"40"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hostSrv.Close()

	t.Setenv("WS_HOST_API_URL", hostSrv.URL)
	t.Setenv("WS_HOST_API_TOKEN", "test-host-token")

	var imageCalls atomic.Int32
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		imageCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + orthoB64 + `"}]}`))
	}))
	defer imgSrv.Close()

	settings := map[string]any{
		"image_api_url":     imgSrv.URL + "/v1/images/generations",
		"image_api_key":     "sk-img-test",
		"image_api_format":  "openai_images",
		"image_api_mode":    "ortho_b2",
		"points_cost":       float64(10),
		"cooldown_seconds":  float64(0),
	}

	genBody, _ := json.Marshal(map[string]any{
		"prompt":         "蓝发科技少年",
		"engine":         engineImageAPI,
		"model":          "default",
		"candidateCount": 2,
	})
	respAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/generate",
		Body:      genBody,
		Principal: sdk.Principal{ID: 301},
		Settings:  settings,
	})
	if err != nil {
		t.Fatalf("generate multi-candidate: %v", err)
	}
	if respAny.(sdk.RuntimeResponse).Status != 202 {
		t.Fatalf("status=%d body=%s", respAny.(sdk.RuntimeResponse).Status, respAny.(sdk.RuntimeResponse).Body)
	}
	var queued struct {
		JobID string `json:"jobId"`
	}
	_ = json.Unmarshal(respAny.(sdk.RuntimeResponse).Body, &queued)

	var polled aiJob
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		jr, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
			Kind:      "route",
			Method:    "GET",
			Path:      "/jobs",
			Query:     "id=" + queued.JobID,
			Principal: sdk.Principal{ID: 301},
		})
		_ = json.Unmarshal(jr.(sdk.RuntimeResponse).Body, &polled)
		if polled.Status == "awaiting_selection" || polled.Status == "failed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if polled.Status != "awaiting_selection" || len(polled.Candidates) != 2 {
		t.Fatalf("expected awaiting_selection with 2 candidates, got status=%s cands=%d err=%s", polled.Status, len(polled.Candidates), polled.Error)
	}
	if imageCalls.Load() != 2 {
		t.Fatalf("expected 2 image API calls, got %d", imageCalls.Load())
	}
	if spendCalls.Load() != 0 {
		t.Fatalf("points MUST NOT be spent before selection, got %d calls", spendCalls.Load())
	}

	// Select candidate #1
	selBody, _ := json.Marshal(map[string]any{
		"jobId": queued.JobID,
		"index": 1,
	})
	selRespAny, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/jobs/select",
		Body:      selBody,
		Principal: sdk.Principal{ID: 301},
		Settings:  settings,
	})
	if err != nil {
		t.Fatalf("select candidate: %v", err)
	}
	selResp := selRespAny.(sdk.RuntimeResponse)
	if selResp.Status != 200 {
		t.Fatalf("select status=%d body=%s", selResp.Status, selResp.Body)
	}
	var selected aiJob
	_ = json.Unmarshal(selResp.Body, &selected)
	if selected.Status != "succeeded" || selected.PNGBase64 == "" || selected.PointsSpent != 10 {
		t.Fatalf("unexpected selected job result: status=%s spent=%d hasPNG=%v", selected.Status, selected.PointsSpent, selected.PNGBase64 != "")
	}
	if spendCalls.Load() != 1 {
		t.Fatalf("expected exact single point spend, got %d", spendCalls.Load())
	}

	// Replay /jobs/select MUST fail with 409 and NOT charge again
	dupRespAny, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    "POST",
		Path:      "/jobs/select",
		Body:      selBody,
		Principal: sdk.Principal{ID: 301},
		Settings:  settings,
	})
	if dupRespAny.(sdk.RuntimeResponse).Status != 409 {
		t.Fatalf("expected 409 on replay /jobs/select, got %d", dupRespAny.(sdk.RuntimeResponse).Status)
	}
	if spendCalls.Load() != 1 {
		t.Fatalf("replay must not charge points twice, got %d", spendCalls.Load())
	}

	_ = bytes.NewReader(nil)
}
