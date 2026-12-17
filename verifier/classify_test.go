package verifier

import (
	"testing"
)

func TestClassifySecretOfficialVsGateway(t *testing.T) {
	cases := []struct {
		name     string
		secret   string
		kind     string
		baseURL  string
		rawText  string
		wantProv string
		wantKind string
		wantOrig string
		wantCat  string
	}{
		{
			name:   "official OpenAI project prefix wins even in gateway finding",
			secret: "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", kind: "openai",
			baseURL: "http://82.70.72.49:4000", rawText: "LiteLLM gateway log leaked OPENAI_API_KEY=sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			wantProv: "openai", wantKind: "openai", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "sibling gateway label does not contaminate official key",
			secret: "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", kind: "openai",
			baseURL:  "http://127.0.0.1:4000",
			rawText:  "LITELLM_API_KEY=sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123\nOPENAI_API_KEY=sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			wantProv: "openai", wantKind: "openai", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "bare sk- with LiteLLM label and custom host is gateway",
			secret: "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123", kind: "openai",
			baseURL: "http://82.70.72.49:4000", rawText: "LiteLLM gateway 503 LITELLM_API_KEY=sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123",
			wantProv: "litellm", wantKind: "litellm", wantOrig: KeyOriginGateway, wantCat: "ai-llm",
		},
		{
			name:   "bare sk- with New-API endpoint is gateway new_api",
			secret: "sk-BhtqK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", kind: "openai",
			baseURL: "https://newapi.example.test", rawText: "New-API 网关泄露 NEW_API_KEY=sk-BhtqK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			wantProv: "new_api", wantKind: "new_api", wantOrig: KeyOriginGateway, wantCat: "ai-llm",
		},
		{
			name:   "bare sk- with official OpenAI label and host is official",
			secret: "sk-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sGabc", kind: "openai",
			baseURL: "https://api.openai.com", rawText: "OPENAI_API_KEY=sk-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sGabc api.openai.com",
			wantProv: "openai", wantKind: "openai", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "ambiguous bare sk- without official endpoint stays unknown",
			secret: "sk-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sGabc", kind: "openai",
			baseURL: "https://app.example.test", rawText: "const token = 'sk-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sGabc'",
			wantProv: "", wantKind: "openai_compatible", wantOrig: KeyOriginUnknown, wantCat: "ai-llm",
		},
		{
			name:   "official Gemini prefix",
			secret: "AIzaSyK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", kind: "gemini",
			rawText:  "AIzaSyK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			wantProv: "aistudio", wantKind: "gemini", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "Dify platform app key",
			secret: "app-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", kind: "",
			rawText:  "dify app key app-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			wantProv: "dify", wantKind: "dify", wantOrig: KeyOriginAgentPlatform, wantCat: "ai-llm",
		},
		{
			name:   "GCP service account JSON is cloud IAM",
			secret: `{"type":"service_account","project_id":"p","private_key":"-----BEGIN PRIVATE KEY-----x-----END PRIVATE KEY-----"}`,
			kind:   "gcp_service_account", rawText: `{"type":"service_account","project_id":"p"}`,
			wantProv: "gcp_iam", wantKind: "gcp_service_account", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
		{
			name:   "GitHub PAT is cloud IAM",
			secret: "ghp_K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", kind: "github_pat",
			rawText:  "ghp_K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
			wantProv: "github", wantKind: "github_pat", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifySecret(tc.secret, tc.kind, tc.baseURL, tc.rawText)
			if got.Provider != tc.wantProv || got.Kind != tc.wantKind || got.Origin != tc.wantOrig || got.Category != tc.wantCat {
				t.Fatalf("ClassifySecret() = %+v, want provider=%q kind=%q origin=%q category=%q",
					got, tc.wantProv, tc.wantKind, tc.wantOrig, tc.wantCat)
			}
		})
	}
}

func TestSelectBuiltinVerifierNeverVerifiesGatewayAsOfficial(t *testing.T) {
	gateway := CandidateContext{
		Secret: "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123", SecretKind: "openai",
		BaseURL: "http://82.70.72.49:4000", TargetHost: "82.70.72.49",
		RawText: "LiteLLM gateway key LITELLM_API_KEY=sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123 http://82.70.72.49:4000",
	}
	if key := SelectBuiltinVerifier(gateway, nil); key != "" {
		t.Fatalf("gateway key must not select builtin official verifier, got %q", key)
	}
	official := CandidateContext{
		Secret: "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", SecretKind: "openai",
		BaseURL: "https://api.openai.com", RawText: "OPENAI_API_KEY=sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG",
	}
	if key := SelectBuiltinVerifier(official, nil); key != "openai_key" {
		t.Fatalf("official OpenAI key should select openai_key, got %q", key)
	}
	ambiguous := CandidateContext{
		Secret: "sk-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sGabc", SecretKind: "openai",
		BaseURL: "https://app.example.test", RawText: "const k='sk-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sGabc'",
	}
	if key := SelectBuiltinVerifier(ambiguous, nil); key != "" {
		t.Fatalf("ambiguous bare sk- token must not select openai_key, got %q", key)
	}
}
