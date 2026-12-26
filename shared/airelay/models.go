package airelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	// MaxUpstreamModelsReturned caps the number of model IDs returned from upstream discovery.
	MaxUpstreamModelsReturned = 200
	maxModelsJSONBytes        = 2 << 20
)

// NormalizeOpenAIModelsURL converts a base or endpoint URL into an OpenAI-compatible /models URL.
func NormalizeOpenAIModelsURL(rawURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	u.RawQuery = ""
	u.Fragment = ""
	p := strings.TrimRight(u.Path, "/")
	lowP := strings.ToLower(p)

	for _, suffix := range []string{
		"/chat/completions",
		"/completions",
		"/responses",
		"/images/generations",
		"/images/edits",
		"/models",
	} {
		if strings.HasSuffix(lowP, suffix) {
			p = strings.TrimRight(p[:len(p)-len(suffix)], "/")
			lowP = strings.ToLower(p)
			break
		}
	}

	if p == "" {
		u.Path = "/v1/models"
		return u.String()
	}
	lastSeg := p
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		lastSeg = p[idx+1:]
	}
	if strings.HasSuffix(lowP, "/openai") ||
		strings.HasSuffix(lowP, "/v1beta/openai") ||
		strings.HasSuffix(lowP, "/compatible-mode/v1") ||
		strings.HasSuffix(lowP, "/api/paas/v4") ||
		reVersionSegment.MatchString(lastSeg) {
		u.Path = p + "/models"
		return u.String()
	}
	u.Path = p + "/v1/models"
	return u.String()
}

// NormalizeAnthropicModelsURL converts a base or /messages URL into an Anthropic /models URL.
func NormalizeAnthropicModelsURL(rawURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	u.RawQuery = ""
	u.Fragment = ""
	p := strings.TrimRight(u.Path, "/")
	lowP := strings.ToLower(p)
	for _, suffix := range []string{"/messages", "/models"} {
		if strings.HasSuffix(lowP, suffix) {
			p = strings.TrimRight(p[:len(p)-len(suffix)], "/")
			lowP = strings.ToLower(p)
			break
		}
	}
	if p == "" {
		u.Path = "/v1/models"
		return u.String()
	}
	lastSeg := p
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		lastSeg = p[idx+1:]
	}
	if reVersionSegment.MatchString(lastSeg) {
		u.Path = p + "/models"
		return u.String()
	}
	u.Path = p + "/v1/models"
	return u.String()
}

// NormalizeGeminiModelsURL converts a base or :generateContent URL into a Gemini /models URL.
func NormalizeGeminiModelsURL(rawURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	u.RawQuery = ""
	u.Fragment = ""
	p := strings.TrimRight(u.Path, "/")
	lowP := strings.ToLower(p)
	for _, marker := range []string{":generatecontent", ":streamgeneratecontent", ":predict"} {
		if idx := strings.LastIndex(lowP, marker); idx >= 0 {
			p = strings.TrimRight(p[:idx], "/")
			lowP = strings.ToLower(p)
			break
		}
	}
	if idx := strings.LastIndex(lowP, "/models/"); idx >= 0 {
		u.Path = p[:idx] + "/models"
		return u.String()
	}
	if strings.HasSuffix(lowP, "/models") {
		u.Path = p
		return u.String()
	}
	if p == "" {
		u.Path = "/v1beta/models"
		return u.String()
	}
	if strings.HasSuffix(lowP, "/v1beta") || strings.HasSuffix(lowP, "/v1") || strings.HasSuffix(lowP, "/v1alpha") {
		u.Path = p + "/models"
		return u.String()
	}
	u.Path = p + "/v1beta/models"
	return u.String()
}

// ParseModelsListJSON extracts deduplicated sorted model IDs from OpenAI/Anthropic/Gemini JSON payloads.
func ParseModelsListJSON(bodyBytes []byte) ([]string, error) {
	var payload struct {
		Data []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		var direct []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err2 := json.Unmarshal(bodyBytes, &direct); err2 != nil {
			return nil, errors.New("上游未返回有效模型列表 JSON")
		}
		payload.Data = direct
	}

	seen := map[string]struct{}{}
	out := make([]string, 0, len(payload.Data)+len(payload.Models))
	addName := func(raw string) {
		name := strings.TrimSpace(raw)
		name = strings.TrimPrefix(name, "models/")
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, item := range payload.Data {
		if item.ID != "" {
			addName(item.ID)
		} else {
			addName(item.Name)
		}
	}
	for _, item := range payload.Models {
		if item.ID != "" {
			addName(item.ID)
		} else {
			addName(item.Name)
		}
	}

	sort.Strings(out)
	if len(out) > MaxUpstreamModelsReturned {
		out = out[:MaxUpstreamModelsReturned]
	}
	return out, nil
}

// FetchUpstreamModels queries an upstream OpenAI, Anthropic, or Gemini /models endpoint
// using the shared SSRF-safe pooled client.
func FetchUpstreamModels(ctx context.Context, rawURL, apiKey, format string, opts ClientOptions) ([]string, error) {
	if strings.TrimSpace(rawURL) == "" {
		return nil, errors.New("未填写接口地址")
	}
	timeout := opts.Timeout
	if timeout <= 0 || timeout > 25*time.Second {
		timeout = 25 * time.Second
	}
	opts.Timeout = timeout

	normFmt := strings.ToLower(strings.TrimSpace(format))
	var endpoint string
	switch normFmt {
	case "anthropic":
		endpoint = NormalizeAnthropicModelsURL(rawURL)
	case "gemini":
		endpoint = NormalizeGeminiModelsURL(rawURL)
	default:
		normFmt = "openai"
		endpoint = NormalizeOpenAIModelsURL(rawURL)
	}

	client, err := NewSafeClient(endpoint, opts)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		switch normFmt {
		case "anthropic":
			req.Header.Set("x-api-key", apiKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		case "gemini":
			req.Header.Set("x-goog-api-key", apiKey)
		default:
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取模型列表连接失败: %s", RedactSecret(err.Error(), apiKey))
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsJSONBytes))
	if err != nil {
		return nil, fmt.Errorf("读取模型列表响应失败: %s", RedactSecret(err.Error(), apiKey))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, FormatUpstreamHTTPError("模型列表接口", normFmt, resp.StatusCode, bodyBytes, apiKey, false)
	}
	return ParseModelsListJSON(bodyBytes)
}
