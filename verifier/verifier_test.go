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
