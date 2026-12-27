package db

import (
	"fmt"
	"slices"
	"testing"

	"github.com/telagod/safeguard/verifier"
)

func TestLooksMaskedSecretText(t *testing.T) {
	for _, s := range []string{
		`curl -H "api-key: <fe4893…fa09>"`,
		`curl -H "Authorization: Bearer sk-proj-…EgQA"`,
		`curl -H "Authorization: Bearer sk-pro…EgQA"`,
		`curl -H "Authorization: Bearer ****"`,
		`curl -H "api-key: __masked__"`,
		`curl -H "api-key: [REDACTED]"`,
		`curl -H "api-key: feb92969…db05"`,
	} {
		if !LooksMaskedSecretText(s) {
			t.Errorf("LooksMaskedSecretText(%q) = false, want true", s)
		}
	}
	for _, s := range []string{
		`curl -sS https://api.openai.com/v1/models -H "Authorization: Bearer sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"`,
		`curl -sS https://api.openai.com/v1/chat/completions`,
	} {
		if LooksMaskedSecretText(s) {
			t.Errorf("LooksMaskedSecretText(%q) = true, want false", s)
		}
	}
}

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
		Metadata:    map[string]any{"quota_note": "38 models · live", "spend_capacity_usd": 40.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "chat 200"},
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
		Metadata:    map[string]any{"quota_note": "Bedrock · 24 models", "spend_capacity_usd": 120.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "converse 200"},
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
		Metadata:    map[string]any{"quota_note": "Vertex AI · vertex-prod", "spend_capacity_usd": 300.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "generateContent 200"},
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
			"spend_capacity_usd":    60.0,
			"spend_capacity_known":  true,
			"model_callable":        true,
			"model_evidence":        "messages 200",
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

	// Test FindingID filter on a duplicate sibling finding: retains merged live state from fGemLive.
	byDupFinding, err := d.BuildLootFunnel(LootFunnelFilter{
		FindingID: fGemDup,
		Stage:     "all",
	})
	if err != nil {
		t.Fatalf("BuildLootFunnel(FindingID=%d): %v", fGemDup, err)
	}
	if len(byDupFinding.Items) != 1 || byDupFinding.Items[0].SecretPlain != gemKey || byDupFinding.Items[0].Liveness != "live" || !slices.Contains(byDupFinding.Items[0].FindingIDs, fGemDup) {
		t.Fatalf("expected merged live item for sibling finding %d, got %+v", fGemDup, byDupFinding.Items)
	}

	// Test Query matching secret_sha16 and secondary finding ID (#fGemDup).
	gemSHA16 := verifier.SecretSHA16(gemKey)
	bySHA, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all", Query: gemSHA16})
	if err != nil || len(bySHA.Items) != 1 || bySHA.Items[0].SecretSHA16 != gemSHA16 {
		t.Fatalf("expected Query=%q to match gem item, got %+v err=%v", gemSHA16, bySHA, err)
	}
	bySecID, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all", Query: fmt.Sprintf("#%d", fGemDup)})
	if err != nil || len(bySecID.Items) != 1 || bySecID.Items[0].SecretSHA16 != gemSHA16 {
		t.Fatalf("expected Query=#%d to match merged gem item, got %+v err=%v", fGemDup, bySecID, err)
	}
}

func TestRecordLootKeyVerificationPerKeyAnnotations(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("per-key loot verification test", "verify keys independently", TaskCreateOptions{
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

	k1 := "sk-proj-M3pQ9rT2vN7bZ5cY1nW8xK4jH6fD0sA"
	k2 := "sk-ant-api03-M3pQ9rT2vN7bZ5cY1nW8xK4jH6fD"
	sha1 := verifier.SecretSHA16(k1)
	sha2 := verifier.SecretSHA16(k2)

	fid, err := d.AddFinding(
		tk.ID, 0, "ai_key_leak", "Multi-key config dump", "high",
		"Exposed OpenAI and Claude keys",
		"OPENAI_API_KEY="+k1+"\nANTHROPIC_API_KEY="+k2+"\nhttps://app.demo.test/.env",
		"w-test", nil,
	)
	if err != nil {
		t.Fatalf("AddFinding: %v", err)
	}

	updated1, err := d.RecordLootKeyVerification(fid, KeyVerificationRecord{
		KeyID:              sha1,
		Provider:           "openai",
		Category:           FindingCatAILLMKeys,
		Liveness:           "live",
		ValueTier:          "P0",
		BillingTier:        "Pay-as-you-go · Tier 2 (RPM=500)",
		ActualConcurrency:  "5/5 OK · avg 190ms",
		ActualRequest:      "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		ActualResponse:     "HTTP 200 · model=gpt-4o-mini · x-ratelimit-limit-requests=500",
		VerifyCmd:          "curl -sS https://api.openai.com/v1/models -H 'Authorization: Bearer " + k1 + "'",
		ModelsSummary:      "gpt-4o + o3",
		ConversationID:     77,
		SpendCapacityUSD:   50.0,
		SpendCapacityKnown: true,
		SpendEvidence:      "$50 credit",
	})
	if err != nil {
		t.Fatalf("RecordLootKeyVerification(k1): %v", err)
	}
	if updated1.FunnelVerdict != "confirmed" || updated1.ValueTier != "P0" {
		t.Fatalf("unexpected finding state after k1: verdict=%q tier=%q", updated1.FunnelVerdict, updated1.ValueTier)
	}

	// Recording a revoked sibling key on the same finding must NOT downgrade k1
	// or overwrite finding-level billing_tier / actual_concurrency / actual_request.
	updated2, err := d.RecordLootKeyVerification(fid, KeyVerificationRecord{
		KeyID:             sha2,
		Provider:          "claude",
		Category:          FindingCatAILLMKeys,
		Liveness:          "revoked",
		ValueTier:         "P3",
		BillingTier:       "Invalid / Revoked (HTTP 401)",
		ActualConcurrency: "0/0 (revoked)",
		ActualRequest:     "POST https://api.anthropic.com/v1/messages -> HTTP 401",
		ActualResponse:    "HTTP 401 authentication_error: invalid x-api-key",
		ConversationID:    78,
	})
	if err != nil {
		t.Fatalf("RecordLootKeyVerification(k2): %v", err)
	}
	if updated2.FunnelVerdict != "confirmed" || updated2.ValueTier != "P0" {
		t.Fatalf("revoked sibling downgraded finding: verdict=%q tier=%q", updated2.FunnelVerdict, updated2.ValueTier)
	}
	if gotBT, _ := updated2.IntelMeta["billing_tier"].(string); gotBT != "Pay-as-you-go · Tier 2 (RPM=500)" {
		t.Fatalf("expected finding-level billing_tier to preserve k1, got %q", gotBT)
	}
	if gotAC, _ := updated2.IntelMeta["actual_concurrency"].(string); gotAC != "5/5 OK · avg 190ms" {
		t.Fatalf("expected finding-level actual_concurrency to preserve k1, got %q", gotAC)
	}
	if gotAR, _ := updated2.IntelMeta["actual_request"].(string); gotAR != "POST https://api.openai.com/v1/chat/completions -> HTTP 200" {
		t.Fatalf("expected finding-level actual_request to preserve k1, got %q", gotAR)
	}

	resp, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all"})
	if err != nil {
		t.Fatalf("BuildLootFunnel: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected 2 per-key funnel items, got %d (%+v)", len(resp.Items), resp.Items)
	}
	bySHA := map[string]LootFunnelItem{}
	for _, it := range resp.Items {
		bySHA[it.SecretSHA16] = it
	}
	got1, ok1 := bySHA[sha1]
	got2, ok2 := bySHA[sha2]
	if !ok1 || !ok2 {
		t.Fatalf("missing expected per-key items in %+v", bySHA)
	}
	if got1.Provider != "openai" || got1.Liveness != "live" || got1.Stage != "usable" || got1.ValueTier != "P0" ||
		got1.BillingTier != "Pay-as-you-go · Tier 2 (RPM=500)" ||
		got1.ActualConcurrency != "5/5 OK · avg 190ms" ||
		got1.ActualRequest != "POST https://api.openai.com/v1/chat/completions -> HTTP 200" ||
		got1.ActualResponse != "HTTP 200 · model=gpt-4o-mini · x-ratelimit-limit-requests=500" ||
		got1.VerifiedBy != "agent" || got1.AgentConvID != 77 {
		t.Fatalf("unexpected item1 annotations: %+v", got1)
	}
	if got2.Provider != "claude" || got2.Liveness != "revoked" || got2.Stage != "rejected" || got2.ValueTier != "P3" ||
		got2.BillingTier != "Invalid / Revoked (HTTP 401)" ||
		got2.ActualConcurrency != "0/0 (revoked)" ||
		got2.ActualRequest != "POST https://api.anthropic.com/v1/messages -> HTTP 401" ||
		got2.ActualResponse != "HTTP 401 authentication_error: invalid x-api-key" ||
		got2.VerifiedBy != "agent" || got2.AgentConvID != 78 {
		t.Fatalf("unexpected item2 annotations: %+v", got2)
	}
}

func TestLootFunnelSeparatesOfficialKeysFromSelfHostedGateways(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("loot origin separation test", "official key vs gateway key", TaskCreateOptions{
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

	officialKey := "AIzaSyK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"
	gatewayKey := "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123"
	ambiguousKey := "sk-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sGabc"
	officialSHA := verifier.SecretSHA16(officialKey)
	gatewaySHA := verifier.SecretSHA16(gatewayKey)

	fOfficial, err := d.AddFinding(tk.ID, 0, "ai_key_leak", "Official Gemini key", "high", "Live Gemini key", officialKey, "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RecordVerificationOutcome(fOfficial, tk.ID, verifier.Outcome{
		VerifierKey: "gemini_key", GateStage: 2, Verdict: verifier.VerdictConfirmed,
		Liveness: verifier.LivenessLive, ValueTier: "P0", Provider: "aistudio",
		Summary: "Live Google AI Studio key", RequestSummary: "GET https://generativelanguage.googleapis.com/v1beta/models",
		Metadata: map[string]any{"verified_secret_sha16": officialSHA, "quota_note": "38 models · live", "spend_capacity_usd": 40.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "generateContent 200"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	fGateway, err := d.AddFinding(tk.ID, 0, "secrets_config_leak", "LiteLLM gateway key leak", "medium",
		"LiteLLM 503 leaked LITELLM_API_KEY on http://82.70.72.49:4000", "LITELLM_API_KEY="+gatewayKey+" http://82.70.72.49:4000", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.RecordLootKeyVerificationWithRun(fGateway, KeyVerificationRecord{
		KeyID: gatewaySHA, Provider: "litellm", Category: FindingCatAILLMEndpoints, Origin: verifier.KeyOriginGateway,
		Liveness: "live", ValueTier: "P1", ActualRequest: "GET http://82.70.72.49:4000/v1/models -> HTTP 200",
		ModelsSummary: "7 models", VerifiedBy: "builtin", VerifierKey: "litellm_proxy_key",
	}); err != nil {
		t.Fatal(err)
	}

	fAmbiguous, err := d.AddFinding(tk.ID, 0, "ai_key_leak", "Opaque sk token", "low",
		"Token in bundle: "+ambiguousKey, ambiguousKey, "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RecordVerificationOutcome(fAmbiguous, tk.ID, verifier.Outcome{
		VerifierKey: "gate1", GateStage: 1, Verdict: verifier.VerdictInconclusive, Liveness: verifier.LivenessUnverified,
		ValueTier: "P2", Summary: "No matching Stage-2 verifier pack for this finding context",
	}, ""); err != nil {
		t.Fatal(err)
	}

	resp, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all"})
	if err != nil {
		t.Fatalf("BuildLootFunnel: %v", err)
	}
	bySHA := map[string]LootFunnelItem{}
	for _, it := range resp.Items {
		bySHA[it.SecretSHA16] = it
	}
	off, ok := bySHA[officialSHA]
	if !ok {
		t.Fatalf("official key missing from funnel: %+v", resp.Items)
	}
	if off.Category != FindingCatAILLMKeys || off.Provider != "aistudio" || off.Origin != verifier.KeyOriginOfficial || off.Liveness != "live" {
		t.Fatalf("unexpected official item: %+v", off)
	}
	gw, ok := bySHA[gatewaySHA]
	if !ok {
		t.Fatalf("gateway key missing from funnel: %+v", resp.Items)
	}
	if gw.Category != FindingCatAILLMEndpoints || gw.Provider != "litellm" || gw.Origin != verifier.KeyOriginGateway || gw.Liveness != "live" {
		t.Fatalf("gateway key must be in ai_llm_endpoints as gateway origin, got %+v", gw)
	}
	if amb, ok := bySHA[verifier.SecretSHA16(ambiguousKey)]; ok {
		if amb.Origin != verifier.KeyOriginUnknown || amb.Category == FindingCatAILLMKeys && amb.Provider == "openai" {
			t.Fatalf("ambiguous bare sk- token must not be classified as official openai: %+v", amb)
		}
	}
	if resp.Summary.OfficialKeys != 1 || resp.Summary.OfficialLive != 1 || resp.Summary.GatewayKeys != 1 {
		t.Fatalf("unexpected official/gateway summary counts: %+v", resp.Summary)
	}

	onlyOfficial, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all", Origin: verifier.KeyOriginOfficial})
	if err != nil || len(onlyOfficial.Items) != 1 || onlyOfficial.Items[0].SecretSHA16 != officialSHA {
		t.Fatalf("origin=official filter failed: items=%+v err=%v", onlyOfficial.Items, err)
	}
	onlyGateway, err := d.BuildLootFunnel(LootFunnelFilter{TaskID: tk.ID, Stage: "all", Origin: verifier.KeyOriginGateway})
	if err != nil || len(onlyGateway.Items) != 1 || onlyGateway.Items[0].SecretSHA16 != gatewaySHA {
		t.Fatalf("origin=gateway filter failed: items=%+v err=%v", onlyGateway.Items, err)
	}
}

func TestSanitizeLootBillingTierDropsNoiseAndGatewayBudgets(t *testing.T) {
	cases := []struct {
		raw, origin, want string
	}{
		{"未知 — 无密钥/无端点，无法观测余额、限流头或可用模型", "unknown", ""},
		{"无鉴权 · ACLsEnabled=false · ACLDefaultPolicy=allow · 无 token 即全量读写", "", ""},
		{"无计费(自托管 Ray 2.6.3 Dashboard · API 层零认证)", "infrastructure", ""},
		{"自建 LiteLLM 网关 · 虚拟 key 有效且无限制（spend=$0.00, max_budget=null）", "gateway", ""},
		{"Pay-as-you-go · Tier 2 (RPM=500)", "official", "Pay-as-you-go · Tier 2 (RPM=500)"},
		{"Invalid / Revoked (HTTP 401)", "official", "Invalid / Revoked (HTTP 401)"},
		{"免费/零额度账户 · 无剩余额度", "official", "Free Tier · Quota exhausted"},
		{"已轮换失效 / 无余额（官方 invalid_api_key）", "official", "已轮换失效 / 无余额（官方 invalid_api_key）"},
	}
	for _, tc := range cases {
		if got := sanitizeLootBillingTier(tc.raw, tc.origin); got != tc.want {
			t.Errorf("sanitizeLootBillingTier(%q, %q) = %q, want %q", tc.raw, tc.origin, got, tc.want)
		}
	}
}

func TestLegacyMislabeledGatewayKeyStaysGatewayInFunnelAndBriefing(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	tk, err := d.CreateTaskWithOptions("legacy gateway mislabel test", "gateway key", TaskCreateOptions{EngagementMode: ModeHunt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tk.ID)
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})
	gwKey := "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123"
	sha := verifier.SecretSHA16(gwKey)
	fid, err := d.AddFinding(tk.ID, 0, "credential_exposure",
		"LiteLLM gateway key leaked in 503 error",
		"high",
		"LiteLLM gateway http://82.70.72.51:4000 leaked a virtual key",
		"LITELLM_API_KEY="+gwKey+" http://82.70.72.51:4000",
		"w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy agent annotation that mislabeled the gateway key as official OpenAI.
	if _, err := d.RecordLootKeyVerification(fid, KeyVerificationRecord{
		KeyID: sha, Provider: "openai", Category: FindingCatAILLMKeys,
		Liveness: "revoked", ValueTier: "P3", BillingTier: "Invalid / Revoked (HTTP 401)",
		ActualRequest: "GET https://api.openai.com/v1/models -> HTTP 401", VerifiedBy: "agent",
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := d.BuildLootFunnel(LootFunnelFilter{FindingID: fid, Stage: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("expected 1 funnel item, got %+v", resp.Items)
	}
	it := resp.Items[0]
	if it.Category != FindingCatAILLMEndpoints || it.Provider != "litellm" || it.Origin != verifier.KeyOriginGateway {
		t.Fatalf("legacy mislabeled gateway key must remain gateway/endpoints, got %+v", it)
	}
	if it.Origin == verifier.KeyOriginGateway && it.BillingTier != "" {
		t.Fatalf("gateway key must not carry an official billing tier, got %q", it.BillingTier)
	}
	loot := ExtractDeterministicLootLang([]*DBFinding{{
		ID: fid, VulnClass: "credential_exposure", Name: "LiteLLM gateway key leaked in 503 error",
		Severity: "high", Status: FindingConfirmed, FunnelVerdict: "rejected",
		Summary: "LiteLLM gateway leaked virtual key", Evidence: "LITELLM_API_KEY=" + gwKey,
	}}, map[int64]*VerificationRun{}, map[int64][]FindingTrafficBinding{}, "zh-CN")
	if len(loot) != 0 {
		t.Fatalf("gateway key must not appear in official briefing loot, got %+v", loot)
	}
}
