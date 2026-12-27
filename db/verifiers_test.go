package db

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/verifier"
)

func TestVerifiersAndFunnelPersistence(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	// Ensure sealed key env is active so custom verifier YAML is encrypted at rest.
	t.Setenv(secretKeyEnv, base64.StdEncoding.EncodeToString(testSecretKey))
	if err := d.InitSecrets(t.TempDir()); err != nil {
		t.Fatal(err)
	}

	const customKey = "t_custom_yaml_verifier"
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM verification_runs WHERE verifier_key IN ($1, 'openai_key', 'gate1')`, customKey)
		_, _ = d.Exec(`DELETE FROM verifiers WHERE key = $1`, customKey)
		_, _ = d.Exec(`DELETE FROM findings WHERE name LIKE 't-funnel-%'`)
		d.Close()
	})

	if err := d.SeedVerifiers(); err != nil {
		t.Fatalf("SeedVerifiers: %v", err)
	}
	list, err := d.ListVerifiers("", false)
	if err != nil {
		t.Fatalf("ListVerifiers: %v", err)
	}
	if len(list) < len(verifier.BuiltinVerifiers)+8 {
		t.Fatalf("expected >= %d seeded verifiers, got %d", len(verifier.BuiltinVerifiers)+8, len(list))
	}

	// Custom YAML verifier must encrypt yaml_body at rest (builtin=false).
	const rawYAML = `id: t_custom_yaml_verifier
name: Custom Test Verifier
domain: general
matchers:
  - target_contains: ["healthz"]
steps:
  - method: GET
    path: /healthz
    expect:
      status: [200]
      body_contains: ["ok"]
`
	saved := &VerifierRow{
		Key:         customKey,
		Name:        "Custom Test Verifier",
		Category:    "general",
		YAMLBody:    rawYAML,
		Enabled:     true,
		TimeoutMS:   3500,
		Description: "test custom yaml",
	}
	if err := d.SaveCustomVerifier(saved); err != nil {
		t.Fatalf("SaveCustomVerifier: %v", err)
	}
	if saved.YAMLBody != rawYAML || saved.Builtin || saved.ID <= 0 {
		t.Fatalf("unexpected saved verifier: %+v", saved)
	}

	var storedRaw string
	if err := d.QueryRow(`SELECT yaml_body FROM verifiers WHERE key=$1`, customKey).Scan(&storedRaw); err != nil {
		t.Fatal(err)
	}
	if !isEncrypted(storedRaw) || strings.Contains(storedRaw, "/healthz") {
		t.Fatalf("custom yaml_body must be enc:v1: ciphertext in DB, got %q", storedRaw)
	}
	gotV, err := d.GetVerifier(customKey)
	if err != nil || gotV == nil || gotV.YAMLBody != rawYAML {
		t.Fatalf("GetVerifier plaintext mismatch: %+v err=%v", gotV, err)
	}

	// Builtin verifiers cannot be deleted.
	if err := d.DeleteCustomVerifier("openai_key"); err == nil {
		t.Fatal("expected error deleting builtin verifier")
	}

	// Create two findings and record funnel verification outcomes.
	var f1ID, f2ID int64
	if err := d.QueryRow(`INSERT INTO findings(vulnclass, name, severity, summary, evidence, worker) VALUES ('secret', 't-funnel-f1', 'high', 'sk-proj-test', 'https://api.example.com', 'w') RETURNING id`).Scan(&f1ID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO findings(vulnclass, name, severity, summary, evidence, worker) VALUES ('config', 't-funnel-f2', 'low', 'maybe issue', 'placeholder', 'w') RETURNING id`).Scan(&f2ID); err != nil {
		t.Fatal(err)
	}

	// Insert synthetic traffic snapshot so FK on evidence_snapshot_id is satisfied.
	snapID := "funnel:test-snap-" + time.Now().Format("150405.000000")
	if _, err := d.Exec(`
		INSERT INTO traffic_evidence_snapshots(id, source_traffic_id, captured_at, url, method, status, req_head, resp_head, req_hash, resp_hash, req_len, resp_len)
		VALUES ($1, 'funnel:test', $2, 'https://api.example.com/v1/models', 'GET', 200, '', '', $3, $3, 0, 2)
		ON CONFLICT(id) DO NOTHING`, snapID, time.Now().UnixMilli(), strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM traffic_evidence_snapshots WHERE id=$1`, snapID) })

	run1, err := d.RecordVerificationOutcome(f1ID, 0, verifier.Outcome{
		VerifierKey:     "openai_key",
		GateStage:       2,
		Verdict:         verifier.VerdictConfirmed,
		Liveness:        verifier.LivenessLive,
		ValueTier:       "P0",
		Provider:        "OpenAI",
		Summary:         "Live OpenAI project key verified (models=12)",
		RequestSummary:  "GET https://api.openai.com/v1/models",
		ResponseStatus:  200,
		ResponseExcerpt: `{"data":[]}`,
		DurationMS:      42,
		Metadata:        map[string]any{"models": 12, "spend_capacity_usd": 25.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "chat 200"},
	}, snapID)
	if err != nil {
		t.Fatalf("RecordVerificationOutcome confirmed: %v", err)
	}
	if run1.ID <= 0 || run1.Verdict != "confirmed" {
		t.Fatalf("unexpected run1: %+v", run1)
	}

	if _, err := d.RecordVerificationOutcome(f2ID, 0, verifier.Outcome{
		VerifierKey: "gate1",
		GateStage:   1,
		Verdict:     verifier.VerdictRejected,
		Summary:     "placeholder string matched gate1 reject",
	}, ""); err != nil {
		t.Fatalf("RecordVerificationOutcome rejected: %v", err)
	}

	gotF1, err := d.GetFinding(f1ID)
	if err != nil || gotF1 == nil {
		t.Fatalf("GetFinding f1: %v", err)
	}
	if gotF1.FunnelVerdict != "confirmed" || gotF1.ValueTier != "P0" || gotF1.FunnelStage != 3 || gotF1.PoELevel < 3 || gotF1.Status != "confirmed" || gotF1.VerificationStatus != "verified" || gotF1.VerifiedAt == nil {
		t.Fatalf("unexpected f1 funnel state: %+v", gotF1)
	}

	gotF2, err := d.GetFinding(f2ID)
	if err != nil || gotF2 == nil {
		t.Fatalf("GetFinding f2: %v", err)
	}
	if gotF2.FunnelVerdict != "rejected" || gotF2.FunnelStage != -1 || gotF2.Status != "false_positive" {
		t.Fatalf("unexpected f2 funnel state: %+v", gotF2)
	}

	page, total, err := d.ListFindingsPage(FindingFilter{FunnelVerdict: "confirmed", ValueTier: "P0", Query: "t-funnel-f1"}, 1, 10)
	if err != nil || total != 1 || len(page) != 1 || page[0].ID != f1ID {
		t.Fatalf("ListFindingsPage funnel filter failed: len=%d total=%d err=%v", len(page), total, err)
	}

	runs, err := d.ListVerificationRuns(0, f1ID, "", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListVerificationRuns: len=%d err=%v", len(runs), err)
	}

	// Test ListSweepCandidateFindingIDs with >= 10 args ($1+$2 or limit handling).
	cands, err := d.ListSweepCandidateFindingIDs(0, true, 15)
	if err != nil {
		t.Fatalf("ListSweepCandidateFindingIDs: %v", err)
	}
	_ = cands

	if err := d.DeleteCustomVerifier(customKey); err != nil {
		t.Fatalf("DeleteCustomVerifier custom: %v", err)
	}
	if gone, err := d.GetVerifier(customKey); err != nil || gone != nil {
		t.Fatalf("expected custom verifier deleted, got %+v err=%v", gone, err)
	}
}
