package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

func TestBotBridgeLinkLifecycleAndCommands(t *testing.T) {
	fixedNow := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	prevNow := nowFunc
	nowFunc = func() time.Time { return fixedNow }
	defer func() { nowFunc = prevNow }()

	checkinCalls := 0
	hostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer host-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/users/42/points/checkin":
			checkinCalls++
			already := checkinCalls > 1
			reward := int64(20)
			if already {
				reward = 0
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rewarded":         reward,
				"balance":          "120",
				"alreadyCheckedIn": already,
				"day":              "2026-12-25",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/users/42/summary":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                42,
				"nickname":          "Alice",
				"score":             "120",
				"verifiedMinecraft": true,
				"mcName":            "AliceMC",
				"characters":        []map[string]any{{"id": 1, "name": "Alice"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/characters/by-name":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       1,
				"name":     "Alice",
				"model":    "slim",
				"skinHash": "aaaa1111",
				"capeHash": "bbbb2222",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/site":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":      "WishingSkin",
				"publicUrl": "https://skin.example.com/",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hostSrv.Close()
	t.Setenv("WS_HOST_API_URL", hostSrv.URL)
	t.Setenv("WS_HOST_API_TOKEN", "host-secret")

	// Unconfigured secret must return 503.
	unconf := routeBotCommand(context.Background(), parseBridgeConfig(nil), sdk.RuntimeRequest{Body: []byte(`{}`)})
	if unconf.Status != 503 {
		t.Fatalf("expected 503 when bot secret missing, got %d", unconf.Status)
	}

	settings := map[string]any{
		"bot_api_secret":      "bot-secret-xyz",
		"enable_checkin":      true,
		"enable_render_query": true,
	}
	cfg := parseBridgeConfig(settings)

	// Bad secret returns 401.
	badAuth := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Body: []byte(`{"secret":"wrong","platform":"qq","externalId":"1001","text":"/help"}`),
	})
	if badAuth.Status != 401 {
		t.Fatalf("expected 401 on wrong secret, got %d", badAuth.Status)
	}

	// Generate one-time link code for user 42.
	data := map[string]json.RawMessage{}
	codeResp := routeCreateLinkCode(sdk.RuntimeRequest{Principal: sdk.Principal{ID: 42}, Data: data})
	if codeResp.Status != 200 {
		t.Fatalf("create link code failed: %d %s", codeResp.Status, string(codeResp.Body))
	}
	for k, v := range codeResp.Writes {
		data[k] = v
	}
	var created botLinkCode
	if err := json.Unmarshal(codeResp.Body, &created); err != nil || len(created.Code) != codeLength {
		t.Fatalf("unexpected link code: %+v err=%v", created, err)
	}

	// Bind via JSON secret auth.
	bindBody, _ := json.Marshal(map[string]any{
		"secret":       "bot-secret-xyz",
		"platform":     "qq",
		"externalId":   "1001",
		"externalName": "AliceQQ",
		"text":         "/bind " + created.Code,
	})
	bindResp := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Data: data,
		Body: bindBody,
	})
	if bindResp.Status != 200 || !strings.Contains(string(bindResp.Body), `"bound":true`) {
		t.Fatalf("bind failed: %d %s", bindResp.Status, string(bindResp.Body))
	}
	for k, v := range bindResp.Writes {
		data[k] = v
	}

	// Reusing the consumed link code must fail with 404.
	reuseResp := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Data: data,
		Body: mustJSON(map[string]any{
			"secret":     "bot-secret-xyz",
			"platform":   "discord",
			"externalId": "9999",
			"text":       "/bind " + created.Code,
		}),
	})
	if reuseResp.Status != 404 {
		t.Fatalf("expected 404 on reused link code, got %d %s", reuseResp.Status, string(reuseResp.Body))
	}

	// Check-in #1 rewarded, #2 alreadyCheckedIn.
	c1 := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Data: data,
		Body: mustJSON(map[string]any{"secret": "bot-secret-xyz", "platform": "qq", "externalId": "1001", "text": "/checkin"}),
	})
	if c1.Status != 200 || !strings.Contains(string(c1.Body), "获得 20 积分") {
		t.Fatalf("first checkin failed: %d %s", c1.Status, string(c1.Body))
	}
	c2 := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Data: data,
		Body: mustJSON(map[string]any{"secret": "bot-secret-xyz", "platform": "qq", "externalId": "1001", "text": "/checkin"}),
	})
	if c2.Status != 200 || !strings.Contains(string(c2.Body), "已完成签到") {
		t.Fatalf("second checkin failed: %d %s", c2.Status, string(c2.Body))
	}

	// Profile & points query.
	prof := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Data: data,
		Body: mustJSON(map[string]any{"secret": "bot-secret-xyz", "platform": "qq", "externalId": "1001", "text": "/points"}),
	})
	if prof.Status != 200 || !strings.Contains(string(prof.Body), "AliceMC") {
		t.Fatalf("profile failed: %d %s", prof.Status, string(prof.Body))
	}

	// Render query.
	rnd := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Data: data,
		Body: mustJSON(map[string]any{"secret": "bot-secret-xyz", "platform": "qq", "externalId": "1001", "text": "/render Alice"}),
	})
	var rndBody struct {
		OK   bool              `json:"ok"`
		URLs map[string]string `json:"urls"`
	}
	if rnd.Status != 200 || json.Unmarshal(rnd.Body, &rndBody) != nil || !rndBody.OK ||
		rndBody.URLs["skinTexture"] != "https://skin.example.com/textures/aaaa1111" ||
		rndBody.URLs["fullRender"] != "https://skin.example.com/api/plugins/wishingskin.render-card/body?name=Alice&scale=12" ||
		rndBody.URLs["headRender"] != "https://skin.example.com/api/plugins/wishingskin.render-card/avatar?name=Alice&size=256" {
		t.Fatalf("render failed: %d %s", rnd.Status, string(rnd.Body))
	}

	// Unlink from user page.
	ul := routeUnlink(sdk.RuntimeRequest{
		Principal: sdk.Principal{ID: 42},
		Data:      data,
		Body:      mustJSON(map[string]any{"platform": "qq", "externalId": "1001"}),
	})
	if ul.Status != 200 {
		t.Fatalf("unlink failed: %d %s", ul.Status, string(ul.Body))
	}

	// Expired link code rejected.
	expResp := routeCreateLinkCode(sdk.RuntimeRequest{Principal: sdk.Principal{ID: 42}, Data: map[string]json.RawMessage{}})
	var expCode botLinkCode
	_ = json.Unmarshal(expResp.Body, &expCode)
	fixedNow = fixedNow.Add(11 * time.Minute)
	afterExp := routeBotCommand(context.Background(), cfg, sdk.RuntimeRequest{
		Data: expResp.Writes,
		Body: mustJSON(map[string]any{"secret": "bot-secret-xyz", "platform": "qq", "externalId": "1001", "text": "/bind " + expCode.Code}),
	})
	if afterExp.Status != 404 {
		t.Fatalf("expected 404 on expired code, got %d", afterExp.Status)
	}
}

func TestBotBridgeEventPushAndSSRF(t *testing.T) {
	var seenPath, seenAuth, seenBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenAuth = r.Header.Get("Authorization")
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		seenBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// OneBot v11 loopback push appends /send_group_msg and sends Bearer token.
	cfgOneBot := parseBridgeConfig(map[string]any{
		"push_platform":  "onebot_v11",
		"push_endpoint":  srv.URL,
		"push_token":     "ob-token-secret",
		"push_target_id": "888888",
		"enabled_events": "texture.upload",
	})
	evResp := handleEvent(context.Background(), cfgOneBot, sdk.RuntimeRequest{
		Kind:  "event",
		Event: &sdk.Event{Name: "texture.upload", UserID: 7, ResourceID: "res-1"},
	})
	if evResp.Status != 200 || !strings.Contains(string(evResp.Body), `"ok":true`) {
		t.Fatalf("onebot push failed: %d %s", evResp.Status, string(evResp.Body))
	}
	if seenPath != "/send_group_msg" || seenAuth != "Bearer ob-token-secret" || !strings.Contains(seenBody, "888888") {
		t.Fatalf("unexpected onebot request: path=%q auth=%q body=%s", seenPath, seenAuth, seenBody)
	}

	// Discord embed push.
	cfgDiscord := parseBridgeConfig(map[string]any{
		"push_platform":  "discord",
		"push_endpoint":  srv.URL + "/webhook",
		"enabled_events": "texture.upload",
	})
	dResp := handleEvent(context.Background(), cfgDiscord, sdk.RuntimeRequest{
		Kind:  "event",
		Event: &sdk.Event{Name: "texture.upload", UserID: 7, ResourceID: "res-2"},
	})
	if dResp.Status != 200 || !strings.Contains(seenBody, `"embeds"`) {
		t.Fatalf("discord push failed: %d body=%s sent=%s", dResp.Status, string(dResp.Body), seenBody)
	}

	// KOOK push.
	cfgKook := parseBridgeConfig(map[string]any{
		"push_platform":  "kook",
		"push_endpoint":  srv.URL + "/api/v3/message/create",
		"push_token":     "kook-secret",
		"push_target_id": "chan-99",
		"enabled_events": "texture.upload",
	})
	kResp := handleEvent(context.Background(), cfgKook, sdk.RuntimeRequest{
		Kind:  "event",
		Event: &sdk.Event{Name: "texture.upload", UserID: 7, ResourceID: "res-3"},
	})
	if kResp.Status != 200 || seenAuth != "Bot kook-secret" || !strings.Contains(seenBody, "chan-99") {
		t.Fatalf("kook push failed: %d auth=%q body=%s", kResp.Status, seenAuth, seenBody)
	}

	// SSRF: metadata IP always blocked even when allow_private_push is true.
	cfgSSRF := parseBridgeConfig(map[string]any{
		"push_platform":      "onebot_v11",
		"push_endpoint":      "http://169.254.169.254/latest/meta-data",
		"push_target_id":     "888888",
		"allow_private_push": true,
	})
	ssrfResp := handleEvent(context.Background(), cfgSSRF, sdk.RuntimeRequest{
		Kind:  "event",
		Event: &sdk.Event{Name: "texture.upload", UserID: 7, ResourceID: "res-4"},
	})
	if !strings.Contains(string(ssrfResp.Body), `"ok":false`) {
		t.Fatalf("expected SSRF block for metadata IP, got %s", string(ssrfResp.Body))
	}
}
