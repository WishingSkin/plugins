package airelay

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidateTargetURLAndSSRF(t *testing.T) {
	// Link-local metadata IP must always be rejected.
	if _, _, err := ValidateTargetURL("http://169.254.169.254/latest/meta-data", ClientOptions{AllowPrivate: true}); err == nil {
		t.Fatal("expected link-local metadata IP to be rejected")
	}
	if _, _, err := ValidateTargetURL("https://169.254.169.254/v1", ClientOptions{StrictPublicHTTPS: true}); err == nil {
		t.Fatal("expected link-local HTTPS to be rejected")
	}

	// Private IP rejected by default, allowed when AllowPrivate is true (non-strict).
	if _, _, err := ValidateTargetURL("http://192.168.1.5:8080/v1", ClientOptions{}); err == nil {
		t.Fatal("expected private HTTP to be rejected by default")
	}
	if _, _, err := ValidateTargetURL("http://192.168.1.5:8080/v1", ClientOptions{AllowPrivate: true}); err != nil {
		t.Fatalf("expected private HTTP to be allowed when AllowPrivate=true, got %v", err)
	}

	// StrictPublicHTTPS rejects private IPs and loopback unless AllowLoopbackForTest.
	if _, _, err := ValidateTargetURL("https://10.0.0.5/v1", ClientOptions{StrictPublicHTTPS: true, AllowPrivate: true}); err == nil {
		t.Fatal("expected strict public mode to reject private IP")
	}
	if _, _, err := ValidateTargetURL("http://127.0.0.1:8080/v1", ClientOptions{StrictPublicHTTPS: true}); err == nil {
		t.Fatal("expected strict public mode to reject loopback HTTP")
	}
	if _, isLoop, err := ValidateTargetURL("http://127.0.0.1:8080/v1", ClientOptions{StrictPublicHTTPS: true, AllowLoopbackForTest: true}); err != nil || !isLoop {
		t.Fatalf("expected loopback test override to succeed, got isLoop=%v err=%v", isLoop, err)
	}
	if _, _, err := ValidateTargetURL("https://api.openai.com/v1/chat/completions", ClientOptions{StrictPublicHTTPS: true}); err != nil {
		t.Fatalf("expected public HTTPS URL to pass, got %v", err)
	}

	// Forbidden IP check.
	if !IsForbiddenIP(net.ParseIP("169.254.169.254")) || !IsForbiddenIP(net.ParseIP("0.0.0.0")) || !IsForbiddenIP(net.ParseIP("224.0.0.1")) {
		t.Fatal("expected link-local, unspecified, and multicast IPs to be forbidden")
	}
	if IsForbiddenIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("expected public IP 8.8.8.8 not to be forbidden")
	}
}

func TestReservedAndCloudMetadataIPBlocking(t *testing.T) {
	// Alibaba Cloud metadata IP (plain IPv4 and IPv4-mapped IPv6) must ALWAYS be forbidden, even with AllowPrivate=true.
	for _, rawIP := range []string{"100.100.100.200", "::ffff:100.100.100.200", "169.254.169.254", "::ffff:169.254.169.254"} {
		ip := net.ParseIP(rawIP)
		if !IsForbiddenIP(ip) {
			t.Fatalf("IsForbiddenIP(%s) = false, want true", rawIP)
		}
		if !IsSpecialOrNonPublicIP(ip) {
			t.Fatalf("IsSpecialOrNonPublicIP(%s) = false, want true", rawIP)
		}
	}
	for _, rawURL := range []string{
		"http://100.100.100.200/latest/meta-data",
		"https://100.100.100.200/latest/meta-data",
		"https://[::ffff:100.100.100.200]/latest/meta-data",
	} {
		if _, _, err := ValidateTargetURL(rawURL, ClientOptions{AllowPrivate: true}); err == nil {
			t.Fatalf("ValidateTargetURL(%s, AllowPrivate=true) must reject cloud metadata IP", rawURL)
		}
		if _, _, err := ValidateTargetURL(rawURL, ClientOptions{StrictPublicHTTPS: true}); err == nil {
			t.Fatalf("ValidateTargetURL(%s, StrictPublicHTTPS=true) must reject cloud metadata IP", rawURL)
		}
	}

	// Special-use / reserved / non-public ranges must be blocked by IsSpecialOrNonPublicIP
	// and rejected by ValidateTargetURL in both StrictPublicHTTPS and default (!AllowPrivate) modes.
	specialIPs := []string{
		"100.64.0.1",
		"::ffff:100.64.0.1",
		"0.0.0.1",
		"192.0.0.1",
		"192.0.2.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"240.0.0.1",
		"::",
		"100::1",
		"2001:db8::1",
		"fec0::1",
		"127.0.0.1",
		"10.0.0.1",
	}
	for _, rawIP := range specialIPs {
		ip := net.ParseIP(rawIP)
		if !IsSpecialOrNonPublicIP(ip) {
			t.Fatalf("IsSpecialOrNonPublicIP(%s) = false, want true", rawIP)
		}
		host := rawIP
		if strings.Contains(rawIP, ":") {
			host = "[" + rawIP + "]"
		}
		target := "https://" + host + "/v1"
		if _, _, err := ValidateTargetURL(target, ClientOptions{StrictPublicHTTPS: true}); err == nil {
			t.Fatalf("ValidateTargetURL(%s, StrictPublicHTTPS=true) expected error", target)
		}
		if rawIP != "127.0.0.1" {
			if _, _, err := ValidateTargetURL(target, ClientOptions{AllowPrivate: false}); err == nil {
				t.Fatalf("ValidateTargetURL(%s, AllowPrivate=false) expected error", target)
			}
		}
	}

	// Public unicast IPs must pass IsSpecialOrNonPublicIP and ValidateTargetURL.
	for _, pubIP := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		ip := net.ParseIP(pubIP)
		if IsForbiddenIP(ip) || IsSpecialOrNonPublicIP(ip) {
			t.Fatalf("public IP %s wrongly flagged as forbidden/non-public", pubIP)
		}
	}
}

func TestNewSafeClientBlocksRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/secret", http.StatusFound)
	}))
	defer srv.Close()

	c, err := NewSafeClient(srv.URL, ClientOptions{StrictPublicHTTPS: true, AllowLoopbackForTest: true, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect to stop at 302, got %d", resp.StatusCode)
	}
}

func TestRedactSecret(t *testing.T) {
	raw := "Bearer sk-abc+123/xyz query=sk-abc%2B123%2Fxyz"
	out := RedactSecret(raw, "sk-abc+123/xyz")
	if strings.Contains(out, "sk-abc") || strings.Count(out, "[REDACTED]") != 2 {
		t.Fatalf("unexpected redaction output: %q", out)
	}
}

func TestReasoningEffortAndPresets(t *testing.T) {
	cases := map[string]string{
		"":       "",
		"auto":   "",
		"AUTO":   "",
		"none":   "none",
		"LOW":    "low",
		"medium": "medium",
		"high":   "high",
		"ultra":  "",
	}
	for in, want := range cases {
		if got := NormalizeReasoningEffort(in); got != want {
			t.Fatalf("NormalizeReasoningEffort(%q) = %q, want %q", in, got, want)
		}
	}
	if b, ok := ReasoningEffortBudget("none", false); ok || b != 0 {
		t.Fatalf("expected none with allowZero=false to return false, got %d %v", b, ok)
	}
	if b, ok := ReasoningEffortBudget("none", true); !ok || b != 0 {
		t.Fatalf("expected none with allowZero=true to return 0/true, got %d %v", b, ok)
	}
	if b, ok := ReasoningEffortBudget("medium", false); !ok || b != 4096 {
		t.Fatalf("expected medium budget 4096, got %d %v", b, ok)
	}
	presets := Presets()
	if len(presets) != 3 {
		t.Fatalf("expected 3 presets, got %d", len(presets))
	}
	p, ok := LookupPreset("BALANCED_MEDIUM")
	if !ok || p.ReasoningEffort != "medium" || p.RecommendedTimeoutSec != 180 {
		t.Fatalf("unexpected balanced preset: %+v %v", p, ok)
	}
}

func TestUpstreamErrorHelpers(t *testing.T) {
	if !IsNonParamUpstreamError([]byte(`{"error":{"code":"invalid_api_key"}}`)) {
		t.Fatal("expected invalid_api_key to be non-param error")
	}
	if IsNonParamUpstreamError([]byte(`{"error":{"message":"上游拒绝了本次请求：请求参数不被接受"}}`)) {
		t.Fatal("expected sanitized parameter error to remain retryable")
	}
	err := FormatUpstreamHTTPError("图像重绘模型", "openai_images", 400, []byte(`{"error":{"message":"bad key sk-secret"}}`), "sk-secret", true)
	msg := err.Error()
	if strings.Contains(msg, "sk-secret") || !strings.Contains(msg, "[REDACTED]") || !strings.Contains(msg, "openai_images") || !strings.Contains(msg, "已尝试降级") {
		t.Fatalf("unexpected formatted error: %q", msg)
	}
}

func TestEndpointAndImagePayloadHelpers(t *testing.T) {
	if got := NormalizeOpenAIStyleEndpoint("https://relay.example/v1", "/v1/chat/completions", "/chat/completions"); got != "https://relay.example/v1/chat/completions" {
		t.Fatalf("unexpected chat endpoint: %q", got)
	}
	if got := NormalizeOpenAIStyleEndpoint("https://relay.example/v1", "/v1/images/edits", "/images/edits"); got != "https://relay.example/v1/images/edits" {
		t.Fatalf("unexpected images edits endpoint: %q", got)
	}
	if got := NormalizeOpenAIStyleEndpoint("https://relay.example/v1beta/openai", "/v1/chat/completions", "/chat/completions"); got != "https://relay.example/v1beta/openai/chat/completions" {
		t.Fatalf("unexpected v1beta openai endpoint: %q", got)
	}
	if got := StripDataURL("data:image/png;base64,iVBORw0KGgo="); got != "iVBORw0KGgo=" {
		t.Fatalf("unexpected StripDataURL: %q", got)
	}
	b64, u := ExtractImagePayloadFromJSON([]byte(`{"data":[{"b64_json":"AAAA"}]}`))
	if b64 != "AAAA" || u != "" {
		t.Fatalf("expected b64_json AAAA, got %q %q", b64, u)
	}
	b64, u = ExtractImagePayloadFromJSON([]byte(`{"choices":[{"message":{"images":[{"url":"https://img.example/a.png"}]}}]}`))
	if b64 != "" || u != "https://img.example/a.png" {
		t.Fatalf("expected url, got %q %q", b64, u)
	}
}

func TestModelsURLNormalizationAndFetch(t *testing.T) {
	if got := NormalizeOpenAIModelsURL("https://relay.example/v1/chat/completions"); got != "https://relay.example/v1/models" {
		t.Fatalf("unexpected openai models url: %q", got)
	}
	if got := NormalizeAnthropicModelsURL("https://api.anthropic.com/v1/messages"); got != "https://api.anthropic.com/v1/models" {
		t.Fatalf("unexpected anthropic models url: %q", got)
	}
	if got := NormalizeGeminiModelsURL("https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent"); got != "https://generativelanguage.googleapis.com/v1beta/models" {
		t.Fatalf("unexpected gemini models url: %q", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer sk-models" {
			gotKey := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key ` + gotKey + `"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-image-1"},{"id":"gpt-4o-mini"},{"id":"gpt-image-1"}]}`))
	}))
	defer srv.Close()

	models, err := FetchUpstreamModels(t.Context(), srv.URL+"/v1/images/edits", "sk-models", "openai", ClientOptions{
		StrictPublicHTTPS:    true,
		AllowLoopbackForTest: true,
		Timeout:              5 * time.Second,
	})
	if err != nil || len(models) != 2 || models[0] != "gpt-4o-mini" || models[1] != "gpt-image-1" {
		t.Fatalf("unexpected models result: %v err=%v", models, err)
	}
	if _, err := FetchUpstreamModels(t.Context(), srv.URL+"/v1/images/edits", "sk-wrong-secret", "openai", ClientOptions{
		StrictPublicHTTPS:    true,
		AllowLoopbackForTest: true,
		Timeout:              5 * time.Second,
	}); err == nil || strings.Contains(err.Error(), "sk-wrong-secret") || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected redacted error on unauthorized models fetch, got %v", err)
	}
}

func TestExtractJSONObjectAndCallTextProtocols(t *testing.T) {
	fenced := "Sure!\n```json\n{\"palette\":{\"A\":\"#ff0000\",\".\":\"transparent\"},\"rows\":[\"A.\"]}\n```\nHope this helps."
	got := ExtractJSONObject(fenced)
	if got != `{"palette":{"A":"#ff0000",".":"transparent"},"rows":["A."]}` {
		t.Fatalf("unexpected ExtractJSONObject: %q", got)
	}

	// OpenAI Chat: sanitized 400 fallback to stripped params + SSE response.
	calls := 0
	chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"上游拒绝了本次请求：请求参数不被接受"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"ok\\\":true\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"}\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer chatSrv.Close()

	txt, err := CallText(t.Context(), TextRequest{
		APIURL:          chatSrv.URL + "/v1/chat/completions",
		APIKey:          "sk-chat-test",
		Model:           "gpt-6.3-astra",
		APIFormat:       "openai_chat",
		ResponseMode:    "auto",
		ReasoningEffort: "low",
		SystemPrompt:    "json only",
		UserText:        "ping",
		Client:          ClientOptions{StrictPublicHTTPS: true, AllowLoopbackForTest: true, Timeout: 5 * time.Second},
	})
	if err != nil || txt != `{"ok":true}` || calls != 2 {
		t.Fatalf("CallText openai_chat failed: txt=%q calls=%d err=%v", txt, calls, err)
	}

	// OpenAI Responses, Anthropic, and Gemini JSON responses.
	multiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/responses"):
			_, _ = w.Write([]byte(`{"output":[{"content":[{"type":"output_text","text":"{\"src\":\"responses\"}"}]}]}`))
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"{\"src\":\"anthropic\"}"}]}`))
		case strings.Contains(r.URL.Path, ":generateContent"):
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"src\":\"gemini\"}"}]}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer multiSrv.Close()

	for _, tc := range []struct {
		url, format, want string
	}{
		{multiSrv.URL + "/v1/responses", "openai_responses", `{"src":"responses"}`},
		{multiSrv.URL + "/v1/messages", "anthropic", `{"src":"anthropic"}`},
		{multiSrv.URL + "/v1beta", "gemini", `{"src":"gemini"}`},
	} {
		out, err := CallText(t.Context(), TextRequest{
			APIURL:    tc.url,
			APIKey:    "sk-multi",
			APIFormat: tc.format,
			UserText:  "hi",
			Client:    ClientOptions{StrictPublicHTTPS: true, AllowLoopbackForTest: true, Timeout: 5 * time.Second},
		})
		if err != nil || out != tc.want {
			t.Fatalf("CallText %s failed: got=%q want=%q err=%v", tc.format, out, tc.want, err)
		}
	}
}
