package verifier

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGate1RejectsPlaceholdersAndExtractsRealCandidates(t *testing.T) {
	bad := EvaluateGate1(1, 1, 0, "secret", "Leaked Key", "Found API key", "OPENAI_API_KEY=sk-test-1234567890abcdef", "")
	if bad.Pass || bad.Code != "placeholder_secret" {
		t.Fatalf("expected Gate1 placeholder reject, got %+v", bad)
	}

	masked := EvaluateGate1(2, 1, 0, "secret", "Leaked Key", "Found masked key", "token=ghp_abc123***xyz987654321", "")
	if masked.Pass || masked.Code != "placeholder_secret" {
		t.Fatalf("expected Gate1 masked reject, got %+v", masked)
	}

	good := EvaluateGate1(3, 1, 0, "ai_key", "Exposed OpenAI key", "Live key in JS bundle",
		"fetch('https://api.openai.com'); const k='sk-proj-RealHighEntropyToken9876543210ZyXwVuTsRq'", "")
	if !good.Pass || good.Context.SecretKind != "openai" || good.Context.Domain != "ai-llm" {
		t.Fatalf("expected Gate1 pass with openai classification, got %+v", good)
	}
}

func TestAWSSigV4AndGCPRS256Signing(t *testing.T) {
	fixed := time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC)
	hdrs := SignAWSSigV4STSHeaders("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "SessionTok", fixed)
	if hdrs["X-Amz-Date"] != "20231114T221320Z" {
		t.Fatalf("unexpected X-Amz-Date: %q", hdrs["X-Amz-Date"])
	}
	if !strings.HasPrefix(hdrs["Authorization"], "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20231114/us-east-1/sts/aws4_request, SignedHeaders=host;x-amz-date;x-amz-security-token, Signature=") {
		t.Fatalf("unexpected SigV4 Authorization header: %s", hdrs["Authorization"])
	}

	// Generate ephemeral RSA private key to test GCP RS256 assertion signing cleanly.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	saRaw, _ := json.Marshal(map[string]string{
		"type":         "service_account",
		"project_id":   "demo-proj",
		"client_email": "scanner@demo-proj.iam.gserviceaccount.com",
		"private_key":  pemStr,
		"token_uri":    "https://oauth2.googleapis.com/token",
	})
	assertion, err := BuildGCPServiceAccountJWTAssertion(string(saRaw), "", fixed)
	if err != nil {
		t.Fatalf("BuildGCPServiceAccountJWTAssertion: %v", err)
	}
	if strings.Count(assertion.JWT, ".") != 2 || assertion.ClientEmail != "scanner@demo-proj.iam.gserviceaccount.com" {
		t.Fatalf("unexpected GCP JWT assertion: %+v", assertion)
	}
}

func TestEmbeddedYAMLPackParseAndExecution(t *testing.T) {
	entries, err := fs.ReadDir(EmbeddedPacksFS, "packs")
	if err != nil || len(entries) != 8 {
		t.Fatalf("expected 8 embedded packs, got %d (err=%v)", len(entries), err)
	}
	var actuatorSpec *YAMLVerifierSpec
	for _, ent := range entries {
		b, rerr := EmbeddedPacksFS.ReadFile("packs/" + ent.Name())
		if rerr != nil {
			t.Fatal(rerr)
		}
		sp, perr := ParseAndValidateYAMLVerifier(string(b))
		if perr != nil {
			t.Fatalf("parse %s: %v", ent.Name(), perr)
		}
		if sp.ID == "spring_actuator_env" {
			actuatorSpec = sp
		}
	}
	if actuatorSpec == nil {
		t.Fatal("missing spring_actuator_env embedded pack")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/actuator/env" {
			_, _ = w.Write([]byte(`{"activeProfiles":["prod"],"propertySources":[{"name":"systemEnvironment"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	disp := NewDispatcher(nil, nil, true)
	defer disp.Close()

	cand := CandidateContext{
		FindingID: 99,
		VulnType:  "actuator",
		BaseURL:   srv.URL,
		RawText:   "Spring Boot Actuator /actuator/env exposed at " + srv.URL,
	}
	out := disp.VerifyNow(context.Background(), cand, "", []*YAMLVerifierSpec{actuatorSpec}, nil)
	if out.Verdict != VerdictConfirmed || out.Liveness != LivenessLive || out.ValueTier != "P0" || out.Proof == nil {
		t.Fatalf("expected confirmed P0 live outcome with POE proof, got %+v", out)
	}
}

func TestDispatcherBuiltinOpenAIAndCaching(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"ok"}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	disp := NewDispatcher(nil, nil, true)
	defer disp.Close()

	cand := CandidateContext{
		FindingID:  101,
		SecretKind: "openai",
		Secret:     "sk-proj-LiveUnitTestSecretToken1234567890AbCdEf",
		BaseURL:    srv.URL,
		RawText:    "openai sk-proj-LiveUnitTestSecretToken1234567890AbCdEf " + srv.URL,
	}
	out := disp.VerifyNow(context.Background(), cand, "", nil, nil)
	if out.Verdict != VerdictConfirmed || out.Liveness != LivenessLive || out.ValueTier != "P0" || out.Proof == nil {
		t.Fatalf("expected P0 confirmed OpenAI outcome, got %+v", out)
	}
	firstCalls := calls
	out2 := disp.VerifyNow(context.Background(), cand, "", nil, nil)
	if calls != firstCalls || out2.Verdict != VerdictConfirmed {
		t.Fatalf("expected cached verdict without extra HTTP calls (before=%d after=%d)", firstCalls, calls)
	}
}

func TestGate1MultiSecretAndNewVendors(t *testing.T) {
	multi := strings.Join([]string{
		"Azure https://demo-res.openai.azure.com AZURE_OPENAI_API_KEY=9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d",
		"xai=xai-k9M3pQ7vR2nL8wZ4xC6bN1mK5jH3gF9d",
		"hf=hf_qW8eR4tY2uI9oP5aS3dF7gH1jK6lZ0xC",
		"dashscope=sk-ds9mK4pL7qR2wX8vN3bZ6cY5nT1hJ",
		"vertex=AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4",
		"masked=ghp_abc123***xyz987654321",
		`oauth={"type":"authorized_user","client_id":"123.apps.googleusercontent.com","client_secret":"sec-9911","refresh_token":"1//0gk9M3pQ7vR2nL8wZ4xC6bN1mK5","quota_project_id":"demo-ai-proj"}`,
	}, "\n")

	dec := EvaluateGate1(55, 1, 0, "ai_key_leak", "Multi secret harvest", "Found multiple vendor keys", multi, "")
	if !dec.Pass {
		t.Fatalf("expected Gate1 pass when real keys accompany masked token, got %+v", dec)
	}
	all := append([]SecretCandidate{{Secret: dec.Context.Secret, SecretKind: dec.Context.SecretKind, BaseURL: dec.Context.BaseURL}}, dec.Context.ExtraSecrets...)
	kinds := map[string]bool{}
	for _, s := range all {
		kinds[s.SecretKind] = true
	}
	for _, want := range []string{"azure_openai", "xai", "huggingface", "dashscope", "vertex_express", "google_oauth"} {
		if !kinds[want] {
			t.Fatalf("expected Gate1 to extract %q, got kinds=%v (all=%+v)", want, kinds, all)
		}
	}
}

func TestGate1ExtractsCloudBedrockAndGoogleCredentialFamilies(t *testing.T) {
	absk := "ABSKQmVkcm9ja0FQSUtleTo5eEsybVA3cVI0dk44d1ozYlk2Y1QxaEo1ZkQwc0cyYUw5b1g3cE00blE4clQzdlc2eUIxY0U1aEowa0Qyc0Y="
	shortBedrock := "bedrock-api-key-YmVkcm9jay5hbWF6b25hd3MuY29tP1gtQW16LURhdGU9MjAyNjEyMjdUMDAwMDAwWiZYLUFtei1FeHBpcmVzPTM2MDAmWC1BbXotU2lnbmF0dXJlPTl4SzJtUDdxUjR2Tjh3WjNiWTZjVDFoSjVmRDBzRzJhTDlvWDdwTTRuUThyVDN2VzZ5QjFjRTVoSjBrRDJzRg=="
	awsSecret := "wJalrXUtnFEMI/K7MDENG/bPxRfiCY9xK2mP7qR4vN8w"
	awsSecret = awsSecret[:40]
	awsSession := "IQoJb3JpZ2luX2VjEJr9xK2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5"
	raw := strings.Join([]string{
		"AWS_BEARER_TOKEN_BEDROCK=" + absk,
		"short=" + shortBedrock,
		"AWS_ACCESS_KEY_ID=ASIAK9M3PQ7VR2NL8WZ3",
		"AWS_SECRET_ACCESS_KEY=" + awsSecret,
		"AWS_SESSION_TOKEN=" + awsSession,
		"VERTEX_API_KEY=AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4",
		"GOOGLE_API_KEY=AIzaB9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG2kL",
		"GOOGLE_ACCESS_TOKEN=ya29.a0AfH6SMB9xK2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5hJ0kD2sF",
		"ALIBABA_ACCESS_KEY_ID=LTAI5t9K2mP7qR4vN8wZ3bY6",
		"ALIBABA_ACCESS_KEY_SECRET=9K2mP7qR4vN8wZ3bY6cT1hJ5fD0",
		"NVIDIA_API_KEY=nvapi-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL",
		"CEREBRAS_API_KEY=csk-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2a",
		"FIREWORKS_API_KEY=9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM",
		"SAMBANOVA_API_KEY=7pM4nQ8rT3vW6yB1cE5hJ0kD2sF9xK2mP7qR4vN8",
		`{"type":"external_account","audience":"//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/p/providers/x","subject_token_type":"urn:ietf:params:oauth:token-type:jwt","credential_source":{"file":"/tmp/x"}}`,
	}, "\n")

	dec := EvaluateGate1(56, 1, 0, "cloud_credential_leak", "Cloud credential bundle", "Leaked cloud and AI SDK credentials", raw, "")
	if !dec.Pass {
		t.Fatalf("expected Gate1 pass, got %+v", dec)
	}
	all := append([]SecretCandidate{{
		Secret: dec.Context.Secret, SecretKind: dec.Context.SecretKind, Secondary: dec.Context.Secondary,
		SessionToken: dec.Context.SessionToken, Provider: dec.Context.Provider, Origin: dec.Context.Origin,
	}}, dec.Context.ExtraSecrets...)
	byKind := map[string][]SecretCandidate{}
	for _, c := range all {
		byKind[c.SecretKind] = append(byKind[c.SecretKind], c)
	}
	for _, want := range []string{"aws_bedrock_api_key", "aws_access_key", "vertex_express", "gemini", "google_access_token", "alibaba_access_key", "nvidia", "cerebras", "fireworks", "sambanova", "google_external_account"} {
		if len(byKind[want]) == 0 {
			t.Fatalf("expected extraction of %q, got kinds=%v", want, keysOfCandidateMap(byKind))
		}
	}
	if got := byKind["aws_bedrock_api_key"]; len(got) < 2 {
		t.Fatalf("expected both long-lived ABSK and short-lived bedrock-api-key, got %+v", got)
	}
	for _, c := range byKind["aws_bedrock_api_key"] {
		if c.Provider != "aws_bedrock" || c.Origin != KeyOriginOfficial {
			t.Fatalf("bedrock bearer key classification = %+v", c)
		}
	}
	var paired *SecretCandidate
	for i := range byKind["aws_access_key"] {
		if strings.HasPrefix(byKind["aws_access_key"][i].Secret, "ASIA") {
			paired = &byKind["aws_access_key"][i]
		}
	}
	if paired == nil || paired.Secondary != awsSecret || paired.SessionToken != awsSession {
		t.Fatalf("expected ASIA key paired with secret + session token, got %+v (secret=%q session=%q)", paired, awsSecret, awsSession)
	}
	if len(byKind["aws_secret_access_key"]) != 0 {
		t.Fatalf("paired SecretAccessKey should be de-duplicated from standalone candidates, got %+v", byKind["aws_secret_access_key"])
	}
	var pairedAlibaba *SecretCandidate
	for i := range byKind["alibaba_access_key"] {
		if byKind["alibaba_access_key"][i].Secret == "LTAI5t9K2mP7qR4vN8wZ3bY6" {
			pairedAlibaba = &byKind["alibaba_access_key"][i]
		}
	}
	if pairedAlibaba == nil || pairedAlibaba.Secondary != "9K2mP7qR4vN8wZ3bY6cT1hJ5fD0" {
		t.Fatalf("expected paired Alibaba AccessKey, got %+v", byKind["alibaba_access_key"])
	}
}

func keysOfCandidateMap(m map[string][]SecretCandidate) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestGate1AzureTopLevelAuthKeyWithBedrockAndVertexTieBreakers(t *testing.T) {
	// Bedrock context upgrades AWS IAM keys to aws_bedrock while keeping cloud_iam origin.
	raw := "AWS_ACCESS_KEY_ID=AKIAK9M3pQ7vR2nL8wZ\nAWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCY9xK2mP7qR4vN8x\nbedrock-runtime.us-east-1.amazonaws.com"
	dec := EvaluateGate1(57, 1, 0, "cloud_iam_leak", "AWS key for Bedrock", "Bedrock runtime credentials", raw, "https://bedrock-runtime.us-east-1.amazonaws.com")
	if !dec.Pass || dec.Context.Provider != "aws_bedrock" || dec.Context.Origin != KeyOriginCloudIAM {
		t.Fatalf("expected aws_bedrock cloud_iam classification, got %+v", dec)
	}
	// Standalone SecretAccessKey is kept as an unverified cloud IAM candidate.
	onlySecret := EvaluateGate1(58, 1, 0, "cloud_iam_leak", "AWS secret only", "AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCY9xK2mP7qR4vN8x", "AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCY9xK2mP7qR4vN8x", "")
	if !onlySecret.Pass || onlySecret.Context.SecretKind != "aws_secret_access_key" || onlySecret.Context.Provider != "aws_iam" {
		t.Fatalf("expected standalone aws_secret_access_key classification, got %+v", onlySecret)
	}
}

func TestSelectBuiltinVerifierCoversNewCredentialFamilies(t *testing.T) {
	cases := []struct {
		name string
		cand CandidateContext
		want string
	}{
		{"naked AQ key defaults to Gemini API (AI Studio) with adaptive Vertex fallback", CandidateContext{Secret: "AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4"}, "gemini_key"},
		{"AQ key with explicit VERTEX_API_KEY label selects vertex_ai_key", CandidateContext{Secret: "AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4", RawText: "VERTEX_API_KEY=AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4"}, "vertex_ai_key"},
		{"bedrock ABSK bearer", CandidateContext{Secret: "ABSKQmVkcm9ja0FQSUtleTo5eEsybVA3cVI0dk44d1ozYlk2Y1QxaEo1ZkQwc0cyYUw5b1g3cE00blE4clQzdlc2eUIxY0U1aEowa0Qyc0Y="}, "bedrock_api_key"},
		{"bedrock short-lived", CandidateContext{Secret: "bedrock-api-key-YmVkcm9jay5hbWF6b25hd3MuY29tP1gtQW16LURhdGU9MjAyNjEyMjdUMDAwMDAwWiZYLUFtei1FeHBpcmVzPTM2MDAmWC1BbXotU2lnbmF0dXJlPTl4SzJtUDdxUjR2Tjh3WjNiWTZjVDFoSjVmRDBzRzJhTDlvWDdwTTRuUThyVDN2VzZ5QjFjRTVoSjBrRDJzRg=="}, "bedrock_api_key"},
		{"bedrock IAM key stays STS", CandidateContext{Secret: "AKIAK9M3pQ7vR2nL8wZ", RawText: "bedrock"}, "aws_sts_identity"},
		{"google access token", CandidateContext{Secret: "ya29.a0AfH6SMB9xK2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5hJ0kD2sF"}, "google_access_token"},
		{"cerebras", CandidateContext{Secret: "csk-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2a"}, "cerebras_key"},
		{"nvidia", CandidateContext{Secret: "nvapi-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"}, "nvidia_key"},
		{"perplexity", CandidateContext{Secret: "pplx-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"}, "perplexity_key"},
		{"replicate", CandidateContext{Secret: "r8_9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9"}, "replicate_token"},
		{"cloudflare", CandidateContext{Secret: "cf9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL", SecretKind: "cloudflare_token"}, "cloudflare_token"},
		{"digitalocean", CandidateContext{Secret: "dop_v1_00000000000000000000000000000000"}, "digitalocean_token"},
		{"alibaba access key", CandidateContext{Secret: "LTAI5t9K2mP7qR4vN8wZ3bY6"}, "alibaba_cloud_key"},
		{"standalone aws secret key does not select STS", CandidateContext{Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCY9xK2mP7qR4vN8x", SecretKind: "aws_secret_access_key"}, ""},
		{"bedrock secret key does not select STS", CandidateContext{Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCY9xK2mP7qR4vN8x", SecretKind: "aws_secret_access_key", RawText: "aws bedrock"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectBuiltinVerifier(tc.cand, nil); got != tc.want {
				t.Fatalf("SelectBuiltinVerifier(%+v) = %q, want %q", tc.cand, got, tc.want)
			}
		})
	}
}

func TestVerifyVertexExpressKeyOutcomes(t *testing.T) {
	const key = "AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4"
	for _, tc := range []struct {
		name     string
		status   int
		wantLive Liveness
		wantTier string
	}{
		{"live", 200, LivenessLive, "P0"},
		{"quota", 429, LivenessLimited, "P2"},
		{"revoked", 401, LivenessRevoked, "P3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-goog-api-key") != key {
					t.Errorf("missing x-goog-api-key header")
				}
				if !strings.Contains(r.URL.Path, "/v1/publishers/google/models/") || !strings.HasSuffix(r.URL.Path, ":generateContent") {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.status == 401 {
					w.WriteHeader(401)
					_, _ = w.Write([]byte(`{"error":{"code":401,"message":"API key not valid. Please pass a valid API key.","status":"UNAUTHENTICATED"}}`))
					return
				}
				if tc.status == 429 {
					w.WriteHeader(429)
					_, _ = w.Write([]byte(`{"error":{"code":429,"message":"Resource exhausted"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
			}))
			defer srv.Close()
			out := RunBuiltinVerifier(context.Background(), "vertex_ai_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
			if out.Provider != "vertex_ai" || out.Category != "ai-llm" || out.Liveness != tc.wantLive || out.ValueTier != tc.wantTier {
				t.Fatalf("Vertex outcome = %+v, want live=%s tier=%s", out, tc.wantLive, tc.wantTier)
			}
		})
	}
}

func TestVerifyBedrockBearerKeyOutcomes(t *testing.T) {
	const key = "ABSKQmVkcm9ja0FQSUtleTo5eEsybVA3cVI0dk44d1ozYlk2Y1QxaEo1ZkQwc0cyYUw5b1g3cE00blE4clQzdlc2eUIxY0U1aEowa0Qyc0Y="
	t.Run("foundation models live", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+key {
				t.Errorf("missing bearer header")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"modelSummaries":[{"modelId":"anthropic.claude-3-5-sonnet"},{"modelId":"amazon.nova-pro-v1:0"}]}`))
		}))
		defer srv.Close()
		out := RunBuiltinVerifier(context.Background(), "bedrock_api_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
		if out.Provider != "aws_bedrock" || out.Category != "ai-llm" || out.Liveness != LivenessLive || out.ValueTier != "P0" {
			t.Fatalf("bedrock bearer outcome = %+v", out)
		}
		if out.Metadata["bedrock_models"] != 2 {
			t.Fatalf("expected 2 bedrock models, got %+v", out.Metadata)
		}
	})
	t.Run("runtime converse fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/foundation-models" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"message":"AccessDeniedException"}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/converse") {
				_, _ = w.Write([]byte(`{"output":{"message":{"content":[{"text":"ok"}]}}}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		out := RunBuiltinVerifier(context.Background(), "bedrock_api_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
		if out.Provider != "aws_bedrock" || out.Liveness != LivenessLive {
			t.Fatalf("expected live bedrock via runtime converse, got %+v", out)
		}
	})
	t.Run("invalid format revoked", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"Message":"Invalid API Key format: Must start with pre-defined prefix"}`))
		}))
		defer srv.Close()
		out := RunBuiltinVerifier(context.Background(), "bedrock_api_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
		if out.Provider != "aws_bedrock" || out.Liveness != LivenessRevoked {
			t.Fatalf("expected revoked bedrock key, got %+v", out)
		}
	})
}

func TestVerifyNewCloudProvidersAndOpenAICompat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/tokeninfo":
			if r.URL.Query().Get("access_token") == "" {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
				return
			}
			_, _ = w.Write([]byte(`{"expires_in":"3600","scope":"https://www.googleapis.com/auth/cloud-platform"}`))
		case "/client/v4/user/tokens/verify":
			_, _ = w.Write([]byte(`{"success":true,"result":{"status":"active"}}`))
		case "/v2/account":
			_, _ = w.Write([]byte(`{"account":{"email":"ops@example.test","status":"active"}}`))
		case "/v3/scopes":
			_, _ = w.Write([]byte(`{"scopes":["mail.send"]}`))
		case "/api/0/":
			_, _ = w.Write([]byte(`{}`))
		case "/-/whoami":
			_, _ = w.Write([]byte(`{"username":"ci-bot"}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"sonar"}]}`))
		case "/chat/completions", "/v1/chat/completions", "/v1/openai/chat/completions", "/inference/v1/chat/completions", "/api/paas/v4/chat/completions", "/api/v3/chat/completions", "/v2/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
		case "/inference/v1/models", "/v1/openai/models", "/api/paas/v4/models", "/api/v3/models", "/v2/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"model-a"}]}`))
		default:
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		}
	}))
	defer srv.Close()

	checkLive := func(name, key string, cand CandidateContext, wantProvider string) {
		t.Helper()
		cand.BaseURL = srv.URL
		cand.Secret = key
		out := RunBuiltinVerifier(context.Background(), key, cand, nil, true, false)
		if out.Provider != wantProvider || out.Liveness != LivenessLive {
			t.Fatalf("%s outcome = %+v, want provider=%s live", name, out, wantProvider)
		}
	}
	checkLive("google_access_token", "google_access_token", CandidateContext{Secret: "ya29.a0AfH6SMB9xK2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5hJ0kD2sF"}, "google_oauth")
	checkLive("cloudflare_token", "cloudflare_token", CandidateContext{Secret: "cf9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"}, "cloudflare")
	checkLive("digitalocean_token", "digitalocean_token", CandidateContext{Secret: "dop_v1_00000000000000000000000000000000"}, "digitalocean")
	checkLive("sendgrid_key", "sendgrid_key", CandidateContext{Secret: "SG.9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2a.9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"}, "sendgrid")
	checkLive("sentry_token", "sentry_token", CandidateContext{Secret: "sntryu_00000000000000000000000000000000"}, "sentry")
	checkLive("npm_token", "npm_token", CandidateContext{Secret: "npm_9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"}, "npm")
	checkLive("perplexity_key", "perplexity_key", CandidateContext{Secret: "pplx-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"}, "perplexity")
	checkLive("cerebras_key", "cerebras_key", CandidateContext{Secret: "csk-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2a"}, "cerebras")
	checkLive("nvidia_key", "nvidia_key", CandidateContext{Secret: "nvapi-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL"}, "nvidia")
}

func TestVerifyAlibabaCloudAccessKeySTS(t *testing.T) {
	const accessKey = "LTAI5t9K2mP7qR4vN8wZ3bY6"
	const secret = "9K2mP7qR4vN8wZ3bY6cT1hJ5fD0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("Action") != "GetCallerIdentity" || r.URL.Query().Get("AccessKeyId") != accessKey || r.URL.Query().Get("Signature") == "" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"Code":"InvalidParameter"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"AccountId":"123456789012","Arn":"acs:ram::123456789012:root","RequestId":"req-1"}`))
	}))
	defer srv.Close()
	out := RunBuiltinVerifier(context.Background(), "alibaba_cloud_key", CandidateContext{Secret: accessKey, Secondary: secret, BaseURL: srv.URL}, nil, true, false)
	if out.Provider != "alibaba_cloud" || out.Category != "cloud-iam" || out.Liveness != LivenessLive {
		t.Fatalf("alibaba Cloud outcome = %+v", out)
	}
	bad := RunBuiltinVerifier(context.Background(), "alibaba_cloud_key", CandidateContext{Secret: accessKey}, nil, true, false)
	if bad.Liveness != LivenessUnverified || bad.Verdict == VerdictConfirmed {
		t.Fatalf("expected unverified without companion secret, got %+v", bad)
	}
}

func TestVerifyGeminiLiveVsQuotaLimitedAndMultiRetry(t *testing.T) {
	liveKey := "AIzaSyLiveTokenHighEntropy1234567890AbCdEf"
	limitedKey := "AIzaSyLimitedTokenHighEntropy987654321ZyXw"
	deadKey := "AIzaSyDeadTokenHighEntropy001122334455AaBbCc"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k := r.Header.Get("X-Goog-Api-Key")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1beta/models" {
			if k == deadKey {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":"API key not valid"}`))
				return
			}
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]}]}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, ":generateContent") {
			if k == limitedKey {
				w.WriteHeader(429)
				_, _ = w.Write([]byte(`{"error":{"code":429,"message":"Resource has been exhausted"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	disp := NewDispatcher(nil, nil, true)
	defer disp.Close()

	outLive := disp.VerifyNow(context.Background(), CandidateContext{
		FindingID: 1, SecretKind: "gemini", Secret: liveKey, BaseURL: srv.URL, RawText: "gemini " + liveKey + " " + srv.URL,
	}, "", nil, nil)
	if outLive.Provider != "aistudio" || outLive.Liveness != LivenessLive || outLive.ValueTier != "P0" {
		t.Fatalf("expected live P0 aistudio, got %+v", outLive)
	}

	outLim := disp.VerifyNow(context.Background(), CandidateContext{
		FindingID: 2, SecretKind: "gemini", Secret: limitedKey, BaseURL: srv.URL, RawText: "gemini " + limitedKey + " " + srv.URL,
	}, "", nil, nil)
	if outLim.Provider != "aistudio" || outLim.Liveness != LivenessLimited || outLim.Verdict != VerdictConfirmed {
		t.Fatalf("expected limited confirmed aistudio, got %+v", outLim)
	}

	// Dead primary + live sibling in multi-key finding should succeed cleanly.
	dec := EvaluateGate1(3, 1, 0, "ai_key_leak", "Bundle", "Keys", deadKey+"\n"+liveKey, srv.URL)
	outMulti := disp.VerifyNow(context.Background(), dec.Context, "", nil, nil)
	if outMulti.Verdict != VerdictConfirmed || outMulti.Metadata["verified_secret_sha16"] != SecretSHA16(liveKey) {
		t.Fatalf("expected multi-secret retry to confirm live sibling key, got %+v", outMulti)
	}
}

func TestVerifyAWSBedrockVsIAM(t *testing.T) {
	bedrockEnabled := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && r.URL.Query().Get("Action") == "GetCallerIdentity" {
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>arn:aws:iam::123456789012:user/dev</Arn><Account>123456789012</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`))
			return
		}
		if r.URL.Path == "/foundation-models" {
			w.Header().Set("Content-Type", "application/json")
			if !bedrockEnabled {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"message":"AccessDeniedException"}`))
				return
			}
			_, _ = w.Write([]byte(`{"modelSummaries":[{"modelId":"anthropic.claude-3-5-sonnet"},{"modelId":"amazon.nova-pro-v1:0"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cand := CandidateContext{
		FindingID:  11,
		SecretKind: "aws_access_key",
		Secret:     "AKIAIOSFODNN7EXAMPL1",
		Secondary:  "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPL1KEY",
		BaseURL:    srv.URL,
		RawText:    "AWS key AKIAIOSFODNN7EXAMPL1 " + srv.URL,
	}
	outBedrock := RunBuiltinVerifier(context.Background(), "aws_sts_identity", cand, nil, true, false)
	if outBedrock.Provider != "aws_bedrock" || outBedrock.Category != "ai-llm" || outBedrock.Liveness != LivenessLive {
		t.Fatalf("expected aws_bedrock upgrade when foundation-models accessible, got %+v", outBedrock)
	}

	bedrockEnabled = false
	outIAM := RunBuiltinVerifier(context.Background(), "aws_sts_identity", cand, nil, true, false)
	if outIAM.Provider != "aws_iam" || outIAM.Category != "cloud-iam" || outIAM.Liveness != LivenessLive {
		t.Fatalf("expected aws_iam fallback when bedrock denied, got %+v", outIAM)
	}
}

func TestVerifyGCPVertexVsIAMAndOAuth(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	saRaw, _ := json.Marshal(map[string]string{
		"type":         "service_account",
		"project_id":   "vertex-demo-proj",
		"client_email": "ml@vertex-demo-proj.iam.gserviceaccount.com",
		"private_key":  pemStr,
		"token_uri":    "https://oauth2.googleapis.com/token",
	})

	vertexEnabled := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"ya29.MockToken123","token_type":"Bearer","scope":"https://www.googleapis.com/auth/cloud-platform"}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/projects/vertex-demo-proj/locations/us-central1/endpoints") {
			if !vertexEnabled {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":{"status":"PERMISSION_DENIED"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"endpoints":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cand := CandidateContext{
		FindingID:  21,
		SecretKind: "gcp_service_account",
		Secret:     string(saRaw),
		BaseURL:    srv.URL,
		RawText:    string(saRaw),
	}
	outV := RunBuiltinVerifier(context.Background(), "gcp_service_account", cand, nil, true, false)
	if outV.Provider != "vertex_ai" || outV.Category != "ai-llm" || outV.Liveness != LivenessLive {
		t.Fatalf("expected vertex_ai upgrade, got %+v", outV)
	}

	vertexEnabled = false
	outG := RunBuiltinVerifier(context.Background(), "gcp_service_account", cand, nil, true, false)
	if outG.Provider != "gcp_iam" || outG.Category != "cloud-iam" || outG.Liveness != LivenessLive {
		t.Fatalf("expected gcp_iam fallback, got %+v", outG)
	}

	vertexEnabled = true
	oauthJSON := `{"type":"authorized_user","client_id":"123.apps.googleusercontent.com","client_secret":"sec-9911","refresh_token":"1//0gAbCdEfGhIjKlMnOpQrStUvWxYz","quota_project_id":"vertex-demo-proj"}`
	outOAuth := RunBuiltinVerifier(context.Background(), "google_oauth_token", CandidateContext{
		FindingID: 22, SecretKind: "google_oauth", Secret: oauthJSON, BaseURL: srv.URL, RawText: oauthJSON,
	}, nil, true, false)
	if outOAuth.Provider != "vertex_ai" || outOAuth.Liveness != LivenessLive {
		t.Fatalf("expected google_oauth_token with Vertex project to upgrade to vertex_ai, got %+v", outOAuth)
	}
}

func TestVerifyAzureXAIDashScopeHuggingFace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/openai/models" && r.Header.Get("api-key") == "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d":
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"}]}`))
		case r.URL.Path == "/v1/models" && r.Header.Get("Authorization") == "Bearer xai-RealToken123456789012345678901234":
			_, _ = w.Write([]byte(`{"data":[{"id":"grok-3"}]}`))
		case r.URL.Path == "/compatible-mode/v1/models" && r.Header.Get("Authorization") == "Bearer sk-ds9876543210abcdefghijklmnop":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen-max"},{"id":"qwen-plus"}]}`))
		case r.URL.Path == "/api/whoami-v2" && r.Header.Get("Authorization") == "Bearer hf_RealToken123456789012345678901234":
			_, _ = w.Write([]byte(`{"name":"acme-org","auth":{"accessToken":{"role":"write"}}}`))
		default:
			w.WriteHeader(401)
		}
	}))
	defer srv.Close()

	az := RunBuiltinVerifier(context.Background(), "azure_openai_key", CandidateContext{Secret: "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d", BaseURL: srv.URL}, nil, true, false)
	if az.Provider != "azure_openai" || az.Liveness != LivenessLive || az.ValueTier != "P0" {
		t.Fatalf("azure failed: %+v", az)
	}
	xa := RunBuiltinVerifier(context.Background(), "xai_key", CandidateContext{Secret: "xai-RealToken123456789012345678901234", BaseURL: srv.URL}, nil, true, false)
	if xa.Provider != "xai" || xa.Liveness != LivenessLive {
		t.Fatalf("xai failed: %+v", xa)
	}
	ds := RunBuiltinVerifier(context.Background(), "dashscope_key", CandidateContext{Secret: "sk-ds9876543210abcdefghijklmnop", BaseURL: srv.URL}, nil, true, false)
	if ds.Provider != "dashscope" || ds.Liveness != LivenessLive {
		t.Fatalf("dashscope failed: %+v", ds)
	}
	hf := RunBuiltinVerifier(context.Background(), "huggingface_token", CandidateContext{Secret: "hf_RealToken123456789012345678901234", BaseURL: srv.URL}, nil, true, false)
	if hf.Provider != "huggingface" || hf.Liveness != LivenessLive || hf.ValueTier != "P0" {
		t.Fatalf("huggingface failed: %+v", hf)
	}
}

func TestGoogleAQAdaptiveDualSurface(t *testing.T) {
	const key = "AQ.rT7vB2nM9kL4pW8qZ3xC6hJ1fD5sG9pK2mN8wQ4"

	t.Run("vertex 403 API-not-enabled falls back to AI Studio and reports aistudio", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.URL.Path, "/v1/publishers/google/models/") {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Agent Platform API has not been used in project 648802207805 before or it is disabled. Enable it by visiting https://console.developers.google.com","status":"PERMISSION_DENIED"}}`))
				return
			}
			if r.URL.Path == "/v1beta/models" {
				_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]}]}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, ":generateContent") {
				_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		out := RunBuiltinVerifier(context.Background(), "vertex_ai_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
		if out.Liveness != LivenessLive || out.Provider != "aistudio" || out.VerifierKey != "gemini_key" {
			t.Fatalf("expected fallback live aistudio, got %+v", out)
		}
		if out.Metadata["adaptive_fallback"] == nil {
			t.Fatalf("expected adaptive_fallback metadata, got %+v", out.Metadata)
		}
	})

	t.Run("AI Studio 403 rejected AQ key falls back to Vertex Express", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/v1beta/models" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":{"code":403,"message":"API_KEY_SERVICE_BLOCKED: Requests to this API generativelanguage.googleapis.com are blocked for this key.","status":"PERMISSION_DENIED"}}`))
				return
			}
			if strings.Contains(r.URL.Path, "/v1/publishers/google/models/") && strings.HasSuffix(r.URL.Path, ":generateContent") {
				_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		out := RunBuiltinVerifier(context.Background(), "gemini_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
		if out.Liveness != LivenessLive || out.Provider != "vertex_ai" {
			t.Fatalf("expected fallback live vertex_ai, got %+v", out)
		}
	})

	t.Run("AI Studio 400 user location not supported is limited, not revoked", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"User location is not supported for the API use.","status":"FAILED_PRECONDITION"}}`))
		}))
		defer srv.Close()
		out := RunBuiltinVerifier(context.Background(), "gemini_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
		if out.Liveness != LivenessLimited || out.Verdict != VerdictConfirmed {
			t.Fatalf("expected limited confirmed (egress region unsupported), got %+v", out)
		}
	})

	t.Run("truly invalid key on both surfaces stays revoked", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`))
		}))
		defer srv.Close()
		out := RunBuiltinVerifier(context.Background(), "gemini_key", CandidateContext{Secret: key, BaseURL: srv.URL}, nil, true, false)
		if out.Liveness != LivenessRevoked {
			t.Fatalf("expected revoked, got %+v", out)
		}
	})
}
