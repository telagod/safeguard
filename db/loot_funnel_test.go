package db

import (
	"testing"

	"github.com/telagod/safeguard/verifier"
)

func TestBuildLootFunnelClassificationDedupAndFiltering(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("loot funnel test task", "hunt AI keys and SQLi", TaskCreateOptions{
		EngagementMode: ModeHunt,
	})
	if err != nil {
		t.Fatalf("CreateTaskWithOptions: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tk.ID)
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})

	gemKey := "AIzaSyK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"
	claudeKey := "sk-ant-api03-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD"
	openAIKey := "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"
	azureKey := "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d"
	orKey := "sk-or-v1-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d11223344"
	ghKey := "ghp_k9M3pQ7vR2nL8wZ4xC6bN1mK5jH3gF9dS2"
	awsKey := "AKIAK9MP4QR8WX2VN7BZ"
	saJSON := `{"type":"service_account","project_id":"vertex-prod","client_email":"ai@vertex-prod.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQCtest\n-----END PRIVATE KEY-----\n"}`

	insertF := func(vuln, name, sev, summary, evidence string) int64 {
		t.Helper()
		id, err := d.AddFinding(tk.ID, 0, vuln, name, sev, summary, evidence, "w-test", nil)
		if err != nil {
			t.Fatalf("AddFinding %s: %v", name, err)
		}
		return id
	}

	// 1. Live Google AI Studio key + duplicate unverified finding sharing the same key.
	fGemLive := insertF("ai_key_leak", "AI Studio key in app.js", "high", "Exposed Gemini key", "const k = '"+gemKey+"' at https://app.demo.test/app.js")
	fGemDup := insertF("ai_key_leak", "Duplicate Gemini key in main.js", "medium", "Duplicate key", gemKey)
	if _, err := d.RecordVerificationOutcome(fGemLive, tk.ID, verifier.Outcome{
		VerifierKey: "gemini_key",
		GateStage:   2,
		Verdict:     verifier.VerdictConfirmed,
		Liveness:    verifier.LivenessLive,
		ValueTier:   "P0",
		Provider:    "aistudio",
		Summary:     "Live Google AI Studio key",
		Metadata:    map[string]any{"quota_note": "38 models · live"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	// 2. AWS STS upgraded to Bedrock + GCP SA upgraded to Vertex AI.
	fBedrock := insertF("cloud_iam_leak", "AWS IAM key", "high", "AWS credentials leaked", "AWS_ACCESS_KEY_ID="+awsKey+" https://s3.demo.test")
	if _, err := d.RecordVerificationOutcome(fBedrock, tk.ID, verifier.Outcome{
		VerifierKey: "aws_sts_identity",
		GateStage:   2,
		Verdict:     verifier.VerdictConfirmed,
		Liveness:    verifier.LivenessLive,
		ValueTier:   "P0",
		Provider:    "aws_bedrock",
		Summary:     "Live AWS Bedrock access",
		Metadata:    map[string]any{"quota_note": "Bedrock · 24 models"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	fVertex := insertF("cloud_iam_leak", "GCP SA JSON", "critical", "Service account leaked", saJSON)
	if _, err := d.RecordVerificationOutcome(fVertex, tk.ID, verifier.Outcome{
		VerifierKey: "gcp_service_account",
		GateStage:   2,
		Verdict:     verifier.VerdictConfirmed,
		Liveness:    verifier.LivenessLive,
		ValueTier:   "P0",
		Provider:    "vertex_ai",
		Summary:     "Live GCP Vertex AI SA",
		Metadata:    map[string]any{"quota_note": "Vertex AI · vertex-prod"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	// 3. Multi-secret finding splitting into claude + openai + azure_openai + openrouter (Claude confirmed via sha16, siblings unverified).
	fBundle := insertF("ai_key_leak", "Multi-provider env dump", "high", "Multiple LLM keys",
		"ANTHROPIC_API_KEY="+claudeKey+"\nOPENAI_API_KEY="+openAIKey+"\nOPENROUTER_API_KEY="+orKey+"\nhttps://acme-ai.openai.azure.com AZURE_OPENAI_API_KEY="+azureKey)
	if _, err := d.RecordVerificationOutcome(fBundle, tk.ID, verifier.Outcome{
		VerifierKey: "anthropic_key",
		GateStage:   2,
		Verdict:     verifier.VerdictConfirmed,
		Liveness:    verifier.LivenessLive,
		ValueTier:   "P0",
		Provider:    "anthropic",
		Summary:     "Live Anthropic Claude key",
		Metadata: map[string]any{
			"quota_note":            "messages live",
			"verified_secret_sha16": verifier.SecretSHA16(claudeKey),
		},
	}, ""); err != nil {
		t.Fatal(err)
	}

	// 4. GitHub PAT (rejected/revoked), Redis unauth (unverified), SQLi (confirmed/observed via status).
	fGH := insertF("cloud_iam_leak", "Revoked GitHub PAT", "medium", "Old PAT in CI log", ghKey)
	if _, err := d.RecordVerificationOutcome(fGH, tk.ID, verifier.Outcome{
		VerifierKey: "github_pat",
		GateStage:   2,
		Verdict:     verifier.VerdictRejected,
		Liveness:    verifier.LivenessRevoked,
		ValueTier:   "P3",
		Provider:    "github",
		Summary:     "GitHub token revoked (HTTP 401)",
	}, ""); err != nil {
		t.Fatal(err)
	}
	insertF("unauth_access", "Unauth Redis on 6379", "high", "Open Redis port", "redis://cache.demo.test:6379")
	fSQLi := insertF("sqli", "Order endpoint SQLi", "critical", "Union SQLi", "https://api.demo.test/orders?id=1")
	_, _ = d.Exec(`UPDATE findings SET status='confirmed' WHERE id=$1`, fSQLi)

	// 5. Dead/checkpoint findings that MUST be excluded as noise (even with high severity).
	insertF("ai_key_leak", "Sweep checkpoint: 0 live keys remaining", "medium", "Enumeration complete", "checkpoint")
	insertF("ai_key_leak", "All 4 Gemini keys dead", "high", "Maps-only or revoked", "AIzaSyZ9kL4mP7qR2wX8vN3bZ5cY1nT6hJ9fD")

	// Query full funnel.
	resp, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all"})
	if err != nil {
		t.Fatalf("BuildLootFunnel: %v", err)
	}
	if resp.Summary.TotalFindings != 10 {
		t.Fatalf("expected 10 total findings, got %+v", resp.Summary)
	}
	if resp.Summary.ExcludedNoise != 2 {
		t.Fatalf("expected 2 excluded noise findings, got %+v", resp.Summary)
	}
	if resp.Summary.VerifiedLive != 4 {
		t.Fatalf("expected 4 verified live items (aistudio, bedrock, vertex, claude), got %+v", resp.Summary)
	}
	if resp.Summary.Observed != 1 || resp.Summary.RejectedDead != 1 || resp.Summary.Unverified != 4 {
		t.Fatalf("unexpected funnel breakdown: %+v", resp.Summary)
	}

	// Verify AI Keys category contains all expected vendor buckets and deduped Gemini finding IDs.
	var aiCat *LootCategoryBucket
	for i := range resp.Categories {
		if resp.Categories[i].Category == FindingCatAILLMKeys {
			aiCat = &resp.Categories[i]
			break
		}
	}
	if aiCat == nil {
		t.Fatalf("missing %s category bucket: %+v", FindingCatAILLMKeys, resp.Categories)
	}
	provSet := map[string]int{}
	for _, p := range aiCat.Providers {
		provSet[p.Provider] = p.Total
	}
	for _, want := range []string{"aistudio", "vertex_ai", "aws_bedrock", "claude", "openai", "azure_openai", "openrouter"} {
		if provSet[want] == 0 {
			t.Fatalf("expected provider %q under ai_llm_keys, got providers=%v", want, provSet)
		}
	}

	// Confirm duplicate Gemini findings merged into one item referencing both fGemLive and fGemDup.
	foundMergedGem := false
	for _, it := range resp.Items {
		if it.SecretPlain == gemKey {
			foundMergedGem = true
			if it.Provider != "aistudio" || it.Liveness != "live" || len(it.FindingIDs) != 2 || (it.FindingIDs[0] != fGemDup && it.FindingIDs[1] != fGemDup) {
				t.Fatalf("expected merged live aistudio item with fGemDup=%d and fGemLive=%d, got %+v", fGemDup, fGemLive, it)
			}
			if it.VerifyCmd == "" || it.Metric != "38 models · live" {
				t.Fatalf("expected deterministic verify_cmd and concise metric, got %+v", it)
			}
		}
	}
	if !foundMergedGem {
		t.Fatal("missing merged Gemini item")
	}

	// Test filtered query: stage=usable, category=ai_llm_keys, provider=vertex_ai.
	vOnly, err := d.BuildLootFunnel(LootFunnelFilter{
		TaskID:   tk.ID,
		Stage:    "usable",
		Category: FindingCatAILLMKeys,
		Provider: "vertex_ai",
	})
	if err != nil {
		t.Fatalf("BuildLootFunnel filtered: %v", err)
	}
	if len(vOnly.Items) != 1 || vOnly.Items[0].Provider != "vertex_ai" || vOnly.Items[0].Category != FindingCatAILLMKeys {
		t.Fatalf("expected 1 vertex_ai item, got %+v", vOnly.Items)
	}
}
