package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

func sampleValidSkinBase64() string {
	skin := RenderRecipe(NormalizeRecipe(SkinRecipe{
		SkinTone:    "#ECC0A0",
		HairColor:   "#2563EB",
		EyeColor:    "#1D4ED8",
		TopPrimary:  "#0F172A",
		OutfitStyle: "hoodie",
		Accessory:   "headphones",
	}, "default"))
	b, _ := skinpng.EncodePNG(skin)
	return base64.StdEncoding.EncodeToString(b)
}

func sampleRecipeJSONString() string {
	return `{"summary":"BYOK 测试皮肤","model":"default","skinTone":"#ECC0A0","hairColor":"#3B82F6","hairAccent":"#93C5FD","hairStyle":"short","eyeColor":"#1D4ED8","eyeStyle":"anime","outfitStyle":"hoodie","topPrimary":"#1E293B","topSecondary":"#0F172A","topAccent":"#38BDF8","bottomStyle":"pants","sleeveStyle":"long","bottomPrimary":"#334155","bottomAccent":"#475569","shoeColor":"#111827","accessory":"headphones","accessoryColor":"#38BDF8","hairLayers":2,"hairSheen":0.5,"blushIntensity":0.2,"detailAccent":true,"shading":0.2}`
}

func TestBYOKPermissionsSSRFPointsAndQuota(t *testing.T) {
	resetJobManagerForTest()

	var pointsCharged atomic.Int32
	hostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/site":
			_ = json.NewEncoder(w).Encode(map[string]any{"pointsEnabled": true})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/users/11/summary":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 11, "score": "0"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/users/11/points/spend":
			pointsCharged.Add(1)
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "积分不足"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hostSrv.Close()
	t.Setenv("WS_HOST_API_URL", hostSrv.URL)
	t.Setenv("WS_HOST_API_TOKEN", "host-tok")

	const secretKey = "sk-user-secret-should-never-leak-999"
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"bad key %s"}}`, secretKey)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		rawReq, _ := json.Marshal(req)
		if strings.Contains(string(rawReq), `"ping"`) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": `{"ok":true,"echo":"wishingskin"}`}}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": sampleRecipeJSONString()}}},
		})
	}))
	defer llmSrv.Close()

	user := sdk.Principal{ID: 11}
	data := map[string]json.RawMessage{}

	// 1. BYOK disabled -> 403 on both /generate and /byok/test
	disabledSettings := map[string]any{
		"allow_byok":     false,
		"llm_render_mode": "recipe",
	}
	resp, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/generate", Principal: user, Settings: disabledSettings, Data: data,
		Body: mustJSON(map[string]any{
			"prompt": "knight",
			"engine": "structured_llm",
			"byok":   map[string]any{"enabled": true, "apiUrl": "https://api.openai.com/v1", "apiKey": secretKey},
		}),
	})
	if resp.(sdk.RuntimeResponse).Status != 403 {
		t.Fatalf("expected 403 when BYOK disabled, got %+v", resp)
	}
	testResp, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/byok/test", Principal: user, Settings: disabledSettings, Data: data,
		Body: mustJSON(map[string]any{"engine": "structured_llm", "apiUrl": "https://api.openai.com/v1", "apiKey": secretKey}),
	})
	if testResp.(sdk.RuntimeResponse).Status != 403 {
		t.Fatalf("expected 403 on /byok/test when BYOK disabled, got %+v", testResp)
	}

	// 2. Strict SSRF on BYOK even if allow_private_worker=true and allowBYOKLoopbackForTest=false
	enabledSettings := map[string]any{
		"allow_byok":           true,
		"byok_skip_points":     true,
		"byok_skip_daily_limit": true,
		"allow_private_worker": true,
		"points_cost":          float64(50),
		"daily_limit":          float64(1),
		"cooldown_seconds":     float64(0),
		"llm_render_mode":      "recipe",
	}
	for _, badURL := range []string{
		"http://api.openai.com/v1",
		"https://192.168.1.20/v1",
		"https://10.0.0.5/v1",
		"https://169.254.169.254/latest",
		"https://localhost/v1",
		"http://127.0.0.1:8080/v1",
	} {
		r, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
			Kind: "route", Method: "POST", Path: "/generate", Principal: user, Settings: enabledSettings, Data: data,
			Body: mustJSON(map[string]any{
				"prompt": "knight",
				"engine": "structured_llm",
				"byok":   map[string]any{"enabled": true, "apiUrl": badURL, "apiKey": secretKey},
			}),
		})
		if r.(sdk.RuntimeResponse).Status != 400 {
			t.Fatalf("expected 400 for unsafe BYOK URL %q, got %+v", badURL, r)
		}
	}

	// 3. Unsupported engine for BYOK -> 400
	badEngResp, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/generate", Principal: user, Settings: enabledSettings, Data: data,
		Body: mustJSON(map[string]any{
			"prompt": "knight",
			"engine": "local_demo",
			"byok":   map[string]any{"enabled": true, "apiUrl": "https://api.openai.com/v1", "apiKey": secretKey},
		}),
	})
	if badEngResp.(sdk.RuntimeResponse).Status != 400 {
		t.Fatalf("expected 400 for unsupported BYOK engine, got %+v", badEngResp)
	}

	// 4. Enable test loopback only for httptest verification
	allowBYOKLoopbackForTest = true
	defer func() { allowBYOKLoopbackForTest = false }()

	// /byok/test works and redacts leaked key on upstream error
	byokTestOK, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/byok/test", Principal: user, Settings: enabledSettings, Data: data,
		Body: mustJSON(map[string]any{
			"engine": "structured_llm",
			"byok": map[string]any{
				"enabled": true,
				"apiUrl":  llmSrv.URL + "/v1",
				"apiKey":  secretKey,
				"model":   "gpt-4o-mini",
			},
		}),
	})
	if byokTestOK.(sdk.RuntimeResponse).Status != 200 || !strings.Contains(string(byokTestOK.(sdk.RuntimeResponse).Body), `"ok":true`) {
		t.Fatalf("expected /byok/test ok=true, got %+v", byokTestOK)
	}
	byokTestBadKey, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/byok/test", Principal: user, Settings: enabledSettings, Data: data,
		Body: mustJSON(map[string]any{
			"engine": "structured_llm",
			"byok": map[string]any{
				"enabled": true,
				"apiUrl":  llmSrv.URL + "/v1",
				"apiKey":  "wrong-key-check",
			},
		}),
	})
	if strings.Contains(string(byokTestBadKey.(sdk.RuntimeResponse).Body), "wrong-key-check") {
		t.Fatalf("API key leaked in /byok/test error: %s", byokTestBadKey.(sdk.RuntimeResponse).Body)
	}

	// 5. Generate with BYOK when site has NO configured LLM, 0 balance (skipPoints=true), and daily_limit=1 (skipDailyLimit=true)
	for i := 0; i < 2; i++ {
		genResp, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
			Kind: "route", Method: "POST", Path: "/generate", Principal: user, Settings: enabledSettings, Data: data,
			Body: mustJSON(map[string]any{
				"prompt": "冰蓝科技风少年",
				"engine": "structured_llm",
				"byok": map[string]any{
					"enabled": true,
					"apiUrl":  llmSrv.URL + "/v1",
					"apiKey":  secretKey,
					"model":   "gpt-4o-mini",
				},
			}),
		})
		grt := genResp.(sdk.RuntimeResponse)
		if grt.Status != 202 {
			t.Fatalf("round %d expected 202 with BYOK even without site key, got %+v", i, grt)
		}
		var started struct{ JobID string `json:"jobId"` }
		_ = json.Unmarshal(grt.Body, &started)
		job, rt := pollUntilTerminal(t, started.JobID, enabledSettings, data, user)
		if job.Status != "succeeded" || !job.BYOKUsed {
			t.Fatalf("round %d expected BYOK success, got %+v", i, job)
		}
		jobRaw, _ := json.Marshal(job)
		writesRaw, _ := json.Marshal(rt.Writes)
		if strings.Contains(string(jobRaw), secretKey) || strings.Contains(string(writesRaw), secretKey) || strings.Contains(string(writesRaw), llmSrv.URL) {
			t.Fatalf("BYOK secret or URL leaked to persistence or job response")
		}
	}
	if pointsCharged.Load() != 0 {
		t.Fatalf("expected 0 points spend calls with byok_skip_points=true, got %d", pointsCharged.Load())
	}
	if cnt := manager.userDailyCount(utcDateKey(time.Now()), 11); cnt != 0 {
		t.Fatalf("expected daily count 0 when byok_skip_daily_limit=true, got %d", cnt)
	}

	// 6. When byok_skip_daily_limit=false & byok_skip_points=false -> enforces daily limit & attempts points check
	strictSettings := map[string]any{
		"allow_byok":            true,
		"byok_skip_points":      false,
		"byok_skip_daily_limit": false,
		"points_cost":           float64(50),
		"daily_limit":           float64(1),
		"cooldown_seconds":      float64(0),
	}
	ptsResp, _ := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind: "route", Method: "POST", Path: "/generate", Principal: user, Settings: strictSettings, Data: data,
		Body: mustJSON(map[string]any{
			"prompt": "knight",
			"engine": "structured_llm",
			"byok":   map[string]any{"enabled": true, "apiUrl": llmSrv.URL, "apiKey": secretKey},
		}),
	})
	if ptsResp.(sdk.RuntimeResponse).Status != 409 {
		t.Fatalf("expected 409 insufficient points when byok_skip_points=false, got %+v", ptsResp)
	}
}

func TestLLMFormatsAndResponseModes(t *testing.T) {
	recipeJSON := sampleRecipeJSONString()

	t.Run("OpenAIChat_Think_ContentArray_And_StreamFallback", func(t *testing.T) {
		var sawFallback atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, hasRF := body["response_format"]; hasRF {
				sawFallback.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"response_format is not supported"}}`))
				return
			}
			if _, hasTemp := body["temperature"]; hasTemp {
				sawFallback.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"temperature is not supported for reasoning model"}}`))
				return
			}
			if s, _ := body["stream"].(bool); !s {
				sawFallback.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"stream must be true"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			half := len(recipeJSON) / 2
			chunks := []string{
				"<think>internal thoughts with {fake:json}</think>\n```json\n" + recipeJSON[:half],
				recipeJSON[half:] + "\n```",
			}
			for _, ch := range chunks {
				frame, _ := json.Marshal(map[string]any{
					"choices": []map[string]any{{"delta": map[string]any{"content": ch}}},
				})
				_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
			}
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srv.Close()

		cfg := aiConfig{
			LLMApiURL:       srv.URL + "/compatible-mode/v1",
			LLMApiKey:       "key",
			LLMModel:        "qwen-max",
			LLMRenderMode:   "recipe",
			LLMAPIFormat:    llmFormatAuto,
			LLMResponseMode: llmRespAuto,
			Timeout:         5 * time.Second,
		}
		out, err := generateStructuredLLM(context.Background(), cfg, aiGenerateInput{Prompt: "test", Model: "default"})
		if err != nil || out.Recipe == nil || sawFallback.Load() < 3 {
			t.Fatalf("expected all fallbacks + SSE + think stripping to succeed, err=%v fallbacks=%d", err, sawFallback.Load())
		}
	})

	t.Run("OpenAIChat_ContentBlockArray", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"content": []map[string]any{
							{"type": "thinking", "text": "ignore me"},
							{"type": "text", "text": recipeJSON},
						},
					},
				}},
			})
		}))
		defer srv.Close()
		cfg := aiConfig{LLMApiURL: srv.URL, LLMApiKey: "k", LLMRenderMode: "recipe", Timeout: 5 * time.Second}
		out, err := generateStructuredLLM(context.Background(), cfg, aiGenerateInput{Prompt: "test", Model: "default"})
		if err != nil || out.Recipe == nil {
			t.Fatalf("content array parsing failed: %v", err)
		}
	})

	t.Run("OpenAIResponses_JSON_And_SSE", func(t *testing.T) {
		for _, mode := range []string{llmRespSync, llmRespStream} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/responses" {
					t.Fatalf("expected /v1/responses, got %s", r.URL.Path)
				}
				if mode == llmRespStream {
					w.Header().Set("Content-Type", "text/event-stream")
					half := len(recipeJSON) / 2
					_, _ = fmt.Fprintf(w, "event: response.output_text.delta\ndata: %s\n\n", mustJSON(map[string]any{"type": "response.output_text.delta", "delta": recipeJSON[:half]}))
					_, _ = fmt.Fprintf(w, "event: response.output_text.delta\ndata: %s\n\n", mustJSON(map[string]any{"type": "response.output_text.delta", "delta": recipeJSON[half:]}))
					_, _ = fmt.Fprintf(w, "event: response.completed\ndata: %s\n\n", mustJSON(map[string]any{
						"type": "response.completed",
						"response": map[string]any{"output_text": recipeJSON},
					}))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"output": []map[string]any{{
						"type": "message",
						"content": []map[string]any{
							{"type": "output_text", "text": recipeJSON},
						},
					}},
				})
			}))
			cfg := aiConfig{
				LLMApiURL:       srv.URL + "/v1",
				LLMApiKey:       "k",
				LLMAPIFormat:    llmFormatOpenAIResponses,
				LLMResponseMode: mode,
				LLMRenderMode:   "recipe",
				Timeout:         5 * time.Second,
			}
			out, err := generateStructuredLLM(context.Background(), cfg, aiGenerateInput{Prompt: "test", Model: "default"})
			srv.Close()
			if err != nil || out.Recipe == nil {
				t.Fatalf("OpenAI Responses (%s) failed: %v", mode, err)
			}
		}
	})

	t.Run("Anthropic_JSON_And_SSE", func(t *testing.T) {
		for _, mode := range []string{llmRespSync, llmRespStream} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "ant-key" || r.Header.Get("anthropic-version") == "" {
					t.Fatalf("unexpected Anthropic request path=%s headers=%v", r.URL.Path, r.Header)
				}
				if mode == llmRespStream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "event: content_block_delta\ndata: %s\n\n", mustJSON(map[string]any{
						"type":  "content_block_delta",
						"delta": map[string]any{"type": "text_delta", "text": recipeJSON},
					}))
					_, _ = fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"content": []map[string]any{
						{"type": "thinking", "thinking": "{invalid}"},
						{"type": "text", "text": recipeJSON},
					},
				})
			}))
			cfg := aiConfig{
				LLMApiURL:       srv.URL,
				LLMApiKey:       "ant-key",
				LLMAPIFormat:    llmFormatAnthropic,
				LLMResponseMode: mode,
				LLMRenderMode:   "recipe",
				Timeout:         5 * time.Second,
			}
			out, err := generateStructuredLLM(context.Background(), cfg, aiGenerateInput{Prompt: "test", Model: "default"})
			srv.Close()
			if err != nil || out.Recipe == nil {
				t.Fatalf("Anthropic (%s) failed: %v", mode, err)
			}
		}
	})

	t.Run("Gemini_JSON_And_SSE", func(t *testing.T) {
		for _, mode := range []string{llmRespSync, llmRespStream} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-goog-api-key") != "gem-key" || strings.Contains(r.URL.RawQuery, "gem-key") {
					t.Fatalf("Gemini must authenticate via x-goog-api-key header, not query")
				}
				if mode == llmRespStream {
					if !strings.Contains(r.URL.Path, ":streamGenerateContent") || r.URL.Query().Get("alt") != "sse" {
						t.Fatalf("expected streamGenerateContent?alt=sse, got %s?%s", r.URL.Path, r.URL.RawQuery)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: %s\n\n", mustJSON(map[string]any{
						"candidates": []map[string]any{{
							"content": map[string]any{"parts": []map[string]any{{"text": recipeJSON}}},
						}},
					}))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []map[string]any{{
						"content": map[string]any{
							"parts": []map[string]any{
								{"thought": true, "text": "thinking..."},
								{"text": recipeJSON},
							},
						},
					}},
				})
			}))
			cfg := aiConfig{
				LLMApiURL:       srv.URL,
				LLMApiKey:       "gem-key",
				LLMModel:        "gemini-2.5-flash",
				LLMAPIFormat:    llmFormatGemini,
				LLMResponseMode: mode,
				LLMRenderMode:   "recipe",
				Timeout:         5 * time.Second,
			}
			out, err := generateStructuredLLM(context.Background(), cfg, aiGenerateInput{Prompt: "test", Model: "default"})
			srv.Close()
			if err != nil || out.Recipe == nil {
				t.Fatalf("Gemini (%s) failed: %v", mode, err)
			}
		}
	})
}

func TestImageFormatsAndResponseModes(t *testing.T) {
	skinB64 := sampleValidSkinBase64()
	skinRaw, _ := base64.StdEncoding.DecodeString(skinB64)

	t.Run("OpenAIImages_Binary_URL_And_ResponseFormatFallback", func(t *testing.T) {
		var imgURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/download/skin.png" {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(skinRaw)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if rf, _ := body["response_format"].(string); rf == "b64_json" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Unknown parameter: response_format"}}`))
				return
			}
			if r.URL.Query().Get("mode") == "binary" {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(skinRaw)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{{"url": imgURL}},
			})
		}))
		defer srv.Close()
		imgURL = srv.URL + "/download/skin.png"

		// URL download + response_format fallback
		cfgURL := aiConfig{
			ImageApiURL:       srv.URL + "/v1/images/generations",
			ImageApiKey:       "k",
			ImageAPIMode:      "direct_uv",
			ImageAPIFormat:    imageFormatOpenAIImages,
			ImageResponseMode: imageRespB64JSON,
			Timeout:           5 * time.Second,
		}
		out, err := generateImageAPI(context.Background(), cfgURL, aiGenerateInput{Prompt: "knight", Model: "default"})
		if err != nil || out.Image == nil {
			t.Fatalf("OpenAI Images URL + fallback failed: %v", err)
		}

		// Binary PNG response directly from endpoint
		cfgBin := aiConfig{
			ImageApiURL:    srv.URL + "/v1/images/generations?mode=binary",
			ImageApiKey:    "k",
			ImageAPIMode:   "direct_uv",
			ImageAPIFormat: imageFormatOpenAIImages,
			Timeout:        5 * time.Second,
		}
		outBin, err := generateImageAPI(context.Background(), cfgBin, aiGenerateInput{Prompt: "knight", Model: "default"})
		if err != nil || outBin.Image == nil {
			t.Fatalf("OpenAI Images binary failed: %v", err)
		}
	})

	t.Run("OpenAIResponsesImage_JSON_And_SSE", func(t *testing.T) {
		for _, mode := range []string{imageRespSync, imageRespStream} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/responses" {
					t.Fatalf("expected /v1/responses, got %s", r.URL.Path)
				}
				if mode == imageRespStream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "event: response.completed\ndata: %s\n\n", mustJSON(map[string]any{
						"type": "response.completed",
						"response": map[string]any{
							"output": []map[string]any{{"type": "image_generation_call", "result": skinB64}},
						},
					}))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"output": []map[string]any{{"type": "image_generation_call", "result": skinB64}},
				})
			}))
			cfg := aiConfig{
				ImageApiURL:       srv.URL + "/v1/responses",
				ImageApiKey:       "k",
				ImageAPIMode:      "direct_uv",
				ImageAPIFormat:    imageFormatAuto,
				ImageResponseMode: mode,
				Timeout:           5 * time.Second,
			}
			out, err := generateImageAPI(context.Background(), cfg, aiGenerateInput{Prompt: "knight", Model: "default"})
			srv.Close()
			if err != nil || out.Image == nil {
				t.Fatalf("Responses Image (%s) failed: %v", mode, err)
			}
		}
	})

	t.Run("OpenAIChatImage_ImagesField_Markdown_And_SSE", func(t *testing.T) {
		for _, variant := range []string{"images_field", "markdown_data", "sse"} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch variant {
				case "images_field":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"choices": []map[string]any{{
							"message": map[string]any{
								"images": []map[string]any{{"image_url": map[string]string{"url": "data:image/png;base64," + skinB64}}},
							},
						}},
					})
				case "markdown_data":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"choices": []map[string]any{{
							"message": map[string]any{
								"content": "Here is your skin:\n![skin](data:image/png;base64," + skinB64 + ")",
							},
						}},
					})
				case "sse":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: %s\n\n", mustJSON(map[string]any{
						"choices": []map[string]any{{
							"delta": map[string]any{"content": "![skin](data:image/png;base64," + skinB64 + ")"},
						}},
					}))
					_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
				}
			}))
			cfg := aiConfig{
				ImageApiURL:       srv.URL + "/v1/chat/completions",
				ImageApiKey:       "k",
				ImageAPIMode:      "direct_uv",
				ImageAPIFormat:    imageFormatAuto,
				ImageResponseMode: imageRespAuto,
				Timeout:           5 * time.Second,
			}
			if variant == "sse" {
				cfg.ImageResponseMode = imageRespStream
			}
			out, err := generateImageAPI(context.Background(), cfg, aiGenerateInput{Prompt: "knight", Model: "default"})
			srv.Close()
			if err != nil || out.Image == nil {
				t.Fatalf("ChatImage (%s) failed: %v", variant, err)
			}
		}
	})

	t.Run("Gemini_GenerateContent_And_ImagenPredict", func(t *testing.T) {
		gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("x-goog-api-key") != "gem-img-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{{
					"content": map[string]any{
						"parts": []map[string]any{
							{"inlineData": map[string]string{"mimeType": "image/png", "data": skinB64}},
						},
					},
				}},
			})
		}))
		defer gemSrv.Close()

		cfgGem := aiConfig{
			ImageApiURL:    gemSrv.URL,
			ImageApiKey:    "gem-img-key",
			ImageModel:     "gemini-2.5-flash-image",
			ImageAPIMode:   "direct_uv",
			ImageAPIFormat: imageFormatGemini,
			Timeout:        5 * time.Second,
		}
		outGem, err := generateImageAPI(context.Background(), cfgGem, aiGenerateInput{Prompt: "knight", Model: "default"})
		if err != nil || outGem.Image == nil {
			t.Fatalf("Gemini generateContent image failed: %v", err)
		}

		imgPredictSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"predictions": []map[string]string{{"bytesBase64Encoded": skinB64}},
			})
		}))
		defer imgPredictSrv.Close()

		cfgPredict := aiConfig{
			ImageApiURL:    imgPredictSrv.URL + "/v1beta/models/imagen-3:predict",
			ImageApiKey:    "gem-img-key",
			ImageAPIMode:   "direct_uv",
			ImageAPIFormat: imageFormatAuto,
			Timeout:        5 * time.Second,
		}
		outPredict, err := generateImageAPI(context.Background(), cfgPredict, aiGenerateInput{Prompt: "knight", Model: "default"})
		if err != nil || outPredict.Image == nil {
			t.Fatalf("Imagen predict image failed: %v", err)
		}

		// WebP friendly error
		webpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "))
		}))
		defer webpSrv.Close()
		cfgWebp := aiConfig{
			ImageApiURL:    webpSrv.URL + "/v1/images/generations",
			ImageApiKey:    "k",
			ImageAPIFormat: imageFormatOpenAIImages,
			Timeout:        5 * time.Second,
		}
		if _, err := generateImageAPI(context.Background(), cfgWebp, aiGenerateInput{Prompt: "knight", Model: "default"}); err == nil || !strings.Contains(err.Error(), "WebP") {
			t.Fatalf("expected friendly WebP message, got: %v", err)
		}
		_ = image.Rect(0, 0, 64, 64)
	})
}

func TestRelaySanitized400FallbackAndReasoningEffort(t *testing.T) {
	redacted400 := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"message": "上游拒绝了本次请求：请求参数不被接受，请检查后重试"},
		})
	}

	t.Run("strips temp and response_format on generic relay 400", func(t *testing.T) {
		var attempts int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ok := body["temperature"]; ok {
				redacted400(w)
				return
			}
			if _, ok := body["response_format"]; ok {
				redacted400(w)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": `{"ok":true}`}}},
			})
		}))
		defer srv.Close()

		cfg := aiConfig{LLMApiURL: srv.URL, LLMApiKey: "k", LLMModel: "gpt-6.3-astra", LLMAPIFormat: llmFormatOpenAIChat, LLMResponseMode: llmRespAuto, Timeout: 5 * time.Second}
		got, err := callStructuredLLMText(context.Background(), cfg, "gpt-6.3-astra", "sys", "hi", nil, nil)
		if err != nil || !strings.Contains(got, `"ok":true`) || attempts != 2 {
			t.Fatalf("expected success on attempt 2, attempts=%d got=%q err=%v", attempts, got, err)
		}
	})

	t.Run("escalates to stream SSE on generic relay 400", func(t *testing.T) {
		var attempts int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			stream, _ := body["stream"].(bool)
			if !stream {
				redacted400(w)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"ok\\\":true}\"}}]}\n\ndata: [DONE]\n\n"))
		}))
		defer srv.Close()

		cfg := aiConfig{LLMApiURL: srv.URL, LLMApiKey: "k", LLMModel: "gpt-6.3-astra", LLMAPIFormat: llmFormatOpenAIChat, LLMResponseMode: llmRespAuto, Timeout: 5 * time.Second}
		got, err := callStructuredLLMText(context.Background(), cfg, "gpt-6.3-astra", "sys", "hi", nil, nil)
		if err != nil || !strings.Contains(got, `"ok":true`) || attempts != 3 {
			t.Fatalf("expected SSE fallback success on attempt 3, attempts=%d got=%q err=%v", attempts, got, err)
		}
	})

	t.Run("folds system role to user on generic relay 400", func(t *testing.T) {
		var attempts int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			msgs, _ := body["messages"].([]any)
			for _, m := range msgs {
				if mm, ok := m.(map[string]any); ok && mm["role"] == "system" {
					redacted400(w)
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": `{"ok":true}`}}},
			})
		}))
		defer srv.Close()

		cfg := aiConfig{LLMApiURL: srv.URL, LLMApiKey: "k", LLMModel: "o-relay", LLMAPIFormat: llmFormatOpenAIChat, LLMResponseMode: llmRespAuto, Timeout: 5 * time.Second}
		got, err := callStructuredLLMText(context.Background(), cfg, "o-relay", "SYS_PROMPT", "USER_PROMPT", nil, nil)
		if err != nil || !strings.Contains(got, `"ok":true`) || attempts != 4 {
			t.Fatalf("expected folded system success on attempt 4, attempts=%d got=%q err=%v", attempts, got, err)
		}
	})

	t.Run("reasoning_effort mapped per protocol and stripped on 400", func(t *testing.T) {
		// OpenAI Chat: sends reasoning_effort, strips on 400.
		var chatSawEffort bool
		var chatAttempts int
		chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			chatAttempts++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if v, ok := body["reasoning_effort"].(string); ok {
				if v == "low" {
					chatSawEffort = true
				}
				redacted400(w)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": `{"ok":true}`}}},
			})
		}))
		defer chatSrv.Close()
		cfgChat := aiConfig{LLMApiURL: chatSrv.URL, LLMApiKey: "k", LLMAPIFormat: llmFormatOpenAIChat, LLMResponseMode: llmRespAuto, LLMReasoningEffort: "low", Timeout: 5 * time.Second}
		if _, err := callStructuredLLMText(context.Background(), cfgChat, "m", "s", "u", nil, nil); err != nil || !chatSawEffort || chatAttempts != 2 {
			t.Fatalf("chat reasoning failed: saw=%v attempts=%d err=%v", chatSawEffort, chatAttempts, err)
		}

		// OpenAI Responses: sends reasoning.effort.
		var respEffort string
		respSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if rm, ok := body["reasoning"].(map[string]any); ok {
				respEffort, _ = rm["effort"].(string)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"output_text": `{"ok":true}`})
		}))
		defer respSrv.Close()
		cfgResp := aiConfig{LLMApiURL: respSrv.URL, LLMApiKey: "k", LLMAPIFormat: llmFormatOpenAIResponses, LLMReasoningEffort: "medium", Timeout: 5 * time.Second}
		if _, err := callStructuredLLMText(context.Background(), cfgResp, "m", "s", "u", nil, nil); err != nil || respEffort != "medium" {
			t.Fatalf("responses reasoning failed: effort=%q err=%v", respEffort, err)
		}

		// Anthropic: sends thinking and omits temperature.
		var antHasTemp, antHasThinking bool
		antSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, antHasTemp = body["temperature"]
			_, antHasThinking = body["thinking"]
			_ = json.NewEncoder(w).Encode(map[string]any{"content": []map[string]string{{"type": "text", "text": `{"ok":true}`}}})
		}))
		defer antSrv.Close()
		cfgAnt := aiConfig{LLMApiURL: antSrv.URL, LLMApiKey: "k", LLMAPIFormat: llmFormatAnthropic, LLMReasoningEffort: "low", Timeout: 5 * time.Second}
		if _, err := callStructuredLLMText(context.Background(), cfgAnt, "claude", "s", "u", nil, nil); err != nil || antHasTemp || !antHasThinking {
			t.Fatalf("anthropic thinking failed: hasTemp=%v hasThinking=%v err=%v", antHasTemp, antHasThinking, err)
		}

		// Gemini: sends generationConfig.thinkingConfig.
		var gemBudget float64 = -1
		gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if gc, ok := body["generationConfig"].(map[string]any); ok {
				if tc, ok := gc["thinkingConfig"].(map[string]any); ok {
					gemBudget, _ = tc["thinkingBudget"].(float64)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]string{{"text": `{"ok":true}`}}}}},
			})
		}))
		defer gemSrv.Close()
		cfgGem := aiConfig{LLMApiURL: gemSrv.URL, LLMApiKey: "k", LLMAPIFormat: llmFormatGemini, LLMReasoningEffort: "none", Timeout: 5 * time.Second}
		if _, err := callStructuredLLMText(context.Background(), cfgGem, "gemini-2.5-flash", "s", "u", nil, nil); err != nil || gemBudget != 0 {
			t.Fatalf("gemini thinkingBudget failed: budget=%v err=%v", gemBudget, err)
		}
	})

	t.Run("does not retry non-param 400 model_not_found", func(t *testing.T) {
		var attempts int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts++
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "model_not_found: bad-model"}})
		}))
		defer srv.Close()
		cfg := aiConfig{LLMApiURL: srv.URL, LLMApiKey: "k", LLMAPIFormat: llmFormatOpenAIChat, LLMResponseMode: llmRespAuto, Timeout: 5 * time.Second}
		_, err := callStructuredLLMText(context.Background(), cfg, "bad-model", "s", "u", nil, nil)
		if err == nil || attempts != 1 {
			t.Fatalf("expected single attempt for model_not_found, attempts=%d err=%v", attempts, err)
		}
	})
}
