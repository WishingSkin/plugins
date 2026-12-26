package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/WishingSkin/plugins/shared/airelay"
	"github.com/WishingSkin/plugins/shared/hostclient"
	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

const (
	keyBindingsLegacy  = "bot_bindings"
	keyBindingsPrefix  = "bot_bindings_"
	bindingShardCount  = 16
	keyCodes           = "bot_link_codes"
	keyStats           = "bot_stats"
	keyLogs            = "bot_logs"
	maxKVValueBytes    = 60000
	maxActiveLinkCodes = 512

	codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	codeLength   = 8
	codeTTL      = 10 * time.Minute
	maxBotLogs   = 50
	pushTimeout  = 5 * time.Second
)

var (
	validPlatforms = []string{"qq", "discord", "kook"}
	charNameRegex  = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)
	pluginIDRegex  = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*$`)
	nowFunc        = func() time.Time { return time.Now().UTC() }
)

type bridgeConfig struct {
	BotAPISecret      string
	EnableCheckin     bool
	EnableRenderQuery bool
	PushPlatform      string
	PushEndpoint      string
	PushToken         string
	PushTargetID      string
	AllowPrivatePush  bool
	EnabledEvents     []string
	RenderPluginID    string
}

type botBinding struct {
	UserID       int64  `json:"userId"`
	Platform     string `json:"platform"`
	ExternalID   string `json:"externalId"`
	ExternalName string `json:"externalName,omitempty"`
	BoundAt      int64  `json:"boundAt"`
}

type botLinkCode struct {
	Code      string `json:"code"`
	UserID    int64  `json:"userId"`
	ExpiresAt int64  `json:"expiresAt"`
}

type botStats struct {
	Sent     int64 `json:"sent"`
	Failed   int64 `json:"failed"`
	Commands int64 `json:"commands"`
}

type botLog struct {
	Timestamp int64  `json:"ts"`
	Kind      string `json:"kind"` // push | command
	Event     string `json:"event"`
	Target    string `json:"target"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status,omitempty"`
	Message   string `json:"message,omitempty"`
}

func handleRequest(ctx context.Context, req sdk.RuntimeRequest) (any, error) {
	cfg := parseBridgeConfig(req.Settings)
	switch req.Kind {
	case "event":
		return handleEvent(ctx, cfg, req), nil
	case "route":
		return handleRoute(ctx, cfg, req), nil
	default:
		return errResp(400, "unsupported request kind"), nil
	}
}

func parseBridgeConfig(settings map[string]any) bridgeConfig {
	cfg := bridgeConfig{
		EnableCheckin:     true,
		EnableRenderQuery: true,
		PushPlatform:      "disabled",
		RenderPluginID:    "wishingskin.render-card",
	}
	if settings == nil {
		return cfg
	}
	str := func(k string) string {
		v, _ := settings[k].(string)
		return strings.TrimSpace(v)
	}
	cfg.BotAPISecret = str("bot_api_secret")
	if v, ok := settings["enable_checkin"].(bool); ok {
		cfg.EnableCheckin = v
	}
	if v, ok := settings["enable_render_query"].(bool); ok {
		cfg.EnableRenderQuery = v
	}
	switch p := strings.ToLower(str("push_platform")); p {
	case "onebot_v11", "discord", "kook":
		cfg.PushPlatform = p
	default:
		cfg.PushPlatform = "disabled"
	}
	cfg.PushEndpoint = str("push_endpoint")
	cfg.PushToken = str("push_token")
	cfg.PushTargetID = str("push_target_id")
	if v, ok := settings["allow_private_push"].(bool); ok {
		cfg.AllowPrivatePush = v
	}
	if rawEv := str("enabled_events"); rawEv != "" {
		clean := strings.NewReplacer("，", ",", "\r\n", ",", "\n", ",").Replace(rawEv)
		for part := range strings.SplitSeq(clean, ",") {
			part = strings.TrimSpace(part)
			if part != "" && !slices.Contains(cfg.EnabledEvents, part) {
				cfg.EnabledEvents = append(cfg.EnabledEvents, part)
			}
		}
	}
	if rid := str("render_plugin_id"); rid != "" && pluginIDRegex.MatchString(rid) {
		cfg.RenderPluginID = rid
	}
	return cfg
}

func handleRoute(ctx context.Context, cfg bridgeConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	switch {
	case req.Method == http.MethodGet && req.Path == "/bindings":
		return routeGetBindings(req)
	case req.Method == http.MethodPost && req.Path == "/link-code":
		return routeCreateLinkCode(req)
	case req.Method == http.MethodPost && req.Path == "/unlink":
		return routeUnlink(req)
	case req.Method == http.MethodPost && req.Path == "/bot/command":
		return routeBotCommand(ctx, cfg, req)
	case req.Method == http.MethodGet && req.Path == "/admin/status":
		if !req.Principal.Admin {
			return errResp(403, "需要管理员权限")
		}
		return routeAdminStatus(cfg, req)
	case req.Method == http.MethodPost && req.Path == "/admin/test-push":
		if !req.Principal.Admin {
			return errResp(403, "需要管理员权限")
		}
		return routeAdminTestPush(ctx, cfg, req)
	case req.Method == http.MethodPost && req.Path == "/admin/clear-logs":
		if !req.Principal.Admin {
			return errResp(403, "需要管理员权限")
		}
		return sdk.RuntimeResponse{
			Status: 200,
			Body:   mustJSON(map[string]bool{"cleared": true}),
			Writes: map[string]json.RawMessage{
				keyStats: mustJSON(botStats{}),
				keyLogs:  mustJSON([]botLog{}),
			},
		}
	default:
		return errResp(404, "not found")
	}
}

func routeGetBindings(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录")
	}
	now := nowFunc().Unix()
	bindings, codes, _, _ := loadState(req.Data)
	activeCodes, pruned := pruneCodes(codes, now)
	var mine []botBinding
	for _, b := range bindings {
		if b.UserID == req.Principal.ID {
			mine = append(mine, b)
		}
	}
	if mine == nil {
		mine = []botBinding{}
	}
	var activeCode *botLinkCode
	for i := range activeCodes {
		if activeCodes[i].UserID == req.Principal.ID {
			c := activeCodes[i]
			activeCode = &c
			break
		}
	}
	resp := sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"bindings":   mine,
			"activeCode": activeCode,
		}),
	}
	if pruned {
		rawCodes := mustJSON(activeCodes)
		if len(rawCodes) <= maxKVValueBytes {
			resp.Writes = map[string]json.RawMessage{keyCodes: rawCodes}
		}
	}
	return resp
}

func routeCreateLinkCode(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录")
	}
	now := nowFunc()
	_, codes, _, _ := loadState(req.Data)
	activeCodes, _ := pruneCodes(codes, now.Unix())

	// Keep codes for other users; replace any previous active code for this user.
	filtered := make([]botLinkCode, 0, len(activeCodes)+1)
	used := map[string]bool{}
	for _, c := range activeCodes {
		if c.UserID == req.Principal.ID {
			continue
		}
		filtered = append(filtered, c)
		used[c.Code] = true
	}
	if len(filtered) >= maxActiveLinkCodes {
		return errResp(507, "当前待绑定码数量已达上限，请稍后再试")
	}
	code, err := generateLinkCode(used)
	if err != nil {
		return errResp(500, "生成绑定码失败")
	}
	entry := botLinkCode{
		Code:      code,
		UserID:    req.Principal.ID,
		ExpiresAt: now.Add(codeTTL).Unix(),
	}
	filtered = append(filtered, entry)
	rawCodes := mustJSON(filtered)
	if len(rawCodes) > maxKVValueBytes {
		return errResp(507, "当前待绑定码存储已达上限，请稍后再试")
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(entry),
		Writes: map[string]json.RawMessage{keyCodes: rawCodes},
	}
}

func routeUnlink(req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Principal.ID < 1 {
		return errResp(401, "请先登录")
	}
	var body struct {
		Platform   string `json:"platform"`
		ExternalID string `json:"externalId"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return errResp(400, "请求参数无效")
	}
	plat := strings.ToLower(strings.TrimSpace(body.Platform))
	extID := strings.TrimSpace(body.ExternalID)
	if !slices.Contains(validPlatforms, plat) {
		return errResp(400, "不支持的平台标识")
	}
	bindings, _, _, _ := loadState(req.Data)
	kept := make([]botBinding, 0, len(bindings))
	touched := map[int]bool{}
	removed := false
	for _, b := range bindings {
		if b.UserID == req.Principal.ID && b.Platform == plat && (extID == "" || b.ExternalID == extID) {
			removed = true
			touched[bindingShardIndex(b.Platform, b.ExternalID)] = true
			continue
		}
		kept = append(kept, b)
	}
	if !removed {
		return errResp(404, "未找到对应的群聊绑定记录")
	}
	writes, err := buildBindingShardWrites(req.Data, kept, touched)
	if err != nil {
		return errResp(507, err.Error())
	}
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(map[string]bool{"unlinked": true}),
		Writes: writes,
	}
}

type botCommandReq struct {
	Platform     string   `json:"platform"`
	ExternalID   string   `json:"externalId"`
	ExternalName string   `json:"externalName"`
	Command      string   `json:"command"`
	Args         []string `json:"args"`
	Text         string   `json:"text"`
	Secret       string   `json:"secret"`
}

func parseCommandAndArgs(body botCommandReq) (string, []string) {
	cmd := strings.ToLower(strings.TrimLeft(strings.TrimSpace(body.Command), "/!"))
	args := make([]string, 0, len(body.Args))
	for _, a := range body.Args {
		if s := strings.TrimSpace(a); s != "" {
			args = append(args, s)
		}
	}
	if cmd == "" && strings.TrimSpace(body.Text) != "" {
		fields := strings.Fields(strings.TrimSpace(body.Text))
		if len(fields) > 0 {
			cmd = strings.ToLower(strings.TrimLeft(fields[0], "/!"))
			args = fields[1:]
		}
	}
	return cmd, args
}

func routeBotCommand(ctx context.Context, cfg bridgeConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if cfg.BotAPISecret == "" {
		return errResp(503, "管理员尚未配置机器人接口鉴权密钥")
	}
	var body botCommandReq
	if len(req.Body) == 0 || json.Unmarshal(req.Body, &body) != nil {
		return errResp(400, "请求参数无效")
	}
	provided := strings.TrimSpace(body.Secret)
	if subtle.ConstantTimeCompare([]byte(provided), []byte(cfg.BotAPISecret)) != 1 {
		return errResp(401, "机器人密钥校验失败")
	}

	plat := strings.ToLower(strings.TrimSpace(body.Platform))
	extID := strings.TrimSpace(body.ExternalID)
	extName := strings.TrimSpace(body.ExternalName)
	if utf8.RuneCountInString(extName) > 64 {
		extName = string([]rune(extName)[:64])
	}
	cmd, args := parseCommandAndArgs(body)
	if cmd == "" || cmd == "help" {
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":    true,
				"reply": "可用命令：/bind <绑定码> | /unbind | /checkin | /profile | /points | /render <角色名>",
			}),
		}
	}

	now := nowFunc().Unix()
	bindings, codes, stats, logs := loadState(req.Data)
	activeCodes, pruned := pruneCodes(codes, now)
	writes := map[string]json.RawMessage{}
	if pruned {
		rawCodes := mustJSON(activeCodes)
		if len(rawCodes) <= maxKVValueBytes {
			writes[keyCodes] = rawCodes
		}
	}
	recordCmd := func(ok bool, status int, msg string) {
		stats.Commands++
		logs = appendLog(logs, botLog{
			Timestamp: now,
			Kind:      "command",
			Event:     cmd,
			Target:    plat,
			OK:        ok,
			Status:    status,
			Message:   airelay.RedactSecret(msg, cfg.BotAPISecret, cfg.PushToken),
		})
		writes[keyStats] = mustJSON(stats)
		writes[keyLogs] = encodeBoundedLogs(logs)
	}

	findBinding := func() (int, *botBinding) {
		for i := range bindings {
			if bindings[i].Platform == plat && bindings[i].ExternalID == extID {
				return i, &bindings[i]
			}
		}
		return -1, nil
	}

	switch cmd {
	case "bind":
		if !slices.Contains(validPlatforms, plat) || extID == "" || len(extID) > 128 {
			return errResp(400, "platform 须为 qq/discord/kook 且 externalId 长度 1–128")
		}
		if len(args) == 0 {
			return errResp(400, "用法：/bind <8位绑定码>")
		}
		inputCode := strings.ToUpper(strings.TrimSpace(args[0]))
		matchIdx := -1
		for i := range activeCodes {
			if subtle.ConstantTimeCompare([]byte(activeCodes[i].Code), []byte(inputCode)) == 1 {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 {
			return sdk.RuntimeResponse{Status: 404, Body: mustJSON(map[string]any{"ok": false, "error": "绑定码无效或已过期", "reply": "绑定码无效或已过期，请在站点工具页重新生成。"})}
		}
		matched := activeCodes[matchIdx]
		for _, b := range bindings {
			if b.Platform == plat && b.ExternalID == extID && b.UserID != matched.UserID {
				return sdk.RuntimeResponse{Status: 409, Body: mustJSON(map[string]any{"ok": false, "error": "该群聊账号已绑定其他站点用户", "reply": "该群聊账号已绑定其他站点用户，请先解绑。"})}
			}
			if b.Platform == plat && b.UserID == matched.UserID && b.ExternalID != extID {
				return sdk.RuntimeResponse{Status: 409, Body: mustJSON(map[string]any{"ok": false, "error": "该站点账号已绑定同平台其他群聊账号", "reply": "该站点账号已绑定同平台其他群聊账号，请先在站点解绑。"})}
			}
		}
		// Consume one-time code immediately.
		nextCodes := append(slices.Clone(activeCodes[:matchIdx]), activeCodes[matchIdx+1:]...)
		rawCodes := mustJSON(nextCodes)
		if len(rawCodes) > maxKVValueBytes {
			return errResp(507, "绑定码存储容量超限，请稍后再试")
		}
		// Replace existing identical binding cleanly to update externalName/timestamp.
		nextBindings := make([]botBinding, 0, len(bindings)+1)
		for _, b := range bindings {
			if b.Platform == plat && b.ExternalID == extID && b.UserID == matched.UserID {
				continue
			}
			nextBindings = append(nextBindings, b)
		}
		nextBindings = append(nextBindings, botBinding{
			UserID:       matched.UserID,
			Platform:     plat,
			ExternalID:   extID,
			ExternalName: extName,
			BoundAt:      now,
		})
		shardWrites, err := buildBindingShardWrites(req.Data, nextBindings, map[int]bool{
			bindingShardIndex(plat, extID): true,
		})
		if err != nil {
			return errResp(507, err.Error())
		}
		for k, v := range shardWrites {
			writes[k] = v
		}
		writes[keyCodes] = rawCodes
		recordCmd(true, 200, fmt.Sprintf("user#%d 绑定成功", matched.UserID))
		return sdk.RuntimeResponse{
			Status: 200,
			Body: mustJSON(map[string]any{
				"ok":         true,
				"bound":      true,
				"userId":     matched.UserID,
				"platform":   plat,
				"externalId": extID,
				"reply":      fmt.Sprintf("绑定成功！已关联站点账号 #%d（%s）。", matched.UserID, plat),
			}),
			Writes: writes,
		}

	case "unbind", "unlink":
		if !slices.Contains(validPlatforms, plat) || extID == "" {
			return errResp(400, "platform 或 externalId 无效")
		}
		idx, _ := findBinding()
		if idx < 0 {
			return errResp(404, "当前群聊账号尚未绑定")
		}
		nextBindings := append(slices.Clone(bindings[:idx]), bindings[idx+1:]...)
		shardWrites, err := buildBindingShardWrites(req.Data, nextBindings, map[int]bool{
			bindingShardIndex(plat, extID): true,
		})
		if err != nil {
			return errResp(507, err.Error())
		}
		for k, v := range shardWrites {
			writes[k] = v
		}
		recordCmd(true, 200, "已解绑")
		return sdk.RuntimeResponse{
			Status: 200,
			Body:   mustJSON(map[string]any{"ok": true, "unlinked": true, "reply": "已解除当前群聊账号绑定。"}),
			Writes: writes,
		}

	case "checkin":
		if !cfg.EnableCheckin {
			return errResp(403, "管理员已关闭群聊签到功能")
		}
		if !slices.Contains(validPlatforms, plat) || extID == "" {
			return errResp(400, "platform 或 externalId 无效")
		}
		_, binding := findBinding()
		if binding == nil {
			return sdk.RuntimeResponse{Status: 404, Body: mustJSON(map[string]any{"ok": false, "error": "账号未绑定", "reply": "请先在站点「工具箱 → 群聊机器人绑定」生成绑定码并发送 /bind <绑定码> 。"})}
		}
		hc, err := hostclient.FromEnv()
		if err != nil {
			return errResp(503, "站点内部服务暂不可用")
		}
		res, err := hc.CheckinPoints(ctx, binding.UserID)
		if err != nil {
			var apiErr *hostclient.APIError
			if errors.As(err, &apiErr) {
				status := apiErr.Status
				if status < 400 {
					status = 502
				}
				return sdk.RuntimeResponse{Status: status, Body: mustJSON(map[string]any{"ok": false, "error": apiErr.Message, "reply": apiErr.Message})}
			}
			return sdk.RuntimeResponse{Status: 503, Body: mustJSON(map[string]any{"ok": false, "error": "签到服务暂不可用"})}
		}
		reply := fmt.Sprintf("签到成功（%s）！获得 %d 积分，当前余额 %s。", res.Day, res.Rewarded, res.Balance)
		if res.AlreadyCheckedIn {
			reply = fmt.Sprintf("你今日（%s）已完成签到，当前余额 %s。", res.Day, res.Balance)
		}
		recordCmd(true, 200, reply)
		return sdk.RuntimeResponse{
			Status: 200,
			Body:   mustJSON(map[string]any{"ok": true, "checkin": res, "reply": reply}),
			Writes: writes,
		}

	case "profile", "points":
		if !slices.Contains(validPlatforms, plat) || extID == "" {
			return errResp(400, "platform 或 externalId 无效")
		}
		_, binding := findBinding()
		if binding == nil {
			return sdk.RuntimeResponse{Status: 404, Body: mustJSON(map[string]any{"ok": false, "error": "账号未绑定", "reply": "请先在站点生成绑定码并发送 /bind <绑定码> 。"})}
		}
		hc, err := hostclient.FromEnv()
		if err != nil {
			return errResp(503, "站点内部服务暂不可用")
		}
		u, err := hc.UserSummary(ctx, binding.UserID)
		if err != nil {
			var apiErr *hostclient.APIError
			if errors.As(err, &apiErr) {
				return errResp(apiErr.Status, apiErr.Message)
			}
			return errResp(503, "查询用户资料失败")
		}
		sanitized := map[string]any{
			"id":                u.ID,
			"nickname":          u.Nickname,
			"score":             u.Score,
			"verifiedMinecraft": u.VerifiedMinecraft,
			"mcName":            u.MCName,
			"charactersCount":   len(u.Characters),
		}
		reply := fmt.Sprintf("昵称：%s (#%d) | 积分：%s | 角色数：%d", u.Nickname, u.ID, u.Score, len(u.Characters))
		if u.VerifiedMinecraft && u.MCName != "" {
			reply += " | 正版：" + u.MCName
		}
		recordCmd(true, 200, "查询积分/资料")
		return sdk.RuntimeResponse{
			Status: 200,
			Body:   mustJSON(map[string]any{"ok": true, "profile": sanitized, "reply": reply}),
			Writes: writes,
		}

	case "render":
		if !cfg.EnableRenderQuery {
			return errResp(403, "管理员已关闭角色渲染查询")
		}
		if len(args) == 0 || !charNameRegex.MatchString(args[0]) {
			return errResp(400, "用法：/render <3-16位角色名>")
		}
		charName := args[0]
		hc, err := hostclient.FromEnv()
		if err != nil {
			return errResp(503, "站点内部服务暂不可用")
		}
		ch, err := hc.CharacterByName(ctx, charName)
		if err != nil {
			var apiErr *hostclient.APIError
			if errors.As(err, &apiErr) {
				return errResp(apiErr.Status, apiErr.Message)
			}
			return errResp(503, "查询角色失败")
		}
		baseURL := ""
		if site, err := hc.Site(ctx); err == nil {
			baseURL = strings.TrimRight(strings.TrimSpace(site.PublicURL), "/")
		}
		escapedName := url.QueryEscape(ch.Name)
		urls := map[string]string{
			"fullRender": baseURL + "/api/plugins/" + url.PathEscape(cfg.RenderPluginID) + "/body?name=" + escapedName + "&scale=12",
			"headRender": baseURL + "/api/plugins/" + url.PathEscape(cfg.RenderPluginID) + "/avatar?name=" + escapedName + "&size=256",
		}
		if ch.SkinHash != "" {
			urls["skinTexture"] = baseURL + "/textures/" + url.PathEscape(ch.SkinHash)
		}
		if ch.CapeHash != "" {
			urls["capeTexture"] = baseURL + "/textures/" + url.PathEscape(ch.CapeHash)
		}
		reply := fmt.Sprintf("角色 %s（%s）\n全身立绘：%s\n头像：%s", ch.Name, ch.Model, urls["fullRender"], urls["headRender"])
		recordCmd(true, 200, "render "+ch.Name)
		return sdk.RuntimeResponse{
			Status: 200,
			Body:   mustJSON(map[string]any{"ok": true, "character": ch, "urls": urls, "reply": reply}),
			Writes: writes,
		}

	default:
		return errResp(400, "未知命令，支持 bind / unbind / checkin / profile / points / render / help")
	}
}

func routeAdminStatus(cfg bridgeConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	now := nowFunc().Unix()
	bindings, codes, stats, logs := loadState(req.Data)
	activeCodes, _ := pruneCodes(codes, now)
	slices.Reverse(logs)
	return sdk.RuntimeResponse{
		Status: 200,
		Body: mustJSON(map[string]any{
			"botSecretConfigured": cfg.BotAPISecret != "",
			"enableCheckin":       cfg.EnableCheckin,
			"enableRenderQuery":   cfg.EnableRenderQuery,
			"pushPlatform":        cfg.PushPlatform,
			"pushConfigured":      cfg.PushPlatform != "disabled" && cfg.PushEndpoint != "",
			"enabledEvents":       cfg.EnabledEvents,
			"bindingsCount":       len(bindings),
			"activeCodesCount":    len(activeCodes),
			"stats":               stats,
			"logs":                logs,
		}),
	}
}

func routeAdminTestPush(ctx context.Context, cfg bridgeConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if cfg.PushPlatform == "disabled" || cfg.PushEndpoint == "" {
		return errResp(400, "请先选择推送平台并保存有效的推送地址")
	}
	ev := sdk.Event{Name: "bot_bridge.test", UserID: req.Principal.ID, ResourceID: "test-push"}
	ok, status, msg := deliverPush(ctx, cfg, ev, nil)
	_, _, stats, logs := loadState(req.Data)
	if ok {
		stats.Sent++
	} else {
		stats.Failed++
	}
	logs = appendLog(logs, botLog{
		Timestamp: nowFunc().Unix(),
		Kind:      "push",
		Event:     ev.Name,
		Target:    cfg.PushPlatform,
		OK:        ok,
		Status:    status,
		Message:   airelay.RedactSecret(msg, cfg.PushToken, cfg.BotAPISecret),
	})
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(map[string]any{"ok": ok, "statusCode": status, "message": msg}),
		Writes: map[string]json.RawMessage{
			keyStats: mustJSON(stats),
			keyLogs:  encodeBoundedLogs(logs),
		},
	}
}

func handleEvent(ctx context.Context, cfg bridgeConfig, req sdk.RuntimeRequest) sdk.RuntimeResponse {
	if req.Event == nil {
		return errResp(400, "missing event payload")
	}
	ev := *req.Event
	if cfg.PushPlatform == "disabled" || cfg.PushEndpoint == "" || (len(cfg.EnabledEvents) > 0 && !slices.Contains(cfg.EnabledEvents, ev.Name)) {
		return sdk.RuntimeResponse{Status: 200, Body: mustJSON(map[string]bool{"skipped": true})}
	}
	var userInfo *hostclient.UserSummary
	if ev.UserID > 0 {
		if hc, err := hostclient.FromEnv(); err == nil {
			if summary, err := hc.UserSummary(ctx, ev.UserID); err == nil {
				userInfo = &summary
			}
		}
	}
	ok, status, msg := deliverPush(ctx, cfg, ev, userInfo)
	_, _, stats, logs := loadState(req.Data)
	if ok {
		stats.Sent++
	} else {
		stats.Failed++
	}
	logs = appendLog(logs, botLog{
		Timestamp: nowFunc().Unix(),
		Kind:      "push",
		Event:     ev.Name,
		Target:    cfg.PushPlatform,
		OK:        ok,
		Status:    status,
		Message:   airelay.RedactSecret(msg, cfg.PushToken, cfg.BotAPISecret),
	})
	return sdk.RuntimeResponse{
		Status: 200,
		Body:   mustJSON(map[string]any{"ok": ok, "statusCode": status, "message": msg}),
		Writes: map[string]json.RawMessage{
			keyStats: mustJSON(stats),
			keyLogs:  encodeBoundedLogs(logs),
		},
	}
}

func deliverPush(ctx context.Context, cfg bridgeConfig, ev sdk.Event, userInfo *hostclient.UserSummary) (bool, int, string) {
	targetURL := cfg.PushEndpoint
	if cfg.PushPlatform == "onebot_v11" {
		if u, err := url.Parse(targetURL); err == nil && (u.Path == "" || u.Path == "/") {
			u.Path = "/send_group_msg"
			targetURL = u.String()
		}
	}
	client, err := airelay.NewSafeClient(targetURL, airelay.ClientOptions{
		AllowPrivate: cfg.AllowPrivatePush,
		Timeout:      pushTimeout,
	})
	if err != nil {
		return false, 0, "推送地址无效或不符合安全规范"
	}

	actorText := fmt.Sprintf("User #%d", ev.UserID)
	if userInfo != nil {
		if userInfo.Nickname != "" {
			actorText = userInfo.Nickname + " (#" + strconv.FormatInt(ev.UserID, 10) + ")"
		}
		if userInfo.VerifiedMinecraft && userInfo.MCName != "" {
			actorText += " [MC: " + userInfo.MCName + "]"
		}
	}
	plainMsg := fmt.Sprintf("[WishingSkin] %s | %s | 资源: %s", ev.Name, actorText, ev.ResourceID)

	var payload []byte
	headers := map[string]string{"Content-Type": "application/json"}
	switch cfg.PushPlatform {
	case "onebot_v11":
		if cfg.PushTargetID == "" {
			return false, 0, "OneBot v11 模式须填写目标 QQ 群号"
		}
		var groupVal any = cfg.PushTargetID
		if n, err := strconv.ParseInt(cfg.PushTargetID, 10, 64); err == nil {
			groupVal = n
		}
		if cfg.PushToken != "" {
			headers["Authorization"] = "Bearer " + cfg.PushToken
		}
		payload, _ = json.Marshal(map[string]any{
			"group_id": groupVal,
			"message":  plainMsg,
		})
	case "discord":
		payload, _ = json.Marshal(map[string]any{
			"username": "WishingSkin",
			"embeds": []map[string]any{{
				"title":       "WishingSkin 事件: " + ev.Name,
				"description": fmt.Sprintf("用户: %s\n资源标识: %s", actorText, ev.ResourceID),
				"color":       0x2563eb,
				"timestamp":   nowFunc().Format(time.RFC3339),
			}},
		})
	case "kook":
		if cfg.PushTargetID == "" {
			return false, 0, "KOOK 模式须填写目标频道 ID"
		}
		if cfg.PushToken != "" {
			headers["Authorization"] = "Bot " + cfg.PushToken
		}
		payload, _ = json.Marshal(map[string]any{
			"type":      1,
			"target_id": cfg.PushTargetID,
			"content":   plainMsg,
		})
	default:
		return false, 0, "未启用推送平台"
	}

	callCtx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return false, 0, "无法构建推送请求"
	}
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return false, 0, "网络超时或目标不可达"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, resp.StatusCode, fmt.Sprintf("目标返回状态码 %d", resp.StatusCode)
	}
	return true, resp.StatusCode, "投递成功"
}

func generateLinkCode(used map[string]bool) (string, error) {
	maxIdx := big.NewInt(int64(len(codeAlphabet)))
	for range 16 {
		var b strings.Builder
		for range codeLength {
			n, err := rand.Int(rand.Reader, maxIdx)
			if err != nil {
				return "", err
			}
			b.WriteByte(codeAlphabet[n.Int64()])
		}
		code := b.String()
		if !used[code] {
			return code, nil
		}
	}
	return "", errors.New("could not allocate unique link code")
}

func pruneCodes(codes []botLinkCode, nowUnix int64) ([]botLinkCode, bool) {
	out := make([]botLinkCode, 0, len(codes))
	pruned := false
	for _, c := range codes {
		if c.Code == "" || c.ExpiresAt <= nowUnix {
			pruned = true
			continue
		}
		out = append(out, c)
	}
	return out, pruned
}

func bindingShardIndex(platform, externalID string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(platform))))
	_, _ = h.Write([]byte{':'})
	_, _ = h.Write([]byte(strings.TrimSpace(externalID)))
	return int(h.Sum32() % bindingShardCount)
}

func bindingShardKey(idx int) string {
	return fmt.Sprintf("%s%x", keyBindingsPrefix, idx)
}

func isNonNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func hasLegacyBindingsKey(data map[string]json.RawMessage) bool {
	if data == nil {
		return false
	}
	raw, ok := data[keyBindingsLegacy]
	return ok && isNonNullJSON(raw)
}

func buildBindingShardWrites(data map[string]json.RawMessage, nextBindings []botBinding, touched map[int]bool) (map[string]json.RawMessage, error) {
	var buckets [bindingShardCount][]botBinding
	for _, b := range nextBindings {
		idx := bindingShardIndex(b.Platform, b.ExternalID)
		buckets[idx] = append(buckets[idx], b)
	}
	legacyPresent := hasLegacyBindingsKey(data)
	writes := map[string]json.RawMessage{}
	for idx := range bindingShardCount {
		shouldWrite := touched[idx] || (legacyPresent && len(buckets[idx]) > 0)
		if !shouldWrite {
			continue
		}
		key := bindingShardKey(idx)
		if len(buckets[idx]) == 0 {
			if data != nil && isNonNullJSON(data[key]) {
				writes[key] = json.RawMessage("null")
			}
			continue
		}
		raw := mustJSON(buckets[idx])
		if len(raw) > maxKVValueBytes {
			return nil, errors.New("群聊绑定分片存储已达单键容量上限，请联系管理员清理历史绑定")
		}
		writes[key] = raw
	}
	if legacyPresent {
		writes[keyBindingsLegacy] = json.RawMessage("null")
	}
	return writes, nil
}

func loadState(data map[string]json.RawMessage) ([]botBinding, []botLinkCode, botStats, []botLog) {
	bindings := []botBinding{}
	var codes []botLinkCode
	var stats botStats
	var logs []botLog
	if data != nil {
		indexByKey := map[string]int{}
		mergeBindings := func(raw json.RawMessage) {
			if !isNonNullJSON(raw) {
				return
			}
			var items []botBinding
			if json.Unmarshal(raw, &items) != nil {
				return
			}
			for _, b := range items {
				plat := strings.ToLower(strings.TrimSpace(b.Platform))
				extID := strings.TrimSpace(b.ExternalID)
				if plat == "" || extID == "" {
					continue
				}
				b.Platform = plat
				b.ExternalID = extID
				k := plat + ":" + extID
				if pos, exists := indexByKey[k]; exists {
					bindings[pos] = b
				} else {
					indexByKey[k] = len(bindings)
					bindings = append(bindings, b)
				}
			}
		}
		if raw, ok := data[keyBindingsLegacy]; ok {
			mergeBindings(raw)
		}
		for idx := range bindingShardCount {
			if raw, ok := data[bindingShardKey(idx)]; ok {
				mergeBindings(raw)
			}
		}
		if raw, ok := data[keyCodes]; ok && isNonNullJSON(raw) {
			_ = json.Unmarshal(raw, &codes)
		}
		if raw, ok := data[keyStats]; ok && isNonNullJSON(raw) {
			_ = json.Unmarshal(raw, &stats)
		}
		if raw, ok := data[keyLogs]; ok && isNonNullJSON(raw) {
			_ = json.Unmarshal(raw, &logs)
		}
	}
	if codes == nil {
		codes = []botLinkCode{}
	}
	if logs == nil {
		logs = []botLog{}
	}
	return bindings, codes, stats, logs
}

func appendLog(logs []botLog, entry botLog) []botLog {
	if utf8.RuneCountInString(entry.Message) > 240 {
		entry.Message = string([]rune(entry.Message)[:240]) + "…"
	}
	logs = append(logs, entry)
	if len(logs) > maxBotLogs {
		logs = logs[len(logs)-maxBotLogs:]
	}
	return logs
}

func encodeBoundedLogs(logs []botLog) json.RawMessage {
	trimmed := logs
	for len(trimmed) > 0 {
		raw := mustJSON(trimmed)
		if len(raw) <= maxKVValueBytes {
			return raw
		}
		trimmed = trimmed[1:]
	}
	return json.RawMessage("[]")
}

func errResp(status int, msg string) sdk.RuntimeResponse {
	return sdk.RuntimeResponse{Status: status, Body: mustJSON(map[string]string{"error": msg})}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return json.RawMessage(b)
}
