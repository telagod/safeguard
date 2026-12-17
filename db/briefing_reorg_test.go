package db

import (
	"strings"
	"testing"
)

func TestReconcileBriefingLootItemsDropsGatewayAndUnverified(t *testing.T) {
	items := []VerifiedLootItem{
		{
			FindingID: int64Ptr(101), Title: "Official OpenAI key", Target: "https://api.openai.com",
			Kind: "api_key", SecretPlain: "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P0",
			Category: FindingCatAILLMKeys, Provider: "openai",
		},
		{
			FindingID: int64Ptr(102), Title: "LiteLLM gateway key", Target: "http://82.70.72.49:4000",
			Kind: "api_key", SecretPlain: "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123",
			VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P1",
			Category: FindingCatAILLMEndpoints, Provider: "litellm",
		},
		{
			FindingID: int64Ptr(103), Title: "Unverified candidate", Target: "https://api.openai.com",
			Kind: "api_key", SecretPlain: "sk-proj-V4xK9mP2qR8wN7bZ5cY1nT6hJ3fD0sW",
			VerifyStatus: "unverified", Liveness: "unverified", ValueTier: "P2",
		},
		{
			FindingID: int64Ptr(104), Title: "Dify app token", Target: "https://dify.example.test",
			Kind: "api_key", SecretPlain: "app-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P2",
		},
		{
			FindingID: int64Ptr(101), Title: "Official OpenAI key duplicate", Target: "https://api.openai.com",
			Kind: "api_key", SecretPlain: "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P0",
		},
		{
			FindingID: int64Ptr(105), Title: "Verified Elasticsearch exposure", Target: "http://203.0.113.10:9200",
			Kind: "endpoint", VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P0",
			Category: FindingCatDataInfraUnauth, Provider: "elasticsearch", QuotaNote: "无鉴权 · ACLsEnabled=false",
		},
		{
			FindingID: int64Ptr(106), Title: "Old unverified observed", Target: "http://203.0.113.11:9200",
			Kind: "endpoint", VerifyStatus: "observed_usable", Liveness: "unverified", ValueTier: "P2",
			Category: FindingCatDataInfraUnauth, Provider: "elasticsearch",
		},
	}
	got := ReconcileBriefingLootItems(items, "zh-CN")
	if len(got) != 2 {
		t.Fatalf("expected official OpenAI + verified ES only, got %d: %+v", len(got), got)
	}
	byCat := map[string]VerifiedLootItem{}
	for _, it := range got {
		byCat[it.Category] = it
	}
	off, ok := byCat[FindingCatAILLMKeys]
	if !ok || off.Origin != "official" || off.Provider != "openai" || off.Liveness != "live" {
		t.Fatalf("unexpected official item: %+v", off)
	}
	if len(off.SourceFindingIDs) < 1 {
		t.Fatalf("duplicate official item should keep source findings: %+v", off)
	}
	es, ok := byCat[FindingCatDataInfraUnauth]
	if !ok || es.Provider != "elasticsearch" || es.QuotaNote != "" {
		t.Fatalf("unexpected infra item (noisy quota note should be cleaned): %+v", es)
	}
}

func TestReorganizeStoredActionReportRewritesBodyAndStats(t *testing.T) {
	rep := &ActionReport{
		ID: 7, Title: "历史简报", Audience: "bug_bounty", Severity: "high", RiskLevel: "high",
		Revision: 4, Status: "read", FindingCount: 2, AssetCount: 1,
		WhatIsIt: "旧的计数 99", WhatCanItDo: "影响", HowToUse: "用法", NextSteps: "下一步",
		LootItems: []VerifiedLootItem{
			{Title: "LiteLLM key", SecretPlain: "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123", Target: "http://82.70.72.49:4000", VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P1"},
			{Title: "Official Gemini key", SecretPlain: "AIzaSyK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", Target: "https://generativelanguage.googleapis.com/v1beta/models", VerifyStatus: "retest_verified", Liveness: "live", ValueTier: "P0"},
		},
	}
	out := ReorganizeStoredActionReport(rep, "zh-CN")
	if out == nil || len(out.LootItems) != 1 {
		t.Fatalf("expected only official loot after reorganization, got %+v", out)
	}
	if out.LootItems[0].Origin != "official" || out.LootItems[0].Provider != "aistudio" {
		t.Fatalf("unexpected reorganized loot classification: %+v", out.LootItems[0])
	}
	if !strings.Contains(out.BodyMD, "可用战利品") || strings.Contains(out.BodyMD, "sk-gw-") {
		t.Fatalf("briefing body was not regenerated with filtered loot:\n%s", out.BodyMD)
	}
	if strings.Contains(out.WhatIsIt, "99") || !strings.Contains(out.WhatIsIt, "1") {
		t.Fatalf("briefing stats not regenerated: %q", out.WhatIsIt)
	}
	if out.ID != 7 || out.Revision != 4 || out.Status != "read" {
		t.Fatalf("in-place metadata should be preserved: %+v", out)
	}
}

func int64Ptr(v int64) *int64 { return &v }
