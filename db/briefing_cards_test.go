package db

import (
	"testing"
)

func TestBriefingCardsStoreOnlyConfirmedInBriefing(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("briefing cards test", "verify exposed services", TaskCreateOptions{})
	if err != nil {
		t.Fatalf("CreateTaskWithOptions: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM briefing_cards WHERE finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tk.ID)
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})

	fConfirmed, err := d.AddFinding(tk.ID, 0, "unauth_access", "Open Elasticsearch", "high", "Anonymous Elasticsearch", "GET / -> 200 cluster_name=test", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	fLimited, err := d.AddFinding(tk.ID, 0, "api_key_leak", "Quota-limited key", "medium", "Key limited", "sk-test-1234567890", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	fRejected, err := d.AddFinding(tk.ID, 0, "info_disclosure", "Version banner only", "low", "Only a banner", "Server: nginx", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Before curation every active finding is a candidate.
	cands, err := d.BriefingCurationCandidates(tk.ID, 0, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 {
		t.Fatalf("candidates before curation = %d, want 3", len(cands))
	}
	fp := map[int64]string{}
	for _, c := range cands {
		fp[c.Finding.ID] = c.Fingerprint
	}

	if err := d.UpsertBriefingCards([]BriefingCard{
		{FindingID: fConfirmed, DedupKey: "card:1:default", Verdict: BriefingVerdictConfirmed, Kind: BriefingKindExposedData,
			Provider: "elasticsearch", Title: "未认证 Elasticsearch 集群", What: "匿名可读集群", Capability: "读取索引数据",
			Evidence: "GET / -> 200 cluster_name=test", Target: "http://example.test:9200", Value: BriefingLevelHigh,
			Confidence: BriefingLevelHigh, InputFingerprint: fp[fConfirmed], Model: "test-model", Language: "zh-CN"},
		{FindingID: fLimited, DedupKey: "card:2:default", Verdict: BriefingVerdictLimited, Kind: BriefingKindAPIKey,
			Provider: "openai", Title: "受限可用的 API Key", What: "额度受限的密钥", Capability: "有限调用",
			Evidence: "HTTP 429 quota limit=0", Target: "https://api.openai.com/v1/models", SecretPlain: "sk-test-1234567890",
			Value: BriefingLevelMedium, Confidence: BriefingLevelMedium, InputFingerprint: fp[fLimited], Model: "test-model", Language: "zh-CN"},
		{FindingID: fRejected, DedupKey: "card:3:default", Verdict: BriefingVerdictRejected, Kind: BriefingKindOther,
			Title: "仅版本横幅", What: "无实际影响", Evidence: "Server: nginx", Value: BriefingLevelLow,
			Confidence: BriefingLevelHigh, Reason: "仅版本信息，不构成有效战果", InputFingerprint: fp[fRejected], Model: "test-model", Language: "zh-CN"},
	}); err != nil {
		t.Fatal(err)
	}

	// Default listing returns only confirmed/limited cards.
	resp, err := d.ListBriefingCards(BriefingCardFilter{TaskID: tk.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Cards) != 2 {
		t.Fatalf("briefing cards = %d, want 2 (confirmed+limited only)", len(resp.Cards))
	}
	if resp.Cards[0].Verdict != BriefingVerdictConfirmed || resp.Cards[1].Verdict != BriefingVerdictLimited {
		t.Fatalf("card order/verdicts = %s,%s", resp.Cards[0].Verdict, resp.Cards[1].Verdict)
	}
	if resp.Summary.Confirmed != 1 || resp.Summary.Limited != 1 || resp.Summary.Rejected != 1 {
		t.Fatalf("summary = %+v", resp.Summary)
	}
	if resp.Summary.ByKind[BriefingKindExposedData] != 1 || resp.Summary.ByValue[BriefingLevelHigh] != 1 {
		t.Fatalf("summary buckets = %+v / %+v", resp.Summary.ByKind, resp.Summary.ByValue)
	}

	// Excluded cards stay available for audit.
	all, err := d.ListBriefingCards(BriefingCardFilter{TaskID: tk.ID, IncludeExcluded: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Cards) != 3 {
		t.Fatalf("all cards = %d, want 3", len(all.Cards))
	}

	// Curated findings with the same evidence fingerprint are no longer candidates.
	cands, err = d.BriefingCurationCandidates(tk.ID, 0, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 0 {
		t.Fatalf("candidates after curation = %d, want 0", len(cands))
	}

	// The briefing scope only receives confirmed/limited cards.
	scopeCards, err := d.BriefingCardsForScope(tk.ID, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(scopeCards) != 2 {
		t.Fatalf("scope cards = %d, want 2", len(scopeCards))
	}
	loot := BriefingCardsToLootItems(scopeCards)
	if len(loot) != 2 || loot[0].SecretPlain != "" || loot[1].SecretPlain != "sk-test-1234567890" {
		t.Fatalf("loot conversion = %+v", loot)
	}
}
