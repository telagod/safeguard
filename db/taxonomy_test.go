package db

import (
	"testing"
)

func TestTaxonomyCanonicalNormalizationAndRejection(t *testing.T) {
	if len(OrderedFindingCategories) != 8 {
		t.Fatalf("want 8 finding categories, got %d", len(OrderedFindingCategories))
	}
	if len(OrderedCanonicalVulnClasses) != 23 {
		t.Fatalf("want 23 canonical vulnclasses, got %d", len(OrderedCanonicalVulnClasses))
	}
	if len(OrderedCanonicalRiskAreas) != 24 {
		t.Fatalf("want 24 canonical risk areas, got %d", len(OrderedCanonicalRiskAreas))
	}

	for _, bad := range []string{
		"process",
		"wrapup",
		"tooling/environment",
		"credential-exposure (negative result — surface proven clean)",
		"coverage-verdict",
	} {
		if _, _, err := NormalizeToolVulnClass(bad, "note", "nothing found", ""); err == nil {
			t.Errorf("NormalizeToolVulnClass(%q) unexpectedly succeeded", bad)
		}
		if _, err := NormalizeToolRiskArea(bad); err == nil {
			t.Errorf("NormalizeToolRiskArea(%q) unexpectedly succeeded", bad)
		}
	}

	cases := []struct {
		raw, name, summary string
		wantVC, wantCat    string
	}{
		{"api-key-leak", "Live Google Gemini Key", "AIzaSyExampleKey", VulnAIKeyLeak, FindingCatAILLMKeys},
		{"SQLi", "Search SQLi", "UNION SELECT", VulnSQLi, FindingCatWebAPIVulns},
		{"AuthBypass", "Admin JWT none", "bypassed auth", VulnAuthBypass, FindingCatAuthRCETakeover},
		{"unauth_access", "Unauth Redis 6379", "redis info command", VulnUnauthAccess, FindingCatDataInfraUnauth},
		{"TEST", "Planner handoff fixture", "short test token", VulnMisconfiguration, FindingCatNetworkOther},
	}
	for _, tc := range cases {
		vc, cat, err := NormalizeToolVulnClass(tc.raw, tc.name, tc.summary, "")
		if err != nil {
			t.Fatalf("NormalizeToolVulnClass(%q): %v", tc.raw, err)
		}
		if vc != tc.wantVC || cat != tc.wantCat {
			t.Errorf("NormalizeToolVulnClass(%q) = (%s, %s), want (%s, %s)", tc.raw, vc, cat, tc.wantVC, tc.wantCat)
		}
	}

	if ra, err := NormalizeToolRiskArea("api_routes"); err != nil || ra != RiskAreaRouteDiscovery {
		t.Fatalf("NormalizeToolRiskArea(api_routes) = (%q, %v), want route_discovery", ra, err)
	}
	if _, err := NormalizeToolRiskArea("invented_weird_prose_category"); err == nil {
		t.Fatalf("expected unknown risk_area rejected")
	}
}

func TestSanitizeLegacyTaxonomyAndPresets(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	tk, err := d.CreateTaskWithOptions("taxonomy sanitize", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(tk.ID) }()

	f1, err := d.AddFinding(tk.ID, 0, "api-key-leak", "Gemini Key", "high", "AIzaSyDemo", "proof", "w", nil)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := d.AddFinding(tk.ID, 0, "process", "Sweep checkpoint", "low", "all live-verified dead", "none", "w", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Clear finding_category to simulate legacy pre-0036 rows.
	if _, err := d.Exec(`UPDATE findings SET finding_category='' WHERE id IN ($1,$2)`, f1, f2); err != nil {
		t.Fatal(err)
	}

	if err := d.Assets().RecordCoverage(tk.ID, CoverageEntry{Surface: "https://a.test/login", RiskArea: "SQLi", Outcome: OutcomeNoIssueFound, Evidence: "f1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Assets().RecordCoverage(tk.ID, CoverageEntry{Surface: "https://a.test/", RiskArea: "process", Outcome: OutcomeNoIssueFound, Evidence: "f2"}); err != nil {
		t.Fatal(err)
	}

	fUpd, cClean, err := SanitizeLegacyTaxonomy(d)
	if err != nil {
		t.Fatalf("SanitizeLegacyTaxonomy: %v", err)
	}
	if fUpd < 2 || cClean < 1 {
		t.Fatalf("SanitizeLegacyTaxonomy counts = (%d, %d), want >= (2, 1)", fUpd, cClean)
	}

	got1, err := d.GetFinding(f1)
	if err != nil || got1 == nil || got1.VulnClass != VulnAIKeyLeak || got1.FindingCategory != FindingCatAILLMKeys {
		t.Fatalf("sanitized f1 = %+v err=%v", got1, err)
	}
	got2, err := d.GetFinding(f2)
	if err != nil || got2 == nil || got2.Status != FindingIgnored {
		t.Fatalf("sanitized f2 = %+v err=%v", got2, err)
	}

	var procCount int
	if err := d.QueryRow(`SELECT COUNT(*) FROM coverage_ledger WHERE task_id=$1 AND risk_area='process'`, tk.ID).Scan(&procCount); err != nil {
		t.Fatal(err)
	}
	if procCount != 0 {
		t.Fatalf("garbage coverage row not cleaned: count=%d", procCount)
	}

	cats, err := d.EnsureBuiltinTaskCategories()
	if err != nil {
		t.Fatalf("EnsureBuiltinTaskCategories: %v", err)
	}
	if len(cats) < len(BuiltinTaskCategoryPresets) {
		t.Fatalf("want >= %d task categories, got %d", len(BuiltinTaskCategoryPresets), len(cats))
	}
}

func TestFindingCategoryDoesNotLeakNegatedAIKeyMentions(t *testing.T) {
	nacos := "Nacos 39.100.226.85:8848 鉴权关闭致匿名配置枚举与生产明文凭据批量泄露"
	nacosSummary := "匿名读取 4 份配置正文，明文泄露 MySQL/Redis/SMTP 凭据；4 份正文 grep 未命中官方 LLM key"
	if got := FindingCategoryForVulnClass(VulnSecretsConfigLeak, nacos, nacosSummary); got != FindingCatSecretsConfigLeak {
		t.Fatalf("negated AI key mention misclassified as %q, want %q", got, FindingCatSecretsConfigLeak)
	}
	if got := FindingCategoryForVulnClass(VulnCredentialExposure, "LiteLLM gateway key leak", "LITELLM_API_KEY=sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123 on http://82.70.72.49:4000"); got != FindingCatAILLMEndpoints {
		t.Fatalf("gateway key finding category = %q, want %q", got, FindingCatAILLMEndpoints)
	}
	if got := FindingCategoryForVulnClass(VulnCredentialExposure, "OpenAI key leak", "OPENAI_API_KEY=sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"); got != FindingCatAILLMKeys {
		t.Fatalf("official key finding category = %q, want %q", got, FindingCatAILLMKeys)
	}
	for _, tc := range []struct {
		name, summary string
	}{
		{"AWS Bedrock API key leak", "AWS_BEARER_TOKEN_BEDROCK=ABSKQmVkcm9ja0FQSUtleTo5eEsydXN0"},
		{"Vertex Express API key leak", "VERTEX_API_KEY=AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4"},
		{"Google AI Studio key leak", "GOOGLE_API_KEY=AIzaB9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG2kL"},
		{"NVIDIA NIM key leak", "NVIDIA_API_KEY=nvapi-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"},
	} {
		if got := FindingCategoryForVulnClass(VulnCredentialExposure, tc.name, tc.summary); got != FindingCatAILLMKeys {
			t.Fatalf("%s category = %q, want %q", tc.name, got, FindingCatAILLMKeys)
		}
	}
	if got := FindingCategoryForVulnClass(VulnCredentialExposure, "Cloudflare token leak", "CLOUDFLARE_API_TOKEN=9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"); got != FindingCatCloudIAMVCS {
		t.Fatalf("Cloudflare token leak category = %q, want %q", got, FindingCatCloudIAMVCS)
	}
}
