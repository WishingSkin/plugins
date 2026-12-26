package airelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	LLMFormatAuto            = "auto"
	LLMFormatOpenAIChat      = "openai_chat"
	LLMFormatOpenAIResponses = "openai_responses"
	LLMFormatAnthropic       = "anthropic"
	LLMFormatGemini          = "gemini"

	LLMRespAuto   = "auto"
	LLMRespSync   = "sync"
	LLMRespStream = "stream"

	maxTextJSONBytes   = 2 << 20
	maxTextStreamBytes = 4 << 20
)

// TextRequest configures a cross-protocol LLM text (and optional multimodal PNG) request.
type TextRequest struct {
	APIURL          string
	APIKey          string
	Model           string
	APIFormat       string
	ResponseMode    string
	ReasoningEffort string
	SystemPrompt    string
	UserText        string
	RefImagePNG     []byte
	Client          ClientOptions
}

// NormalizeLLMFormat normalizes a configured LLM protocol identifier.
func NormalizeLLMFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case LLMFormatOpenAIChat, LLMFormatOpenAIResponses, LLMFormatAnthropic, LLMFormatGemini:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return LLMFormatAuto
	}
}

// NormalizeLLMResponseMode normalizes a configured LLM response mode.
func NormalizeLLMResponseMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case LLMRespSync, LLMRespStream:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return LLMRespAuto
	}
}

// ResolveLLMFormat determines the concrete protocol from configured format or target URL.
func ResolveLLMFormat(configured, rawURL string) string {
	if norm := NormalizeLLMFormat(configured); norm != LLMFormatAuto {
		return norm
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return LLMFormatOpenAIChat
	}
	lowPath := strings.ToLower(strings.TrimRight(u.Path, "/"))
	lowHost := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(lowPath, "/messages") || strings.Contains(lowHost, "anthropic.com"):
		return LLMFormatAnthropic
	case strings.HasSuffix(lowPath, "/responses"):
		return LLMFormatOpenAIResponses
	case strings.Contains(lowPath, ":generatecontent") || strings.Contains(lowPath, ":streamgeneratecontent") ||
		(strings.Contains(lowHost, "generativelanguage.googleapis.com") && !strings.Contains(lowPath, "/openai")):
		return LLMFormatGemini
	default:
		return LLMFormatOpenAIChat
	}
}

// NormalizeGeminiEndpoint converts a base URL or :generateContent URL into the target Gemini endpoint.
func NormalizeGeminiEndpoint(rawURL, modelName string, stream bool) string {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	p := strings.TrimRight(u.Path, "/")
	lowP := strings.ToLower(p)
	action := "generateContent"
	if stream {
		action = "streamGenerateContent"
	}

	switch {
	case strings.Contains(lowP, ":predict"):
		return trimmed
	case strings.Contains(lowP, ":generatecontent"):
		if stream {
			idx := strings.LastIndex(lowP, ":generatecontent")
			u.Path = p[:idx] + ":streamGenerateContent"
			q := u.Query()
			if !q.Has("alt") {
				q.Set("alt", "sse")
			}
			u.RawQuery = q.Encode()
		}
		return u.String()
	case strings.Contains(lowP, ":streamgeneratecontent"):
		if !stream {
			idx := strings.LastIndex(lowP, ":streamgeneratecontent")
			u.Path = p[:idx] + ":generateContent"
			q := u.Query()
			q.Del("alt")
			u.RawQuery = q.Encode()
		} else {
			q := u.Query()
			if !q.Has("alt") {
				q.Set("alt", "sse")
				u.RawQuery = q.Encode()
			}
		}
		return u.String()
	}

	escModel := url.PathEscape(modelName)
	switch {
	case p == "":
		u.Path = "/v1beta/models/" + escModel + ":" + action
	case strings.HasSuffix(lowP, "/v1beta") || strings.HasSuffix(lowP, "/v1") || strings.HasSuffix(lowP, "/v1alpha"):
		u.Path = p + "/models/" + escModel + ":" + action
	case strings.HasSuffix(lowP, "/models"):
		u.Path = p + "/" + escModel + ":" + action
	default:
		u.Path = p + "/v1beta/models/" + escModel + ":" + action
	}
	if stream {
		q := u.Query()
		if !q.Has("alt") {
			q.Set("alt", "sse")
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}

// ExtractJSONObject extracts the first balanced JSON object from raw LLM output,
// ignoring markdown fences and string-escaped braces.
func ExtractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		}
	}
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth := 0
	inStr := false
	escaped := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}

// CallText sends a cross-protocol LLM request with sanitized-400/422 fallback and SSE parsing.
func CallText(ctx context.Context, req TextRequest) (string, error) {
	if strings.TrimSpace(req.APIURL) == "" {
		return "", errors.New("未配置文本模型接口地址")
	}
	format := ResolveLLMFormat(req.APIFormat, req.APIURL)
	respMode := NormalizeLLMResponseMode(req.ResponseMode)
	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		switch format {
		case LLMFormatAnthropic:
			modelName = "claude-sonnet-4-20250514"
		case LLMFormatGemini:
			modelName = "gemini-2.5-flash"
		default:
			modelName = "gpt-4o-mini"
		}
	}
	switch format {
	case LLMFormatAnthropic:
		return callAnthropicText(ctx, req, modelName, respMode)
	case LLMFormatGemini:
		return callGeminiText(ctx, req, modelName, respMode)
	case LLMFormatOpenAIResponses:
		return callOpenAIResponsesText(ctx, req, modelName, respMode)
	default:
		return callOpenAIChatText(ctx, req, modelName, respMode)
	}
}

func defaultRefMIME(raw []byte) string {
	switch http.DetectContentType(raw) {
	case "image/jpeg", "image/png", "image/gif":
		return http.DetectContentType(raw)
	default:
		return "image/png"
	}
}

func buildUserContent(userText string, refImage []byte) any {
	if len(refImage) == 0 {
		return userText
	}
	dataURI := "data:" + defaultRefMIME(refImage) + ";base64," + base64.StdEncoding.EncodeToString(refImage)
	return []map[string]any{
		{"type": "text", "text": userText},
		{"type": "image_url", "image_url": map[string]string{"url": dataURI}},
	}
}

func doTextHTTP(client *http.Client, req *http.Request, maxRead int64, secret string) (int, string, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, "", nil, errors.New("文本模型请求超时，可调高 timeout_seconds 后重试")
		}
		return 0, "", nil, fmt.Errorf("文本模型请求失败: %s", RedactSecret(err.Error(), secret))
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRead))
	if readErr != nil {
		if errors.Is(readErr, context.DeadlineExceeded) {
			return resp.StatusCode, "", nil, errors.New("文本模型请求超时，可调高 timeout_seconds 后重试")
		}
		return resp.StatusCode, "", nil, fmt.Errorf("文本模型读取响应失败: %s", RedactSecret(readErr.Error(), secret))
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), body, nil
}

func looksLikeStreamRequired(status int, bodyBytes []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	low := strings.ToLower(string(bodyBytes))
	return strings.Contains(low, "stream") && (strings.Contains(low, "true") || strings.Contains(low, "only") || strings.Contains(low, "require") || strings.Contains(low, "must"))
}

func callOpenAIChatText(ctx context.Context, r TextRequest, modelName, respMode string) (string, error) {
	endpoint := NormalizeOpenAIStyleEndpoint(r.APIURL, "/v1/chat/completions", "/chat/completions")
	client, err := NewSafeClient(endpoint, r.Client)
	if err != nil {
		return "", err
	}
	effort := NormalizeReasoningEffort(r.ReasoningEffort)

	doReq := func(useJSONFormat, useTemp, useReasoning, useStream, foldSystem bool) (int, string, []byte, error) {
		var msgs []map[string]any
		if foldSystem {
			combined := r.UserText
			if strings.TrimSpace(r.SystemPrompt) != "" {
				combined = r.SystemPrompt + "\n\n" + r.UserText
			}
			msgs = []map[string]any{{"role": "user", "content": buildUserContent(combined, r.RefImagePNG)}}
		} else {
			msgs = []map[string]any{
				{"role": "system", "content": r.SystemPrompt},
				{"role": "user", "content": buildUserContent(r.UserText, r.RefImagePNG)},
			}
		}
		payload := map[string]any{"model": modelName, "messages": msgs}
		if useTemp {
			payload["temperature"] = 0.45
		}
		if useReasoning && effort != "" {
			payload["reasoning_effort"] = effort
		}
		if useJSONFormat {
			payload["response_format"] = map[string]string{"type": "json_object"}
		}
		if useStream {
			payload["stream"] = true
		}
		rawBody, _ := json.Marshal(payload)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if useStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		if r.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+r.APIKey)
		}
		limit := int64(maxTextJSONBytes)
		if useStream || respMode == LLMRespAuto {
			limit = maxTextStreamBytes
		}
		return doTextHTTP(client, httpReq, limit, r.APIKey)
	}

	useJSONFormat, useTemp := true, true
	useReasoning := effort != ""
	useStream := respMode == LLMRespStream
	foldSystem, degraded := false, false
	status, ct, body, err := doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
	if err != nil {
		return "", err
	}
	for range 4 {
		if status >= 200 && status < 300 || (status != http.StatusBadRequest && status != http.StatusUnprocessableEntity) {
			break
		}
		low := strings.ToLower(string(body))
		changed := false
		switch {
		case useReasoning && strings.Contains(low, "reasoning"):
			useReasoning, changed = false, true
		case useJSONFormat && strings.Contains(low, "response_format"):
			useJSONFormat, changed = false, true
		case useTemp && strings.Contains(low, "temperature"):
			useTemp, changed = false, true
		case !useStream && respMode == LLMRespAuto && looksLikeStreamRequired(status, body):
			useStream, changed = true, true
		case !foldSystem && strings.Contains(low, "system") && strings.Contains(low, "role"):
			foldSystem, changed = true, true
		case !IsNonParamUpstreamError(body):
			if useReasoning || useJSONFormat || useTemp {
				useReasoning, useJSONFormat, useTemp, changed = false, false, false, true
			} else if !useStream && respMode == LLMRespAuto {
				useStream, changed = true, true
			} else if !foldSystem {
				foldSystem, changed = true, true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, body, err = doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
		if err != nil {
			return "", err
		}
	}
	if status < 200 || status >= 300 {
		return "", FormatUpstreamHTTPError("文本模型", LLMFormatOpenAIChat, status, body, r.APIKey, degraded)
	}
	return parseTextBody(ct, body, r.APIKey)
}

func callOpenAIResponsesText(ctx context.Context, r TextRequest, modelName, respMode string) (string, error) {
	endpoint := NormalizeOpenAIStyleEndpoint(r.APIURL, "/v1/responses", "/responses")
	client, err := NewSafeClient(endpoint, r.Client)
	if err != nil {
		return "", err
	}
	effort := NormalizeReasoningEffort(r.ReasoningEffort)

	doReq := func(useJSONFormat, useTemp, useReasoning, useStream, foldSystem bool) (int, string, []byte, error) {
		firstText := r.UserText
		if foldSystem && strings.TrimSpace(r.SystemPrompt) != "" {
			firstText = r.SystemPrompt + "\n\n" + r.UserText
		}
		content := []map[string]any{{"type": "input_text", "text": firstText}}
		if len(r.RefImagePNG) > 0 {
			content = append(content, map[string]any{
				"type":      "input_image",
				"image_url": "data:" + defaultRefMIME(r.RefImagePNG) + ";base64," + base64.StdEncoding.EncodeToString(r.RefImagePNG),
			})
		}
		payload := map[string]any{
			"model": modelName,
			"input": []map[string]any{{"role": "user", "content": content}},
		}
		if !foldSystem {
			payload["instructions"] = r.SystemPrompt
		}
		if useTemp {
			payload["temperature"] = 0.45
		}
		if useReasoning && effort != "" {
			payload["reasoning"] = map[string]string{"effort": effort}
		}
		if useJSONFormat {
			payload["text"] = map[string]any{"format": map[string]string{"type": "json_object"}}
		}
		if useStream {
			payload["stream"] = true
		}
		rawBody, _ := json.Marshal(payload)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if useStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		if r.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+r.APIKey)
		}
		limit := int64(maxTextJSONBytes)
		if useStream || respMode == LLMRespAuto {
			limit = maxTextStreamBytes
		}
		return doTextHTTP(client, httpReq, limit, r.APIKey)
	}

	useJSONFormat, useTemp := true, true
	useReasoning := effort != ""
	useStream := respMode == LLMRespStream
	foldSystem, degraded := false, false
	status, ct, body, err := doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
	if err != nil {
		return "", err
	}
	for range 4 {
		if status >= 200 && status < 300 || (status != http.StatusBadRequest && status != http.StatusUnprocessableEntity) {
			break
		}
		low := strings.ToLower(string(body))
		changed := false
		switch {
		case useReasoning && strings.Contains(low, "reasoning"):
			useReasoning, changed = false, true
		case useJSONFormat && (strings.Contains(low, "text") || strings.Contains(low, "format")):
			useJSONFormat, changed = false, true
		case useTemp && strings.Contains(low, "temperature"):
			useTemp, changed = false, true
		case !useStream && respMode == LLMRespAuto && looksLikeStreamRequired(status, body):
			useStream, changed = true, true
		case !foldSystem && strings.Contains(low, "instructions"):
			foldSystem, changed = true, true
		case !IsNonParamUpstreamError(body):
			if useReasoning || useJSONFormat || useTemp {
				useReasoning, useJSONFormat, useTemp, changed = false, false, false, true
			} else if !useStream && respMode == LLMRespAuto {
				useStream, changed = true, true
			} else if !foldSystem {
				foldSystem, changed = true, true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, body, err = doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
		if err != nil {
			return "", err
		}
	}
	if status < 200 || status >= 300 {
		return "", FormatUpstreamHTTPError("文本模型", LLMFormatOpenAIResponses, status, body, r.APIKey, degraded)
	}
	return parseTextBody(ct, body, r.APIKey)
}

func callAnthropicText(ctx context.Context, r TextRequest, modelName, respMode string) (string, error) {
	endpoint := NormalizeOpenAIStyleEndpoint(r.APIURL, "/v1/messages", "/messages")
	client, err := NewSafeClient(endpoint, r.Client)
	if err != nil {
		return "", err
	}
	effort := NormalizeReasoningEffort(r.ReasoningEffort)
	budget, hasThinking := ReasoningEffortBudget(effort, false)
	if effort == "minimal" {
		hasThinking = false
	}

	var userContent any = r.UserText
	if len(r.RefImagePNG) > 0 {
		userContent = []map[string]any{
			{"type": "image", "source": map[string]string{"type": "base64", "media_type": defaultRefMIME(r.RefImagePNG), "data": base64.StdEncoding.EncodeToString(r.RefImagePNG)}},
			{"type": "text", "text": r.UserText},
		}
	}

	doReq := func(useTemp, useThinking, useStream bool, maxTokens int) (int, string, []byte, error) {
		payload := map[string]any{
			"model":      modelName,
			"max_tokens": maxTokens,
			"system":     r.SystemPrompt,
			"messages":   []map[string]any{{"role": "user", "content": userContent}},
		}
		if useThinking && hasThinking {
			if maxTokens <= budget {
				payload["max_tokens"] = budget + 2048
			}
			payload["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
		} else if useTemp {
			payload["temperature"] = 0.45
		}
		if useStream {
			payload["stream"] = true
		}
		rawBody, _ := json.Marshal(payload)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("anthropic-version", "2023-06-01")
		if useStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		if r.APIKey != "" {
			httpReq.Header.Set("x-api-key", r.APIKey)
		}
		limit := int64(maxTextJSONBytes)
		if useStream || respMode == LLMRespAuto {
			limit = maxTextStreamBytes
		}
		return doTextHTTP(client, httpReq, limit, r.APIKey)
	}

	useThinking := hasThinking
	useTemp := !useThinking
	useStream := respMode == LLMRespStream
	maxTokens, degraded := 4096, false
	status, ct, body, err := doReq(useTemp, useThinking, useStream, maxTokens)
	if err != nil {
		return "", err
	}
	for range 3 {
		if status >= 200 && status < 300 || (status != http.StatusBadRequest && status != http.StatusUnprocessableEntity) {
			break
		}
		low := strings.ToLower(string(body))
		changed := false
		switch {
		case useThinking && strings.Contains(low, "thinking"):
			useThinking, useTemp, changed = false, true, true
		case useTemp && strings.Contains(low, "temperature"):
			useTemp, changed = false, true
		case !useStream && respMode == LLMRespAuto && looksLikeStreamRequired(status, body):
			useStream, changed = true, true
		case !IsNonParamUpstreamError(body):
			if useThinking || useTemp {
				useThinking, useTemp, changed = false, false, true
			} else if !useStream && respMode == LLMRespAuto {
				useStream, changed = true, true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, body, err = doReq(useTemp, useThinking, useStream, maxTokens)
		if err != nil {
			return "", err
		}
	}
	if status < 200 || status >= 300 {
		return "", FormatUpstreamHTTPError("文本模型", LLMFormatAnthropic, status, body, r.APIKey, degraded)
	}
	return parseTextBody(ct, body, r.APIKey)
}

func callGeminiText(ctx context.Context, r TextRequest, modelName, respMode string) (string, error) {
	effort := NormalizeReasoningEffort(r.ReasoningEffort)
	budget, hasThinking := ReasoningEffortBudget(effort, true)

	parts := []map[string]any{{"text": r.UserText}}
	if len(r.RefImagePNG) > 0 {
		parts = append(parts, map[string]any{
			"inlineData": map[string]string{"mimeType": defaultRefMIME(r.RefImagePNG), "data": base64.StdEncoding.EncodeToString(r.RefImagePNG)},
		})
	}

	doReq := func(useJSONMime, useTemp, useThinking, useStream bool) (int, string, []byte, error) {
		endpoint := NormalizeGeminiEndpoint(r.APIURL, modelName, useStream)
		client, err := NewSafeClient(endpoint, r.Client)
		if err != nil {
			return 0, "", nil, err
		}
		genCfg := map[string]any{}
		if useTemp {
			genCfg["temperature"] = 0.45
		}
		if useJSONMime {
			genCfg["responseMimeType"] = "application/json"
		}
		if useThinking && hasThinking {
			genCfg["thinkingConfig"] = map[string]any{"thinkingBudget": budget}
		}
		payload := map[string]any{
			"systemInstruction": map[string]any{"parts": []map[string]string{{"text": r.SystemPrompt}}},
			"contents":          []map[string]any{{"role": "user", "parts": parts}},
		}
		if len(genCfg) > 0 {
			payload["generationConfig"] = genCfg
		}
		rawBody, _ := json.Marshal(payload)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if useStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		}
		if r.APIKey != "" {
			httpReq.Header.Set("x-goog-api-key", r.APIKey)
		}
		limit := int64(maxTextJSONBytes)
		if useStream || respMode == LLMRespAuto {
			limit = maxTextStreamBytes
		}
		return doTextHTTP(client, httpReq, limit, r.APIKey)
	}

	useJSONMime, useTemp := true, true
	useThinking := hasThinking
	useStream := respMode == LLMRespStream
	degraded := false
	status, ct, body, err := doReq(useJSONMime, useTemp, useThinking, useStream)
	if err != nil {
		return "", err
	}
	for range 3 {
		if status >= 200 && status < 300 || (status != http.StatusBadRequest && status != http.StatusUnprocessableEntity) {
			break
		}
		low := strings.ToLower(string(body))
		changed := false
		switch {
		case useThinking && strings.Contains(low, "thinking"):
			useThinking, changed = false, true
		case useJSONMime && (strings.Contains(low, "responsemimetype") || strings.Contains(low, "response_mime_type") || strings.Contains(low, "json")):
			useJSONMime, changed = false, true
		case useTemp && strings.Contains(low, "temperature"):
			useTemp, changed = false, true
		case !useStream && respMode == LLMRespAuto && looksLikeStreamRequired(status, body):
			useStream, changed = true, true
		case !IsNonParamUpstreamError(body):
			if useThinking || useJSONMime || useTemp {
				useThinking, useJSONMime, useTemp, changed = false, false, false, true
			} else if !useStream && respMode == LLMRespAuto {
				useStream, changed = true, true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, body, err = doReq(useJSONMime, useTemp, useThinking, useStream)
		if err != nil {
			return "", err
		}
	}
	if status < 200 || status >= 300 {
		return "", FormatUpstreamHTTPError("文本模型", LLMFormatGemini, status, body, r.APIKey, degraded)
	}
	return parseTextBody(ct, body, r.APIKey)
}

func parseTextBody(contentType string, bodyBytes []byte, secret string) (string, error) {
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) == 0 {
		return "", errors.New("文本模型返回空响应")
	}
	lowCT := strings.ToLower(contentType)
	sTrim := string(trimmed)
	if strings.Contains(lowCT, "text/event-stream") || strings.HasPrefix(sTrim, "data:") || strings.HasPrefix(sTrim, "event:") {
		return parseSSEText(trimmed, secret)
	}
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(trimmed, &items) == nil && len(items) > 0 {
			var out strings.Builder
			for _, item := range items {
				txt, err := extractTextFromJSON(item, secret)
				if err != nil {
					return "", err
				}
				out.WriteString(txt)
			}
			if out.Len() > 0 {
				return out.String(), nil
			}
		}
	}
	return extractTextFromJSON(trimmed, secret)
}

func parseSSEText(body []byte, secret string) (string, error) {
	var out strings.Builder
	var lastEvent string
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 64*1024), maxTextStreamBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			lastEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		if lastEvent == "response.completed" || lastEvent == "response.output_text.done" {
			continue
		}
		var evt struct {
			Type    string `json:"type"`
			Delta   any    `json:"delta"`
			Text    string `json:"text"`
			Choices []struct {
				Delta struct {
					Content any `json:"content"`
				} `json:"delta"`
				Message struct {
					Content any `json:"content"`
				} `json:"message"`
			} `json:"choices"`
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			Error any `json:"error"`
		}
		if json.Unmarshal([]byte(data), &evt) != nil {
			continue
		}
		if evt.Error != nil {
			return "", FormatUpstreamHTTPError("文本模型流式响应", "sse", http.StatusBadGateway, []byte(data), secret, false)
		}
		if evt.Type == "response.output_text.delta" {
			if s, ok := evt.Delta.(string); ok {
				out.WriteString(s)
				continue
			}
		}
		if evt.Type == "content_block_delta" {
			if m, ok := evt.Delta.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					out.WriteString(t)
					continue
				}
			}
		}
		if len(evt.Choices) > 0 {
			if s := contentAsString(evt.Choices[0].Delta.Content); s != "" {
				out.WriteString(s)
				continue
			}
			if s := contentAsString(evt.Choices[0].Message.Content); s != "" {
				out.WriteString(s)
				continue
			}
		}
		if len(evt.Candidates) > 0 {
			for _, p := range evt.Candidates[0].Content.Parts {
				out.WriteString(p.Text)
			}
		}
	}
	if out.Len() == 0 {
		return "", errors.New("未从 SSE 流式响应中解析到文本内容")
	}
	return out.String(), nil
}

func contentAsString(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var sb strings.Builder
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		return sb.String()
	default:
		return ""
	}
}

func extractTextFromJSON(raw []byte, secret string) (string, error) {
	var parsed struct {
		Error   any    `json:"error"`
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
			Text string `json:"text"`
		} `json:"choices"`
		OutputText string `json:"output_text"`
		Output     []struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", errors.New("无法解析文本模型 JSON 响应")
	}
	if parsed.Error != nil {
		return "", FormatUpstreamHTTPError("文本模型", "json", http.StatusBadGateway, raw, secret, false)
	}
	if len(parsed.Choices) > 0 {
		if s := contentAsString(parsed.Choices[0].Message.Content); strings.TrimSpace(s) != "" {
			return s, nil
		}
		if strings.TrimSpace(parsed.Choices[0].Text) != "" {
			return parsed.Choices[0].Text, nil
		}
	}
	if strings.TrimSpace(parsed.OutputText) != "" {
		return parsed.OutputText, nil
	}
	if len(parsed.Output) > 0 {
		var sb strings.Builder
		for _, o := range parsed.Output {
			for _, c := range o.Content {
				if c.Type == "" || c.Type == "output_text" || c.Type == "text" {
					sb.WriteString(c.Text)
				}
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	if len(parsed.Content) > 0 {
		var sb strings.Builder
		for _, c := range parsed.Content {
			if c.Type == "" || c.Type == "text" {
				sb.WriteString(c.Text)
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	if len(parsed.Candidates) > 0 {
		var sb strings.Builder
		for _, p := range parsed.Candidates[0].Content.Parts {
			sb.WriteString(p.Text)
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	return "", errors.New("文本模型响应未包含有效文本内容")
}
