package store

import "testing"

func TestClassifyByFieldsFineGrained(t *testing.T) {
	cases := []struct {
		name   string
		coarse string
		liv    string
		code   int
		sum    string
		want   string
	}{
		{"401 revoked", "invalid", "revoked", 401, "API key not valid", ClassRevoked},
		{"403 service disabled", "live", "limited", 403, "Agent Platform API has not been used ... permission_denied", ClassPermissionDenied403},
		{"vertex 403 restricted", "live", "limited", 403, "Vertex AI key authenticated but API/permission restricted", ClassPermissionDenied403},
		{"aistudio 403 maps-only", "invalid", "revoked", 403, "Google AI Studio key invalid/Maps-only/rejected (HTTP 403)", ClassRevoked},
		{"429 rate limit", "live", "limited", 429, "Google AI Studio key rate-limited on /models (HTTP 429)", ClassRateLimited},
		{"region 400", "live", "limited", 400, "User location is not supported", ClassRegionBlocked},
		{"402 billing", "invalid", "exhausted", 402, "insufficient_quota billing", ClassBillingDepleted},
		{"timeout", "error", "unreachable", 0, "dial tcp timeout", ClassNetworkError},
		{"live 200", "live", "live", 200, "Live OpenAI key", ClassLive},
		{"openai chat 200 callable", "live", "live", 200, "Live OpenAI key confirmed (3 models, gpt chat 200)", ClassLiveCallable},
		{"aistudio generatecontent 200", "live", "live", 200, "Live Google AI Studio key (50 models, gemini generateContent 200)", ClassLiveCallable},
		{"oauth invalid_grant", "invalid", "revoked", 400, "Google OAuth refresh token invalid/revoked (HTTP 400)", ClassOAuthRevoked},
		{"gcp sa parse failure", "unverified", "unverified", 0, "Failed to parse GCP service account JSON: unexpected end of JSON", ClassMalformedSecret},
		{"aws missing secret", "unverified", "unverified", 0, "AWS AccessKeyId found without companion SecretAccessKey; cannot verify STS signature", ClassIncompletePair},
		{"no verifier pack", "unverified", "unverified", 0, "No matching Stage-2 verifier pack for this finding context", ClassUnsupportedVerifier},
		{"compliance skip", "unverified", "", 0, "已跳过外网判活（目标属于强制合规封禁域名）", ClassProxyBlocked},
		{"generic 403 no permission text", "invalid", "revoked", 403, "Forbidden", ClassRevoked},
		{"500 server error", "error", "error", 503, "upstream unavailable", ClassServerError},
		{"models ok quota probe 402", "live", "limited", 200, "Google AI Studio /models succeeded (50 models; quota probe HTTP 402)", ClassBillingDepleted},
		{"models ok quota probe 429", "live", "limited", 200, "Google AI Studio /models succeeded (50 models; quota probe HTTP 429)", ClassQuotaLimited},
	}
	for _, tc := range cases {
		got := ClassifyByFields(tc.coarse, tc.liv, tc.code, tc.sum, "")
		if got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
	cls, code := InferStatusClass("live", "HTTP 429 · Google AI Studio key rate-limited · liveness=limited")
	if code != 429 || cls != ClassRateLimited {
		t.Fatalf("InferStatusClass got %s %d", cls, code)
	}
	// Groups cover every canonical class exactly once.
	seen := map[string]int{}
	for _, g := range []string{CredGroupAvailable, CredGroupPending, CredGroupDead} {
		for _, cls := range ClassesForGroup(g) {
			seen[cls]++
			if GroupForClass(cls) != g {
				t.Errorf("GroupForClass(%s)=%s want %s", cls, GroupForClass(cls), g)
			}
		}
	}
	if len(seen) != 16 {
		t.Errorf("expected 16 canonical classes, got %d: %v", len(seen), seen)
	}
	for cls, n := range seen {
		if n != 1 {
			t.Errorf("class %s appears in %d groups", cls, n)
		}
	}
}

func TestCredentialIdentityAndCategory(t *testing.T) {
	sa := `{"type":"service_account","project_id":"demo-proj","private_key_id":"abc","private_key":"-----BEGIN PRIVATE KEY-----\nMII...\n-----END PRIVATE KEY-----\n","client_email":"bot@demo-proj.iam.gserviceaccount.com"}`
	if got := CredentialIdentityHint(sa, "gcp_iam", "gcp_service_account"); got != "bot@demo-proj.iam.gserviceaccount.com · demo-proj" {
		t.Errorf("SA hint = %q", got)
	}
	if got := CredentialIdentityHint("AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ123456", "aistudio", "gemini"); got != "…123456" {
		t.Errorf("key hint = %q", got)
	}
	if got := CredentialIdentityHint("AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ123456", "aistudio", "gemini"); got == "" {
		t.Errorf("key hint empty")
	}
	if hint := CredentialIdentityHint(sa, "gcp_iam", "gcp_service_account"); hint == "" || containsPriv(hint) {
		t.Errorf("hint leaked private key: %q", hint)
	}
	cases := [][3]string{
		{"aistudio", "gemini", CredCatLLMKey},
		{"openai", "api_key", CredCatLLMKey},
		{"openrouter", "api_key", CredCatLLMKey},
		{"gcp_iam", "gcp_service_account", CredCatCloudIAM},
		{"aws_iam", "aws_access_key", CredCatCloudIAM},
		{"google_oauth", "google_oauth", CredCatOAuth},
		{"github", "github_pat", CredCatDevPlatform},
		{"stripe", "stripe_key", CredCatDevPlatform},
		{"n8n", "n8n", CredCatAppSaaS},
		{"unknownvendor", "weird", CredCatOther},
	}
	for _, tc := range cases {
		if got := DeriveCredentialCategory(tc[0], tc[1]); got != tc[2] {
			t.Errorf("DeriveCredentialCategory(%s,%s)=%s want %s", tc[0], tc[1], got, tc[2])
		}
	}
	if got, _ := CoarseFromClass(ClassOAuthRevoked); got != "invalid" {
		t.Errorf("CoarseFromClass(oauth_revoked)=%s", got)
	}
	if got, _ := CoarseFromClass(ClassMalformedSecret); got != "unverified" {
		t.Errorf("CoarseFromClass(malformed_secret)=%s", got)
	}
	if got := GroupCounts(map[string]int{ClassLive: 2, ClassRevoked: 3, ClassMalformedSecret: 1}); got[CredGroupAvailable] != 2 || got[CredGroupDead] != 4 || got[CredGroupPending] != 0 {
		t.Errorf("GroupCounts = %v", got)
	}
}

func containsPriv(s string) bool {
	return len(s) > 0 && (contains(s, "PRIVATE KEY") || contains(s, "MII"))
}
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
