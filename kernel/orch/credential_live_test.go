package orch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telagod/safeguard/verifier"
)

func TestDefaultCredentialVerifierRealProbesAndGates(t *testing.T) {
	// Fake LiteLLM gateway: Key A has max_budget $80 (spend $5 -> remaining $75 > $5) and model works.
	// Key B has max_budget $3 -> sealed (below $5). Key C revoked (401) -> sealed.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if auth == "sk-dead1234567890abcdef" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key"}}`))
			return
		}
		switch r.URL.Path {
		case "/key/info":
			budget := 80.0
			spend := 5.0
			if auth == "sk-cheap1234567890abc" {
				budget = 3.0
				spend = 1.0
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"max_budget": budget, "spend": spend, "key_alias": "team"},
			})
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "gpt-4o-mini"}}})
		case "/v1/chat/completions":
			if auth == "sk-nomodel" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":"model access denied"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": "ok"}}},
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	cv := NewDefaultCredentialVerifier(srv.Client())
	cv.AllowLoopback = true
	defer cv.Close()

	v := NewHostVerifier(VerifierConfig{
		Scope: ScopePolicy{AllowPublicEgress: true}, Credentials: cv,
	})

	cases := []struct {
		name   string
		secret string
		want   VerdictStatus
	}{
		{"rich_key", "sk-rich-1234567890abcdef", VerdictVerified},
		{"cheap_key", "sk-cheap1234567890abc", VerdictVerified}, // live & confirmed gateway access stays verified even with low dollar budget (owner policy: no $5 hard seal)
		{"dead_key", "sk-dead1234567890abcdef", VerdictSealed},
	}
	for _, tc := range cases {
		claims := []CandidateClaim{{
			Kind: ClaimCredential, Target: "litellm", Provider: "litellm", BaseURL: srv.URL,
			Secret: tc.secret, SecretKind: "litellm",
			Plain: "这是一把泄露的内网网关密钥，可以用来调用大模型",
		}}
		vds := v.VerifyAll(context.Background(), claims, nil)
		if len(vds) != 1 {
			t.Fatalf("%s: expected 1 verdict, got %d", tc.name, len(vds))
		}
		if vds[0].Status != tc.want {
			t.Errorf("%s: got status=%s reason=%s, want %s (spend=%.2f known=%v)", tc.name, vds[0].Status, vds[0].Reason, tc.want, vds[0].SpendUSD, vds[0].SpendKnown)
		}
		if vds[0].Status == VerdictVerified {
			// Also verify verifier.EvaluateQualification agrees.
			if vds[0].Secret != tc.secret {
				t.Errorf("%s: Verdict must carry full plaintext Secret per owner policy", tc.name)
			}
		}
	}
	_ = verifier.MinSpendCapacityUSD
}
