package verifier

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEvaluateCredentialQualificationGate(t *testing.T) {
	base := func() QualificationInput {
		return QualificationInput{
			IsCredential:       true,
			Liveness:           "live",
			Origin:             "official",
			Provider:           "openai",
			Category:           "ai-llm",
			ValueTier:          "P0",
			Verdict:            "confirmed",
			SpendCapacityUSD:   42.5,
			SpendCapacityKnown: true,
			SpendEvidence:      "$42.50 remaining",
			ModelCallable:      true,
			ModelEvidence:      "chat completions 200",
		}
	}

	if got := EvaluateQualification(base()); got.Status != QualificationQualified || got.Reason != "" {
		t.Fatalf("live+callable+$42.5 should qualify, got %+v", got)
	}

	// Exactly $5 does not clear "more than $5".
	atFive := base()
	atFive.SpendCapacityUSD = 5.0
	if got := EvaluateQualification(atFive); !got.Sealed() || got.Reason != QualificationReasonSpendBelowMinimum {
		t.Fatalf("$5 must be sealed as below threshold, got %+v", got)
	}

	// Unknown spend is sealed, never guessed.
	unknown := base()
	unknown.SpendCapacityKnown = false
	unknown.SpendEvidence = ""
	if got := EvaluateQualification(unknown); !got.Sealed() || got.Reason != QualificationReasonSpendUnknown {
		t.Fatalf("unknown spend must be sealed, got %+v", got)
	}

	// Live key that could not call a model is sealed.
	notCallable := base()
	notCallable.ModelCallable = false
	notCallable.ModelEvidence = ""
	if got := EvaluateQualification(notCallable); !got.Sealed() || got.Reason != QualificationReasonModelNotCallable {
		t.Fatalf("non-callable model must be sealed, got %+v", got)
	}

	// Revoked keys are sealed.
	revoked := base()
	revoked.Liveness = "revoked"
	revoked.Verdict = "rejected"
	if got := EvaluateQualification(revoked); !got.Sealed() {
		t.Fatalf("revoked key must be sealed, got %+v", got)
	}

	// Transient unverified stays unverified (not sealed) so it can be retried.
	pending := base()
	pending.Liveness = "unverified"
	pending.Verdict = "inconclusive"
	if got := EvaluateQualification(pending); got.Status != QualificationUnverified {
		t.Fatalf("unverified outcome must remain unverified, got %+v", got)
	}

	// Cloud/SaaS credentials need liveness + high value tier, not a model call.
	cloud := QualificationInput{
		IsCredential: true, Liveness: "live", Origin: "cloud_iam", Provider: "cloudflare",
		Category: "cloud-iam", ValueTier: "P1", Verdict: "confirmed", ModelCallable: true,
	}
	if got := EvaluateQualification(cloud); got.Status != QualificationQualified {
		t.Fatalf("live P1 cloud token should qualify, got %+v", got)
	}
	cloudLow := cloud
	cloudLow.ValueTier = "P3"
	if got := EvaluateQualification(cloudLow); !got.Sealed() || got.Reason != QualificationReasonLowValue {
		t.Fatalf("low-value cloud token must be sealed, got %+v", got)
	}
}

func TestEvaluateVulnerabilityQualificationGate(t *testing.T) {
	liveOpen := QualificationInput{
		Liveness: "live", Verdict: "confirmed", ValueTier: "P0", VerificationStatus: "verified", PoELevel: 3, HasProof: true,
	}
	if got := EvaluateQualification(liveOpen); got.Status != QualificationQualified {
		t.Fatalf("verified high-value exposure should qualify, got %+v", got)
	}
	low := liveOpen
	low.ValueTier = "P3"
	if got := EvaluateQualification(low); !got.Sealed() || got.Reason != QualificationReasonLowValue {
		t.Fatalf("verified low-value finding must be sealed, got %+v", got)
	}
	unproven := liveOpen
	unproven.VerificationStatus = "unverified"
	unproven.PoELevel = 0
	unproven.HasProof = false
	unproven.Verdict = "inconclusive"
	if got := EvaluateQualification(unproven); got.Reason != QualificationReasonUnproven {
		t.Fatalf("unproven high-value finding should fail unproven gate, got %+v", got)
	}
}

func TestExtractSpendCapacityUSD(t *testing.T) {
	cases := []struct {
		name  string
		meta  map[string]any
		texts []string
		want  float64
		known bool
	}{
		{"explicit metadata", map[string]any{"spend_capacity_usd": 42.5}, nil, 42.5, true},
		{"litellm extracted budget minus spend", map[string]any{"extracted": map[string]any{"max_budget": 100.0, "spend": 20.0}}, nil, 80, true},
		{"openrouter remaining text", nil, []string{"$42.50 left"}, 42.5, true},
		{"deepseek cny converted", nil, []string{"36.00 CNY"}, 5.04, true},
		{"exhausted text", nil, []string{"credit balance is too low"}, 0, true},
		{"no currency no guess", nil, []string{"38 models · live · RPM=500"}, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, known, _ := ExtractSpendCapacityUSD(tc.meta, tc.texts...)
			if known != tc.known {
				t.Fatalf("known=%v want %v (value=%v)", known, tc.known, got)
			}
			if known && (got < tc.want-0.01 || got > tc.want+0.01) {
				t.Fatalf("value=%v want %v", got, tc.want)
			}
		})
	}
}

func TestDeriveModelCallable(t *testing.T) {
	if ok, _ := DeriveModelCallable(false, "GET https://api.openai.com/v1/models -> HTTP 200", `{"data":[]}`); ok {
		t.Fatal("/models only must not count as a model call")
	}
	if ok, _ := DeriveModelCallable(false, "POST https://api.openai.com/v1/chat/completions", "HTTP 200 model=gpt-4o-mini"); !ok {
		t.Fatal("successful chat completion must count as callable")
	}
	if ok, _ := DeriveModelCallable(false, "POST https://aiplatform.googleapis.com/v1/.../gemini:generateContent", `{"candidates":[]}`); !ok {
		t.Fatal("generateContent 200 must count as callable")
	}
	if ok, _ := DeriveModelCallable(false, "POST https://api.anthropic.com/v1/messages -> HTTP 401", `{"error":"invalid"}`); ok {
		t.Fatal("401 messages must not count as callable")
	}
}

func TestApplyQualificationMetadataPersistsEvidence(t *testing.T) {
	out := Outcome{
		VerifierKey:     "openrouter_key",
		Category:        "ai-llm",
		Provider:        "openrouter",
		Verdict:         VerdictConfirmed,
		Liveness:        LivenessLive,
		ValueTier:       "P0",
		RequestSummary:  "POST https://openrouter.ai/api/v1/chat/completions",
		ResponseExcerpt: `{"choices":[{"message":{"content":"ok"}}]}`,
		Metadata:        map[string]any{"spend_capacity_usd": 12.0, "spend_capacity_known": true},
	}
	res := ApplyQualificationMetadata(&out, "openrouter")
	if res.Status != QualificationQualified {
		t.Fatalf("expected qualified, got %+v", res)
	}
	if out.Metadata["qualification"] != QualificationQualified || out.Metadata["model_callable"] != true {
		t.Fatalf("metadata not enriched: %+v", out.Metadata)
	}
	if !strings.Contains(out.Metadata["qualification"].(string), "qualified") {
		t.Fatalf("unexpected qualification metadata: %+v", out.Metadata)
	}
}

func TestVerifyOpenRouterAndDeepSeekEmitQualificationEvidence(t *testing.T) {
	orSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/key":
			_, _ = w.Write([]byte(`{"data":{"label":"prod","limit":50,"usage":7.5,"limit_remaining":42.5,"is_free_tier":false}}`))
		case "/api/v1/chat/completions":
			_, _ = w.Write([]byte(`{"id":"cmpl-1","choices":[{"message":{"content":"ok"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer orSrv.Close()
	out := RunBuiltinVerifier(context.Background(), "openrouter_key", CandidateContext{Secret: "sk-or-v1-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5", BaseURL: orSrv.URL}, nil, true, false)
	if out.Metadata["spend_capacity_usd"] != 42.5 || out.Metadata["spend_capacity_known"] != true || out.Metadata["model_callable"] != true {
		t.Fatalf("openrouter evidence missing: %+v", out.Metadata)
	}
	if q := ApplyQualificationMetadata(&out, "openrouter"); q.Status != QualificationQualified {
		t.Fatalf("openrouter key with $42.5 and chat 200 must qualify, got %+v", q)
	}

	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user/balance":
			_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"8.25"}]}`))
		case "/chat/completions":
			_, _ = w.Write([]byte(`{"id":"cmpl-2","choices":[{"message":{"content":"ok"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer dsSrv.Close()
	ds := RunBuiltinVerifier(context.Background(), "deepseek_key", CandidateContext{Secret: "sk-9K2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL", BaseURL: dsSrv.URL}, nil, true, false)
	if ds.Metadata["spend_capacity_usd"] != 8.25 || ds.Metadata["model_callable"] != true {
		t.Fatalf("deepseek qualification evidence wrong: %+v", ds.Metadata)
	}
	if q := ApplyQualificationMetadata(&ds, "deepseek"); q.Status != QualificationQualified {
		t.Fatalf("deepseek key with $8.25 and chat 200 must qualify, got %+v", q)
	}
}
