package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/WishingSkin/plugins/shared/airelay"
	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

const (
	maxRedrawUpstreamBytes = 16 << 20
	redrawTimeout          = 60 * time.Second
)

// allowEditorBYOKLoopbackForTest may be enabled only inside package unit tests for httptest.
var allowEditorBYOKLoopbackForTest bool

type editorAIConfig struct {
	APIURL          string
	APIKey          string
	Model           string
	APIFormat       string
	ReasoningEffort string
	AllowBYOK       bool
	AllowPrivate    bool
	BYOKActive      bool
}

func parseEditorAIConfig(settings map[string]any) editorAIConfig {
	cfg := editorAIConfig{
		APIFormat: "auto",
		AllowBYOK: true,
	}
	if settings == nil {
		return cfg
	}
	str := func(k string) string {
		if v, ok := settings[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	cfg.APIURL = str("ai_api_url")
	cfg.APIKey = str("ai_api_key")
	cfg.Model = str("ai_model")
	cfg.ReasoningEffort = airelay.NormalizeReasoningEffort(str("ai_reasoning_effort"))
	if f := normalizeEditorAPIFormat(str("ai_api_format")); f != "" {
		cfg.APIFormat = f
	}
	if v, ok := settings["allow_byok"].(bool); ok {
		cfg.AllowBYOK = v
	}
	if v, ok := settings["allow_private_api"].(bool); ok {
		cfg.AllowPrivate = v
	}
	return cfg
}

func normalizeEditorAPIFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "auto"
	case "openai_images", "openai_chat_image", "gemini":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "auto"
	}
}

func resolveEditorAPIFormat(configured, rawURL string) string {
	f := normalizeEditorAPIFormat(configured)
	if f != "auto" {
		return f
	}
	low := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.Contains(low, "generativelanguage.googleapis.com") || strings.Contains(low, ":generatecontent") || strings.Contains(low, ":predict"):
		return "gemini"
	case strings.Contains(low, "/chat/completions"):
		return "openai_chat_image"
	default:
		return "openai_images"
	}
}

func editorClientOptions(allowPrivate, strictPublic bool, timeout time.Duration) airelay.ClientOptions {
	return airelay.ClientOptions{
		AllowPrivate:         allowPrivate,
		StrictPublicHTTPS:    strictPublic,
		AllowLoopbackForTest: allowEditorBYOKLoopbackForTest,
		Timeout:              timeout,
	}
}

func validateEditorTargetURL(rawURL string, allowPrivate, strictPublic bool) (*url.URL, bool, error) {
	return airelay.ValidateTargetURL(rawURL, editorClientOptions(allowPrivate, strictPublic, redrawTimeout))
}

func newEditorSafeClient(rawURL string, allowPrivate, strictPublic bool, timeout time.Duration) (*http.Client, error) {
	return airelay.NewSafeClient(rawURL, editorClientOptions(allowPrivate, strictPublic, timeout))
}

func redactEditorSecret(msg string, secrets ...string) string {
	return airelay.RedactSecret(msg, secrets...)
}

func routeAIConfig(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	cfg := parseEditorAIConfig(req.Settings)
	configured := cfg.APIURL != ""
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"configured":      configured,
			"allowByok":       cfg.AllowBYOK,
			"defaultModel":    cfg.Model,
			"apiFormat":       cfg.APIFormat,
			"reasoningEffort": cfg.ReasoningEffort,
			"presets":         airelay.Presets(),
		}),
	}
}

func resolveEditorDiscoveryFormat(configured, rawURL string) string {
	switch resolveEditorAPIFormat(configured, rawURL) {
	case "gemini":
		return "gemini"
	default:
		return "openai"
	}
}

func resolveEditorActionConfig(req sdk.RuntimeRequest, byok *redrawBYOK, fallbackURL, fallbackKey, fallbackFormat string) (editorAIConfig, int, string) {
	cfg := parseEditorAIConfig(req.Settings)
	useBYOK := (byok != nil && byok.Enabled) || strings.TrimSpace(fallbackURL) != "" || strings.TrimSpace(fallbackKey) != ""
	if useBYOK {
		if !cfg.AllowBYOK {
			return editorAIConfig{}, 403, "管理员未启用编辑器 BYOK"
		}
		apiURL := strings.TrimSpace(fallbackURL)
		apiKey := strings.TrimSpace(fallbackKey)
		apiFmt := fallbackFormat
		model := ""
		effort := ""
		if byok != nil {
			if strings.TrimSpace(byok.APIURL) != "" {
				apiURL = strings.TrimSpace(byok.APIURL)
			}
			if strings.TrimSpace(byok.APIKey) != "" {
				apiKey = strings.TrimSpace(byok.APIKey)
			}
			if strings.TrimSpace(byok.APIFormat) != "" {
				apiFmt = byok.APIFormat
			}
			model = strings.TrimSpace(byok.Model)
			effort = byok.ReasoningEffort
		}
		if apiURL == "" || apiKey == "" {
			return editorAIConfig{}, 400, "请填写 BYOK 接口地址和 API Key"
		}
		if _, _, err := validateEditorTargetURL(apiURL, false, true); err != nil {
			return editorAIConfig{}, 400, err.Error()
		}
		cfg.APIURL = apiURL
		cfg.APIKey = apiKey
		cfg.Model = model
		cfg.APIFormat = normalizeEditorAPIFormat(apiFmt)
		cfg.ReasoningEffort = airelay.NormalizeReasoningEffort(effort)
		cfg.AllowPrivate = false
		cfg.BYOKActive = true
		return cfg, 0, ""
	}
	if !req.Principal.Admin {
		return editorAIConfig{}, 403, "仅管理员可拉取或测试站点级默认接口"
	}
	if cfg.APIURL == "" {
		return editorAIConfig{}, 400, "尚未配置站点 AI 接口地址"
	}
	return cfg, 0, ""
}

func routeAIModels(ctx context.Context, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后拉取模型列表")
	}
	var body struct {
		APIURL    string      `json:"apiUrl"`
		APIKey    string      `json:"apiKey"`
		APIFormat string      `json:"apiFormat"`
		BYOK      *redrawBYOK `json:"byok"`
	}
	if len(req.Body) > 0 && json.Unmarshal(req.Body, &body) != nil {
		return errResp(400, "请求参数无效")
	}
	cfg, status, errMsg := resolveEditorActionConfig(req, body.BYOK, body.APIURL, body.APIKey, body.APIFormat)
	if status != 0 {
		return errResp(status, errMsg)
	}
	format := resolveEditorDiscoveryFormat(cfg.APIFormat, cfg.APIURL)
	models, err := airelay.FetchUpstreamModels(ctx, cfg.APIURL, cfg.APIKey, format, editorClientOptions(cfg.AllowPrivate && !cfg.BYOKActive, cfg.BYOKActive, 25*time.Second))
	if err != nil {
		return errResp(400, redactEditorSecret(err.Error(), cfg.APIKey))
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(map[string]any{"models": models}),
	}
}

func routeAITest(ctx context.Context, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后测试 AI 接口")
	}
	var body struct {
		APIURL    string      `json:"apiUrl"`
		APIKey    string      `json:"apiKey"`
		APIFormat string      `json:"apiFormat"`
		BYOK      *redrawBYOK `json:"byok"`
	}
	if len(req.Body) > 0 && json.Unmarshal(req.Body, &body) != nil {
		return errResp(400, "请求参数无效")
	}
	cfg, status, errMsg := resolveEditorActionConfig(req, body.BYOK, body.APIURL, body.APIKey, body.APIFormat)
	if status != 0 {
		return errResp(status, errMsg)
	}
	started := time.Now()
	format := resolveEditorDiscoveryFormat(cfg.APIFormat, cfg.APIURL)
	models, err := airelay.FetchUpstreamModels(ctx, cfg.APIURL, cfg.APIKey, format, editorClientOptions(cfg.AllowPrivate && !cfg.BYOKActive, cfg.BYOKActive, 25*time.Second))
	if err != nil {
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":         false,
				"durationMs": time.Since(started).Milliseconds(),
				"error":      redactEditorSecret(err.Error(), cfg.APIKey),
			}),
		}
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"ok":         true,
			"durationMs": time.Since(started).Milliseconds(),
			"modelCount": len(models),
			"summary":    fmt.Sprintf("接口连通正常，检测到 %d 个可用模型", len(models)),
		}),
	}
}

type redrawRect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type redrawBYOK struct {
	Enabled         bool   `json:"enabled"`
	APIURL          string `json:"apiUrl"`
	APIKey          string `json:"apiKey"`
	Model           string `json:"model"`
	APIFormat       string `json:"apiFormat"`
	ReasoningEffort string `json:"reasoningEffort"`
}

func routeAIRedraw(ctx context.Context, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后使用 AI 局部重绘")
	}
	var body struct {
		Kind      string      `json:"kind"` // "skin" | "cape"
		PNGBase64 string      `json:"pngBase64"`
		Rect      redrawRect  `json:"rect"`
		Prompt    string      `json:"prompt"`
		BYOK      *redrawBYOK `json:"byok"`
	}
	if len(req.Body) == 0 || json.Unmarshal(req.Body, &body) != nil {
		return errResp(400, "请求参数无效")
	}
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	if kind == "" {
		kind = "skin"
	}
	if kind != "skin" && kind != "cape" {
		return errResp(400, "kind 仅支持 skin 或 cape")
	}
	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" || len([]rune(prompt)) > 400 {
		return errResp(400, "请输入 1–400 字的局部重绘要求")
	}

	rawB64 := strings.TrimSpace(body.PNGBase64)
	if idx := strings.Index(rawB64, "base64,"); idx >= 0 && strings.HasPrefix(strings.ToLower(rawB64[:idx]), "data:") {
		rawB64 = rawB64[idx+7:]
	}
	if rawB64 == "" || len(rawB64) > 2*1024*1024 {
		return errResp(400, "缺少有效的画布 PNG 数据")
	}
	pngRaw, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		return errResp(400, "PNG Base64 解码失败")
	}
	srcImg, err := skinpng.DecodePNG(pngRaw)
	if err != nil {
		return errResp(400, "画布 PNG 解析失败")
	}

	wantW, wantH := 64, 64
	if kind == "cape" {
		wantW, wantH = 64, 32
	}
	sb := srcImg.Bounds()
	if sb.Dx() != wantW || sb.Dy() != wantH {
		return errResp(400, fmt.Sprintf("%s 局部重绘画布尺寸须为 %d×%d", kind, wantW, wantH))
	}
	rc := body.Rect
	if rc.W < 2 || rc.H < 2 || rc.X < 0 || rc.Y < 0 || rc.X+rc.W > wantW || rc.Y+rc.H > wantH {
		return errResp(400, "选区矩形超出画布边界或宽高不足 2 像素")
	}

	cfg := parseEditorAIConfig(req.Settings)
	if body.BYOK != nil && body.BYOK.Enabled {
		if !cfg.AllowBYOK {
			return errResp(403, "管理员未启用编辑器 BYOK")
		}
		apiURL := strings.TrimSpace(body.BYOK.APIURL)
		apiKey := strings.TrimSpace(body.BYOK.APIKey)
		if apiURL == "" || apiKey == "" {
			return errResp(400, "请填写 BYOK 接口地址和 API Key")
		}
		if _, _, err := validateEditorTargetURL(apiURL, false, true); err != nil {
			return errResp(400, err.Error())
		}
		cfg.APIURL = apiURL
		cfg.APIKey = apiKey
		cfg.Model = strings.TrimSpace(body.BYOK.Model)
		cfg.APIFormat = normalizeEditorAPIFormat(body.BYOK.APIFormat)
		cfg.ReasoningEffort = airelay.NormalizeReasoningEffort(body.BYOK.ReasoningEffort)
		cfg.AllowPrivate = false
		cfg.BYOKActive = true
	} else if cfg.APIURL == "" {
		return errResp(503, "管理员尚未配置 AI 局部重绘接口，请启用 BYOK 填入自己的 API Key")
	}

	// Build cropped target patch upscaled cleanly so image models see sharp pixel detail.
	patch := image.NewNRGBA(image.Rect(0, 0, rc.W, rc.H))
	for py := range rc.H {
		for px := range rc.W {
			patch.SetNRGBA(px, py, srcImg.NRGBAAt(rc.X+px, rc.Y+py))
		}
	}
	scaleFactor := max(4, min(32, 256/max(rc.W, rc.H)))
	upscaled := skinpng.ScaleNearest(patch, rc.W*scaleFactor, rc.H*scaleFactor)
	patchPNG, err := skinpng.EncodePNG(upscaled)
	if err != nil {
		return errResp(500, "准备选区参考图失败")
	}

	fullPrompt := fmt.Sprintf("Crisp unaliased Minecraft pixel-art region texture patch (%dx%d pixel grid scaled %dx). Strictly repaint this local %s UV region cleanly without background checkerboard or text artifacts. Requested edit: %s", rc.W, rc.H, scaleFactor, kind, prompt)

	opCtx, cancel := context.WithTimeout(ctx, redrawTimeout)
	defer cancel()

	outBytes, err := callEditorUpstreamImage(opCtx, cfg, fullPrompt, patchPNG)
	if err != nil {
		return errResp(502, redactEditorSecret(err.Error(), cfg.APIKey))
	}
	decodedOut, _, err := image.Decode(bytes.NewReader(outBytes))
	if err != nil {
		return errResp(502, "无法解码上游返回的图像")
	}
	outNRGBA := skinpng.ToNRGBA(decodedOut)
	downsampled := downsampleBoxMedian(outNRGBA, rc.W, rc.H)

	// Composite strictly inside (rc.X, rc.Y, rc.W, rc.H), leaving every pixel outside untouched!
	dst := skinpng.ToNRGBA(srcImg)
	for py := range rc.H {
		for px := range rc.W {
			c := downsampled.NRGBAAt(px, py)
			if c.A > 0 {
				dst.SetNRGBA(rc.X+px, rc.Y+py, c)
			} else {
				dst.SetNRGBA(rc.X+px, rc.Y+py, color.NRGBA{})
			}
		}
	}
	finalPNG, err := skinpng.EncodePNG(dst)
	if err != nil {
		return errResp(500, "编码重绘结果 PNG 失败")
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"pngBase64": base64.StdEncoding.EncodeToString(finalPNG),
			"rect":      rc,
		}),
	}
}

func downsampleBoxMedian(src *image.NRGBA, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	if sw <= 0 || sh <= 0 {
		return out
	}
	rs := make([]uint8, 0, 32)
	gs := make([]uint8, 0, 32)
	bs := make([]uint8, 0, 32)
	for y := range dstH {
		y0 := max(0, min(sh-1, int(math.Floor((float64(y)+0.2)*float64(sh)/float64(dstH)))))
		y1 := max(y0+1, min(sh, int(math.Ceil((float64(y)+0.8)*float64(sh)/float64(dstH)))))
		for x := range dstW {
			x0 := max(0, min(sw-1, int(math.Floor((float64(x)+0.2)*float64(sw)/float64(dstW)))))
			x1 := max(x0+1, min(sw, int(math.Ceil((float64(x)+0.8)*float64(sw)/float64(dstW)))))
			rs, gs, bs = rs[:0], gs[:0], bs[:0]
			total := 0
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					total++
					c := src.NRGBAAt(b.Min.X+sx, b.Min.Y+sy)
					if c.A >= 128 {
						rs = append(rs, c.R)
						gs = append(gs, c.G)
						bs = append(bs, c.B)
					}
				}
			}
			if len(rs)*2 < total || len(rs) == 0 {
				continue
			}
			sort.Slice(rs, func(i, j int) bool { return rs[i] < rs[j] })
			sort.Slice(gs, func(i, j int) bool { return gs[i] < gs[j] })
			sort.Slice(bs, func(i, j int) bool { return bs[i] < bs[j] })
			mid := len(rs) / 2
			out.SetNRGBA(x, y, color.NRGBA{R: rs[mid], G: gs[mid], B: bs[mid], A: 255})
		}
	}
	return out
}

func normalizeEditorEndpoint(rawURL, defaultSuffix, detectSuffix string) string {
	return airelay.NormalizeOpenAIStyleEndpoint(rawURL, defaultSuffix, detectSuffix)
}

func callEditorUpstreamImage(ctx context.Context, cfg editorAIConfig, prompt string, patchPNG []byte) ([]byte, error) {
	format := resolveEditorAPIFormat(cfg.APIFormat, cfg.APIURL)
	strictPublic := cfg.BYOKActive
	allowPrivate := cfg.AllowPrivate && !cfg.BYOKActive

	modelName := cfg.Model
	if modelName == "" {
		switch format {
		case "gemini":
			modelName = "gemini-2.5-flash-image"
		case "openai_chat_image":
			modelName = "google/gemini-2.5-flash-image"
		default:
			modelName = "gpt-image-1"
		}
	}

	switch format {
	case "gemini":
		endpoint := strings.TrimRight(strings.TrimSpace(cfg.APIURL), "/")
		lowP := strings.ToLower(endpoint)
		if !strings.Contains(lowP, ":generatecontent") {
			endpoint = normalizeEditorEndpoint(endpoint, "/v1beta/models/"+url.PathEscape(modelName)+":generateContent", ":generateContent")
			if strings.HasSuffix(strings.ToLower(endpoint), "/v1beta") || strings.HasSuffix(strings.ToLower(endpoint), "/v1") {
				endpoint += "/models/" + url.PathEscape(modelName) + ":generateContent"
			}
		}
		client, err := newEditorSafeClient(endpoint, allowPrivate, strictPublic, redrawTimeout)
		if err != nil {
			return nil, err
		}
		payload := map[string]any{
			"contents": []map[string]any{{
				"role": "user",
				"parts": []map[string]any{
					{"text": prompt},
					{"inlineData": map[string]string{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(patchPNG)}},
				},
			}},
		}
		rawBody, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if cfg.APIKey != "" {
			req.Header.Set("x-goog-api-key", cfg.APIKey)
		}
		return execEditorImageRequest(ctx, client, req, cfg, format, false)

	case "openai_chat_image":
		endpoint := normalizeEditorEndpoint(cfg.APIURL, "/v1/chat/completions", "/chat/completions")
		client, err := newEditorSafeClient(endpoint, allowPrivate, strictPublic, redrawTimeout)
		if err != nil {
			return nil, err
		}
		dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(patchPNG)
		doChat := func(includeReasoning bool) (int, string, []byte, error) {
			payload := map[string]any{
				"model": modelName,
				"messages": []map[string]any{{
					"role": "user",
					"content": []map[string]any{
						{"type": "text", "text": prompt},
						{"type": "image_url", "image_url": map[string]string{"url": dataURI}},
					},
				}},
			}
			if includeReasoning && cfg.ReasoningEffort != "" {
				payload["reasoning_effort"] = cfg.ReasoningEffort
			}
			rawBody, _ := json.Marshal(payload)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
			if err != nil {
				return 0, "", nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			if cfg.APIKey != "" {
				req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
			}
			return doEditorHTTP(client, req, cfg)
		}
		useReasoning := cfg.ReasoningEffort != ""
		degraded := false
		status, ct, bodyBytes, err := doChat(useReasoning)
		if err != nil {
			return nil, err
		}
		if useReasoning && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && !airelay.IsNonParamUpstreamError(bodyBytes) {
			degraded = true
			status, ct, bodyBytes, err = doChat(false)
			if err != nil {
				return nil, err
			}
		}
		return decodeEditorImageResponse(ctx, status, ct, bodyBytes, cfg, format, degraded)

	default:
		endpoint := normalizeEditorEndpoint(cfg.APIURL, "/v1/images/edits", "/images/edits")
		if strings.HasSuffix(strings.ToLower(endpoint), "/images/generations") {
			endpoint = endpoint[:len(endpoint)-len("/generations")] + "/edits"
		}
		client, err := newEditorSafeClient(endpoint, allowPrivate, strictPublic, redrawTimeout)
		if err != nil {
			return nil, err
		}
		doEdit := func(includeSize bool) (int, string, []byte, error) {
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			_ = mw.WriteField("model", modelName)
			_ = mw.WriteField("prompt", prompt)
			_ = mw.WriteField("n", "1")
			if includeSize {
				_ = mw.WriteField("size", "1024x1024")
			}
			part, err := mw.CreateFormFile("image", "region.png")
			if err != nil {
				return 0, "", nil, err
			}
			_, _ = part.Write(patchPNG)
			_ = mw.Close()

			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
			if err != nil {
				return 0, "", nil, err
			}
			req.Header.Set("Content-Type", mw.FormDataContentType())
			if cfg.APIKey != "" {
				req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
			}
			return doEditorHTTP(client, req, cfg)
		}
		degraded := false
		status, ct, bodyBytes, err := doEdit(true)
		if err != nil {
			return nil, err
		}
		if (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && !airelay.IsNonParamUpstreamError(bodyBytes) {
			degraded = true
			status, ct, bodyBytes, err = doEdit(false)
			if err != nil {
				return nil, err
			}
		}
		return decodeEditorImageResponse(ctx, status, ct, bodyBytes, cfg, format, degraded)
	}
}

func doEditorHTTP(client *http.Client, req *http.Request, cfg editorAIConfig) (int, string, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", nil, fmt.Errorf("AI 重绘请求失败: %s", redactEditorSecret(err.Error(), cfg.APIKey))
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxRedrawUpstreamBytes))
	if err != nil {
		return resp.StatusCode, "", nil, fmt.Errorf("读取 AI 响应失败: %s", redactEditorSecret(err.Error(), cfg.APIKey))
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), bodyBytes, nil
}

func execEditorImageRequest(ctx context.Context, client *http.Client, req *http.Request, cfg editorAIConfig, format string, degraded bool) ([]byte, error) {
	status, ct, bodyBytes, err := doEditorHTTP(client, req, cfg)
	if err != nil {
		return nil, err
	}
	return decodeEditorImageResponse(ctx, status, ct, bodyBytes, cfg, format, degraded)
}

func decodeEditorImageResponse(ctx context.Context, status int, contentType string, bodyBytes []byte, cfg editorAIConfig, format string, degraded bool) ([]byte, error) {
	if status < 200 || status >= 300 {
		return nil, airelay.FormatUpstreamHTTPError("图像重绘模型", format, status, bodyBytes, cfg.APIKey, degraded)
	}

	ct := strings.ToLower(contentType)
	if strings.HasPrefix(ct, "image/") {
		return bodyBytes, nil
	}

	b64, imgURL := airelay.ExtractImagePayloadFromJSON(bodyBytes)
	if b64 != "" {
		raw, decErr := base64.StdEncoding.DecodeString(airelay.StripDataURL(b64))
		if decErr == nil {
			return raw, nil
		}
	}
	if imgURL != "" {
		imgClient, err := newEditorSafeClient(imgURL, cfg.AllowPrivate && !cfg.BYOKActive, cfg.BYOKActive, redrawTimeout)
		if err != nil {
			return nil, err
		}
		gReq, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
		if err != nil {
			return nil, err
		}
		gResp, err := imgClient.Do(gReq)
		if err != nil {
			return nil, err
		}
		defer gResp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(gResp.Body, maxRedrawUpstreamBytes))
		if err != nil || gResp.StatusCode < 200 || gResp.StatusCode >= 300 {
			return nil, errors.New("下载 AI 生成图像 URL 失败")
		}
		return raw, nil
	}
	return nil, errors.New("上游响应未包含可用图像数据")
}
