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
