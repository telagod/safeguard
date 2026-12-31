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
		{"429 rate limit", "live", "limited", 429, "Google AI Studio key rate-limited on /models (HTTP 429)", ClassRateLimited},
		{"region 400", "live", "limited", 400, "User location is not supported", ClassRegionBlocked},
		{"402 billing", "invalid", "exhausted", 402, "insufficient_quota billing", ClassBillingDepleted},
		{"timeout", "error", "unreachable", 0, "dial tcp timeout", ClassNetworkError},
		{"live 200", "live", "live", 200, "Live OpenAI key", ClassLive},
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
}
