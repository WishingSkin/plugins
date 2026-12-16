package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/WishingSkin/plugins/shared/skinpng"
)

const (
	maxUpstreamImageBytes  = 16 << 20
	maxUpstreamJSONBytes   = 2 << 20
	maxUpstreamStreamBytes = 4 << 20
)

// allowBYOKLoopbackForTest may be enabled only within package unit tests for httptest servers.
var allowBYOKLoopbackForTest bool

type aiGenerateInput struct {
	AssetKind      string
	CapeWidth      int
	CapeHeight     int
	CandidateCount int
	Prompt         string
	Style          string
	Model          string
	BaseRecipe     *SkinRecipe
	BasePixelSpec  *SkinPixelSpec
	BaseSkin       *image.NRGBA
	ReferenceImage []byte
}

type aiGenerateOutput struct {
	Image     *image.NRGBA
	Recipe    *SkinRecipe
	PixelSpec *SkinPixelSpec
	Summary   string
}

func validateTargetURL(rawURL string, allowPrivate, strictPublicHTTPS bool) (*url.URL, bool, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || len(rawURL) > 2048 || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, false, errors.New("接口 URL 配置无效")
	}
	host := strings.ToLower(u.Hostname())
	isLoopbackHost := host == "localhost" || host == "127.0.0.1" || host == "::1"
	ipLiteral := net.ParseIP(host)
	if ipLiteral != nil {
		if ip4 := ipLiteral.To4(); ip4 != nil {
			ipLiteral = ip4
		}
	}
	isPrivateLiteral := ipLiteral != nil && (ipLiteral.IsPrivate() || ipLiteral.IsLoopback())

	if strictPublicHTTPS {
		allowTestLoopback := allowBYOKLoopbackForTest && isLoopbackHost
		if u.Scheme == "http" {
			if !allowTestLoopback {
				return nil, false, errors.New("自带 API Key 模式仅允许公网 HTTPS 接口地址")
			}
		} else if u.Scheme != "https" {
			return nil, false, errors.New("自带 API Key 模式仅允许公网 HTTPS 接口地址")
		}
		if !allowTestLoopback {
			if isLoopbackHost {
				return nil, false, errors.New("自带 API Key 模式禁止访问本机回环地址")
			}
			if ipLiteral != nil && (isForbiddenIP(ipLiteral) || ipLiteral.IsLoopback() || ipLiteral.IsPrivate() || !ipLiteral.IsGlobalUnicast()) {
				return nil, false, errors.New("自带 API Key 模式禁止访问内网或保留 IP 地址")
			}
		}
		return u, isLoopbackHost, nil
	}

	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost && !(allowPrivate && isPrivateLiteral) {
			return nil, false, errors.New("仅允许 HTTPS 接口，或启用内网节点选项后使用局域网/回环 HTTP")
		}
	default:
		return nil, false, errors.New("不支持的接口协议，请使用 https 或允许的 http")
	}

	if ipLiteral != nil && isForbiddenIP(ipLiteral) {
		return nil, false, errors.New("禁止访问链路本地或元数据保留 IP 地址")
	}
	return u, isLoopbackHost, nil
}

// newSafeAIClient builds an HTTP client enforcing HTTPS (or loopback HTTP; private LAN IPs allowed only when allowPrivate is true)
// and strictly blocking cloud metadata / link-local / multicast addresses and redirects.
func newSafeAIClient(rawURL string, allowPrivate bool, timeout time.Duration) (*http.Client, error) {
	return newSafeAIClientWithMode(rawURL, allowPrivate, false, timeout)
}

var (
	aiTransportPublic       = newSafeAITransport(false, false)
	aiTransportPrivate      = newSafeAITransport(true, false)
	aiTransportStrictPublic = newSafeAITransport(false, true)
)

func newSafeAITransport(allowPrivate, strictPublicHTTPS bool) *http.Transport {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h, p, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			hostLower := strings.ToLower(h)
			isLoopbackHost := hostLower == "localhost" || hostLower == "127.0.0.1" || hostLower == "::1"
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, h)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("无法解析接口域名")
			}
			for _, ipAddr := range ips {
				ip := ipAddr.IP
				if ip4 := ip.To4(); ip4 != nil {
					ip = ip4
				}
				if isForbiddenIP(ip) {
					return nil, errors.New("目标地址解析到受限元数据或保留网段")
				}
				if strictPublicHTTPS {
					if allowBYOKLoopbackForTest && isLoopbackHost {
						if !ip.IsLoopback() {
							return nil, errors.New("回环域名必须解析到本机回环地址")
						}
						continue
					}
					if ip.IsLoopback() || ip.IsPrivate() || !ip.IsGlobalUnicast() {
						return nil, errors.New("自带 API Key 模式禁止访问内网或回环地址")
					}
					continue
				}
				if isLoopbackHost {
					if !ip.IsLoopback() {
						return nil, errors.New("回环域名必须解析到本机回环地址")
					}
				} else if ip.IsLoopback() || ip.IsPrivate() {
					if !allowPrivate {
						return nil, errors.New("默认禁止访问内网 IP，如需对接局域网推理节点请在后台启用允许内网")
					}
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), p))
		},
	}
}

func newSafeAIClientWithMode(rawURL string, allowPrivate, strictPublicHTTPS bool, timeout time.Duration) (*http.Client, error) {
	if _, _, err := validateTargetURL(rawURL, allowPrivate, strictPublicHTTPS); err != nil {
		return nil, err
	}
	transport := aiTransportPublic
	if strictPublicHTTPS {
		transport = aiTransportStrictPublic
	} else if allowPrivate {
		transport = aiTransportPrivate
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func isForbiddenIP(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

func redactSecret(msg string, secrets ...string) string {
	out := msg
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = strings.ReplaceAll(out, s, "[REDACTED]")
		if esc := url.QueryEscape(s); esc != "" && esc != s {
			out = strings.ReplaceAll(out, esc, "[REDACTED]")
		}
	}
	return out
}

func normalizeEndpointURL(rawURL, defaultSuffix, detectSuffix string) string {
	return normalizeOpenAIStyleEndpoint(rawURL, defaultSuffix, detectSuffix)
}

func generateStructuredLLMRecipe(ctx context.Context, cfg aiConfig, modelName string, in aiGenerateInput) (aiGenerateOutput, error) {
	systemPrompt := `You are a Minecraft skin character designer. Output ONLY a single valid JSON object (no markdown commentary outside JSON) with keys:
"summary" (short Chinese description <= 40 chars),
"model" ("default" or "slim"),
"skinTone" ("#RRGGBB"),
"hairColor" ("#RRGGBB"),
"hairAccent" ("#RRGGBB"),
"hairStyle" (one of: "short","spiky","long","bob","ponytail","hood","helmet"),
"eyeColor" ("#RRGGBB"),
"eyeStyle" (one of: "classic","anime","cute","cool","visor"),
"outfitStyle" (one of: "hoodie","jacket","tshirt","armor","coat","dress","suit","kimono"),
"topPrimary" ("#RRGGBB"),
"topSecondary" ("#RRGGBB"),
"topAccent" ("#RRGGBB"),
"bottomStyle" (one of: "pants","shorts","skirt","armor_greaves"),
"sleeveStyle" (one of: "long","short","rolled","sleeveless"),
"bottomPrimary" ("#RRGGBB"),
"bottomAccent" ("#RRGGBB"),
"shoeColor" ("#RRGGBB"),
"accessory" (one of: "none","glasses","headphones","crown","cat_ears","scarf","beanie","goggles"),
"accessoryColor" ("#RRGGBB"),
"hairLayers" (integer 1..3),
"hairSheen" (number 0.2..0.9),
"blushIntensity" (number 0..0.75),
"detailAccent" (boolean),
"shading" (number between 0.10 and 0.30).`

	userParts := []string{
		"Character prompt: " + in.Prompt,
		"Requested arm model: " + in.Model,
	}
	if in.Style != "" {
		userParts = append(userParts, "Art style hint: "+in.Style)
	}
	if len(in.ReferenceImage) > 0 {
		userParts = append(userParts, "Analyze the attached reference character image (hair colors/style, eyes, outfit palette/silhouettes, accessories) while blending the text prompt accurately into the SkinRecipe JSON.")
	}
	if in.BaseRecipe != nil {
		encodedBase, _ := json.Marshal(in.BaseRecipe)
		userParts = append(userParts, "Refine the existing recipe (keep attributes not changed by the user's new instruction): "+string(encodedBase))
	}

	rawContent, err := callStructuredLLMText(ctx, cfg, modelName, systemPrompt, strings.Join(userParts, "\n"), in.ReferenceImage, nil)
	if err != nil {
		return aiGenerateOutput{}, err
	}
	jsonText := extractJSONObject(rawContent)
	if jsonText == "" {
		return aiGenerateOutput{}, errors.New("文本模型未返回有效 JSON 配方（未扣费）")
	}

	recipe := SkinRecipe{}
	if in.BaseRecipe != nil {
		recipe = *in.BaseRecipe
	}
	if err := json.Unmarshal([]byte(jsonText), &recipe); err != nil {
		return aiGenerateOutput{}, errors.New("无法解析 AI 返回的皮肤配方 JSON（未扣费）")
	}
	norm := NormalizeRecipe(recipe, in.Model)
	img := RenderRecipe(norm)
	return aiGenerateOutput{
		Image:   img,
		Recipe:  &norm,
		Summary: norm.Summary,
	}, nil
}

func generateStructuredLLMPixelGrid(ctx context.Context, cfg aiConfig, modelName string, in aiGenerateInput) (aiGenerateOutput, error) {
	armW := 4
	if in.Model == "slim" {
		armW = 3
	}

	systemPrompt := fmt.Sprintf(`You are an expert Minecraft pixel-art skin designer. Output ONLY a single valid JSON object (no markdown fences) adhering strictly to the D2-Strict Per-Face Pixel Grid schema.
Top-level keys:
- "summary": short Chinese description (<= 40 chars)
- "model": %q
- "baseSkinColor": "#RRGGBB" base skin color for opaque fills
- "mirrorLeftArmFromRight": boolean (true mirrors right_arm/right_sleeve into left_arm/left_sleeve)
- "mirrorLeftLegFromRight": boolean (true mirrors right_leg/right_pant into left_leg/left_pant)
- "palette": map of 18-32 single-character symbols (excluding "." and " ") -> "#RRGGBB". Use 4-6 step hue-shifted pixel-art ramps (cooler, darker shadows; warmer, brighter highlights) for hair, skin, clothes, shoes, eyes, and accents.
- "faces": map of part -> face -> array of strings (exactly W chars per string, H strings total).
Exact required dimensions (W x H) per face:
- "head" (and optional "hat"): top 8x8, bottom 8x8, right 8x8, front 8x8, left 8x8, back 8x8
- "torso" (and optional "jacket"): front 8x12, back 8x12, left 4x12, right 4x12, top 8x4, bottom 8x4
- "right_arm" / "left_arm" (and optional "right_sleeve" / "left_sleeve"): front %dx12, back %dx12, left 4x12, right 4x12, top %dx4, bottom %dx4
- "right_leg" / "left_leg" (and optional "right_pant" / "left_pant"): front 4x12, back 4x12, left 4x12, right 4x12, top 4x4, bottom 4x4
Completeness rules:
1. Every non-mirrored Base part ("head","torso","right_arm","right_leg", plus "left_arm"/"left_leg" if mirror flag is false) MUST include ALL 6 faces ("top","bottom","right","front","left","back") so limbs are never left bare from behind or the side.
2. When you want asymmetric details (like a single glove or strap), keep mirror flag true AND provide ONLY the overridden faces in "left_arm"/"left_sleeve"/"left_leg"/"left_pant".
3. Use "." for transparent pixels in Overlay layers ("hat","jacket","right_sleeve","left_sleeve","right_pant","left_pant"). Always design rich "hat" & "jacket" accents (goggles, hair bangs, headphones, jacket lapels, hood, cape emblem) for crisp 3D depth.
4. Shade faces cleanly (darker inner/bottom folds, brighter shoulders/hair crown, sclera "N"+iris "E" eyes on row 4 of head.front).
Concise 8x8 hue-shifted head.front example:
["OPHHHHPI","PHHJHHGI","OGHHHGPO","MHKKKKHM","MNEKKENM","MKKKKKKM","LKKUKKKL","MLKKKKLM"]`, in.Model, armW, armW, armW, armW)

	userParts := []string{
		"Character prompt: " + in.Prompt,
		fmt.Sprintf("Target skin model: %s (arm front/back/top/bottom width = %d px)", in.Model, armW),
	}
	if in.Style != "" {
		userParts = append(userParts, "Art style hint: "+in.Style)
	}
	if len(in.ReferenceImage) > 0 {
		userParts = append(userParts, "Analyze the attached reference image carefully (hair color/style, eye color, jacket/outfit details, footwear, hat accessories) and transcribe them crisply onto all 6 faces of the Minecraft pixel grid.")
	}
	if in.BasePixelSpec != nil {
		baseJSON, _ := json.Marshal(in.BasePixelSpec)
		userParts = append(userParts, "Refine the existing pixel skin spec below. You may return a partial JSON patch containing ONLY updated palette keys and modified faces (unchanged parts will be preserved), OR a full spec:\n"+string(baseJSON))
	}

	userPrompt := strings.Join(userParts, "\n")
	rawContent, err := callStructuredLLMText(ctx, cfg, modelName, systemPrompt, userPrompt, in.ReferenceImage, nil)
	if err != nil {
		return aiGenerateOutput{}, err
	}

	parseAndRender := func(rawReply string) (*SkinPixelSpec, *SkinRecipe, *image.NRGBA, []string, error) {
		jsonText := extractJSONObject(rawReply)
		if jsonText == "" {
			return nil, nil, nil, []string{"response did not contain a valid JSON object"}, errors.New("文本模型未返回有效 JSON（未扣费）")
		}
		var probe struct {
			Faces      map[string]any `json:"faces"`
			SkinTone   string         `json:"skinTone"`
			HairColor  string         `json:"hairColor"`
			TopPrimary string         `json:"topPrimary"`
		}
		_ = json.Unmarshal([]byte(jsonText), &probe)
		if len(probe.Faces) == 0 && (probe.SkinTone != "" || probe.HairColor != "" || probe.TopPrimary != "") && in.BasePixelSpec == nil {
			var legacy SkinRecipe
			if uErr := json.Unmarshal([]byte(jsonText), &legacy); uErr == nil {
				norm := NormalizeRecipe(legacy, in.Model)
				return nil, &norm, RenderRecipe(norm), nil, nil
			}
		}

		var parsed SkinPixelSpec
		if uErr := json.Unmarshal([]byte(jsonText), &parsed); uErr != nil {
			return nil, nil, nil, []string{"invalid JSON structure: " + uErr.Error()}, errors.New("无法解析 AI 返回的像素网格 JSON（未扣费）")
		}
		candidate := &parsed
		if in.BasePixelSpec != nil {
			candidate = MergePixelSpec(in.BasePixelSpec, &parsed)
		}
		norm := NormalizePixelSpec(candidate, in.Model)
		img, valErrs, valErr := ValidateAndRenderPixelSpec(norm, in.Model == "slim")
		return norm, nil, img, valErrs, valErr
	}

	norm, legacyRecipe, img, valErrs, valErr := parseAndRender(rawContent)
	if valErr != nil && len(valErrs) > 0 {
		repairMsg := fmt.Sprintf("Your JSON failed D2-Strict validation with these exact errors:\n- %s\nFix EVERY listed issue (fill any missing base faces and match exact WxH dimensions for %s model armW=%d, keeping all palette symbols defined) and output ONLY the corrected valid JSON object.", strings.Join(valErrs, "\n- "), in.Model, armW)
		turns := []llmExtraTurn{
			{Role: "assistant", Text: rawContent},
			{Role: "user", Text: repairMsg},
		}
		if repairedReply, rErr := callStructuredLLMText(ctx, cfg, modelName, systemPrompt, userPrompt, nil, turns); rErr == nil {
			norm2, leg2, img2, _, valErr2 := parseAndRender(repairedReply)
			if valErr2 == nil && img2 != nil {
				norm, legacyRecipe, img, valErr = norm2, leg2, img2, nil
			} else if valErr2 != nil {
				valErr = valErr2
			}
		}
	}

	if valErr != nil || img == nil {
		if valErr != nil {
			return aiGenerateOutput{}, fmt.Errorf("像素网格校验未通过: %s（未扣费）", truncateRunes(valErr.Error(), 90))
		}
		return aiGenerateOutput{}, errors.New("未能渲染有效的 64×64 像素皮肤（未扣费）")
	}

	if legacyRecipe != nil {
		return aiGenerateOutput{
			Image:   img,
			Recipe:  legacyRecipe,
			Summary: legacyRecipe.Summary,
		}, nil
	}
	if norm.Summary == "" {
		norm.Summary = "AI 像素精绘：" + truncateRunes(in.Prompt, 32)
	}
	return aiGenerateOutput{
		Image:     img,
		PixelSpec: norm,
		Summary:   norm.Summary,
	}, nil
}

func generateAsyncWorker(ctx context.Context, cfg aiConfig, in aiGenerateInput) (aiGenerateOutput, error) {
	client, err := newSafeAIClient(cfg.WorkerURL, cfg.AllowPrivateWorker, cfg.Timeout)
	if err != nil {
		return aiGenerateOutput{}, err
	}
	reqW, reqH := 64, 64
	if in.AssetKind == assetKindCape {
		reqW, reqH = in.CapeWidth, in.CapeHeight
		if reqW <= 0 || reqH <= 0 {
			reqW, reqH = 64, 32
		}
	}
	payload := map[string]any{
		"assetKind": in.AssetKind,
		"prompt":    in.Prompt,
		"model":     in.Model,
		"style":     in.Style,
		"width":     reqW,
		"height":    reqH,
	}
	if len(in.ReferenceImage) > 0 {
		payload["referenceImageBase64"] = base64.StdEncoding.EncodeToString(in.ReferenceImage)
	}
	if in.BaseSkin != nil {
		if b := UpscaleSkinForEditPNG(in.BaseSkin); len(b) > 0 {
			payload["baseSkinBase64"] = base64.StdEncoding.EncodeToString(b)
		}
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.WorkerURL, bytes.NewReader(rawBody))
	if err != nil {
		return aiGenerateOutput{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.WorkerSecret != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.WorkerSecret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return aiGenerateOutput{}, fmt.Errorf("外部推理节点连接失败: %s", redactSecret(err.Error(), cfg.WorkerSecret))
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamImageBytes))
	if err != nil {
		return aiGenerateOutput{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return aiGenerateOutput{}, fmt.Errorf("外部推理节点返回 HTTP %d（未扣费）", resp.StatusCode)
	}

	finishWorkerImage := func(img image.Image, layout string) (aiGenerateOutput, error) {
		nrgba := skinpng.ToNRGBA(img)
		if in.AssetKind == assetKindCape {
			return aiGenerateOutput{
				Image:   nrgba,
				Summary: "外部节点披风生成：" + truncateRunes(in.Prompt, 32),
			}, nil
		}
		if strings.EqualFold(strings.TrimSpace(layout), "ortho_b2") {
			projected, projErr := ProjectOrthoTurnaroundToSkin(nrgba, in.Model == "slim", 36)
			if projErr != nil {
				return aiGenerateOutput{}, projErr
			}
			return aiGenerateOutput{
				Image:   projected,
				Summary: "外部节点正交生成：" + truncateRunes(in.Prompt, 32),
			}, nil
		}
		return aiGenerateOutput{
			Image:   nrgba,
			Summary: "外部节点生成：" + truncateRunes(in.Prompt, 36),
		}, nil
	}

	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "image/") {
		decoded, err := decodeSupportedImage(bodyBytes)
		if err != nil {
			return aiGenerateOutput{}, errors.New("无法解析推理节点返回的图像（未扣费）")
		}
		return finishWorkerImage(decoded, "")
	}

	type workerPayload struct {
		ID        string `json:"id"`
		Status    string `json:"status"`
		PollURL   string `json:"pollUrl"`
		PNGBase64 string `json:"pngBase64"`
		ImageURL  string `json:"imageUrl"`
		Layout    string `json:"layout"`
		Error     string `json:"error"`
	}
	var wp workerPayload
	if err := json.Unmarshal(bodyBytes, &wp); err != nil {
		return aiGenerateOutput{}, errors.New("外部推理节点返回格式无效（未扣费）")
	}

	var activePollURL string
	for {
		status := strings.ToLower(strings.TrimSpace(wp.Status))
		if wp.Error != "" || status == "failed" || status == "error" || status == "canceled" {
			msg := strings.TrimSpace(wp.Error)
			if msg == "" {
				msg = "外部推理节点任务失败"
			}
			return aiGenerateOutput{}, errors.New(redactSecret(msg, cfg.WorkerSecret) + "（未扣费）")
		}
		if b64 := strings.TrimSpace(wp.PNGBase64); b64 != "" {
			imgBytes, err := base64.StdEncoding.DecodeString(stripDataURLPrefix(b64))
			if err != nil {
				return aiGenerateOutput{}, errors.New("推理节点 pngBase64 无效（未扣费）")
			}
			decoded, err := decodeSupportedImage(imgBytes)
			if err != nil {
				return aiGenerateOutput{}, errors.New("无法解码推理节点返回图像（未扣费）")
			}
			return finishWorkerImage(decoded, wp.Layout)
		}
		if imgURL := strings.TrimSpace(wp.ImageURL); imgURL != "" {
			imgClient, err := newSafeAIClient(imgURL, cfg.AllowPrivateWorker, cfg.Timeout)
			if err != nil {
				return aiGenerateOutput{}, err
			}
			imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
			if err != nil {
				return aiGenerateOutput{}, err
			}
			if cfg.WorkerSecret != "" && sameOrigin(imgURL, cfg.WorkerURL) {
				imgReq.Header.Set("Authorization", "Bearer "+cfg.WorkerSecret)
			}
			imgResp, err := imgClient.Do(imgReq)
			if err != nil {
				return aiGenerateOutput{}, errors.New(redactSecret(err.Error(), cfg.WorkerSecret))
			}
			imgBytes, readErr := io.ReadAll(io.LimitReader(imgResp.Body, maxUpstreamImageBytes))
			imgResp.Body.Close()
			if readErr != nil || imgResp.StatusCode < 200 || imgResp.StatusCode >= 300 {
				return aiGenerateOutput{}, errors.New("无法获取推理节点输出图片（未扣费）")
			}
			decoded, err := decodeSupportedImage(imgBytes)
			if err != nil {
				return aiGenerateOutput{}, errors.New("无法解码推理节点图片（未扣费）")
			}
			return finishWorkerImage(decoded, wp.Layout)
		}

		if status != "queued" && status != "running" && status != "processing" && status != "starting" {
			return aiGenerateOutput{}, errors.New("外部推理节点未返回有效图片或轮询状态（未扣费）")
		}
		if p := strings.TrimSpace(wp.PollURL); p != "" {
			activePollURL = p
		} else if activePollURL == "" && wp.ID != "" {
			activePollURL = strings.TrimRight(cfg.WorkerURL, "/") + "/" + url.PathEscape(wp.ID)
		}
		pollTarget := activePollURL
		if pollTarget == "" {
			return aiGenerateOutput{}, errors.New("外部异步节点未提供 pollUrl 或任务 ID（未扣费）")
		}
		pollClient, err := newSafeAIClient(pollTarget, cfg.AllowPrivateWorker, cfg.Timeout)
		if err != nil {
			return aiGenerateOutput{}, err
		}

		select {
		case <-ctx.Done():
			return aiGenerateOutput{}, errors.New("等待外部推理节点超时（未扣费）")
		case <-time.After(150 * time.Millisecond):
		}

		pReq, err := http.NewRequestWithContext(ctx, http.MethodGet, pollTarget, nil)
		if err != nil {
			return aiGenerateOutput{}, err
		}
		if cfg.WorkerSecret != "" && sameOrigin(pollTarget, cfg.WorkerURL) {
			pReq.Header.Set("Authorization", "Bearer "+cfg.WorkerSecret)
		}
		pResp, err := pollClient.Do(pReq)
		if err != nil {
			return aiGenerateOutput{}, fmt.Errorf("轮询外部节点失败: %s", redactSecret(err.Error(), cfg.WorkerSecret))
		}
		pBytes, readErr := io.ReadAll(io.LimitReader(pResp.Body, maxUpstreamImageBytes))
		pResp.Body.Close()
		if readErr != nil || pResp.StatusCode < 200 || pResp.StatusCode >= 300 {
			return aiGenerateOutput{}, fmt.Errorf("轮询外部节点异常 HTTP %d（未扣费）", pResp.StatusCode)
		}
		if strings.HasPrefix(strings.ToLower(pResp.Header.Get("Content-Type")), "image/") {
			decoded, err := decodeSupportedImage(pBytes)
			if err != nil {
				return aiGenerateOutput{}, errors.New("无法解析轮询返回的图像（未扣费）")
			}
			return finishWorkerImage(decoded, wp.Layout)
		}
		wp = workerPayload{}
		if err := json.Unmarshal(pBytes, &wp); err != nil {
			return aiGenerateOutput{}, errors.New("外部节点轮询响应 JSON 无效（未扣费）")
		}
	}
}

var (
	reThinkBlock     = regexp.MustCompile(`(?is)<think\b[^>]*>.*?</think>`)
	reReasoningBlock = regexp.MustCompile(`(?is)<reasoning\b[^>]*>.*?</reasoning>`)
	reFenceBlock     = regexp.MustCompile("(?s)```(?:json|JSON)?\\s*\\n?(.*?)```")
)

func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reThinkBlock.ReplaceAllString(s, "")
	s = reReasoningBlock.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	for _, m := range reFenceBlock.FindAllStringSubmatch(s, -1) {
		if len(m) >= 2 {
			if obj := extractBalancedJSONObject(m[1]); obj != "" && json.Valid([]byte(obj)) {
				return obj
			}
		}
	}
	if obj := extractBalancedJSONObject(s); obj != "" && json.Valid([]byte(obj)) {
		return obj
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return ""
	}
	return s[start : end+1]
}

func extractBalancedJSONObject(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		depth := 0
		inStr := false
		escaped := false
		for j := i; j < len(s); j++ {
			ch := s[j]
			if inStr {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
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
					candidate := strings.TrimSpace(s[i : j+1])
					if json.Valid([]byte(candidate)) {
						return candidate
					}
					break
				}
			}
			if depth == 0 && j > i {
				break
			}
		}
	}
	return ""
}

func stripDataURLPrefix(s string) string {
	if idx := strings.Index(s, ","); idx >= 0 && strings.Contains(s[:idx], "base64") {
		return s[idx+1:]
	}
	return s
}

func sameOrigin(aRaw, bRaw string) bool {
	a, err1 := url.Parse(aRaw)
	b, err2 := url.Parse(bRaw)
	return err1 == nil && err2 == nil && a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}
