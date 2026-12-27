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
			name:   "GCP service account JSON with Vertex context upgrades to vertex_ai",
			secret: `{"type":"service_account","project_id":"vertex-proj","private_key":"-----BEGIN PRIVATE KEY-----x-----END PRIVATE KEY-----"}`,
			kind:   "gcp_service_account", rawText: "Vertex AI service account JSON",
			wantProv: "vertex_ai", wantKind: "gcp_service_account", wantOrig: KeyOriginCloudIAM, wantCat: "ai-llm",
		},
		{
			name:   "Google OAuth authorized_user JSON with Vertex context",
			secret: `{"type":"authorized_user","client_id":"123.apps.googleusercontent.com","client_secret":"s","refresh_token":"1//0gABC"}`,
			kind:   "google_oauth", rawText: "aiplatform.googleapis.com authorized_user credential",
			wantProv: "vertex_ai", wantKind: "google_oauth", wantOrig: KeyOriginCloudIAM, wantCat: "ai-llm",
		},
		{
			name:   "AWS Bedrock API bearer key is official",
			secret: "ABSKQmVkcm9ja0FQSUtleTo5eEsybVA3cVI0dk44d1ozYlk2Y1QxaEo1ZkQwc0cyYUw5b1g3cE00blE4clQzdlc2eUIxY0U1aEowa0Qyc0Y=", kind: "aws_bedrock_api_key",
			rawText:  "AWS_BEARER_TOKEN_BEDROCK=ABSKQmVkcm9ja0FQSUtleTo5eEsybVA3cVI0dk44d1ozYlk2Y1QxaEo1ZkQwc0cyYUw5b1g3cE00blE4clQzdlc2eUIxY0U1aEowa0Qyc0Y=",
			wantProv: "aws_bedrock", wantKind: "aws_bedrock_api_key", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "AWS Bedrock short-lived bedrock-api-key token is official",
			secret: "bedrock-api-key-YmVkcm9jay5hbWF6b25hd3MuY29tP1gtQW16LURhdGU9MjAyNjEyMjdUMDAwMDAwWiZYLUFtei1FeHBpcmVzPTM2MDAmWC1BbXotU2lnbmF0dXJlPTl4SzJtUDdxUjR2Tjh3WjNiWTZjVDFoSjVmRDBzRzJhTDlvWDdwTTRuUThyVDN2VzZ5QjFjRTVoSjBrRDJzRg==", kind: "aws_bedrock_api_key",
			rawText:  "Authorization: Bearer bedrock-api-key-YmVkcm9jay5hbWF6b25hd3MuY29tP1gtQW16LURhdGU9MjAyNjEyMjdUMDAwMDAwWiZYLUFtei1FeHBpcmVzPTM2MDAmWC1BbXotU2lnbmF0dXJlPTl4SzJtUDdxUjR2Tjh3WjNiWTZjVDFoSjVmRDBzRzJhTDlvWDdwTTRuUThyVDN2VzZ5QjFjRTVoSjBrRDJzRg==",
			wantProv: "aws_bedrock", wantKind: "aws_bedrock_api_key", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "AWS Bedrock foundation-models endpoint classifies bare token as aws_bedrock",
			secret: "ABSKQmVkcm9ja0FQSUtleTo5eEsybVA3cVI0dk44d1ozYlk2Y1QxaEo1ZkQwc0cyYUw5b1g3cE00blE4clQzdlc2eUIxY0U1aEowa0Qyc0Y=", kind: "aws_bedrock_api_key",
			baseURL:  "https://bedrock.us-east-1.amazonaws.com",
			wantProv: "aws_bedrock", wantKind: "aws_bedrock_api_key", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "Vertex Express AQ key is official vertex_ai",
			secret: "AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4", kind: "vertex_express",
			rawText:  "VERTEX_API_KEY=AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4",
			wantProv: "vertex_ai", wantKind: "vertex_express", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "Google y29 access token is cloud IAM google_oauth",
			secret: "ya29.a0AfH6SMB9xK2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5hJ0kD2sF", kind: "google_access_token",
			wantProv: "google_oauth", wantKind: "google_access_token", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
		{
			name:   "Google OAuth client secret GOCSPX",
			secret: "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G2a", kind: "google_client_secret",
			wantProv: "google_oauth", wantKind: "google_client_secret", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
		{
			name:   "AWS Bedrock IAM access key keeps cloud IAM origin with bedrock provider",
			secret: "AKIAK9M3PQ7VR2NL8WZ3", kind: "aws_access_key",
			rawText:  "bedrock-runtime.us-east-1.amazonaws.com AWS_ACCESS_KEY_ID=AKIAK9M3PQ7VR2NL8WZ3",
			wantProv: "aws_bedrock", wantKind: "aws_access_key", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
		{
			name:   "Alibaba Cloud AccessKey pair",
			secret: "LTAI5t9K2mP7qR4vN8wZ3bY6", kind: "alibaba_cloud_aksk",
			wantProv: "alibaba_cloud", wantKind: "alibaba_access_key", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
		{
			name:   "Cerebras key prefix",
			secret: "csk-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2a", kind: "cerebras",
			wantProv: "cerebras", wantKind: "cerebras", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "NVIDIA NIM key prefix",
			secret: "nvapi-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL", kind: "nvidia",
			wantProv: "nvidia", wantKind: "nvidia", wantOrig: KeyOriginOfficial, wantCat: "ai-llm",
		},
		{
			name:   "Cloudflare API token label",
			secret: "cf9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL", kind: "cloudflare_token",
			wantProv: "cloudflare", wantKind: "cloudflare_token", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
		{
			name:   "DigitalOcean PAT prefix",
			secret: "dop_v1_00000000000000000000000000000000", kind: "digitalocean_token",
			wantProv: "digitalocean", wantKind: "digitalocean_token", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
		},
		{
			name:   "Alibaba Cloud LTAI AccessKeyId",
			secret: "LTAI5t9K2mP7qR4vN8wZ3bY6", kind: "alibaba_access_key",
			wantProv: "alibaba_cloud", wantKind: "alibaba_access_key", wantOrig: KeyOriginCloudIAM, wantCat: "cloud-iam",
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
