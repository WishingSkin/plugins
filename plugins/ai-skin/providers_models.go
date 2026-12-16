package main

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

const maxUpstreamModelsReturned = 200

func normalizeOpenAIModelsURL(rawURL string) string {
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

func normalizeAnthropicModelsURL(rawURL string) string {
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

func normalizeGeminiModelsURL(rawURL string) string {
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

func fetchUpstreamModels(ctx context.Context, rawURL, apiKey, configuredFormat string, isImageTarget, allowPrivate, strictPublic bool, timeout time.Duration) ([]string, error) {
	if strings.TrimSpace(rawURL) == "" {
		return nil, errors.New("未填写接口地址")
	}
	if timeout <= 0 || timeout > 25*time.Second {
		timeout = 25 * time.Second
	}

	var resolvedFormat string
	if isImageTarget {
		switch resolveImageFormat(configuredFormat, rawURL) {
		case imageFormatGemini:
			resolvedFormat = llmFormatGemini
		default:
			resolvedFormat = llmFormatOpenAIChat
		}
	} else {
		resolvedFormat = resolveLLMFormat(configuredFormat, rawURL)
	}

	var endpoint string
	switch resolvedFormat {
	case llmFormatAnthropic:
		endpoint = normalizeAnthropicModelsURL(rawURL)
	case llmFormatGemini:
		endpoint = normalizeGeminiModelsURL(rawURL)
	default:
		endpoint = normalizeOpenAIModelsURL(rawURL)
	}

	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, timeout)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		switch resolvedFormat {
		case llmFormatAnthropic:
			req.Header.Set("x-api-key", apiKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		case llmFormatGemini:
			req.Header.Set("x-goog-api-key", apiKey)
		default:
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取模型列表连接失败: %s", redactSecret(err.Error(), apiKey))
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamJSONBytes))
	if err != nil {
		return nil, fmt.Errorf("读取模型列表响应失败: %s", redactSecret(err.Error(), apiKey))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, upstreamHTTPError("模型列表接口", resp.StatusCode, bodyBytes, apiKey)
	}

	models, parseErr := parseModelsListJSON(bodyBytes)
	if parseErr != nil {
		return nil, parseErr
	}
	return models, nil
}

func parseModelsListJSON(bodyBytes []byte) ([]string, error) {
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
	if len(out) > maxUpstreamModelsReturned {
		out = out[:maxUpstreamModelsReturned]
	}
	return out, nil
}
