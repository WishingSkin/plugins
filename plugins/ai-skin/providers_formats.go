package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/WishingSkin/plugins/shared/skinpng"
)

const (
	llmFormatAuto            = "auto"
	llmFormatOpenAIChat      = "openai_chat"
	llmFormatOpenAIResponses = "openai_responses"
	llmFormatAnthropic       = "anthropic"
	llmFormatGemini          = "gemini"

	llmRespAuto   = "auto"
	llmRespSync   = "sync"
	llmRespStream = "stream"

	imageFormatAuto            = "auto"
	imageFormatOpenAIImages    = "openai_images"
	imageFormatOpenAIResponses = "openai_responses"
	imageFormatOpenAIChatImage = "openai_chat_image"
	imageFormatGemini          = "gemini"

	imageRespAuto    = "auto"
	imageRespSync    = "sync"
	imageRespB64JSON = "b64_json"
	imageRespURL     = "url"
	imageRespStream  = "stream"
)

type llmExtraTurn struct {
	Role string
	Text string
}

var reVersionSegment = regexp.MustCompile(`(?i)^v[0-9]+(?:alpha|beta)?$`)
var reDataImageURI = regexp.MustCompile(`data:image/(?:png|jpe?g|gif|webp);base64,[A-Za-z0-9+/=\r\n]+`)
var reMarkdownImage = regexp.MustCompile(`!\[[^\]]*\]\((https?://[^\s)]+|data:image/[^)]+)\)`)

func normalizeLLMFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case llmFormatOpenAIChat, llmFormatOpenAIResponses, llmFormatAnthropic, llmFormatGemini:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return llmFormatAuto
	}
}

func normalizeLLMResponseMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case llmRespSync, llmRespStream:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return llmRespAuto
	}
}

func normalizeReasoningEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "minimal", "low", "medium", "high":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func reasoningEffortBudget(effort string, allowZero bool) (int, bool) {
	switch effort {
	case "none":
		if allowZero {
			return 0, true
		}
		return 0, false
	case "minimal":
		return 512, true
	case "low":
		return 1024, true
	case "medium":
		return 4096, true
	case "high":
		return 8192, true
	default:
		return 0, false
	}
}

func isNonParamUpstreamError(bodyBytes []byte) bool {
	low := strings.ToLower(string(bodyBytes))
	for _, kw := range []string{
		"invalid_api_key", "authentication", "unauthorized",
		"insufficient_quota", "quota", "billing", "rate_limit",
		"model_not_found", "does not exist", "context_length",
		"maximum context", "content_filter", "safety", "moderation",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func upstreamLLMHTTPError(format string, status int, bodyBytes []byte, secret string, degraded bool) error {
	base := upstreamHTTPError("文本模型", status, bodyBytes, secret)
	if degraded || status == http.StatusBadRequest || status == http.StatusUnprocessableEntity {
		tag := "（协议 " + format
		if degraded {
			tag += "，已尝试降级参数/流式"
		}
		tag += "）"
		return fmt.Errorf("%s%s", base.Error(), tag)
	}
	return base
}

func normalizeImageFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case imageFormatOpenAIImages, imageFormatOpenAIResponses, imageFormatOpenAIChatImage, imageFormatGemini:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return imageFormatAuto
	}
}

func normalizeImageResponseMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case imageRespSync, imageRespB64JSON, imageRespURL, imageRespStream:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return imageRespAuto
	}
}

func resolveLLMFormat(configured, rawURL string) string {
	if norm := normalizeLLMFormat(configured); norm != llmFormatAuto {
		return norm
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return llmFormatOpenAIChat
	}
	lowPath := strings.ToLower(strings.TrimRight(u.Path, "/"))
	lowHost := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(lowPath, "/messages") || strings.Contains(lowHost, "anthropic.com"):
		return llmFormatAnthropic
	case strings.HasSuffix(lowPath, "/responses"):
		return llmFormatOpenAIResponses
	case strings.Contains(lowPath, ":generatecontent") || strings.Contains(lowPath, ":streamgeneratecontent") ||
		(strings.Contains(lowHost, "generativelanguage.googleapis.com") && !strings.Contains(lowPath, "/openai")):
		return llmFormatGemini
	default:
		return llmFormatOpenAIChat
	}
}

func resolveImageFormat(configured, rawURL string) string {
	if norm := normalizeImageFormat(configured); norm != imageFormatAuto {
		return norm
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return imageFormatOpenAIImages
	}
	lowPath := strings.ToLower(strings.TrimRight(u.Path, "/"))
	lowHost := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(lowPath, "/images/generations") || strings.HasSuffix(lowPath, "/images/edits"):
		return imageFormatOpenAIImages
	case strings.HasSuffix(lowPath, "/responses"):
		return imageFormatOpenAIResponses
	case strings.HasSuffix(lowPath, "/chat/completions"):
		return imageFormatOpenAIChatImage
	case strings.Contains(lowPath, ":generatecontent") || strings.Contains(lowPath, ":streamgeneratecontent") ||
		strings.Contains(lowPath, ":predict") ||
		(strings.Contains(lowHost, "generativelanguage.googleapis.com") && !strings.Contains(lowPath, "/openai")):
		return imageFormatGemini
	default:
		return imageFormatOpenAIImages
	}
}

func normalizeOpenAIStyleEndpoint(rawURL, defaultSuffix, detectSuffix string) string {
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
	if p == "" {
		u.Path = defaultSuffix
		return u.String()
	}
	if strings.HasSuffix(lowP, strings.ToLower(detectSuffix)) {
		return trimmed
	}
	if detectSuffix == "/images/generations" && strings.HasSuffix(lowP, "/images/edits") {
		return trimmed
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
		u.Path = p + strings.TrimPrefix(defaultSuffix, "/v1")
		return u.String()
	}
	return trimmed
}

func normalizeGeminiEndpoint(rawURL, modelName string, stream bool) string {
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
	if p == "" {
		u.Path = "/v1beta/models/" + escModel + ":" + action
	} else if strings.HasSuffix(lowP, "/v1beta") || strings.HasSuffix(lowP, "/v1") || strings.HasSuffix(lowP, "/v1alpha") {
		u.Path = p + "/models/" + escModel + ":" + action
	} else if strings.HasSuffix(lowP, "/models") {
		u.Path = p + "/" + escModel + ":" + action
	} else {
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

func defaultLLMModelForFormat(cfgModel, format string) string {
	if m := strings.TrimSpace(cfgModel); m != "" {
		return m
	}
	switch format {
	case llmFormatAnthropic:
		return "claude-sonnet-4-20250514"
	case llmFormatGemini:
		return "gemini-2.5-flash"
	default:
		return "gpt-4o-mini"
	}
}

func defaultImageModelForFormat(cfgModel, format string) string {
	if m := strings.TrimSpace(cfgModel); m != "" {
		return m
	}
	if format == imageFormatGemini {
		return "gemini-2.5-flash-image"
	}
	return "gpt-image-1"
}

func generateStructuredLLM(ctx context.Context, cfg aiConfig, in aiGenerateInput) (aiGenerateOutput, error) {
	format := resolveLLMFormat(cfg.LLMAPIFormat, cfg.LLMApiURL)
	modelName := defaultLLMModelForFormat(cfg.LLMModel, format)
	if in.AssetKind == assetKindCape {
		return generateStructuredLLMCape(ctx, cfg, modelName, in)
	}
	if cfg.LLMRenderMode == "recipe" || (in.BaseRecipe != nil && in.BasePixelSpec == nil) {
		return generateStructuredLLMRecipe(ctx, cfg, modelName, in)
	}
	return generateStructuredLLMPixelGrid(ctx, cfg, modelName, in)
}

func probeLLMConnection(ctx context.Context, cfg aiConfig) error {
	format := resolveLLMFormat(cfg.LLMAPIFormat, cfg.LLMApiURL)
	modelName := defaultLLMModelForFormat(cfg.LLMModel, format)
	reply, err := callStructuredLLMText(
		ctx,
		cfg,
		modelName,
		`Reply ONLY with valid JSON object {"ok":true,"echo":"wishingskin"}.`,
		"ping",
		nil,
		nil,
	)
	if err != nil {
		return err
	}
	if strings.TrimSpace(reply) == "" {
		return errors.New("模型返回为空，请检查模型名称与接口协议设置")
	}
	if extractJSONObject(reply) == "" {
		return errors.New("接口已连通，但模型未返回有效 JSON（可能不兼容 D2-Strict 结构化直绘）")
	}
	return nil
}

func callStructuredLLMText(ctx context.Context, cfg aiConfig, modelName, systemPrompt, userText string, refImage []byte, extraTurns []llmExtraTurn) (string, error) {
	format := resolveLLMFormat(cfg.LLMAPIFormat, cfg.LLMApiURL)
	respMode := normalizeLLMResponseMode(cfg.LLMResponseMode)
	allowPrivate := cfg.AllowPrivateWorker && !cfg.BYOKActive
	strictPublic := cfg.BYOKActive

	switch format {
	case llmFormatAnthropic:
		return callAnthropicText(ctx, cfg, modelName, systemPrompt, userText, refImage, extraTurns, respMode, allowPrivate, strictPublic)
	case llmFormatGemini:
		return callGeminiText(ctx, cfg, modelName, systemPrompt, userText, refImage, extraTurns, respMode, allowPrivate, strictPublic)
	case llmFormatOpenAIResponses:
		return callOpenAIResponsesText(ctx, cfg, modelName, systemPrompt, userText, refImage, extraTurns, respMode, allowPrivate, strictPublic)
	default:
		return callOpenAIChatText(ctx, cfg, modelName, systemPrompt, userText, refImage, extraTurns, respMode, allowPrivate, strictPublic)
	}
}

func buildLLMUserContent(userText string, refImage []byte) any {
	if len(refImage) == 0 {
		return userText
	}
	mime := detectImageMIMEType(refImage)
	dataURI := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(refImage)
	return []map[string]any{
		{"type": "text", "text": userText},
		{"type": "image_url", "image_url": map[string]string{"url": dataURI}},
	}
}

func detectImageMIMEType(raw []byte) string {
	mime := http.DetectContentType(raw)
	switch mime {
	case "image/jpeg", "image/png", "image/gif":
		return mime
	default:
		return "image/png"
	}
}

func doAIRequest(ctx context.Context, client *http.Client, req *http.Request, maxRead int64, secret, timeoutMsg, label string) (int, string, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, "", nil, errors.New(timeoutMsg)
		}
		return 0, "", nil, fmt.Errorf("%s请求失败: %s", label, redactSecret(err.Error(), secret))
	}
	defer resp.Body.Close()
	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRead))
	if readErr != nil {
		if errors.Is(readErr, context.DeadlineExceeded) {
			return resp.StatusCode, "", nil, errors.New(timeoutMsg)
		}
		return resp.StatusCode, "", nil, fmt.Errorf("%s读取响应失败: %s", label, redactSecret(readErr.Error(), secret))
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), bodyBytes, nil
}

func upstreamHTTPError(label string, status int, bodyBytes []byte, secret string) error {
	detail := extractErrorDetail(bodyBytes, secret)
	if detail != "" {
		return fmt.Errorf("%s返回 HTTP %d：%s（未扣费）", label, status, detail)
	}
	return fmt.Errorf("%s返回 HTTP %d（未扣费）", label, status)
}

func extractErrorDetail(bodyBytes []byte, secret string) string {
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) == 0 {
		return ""
	}
	var obj struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(trimmed, &obj) == nil {
		switch v := obj.Error.(type) {
		case string:
			if v != "" {
				return truncateRunes(redactSecret(strings.TrimSpace(v), secret), 120)
			}
		case map[string]any:
			if msg, ok := v["message"].(string); ok && strings.TrimSpace(msg) != "" {
				return truncateRunes(redactSecret(strings.TrimSpace(msg), secret), 120)
			}
		}
		if strings.TrimSpace(obj.Message) != "" {
			return truncateRunes(redactSecret(strings.TrimSpace(obj.Message), secret), 120)
		}
		if strings.TrimSpace(obj.Detail) != "" {
			return truncateRunes(redactSecret(strings.TrimSpace(obj.Detail), secret), 120)
		}
	}
	return ""
}

func checkRefImageRejection(hasRef bool, status int, bodyBytes []byte) error {
	if !hasRef || (status != http.StatusBadRequest && status != http.StatusUnprocessableEntity) {
		return nil
	}
	low := strings.ToLower(string(bodyBytes))
	if strings.Contains(low, "image") || strings.Contains(low, "vision") || strings.Contains(low, "multimodal") || strings.Contains(low, "content") {
		return errors.New("当前配置的文本模型不支持图片输入，请在后台切换为支持视觉的多模态模型（未扣费）")
	}
	return nil
}

func looksLikeStreamRequired(status int, bodyBytes []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	low := strings.ToLower(string(bodyBytes))
	return strings.Contains(low, "stream") && (strings.Contains(low, "true") || strings.Contains(low, "only") || strings.Contains(low, "require") || strings.Contains(low, "must"))
}

func callOpenAIChatText(ctx context.Context, cfg aiConfig, modelName, systemPrompt, userText string, refImage []byte, extraTurns []llmExtraTurn, respMode string, allowPrivate, strictPublic bool) (string, error) {
	endpoint := normalizeOpenAIStyleEndpoint(cfg.LLMApiURL, "/v1/chat/completions", "/chat/completions")
	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return "", err
	}
	effort := normalizeReasoningEffort(cfg.LLMReasoningEffort)

	buildMessages := func(foldSystem bool) []map[string]any {
		if foldSystem {
			combined := userText
			if strings.TrimSpace(systemPrompt) != "" {
				combined = systemPrompt + "\n\n" + userText
			}
			msgs := []map[string]any{
				{"role": "user", "content": buildLLMUserContent(combined, refImage)},
			}
			for _, turn := range extraTurns {
				msgs = append(msgs, map[string]any{"role": turn.Role, "content": turn.Text})
			}
			return msgs
		}
		msgs := []map[string]any{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": buildLLMUserContent(userText, refImage)},
		}
		for _, turn := range extraTurns {
			msgs = append(msgs, map[string]any{"role": turn.Role, "content": turn.Text})
		}
		return msgs
	}

	doReq := func(useJSONFormat, useTemp, useReasoning, useStream, foldSystem bool) (int, string, []byte, error) {
		payload := map[string]any{
			"model":    modelName,
			"messages": buildMessages(foldSystem),
		}
		if useTemp {
			payload["temperature"] = 0.55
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
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if useStream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if cfg.LLMApiKey != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.LLMApiKey)
		}
		limit := int64(maxUpstreamJSONBytes)
		if useStream || respMode == llmRespAuto {
			limit = maxUpstreamStreamBytes
		}
		return doAIRequest(ctx, client, req, limit, cfg.LLMApiKey, "文本模型请求超时，可在插件设置调高 timeout_seconds 后重试（未扣费）", "文本模型")
	}

	useJSONFormat := true
	useTemp := true
	useReasoning := effort != ""
	useStream := respMode == llmRespStream
	foldSystem := false
	degraded := false
	status, ct, bodyBytes, err := doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
	if err != nil {
		return "", err
	}
	for retries := 0; retries < 4; retries++ {
		if status >= 200 && status < 300 {
			break
		}
		if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
			break
		}
		low := strings.ToLower(string(bodyBytes))
		changed := false
		if useReasoning && strings.Contains(low, "reasoning") {
			useReasoning = false
			changed = true
		} else if useJSONFormat && strings.Contains(low, "response_format") {
			useJSONFormat = false
			changed = true
		} else if useTemp && strings.Contains(low, "temperature") {
			useTemp = false
			changed = true
		} else if !useStream && respMode == llmRespAuto && looksLikeStreamRequired(status, bodyBytes) {
			useStream = true
			changed = true
		} else if !foldSystem && strings.Contains(low, "system") && strings.Contains(low, "role") {
			foldSystem = true
			changed = true
		} else if checkRefImageRejection(len(refImage) > 0, status, bodyBytes) == nil && !isNonParamUpstreamError(bodyBytes) {
			if useReasoning || useJSONFormat || useTemp {
				useReasoning = false
				useJSONFormat = false
				useTemp = false
				changed = true
			} else if !useStream && respMode == llmRespAuto {
				useStream = true
				changed = true
			} else if !foldSystem {
				foldSystem = true
				changed = true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, bodyBytes, err = doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
		if err != nil {
			return "", err
		}
	}
	if refErr := checkRefImageRejection(len(refImage) > 0, status, bodyBytes); refErr != nil {
		return "", refErr
	}
	if status < 200 || status >= 300 {
		return "", upstreamLLMHTTPError(llmFormatOpenAIChat, status, bodyBytes, cfg.LLMApiKey, degraded)
	}
	text, err := parseLLMResponseBody(ct, bodyBytes, cfg.LLMApiKey)
	if err != nil {
		return "", err
	}
	return text, nil
}

func callOpenAIResponsesText(ctx context.Context, cfg aiConfig, modelName, systemPrompt, userText string, refImage []byte, extraTurns []llmExtraTurn, respMode string, allowPrivate, strictPublic bool) (string, error) {
	endpoint := normalizeOpenAIStyleEndpoint(cfg.LLMApiURL, "/v1/responses", "/responses")
	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return "", err
	}
	effort := normalizeReasoningEffort(cfg.LLMReasoningEffort)

	buildInput := func(foldSystem bool) []map[string]any {
		firstText := userText
		if foldSystem && strings.TrimSpace(systemPrompt) != "" {
			firstText = systemPrompt + "\n\n" + userText
		}
		userContent := []map[string]any{
			{"type": "input_text", "text": firstText},
		}
		if len(refImage) > 0 {
			dataURI := "data:" + detectImageMIMEType(refImage) + ";base64," + base64.StdEncoding.EncodeToString(refImage)
			userContent = append(userContent, map[string]any{
				"type":      "input_image",
				"image_url": dataURI,
			})
		}
		inputItems := []map[string]any{
			{"role": "user", "content": userContent},
		}
		for _, turn := range extraTurns {
			partType := "input_text"
			if turn.Role == "assistant" {
				partType = "output_text"
			}
			inputItems = append(inputItems, map[string]any{
				"role": turn.Role,
				"content": []map[string]any{
					{"type": partType, "text": turn.Text},
				},
			})
		}
		return inputItems
	}

	doReq := func(useJSONFormat, useTemp, useReasoning, useStream, foldSystem bool) (int, string, []byte, error) {
		payload := map[string]any{
			"model": modelName,
			"input": buildInput(foldSystem),
		}
		if !foldSystem {
			payload["instructions"] = systemPrompt
		}
		if useTemp {
			payload["temperature"] = 0.55
		}
		if useReasoning && effort != "" {
			payload["reasoning"] = map[string]string{"effort": effort}
		}
		if useJSONFormat {
			payload["text"] = map[string]any{
				"format": map[string]string{"type": "json_object"},
			}
		}
		if useStream {
			payload["stream"] = true
		}
		rawBody, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if useStream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if cfg.LLMApiKey != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.LLMApiKey)
		}
		limit := int64(maxUpstreamJSONBytes)
		if useStream || respMode == llmRespAuto {
			limit = maxUpstreamStreamBytes
		}
		return doAIRequest(ctx, client, req, limit, cfg.LLMApiKey, "文本模型请求超时，可在插件设置调高 timeout_seconds 后重试（未扣费）", "文本模型")
	}

	useJSONFormat := true
	useTemp := true
	useReasoning := effort != ""
	useStream := respMode == llmRespStream
	foldSystem := false
	degraded := false
	status, ct, bodyBytes, err := doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
	if err != nil {
		return "", err
	}
	for retries := 0; retries < 4; retries++ {
		if status >= 200 && status < 300 {
			break
		}
		if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
			break
		}
		low := strings.ToLower(string(bodyBytes))
		changed := false
		if useReasoning && strings.Contains(low, "reasoning") {
			useReasoning = false
			changed = true
		} else if useJSONFormat && (strings.Contains(low, "text") || strings.Contains(low, "format")) {
			useJSONFormat = false
			changed = true
		} else if useTemp && strings.Contains(low, "temperature") {
			useTemp = false
			changed = true
		} else if !useStream && respMode == llmRespAuto && looksLikeStreamRequired(status, bodyBytes) {
			useStream = true
			changed = true
		} else if !foldSystem && strings.Contains(low, "instructions") {
			foldSystem = true
			changed = true
		} else if checkRefImageRejection(len(refImage) > 0, status, bodyBytes) == nil && !isNonParamUpstreamError(bodyBytes) {
			if useReasoning || useJSONFormat || useTemp {
				useReasoning = false
				useJSONFormat = false
				useTemp = false
				changed = true
			} else if !useStream && respMode == llmRespAuto {
				useStream = true
				changed = true
			} else if !foldSystem {
				foldSystem = true
				changed = true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, bodyBytes, err = doReq(useJSONFormat, useTemp, useReasoning, useStream, foldSystem)
		if err != nil {
			return "", err
		}
	}
	if refErr := checkRefImageRejection(len(refImage) > 0, status, bodyBytes); refErr != nil {
		return "", refErr
	}
	if status < 200 || status >= 300 {
		return "", upstreamLLMHTTPError(llmFormatOpenAIResponses, status, bodyBytes, cfg.LLMApiKey, degraded)
	}
	return parseLLMResponseBody(ct, bodyBytes, cfg.LLMApiKey)
}

func callAnthropicText(ctx context.Context, cfg aiConfig, modelName, systemPrompt, userText string, refImage []byte, extraTurns []llmExtraTurn, respMode string, allowPrivate, strictPublic bool) (string, error) {
	endpoint := normalizeOpenAIStyleEndpoint(cfg.LLMApiURL, "/v1/messages", "/messages")
	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return "", err
	}
	effort := normalizeReasoningEffort(cfg.LLMReasoningEffort)
	thinkingBudget, hasThinking := reasoningEffortBudget(effort, false)
	if effort == "minimal" {
		hasThinking = false
	}

	var firstUserContent any = userText
	if len(refImage) > 0 {
		firstUserContent = []map[string]any{
			{
				"type": "image",
				"source": map[string]string{
					"type":       "base64",
					"media_type": detectImageMIMEType(refImage),
					"data":       base64.StdEncoding.EncodeToString(refImage),
				},
			},
			{"type": "text", "text": userText},
		}
	}
	messages := []map[string]any{
		{"role": "user", "content": firstUserContent},
	}
	for _, turn := range extraTurns {
		messages = append(messages, map[string]any{"role": turn.Role, "content": turn.Text})
	}

	doReq := func(useTemp, useThinking, useStream bool, maxTokens int) (int, string, []byte, error) {
		payload := map[string]any{
			"model":      modelName,
			"max_tokens": maxTokens,
			"system":     systemPrompt,
			"messages":   messages,
		}
		if useThinking && hasThinking {
			if maxTokens <= thinkingBudget {
				payload["max_tokens"] = thinkingBudget + 2048
			}
			payload["thinking"] = map[string]any{
				"type":          "enabled",
				"budget_tokens": thinkingBudget,
			}
		} else if useTemp {
			payload["temperature"] = 0.55
		}
		if useStream {
			payload["stream"] = true
		}
		rawBody, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("anthropic-version", "2023-06-01")
		if useStream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if cfg.LLMApiKey != "" {
			req.Header.Set("x-api-key", cfg.LLMApiKey)
		}
		limit := int64(maxUpstreamJSONBytes)
		if useStream || respMode == llmRespAuto {
			limit = maxUpstreamStreamBytes
		}
		return doAIRequest(ctx, client, req, limit, cfg.LLMApiKey, "文本模型请求超时，可在插件设置调高 timeout_seconds 后重试（未扣费）", "文本模型")
	}

	useThinking := hasThinking
	useTemp := !useThinking
	useStream := respMode == llmRespStream
	maxTokens := 8192
	degraded := false
	status, ct, bodyBytes, err := doReq(useTemp, useThinking, useStream, maxTokens)
	if err != nil {
		return "", err
	}
	for retries := 0; retries < 4; retries++ {
		if status >= 200 && status < 300 {
			break
		}
		if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
			break
		}
		low := strings.ToLower(string(bodyBytes))
		changed := false
		if useThinking && strings.Contains(low, "thinking") {
			useThinking = false
			useTemp = true
			changed = true
		} else if useTemp && strings.Contains(low, "temperature") {
			useTemp = false
			changed = true
		} else if maxTokens > 4096 && strings.Contains(low, "max_tokens") {
			maxTokens = 4096
			changed = true
		} else if !useStream && respMode == llmRespAuto && looksLikeStreamRequired(status, bodyBytes) {
			useStream = true
			changed = true
		} else if checkRefImageRejection(len(refImage) > 0, status, bodyBytes) == nil && !isNonParamUpstreamError(bodyBytes) {
			if useThinking || useTemp {
				useThinking = false
				useTemp = false
				changed = true
			} else if !useStream && respMode == llmRespAuto {
				useStream = true
				changed = true
			} else if maxTokens > 4096 {
				maxTokens = 4096
				changed = true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, bodyBytes, err = doReq(useTemp, useThinking, useStream, maxTokens)
		if err != nil {
			return "", err
		}
	}
	if refErr := checkRefImageRejection(len(refImage) > 0, status, bodyBytes); refErr != nil {
		return "", refErr
	}
	if status < 200 || status >= 300 {
		return "", upstreamLLMHTTPError(llmFormatAnthropic, status, bodyBytes, cfg.LLMApiKey, degraded)
	}
	return parseLLMResponseBody(ct, bodyBytes, cfg.LLMApiKey)
}

func callGeminiText(ctx context.Context, cfg aiConfig, modelName, systemPrompt, userText string, refImage []byte, extraTurns []llmExtraTurn, respMode string, allowPrivate, strictPublic bool) (string, error) {
	effort := normalizeReasoningEffort(cfg.LLMReasoningEffort)
	thinkingBudget, hasThinking := reasoningEffortBudget(effort, true)

	parts := []map[string]any{
		{"text": userText},
	}
	if len(refImage) > 0 {
		parts = append(parts, map[string]any{
			"inlineData": map[string]string{
				"mimeType": detectImageMIMEType(refImage),
				"data":     base64.StdEncoding.EncodeToString(refImage),
			},
		})
	}
	contents := []map[string]any{
		{"role": "user", "parts": parts},
	}
	for _, turn := range extraTurns {
		role := "user"
		if turn.Role == "assistant" || turn.Role == "model" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]any{{"text": turn.Text}},
		})
	}

	doReq := func(useJSONMime, useTemp, useThinking, useStream bool) (int, string, []byte, error) {
		endpoint := normalizeGeminiEndpoint(cfg.LLMApiURL, modelName, useStream)
		client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
		if err != nil {
			return 0, "", nil, err
		}
		genCfg := map[string]any{}
		if useTemp {
			genCfg["temperature"] = 0.55
		}
		if useJSONMime {
			genCfg["responseMimeType"] = "application/json"
		}
		if useThinking && hasThinking {
			genCfg["thinkingConfig"] = map[string]any{
				"thinkingBudget": thinkingBudget,
			}
		}
		payload := map[string]any{
			"systemInstruction": map[string]any{
				"parts": []map[string]string{{"text": systemPrompt}},
			},
			"contents": contents,
		}
		if len(genCfg) > 0 {
			payload["generationConfig"] = genCfg
		}
		rawBody, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if useStream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if cfg.LLMApiKey != "" {
			req.Header.Set("x-goog-api-key", cfg.LLMApiKey)
		}
		limit := int64(maxUpstreamJSONBytes)
		if useStream || respMode == llmRespAuto {
			limit = maxUpstreamStreamBytes
		}
		return doAIRequest(ctx, client, req, limit, cfg.LLMApiKey, "文本模型请求超时，可在插件设置调高 timeout_seconds 后重试（未扣费）", "文本模型")
	}

	useJSONMime := true
	useTemp := true
	useThinking := hasThinking
	useStream := respMode == llmRespStream
	degraded := false
	status, ct, bodyBytes, err := doReq(useJSONMime, useTemp, useThinking, useStream)
	if err != nil {
		return "", err
	}
	for retries := 0; retries < 3; retries++ {
		if status >= 200 && status < 300 {
			break
		}
		if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
			break
		}
		low := strings.ToLower(string(bodyBytes))
		changed := false
		if useThinking && strings.Contains(low, "thinking") {
			useThinking = false
			changed = true
		} else if useJSONMime && (strings.Contains(low, "responsemimetype") || strings.Contains(low, "response_mime_type") || strings.Contains(low, "json")) {
			useJSONMime = false
			changed = true
		} else if useTemp && strings.Contains(low, "temperature") {
			useTemp = false
			changed = true
		} else if !useStream && respMode == llmRespAuto && looksLikeStreamRequired(status, bodyBytes) {
			useStream = true
			changed = true
		} else if checkRefImageRejection(len(refImage) > 0, status, bodyBytes) == nil && !isNonParamUpstreamError(bodyBytes) {
			if useThinking || useJSONMime || useTemp {
				useThinking = false
				useJSONMime = false
				useTemp = false
				changed = true
			} else if !useStream && respMode == llmRespAuto {
				useStream = true
				changed = true
			}
		}
		if !changed {
			break
		}
		degraded = true
		status, ct, bodyBytes, err = doReq(useJSONMime, useTemp, useThinking, useStream)
		if err != nil {
			return "", err
		}
	}
	if refErr := checkRefImageRejection(len(refImage) > 0, status, bodyBytes); refErr != nil {
		return "", refErr
	}
	if status < 200 || status >= 300 {
		return "", upstreamLLMHTTPError(llmFormatGemini, status, bodyBytes, cfg.LLMApiKey, degraded)
	}
	return parseLLMResponseBody(ct, bodyBytes, cfg.LLMApiKey)
}

func looksLikeSSE(body []byte) bool {
	s := strings.TrimSpace(string(body))
	return strings.HasPrefix(s, "data:") || strings.HasPrefix(s, "event:")
}

func parseLLMResponseBody(contentType string, bodyBytes []byte, secret string) (string, error) {
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) == 0 {
		return "", errors.New("文本模型返回空响应（未扣费）")
	}
	lowCT := strings.ToLower(contentType)
	if strings.Contains(lowCT, "text/event-stream") || looksLikeSSE(trimmed) {
		return parseLLMSSEBody(trimmed, secret)
	}
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(trimmed, &items) == nil && len(items) > 0 {
			var out strings.Builder
			for _, item := range items {
				txt, err := extractTextFromSingleJSON(item, secret)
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
	if txt, err := extractTextFromSingleJSON(trimmed, secret); err == nil {
		return txt, nil
	} else if err.Error() != "__invalid_single_json__" {
		return "", err
	}

	// NDJSON / JSONL fallback
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 0, 64*1024), maxUpstreamStreamBytes)
	var ndBuf strings.Builder
	parsedLines := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		txt, err := extractTextFromSingleJSON([]byte(line), secret)
		if err == nil {
			parsedLines++
			ndBuf.WriteString(txt)
		} else if err.Error() != "__invalid_single_json__" {
			return "", err
		}
	}
	if parsedLines > 0 && ndBuf.Len() > 0 {
		return ndBuf.String(), nil
	}
	return "", errors.New("文本模型响应格式无效（未扣费）")
}

func parseLLMSSEBody(bodyBytes []byte, secret string) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(bodyBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), maxUpstreamStreamBytes)

	var deltaBuf strings.Builder
	var finalDone string
	var eventName string
	var dataLines []string

	flushEvent := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		curEvent := eventName
		eventName = ""
		if payload == "" || payload == "[DONE]" {
			return nil
		}
		var obj map[string]any
		if json.Unmarshal([]byte(payload), &obj) != nil {
			return nil
		}
		if errObj, hasErr := obj["error"]; hasErr && errObj != nil {
			if msg := extractErrorDetail([]byte(payload), secret); msg != "" {
				return fmt.Errorf("文本模型流式返回错误：%s（未扣费）", msg)
			}
			return errors.New("文本模型流式返回错误（未扣费）")
		}
		typ, _ := obj["type"].(string)
		if typ == "" {
			typ = curEvent
		}
		switch typ {
		case "response.output_text.delta":
			if d, ok := obj["delta"].(string); ok {
				deltaBuf.WriteString(d)
			}
			return nil
		case "response.output_text.done":
			if txt, ok := obj["text"].(string); ok && txt != "" {
				finalDone = txt
			}
			return nil
		case "response.completed":
			if respObj, ok := obj["response"]; ok {
				if rawResp, err := json.Marshal(respObj); err == nil {
					if txt, err := extractTextFromSingleJSON(rawResp, secret); err == nil && txt != "" {
						finalDone = txt
					}
				}
			}
			return nil
		case "content_block_delta":
			if dMap, ok := obj["delta"].(map[string]any); ok {
				if dt, _ := dMap["type"].(string); dt == "" || dt == "text_delta" {
					if t, ok := dMap["text"].(string); ok {
						deltaBuf.WriteString(t)
					}
				}
			}
			return nil
		case "error":
			msg := extractErrorDetail([]byte(payload), secret)
			if msg == "" {
				msg = "流式中断"
			}
			return fmt.Errorf("文本模型流式返回错误：%s（未扣费）", msg)
		}

		// Generic Chat Completions / Gemini / Fallback frame parsing
		if txt, err := extractTextFromSSEFrame(obj); err == nil && txt != "" {
			deltaBuf.WriteString(txt)
		}
		return nil
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if err := flushEvent(); err != nil {
				return "", err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := flushEvent(); err != nil {
		return "", err
	}
	if finalDone != "" {
		return finalDone, nil
	}
	if deltaBuf.Len() > 0 {
		return deltaBuf.String(), nil
	}
	return "", errors.New("文本模型流式响应未包含文本内容（未扣费）")
}

func extractTextFromSSEFrame(obj map[string]any) (string, error) {
	if choices, ok := obj["choices"].([]any); ok && len(choices) > 0 {
		var sb strings.Builder
		for _, ch := range choices {
			cm, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			if delta, ok := cm["delta"].(map[string]any); ok {
				sb.WriteString(extractAnyContentText(delta["content"]))
			} else if msg, ok := cm["message"].(map[string]any); ok {
				sb.WriteString(extractAnyContentText(msg["content"]))
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	if cands, ok := obj["candidates"].([]any); ok && len(cands) > 0 {
		if txt := extractGeminiCandidatesText(cands); txt != "" {
			return txt, nil
		}
	}
	if msg, ok := obj["message"].(map[string]any); ok {
		if txt := extractAnyContentText(msg["content"]); txt != "" {
			return txt, nil
		}
	}
	if resp, ok := obj["response"].(string); ok && resp != "" {
		return resp, nil
	}
	return "", nil
}

func extractTextFromSingleJSON(raw []byte, secret string) (string, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", errors.New("__invalid_single_json__")
	}
	if errVal, ok := obj["error"]; ok && errVal != nil {
		msg := extractErrorDetail(raw, secret)
		if msg == "" {
			msg = "上游接口返回错误"
		}
		return "", fmt.Errorf("文本模型返回错误：%s（未扣费）", msg)
	}
	// 1. OpenAI Chat Completions
	if choices, ok := obj["choices"].([]any); ok && len(choices) > 0 {
		for _, ch := range choices {
			cm, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			if msg, ok := cm["message"].(map[string]any); ok {
				if txt := extractAnyContentText(msg["content"]); txt != "" {
					return txt, nil
				}
			}
			if delta, ok := cm["delta"].(map[string]any); ok {
				if txt := extractAnyContentText(delta["content"]); txt != "" {
					return txt, nil
				}
			}
			if txt, ok := cm["text"].(string); ok && txt != "" {
				return txt, nil
			}
		}
		return "", nil
	}
	// 2. OpenAI Responses API
	if ot, ok := obj["output_text"].(string); ok && ot != "" {
		return ot, nil
	}
	if outItems, ok := obj["output"].([]any); ok && len(outItems) > 0 {
		var sb strings.Builder
		for _, item := range outItems {
			im, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if content, ok := im["content"].([]any); ok {
				for _, part := range content {
					pm, ok := part.(map[string]any)
					if !ok {
						continue
					}
					if t, _ := pm["type"].(string); t == "" || t == "output_text" || t == "text" {
						if txt, ok := pm["text"].(string); ok {
							sb.WriteString(txt)
						}
					}
				}
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	// 3. Anthropic Messages API
	if content, ok := obj["content"].([]any); ok && len(content) > 0 {
		var sb strings.Builder
		for _, part := range content {
			pm, ok := part.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := pm["type"].(string)
			if typ == "thinking" || typ == "redacted_thinking" {
				continue
			}
			if typ == "" || typ == "text" {
				if txt, ok := pm["text"].(string); ok {
					sb.WriteString(txt)
				}
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	// 4. Google Gemini
	if cands, ok := obj["candidates"].([]any); ok && len(cands) > 0 {
		if txt := extractGeminiCandidatesText(cands); txt != "" {
			return txt, nil
		}
		return "", nil
	}
	// 5. Ollama native chat / generate
	if msg, ok := obj["message"].(map[string]any); ok {
		if txt := extractAnyContentText(msg["content"]); txt != "" {
			return txt, nil
		}
	}
	if resp, ok := obj["response"].(string); ok && resp != "" {
		return resp, nil
	}
	return "", errors.New("__invalid_single_json__")
}

func extractAnyContentText(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []any:
		var sb strings.Builder
		for _, item := range val {
			if m, ok := item.(map[string]any); ok {
				typ, _ := m["type"].(string)
				if typ == "thinking" || typ == "reasoning" {
					continue
				}
				if txt, ok := m["text"].(string); ok {
					sb.WriteString(txt)
				} else if txtMap, ok := m["text"].(map[string]any); ok {
					if v, ok := txtMap["value"].(string); ok {
						sb.WriteString(v)
					}
				}
			} else if s, ok := item.(string); ok {
				sb.WriteString(s)
			}
		}
		return sb.String()
	}
	return ""
}

func extractGeminiCandidatesText(cands []any) string {
	var sb strings.Builder
	for _, cand := range cands {
		cm, ok := cand.(map[string]any)
		if !ok {
			continue
		}
		content, ok := cm["content"].(map[string]any)
		if !ok {
			continue
		}
		parts, ok := content["parts"].([]any)
		if !ok {
			continue
		}
		for _, p := range parts {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			if thought, _ := pm["thought"].(bool); thought {
				continue
			}
			if txt, ok := pm["text"].(string); ok {
				sb.WriteString(txt)
			}
		}
		if sb.Len() > 0 {
			break
		}
	}
	return sb.String()
}

// ============================================================================
// Image generation across OpenAI Images / Responses / Chat-to-Image / Gemini
// ============================================================================

func fetchSingleImageAPIRaw(ctx context.Context, cfg aiConfig, in aiGenerateInput, promptSuffix string) (*image.NRGBA, bool, error) {
	format := resolveImageFormat(cfg.ImageAPIFormat, cfg.ImageApiURL)
	respMode := normalizeImageResponseMode(cfg.ImageResponseMode)
	allowPrivate := cfg.AllowPrivateWorker && !cfg.BYOKActive
	strictPublic := cfg.BYOKActive

	isDirectUV := cfg.ImageAPIMode == "direct_uv" || in.AssetKind == assetKindCape
	modelName := defaultImageModelForFormat(cfg.ImageModel, format)
	var fullPrompt string
	if in.AssetKind == assetKindCape {
		fullPrompt = buildCapeImagePrompt(in)
	} else {
		fullPrompt = buildImagePrompt(in, cfg.ImageAPIMode == "direct_uv")
	}
	if promptSuffix != "" {
		fullPrompt += " " + promptSuffix
	}

	var editImageBytes []byte
	var editImageName string
	if in.BaseSkin != nil && in.AssetKind != assetKindCape {
		if isDirectUV {
			editImageBytes = UpscaleSkinForEditPNG(in.BaseSkin)
			editImageName = "base-skin.png"
		} else {
			editImageBytes = RenderOrthoTurnaroundSheet(in.BaseSkin, in.Model == "slim")
			editImageName = "base-turnaround.png"
		}
	} else if len(in.ReferenceImage) > 0 {
		editImageBytes = in.ReferenceImage
		editImageName = "reference.png"
		if http.DetectContentType(in.ReferenceImage) == "image/jpeg" {
			editImageName = "reference.jpg"
		}
	}

	var imgBytes []byte
	var err error
	switch format {
	case imageFormatOpenAIResponses:
		imgBytes, err = callOpenAIResponsesImage(ctx, cfg, modelName, fullPrompt, editImageBytes, respMode, allowPrivate, strictPublic)
	case imageFormatOpenAIChatImage:
		imgBytes, err = callOpenAIChatImage(ctx, cfg, modelName, fullPrompt, editImageBytes, respMode, allowPrivate, strictPublic)
	case imageFormatGemini:
		imgBytes, err = callGeminiImage(ctx, cfg, modelName, fullPrompt, editImageBytes, respMode, allowPrivate, strictPublic)
	default:
		imgBytes, err = callOpenAIImages(ctx, cfg, modelName, fullPrompt, in.Model == "slim", isDirectUV, editImageBytes, editImageName, respMode, allowPrivate, strictPublic)
	}
	if err != nil {
		return nil, isDirectUV, err
	}

	decoded, err := decodeSupportedImage(imgBytes)
	if err != nil {
		return nil, isDirectUV, err
	}
	return skinpng.ToNRGBA(decoded), isDirectUV, nil
}

func generateImageAPI(ctx context.Context, cfg aiConfig, in aiGenerateInput) (aiGenerateOutput, error) {
	nrgba, isDirectUV, err := fetchSingleImageAPIRaw(ctx, cfg, in, "")
	if err != nil {
		return aiGenerateOutput{}, err
	}
	if in.AssetKind == assetKindCape {
		return aiGenerateOutput{
			Image:   nrgba,
			Summary: "图像模型披风生成：" + truncateRunes(in.Prompt, 32),
		}, nil
	}
	if !isDirectUV && LooksLikeOrthoTurnaround(nrgba) {
		projected, projErr := ProjectOrthoTurnaroundToSkin(nrgba, in.Model == "slim", 36)
		if projErr != nil {
			return aiGenerateOutput{}, projErr
		}
		return aiGenerateOutput{
			Image:   projected,
			Summary: "正交投影生成：" + truncateRunes(in.Prompt, 32),
		}, nil
	}
	return aiGenerateOutput{
		Image:   nrgba,
		Summary: "图像模型生成：" + truncateRunes(in.Prompt, 36),
	}, nil
}

func generateImageAPICandidates(ctx context.Context, cfg aiConfig, in aiGenerateInput, count int) ([]aiCandidateDraft, error) {
	if count < 1 {
		count = 1
	} else if count > 3 {
		count = 3
	}
	hints := []string{
		"(draft variation A: primary balanced composition)",
		"(draft variation B: alternate lighting contrast and detail accents)",
		"(draft variation C: subtle palette nuance and clean silhouette)",
	}
	type slotResult struct {
		draft aiCandidateDraft
		ok    bool
		err   error
	}
	results := make([]slotResult, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			nrgba, _, err := fetchSingleImageAPIRaw(ctx, cfg, in, hints[idx])
			if err != nil || nrgba == nil {
				results[idx] = slotResult{err: err}
				return
			}
			rawPNG, encErr := skinpng.EncodePNG(nrgba)
			if encErr != nil {
				results[idx] = slotResult{err: encErr}
				return
			}
			// Lightweight <= 384px thumbnail for responsive draft card display
			thumb := nrgba
			tb := nrgba.Bounds()
			if tb.Dx() > 384 || tb.Dy() > 384 {
				scale := float64(384) / float64(max(tb.Dx(), tb.Dy()))
				tw := max(1, int(float64(tb.Dx())*scale))
				th := max(1, int(float64(tb.Dy())*scale))
				thumb = skinpng.ScaleNearest(nrgba, tw, th)
			}
			thumbPNG, _ := skinpng.EncodePNG(thumb)
			if len(thumbPNG) == 0 {
				thumbPNG = rawPNG
			}
			looksOrtho := in.AssetKind != assetKindCape && LooksLikeOrthoTurnaround(nrgba)
			results[idx] = slotResult{
				ok: true,
				draft: aiCandidateDraft{
					Index:         idx,
					Label:         fmt.Sprintf("草案 #%d", idx+1),
					PreviewBase64: base64.StdEncoding.EncodeToString(thumbPNG),
					LooksOrtho:    looksOrtho,
					rawPNG:        rawPNG,
				},
			}
		}(i)
	}
	wg.Wait()

	drafts := make([]aiCandidateDraft, 0, count)
	var firstErr error
	for _, r := range results {
		if r.ok {
			drafts = append(drafts, r.draft)
		} else if firstErr == nil && r.err != nil {
			firstErr = r.err
		}
	}
	if len(drafts) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, errors.New("多草案生成均未返回有效图像（未扣费）")
	}
	// Re-index cleanly 0..k-1
	for i := range drafts {
		drafts[i].Index = i
		drafts[i].Label = fmt.Sprintf("草案 #%d", i+1)
	}
	return drafts, nil
}

func buildImagePrompt(in aiGenerateInput, isDirectUV bool) string {
	armSpec := "classic 4px arms"
	if in.Model == "slim" {
		armSpec = "slim 3px arms"
	}
	var fullPrompt string
	if isDirectUV {
		fullPrompt = fmt.Sprintf("64x64 pixel-art Minecraft skin texture UV unwrap sheet, flat front-projected UV texture atlas (head at top-left 8x8, torso below, arms and legs on standard Minecraft skin 1:1 grid), crisp unaliased pixels, %s skin model, character: %s", in.Model, in.Prompt)
		if in.BaseSkin != nil {
			fullPrompt = fmt.Sprintf("Refine the attached existing Minecraft skin UV texture sheet while strictly keeping every UV region aligned in exact 64x64 grid proportions (%s model). Requested changes: %s", in.Model, in.Prompt)
		} else if len(in.ReferenceImage) > 0 {
			fullPrompt = fmt.Sprintf("Convert the attached character reference image into a standard flat 64x64 Minecraft skin UV texture atlas (%s model), crisp pixel art matching UV layout: %s", in.Model, in.Prompt)
		}
	} else {
		fullPrompt = fmt.Sprintf("Crisp flat orthographic 2D pixel-art Minecraft character turnaround sheet on pure solid bright green #00FF00 background. Left half: full-body strictly front view; right half: full-body strictly back view. Exact blocky Minecraft proportions (head:torso:legs = 8:12:12), exact blocky 8x8 square cube head sitting directly on shoulders, keep hats/ears/ribbons flat inside the 8x8 head cube without tall protruding horns or tall headdresses above the head, %s hanging straight vertically down at sides, hard pixelated nearest-neighbor edges, flat even lighting, no 3D perspective, no shadows, no floor, character: %s", armSpec, in.Prompt)
		if in.BaseSkin != nil {
			fullPrompt = fmt.Sprintf("Edit the attached Minecraft front+back orthographic turnaround sheet while strictly keeping blocky 8:12:12 front-left and back-right silhouettes, exact 8x8 square cube head without tall protruding hats/ears/horns above the head, %s, and pure solid #00FF00 background intact. Requested edits: %s", armSpec, in.Prompt)
		} else if len(in.ReferenceImage) > 0 {
			fullPrompt = fmt.Sprintf("Convert the attached reference character into a flat orthographic 2D pixel-art Minecraft turnaround sheet (left half front view, right half back view) on pure solid #00FF00 background, exact blocky 8:12:12 proportions with flat 8x8 square head sitting directly on shoulders (no tall protruding headdress/horns above head), %s, crisp unaliased pixels: %s", armSpec, in.Prompt)
		}
	}
	if in.Style != "" {
		fullPrompt += ", style: " + in.Style
	}
	return fullPrompt
}

func decodeSupportedImage(raw []byte) (image.Image, error) {
	if len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		return nil, errors.New("上游返回 WebP 图片，请将图像接口配置为返回 PNG 或 JPEG（未扣费）")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("无法解码上游返回的图片格式（未扣费）")
	}
	return img, nil
}

func callOpenAIImages(ctx context.Context, cfg aiConfig, modelName, fullPrompt string, slim, isDirectUV bool, editImageBytes []byte, editImageName, respMode string, allowPrivate, strictPublic bool) ([]byte, error) {
	endpoint := normalizeOpenAIStyleEndpoint(cfg.ImageApiURL, "/v1/images/generations", "/images/generations")
	useEdits := strings.HasSuffix(strings.TrimRight(strings.ToLower(endpoint), "/"), "/edits") || len(editImageBytes) > 0
	if useEdits && !strings.HasSuffix(strings.TrimRight(strings.ToLower(endpoint), "/"), "/edits") {
		if strings.HasSuffix(strings.TrimRight(strings.ToLower(endpoint), "/"), "/images/generations") {
			endpoint = endpoint[:len(endpoint)-len("/generations")] + "/edits"
		}
	}
	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return nil, err
	}

	reqRespFormat := ""
	if respMode == imageRespB64JSON || respMode == imageRespURL {
		reqRespFormat = respMode
	}

	doReq := func(respFormat string) (int, string, []byte, error) {
		var req *http.Request
		if useEdits {
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			_ = mw.WriteField("model", modelName)
			_ = mw.WriteField("prompt", fullPrompt)
			_ = mw.WriteField("n", "1")
			_ = mw.WriteField("size", "1024x1024")
			if respFormat != "" {
				_ = mw.WriteField("response_format", respFormat)
			}
			imgPayload := editImageBytes
			imgName := editImageName
			if len(imgPayload) == 0 {
				imgPayload = BuildUVGuidePNG(slim)
				imgName = "uv-guide.png"
			}
			part, err := mw.CreateFormFile("image", imgName)
			if err != nil {
				return 0, "", nil, err
			}
			_, _ = part.Write(imgPayload)
			_ = mw.Close()

			req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
			if err != nil {
				return 0, "", nil, err
			}
			req.Header.Set("Content-Type", mw.FormDataContentType())
		} else {
			payload := map[string]any{
				"model":  modelName,
				"prompt": fullPrompt,
				"n":      1,
				"size":   "1024x1024",
			}
			if respFormat != "" {
				payload["response_format"] = respFormat
			}
			rawBody, _ := json.Marshal(payload)
			var err error
			req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
			if err != nil {
				return 0, "", nil, err
			}
			req.Header.Set("Content-Type", "application/json")
		}
		if cfg.ImageApiKey != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.ImageApiKey)
		}
		return doAIRequest(ctx, client, req, maxUpstreamImageBytes, cfg.ImageApiKey, "图像接口生成超时（可在插件设置调高 timeout_seconds 或改用文本精绘，未扣费）", "图像接口")
	}

	status, ct, bodyBytes, err := doReq(reqRespFormat)
	if err != nil {
		return nil, err
	}
	if reqRespFormat != "" && status == http.StatusBadRequest && strings.Contains(strings.ToLower(string(bodyBytes)), "response_format") {
		status, ct, bodyBytes, err = doReq("")
		if err != nil {
			return nil, err
		}
	}
	if status < 200 || status >= 300 {
		return nil, upstreamHTTPError("图像接口", status, bodyBytes, cfg.ImageApiKey)
	}
	return resolveImageFromResponse(ctx, cfg, endpoint, ct, bodyBytes, allowPrivate, strictPublic)
}

func callOpenAIResponsesImage(ctx context.Context, cfg aiConfig, modelName, fullPrompt string, editImageBytes []byte, respMode string, allowPrivate, strictPublic bool) ([]byte, error) {
	endpoint := normalizeOpenAIStyleEndpoint(cfg.ImageApiURL, "/v1/responses", "/responses")
	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return nil, err
	}

	content := []map[string]any{
		{"type": "input_text", "text": fullPrompt},
	}
	if len(editImageBytes) > 0 {
		dataURI := "data:" + detectImageMIMEType(editImageBytes) + ";base64," + base64.StdEncoding.EncodeToString(editImageBytes)
		content = append(content, map[string]any{
			"type":      "input_image",
			"image_url": dataURI,
		})
	}
	useStream := respMode == imageRespStream
	payload := map[string]any{
		"model": modelName,
		"input": []map[string]any{{"role": "user", "content": content}},
		"tools": []map[string]any{{"type": "image_generation"}},
	}
	if useStream {
		payload["stream"] = true
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if useStream {
		req.Header.Set("Accept", "text/event-stream")
	}
	if cfg.ImageApiKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.ImageApiKey)
	}
	status, ct, bodyBytes, err := doAIRequest(ctx, client, req, maxUpstreamImageBytes, cfg.ImageApiKey, "图像接口生成超时（可在插件设置调高 timeout_seconds 或改用文本精绘，未扣费）", "图像接口")
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, upstreamHTTPError("图像接口", status, bodyBytes, cfg.ImageApiKey)
	}
	return resolveImageFromResponse(ctx, cfg, endpoint, ct, bodyBytes, allowPrivate, strictPublic)
}

func callOpenAIChatImage(ctx context.Context, cfg aiConfig, modelName, fullPrompt string, editImageBytes []byte, respMode string, allowPrivate, strictPublic bool) ([]byte, error) {
	endpoint := normalizeOpenAIStyleEndpoint(cfg.ImageApiURL, "/v1/chat/completions", "/chat/completions")
	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return nil, err
	}

	userContent := buildLLMUserContent(fullPrompt, editImageBytes)
	messages := []map[string]any{
		{"role": "user", "content": userContent},
	}

	doReq := func(useStream bool) (int, string, []byte, error) {
		payload := map[string]any{
			"model":    modelName,
			"messages": messages,
		}
		if useStream {
			payload["stream"] = true
		}
		rawBody, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if useStream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if cfg.ImageApiKey != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.ImageApiKey)
		}
		return doAIRequest(ctx, client, req, maxUpstreamImageBytes, cfg.ImageApiKey, "图像接口生成超时（可在插件设置调高 timeout_seconds 或改用文本精绘，未扣费）", "图像接口")
	}

	useStream := respMode == imageRespStream
	status, ct, bodyBytes, err := doReq(useStream)
	if err != nil {
		return nil, err
	}
	if !useStream && respMode == imageRespAuto && looksLikeStreamRequired(status, bodyBytes) {
		status, ct, bodyBytes, err = doReq(true)
		if err != nil {
			return nil, err
		}
	}
	if status < 200 || status >= 300 {
		return nil, upstreamHTTPError("图像接口", status, bodyBytes, cfg.ImageApiKey)
	}
	return resolveImageFromResponse(ctx, cfg, endpoint, ct, bodyBytes, allowPrivate, strictPublic)
}

func callGeminiImage(ctx context.Context, cfg aiConfig, modelName, fullPrompt string, editImageBytes []byte, respMode string, allowPrivate, strictPublic bool) ([]byte, error) {
	useStream := respMode == imageRespStream
	endpoint := normalizeGeminiEndpoint(cfg.ImageApiURL, modelName, useStream)
	client, err := newSafeAIClientWithMode(endpoint, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return nil, err
	}

	isImagenPredict := strings.Contains(strings.ToLower(endpoint), ":predict")
	doReq := func(withModalities bool) (int, string, []byte, error) {
		var payload map[string]any
		if isImagenPredict {
			inst := map[string]any{"prompt": fullPrompt}
			if len(editImageBytes) > 0 {
				inst["image"] = map[string]string{
					"bytesBase64Encoded": base64.StdEncoding.EncodeToString(editImageBytes),
				}
			}
			payload = map[string]any{
				"instances":  []map[string]any{inst},
				"parameters": map[string]any{"sampleCount": 1},
			}
		} else {
			parts := []map[string]any{
				{"text": fullPrompt},
			}
			if len(editImageBytes) > 0 {
				parts = append(parts, map[string]any{
					"inlineData": map[string]string{
						"mimeType": detectImageMIMEType(editImageBytes),
						"data":     base64.StdEncoding.EncodeToString(editImageBytes),
					},
				})
			}
			payload = map[string]any{
				"contents": []map[string]any{
					{"role": "user", "parts": parts},
				},
			}
			if withModalities {
				payload["generationConfig"] = map[string]any{
					"responseModalities": []string{"IMAGE", "TEXT"},
				}
			}
		}
		rawBody, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return 0, "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if useStream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if cfg.ImageApiKey != "" {
			req.Header.Set("x-goog-api-key", cfg.ImageApiKey)
		}
		return doAIRequest(ctx, client, req, maxUpstreamImageBytes, cfg.ImageApiKey, "图像接口生成超时（可在插件设置调高 timeout_seconds 或改用文本精绘，未扣费）", "图像接口")
	}

	status, ct, bodyBytes, err := doReq(true)
	if err != nil {
		return nil, err
	}
	if !isImagenPredict && status == http.StatusBadRequest && strings.Contains(strings.ToLower(string(bodyBytes)), "modalit") {
		status, ct, bodyBytes, err = doReq(false)
		if err != nil {
			return nil, err
		}
	}
	if status < 200 || status >= 300 {
		return nil, upstreamHTTPError("图像接口", status, bodyBytes, cfg.ImageApiKey)
	}
	return resolveImageFromResponse(ctx, cfg, endpoint, ct, bodyBytes, allowPrivate, strictPublic)
}

func resolveImageFromResponse(ctx context.Context, cfg aiConfig, endpoint, contentType string, bodyBytes []byte, allowPrivate, strictPublic bool) ([]byte, error) {
	lowCT := strings.ToLower(contentType)
	if strings.HasPrefix(lowCT, "image/") {
		return bodyBytes, nil
	}
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) == 0 {
		return nil, errors.New("图像接口返回为空（未扣费）")
	}

	if strings.Contains(lowCT, "text/event-stream") || looksLikeSSE(trimmed) {
		b64, imgURL, err := parseImageSSEBody(trimmed, cfg.ImageApiKey)
		if err != nil {
			return nil, err
		}
		return materializeImagePayload(ctx, cfg, endpoint, b64, imgURL, allowPrivate, strictPublic)
	}

	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		// Check if raw text holds an embedded data URL or image URL
		if b64, imgURL := extractImageRefFromText(string(trimmed)); b64 != "" || imgURL != "" {
			return materializeImagePayload(ctx, cfg, endpoint, b64, imgURL, allowPrivate, strictPublic)
		}
		return nil, errors.New("图像接口返回格式无效（未扣费）")
	}
	if errVal, ok := obj["error"]; ok && errVal != nil {
		msg := extractErrorDetail(trimmed, cfg.ImageApiKey)
		if msg == "" {
			msg = "图像接口返回错误"
		}
		return nil, fmt.Errorf("%s（未扣费）", msg)
	}

	// Handle async polling envelope if returned by an image gateway
	if st, _ := obj["status"].(string); st != "" {
		lowSt := strings.ToLower(strings.TrimSpace(st))
		if lowSt == "queued" || lowSt == "running" || lowSt == "processing" || lowSt == "starting" {
			return pollImageGateway(ctx, cfg, endpoint, obj, allowPrivate, strictPublic)
		}
	}

	b64, imgURL := extractImageFromJSONObject(obj)
	if b64 == "" && imgURL == "" {
		return nil, errors.New("图像接口未返回图片数据（未扣费）")
	}
	return materializeImagePayload(ctx, cfg, endpoint, b64, imgURL, allowPrivate, strictPublic)
}

func pollImageGateway(ctx context.Context, cfg aiConfig, originEndpoint string, firstObj map[string]any, allowPrivate, strictPublic bool) ([]byte, error) {
	var activePollURL string
	cur := firstObj
	for {
		status, _ := cur["status"].(string)
		lowSt := strings.ToLower(strings.TrimSpace(status))
		if errVal, hasErr := cur["error"]; hasErr && errVal != nil && fmt.Sprint(errVal) != "" {
			raw, _ := json.Marshal(cur)
			msg := extractErrorDetail(raw, cfg.ImageApiKey)
			if msg == "" {
				msg = "图像生成任务失败"
			}
			return nil, fmt.Errorf("%s（未扣费）", msg)
		}
		if lowSt == "failed" || lowSt == "error" || lowSt == "canceled" {
			return nil, errors.New("图像生成任务失败（未扣费）")
		}
		if b64, imgURL := extractImageFromJSONObject(cur); b64 != "" || imgURL != "" {
			return materializeImagePayload(ctx, cfg, originEndpoint, b64, imgURL, allowPrivate, strictPublic)
		}
		if lowSt != "queued" && lowSt != "running" && lowSt != "processing" && lowSt != "starting" {
			return nil, errors.New("图像接口未返回图片或有效的轮询状态（未扣费）")
		}
		if p, _ := cur["pollUrl"].(string); strings.TrimSpace(p) != "" {
			activePollURL = strings.TrimSpace(p)
		} else if p, _ := cur["poll_url"].(string); strings.TrimSpace(p) != "" {
			activePollURL = strings.TrimSpace(p)
		} else if activePollURL == "" {
			if id, _ := cur["id"].(string); strings.TrimSpace(id) != "" {
				activePollURL = strings.TrimRight(originEndpoint, "/") + "/" + url.PathEscape(strings.TrimSpace(id))
			}
		}
		if activePollURL == "" {
			return nil, errors.New("异步图像接口未提供轮询地址或任务 ID（未扣费）")
		}
		pollClient, err := newSafeAIClientWithMode(activePollURL, allowPrivate, strictPublic, cfg.Timeout)
		if err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("等待图像生成接口超时（未扣费）")
		case <-time.After(150 * time.Millisecond):
		}
		pReq, err := http.NewRequestWithContext(ctx, http.MethodGet, activePollURL, nil)
		if err != nil {
			return nil, err
		}
		if cfg.ImageApiKey != "" && sameOrigin(activePollURL, originEndpoint) {
			pReq.Header.Set("Authorization", "Bearer "+cfg.ImageApiKey)
		}
		statusCode, pCT, pBytes, err := doAIRequest(ctx, pollClient, pReq, maxUpstreamImageBytes, cfg.ImageApiKey, "轮询图像接口超时（未扣费）", "图像轮询")
		if err != nil {
			return nil, err
		}
		if statusCode < 200 || statusCode >= 300 {
			return nil, upstreamHTTPError("图像轮询", statusCode, pBytes, cfg.ImageApiKey)
		}
		if strings.HasPrefix(strings.ToLower(pCT), "image/") {
			return pBytes, nil
		}
		cur = nil
		if json.Unmarshal(bytes.TrimSpace(pBytes), &cur) != nil {
			return nil, errors.New("图像轮询响应格式无效（未扣费）")
		}
	}
}

func materializeImagePayload(ctx context.Context, cfg aiConfig, originEndpoint, b64, imgURL string, allowPrivate, strictPublic bool) ([]byte, error) {
	if b64 != "" {
		clean := strings.NewReplacer("\r", "", "\n", "", " ", "").Replace(stripDataURLPrefix(b64))
		raw, err := base64.StdEncoding.DecodeString(clean)
		if err != nil || len(raw) == 0 {
			return nil, errors.New("无法解码图像 Base64（未扣费）")
		}
		return raw, nil
	}
	imgURL = strings.TrimSpace(imgURL)
	if imgURL == "" {
		return nil, errors.New("图像接口未返回图片数据（未扣费）")
	}
	imgClient, err := newSafeAIClientWithMode(imgURL, allowPrivate, strictPublic, cfg.Timeout)
	if err != nil {
		return nil, err
	}
	imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
	if err != nil {
		return nil, err
	}
	if cfg.ImageApiKey != "" && sameOrigin(imgURL, originEndpoint) {
		imgReq.Header.Set("Authorization", "Bearer "+cfg.ImageApiKey)
	}
	imgResp, err := imgClient.Do(imgReq)
	if err != nil {
		return nil, fmt.Errorf("下载生成图像失败: %s", redactSecret(err.Error(), cfg.ImageApiKey))
	}
	defer imgResp.Body.Close()
	if imgResp.StatusCode < 200 || imgResp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载生成图像返回 HTTP %d（未扣费）", imgResp.StatusCode)
	}
	imgBytes, err := io.ReadAll(io.LimitReader(imgResp.Body, maxUpstreamImageBytes))
	if err != nil || len(imgBytes) == 0 {
		return nil, errors.New("读取生成图像失败（未扣费）")
	}
	return imgBytes, nil
}

func parseImageSSEBody(bodyBytes []byte, secret string) (string, string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(bodyBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), maxUpstreamImageBytes)

	var bestB64, bestURL, eventName string
	var textBuf strings.Builder
	var dataLines []string

	flush := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		curEvent := eventName
		eventName = ""
		if payload == "" || payload == "[DONE]" {
			return nil
		}
		var obj map[string]any
		if json.Unmarshal([]byte(payload), &obj) != nil {
			return nil
		}
		if errObj, hasErr := obj["error"]; hasErr && errObj != nil {
			msg := extractErrorDetail([]byte(payload), secret)
			if msg == "" {
				msg = "图像流式生成返回错误"
			}
			return fmt.Errorf("%s（未扣费）", msg)
		}
		typ, _ := obj["type"].(string)
		if typ == "" {
			typ = curEvent
		}
		switch typ {
		case "response.image_generation_call.partial_image":
			if pb, ok := obj["partial_image_b64"].(string); ok && strings.TrimSpace(pb) != "" {
				bestB64 = strings.TrimSpace(pb)
			}
			return nil
		case "response.output_item.done":
			if item, ok := obj["item"].(map[string]any); ok {
				if b, u := extractImageFromOutputItem(item); b != "" || u != "" {
					if b != "" {
						bestB64 = b
					}
					if u != "" {
						bestURL = u
					}
				}
			}
			return nil
		case "response.completed":
			if respObj, ok := obj["response"].(map[string]any); ok {
				if b, u := extractImageFromJSONObject(respObj); b != "" || u != "" {
					if b != "" {
						bestB64 = b
					}
					if u != "" {
						bestURL = u
					}
				}
			}
			return nil
		}
		if b, u := extractImageFromJSONObject(obj); b != "" || u != "" {
			if b != "" {
				bestB64 = b
			}
			if u != "" {
				bestURL = u
			}
		}
		if txt, err := extractTextFromSSEFrame(obj); err == nil && txt != "" {
			textBuf.WriteString(txt)
		}
		return nil
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return "", "", err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := flush(); err != nil {
		return "", "", err
	}
	if bestB64 != "" || bestURL != "" {
		return bestB64, bestURL, nil
	}
	if b, u := extractImageRefFromText(textBuf.String()); b != "" || u != "" {
		return b, u, nil
	}
	return "", "", errors.New("图像流式响应未包含图片数据（未扣费）")
}

func extractImageFromJSONObject(obj map[string]any) (string, string) {
	// 1. OpenAI Images data[]
	if dataArr, ok := obj["data"].([]any); ok {
		for _, entry := range dataArr {
			em, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			if b64, _ := em["b64_json"].(string); strings.TrimSpace(b64) != "" {
				return strings.TrimSpace(b64), ""
			}
			if u, _ := em["url"].(string); strings.TrimSpace(u) != "" {
				return "", strings.TrimSpace(u)
			}
		}
	}
	// 2. Worker / top-level fields
	for _, k := range []string{"pngBase64", "b64_json", "imageBase64"} {
		if b64, _ := obj[k].(string); strings.TrimSpace(b64) != "" {
			return strings.TrimSpace(b64), ""
		}
	}
	for _, k := range []string{"imageUrl", "image_url", "url"} {
		if u, _ := obj[k].(string); strings.TrimSpace(u) != "" {
			return classifyImageRef(u)
		}
	}
	// 3. OpenAI Responses output[]
	if outputArr, ok := obj["output"].([]any); ok {
		for _, item := range outputArr {
			im, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if b, u := extractImageFromOutputItem(im); b != "" || u != "" {
				return b, u
			}
		}
	}
	// 4. OpenAI Chat choices[] (images field, multimodal content parts, markdown/data URI in text)
	if choices, ok := obj["choices"].([]any); ok {
		for _, ch := range choices {
			cm, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			for _, msgKey := range []string{"message", "delta"} {
				mm, ok := cm[msgKey].(map[string]any)
				if !ok {
					continue
				}
				if b, u := extractImageFromChatMessage(mm); b != "" || u != "" {
					return b, u
				}
			}
		}
	}
	// 5. Gemini candidates[] inlineData / inline_data / text
	if cands, ok := obj["candidates"].([]any); ok {
		for _, cand := range cands {
			cm, ok := cand.(map[string]any)
			if !ok {
				continue
			}
			content, ok := cm["content"].(map[string]any)
			if !ok {
				continue
			}
			parts, ok := content["parts"].([]any)
			if !ok {
				continue
			}
			for _, p := range parts {
				pm, ok := p.(map[string]any)
				if !ok {
					continue
				}
				for _, ik := range []string{"inlineData", "inline_data"} {
					if idMap, ok := pm[ik].(map[string]any); ok {
						if b, _ := idMap["data"].(string); strings.TrimSpace(b) != "" {
							return strings.TrimSpace(b), ""
						}
					}
				}
				if txt, _ := pm["text"].(string); txt != "" {
					if b, u := extractImageRefFromText(txt); b != "" || u != "" {
						return b, u
					}
				}
			}
		}
	}
	// 6. Google Imagen predictions[]
	if preds, ok := obj["predictions"].([]any); ok {
		for _, pred := range preds {
			pm, ok := pred.(map[string]any)
			if !ok {
				continue
			}
			if b, _ := pm["bytesBase64Encoded"].(string); strings.TrimSpace(b) != "" {
				return strings.TrimSpace(b), ""
			}
		}
	}
	return "", ""
}

func extractImageFromOutputItem(im map[string]any) (string, string) {
	if typ, _ := im["type"].(string); typ == "image_generation_call" {
		if res, _ := im["result"].(string); strings.TrimSpace(res) != "" {
			return strings.TrimSpace(res), ""
		}
	}
	if content, ok := im["content"].([]any); ok {
		for _, part := range content {
			pm, ok := part.(map[string]any)
			if !ok {
				continue
			}
			if b, u := extractImageFromContentPart(pm); b != "" || u != "" {
				return b, u
			}
		}
	}
	return "", ""
}

func extractImageFromChatMessage(mm map[string]any) (string, string) {
	if imgs, ok := mm["images"].([]any); ok {
		for _, img := range imgs {
			im, ok := img.(map[string]any)
			if !ok {
				continue
			}
			if b, u := extractImageFromContentPart(im); b != "" || u != "" {
				return b, u
			}
		}
	}
	switch content := mm["content"].(type) {
	case string:
		if b, u := extractImageRefFromText(content); b != "" || u != "" {
			return b, u
		}
	case []any:
		for _, part := range content {
			if pm, ok := part.(map[string]any); ok {
				if b, u := extractImageFromContentPart(pm); b != "" || u != "" {
					return b, u
				}
			}
		}
	}
	return "", ""
}

func extractImageFromContentPart(pm map[string]any) (string, string) {
	if b64, _ := pm["b64_json"].(string); strings.TrimSpace(b64) != "" {
		return strings.TrimSpace(b64), ""
	}
	if b64, _ := pm["image_base64"].(string); strings.TrimSpace(b64) != "" {
		return strings.TrimSpace(b64), ""
	}
	if b64, _ := pm["result"].(string); strings.TrimSpace(b64) != "" {
		return strings.TrimSpace(b64), ""
	}
	if iu, ok := pm["image_url"]; ok {
		switch v := iu.(type) {
		case string:
			if b, u := classifyImageRef(v); b != "" || u != "" {
				return b, u
			}
		case map[string]any:
			if raw, _ := v["url"].(string); strings.TrimSpace(raw) != "" {
				if b, u := classifyImageRef(raw); b != "" || u != "" {
					return b, u
				}
			}
		}
	}
	if rawURL, _ := pm["url"].(string); strings.TrimSpace(rawURL) != "" {
		if b, u := classifyImageRef(rawURL); b != "" || u != "" {
			return b, u
		}
	}
	if txt, _ := pm["text"].(string); txt != "" {
		if b, u := extractImageRefFromText(txt); b != "" || u != "" {
			return b, u
		}
	}
	return "", ""
}

func classifyImageRef(raw string) (string, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	if strings.HasPrefix(strings.ToLower(s), "data:image/") && strings.Contains(s, "base64,") {
		return s, ""
	}
	if strings.HasPrefix(strings.ToLower(s), "https://") || strings.HasPrefix(strings.ToLower(s), "http://") {
		return "", s
	}
	return "", ""
}

func extractImageRefFromText(txt string) (string, string) {
	if m := reDataImageURI.FindString(txt); m != "" {
		return m, ""
	}
	if matches := reMarkdownImage.FindStringSubmatch(txt); len(matches) >= 2 {
		return classifyImageRef(matches[1])
	}
	return "", ""
}
