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

	// Verify persistence across hydrateLocked via sharded monthly_usage keys.
	writes := manager.flushPendingWrites()
	if len(writes[monthlyUsageShardKey(usageShardIndex(101))]) == 0 || len(writes[monthlyUsageShardKey(usageShardIndex(102))]) == 0 {
		t.Fatalf("expected sharded monthly_usage keys to be persisted in writes, got %v", writes)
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

func TestPrevMonthCutoffMonthEndBoundary(t *testing.T) {
	cases := []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 3, 31, 23, 59, 0, 0, time.UTC), "2026-02"},
		{time.Date(2026, 3, 30, 12, 0, 0, 0, time.UTC), "2026-02"},
		{time.Date(2024, 3, 31, 0, 0, 0, 0, time.UTC), "2024-02"},
		{time.Date(2026, 1, 31, 8, 0, 0, 0, time.UTC), "2025-12"},
		{time.Date(2026, 5, 31, 8, 0, 0, 0, time.UTC), "2026-04"},
		{time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "2026-11"},
	}
	for _, tc := range cases {
		if got := prevMonthCutoff(tc.now); got != tc.want {
			t.Fatalf("prevMonthCutoff(%s) = %q, want %q", tc.now.Format(time.RFC3339), got, tc.want)
		}
	}
}

func TestUsageShardingLegacyMergeAndMigration(t *testing.T) {
	resetJobManagerForTest()
	now := time.Now().UTC()
	today := utcDateKey(now)
	month := utcMonthKey(now)
	oldMonth := prevMonthCutoff(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -2, 0))

	// Seed legacy keys + one existing shard key to verify max-value merge and migration tombstone.
	shard1 := dailyUsageShardKey(usageShardIndex(1))
	shard17 := dailyUsageShardKey(usageShardIndex(17)) // same bucket as uid=1 (1%16 == 17%16 == 1)
	shard2 := dailyUsageShardKey(usageShardIndex(2))
	mShard1 := monthlyUsageShardKey(usageShardIndex(1))
	mShard2 := monthlyUsageShardKey(usageShardIndex(2))
	if shard1 != shard17 {
		t.Fatalf("expected uid 1 and 17 to share shard, got %s vs %s", shard1, shard17)
	}

	seed := map[string]json.RawMessage{
		dailyUsageLegacyKey: mustJSON(map[string]map[string]int{
			today: {"1": 2, "2": 3},
		}),
		shard1: mustJSON(map[string]map[string]int{
			today: {"1": 5, "17": 1},
		}),
		monthlyUsageLegacyKey: mustJSON(map[string]map[string]int{
			month:    {"1": 4, "2": 6},
			oldMonth: {"1": 99},
		}),
		mShard1: mustJSON(map[string]map[string]int{
			month: {"1": 7},
		}),
	}

	manager.hydrateLocked(seed)
	if got := manager.userDailyCount(today, 1); got != 5 {
		t.Fatalf("expected max-merged daily count 5 for uid 1, got %d", got)
	}
	if got := manager.userDailyCount(today, 2); got != 3 {
		t.Fatalf("expected legacy daily count 3 for uid 2, got %d", got)
	}
	if got := manager.userDailyCount(today, 17); got != 1 {
		t.Fatalf("expected shard daily count 1 for uid 17, got %d", got)
	}
	if got := manager.userMonthlyCount(month, 1); got != 7 {
		t.Fatalf("expected max-merged monthly count 7 for uid 1, got %d", got)
	}
	if got := manager.siteMonthlyCount(month); got != 13 {
		t.Fatalf("expected site monthly count 13, got %d", got)
	}
	if got := manager.userMonthlyCount(oldMonth, 1); got != 0 {
		t.Fatalf("expected expired month %s to be ignored, got %d", oldMonth, got)
	}

	// Trigger persistence and verify sharded writes + legacy keys cleared with null + empty shards omitted.
	writes := manager.recordSaved()
	if string(writes[dailyUsageLegacyKey]) != "null" || string(writes[monthlyUsageLegacyKey]) != "null" {
		t.Fatalf("expected legacy keys tombstoned with null, got daily=%q monthly=%q", string(writes[dailyUsageLegacyKey]), string(writes[monthlyUsageLegacyKey]))
	}
	if !isNonNullJSON(writes[shard1]) || !isNonNullJSON(writes[shard2]) || !isNonNullJSON(writes[mShard1]) || !isNonNullJSON(writes[mShard2]) {
		t.Fatalf("expected populated shard keys in writes, got %v", writes)
	}
	if _, unusedWritten := writes[dailyUsageShardKey(usageShardIndex(5))]; unusedWritten {
		t.Fatalf("expected untouched empty shard not to be written unnecessarily")
	}

	// Subsequent flush should NOT re-write legacy null keys once already migrated.
	writes2 := manager.recordSaved()
	if _, hasLegacy := writes2[dailyUsageLegacyKey]; hasLegacy {
		t.Fatalf("legacy daily_usage should not be rewritten after migration")
	}
	if _, hasLegacy := writes2[monthlyUsageLegacyKey]; hasLegacy {
		t.Fatalf("legacy monthly_usage should not be rewritten after migration")
	}

	// Verify re-hydration from migrated sharded data produces identical counts.
	migratedData := map[string]json.RawMessage{}
	for k, v := range writes {
		if string(v) != "null" {
			migratedData[k] = v
		}
	}
	resetJobManagerForTest()
	manager.hydrateLocked(migratedData)
	if manager.userDailyCount(today, 1) != 5 || manager.userDailyCount(today, 2) != 3 || manager.userDailyCount(today, 17) != 1 || manager.userMonthlyCount(month, 1) != 7 || manager.userMonthlyCount(month, 2) != 6 {
		t.Fatalf("re-hydrated sharded usage counts mismatch")
	}
}
