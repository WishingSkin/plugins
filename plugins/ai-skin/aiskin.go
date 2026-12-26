package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/WishingSkin/plugins/shared/airelay"
	"github.com/WishingSkin/plugins/shared/hostclient"
	"github.com/WishingSkin/plugins/shared/skinpng"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

const (
	maxPromptRunes        = 500
	maxJobsRetained       = 64
	maxHistoryPerUser     = 12
	maxGlobalHistoryItems = 48
	historyTTL            = 7 * 24 * time.Hour
	histIdxPrefix         = "hist_idx:"
	histItemPrefix        = "hist_item:"
	maxAuditLogs          = 50
	jobTTL                = 15 * time.Minute

	usageShardCount       = 16
	dailyUsageLegacyKey   = "daily_usage"
	dailyUsagePrefix      = "daily_usage_"
	monthlyUsageLegacyKey = "monthly_usage"
	monthlyUsagePrefix    = "monthly_usage_"
	maxKVValueBytes       = 60000
)

const (
	engineStructuredLLM = "structured_llm"
	engineImageAPI      = "image_api"
	engineAsyncWorker   = "async_worker"
	engineLocalDemo     = "local_demo"
)

type aiConfig struct {
	DefaultEngine      string
	LLMApiURL          string
	LLMApiKey          string
	LLMModel           string
	LLMRenderMode      string
	LLMAPIFormat       string
	LLMResponseMode    string
	LLMReasoningEffort string
	ModelPresetProfile string
	ImageApiURL        string
	ImageApiKey        string
	ImageModel         string
	ImageAPIMode       string
	ImageAPIFormat     string
	ImageResponseMode  string
	WorkerURL          string
	WorkerSecret       string
	AllowPrivateWorker bool
	AllowLocalFallback bool
	PointsCost         int64
	DailyLimit         int
	MonthlySiteBudget  int
	MonthlyUserLimit   int
	CooldownSeconds    int
	AllowPublicSave    bool
	Timeout            time.Duration
	AllowBYOK          bool
	BYOKSkipPoints     bool
	BYOKSkipDailyLimit bool
	BYOKActive         bool
}

type aiBYOKInput struct {
	Enabled      bool   `json:"enabled"`
	APIURL       string `json:"apiUrl"`
	APIKey       string `json:"apiKey"`
	Model        string `json:"model"`
	APIFormat    string `json:"apiFormat"`
	ResponseMode    string `json:"responseMode"`
	ReasoningEffort string `json:"reasoningEffort"`
	RenderMode      string `json:"renderMode"`
	ImageMode    string `json:"imageMode"`
}

type engineAvailability struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Configured bool   `json:"configured"`
	Hint       string `json:"hint"`
}

type aiStats struct {
	TotalGenerated int `json:"totalGenerated"`
	TotalFailed    int `json:"totalFailed"`
	TotalSaved     int `json:"totalSaved"`
}

type aiAuditEntry struct {
	Time       string `json:"time"`
	UserID     int64  `json:"userId"`
	Engine     string `json:"engine"`
	Status     string `json:"status"`
	DurationMs int64  `json:"durationMs"`
	Detail     string `json:"detail"`
}

type aiCandidateDraft struct {
	Index         int    `json:"index"`
	Label         string `json:"label"`
	PreviewBase64 string `json:"previewBase64"`
	LooksOrtho    bool   `json:"looksOrtho,omitempty"`
	rawPNG        []byte
}

type aiJob struct {
	ID                 string             `json:"jobId"`
	UserID             int64              `json:"-"`
	Engine             string             `json:"engine"`
	AssetKind          string             `json:"assetKind,omitempty"`
	CapeResolution     string             `json:"capeResolution,omitempty"`
	Model              string             `json:"model"`
	Prompt             string             `json:"prompt"`
	Status             string             `json:"status"` // queued, running, awaiting_selection, succeeded, failed
	Stage              string             `json:"stage"`
	Summary            string             `json:"summary,omitempty"`
	Recipe             *SkinRecipe        `json:"recipe,omitempty"`
	PixelSpec          *SkinPixelSpec     `json:"pixelSpec,omitempty"`
	PNGBase64          string             `json:"pngBase64,omitempty"`
	FrontPreviewBase64 string             `json:"frontPreviewBase64,omitempty"`
	BackPreviewBase64  string             `json:"backPreviewBase64,omitempty"`
	Candidates         []aiCandidateDraft `json:"candidates,omitempty"`
	PointsSpent        int64              `json:"pointsSpent,omitempty"`
	Balance            string             `json:"balance,omitempty"`
	Error              string             `json:"error,omitempty"`
	DateKey            string             `json:"-"`
	MonthKey           string             `json:"-"`
	CreatedAt          time.Time          `json:"-"`
	UpdatedAt          time.Time          `json:"-"`
	DurationMs         int64              `json:"durationMs,omitempty"`
	BYOKUsed           bool               `json:"byok,omitempty"`
	ExpectedPointsCost int64              `json:"-"`
	ImageDirectUV      bool               `json:"-"`
	CapeWidth          int                `json:"-"`
	CapeHeight         int                `json:"-"`
	NeedsFlush         bool               `json:"-"`
	Counted            bool               `json:"-"`
	DryRun             bool               `json:"-"`
	selecting          bool
}

type aiHistoryItem struct {
	ID             string         `json:"jobId"`
	UserID         int64          `json:"userId"`
	Engine         string         `json:"engine"`
	AssetKind      string         `json:"assetKind,omitempty"`
	CapeResolution string         `json:"capeResolution,omitempty"`
	Model          string         `json:"model"`
	Prompt         string         `json:"prompt"`
	Summary        string         `json:"summary,omitempty"`
	Recipe         *SkinRecipe    `json:"recipe,omitempty"`
	PixelSpec      *SkinPixelSpec `json:"pixelSpec,omitempty"`
	PNGBase64      string         `json:"pngBase64"`
	CreatedAt      time.Time      `json:"createdAt"`
	ExpiresAt      time.Time      `json:"expiresAt"`
}

type aiHistoryView struct {
	JobID              string         `json:"jobId"`
	Engine             string         `json:"engine"`
	AssetKind          string         `json:"assetKind,omitempty"`
	CapeResolution     string         `json:"capeResolution,omitempty"`
	Model              string         `json:"model"`
	Prompt             string         `json:"prompt"`
	Summary            string         `json:"summary,omitempty"`
	Recipe             *SkinRecipe    `json:"recipe,omitempty"`
	PixelSpec          *SkinPixelSpec `json:"pixelSpec,omitempty"`
	PNGBase64          string         `json:"pngBase64"`
	FrontPreviewBase64 string         `json:"frontPreviewBase64,omitempty"`
	BackPreviewBase64  string         `json:"backPreviewBase64,omitempty"`
	CreatedAt          string         `json:"createdAt"`
	ExpiresAt          string         `json:"expiresAt"`
}

type jobManager struct {
	mu                     sync.Mutex
	hydrated               bool
	jobs                   map[string]*aiJob
	activeByUser           map[int64]string
	lastSubmit             map[int64]time.Time
	lastBYOKTest           map[int64]time.Time
	dailyUsage             map[string]map[int64]int
	monthlyUsage           map[string]map[int64]int
	legacyDailyPresent     bool
	legacyMonthlyPresent   bool
	persistedDailyShards   [usageShardCount]bool
	persistedMonthlyShards [usageShardCount]bool
	historyIndex           map[int64][]string
	historyItems           map[string]*aiHistoryItem
	dirtyHistUsers         map[int64]bool
	dirtyHistItems         map[string]bool
	stats                  aiStats
	logs                   []aiAuditEntry
	dirty                  bool
}

var manager = newJobManager()

func newJobManager() *jobManager {
	return &jobManager{
		jobs:           map[string]*aiJob{},
		activeByUser:   map[int64]string{},
		lastSubmit:     map[int64]time.Time{},
		lastBYOKTest:   map[int64]time.Time{},
		dailyUsage:     map[string]map[int64]int{},
		monthlyUsage:   map[string]map[int64]int{},
		historyIndex:   map[int64][]string{},
		historyItems:   map[string]*aiHistoryItem{},
		dirtyHistUsers: map[int64]bool{},
		dirtyHistItems: map[string]bool{},
		logs:           []aiAuditEntry{},
	}
}

func resetJobManagerForTest() {
	manager = newJobManager()
}

func handleRequest(ctx context.Context, req sdk.RuntimeRequest) (any, error) {
	if req.Kind != "route" {
		return errResp(400, "unsupported request"), nil
	}
	cfg := parseAIConfig(req.Settings)
	manager.hydrateLocked(req.Data)

	switch {
	case req.Method == http.MethodGet && req.Path == "/config":
		return routeGetConfig(ctx, cfg, req), nil
	case req.Method == http.MethodPost && req.Path == "/generate":
		return routePostGenerate(ctx, cfg, req), nil
	case req.Method == http.MethodPost && req.Path == "/jobs/select":
		return routePostSelectJob(ctx, req), nil
	case req.Method == http.MethodPost && req.Path == "/models":
		return routePostModels(ctx, cfg, req), nil
	case req.Method == http.MethodPost && req.Path == "/byok/test":
		return routePostBYOKTest(ctx, cfg, req), nil
	case req.Method == http.MethodGet && req.Path == "/jobs":
		return routeGetJob(req), nil
	case req.Method == http.MethodGet && req.Path == "/history":
		return routeGetHistory(req), nil
	case req.Method == http.MethodPost && req.Path == "/history/delete":
		return routePostHistoryDelete(req), nil
	case req.Method == http.MethodPost && req.Path == "/save":
		return routePostSave(ctx, cfg, req), nil
	case req.Method == http.MethodGet && req.Path == "/admin/status":
		if !req.Principal.Admin {
			return errResp(403, "需要管理员权限"), nil
		}
		return routeAdminStatus(cfg), nil
	case req.Method == http.MethodPost && req.Path == "/admin/models":
		if !req.Principal.Admin {
			return errResp(403, "需要管理员权限"), nil
		}
		return routeAdminModels(ctx, cfg, req), nil
	case req.Method == http.MethodPost && req.Path == "/admin/test":
		if !req.Principal.Admin {
			return errResp(403, "需要管理员权限"), nil
		}
		return routeAdminTest(ctx, cfg, req), nil
	case req.Method == http.MethodPost && req.Path == "/admin/clear-logs":
		if !req.Principal.Admin {
			return errResp(403, "需要管理员权限"), nil
		}
		return routeAdminClearLogs(), nil
	default:
		return errResp(404, "not found"), nil
	}
}

func parseAIConfig(settings map[string]any) aiConfig {
	cfg := aiConfig{
		DailyLimit:        5,
		CooldownSeconds:   15,
		Timeout:           180 * time.Second,
		LLMAPIFormat:      llmFormatAuto,
		LLMResponseMode:   llmRespAuto,
		ImageAPIFormat:    imageFormatAuto,
		ImageResponseMode: imageRespAuto,
		BYOKSkipPoints:    true,
	}
	if settings == nil {
		return cfg
	}
	str := func(key string) string {
		if v, ok := settings[key].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	cfg.DefaultEngine = strings.ToLower(str("default_engine"))
	cfg.LLMApiURL = str("llm_api_url")
	cfg.LLMApiKey = str("llm_api_key")
	cfg.LLMModel = str("llm_model")
	cfg.LLMRenderMode = strings.ToLower(str("llm_render_mode"))
	if cfg.LLMRenderMode != "recipe" {
		cfg.LLMRenderMode = "pixel_grid"
	}
	cfg.LLMAPIFormat = normalizeLLMFormat(str("llm_api_format"))
	cfg.LLMResponseMode = normalizeLLMResponseMode(str("llm_response_mode"))
	cfg.LLMReasoningEffort = normalizeReasoningEffort(str("llm_reasoning_effort"))
	cfg.ModelPresetProfile = strings.ToLower(str("model_preset_profile"))
	if cfg.ModelPresetProfile == "" {
		cfg.ModelPresetProfile = "custom"
	}
	if cfg.LLMReasoningEffort == "" && cfg.ModelPresetProfile != "custom" {
		if preset, ok := airelay.LookupPreset(cfg.ModelPresetProfile); ok {
			cfg.LLMReasoningEffort = preset.ReasoningEffort
		}
	}
	cfg.ImageApiURL = str("image_api_url")
	cfg.ImageApiKey = str("image_api_key")
	cfg.ImageModel = str("image_model")
	cfg.ImageAPIMode = strings.ToLower(str("image_api_mode"))
	if cfg.ImageAPIMode != "direct_uv" {
		cfg.ImageAPIMode = "ortho_b2"
	}
	cfg.ImageAPIFormat = normalizeImageFormat(str("image_api_format"))
	cfg.ImageResponseMode = normalizeImageResponseMode(str("image_response_mode"))
	cfg.WorkerURL = str("worker_url")
	cfg.WorkerSecret = str("worker_secret")
	if v, ok := settings["allow_private_worker"].(bool); ok {
		cfg.AllowPrivateWorker = v
	}
	if v, ok := settings["allow_local_fallback"].(bool); ok {
		cfg.AllowLocalFallback = v
	}
	if v, ok := settings["allow_public_save"].(bool); ok {
		cfg.AllowPublicSave = v
	}
	if v, ok := settings["allow_byok"].(bool); ok {
		cfg.AllowBYOK = v
	}
	if v, ok := settings["byok_skip_points"].(bool); ok {
		cfg.BYOKSkipPoints = v
	}
	if v, ok := settings["byok_skip_daily_limit"].(bool); ok {
		cfg.BYOKSkipDailyLimit = v
	}
	if v, ok := settings["points_cost"].(float64); ok && v > 0 {
		cfg.PointsCost = int64(v)
	}
	if v, ok := settings["daily_limit"].(float64); ok && v >= 0 {
		cfg.DailyLimit = int(v)
	}
	if v, ok := settings["monthly_site_budget"].(float64); ok && v >= 0 {
		cfg.MonthlySiteBudget = int(v)
	}
	if v, ok := settings["monthly_user_limit"].(float64); ok && v >= 0 {
		cfg.MonthlyUserLimit = int(v)
	}
	if v, ok := settings["cooldown_seconds"].(float64); ok && v >= 0 {
		cfg.CooldownSeconds = int(v)
	}
	if v, ok := settings["timeout_seconds"].(float64); ok && v > 0 {
		sec := int(v)
		if sec < 15 {
			sec = 15
		} else if sec > 300 {
			sec = 300
		}
		cfg.Timeout = time.Duration(sec) * time.Second
	}
	return cfg
}

func availableEngines(cfg aiConfig) ([]engineAvailability, string) {
	list := []engineAvailability{
		{
			ID:         engineStructuredLLM,
			Label:      "纯文本 AI 像素精绘 (D2-Strict)",
			Configured: cfg.LLMApiURL != "" && (cfg.LLMApiKey != "" || isLoopbackURL(cfg.LLMApiURL) || cfg.AllowPrivateWorker),
			Hint:       "零显卡直绘 64×64 分面像素网格与双层外饰，支持多轮局部微调与参考图解析",
		},
		{
			ID:         engineImageAPI,
			Label:      "云端图像正交投影 (B2-v2)",
			Configured: cfg.ImageApiURL != "" && (cfg.ImageApiKey != "" || isLoopbackURL(cfg.ImageApiURL) || cfg.AllowPrivateWorker),
			Hint:       "生成正交前后双视图后确定性投影并量化为 36 色 64×64 像素皮肤，适合二次元与复杂花纹",
		},
		{
			ID:         engineAsyncWorker,
			Label:      "外部专用算力节点",
			Configured: cfg.WorkerURL != "",
			Hint:       "对接自定义 ComfyUI / LoRA HTTP Worker，支持异步队列与轮询",
		},
		{
			ID:         engineLocalDemo,
			Label:      "本地关键词演示引擎",
			Configured: cfg.AllowLocalFallback,
			Hint:       "纯本地关键词色彩合成，无需外部 API Key，适合开发演示",
		},
	}

	preferred := cfg.DefaultEngine
	for _, item := range list {
		if item.ID == preferred && item.Configured {
			return list, preferred
		}
	}
	for _, item := range list {
		if item.Configured {
			return list, item.ID
		}
	}
	return list, ""
}

func routeGetConfig(ctx context.Context, cfg aiConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	engines, defaultEng := availableEngines(cfg)
	now := time.Now()
	today := utcDateKey(now)
	thisMonth := utcMonthKey(now)
	usedToday := manager.userDailyCount(today, req.Principal.ID)
	usedThisMonth := manager.userMonthlyCount(thisMonth, req.Principal.ID)
	siteUsedThisMonth := manager.siteMonthlyCount(thisMonth)
	activeJobID := manager.userActiveJob(req.Principal.ID)

	balance := ""
	pointsEnabled := false
	if hc, err := hostclient.FromEnv(); err == nil {
		if site, err := hc.Site(ctx); err == nil {
			pointsEnabled = site.PointsEnabled
		}
		if req.Principal.ID > 0 {
			if summary, err := hc.UserSummary(ctx, req.Principal.ID); err == nil {
				balance = summary.Score
			}
		}
	}

	writes := manager.flushPendingWrites()

	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"engines":         engines,
			"defaultEngine":   defaultEng,
			"pointsCost":      cfg.PointsCost,
			"pointsEnabled":   pointsEnabled,
			"balance":         balance,
			"dailyLimit":         cfg.DailyLimit,
			"usedToday":          usedToday,
			"monthlyUserLimit":   cfg.MonthlyUserLimit,
			"usedThisMonth":      usedThisMonth,
			"monthlySiteBudget":  cfg.MonthlySiteBudget,
			"siteUsedThisMonth":  siteUsedThisMonth,
			"modelPresetProfile": cfg.ModelPresetProfile,
			"presets":            airelay.Presets(),
			"cooldownSeconds":    cfg.CooldownSeconds,
			"allowPublicSave": cfg.AllowPublicSave,
			"activeJobId":     activeJobID,
			"byok": map[string]bool{
				"enabled":        cfg.AllowBYOK,
				"skipPoints":     cfg.BYOKSkipPoints,
				"skipDailyLimit": cfg.BYOKSkipDailyLimit,
			},
		}),
		Writes: writes,
	}
}

func applyBYOKConfig(base aiConfig, chosen string, byok *aiBYOKInput) (aiConfig, int, string) {
	if !base.AllowBYOK {
		return aiConfig{}, 403, "管理员尚未开启自带 API Key (BYOK) 功能"
	}
	if chosen != engineStructuredLLM && chosen != engineImageAPI {
		return aiConfig{}, 400, "自带 API Key 仅支持纯文本精绘或云端图像引擎"
	}
	if byok == nil {
		return aiConfig{}, 400, "缺少 BYOK 配置参数"
	}
	apiURL := strings.TrimSpace(byok.APIURL)
	apiKey := strings.TrimSpace(byok.APIKey)
	if apiURL == "" || len(apiURL) > 2048 {
		return aiConfig{}, 400, "请填写有效的 BYOK 接口地址"
	}
	if apiKey == "" || len(apiKey) > 4096 || strings.ContainsAny(apiKey, "\r\n") {
		return aiConfig{}, 400, "请填写有效的 BYOK API Key"
	}
	if _, _, err := validateTargetURL(apiURL, false, true); err != nil {
		return aiConfig{}, 400, err.Error()
	}

	execCfg := base
	execCfg.BYOKActive = true
	execCfg.AllowPrivateWorker = false
	if execCfg.BYOKSkipPoints {
		execCfg.PointsCost = 0
	}
	if chosen == engineStructuredLLM {
		execCfg.LLMApiURL = apiURL
		execCfg.LLMApiKey = apiKey
		execCfg.LLMModel = strings.TrimSpace(byok.Model)
		execCfg.LLMAPIFormat = normalizeLLMFormat(byok.APIFormat)
		execCfg.LLMResponseMode = normalizeLLMResponseMode(byok.ResponseMode)
		execCfg.LLMReasoningEffort = normalizeReasoningEffort(byok.ReasoningEffort)
		if rm := strings.ToLower(strings.TrimSpace(byok.RenderMode)); rm == "recipe" || rm == "pixel_grid" {
			execCfg.LLMRenderMode = rm
		}
	} else {
		execCfg.ImageApiURL = apiURL
		execCfg.ImageApiKey = apiKey
		execCfg.ImageModel = strings.TrimSpace(byok.Model)
		execCfg.ImageAPIFormat = normalizeImageFormat(byok.APIFormat)
		execCfg.ImageResponseMode = normalizeImageResponseMode(byok.ResponseMode)
		if im := strings.ToLower(strings.TrimSpace(byok.ImageMode)); im == "direct_uv" || im == "ortho_b2" {
			execCfg.ImageAPIMode = im
		}
	}
	return execCfg, 0, ""
}

func routePostGenerate(ctx context.Context, cfg aiConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后使用 AI 皮肤工坊")
	}
	var body struct {
		Prompt               string         `json:"prompt"`
		AssetKind            string         `json:"assetKind"`
		CapeResolution       string         `json:"capeResolution"`
		CandidateCount       int            `json:"candidateCount"`
		Engine               string         `json:"engine"`
		Model                string         `json:"model"`
		Style                string         `json:"style"`
		BaseRecipe           *SkinRecipe    `json:"baseRecipe"`
		BasePixelSpec        *SkinPixelSpec `json:"basePixelSpec"`
		BaseJobID            string         `json:"baseJobId"`
		ReferenceImageBase64 string         `json:"referenceImageBase64"`
		BYOK                 *aiBYOKInput   `json:"byok"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" || utf8.RuneCountInString(prompt) > maxPromptRunes {
		return errResp(400, fmt.Sprintf("请输入 1–%d 字的角色或披风描述", maxPromptRunes))
	}
	assetKind := assetKindSkin
	capeW, capeH, capeRes := 0, 0, ""
	if strings.EqualFold(strings.TrimSpace(body.AssetKind), assetKindCape) {
		assetKind = assetKindCape
		capeW, capeH, capeRes = parseCapeResolution(body.CapeResolution)
	}
	skinModel := "default"
	if assetKind == assetKindSkin && body.Model == "slim" {
		skinModel = "slim"
	}

	engines, defaultEng := availableEngines(cfg)
	chosen := strings.ToLower(strings.TrimSpace(body.Engine))
	if chosen == "" {
		chosen = defaultEng
	}
	usingBYOK := body.BYOK != nil && body.BYOK.Enabled
	execCfg := cfg
	if usingBYOK {
		var status int
		var errMsg string
		execCfg, status, errMsg = applyBYOKConfig(cfg, chosen, body.BYOK)
		if status != 0 {
			return errResp(status, errMsg)
		}
	} else {
		configured := false
		for _, e := range engines {
			if e.ID == chosen && e.Configured {
				configured = true
				break
			}
		}
		if !configured {
			return errResp(503, "所选 AI 引擎尚未在后台配置或启用，请联系管理员配置 API 或开启演示模式")
		}
	}

	var refImg []byte
	if strings.TrimSpace(body.ReferenceImageBase64) != "" {
		decodedRef, err := decodeAndValidateRefImage(body.ReferenceImageBase64)
		if err != nil {
			return errResp(400, err.Error())
		}
		refImg = decodedRef
	}

	baseRecipe := body.BaseRecipe
	basePixelSpec := ClonePixelSpec(body.BasePixelSpec)
	var baseSkin *image.NRGBA
	baseJobID := strings.TrimSpace(body.BaseJobID)
	if baseJobID != "" {
		if assetKind == assetKindCape {
			return errResp(400, "披风模式暂不支持基于皮肤历史微调")
		}
		baseJob, errMsg, status := manager.getCompletedSkin(baseJobID, req.Principal.ID, req.Principal.Admin)
		if status != 0 {
			return errResp(status, errMsg)
		}
		if baseRecipe == nil && baseJob.Recipe != nil {
			rc := *baseJob.Recipe
			baseRecipe = &rc
		}
		if basePixelSpec == nil && baseJob.PixelSpec != nil {
			basePixelSpec = ClonePixelSpec(baseJob.PixelSpec)
		}
		if rawPNG, err := base64.StdEncoding.DecodeString(baseJob.PNGBase64); err == nil {
			if img, err := skinpng.DecodePNG(rawPNG); err == nil {
				baseSkin = img
				if len(refImg) == 0 && (chosen == engineStructuredLLM || chosen == engineLocalDemo) && baseRecipe == nil && basePixelSpec == nil {
					if frontPNG, err := skinpng.EncodePNG(skinpng.RenderBodyFront(img, 8, baseJob.Model == "slim", true)); err == nil {
						refImg = frontPNG
					}
				}
			}
		}
	} else if (baseRecipe != nil || basePixelSpec != nil) && chosen != engineStructuredLLM && chosen != engineLocalDemo {
		return errResp(400, "仅纯文本引擎、本地演示引擎或基于历史任务编号支持微调")
	}

	candidateCount := body.CandidateCount
	if chosen != engineImageAPI || candidateCount < 1 {
		candidateCount = 1
	} else if candidateCount > 3 {
		candidateCount = 3
	}

	// Pre-check points availability via Host API before claiming quota/lock.
	if execCfg.PointsCost > 0 {
		hc, err := hostclient.FromEnv()
		if err != nil {
			return errResp(503, "宿主服务暂不可用，请稍后重试")
		}
		site, err := hc.Site(ctx)
		if err != nil {
			return errResp(503, "无法读取站点积分状态")
		}
		if !site.PointsEnabled {
			return errResp(409, "站点未启用积分功能，但当前配置了积分消耗，请联系管理员调整")
		}
		summary, err := hc.UserSummary(ctx, req.Principal.ID)
		if err != nil {
			return errResp(503, "无法校验账户积分余额")
		}
		score, err := strconv.ParseInt(strings.TrimSpace(summary.Score), 10, 64)
		if err != nil || score < execCfg.PointsCost {
			return errResp(409, fmt.Sprintf("积分不足：生成需消耗 %d 积分，当前可用 %s 积分", execCfg.PointsCost, summary.Score))
		}
	}

	now := time.Now()
	today := utcDateKey(now)
	month := utcMonthKey(now)
	skipDailyLimit := usingBYOK && execCfg.BYOKSkipDailyLimit
	job, errMsg, status := manager.reserveJob(req.Principal.ID, req.Principal.Admin, chosen, skinModel, prompt, today, month, execCfg.DailyLimit, execCfg.MonthlyUserLimit, execCfg.MonthlySiteBudget, execCfg.CooldownSeconds, skipDailyLimit, usingBYOK, now)
	if status != 0 {
		return errResp(status, errMsg)
	}
	manager.configureJobMeta(job.ID, assetKind, capeRes, capeW, capeH, execCfg.PointsCost, execCfg.ImageAPIMode == "direct_uv")

	jobID := job.ID
	jobStatus := job.Status
	jobEngine := job.Engine
	jobStage := job.Stage

	in := aiGenerateInput{
		AssetKind:      assetKind,
		CapeWidth:      capeW,
		CapeHeight:     capeH,
		CandidateCount: candidateCount,
		Prompt:         prompt,
		Style:          strings.TrimSpace(body.Style),
		Model:          skinModel,
		BaseRecipe:     baseRecipe,
		BasePixelSpec:  basePixelSpec,
		BaseSkin:       baseSkin,
		ReferenceImage: refImg,
	}

	go runGenerationWorker(jobID, execCfg, in)

	return sdk.RuntimeResponse{
		Status: 202,
		Body: mustJSON(map[string]any{
			"jobId":          jobID,
			"status":         jobStatus,
			"engine":         jobEngine,
			"assetKind":      assetKind,
			"capeResolution": capeRes,
			"candidateCount": candidateCount,
			"stage":          jobStage,
			"byok":           usingBYOK,
		}),
	}
}

func runGenerationWorker(jobID string, cfg aiConfig, in aiGenerateInput) {
	started := time.Now()
	targetLabel := "皮肤"
	if in.AssetKind == assetKindCape {
		targetLabel = "披风与鞘翅"
	}
	manager.updateStage(jobID, "running", fmt.Sprintf("正在连接 AI 引擎构思%s…", targetLabel))

	bgCtx, cancel := context.WithTimeout(context.Background(), cfg.Timeout+15*time.Second)
	defer cancel()

	engine := manager.jobEngine(jobID)
	if engine == engineImageAPI && in.CandidateCount > 1 {
		manager.updateStage(jobID, "running", fmt.Sprintf("正在并行生成 %d 版 AI %s草案（选定前不扣费）…", in.CandidateCount, targetLabel))
		drafts, err := generateImageAPICandidates(bgCtx, cfg, in, in.CandidateCount)
		if err != nil {
			manager.failJob(jobID, redactSecret(err.Error(), cfg.LLMApiKey, cfg.ImageApiKey, cfg.WorkerSecret), time.Since(started))
			return
		}
		manager.awaitSelectionJob(jobID, drafts, time.Since(started))
		return
	}

	var out aiGenerateOutput
	var err error
	switch engine {
	case engineStructuredLLM:
		out, err = generateStructuredLLM(bgCtx, cfg, in)
	case engineImageAPI:
		out, err = generateImageAPI(bgCtx, cfg, in)
	case engineAsyncWorker:
		out, err = generateAsyncWorker(bgCtx, cfg, in)
	case engineLocalDemo:
		if in.AssetKind == assetKindCape {
			capeImg, sum := BuildLocalDemoCape(in.Prompt, in.Style, in.CapeWidth, in.CapeHeight)
			out = aiGenerateOutput{Image: capeImg, Summary: sum}
		} else {
			recipe := BuildLocalDemoRecipe(in.Prompt, in.Style, in.Model, in.BaseRecipe)
			out = aiGenerateOutput{
				Image:   RenderRecipe(recipe),
				Recipe:  &recipe,
				Summary: recipe.Summary,
			}
		}
	default:
		err = errors.New("未知 AI 引擎")
	}

	if err != nil {
		manager.failJob(jobID, redactSecret(err.Error(), cfg.LLMApiKey, cfg.ImageApiKey, cfg.WorkerSecret), time.Since(started))
		return
	}

	var cleaned *image.NRGBA
	var frontBytes, backBytes []byte
	if in.AssetKind == assetKindCape {
		manager.updateStage(jobID, "running", "正在清洗并生成披风与鞘翅双 UV 贴图…")
		cleaned, err = SanitizeAndValidateCape(out.Image, in.CapeWidth, in.CapeHeight)
		if err != nil {
			manager.failJob(jobID, redactSecret(err.Error(), cfg.LLMApiKey, cfg.ImageApiKey, cfg.WorkerSecret), time.Since(started))
			return
		}
		frontBytes, _ = skinpng.EncodePNG(RenderCapeFrontPreview(cleaned, 120))
		backBytes, _ = skinpng.EncodePNG(RenderCapeElytraPreview(cleaned, 5))
	} else {
		manager.updateStage(jobID, "running", "正在进行 Minecraft 64×64 UV 规范清洗与质检…")
		cleaned, err = SanitizeAndValidateSkin(out.Image, in.Model == "slim")
		if err != nil {
			manager.failJob(jobID, redactSecret(err.Error(), cfg.LLMApiKey, cfg.ImageApiKey, cfg.WorkerSecret), time.Since(started))
			return
		}
		frontBytes, _ = skinpng.EncodePNG(skinpng.RenderBodyFront(cleaned, 6, in.Model == "slim", true))
		backBytes, _ = skinpng.EncodePNG(skinpng.RenderBodyBack(cleaned, 6, in.Model == "slim", true))
	}

	assetBytes, err := skinpng.EncodePNG(cleaned)
	if err != nil {
		manager.failJob(jobID, "无法编码 PNG 材质（未扣费）", time.Since(started))
		return
	}

	var pointsSpent int64
	var balance string
	if cfg.PointsCost > 0 && !manager.isDryRunJob(jobID) {
		manager.updateStage(jobID, "running", "校验通过，正在结算积分…")
		hc, hcErr := hostclient.FromEnv()
		if hcErr != nil {
			manager.failJob(jobID, "连接宿主积分结算失败，本次生成未扣费", time.Since(started))
			return
		}
		uid := manager.jobUserID(jobID)
		spendRes, spendErr := hc.SpendPoints(bgCtx, uid, cfg.PointsCost, "aiskin-"+jobID)
		if spendErr != nil {
			var apiErr *hostclient.APIError
			if errors.As(spendErr, &apiErr) {
				manager.failJob(jobID, apiErr.Message, time.Since(started))
			} else {
				manager.failJob(jobID, "积分结算失败，无法释放生成结果", time.Since(started))
			}
			return
		}
		pointsSpent = cfg.PointsCost
		balance = spendRes.Balance
	}

	manager.succeedJob(jobID, aiJobSuccess{
		Summary:     out.Summary,
		Recipe:      out.Recipe,
		PixelSpec:   out.PixelSpec,
		PNGBase64:   base64.StdEncoding.EncodeToString(assetBytes),
		FrontBase64: base64.StdEncoding.EncodeToString(frontBytes),
		BackBase64:  base64.StdEncoding.EncodeToString(backBytes),
		PointsSpent: pointsSpent,
		Balance:     balance,
	}, time.Since(started))
}

func routePostSelectJob(ctx context.Context, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后选择草案")
	}
	var body struct {
		JobID string `json:"jobId"`
		Index int    `json:"index"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	jobID := strings.TrimSpace(body.JobID)
	if jobID == "" {
		return errResp(400, "缺少任务 id")
	}

	jobCopy, rawPNG, status, msg := manager.beginSelectCandidate(jobID, req.Principal.ID, req.Principal.Admin, body.Index)
	if status != 0 {
		return errResp(status, msg)
	}

	started := time.Now()
	decoded, err := decodeSupportedImage(rawPNG)
	if err != nil {
		manager.abortSelectCandidate(jobID)
		return errResp(422, "无法解码所选草案图像（未扣费）")
	}
	nrgba := skinpng.ToNRGBA(decoded)

	var cleaned *image.NRGBA
	var frontBytes, backBytes []byte
	var summary string
	if jobCopy.AssetKind == assetKindCape {
		cleaned, err = SanitizeAndValidateCape(nrgba, jobCopy.CapeWidth, jobCopy.CapeHeight)
		if err == nil {
			frontBytes, _ = skinpng.EncodePNG(RenderCapeFrontPreview(cleaned, 120))
			backBytes, _ = skinpng.EncodePNG(RenderCapeElytraPreview(cleaned, 5))
			summary = fmt.Sprintf("选定草案 #%d（披风与鞘翅 %s）", body.Index+1, jobCopy.CapeResolution)
		}
	} else {
		target := nrgba
		if !jobCopy.ImageDirectUV && LooksLikeOrthoTurnaround(nrgba) {
			projected, projErr := ProjectOrthoTurnaroundToSkin(nrgba, jobCopy.Model == "slim", 36)
			if projErr != nil {
				manager.abortSelectCandidate(jobID)
				return errResp(422, projErr.Error())
			}
			target = projected
		}
		cleaned, err = SanitizeAndValidateSkin(target, jobCopy.Model == "slim")
		if err == nil {
			frontBytes, _ = skinpng.EncodePNG(skinpng.RenderBodyFront(cleaned, 6, jobCopy.Model == "slim", true))
			backBytes, _ = skinpng.EncodePNG(skinpng.RenderBodyBack(cleaned, 6, jobCopy.Model == "slim", true))
			summary = fmt.Sprintf("选定草案 #%d（%s）", body.Index+1, truncateRunes(jobCopy.Prompt, 26))
		}
	}
	if err != nil || cleaned == nil {
		manager.abortSelectCandidate(jobID)
		errMsg := "草案投影校验未通过（未扣费）"
		if err != nil {
			errMsg = err.Error()
		}
		return errResp(422, errMsg)
	}

	assetBytes, err := skinpng.EncodePNG(cleaned)
	if err != nil {
		manager.abortSelectCandidate(jobID)
		return errResp(500, "无法编码最终材质 PNG（未扣费）")
	}

	var pointsSpent int64
	var balance string
	if jobCopy.ExpectedPointsCost > 0 && !jobCopy.DryRun {
		hc, hcErr := hostclient.FromEnv()
		if hcErr != nil {
			manager.abortSelectCandidate(jobID)
			return errResp(503, "连接宿主积分结算失败，本次选定未扣费")
		}
		spendRes, spendErr := hc.SpendPoints(ctx, jobCopy.UserID, jobCopy.ExpectedPointsCost, "aiskin-"+jobID)
		if spendErr != nil {
			manager.abortSelectCandidate(jobID)
			var apiErr *hostclient.APIError
			if errors.As(spendErr, &apiErr) {
				return errResp(apiErr.Status, apiErr.Message)
			}
			return errResp(503, "积分结算失败，无法释放生成结果")
		}
		pointsSpent = jobCopy.ExpectedPointsCost
		balance = spendRes.Balance
	}

	snapshot, writes := manager.completeSelectedJob(jobID, aiJobSuccess{
		Summary:     summary,
		PNGBase64:   base64.StdEncoding.EncodeToString(assetBytes),
		FrontBase64: base64.StdEncoding.EncodeToString(frontBytes),
		BackBase64:  base64.StdEncoding.EncodeToString(backBytes),
		PointsSpent: pointsSpent,
		Balance:     balance,
	}, time.Since(started))

	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(snapshot),
		Writes: writes,
	}
}

func routeGetJob(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	q, _ := url.ParseQuery(req.Query)
	jobID := strings.TrimSpace(q.Get("id"))
	if jobID == "" {
		return errResp(400, "缺少任务 id")
	}
	snapshot, writes, status, msg := manager.getJobForUser(jobID, req.Principal.ID, req.Principal.Admin)
	if status != 0 {
		return errResp(status, msg)
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(snapshot),
		Writes: writes,
	}
}

func routeGetHistory(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后查看历史生成记录")
	}
	items, writes := manager.listHistory(req.Principal.ID, time.Now().UTC())
	views := make([]aiHistoryView, 0, len(items))
	for _, item := range items {
		v := aiHistoryView{
			JobID:          item.ID,
			Engine:         item.Engine,
			AssetKind:      item.AssetKind,
			CapeResolution: item.CapeResolution,
			Model:          item.Model,
			Prompt:         item.Prompt,
			Summary:        item.Summary,
			Recipe:         item.Recipe,
			PixelSpec:      item.PixelSpec,
			PNGBase64:      item.PNGBase64,
			CreatedAt:      item.CreatedAt.UTC().Format(time.RFC3339),
			ExpiresAt:      item.ExpiresAt.UTC().Format(time.RFC3339),
		}
		if rawPNG, err := base64.StdEncoding.DecodeString(item.PNGBase64); err == nil {
			if img, err := skinpng.DecodePNG(rawPNG); err == nil {
				if item.AssetKind == assetKindCape {
					if fb, err := skinpng.EncodePNG(RenderCapeFrontPreview(img, 100)); err == nil {
						v.FrontPreviewBase64 = base64.StdEncoding.EncodeToString(fb)
					}
					if bb, err := skinpng.EncodePNG(RenderCapeElytraPreview(img, 4)); err == nil {
						v.BackPreviewBase64 = base64.StdEncoding.EncodeToString(bb)
					}
				} else {
					slim := item.Model == "slim"
					if fb, err := skinpng.EncodePNG(skinpng.RenderBodyFront(img, 5, slim, true)); err == nil {
						v.FrontPreviewBase64 = base64.StdEncoding.EncodeToString(fb)
					}
					if bb, err := skinpng.EncodePNG(skinpng.RenderBodyBack(img, 5, slim, true)); err == nil {
						v.BackPreviewBase64 = base64.StdEncoding.EncodeToString(bb)
					}
				}
			}
		}
		views = append(views, v)
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(map[string]any{"items": views}),
		Writes: writes,
	}
}

func routePostHistoryDelete(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后操作")
	}
	var body struct {
		JobID string `json:"jobId"`
		ID    string `json:"id"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	jobID := strings.TrimSpace(body.JobID)
	if jobID == "" {
		jobID = strings.TrimSpace(body.ID)
	}
	if jobID == "" {
		return errResp(400, "缺少记录 id")
	}
	writes, status, msg := manager.deleteHistoryItem(jobID, req.Principal.ID, req.Principal.Admin)
	if status != 0 {
		return errResp(status, msg)
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(map[string]any{"deleted": true, "jobId": jobID}),
		Writes: writes,
	}
}

func routePostSave(ctx context.Context, cfg aiConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	var body struct {
		JobID       string `json:"jobId"`
		Name        string `json:"name"`
		Model       string `json:"model"`
		IsPublic    bool   `json:"isPublic"`
		CharacterID int64  `json:"characterId"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > 255 {
		return errResp(400, "请填写有效的皮肤名称")
	}
	job, errMsg, status := manager.getCompletedSkin(body.JobID, req.Principal.ID, req.Principal.Admin)
	if status != 0 {
		return errResp(status, errMsg)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(job.PNGBase64)
	if err != nil {
		return errResp(500, "任务图像缓存损坏")
	}
	kind := "skin"
	model := job.Model
	if job.AssetKind == assetKindCape {
		kind = "cape"
		model = "default"
	} else {
		if body.Model == "slim" {
			model = "slim"
		} else if body.Model == "default" {
			model = "default"
		}
	}
	isPublic := body.IsPublic && cfg.AllowPublicSave

	hc, err := hostclient.FromEnv()
	if err != nil {
		return errResp(503, "宿主服务未连接")
	}
	rec, err := hc.UploadTexture(ctx, req.Principal.ID, hostclient.UploadTextureRequest{
		Name:        name,
		Description: job.Summary,
		Kind:        kind,
		Model:       model,
		IsPublic:    isPublic,
		PNGBytes:    pngBytes,
	})
	if err != nil {
		var apiErr *hostclient.APIError
		if errors.As(err, &apiErr) {
			return errResp(apiErr.Status, apiErr.Message)
		}
		return errResp(503, "保存 AI 材质失败")
	}

	bound := false
	pendingReview := rec.ReviewState != "" && rec.ReviewState != "approved"
	if body.CharacterID > 0 && !pendingReview {
		bindModel := model
		if kind == "cape" {
			bindModel = ""
		}
		if err := hc.BindCharacterTexture(ctx, req.Principal.ID, body.CharacterID, kind, rec.ID, bindModel); err == nil {
			bound = true
		}
	}

	writes := manager.recordSaved()
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"record":        rec,
			"bound":         bound,
			"pendingReview": pendingReview,
		}),
		Writes: writes,
	}
}

func routeAdminStatus(cfg aiConfig) sdk.RuntimeResponse {
	engines, defaultEng := availableEngines(cfg)
	now := time.Now()
	stats, logs, activeCount, todayTotal := manager.adminSnapshot(utcDateKey(now))
	siteUsedThisMonth := manager.siteMonthlyCount(utcMonthKey(now))
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"engines":            engines,
			"defaultEngine":      defaultEng,
			"pointsCost":         cfg.PointsCost,
			"dailyLimit":         cfg.DailyLimit,
			"monthlyUserLimit":   cfg.MonthlyUserLimit,
			"monthlySiteBudget":  cfg.MonthlySiteBudget,
			"siteUsedThisMonth":  siteUsedThisMonth,
			"modelPresetProfile": cfg.ModelPresetProfile,
			"presets":            airelay.Presets(),
			"activeJobs":         activeCount,
			"todayTotal":         todayTotal,
			"stats":              stats,
			"logs":               logs,
			"byok": map[string]bool{
				"enabled":        cfg.AllowBYOK,
				"skipPoints":     cfg.BYOKSkipPoints,
				"skipDailyLimit": cfg.BYOKSkipDailyLimit,
			},
		}),
	}
}

func routePostBYOKTest(ctx context.Context, cfg aiConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后测试自带 API Key")
	}
	if !cfg.AllowBYOK {
		return errResp(403, "管理员尚未开启自带 API Key (BYOK) 功能")
	}
	var body struct {
		Engine       string       `json:"engine"`
		Prompt       string       `json:"prompt"`
		Model        string       `json:"model"`
		APIURL       string       `json:"apiUrl"`
		APIKey       string       `json:"apiKey"`
		APIFormat    string       `json:"apiFormat"`
		ResponseMode    string       `json:"responseMode"`
		ReasoningEffort string       `json:"reasoningEffort"`
		RenderMode      string       `json:"renderMode"`
		ImageMode       string       `json:"imageMode"`
		BYOK            *aiBYOKInput `json:"byok"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	byokCfg := aiBYOKInput{
		Enabled:         true,
		APIURL:          body.APIURL,
		APIKey:          body.APIKey,
		Model:           body.Model,
		APIFormat:       body.APIFormat,
		ResponseMode:    body.ResponseMode,
		ReasoningEffort: body.ReasoningEffort,
		RenderMode:      body.RenderMode,
		ImageMode:       body.ImageMode,
	}
	if body.BYOK != nil {
		byokCfg = *body.BYOK
		byokCfg.Enabled = true
	}
	target := strings.ToLower(strings.TrimSpace(body.Engine))
	if target == "" {
		target = engineStructuredLLM
	}
	execCfg, status, errMsg := applyBYOKConfig(cfg, target, &byokCfg)
	if status != 0 {
		return errResp(status, errMsg)
	}
	if cdErr, cdStatus := manager.reserveBYOKTest(req.Principal.ID, req.Principal.Admin, min(cfg.CooldownSeconds, 10), time.Now()); cdStatus != 0 {
		return errResp(cdStatus, cdErr)
	}

	started := time.Now()
	probeCtx, cancel := context.WithTimeout(ctx, min(execCfg.Timeout, 45*time.Second))
	defer cancel()

	if target == engineStructuredLLM {
		if err := probeLLMConnection(probeCtx, execCfg); err != nil {
			return sdk.RuntimeResponse{
				Status: 200,
				Body: mustJSON(map[string]any{
					"ok":         false,
					"engine":     target,
					"durationMs": time.Since(started).Milliseconds(),
					"error":      redactSecret(err.Error(), execCfg.LLMApiKey),
				}),
			}
		}
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":         true,
				"engine":     target,
				"durationMs": time.Since(started).Milliseconds(),
				"summary":    "文本模型接口连通，JSON 响应解析正常",
			}),
		}
	}

	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" {
		prompt = "蓝发少年穿着白色科技卫衣"
	}
	out, err := generateImageAPI(probeCtx, execCfg, aiGenerateInput{Prompt: prompt, Model: "default"})
	if err != nil {
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":         false,
				"engine":     target,
				"durationMs": time.Since(started).Milliseconds(),
				"error":      redactSecret(err.Error(), execCfg.ImageApiKey),
			}),
		}
	}
	cleaned, err := SanitizeAndValidateSkin(out.Image, false)
	if err != nil {
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":         false,
				"engine":     target,
				"durationMs": time.Since(started).Milliseconds(),
				"error":      redactSecret(err.Error(), execCfg.LLMApiKey, execCfg.ImageApiKey, cfg.LLMApiKey, cfg.ImageApiKey, cfg.WorkerSecret),
			}),
		}
	}
	frontBytes, _ := skinpng.EncodePNG(skinpng.RenderBodyFront(cleaned, 6, false, true))
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"ok":                 true,
			"engine":             target,
			"durationMs":         time.Since(started).Milliseconds(),
			"summary":            "图像接口连通，返回图像解码与 UV 校验正常",
			"frontPreviewBase64": base64.StdEncoding.EncodeToString(frontBytes),
		}),
	}
}

func routePostModels(ctx context.Context, cfg aiConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录后拉取模型列表")
	}
	if !cfg.AllowBYOK {
		return errResp(403, "管理员尚未开启自带 API Key (BYOK) 功能")
	}
	var body struct {
		Engine    string       `json:"engine"`
		APIURL    string       `json:"apiUrl"`
		APIKey    string       `json:"apiKey"`
		APIFormat string       `json:"apiFormat"`
		BYOK      *aiBYOKInput `json:"byok"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	byokCfg := aiBYOKInput{
		Enabled:   true,
		APIURL:    body.APIURL,
		APIKey:    body.APIKey,
		APIFormat: body.APIFormat,
	}
	if body.BYOK != nil {
		byokCfg = *body.BYOK
		byokCfg.Enabled = true
	}
	target := strings.ToLower(strings.TrimSpace(body.Engine))
	if target == "" {
		target = engineStructuredLLM
	}
	execCfg, status, errMsg := applyBYOKConfig(cfg, target, &byokCfg)
	if status != 0 {
		return errResp(status, errMsg)
	}
	if cdErr, cdStatus := manager.reserveBYOKTest(req.Principal.ID, req.Principal.Admin, min(cfg.CooldownSeconds, 5), time.Now()); cdStatus != 0 {
		return errResp(cdStatus, cdErr)
	}

	isImageTarget := target == engineImageAPI
	rawURL, apiKey, apiFmt := execCfg.LLMApiURL, execCfg.LLMApiKey, execCfg.LLMAPIFormat
	if isImageTarget {
		rawURL, apiKey, apiFmt = execCfg.ImageApiURL, execCfg.ImageApiKey, execCfg.ImageAPIFormat
	}
	models, err := fetchUpstreamModels(ctx, rawURL, apiKey, apiFmt, isImageTarget, false, true, execCfg.Timeout)
	if err != nil {
		return errResp(400, redactSecret(err.Error(), apiKey))
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"models": models,
		}),
	}
}

func routeAdminModels(ctx context.Context, cfg aiConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	var body struct {
		Target    string `json:"target"` // "llm" or "image"
		APIURL    string `json:"apiUrl"`
		APIKey    string `json:"apiKey"`
		APIFormat string `json:"apiFormat"`
	}
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return errResp(400, "请求参数无效")
		}
	}
	target := strings.ToLower(strings.TrimSpace(body.Target))
	isImageTarget := target == "image" || target == engineImageAPI

	var rawURL, apiKey, apiFmt string
	if isImageTarget {
		rawURL = cfg.ImageApiURL
		apiKey = cfg.ImageApiKey
		apiFmt = cfg.ImageAPIFormat
	} else {
		rawURL = cfg.LLMApiURL
		apiKey = cfg.LLMApiKey
		apiFmt = cfg.LLMAPIFormat
	}
	if v := strings.TrimSpace(body.APIURL); v != "" {
		rawURL = v
	}
	if v := strings.TrimSpace(body.APIKey); v != "" {
		apiKey = v
	}
	if v := strings.TrimSpace(body.APIFormat); v != "" {
		apiFmt = v
	}
	models, err := fetchUpstreamModels(ctx, rawURL, apiKey, apiFmt, isImageTarget, cfg.AllowPrivateWorker, false, cfg.Timeout)
	if err != nil {
		return errResp(400, redactSecret(err.Error(), apiKey, cfg.LLMApiKey, cfg.ImageApiKey))
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"target": target,
			"models": models,
		}),
	}
}

func routeAdminTest(ctx context.Context, cfg aiConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	var body struct {
		Engine               string `json:"engine"`
		Prompt               string `json:"prompt"`
		Model                string `json:"model"`
		Async                bool   `json:"async"`
		ReferenceImageBase64 string `json:"referenceImageBase64"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" {
		prompt = "蓝发少年穿着白色科技卫衣"
	}
	model := "default"
	if body.Model == "slim" {
		model = "slim"
	}
	engines, defaultEng := availableEngines(cfg)
	target := strings.ToLower(strings.TrimSpace(body.Engine))
	if target == "" {
		target = defaultEng
	}
	configured := false
	for _, e := range engines {
		if e.ID == target && e.Configured {
			configured = true
			break
		}
	}
	if !configured {
		return errResp(400, "指定引擎尚未配置或未启用")
	}

	var refImg []byte
	if strings.TrimSpace(body.ReferenceImageBase64) != "" {
		decodedRef, err := decodeAndValidateRefImage(body.ReferenceImageBase64)
		if err != nil {
			return errResp(400, err.Error())
		}
		refImg = decodedRef
	}

	in := aiGenerateInput{Prompt: prompt, Model: model, ReferenceImage: refImg}
	if body.Async {
		job := manager.reserveDryRunJob(req.Principal.ID, target, model, prompt, time.Now())
		jobID := job.ID
		jobStatus := job.Status
		jobEngine := job.Engine
		jobStage := job.Stage
		go runGenerationWorker(jobID, cfg, in)
		return sdk.RuntimeResponse{
			Status: 202,
			Body: mustJSON(map[string]any{
				"jobId":  jobID,
				"status": jobStatus,
				"engine": jobEngine,
				"stage":  jobStage,
				"dryRun": true,
			}),
		}
	}

	started := time.Now()
	testCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	var out aiGenerateOutput
	var err error
	switch target {
	case engineStructuredLLM:
		out, err = generateStructuredLLM(testCtx, cfg, in)
	case engineImageAPI:
		out, err = generateImageAPI(testCtx, cfg, in)
	case engineAsyncWorker:
		out, err = generateAsyncWorker(testCtx, cfg, in)
	case engineLocalDemo:
		recipe := BuildLocalDemoRecipe(prompt, "", model, nil)
		out = aiGenerateOutput{Image: RenderRecipe(recipe), Recipe: &recipe, Summary: recipe.Summary}
	}
	if err != nil {
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":         false,
				"engine":     target,
				"durationMs": time.Since(started).Milliseconds(),
				"error":      redactSecret(err.Error(), cfg.LLMApiKey, cfg.ImageApiKey, cfg.WorkerSecret),
			}),
		}
	}
	cleaned, err := SanitizeAndValidateSkin(out.Image, model == "slim")
	if err != nil {
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":         false,
				"engine":     target,
				"durationMs": time.Since(started).Milliseconds(),
				"error":      redactSecret(err.Error(), cfg.LLMApiKey, cfg.ImageApiKey, cfg.WorkerSecret),
			}),
		}
	}
	frontBytes, _ := skinpng.EncodePNG(skinpng.RenderBodyFront(cleaned, 6, model == "slim", true))
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"ok":                 true,
			"engine":             target,
			"durationMs":         time.Since(started).Milliseconds(),
			"summary":            out.Summary,
			"frontPreviewBase64": base64.StdEncoding.EncodeToString(frontBytes),
		}),
	}
}

func routeAdminClearLogs() sdk.RuntimeResponse {
	writes := manager.clearLogs()
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(map[string]bool{"cleared": true}),
		Writes: writes,
	}
}

type aiJobSuccess struct {
	Summary     string
	Recipe      *SkinRecipe
	PixelSpec   *SkinPixelSpec
	PNGBase64   string
	FrontBase64 string
	BackBase64  string
	PointsSpent int64
	Balance     string
}

func (m *jobManager) hydrateLocked(data map[string]json.RawMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hydrated || len(data) == 0 {
		return
	}
	m.hydrated = true

	if raw, ok := data["stats"]; ok && len(raw) > 0 {
		var s aiStats
		if json.Unmarshal(raw, &s) == nil {
			m.stats.TotalGenerated = max(m.stats.TotalGenerated, s.TotalGenerated)
			m.stats.TotalFailed = max(m.stats.TotalFailed, s.TotalFailed)
			m.stats.TotalSaved = max(m.stats.TotalSaved, s.TotalSaved)
		}
	}
	if len(m.logs) == 0 {
		if raw, ok := data["audit_log"]; ok && len(raw) > 0 {
			var entries []aiAuditEntry
			if json.Unmarshal(raw, &entries) == nil {
				if len(entries) > maxAuditLogs {
					entries = entries[:maxAuditLogs]
				}
				m.logs = entries
			}
		}
	}
	now := time.Now().UTC()
	dailyCutoff := utcDateKey(now.AddDate(0, 0, -2))
	mergeUsageMap := func(dst map[string]map[int64]int, raw json.RawMessage, cutoff string) {
		var parsed map[string]map[string]int
		if json.Unmarshal(raw, &parsed) != nil {
			return
		}
		for period, perUser := range parsed {
			if period < cutoff {
				continue
			}
			if dst[period] == nil {
				dst[period] = map[int64]int{}
			}
			for uidStr, cnt := range perUser {
				if uid, err := strconv.ParseInt(uidStr, 10, 64); err == nil && cnt > dst[period][uid] {
					dst[period][uid] = cnt
				}
			}
		}
	}

	if raw, ok := data[dailyUsageLegacyKey]; ok && isNonNullJSON(raw) {
		m.legacyDailyPresent = true
		mergeUsageMap(m.dailyUsage, raw, dailyCutoff)
	}
	for idx := range usageShardCount {
		if raw, ok := data[dailyUsageShardKey(idx)]; ok && isNonNullJSON(raw) {
			m.persistedDailyShards[idx] = true
			mergeUsageMap(m.dailyUsage, raw, dailyCutoff)
		}
	}

	monthCutoff := prevMonthCutoff(now)
	if raw, ok := data[monthlyUsageLegacyKey]; ok && isNonNullJSON(raw) {
		m.legacyMonthlyPresent = true
		mergeUsageMap(m.monthlyUsage, raw, monthCutoff)
	}
	for idx := range usageShardCount {
		if raw, ok := data[monthlyUsageShardKey(idx)]; ok && isNonNullJSON(raw) {
			m.persistedMonthlyShards[idx] = true
			mergeUsageMap(m.monthlyUsage, raw, monthCutoff)
		}
	}

	for k, raw := range data {
		if !strings.HasPrefix(k, histItemPrefix) || len(raw) == 0 {
			continue
		}
		var item aiHistoryItem
		if json.Unmarshal(raw, &item) != nil || item.ID == "" || item.UserID < 1 || item.PNGBase64 == "" {
			continue
		}
		if !now.Before(item.ExpiresAt) {
			m.dirtyHistItems[item.ID] = false
			continue
		}
		if m.historyItems[item.ID] == nil {
			copyItem := item
			m.historyItems[item.ID] = &copyItem
		}
	}
	for k, raw := range data {
		if !strings.HasPrefix(k, histIdxPrefix) || len(raw) == 0 {
			continue
		}
		uid, err := strconv.ParseInt(strings.TrimPrefix(k, histIdxPrefix), 10, 64)
		if err != nil || uid < 1 {
			continue
		}
		var ids []string
		if json.Unmarshal(raw, &ids) != nil {
			continue
		}
		existing := append([]string{}, m.historyIndex[uid]...)
		seen := map[string]bool{}
		var merged []string
		for _, id := range append(existing, ids...) {
			if id == "" || seen[id] {
				continue
			}
			item := m.historyItems[id]
			if item == nil || item.UserID != uid || !now.Before(item.ExpiresAt) {
				m.dirtyHistUsers[uid] = true
				continue
			}
			seen[id] = true
			merged = append(merged, id)
		}
		if len(merged) > maxHistoryPerUser {
			merged = merged[:maxHistoryPerUser]
			m.dirtyHistUsers[uid] = true
		}
		m.historyIndex[uid] = merged
	}
}

func (m *jobManager) userDailyCount(day string, uid int64) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if per := m.dailyUsage[day]; per != nil {
		return per[uid]
	}
	return 0
}

func (m *jobManager) userMonthlyCount(month string, uid int64) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if per := m.monthlyUsage[month]; per != nil {
		return per[uid]
	}
	return 0
}

func (m *jobManager) siteMonthlyCount(month string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	total := 0
	for _, cnt := range m.monthlyUsage[month] {
		total += cnt
	}
	return total
}

func (m *jobManager) userActiveJob(uid int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if jid := m.activeByUser[uid]; jid != "" {
		if j := m.jobs[jid]; j != nil && (j.Status == "queued" || j.Status == "running") {
			return jid
		}
		delete(m.activeByUser, uid)
	}
	return ""
}

func (m *jobManager) reserveBYOKTest(uid int64, isAdmin bool, cooldownSec int, now time.Time) (string, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !isAdmin && cooldownSec > 0 {
		if last, ok := m.lastBYOKTest[uid]; ok {
			rem := time.Duration(cooldownSec)*time.Second - now.Sub(last)
			if rem > 0 {
				return fmt.Sprintf("测试过于频繁，请在 %d 秒后再试", int(rem.Seconds())+1), 429
			}
		}
	}
	m.lastBYOKTest[uid] = now
	return "", 0
}

func (m *jobManager) reserveJob(uid int64, isAdmin bool, engine, model, prompt, today, month string, dailyLimit, monthlyUserLimit, monthlySiteBudget, cooldownSec int, skipDailyLimit, byokUsed bool, now time.Time) (*aiJob, string, int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneLocked(now)

	if prevID := m.activeByUser[uid]; prevID != "" {
		if prev := m.jobs[prevID]; prev != nil && (prev.Status == "queued" || prev.Status == "running") {
			return nil, "你已有一个正在进行的 AI 皮肤任务，请等待完成后再提交", 409
		}
		delete(m.activeByUser, uid)
	}

	if !isAdmin && cooldownSec > 0 {
		if last, ok := m.lastSubmit[uid]; ok {
			rem := time.Duration(cooldownSec)*time.Second - now.Sub(last)
			if rem > 0 {
				sec := int(rem.Seconds()) + 1
				return nil, fmt.Sprintf("请求过于频繁，请在 %d 秒后再试", sec), 429
			}
		}
	}

	if !skipDailyLimit && monthlySiteBudget > 0 {
		siteTotal := 0
		for _, cnt := range m.monthlyUsage[month] {
			siteTotal += cnt
		}
		if siteTotal >= monthlySiteBudget {
			return nil, fmt.Sprintf("本月站点 AI 生成预算上限（%d 次）已用尽，请联系管理员调整", monthlySiteBudget), 429
		}
	}

	if !isAdmin && !skipDailyLimit {
		if dailyLimit == 0 {
			return nil, "管理员已暂关闭普通用户的 AI 生成限额", 403
		}
		if m.dailyUsage[today] != nil && m.dailyUsage[today][uid] >= dailyLimit {
			return nil, fmt.Sprintf("今日 AI 生成次数已达上限（%d 次），请明天再试", dailyLimit), 429
		}
		if monthlyUserLimit > 0 && m.monthlyUsage[month] != nil && m.monthlyUsage[month][uid] >= monthlyUserLimit {
			return nil, fmt.Sprintf("本月 AI 生成次数已达上限（%d 次），请下月再试", monthlyUserLimit), 429
		}
	}

	jobID := randomJobID()
	job := &aiJob{
		ID:        jobID,
		UserID:    uid,
		Engine:    engine,
		Model:     model,
		Prompt:    prompt,
		Status:    "queued",
		Stage:     "任务已入队…",
		DateKey:   today,
		MonthKey:  month,
		CreatedAt: now,
		UpdatedAt: now,
		BYOKUsed:  byokUsed,
		Counted:   !skipDailyLimit,
	}
	m.jobs[jobID] = job
	m.activeByUser[uid] = jobID
	m.lastSubmit[uid] = now
	if !skipDailyLimit {
		if m.dailyUsage[today] == nil {
			m.dailyUsage[today] = map[int64]int{}
		}
		m.dailyUsage[today][uid]++
		if m.monthlyUsage[month] == nil {
			m.monthlyUsage[month] = map[int64]int{}
		}
		m.monthlyUsage[month][uid]++
	}
	return job, "", 0
}

func (m *jobManager) reserveDryRunJob(uid int64, engine, model, prompt string, now time.Time) *aiJob {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneLocked(now)
	jobID := randomJobID()
	job := &aiJob{
		ID:        jobID,
		UserID:    uid,
		Engine:    engine,
		Model:     model,
		Prompt:    prompt,
		Status:    "queued",
		Stage:     "管理员测试任务已入队…",
		DateKey:   utcDateKey(now),
		CreatedAt: now,
		UpdatedAt: now,
		DryRun:    true,
	}
	m.jobs[jobID] = job
	return job
}

func (m *jobManager) isDryRunJob(jobID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[jobID]
	return j != nil && j.DryRun
}

func (m *jobManager) updateStage(jobID, status, stage string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[jobID]; j != nil {
		j.Status = status
		j.Stage = stage
		j.UpdatedAt = time.Now()
	}
}

func (m *jobManager) jobEngine(jobID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[jobID]; j != nil {
		return j.Engine
	}
	return ""
}

func (m *jobManager) jobUserID(jobID string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[jobID]; j != nil {
		return j.UserID
	}
	return 0
}

func (m *jobManager) failJob(jobID, errMsg string, dur time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[jobID]
	if j == nil {
		return
	}
	now := time.Now()
	j.Status = "failed"
	j.Stage = "生成未完成"
	j.Error = errMsg
	j.PNGBase64 = ""
	j.FrontPreviewBase64 = ""
	j.BackPreviewBase64 = ""
	j.DurationMs = dur.Milliseconds()
	j.UpdatedAt = now
	j.NeedsFlush = true

	if !j.DryRun {
		if m.activeByUser[j.UserID] == jobID {
			delete(m.activeByUser, j.UserID)
		}
		// Release daily & monthly quota reservations since generation failed without producing a skin.
		if j.Counted {
			if m.dailyUsage[j.DateKey] != nil && m.dailyUsage[j.DateKey][j.UserID] > 0 {
				m.dailyUsage[j.DateKey][j.UserID]--
			}
			if j.MonthKey != "" && m.monthlyUsage[j.MonthKey] != nil && m.monthlyUsage[j.MonthKey][j.UserID] > 0 {
				m.monthlyUsage[j.MonthKey][j.UserID]--
			}
			j.Counted = false
		}
		m.stats.TotalFailed++
		m.dirty = true
	}
	engLabel := j.Engine
	if j.BYOKUsed {
		engLabel += " (byok)"
	}
	m.appendLogLocked(aiAuditEntry{
		Time:       now.UTC().Format(time.RFC3339),
		UserID:     j.UserID,
		Engine:     engLabel,
		Status:     "failed",
		DurationMs: j.DurationMs,
		Detail:     truncateRunes(errMsg, 240),
	})
}

func (m *jobManager) succeedJob(jobID string, res aiJobSuccess, dur time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[jobID]
	if j == nil {
		return
	}
	now := time.Now()
	j.Status = "succeeded"
	j.Stage = "皮肤生成与 UV 校验完成"
	j.Summary = res.Summary
	j.Recipe = res.Recipe
	j.PixelSpec = ClonePixelSpec(res.PixelSpec)
	j.PNGBase64 = res.PNGBase64
	j.FrontPreviewBase64 = res.FrontBase64
	j.BackPreviewBase64 = res.BackBase64
	j.PointsSpent = res.PointsSpent
	j.Balance = res.Balance
	j.Error = ""
	j.DurationMs = dur.Milliseconds()
	j.UpdatedAt = now
	j.NeedsFlush = true

	if !j.DryRun {
		if m.activeByUser[j.UserID] == jobID {
			delete(m.activeByUser, j.UserID)
		}
		m.recordHistoryLocked(j, now.UTC())
		m.stats.TotalGenerated++
		m.dirty = true
	}
	engLabel := j.Engine
	if j.BYOKUsed {
		engLabel += " (byok)"
	}
	m.appendLogLocked(aiAuditEntry{
		Time:       now.UTC().Format(time.RFC3339),
		UserID:     j.UserID,
		Engine:     engLabel,
		Status:     "succeeded",
		DurationMs: j.DurationMs,
		Detail:     truncateRunes(res.Summary, 80),
	})
}

func (m *jobManager) configureJobMeta(jobID, assetKind, capeRes string, capeW, capeH int, expectedPointsCost int64, imageDirectUV bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[jobID]; j != nil {
		j.AssetKind = assetKind
		j.CapeResolution = capeRes
		j.CapeWidth = capeW
		j.CapeHeight = capeH
		j.ExpectedPointsCost = expectedPointsCost
		j.ImageDirectUV = imageDirectUV
	}
}

func (m *jobManager) awaitSelectionJob(jobID string, drafts []aiCandidateDraft, dur time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[jobID]
	if j == nil {
		return
	}
	now := time.Now()
	j.Status = "awaiting_selection"
	j.Stage = fmt.Sprintf("已生成 %d 版草案，请选择其中一版进行 UV 投影并结算", len(drafts))
	j.Candidates = drafts
	j.DurationMs = dur.Milliseconds()
	j.UpdatedAt = now
	if !j.DryRun && m.activeByUser[j.UserID] == jobID {
		delete(m.activeByUser, j.UserID)
	}
}

func (m *jobManager) beginSelectCandidate(jobID string, uid int64, isAdmin bool, index int) (aiJob, []byte, int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[jobID]
	if j == nil {
		return aiJob{}, nil, 404, "生成任务不存在或已过期"
	}
	if j.UserID != uid && !isAdmin {
		return aiJob{}, nil, 403, "无权操作该生成任务"
	}
	if j.Status == "succeeded" {
		return aiJob{}, nil, 409, "该任务已完成选定与结算，不可重复提交"
	}
	if j.Status != "awaiting_selection" {
		return aiJob{}, nil, 409, "当前任务状态不支持选定草案"
	}
	if j.selecting {
		return aiJob{}, nil, 409, "正在投影结算所选草案，请勿重复点击"
	}
	if index < 0 || index >= len(j.Candidates) {
		return aiJob{}, nil, 400, "草案编号无效"
	}
	j.selecting = true
	j.Stage = fmt.Sprintf("正在投影与校验草案 #%d…", index+1)
	rawCopy := slices.Clone(j.Candidates[index].rawPNG)
	copyJob := *j
	copyJob.Candidates = nil
	return copyJob, rawCopy, 0, ""
}

func (m *jobManager) abortSelectCandidate(jobID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[jobID]; j != nil && j.Status == "awaiting_selection" {
		j.selecting = false
		j.Stage = fmt.Sprintf("已生成 %d 版草案，请选择其中一版进行 UV 投影并结算", len(j.Candidates))
		j.UpdatedAt = time.Now()
	}
}

func (m *jobManager) completeSelectedJob(jobID string, res aiJobSuccess, dur time.Duration) (aiJob, map[string]json.RawMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[jobID]
	if j == nil {
		return aiJob{}, nil
	}
	now := time.Now()
	j.selecting = false
	j.Candidates = nil
	j.Status = "succeeded"
	j.Stage = "皮肤生成与 UV 校验完成"
	if j.AssetKind == assetKindCape {
		j.Stage = "披风与鞘翅 UV 校验完成"
	}
	j.Summary = res.Summary
	j.PNGBase64 = res.PNGBase64
	j.FrontPreviewBase64 = res.FrontBase64
	j.BackPreviewBase64 = res.BackBase64
	j.PointsSpent = res.PointsSpent
	j.Balance = res.Balance
	j.Error = ""
	j.DurationMs += dur.Milliseconds()
	j.UpdatedAt = now
	j.NeedsFlush = false

	if !j.DryRun {
		if m.activeByUser[j.UserID] == jobID {
			delete(m.activeByUser, j.UserID)
		}
		m.recordHistoryLocked(j, now.UTC())
		m.stats.TotalGenerated++
		m.dirty = true
	}
	engLabel := j.Engine
	if j.BYOKUsed {
		engLabel += " (byok)"
	}
	m.appendLogLocked(aiAuditEntry{
		Time:       now.UTC().Format(time.RFC3339),
		UserID:     j.UserID,
		Engine:     engLabel,
		Status:     "succeeded",
		DurationMs: j.DurationMs,
		Detail:     truncateRunes(res.Summary, 80),
	})
	writes := m.buildPersistenceWritesLocked()
	m.dirty = false
	copyJob := *j
	return copyJob, writes
}

func (m *jobManager) getJobForUser(jobID string, uid int64, isAdmin bool) (aiJob, map[string]json.RawMessage, int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	j := m.jobs[jobID]
	if j == nil {
		return aiJob{}, nil, 404, "任务不存在或已过期"
	}
	if j.UserID != uid && !isAdmin {
		return aiJob{}, nil, 403, "无权查看该任务"
	}
	var writes map[string]json.RawMessage
	if m.dirty || j.NeedsFlush || len(m.dirtyHistUsers) > 0 || len(m.dirtyHistItems) > 0 {
		j.NeedsFlush = false
		writes = m.buildPersistenceWritesLocked()
		m.dirty = false
	}
	copyJob := *j
	switch copyJob.Status {
	case "succeeded":
		copyJob.Candidates = nil
	case "awaiting_selection":
		copyJob.PNGBase64 = ""
		copyJob.FrontPreviewBase64 = ""
		copyJob.BackPreviewBase64 = ""
	default:
		copyJob.PNGBase64 = ""
		copyJob.FrontPreviewBase64 = ""
		copyJob.BackPreviewBase64 = ""
		copyJob.Candidates = nil
	}
	return copyJob, writes, 0, ""
}

func (m *jobManager) getCompletedSkin(jobID string, uid int64, isAdmin bool) (*aiJob, string, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[jobID]; j != nil {
		if j.UserID != uid && !isAdmin {
			return nil, "无权操作该任务结果", 403
		}
		if j.Status != "succeeded" || j.PNGBase64 == "" {
			return nil, "当前任务尚未生成成功", 409
		}
		copyJob := *j
		copyJob.Candidates = nil
		return &copyJob, "", 0
	}
	if item := m.historyItems[jobID]; item != nil && time.Now().UTC().Before(item.ExpiresAt) {
		if item.UserID != uid && !isAdmin {
			return nil, "无权操作该任务结果", 403
		}
		if item.PNGBase64 == "" {
			return nil, "当前任务尚未生成成功", 409
		}
		return &aiJob{
			ID:             item.ID,
			UserID:         item.UserID,
			Engine:         item.Engine,
			AssetKind:      item.AssetKind,
			CapeResolution: item.CapeResolution,
			Model:          item.Model,
			Prompt:         item.Prompt,
			Status:         "succeeded",
			Summary:        item.Summary,
			Recipe:         item.Recipe,
			PixelSpec:      ClonePixelSpec(item.PixelSpec),
			PNGBase64:      item.PNGBase64,
		}, "", 0
	}
	return nil, "生成任务不存在或已过期", 404
}

func (m *jobManager) recordHistoryLocked(j *aiJob, now time.Time) {
	if j == nil || j.UserID < 1 || j.PNGBase64 == "" {
		return
	}
	m.pruneHistoryForUserLocked(j.UserID, now)
	var recipeCopy *SkinRecipe
	if j.Recipe != nil {
		rc := *j.Recipe
		recipeCopy = &rc
	}
	m.historyItems[j.ID] = &aiHistoryItem{
		ID:             j.ID,
		UserID:         j.UserID,
		Engine:         j.Engine,
		AssetKind:      j.AssetKind,
		CapeResolution: j.CapeResolution,
		Model:          j.Model,
		Prompt:         j.Prompt,
		Summary:        j.Summary,
		Recipe:         recipeCopy,
		PixelSpec:      ClonePixelSpec(j.PixelSpec),
		PNGBase64:      j.PNGBase64,
		CreatedAt:      now,
		ExpiresAt:      now.Add(historyTTL),
	}
	m.dirtyHistItems[j.ID] = true

	prev := m.historyIndex[j.UserID]
	next := make([]string, 0, len(prev)+1)
	next = append(next, j.ID)
	for _, id := range prev {
		if id != j.ID {
			next = append(next, id)
		}
	}
	if len(next) > maxHistoryPerUser {
		for _, evicted := range next[maxHistoryPerUser:] {
			delete(m.historyItems, evicted)
			m.dirtyHistItems[evicted] = false
		}
		next = next[:maxHistoryPerUser]
	}
	m.historyIndex[j.UserID] = next
	m.dirtyHistUsers[j.UserID] = true
	m.pruneGlobalHistoryLocked(now)
}

func (m *jobManager) pruneGlobalHistoryLocked(now time.Time) {
	if len(m.historyItems) <= maxGlobalHistoryItems {
		return
	}
	type histEntry struct {
		id string
		at time.Time
	}
	var all []histEntry
	for id, item := range m.historyItems {
		if item == nil || !now.Before(item.ExpiresAt) {
			if item != nil {
				m.removeHistoryIDFromUserLocked(item.UserID, id)
				delete(m.historyItems, id)
			}
			m.dirtyHistItems[id] = false
			continue
		}
		all = append(all, histEntry{id: id, at: item.CreatedAt})
	}
	if len(all) <= maxGlobalHistoryItems {
		return
	}
	slices.SortFunc(all, func(a, b histEntry) int {
		return a.at.Compare(b.at)
	})
	evictCount := len(all) - maxGlobalHistoryItems
	for i := 0; i < evictCount; i++ {
		id := all[i].id
		if item := m.historyItems[id]; item != nil {
			m.removeHistoryIDFromUserLocked(item.UserID, id)
			delete(m.historyItems, id)
		}
		m.dirtyHistItems[id] = false
	}
}

func (m *jobManager) removeHistoryIDFromUserLocked(uid int64, jobID string) {
	ids := m.historyIndex[uid]
	if len(ids) == 0 {
		return
	}
	var kept []string
	for _, id := range ids {
		if id != jobID {
			kept = append(kept, id)
		}
	}
	m.historyIndex[uid] = kept
	m.dirtyHistUsers[uid] = true
}

func (m *jobManager) pruneHistoryForUserLocked(uid int64, now time.Time) {
	ids := m.historyIndex[uid]
	if len(ids) == 0 {
		return
	}
	var kept []string
	changed := false
	for _, id := range ids {
		item := m.historyItems[id]
		if item == nil || item.UserID != uid || !now.Before(item.ExpiresAt) {
			if item != nil {
				delete(m.historyItems, id)
			}
			m.dirtyHistItems[id] = false
			changed = true
			continue
		}
		kept = append(kept, id)
	}
	if changed {
		m.historyIndex[uid] = kept
		m.dirtyHistUsers[uid] = true
	}
}

func (m *jobManager) listHistory(uid int64, now time.Time) ([]aiHistoryItem, map[string]json.RawMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneHistoryForUserLocked(uid, now)
	ids := m.historyIndex[uid]
	out := make([]aiHistoryItem, 0, len(ids))
	for _, id := range ids {
		if item := m.historyItems[id]; item != nil && now.Before(item.ExpiresAt) {
			out = append(out, *item)
		}
	}
	var writes map[string]json.RawMessage
	if m.dirty || len(m.dirtyHistUsers) > 0 || len(m.dirtyHistItems) > 0 {
		writes = m.buildPersistenceWritesLocked()
		m.dirty = false
	}
	return out, writes
}

func (m *jobManager) deleteHistoryItem(jobID string, uid int64, isAdmin bool) (map[string]json.RawMessage, int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item := m.historyItems[jobID]
	if item == nil {
		return nil, 404, "历史记录不存在或已过期"
	}
	if item.UserID != uid && !isAdmin {
		return nil, 403, "无权删除他人历史记录"
	}
	ownerID := item.UserID
	delete(m.historyItems, jobID)
	m.dirtyHistItems[jobID] = false
	ids := m.historyIndex[ownerID]
	var kept []string
	for _, id := range ids {
		if id != jobID {
			kept = append(kept, id)
		}
	}
	m.historyIndex[ownerID] = kept
	m.dirtyHistUsers[ownerID] = true
	writes := m.buildPersistenceWritesLocked()
	m.dirty = false
	return writes, 0, ""
}

func (m *jobManager) flushPendingWrites() map[string]json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.dirty && len(m.dirtyHistUsers) == 0 && len(m.dirtyHistItems) == 0 {
		return nil
	}
	writes := m.buildPersistenceWritesLocked()
	m.dirty = false
	return writes
}

func (m *jobManager) recordSaved() map[string]json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stats.TotalSaved++
	writes := m.buildPersistenceWritesLocked()
	m.dirty = false
	return writes
}

func (m *jobManager) adminSnapshot(today string) (aiStats, []aiAuditEntry, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	active := 0
	for _, j := range m.jobs {
		if j.Status == "queued" || j.Status == "running" {
			active++
		}
	}
	todayTotal := 0
	for _, cnt := range m.dailyUsage[today] {
		todayTotal += cnt
	}
	logsCopy := slices.Clone(m.logs)
	return m.stats, logsCopy, active, todayTotal
}

func (m *jobManager) clearLogs() map[string]json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = []aiAuditEntry{}
	writes := m.buildPersistenceWritesLocked()
	m.dirty = false
	return writes
}

func (m *jobManager) buildPersistenceWritesLocked() map[string]json.RawMessage {
	now := time.Now().UTC()
	cutoff := utcDateKey(now.AddDate(0, 0, -2))
	var dailyShards [usageShardCount]map[string]map[string]int
	for day, perUser := range m.dailyUsage {
		if day < cutoff {
			delete(m.dailyUsage, day)
			continue
		}
		if len(perUser) == 0 {
			continue
		}
		for uid, cnt := range perUser {
			if cnt <= 0 {
				continue
			}
			idx := usageShardIndex(uid)
			if dailyShards[idx] == nil {
				dailyShards[idx] = map[string]map[string]int{}
			}
			if dailyShards[idx][day] == nil {
				dailyShards[idx][day] = map[string]int{}
			}
			dailyShards[idx][day][strconv.FormatInt(uid, 10)] = cnt
		}
	}

	monthCutoff := prevMonthCutoff(now)
	var monthlyShards [usageShardCount]map[string]map[string]int
	for month, perUser := range m.monthlyUsage {
		if month < monthCutoff {
			delete(m.monthlyUsage, month)
			continue
		}
		if len(perUser) == 0 {
			continue
		}
		for uid, cnt := range perUser {
			if cnt <= 0 {
				continue
			}
			idx := usageShardIndex(uid)
			if monthlyShards[idx] == nil {
				monthlyShards[idx] = map[string]map[string]int{}
			}
			if monthlyShards[idx][month] == nil {
				monthlyShards[idx][month] = map[string]int{}
			}
			monthlyShards[idx][month][strconv.FormatInt(uid, 10)] = cnt
		}
	}

	out := map[string]json.RawMessage{
		"stats":     mustJSON(m.stats),
		"audit_log": encodeBoundedAuditLogs(m.logs),
	}
	for idx := range usageShardCount {
		key := dailyUsageShardKey(idx)
		if len(dailyShards[idx]) > 0 {
			if raw, ok := encodeBoundedUsageShard(dailyShards[idx], utcDateKey(now)); ok {
				out[key] = raw
				m.persistedDailyShards[idx] = true
			}
		} else if m.persistedDailyShards[idx] {
			out[key] = json.RawMessage("null")
			m.persistedDailyShards[idx] = false
		}
	}
	if m.legacyDailyPresent {
		out[dailyUsageLegacyKey] = json.RawMessage("null")
		m.legacyDailyPresent = false
	}

	for idx := range usageShardCount {
		key := monthlyUsageShardKey(idx)
		if len(monthlyShards[idx]) > 0 {
			if raw, ok := encodeBoundedUsageShard(monthlyShards[idx], utcMonthKey(now)); ok {
				out[key] = raw
				m.persistedMonthlyShards[idx] = true
			}
		} else if m.persistedMonthlyShards[idx] {
			out[key] = json.RawMessage("null")
			m.persistedMonthlyShards[idx] = false
		}
	}
	if m.legacyMonthlyPresent {
		out[monthlyUsageLegacyKey] = json.RawMessage("null")
		m.legacyMonthlyPresent = false
	}

	for uid := range m.dirtyHistUsers {
		ids := m.historyIndex[uid]
		if ids == nil {
			ids = []string{}
		}
		raw := mustJSON(ids)
		if len(raw) <= maxKVValueBytes {
			out[histIdxPrefix+strconv.FormatInt(uid, 10)] = raw
		}
		delete(m.dirtyHistUsers, uid)
	}
	for jobID, upsert := range m.dirtyHistItems {
		if upsert {
			if item := m.historyItems[jobID]; item != nil {
				raw := mustJSON(item)
				if len(raw) <= maxKVValueBytes {
					out[histItemPrefix+jobID] = raw
				}
			}
		} else {
			out[histItemPrefix+jobID] = json.RawMessage("null")
		}
		delete(m.dirtyHistItems, jobID)
	}
	return out
}

func (m *jobManager) appendLogLocked(entry aiAuditEntry) {
	m.logs = append([]aiAuditEntry{entry}, m.logs...)
	if len(m.logs) > maxAuditLogs {
		m.logs = m.logs[:maxAuditLogs]
	}
}

func (m *jobManager) pruneLocked(now time.Time) {
	for id, j := range m.jobs {
		if (j.Status == "succeeded" || j.Status == "failed" || (j.Status == "awaiting_selection" && !j.selecting)) && now.Sub(j.UpdatedAt) > jobTTL {
			delete(m.jobs, id)
		}
	}
	if len(m.jobs) <= maxJobsRetained {
		return
	}
	type pair struct {
		id string
		at time.Time
	}
	var finished []pair
	for id, j := range m.jobs {
		if j.Status == "succeeded" || j.Status == "failed" {
			finished = append(finished, pair{id: id, at: j.UpdatedAt})
		}
	}
	slices.SortFunc(finished, func(a, b pair) int {
		return a.at.Compare(b.at)
	})
	for i := 0; i < len(finished) && len(m.jobs) > maxJobsRetained; i++ {
		delete(m.jobs, finished[i].id)
	}
}

func randomJobID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "job_" + hex.EncodeToString(b[:])
	}
	return "job_" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

func utcDateKey(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}

func utcMonthKey(t time.Time) string {
	return t.UTC().Format("2006-01")
}

func prevMonthCutoff(now time.Time) string {
	u := now.UTC()
	firstOfMonth := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	return utcMonthKey(firstOfMonth.AddDate(0, -1, 0))
}

func usageShardIndex(uid int64) int {
	if uid < 0 {
		uid = -uid
	}
	return int(uid % usageShardCount)
}

func dailyUsageShardKey(idx int) string {
	return fmt.Sprintf("%s%x", dailyUsagePrefix, idx)
}

func monthlyUsageShardKey(idx int) string {
	return fmt.Sprintf("%s%x", monthlyUsagePrefix, idx)
}

func isNonNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func encodeBoundedUsageShard(shard map[string]map[string]int, currentPeriod string) (json.RawMessage, bool) {
	raw := mustJSON(shard)
	if len(raw) <= maxKVValueBytes {
		return raw, true
	}
	// If the shard exceeds the KV byte limit, retain only the current period first.
	if cur, ok := shard[currentPeriod]; ok && len(cur) > 0 {
		trimmed := map[string]map[string]int{currentPeriod: cur}
		if rawCur := mustJSON(trimmed); len(rawCur) <= maxKVValueBytes {
			return rawCur, true
		}
		// Still oversized: keep deterministic subset of entries within budget.
		keys := make([]string, 0, len(cur))
		for k := range cur {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		capped := map[string]int{}
		for _, k := range keys {
			capped[k] = cur[k]
			if len(mustJSON(map[string]map[string]int{currentPeriod: capped})) > maxKVValueBytes {
				delete(capped, k)
				break
			}
		}
		if len(capped) > 0 {
			return mustJSON(map[string]map[string]int{currentPeriod: capped}), true
		}
	}
	return nil, false
}

func encodeBoundedAuditLogs(logs []aiAuditEntry) json.RawMessage {
	trimmed := logs
	for len(trimmed) > 0 {
		raw := mustJSON(trimmed)
		if len(raw) <= maxKVValueBytes {
			return raw
		}
		trimmed = trimmed[:len(trimmed)-1]
	}
	return json.RawMessage("[]")
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func decodeAndValidateRefImage(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "base64,"); strings.HasPrefix(s, "data:") && idx >= 0 {
		s = s[idx+len("base64,"):]
	}
	s = strings.NewReplacer("\r", "", "\n", "", " ", "").Replace(s)
	if len(s) == 0 {
		return nil, errors.New("参考图片内容为空")
	}
	if len(s) > 3<<20 {
		return nil, errors.New("参考图片过大，请上传 2 MiB 以内的 PNG 或 JPG 图片")
	}
	decoded, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, errors.New("参考图片 Base64 编码无效")
	}
	if len(decoded) == 0 || len(decoded) > 2<<20 {
		return nil, errors.New("参考图片过大，请上传 2 MiB 以内的 PNG 或 JPG 图片")
	}
	img, _, err := image.Decode(bytes.NewReader(decoded))
	if err != nil {
		return nil, errors.New("无法解析参考图片，请上传有效的 PNG 或 JPG 图片")
	}
	b := img.Bounds()
	if b.Dx() < 1 || b.Dy() < 1 || b.Dx() > 4096 || b.Dy() > 4096 {
		return nil, errors.New("参考图片尺寸超出限制（支持 1×1 至 4096×4096）")
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, errors.New("参考图片重编码失败")
	}
	return out.Bytes(), nil
}

func errResp(status int, msg string) sdk.RuntimeResponse {
	return sdk.RuntimeResponse{Status: status, Body: mustJSON(map[string]string{"error": msg})}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return json.RawMessage(b)
}
