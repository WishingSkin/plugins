package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/WishingSkin/WishingSkin/pkg/plugin"
)

func TestModelPresetProfileAppliesReasoningEffort(t *testing.T) {
	cfg := parseAIConfig(map[string]any{
		"llm_reasoning_effort": "auto",
		"model_preset_profile": "balanced_medium",
	})
	if cfg.LLMReasoningEffort != "medium" {
		t.Fatalf("expected preset to set reasoning effort to medium, got %q", cfg.LLMReasoningEffort)
	}

	explicit := parseAIConfig(map[string]any{
		"llm_reasoning_effort": "low",
		"model_preset_profile": "quality_high",
	})
	if explicit.LLMReasoningEffort != "low" {
		t.Fatalf("expected explicit reasoning effort to win over preset, got %q", explicit.LLMReasoningEffort)
	}
}

func TestMonthlyUserAndSiteBudgetsEnforcedAndPersisted(t *testing.T) {
	resetJobManagerForTest()
	now := time.Now().UTC()
	today := utcDateKey(now)
	month := utcMonthKey(now)

	// User limit enforcement.
	j1, msg, status := manager.reserveJob(101, false, engineLocalDemo, "default", "p1", today, month, 10, 1, 5, 0, false, false, now)
	if status != 0 || j1 == nil {
		t.Fatalf("expected first reservation to succeed, got status=%d msg=%q", status, msg)
	}
	manager.succeedJob(j1.ID, aiJobSuccess{Summary: "ok", PNGBase64: "AAAA"}, 10*time.Millisecond)

	if _, msg, status := manager.reserveJob(101, false, engineLocalDemo, "default", "p2", today, month, 10, 1, 5, 0, false, false, now); status != http.StatusTooManyRequests || !strings.Contains(msg, "本月") {
		t.Fatalf("expected monthly user limit 429, got status=%d msg=%q", status, msg)
	}

	// Site budget enforcement across another user.
	j2, msg, status := manager.reserveJob(102, false, engineLocalDemo, "default", "p3", today, month, 10, 5, 2, 0, false, false, now)
	if status != 0 || j2 == nil {
		t.Fatalf("expected user 102 reservation to succeed within site budget 2, got status=%d msg=%q", status, msg)
	}
	manager.succeedJob(j2.ID, aiJobSuccess{Summary: "ok", PNGBase64: "BBBB"}, 10*time.Millisecond)

	if _, msg, status := manager.reserveJob(103, false, engineLocalDemo, "default", "p4", today, month, 10, 5, 2, 0, false, false, now); status != http.StatusTooManyRequests || !strings.Contains(msg, "站点") {
		t.Fatalf("expected monthly site budget 429, got status=%d msg=%q", status, msg)
	}

	// Verify persistence across hydrateLocked.
	writes := manager.flushPendingWrites()
	if len(writes["monthly_usage"]) == 0 {
		t.Fatal("expected monthly_usage to be persisted in writes")
	}
	resetJobManagerForTest()
	manager.hydrateLocked(writes)
	if got := manager.userMonthlyCount(month, 101); got != 1 {
		t.Fatalf("expected hydrated user 101 monthly count 1, got %d", got)
	}
	if got := manager.siteMonthlyCount(month); got != 2 {
		t.Fatalf("expected hydrated site monthly count 2, got %d", got)
	}

	// Verify /admin/status and /config expose presets & monthly fields.
	resp, err := handleRequest(context.Background(), sdk.RuntimeRequest{
		Kind:      "route",
		Method:    http.MethodGet,
		Path:      "/admin/status",
		Principal: sdk.Principal{ID: 1, Admin: true},
		Settings: map[string]any{
			"model_preset_profile": "fast_low",
			"monthly_site_budget":  float64(2),
			"monthly_user_limit":   float64(1),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt := resp.(sdk.RuntimeResponse)
	if rt.Status != 200 {
		t.Fatalf("expected 200 from /admin/status, got %d", rt.Status)
	}
	var payload map[string]any
	if err := json.Unmarshal(rt.Body, &payload); err != nil {
		t.Fatal(err)
	}
	if int(payload["siteUsedThisMonth"].(float64)) != 2 || int(payload["monthlySiteBudget"].(float64)) != 2 {
		t.Fatalf("unexpected monthly stats in admin status: %#v", payload)
	}
	if payload["modelPresetProfile"] != "fast_low" {
		t.Fatalf("unexpected preset profile: %#v", payload["modelPresetProfile"])
	}
}
