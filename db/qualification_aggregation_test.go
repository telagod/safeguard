package db

import (
	"context"
	"strings"
	"testing"

	"github.com/telagod/safeguard/verifier"
)

// A live key with a model call but no observed spend capacity must be sealed,
// not counted as usable loot or briefing loot.
func TestLootQualificationSealsSpendUnknownAndCountsQualified(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("qualification funnel test", "verify the >$5 gate", TaskCreateOptions{EngagementMode: ModeHunt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tk.ID)
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})
	const key = "sk-proj-QualGateTest1234567890AbCdEfGhIjKlMn"
	fid, err := d.AddFinding(tk.ID, 0, "ai_key_leak", "OpenAI key without balance", "high", "Live key, unknown balance", key, "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RecordVerificationOutcome(fid, tk.ID, verifier.Outcome{
		VerifierKey:     "openai_key",
		GateStage:       2,
		Verdict:         verifier.VerdictConfirmed,
		Liveness:        verifier.LivenessLive,
		ValueTier:       "P0",
		Provider:        "openai",
		Category:        "ai-llm",
		Summary:         "Live OpenAI key confirmed via chat",
		RequestSummary:  "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		ResponseExcerpt: `{"choices":[{"message":{"content":"ok"}}]}`,
	}, ""); err != nil {
		t.Fatal(err)
	}
	f, err := d.GetFinding(fid)
	if err != nil || f == nil {
		t.Fatal(err)
	}
	if f.Qualification != QualificationSealed || f.QualificationReason != verifier.QualificationReasonSpendUnknown || f.Status != FindingSealed {
		t.Fatalf("expected sealed/spend_capacity_unknown/status=sealed, got qual=%q reason=%q status=%q", f.Qualification, f.QualificationReason, f.Status)
	}
	resp, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Stage != "sealed" || resp.Items[0].Qualification != QualificationSealed {
		t.Fatalf("sealed key must not be usable: %+v", resp.Items)
	}
	if resp.Summary.UsableTotal != 0 || resp.Summary.Sealed != 1 || resp.Summary.Qualified != 0 {
		t.Fatalf("unexpected summary: %+v", resp.Summary)
	}
	// Same finding with observed spend $12 must qualify.
	fid2, err := d.AddFinding(tk.ID, 0, "ai_key_leak", "OpenRouter key with credit", "high", "Live key with $12", "sk-or-v1-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d1122334455", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RecordVerificationOutcome(fid2, tk.ID, verifier.Outcome{
		VerifierKey:     "openrouter_key",
		GateStage:       2,
		Verdict:         verifier.VerdictConfirmed,
		Liveness:        verifier.LivenessLive,
		ValueTier:       "P0",
		Provider:        "openrouter",
		Category:        "ai-llm",
		Summary:         "Live OpenRouter key",
		RequestSummary:  "POST https://openrouter.ai/api/v1/chat/completions -> HTTP 200",
		ResponseExcerpt: `{"choices":[{"message":{"content":"ok"}}]}`,
		Metadata:        map[string]any{"spend_capacity_usd": 12.0, "spend_capacity_known": true, "model_callable": true},
	}, ""); err != nil {
		t.Fatal(err)
	}
	f2, err := d.GetFinding(fid2)
	if err != nil || f2 == nil || f2.Qualification != QualificationQualified {
		t.Fatalf("expected qualified key, got %+v err=%v", f2, err)
	}
	resp2, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "usable"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp2.Items) != 1 || resp2.Items[0].FindingID != fid2 || resp2.Items[0].Qualification != QualificationQualified {
		t.Fatalf("expected only qualified item in usable stage: %+v", resp2.Items)
	}
}

// Duplicate report_finding on the same credential merges into the canonical
// finding, records the source and occurrence count, and bumps evidence version.
func TestAggregateFindingObservationMergesSameSource(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("aggregation test", "same source merge", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})
	es := d.Exploration(tk.ExplorationID)
	const key = "sk-proj-AggregateSameSource1234567890AbCd"
	in1 := RecordFindingInput{
		TaskID: tk.ID, VulnClass: "ai_key_leak", FindingCategory: FindingCatAILLMKeys,
		Name: "Key in bundle", Severity: "medium", Summary: "Found key at https://app.example.test/app.js",
		Evidence: "const KEY=" + key, Worker: "w-test", ResultKind: ResultKindCredential,
		ResultKey: "cred:" + verifier.SecretSHA16(key), ResultMeta: map[string]any{"target": "https://app.example.test/app.js", "secret_sha16": verifier.SecretSHA16(key)},
	}
	rec, err := es.RecordFinding(context.Background(), in1)
	if err != nil {
		t.Fatal(err)
	}
	in2 := in1
	in2.Name = "Key in second bundle"
	in2.Severity = "high"
	in2.Summary = "Re-found at https://cdn.example.test/chunk.js"
	in2.Evidence = "export const k='" + key + "'"
	in2.ResultMeta = map[string]any{"target": "https://cdn.example.test/chunk.js"}
	agg, err := es.AggregateFindingObservation(context.Background(), rec.FindingID, in2)
	if err != nil {
		t.Fatal(err)
	}
	if agg.OccurrenceCount != 2 || len(agg.Sources) != 2 || !agg.EvidenceChanged {
		t.Fatalf("unexpected aggregation result: %+v", agg)
	}
	f, err := d.GetFinding(rec.FindingID)
	if err != nil || f == nil {
		t.Fatal(err)
	}
	if f.OccurrenceCount != 2 || len(f.Sources) != 2 || f.Severity != "high" || !strings.Contains(f.Evidence, "chunk.js") {
		t.Fatalf("canonical finding not updated: count=%d sources=%d sev=%s evidence=%q", f.OccurrenceCount, len(f.Sources), f.Severity, f.Evidence)
	}
	if f.EvidenceVersion == 0 {
		t.Fatal("evidence change must bump evidence_version")
	}
	// Repeating the exact same observation bumps occurrences without appending
	// identical evidence again.
	before := f.Evidence
	agg2, err := es.AggregateFindingObservation(context.Background(), rec.FindingID, in2)
	if err != nil {
		t.Fatal(err)
	}
	if agg2.OccurrenceCount != 3 || agg2.EvidenceChanged {
		t.Fatalf("identical repeat should only bump count: %+v", agg2)
	}
	f2, _ := d.GetFinding(rec.FindingID)
	if f2.Evidence != before {
		t.Fatal("identical repeat appended duplicate evidence")
	}
	// Only one finding row exists for this credential.
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM findings WHERE task_id=$1 AND result_key=$2`, tk.ID, in1.ResultKey).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate rows created: %d err=%v", count, err)
	}
}

// Verify qualification gating for non-credential report verification.
func TestSaveAssessedReportQualificationSealsLowValue(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("vuln qualification", "value gate", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})
	es := d.Exploration(tk.ExplorationID)
	rec, err := es.RecordFinding(context.Background(), RecordFindingInput{
		TaskID: tk.ID, VulnClass: "info_disclosure", Name: "Low value note", Severity: "low",
		Summary: "Minor info leak", Evidence: "server banner", Worker: "w", ResultKind: ResultKindVulnerability,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET value_tier='P3' WHERE id=$1`, rec.FindingID); err != nil {
		t.Fatal(err)
	}
	before, _ := d.GetFinding(rec.FindingID)
	if _, err := d.SaveAssessedReport(context.Background(), before, "## report", nil, VerificationVerified, 3, ""); err != nil {
		t.Fatal(err)
	}
	f, _ := d.GetFinding(rec.FindingID)
	if f.Qualification != QualificationSealed || f.Status != FindingSealed {
		t.Fatalf("low-value verified report must be sealed, got qual=%q status=%q", f.Qualification, f.Status)
	}
}

// One-time backfill classifies pre-existing findings from stored evidence.
func TestBackfillFindingQualificationClassifiesExistingRows(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("qual backfill", "legacy rows", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM settings WHERE key='qualification_backfill_v1'`)
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})
	// Legacy live key with no spend evidence -> sealed.
	legacyLive, err := d.AddFinding(tk.ID, 0, "ai_key_leak", "Legacy live key", "high", "live key without balance", "sk-proj-LegacyLiveKey1234567890AbCdEf", "w", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET status='confirmed', funnel_verdict='confirmed', verification_status='verified', qualification='unverified', value_tier='P0' WHERE id=$1`, legacyLive); err != nil {
		t.Fatal(err)
	}
	// Legacy verified high-value exposure -> qualified.
	legacyVuln, err := d.AddFinding(tk.ID, 0, "rce", "Legacy RCE", "critical", "rce proof", "command output", "w", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET status='confirmed', funnel_verdict='confirmed', verification_status='verified', poe_level=3, qualification='unverified', value_tier='P0' WHERE id=$1`, legacyVuln); err != nil {
		t.Fatal(err)
	}
	_, _ = d.Exec(`DELETE FROM settings WHERE key='qualification_backfill_v1'`)
	if err := d.BackfillFindingQualification(context.Background()); err != nil {
		t.Fatal(err)
	}
	f1, _ := d.GetFinding(legacyLive)
	if f1 == nil || f1.Qualification != QualificationSealed || f1.Status != FindingSealed {
		t.Fatalf("legacy live key should be sealed, got %+v", f1)
	}
	f2, _ := d.GetFinding(legacyVuln)
	if f2 == nil || f2.Qualification != QualificationQualified {
		t.Fatalf("legacy verified RCE should be qualified, got %+v", f2)
	}
}
