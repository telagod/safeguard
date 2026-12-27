package server

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
	"github.com/telagod/safeguard/verifier"
)

func TestReorganizeLivingBriefingsOnceFiltersStoredLoot(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	m.traffic, err = traffic.Open(filepath.Join(m.dir, "traffic"), ":0")
	if err != nil {
		t.Fatal(err)
	}
	task, err := m.CreateTask("briefing reorg task", "reorganize", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	var reportID int64
	var fid int64
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM action_reports WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
		_, _ = m.pg.Exec(`DELETE FROM settings WHERE key='living_briefings_reorg_v4'`)
	})

	officialKey := "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"
	gatewayKey := "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123"
	fid, err = m.pg.AddFinding(tid, 0, "secrets_config_leak", "Mixed keys", "high",
		"Official OpenAI key and LiteLLM gateway key", "OPENAI_API_KEY="+officialKey+" LITELLM_API_KEY="+gatewayKey+" http://82.70.72.49:4000", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.RecordVerificationOutcome(fid, tid, verifier.Outcome{
		VerifierKey: "openai_key", GateStage: 2, Verdict: verifier.VerdictConfirmed,
		Liveness: verifier.LivenessLive, ValueTier: "P0", Provider: "openai",
		Summary: "Live OpenAI key confirmed", RequestSummary: "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		Metadata: map[string]any{"verified_secret_sha16": verifier.SecretSHA16(officialKey), "spend_capacity_usd": 50.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "chat 200"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	// Seed an old-style briefing containing both a gateway key and an official key.
	rep := &db.ActionReport{
		Title: "历史任务简报", Audience: "bug_bounty", Severity: "high", RiskLevel: "high",
		ScopeKey: "task:" + task.ID, TaskID: &tid, FindingCount: 1, AssetCount: 0,
		WhatIsIt: "old", WhatCanItDo: "old", HowToUse: "old", NextSteps: "old",
		LootItems: []db.VerifiedLootItem{
			{Title: "Official OpenAI key", Target: "https://api.openai.com", Kind: "api_key", SecretPlain: officialKey, VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P0", Category: db.FindingCatAILLMKeys, Provider: "openai"},
			{Title: "LiteLLM gateway key", Target: "http://82.70.72.49:4000", Kind: "api_key", SecretPlain: gatewayKey, VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P1", Category: db.FindingCatAILLMEndpoints, Provider: "litellm"},
		},
	}
	saved, err := m.pg.UpsertLivingActionReportLang(rep, "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	reportID = saved.ID

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	// New() may have run the reorg before the fixture; force one deterministic run now.
	_, _ = m.pg.Exec(`DELETE FROM settings WHERE key='living_briefings_reorg_v4'`)
	s.reorganizeLivingBriefingsOnce()

	got, err := m.pg.GetActionReport(reportID)
	if err != nil || got == nil {
		t.Fatalf("GetActionReport: %v", err)
	}
	if len(got.LootItems) != 1 {
		t.Fatalf("expected gateway key filtered out and official key kept, got %+v", got.LootItems)
	}
	if got.LootItems[0].Origin != "official" || got.LootItems[0].Provider != "openai" || got.LootItems[0].SecretPlain != officialKey {
		t.Fatalf("unexpected reorganized loot item: %+v", got.LootItems[0])
	}
	if strings.Contains(got.BodyMD, gatewayKey) || !(strings.Contains(got.BodyMD, "Usable Loot") || strings.Contains(got.BodyMD, "可用战利品")) {
		t.Fatalf("briefing body not regenerated cleanly:\n%s", got.BodyMD)
	}
	if v, _, _ := m.pg.GetSetting("living_briefings_reorg_v4"); v != "true" {
		t.Fatalf("reorg flag not set: %q", v)
	}
}
