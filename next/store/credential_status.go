package store

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// CredentialStatusClass is a fine-grained reason for a credential's state. The
// coarse Status field remains one of live | invalid | unverified | error for
// backward compatibility, while StatusClass + HTTPStatus explain *why* and
// carry the exact HTTP status code observed.
//
// Deep taxonomy (v2, 16 canonical classes across 3 groups):
//   - available group (usable / authenticated with caveats):
//     live_callable, live, region_blocked, rate_limited, quota_limited, permission_403
//   - pending group (awaiting verification / channel-level failures, key fate unknown):
//     unverified, network_error, proxy_blocked, server_error
//   - dead group (known dead or unverifiable material):
//     revoked, oauth_revoked, billing_depleted, malformed_secret, incomplete_pair, unsupported_verifier
const (
	ClassLiveCallable        = "live_callable"        // authenticated AND model call succeeded (200)
	ClassLive                = "live"                 // authenticated OK (/models 200, non-AI verifier live)
	ClassQuotaLimited        = "quota_limited"        // quota exhausted / billing limit (liveness exhausted)
	ClassRateLimited         = "rate_limited"         // HTTP 429 transient rate limit
	ClassBillingDepleted     = "billing_depleted"     // HTTP 402 / insufficient funds / no usable credit
	ClassPermissionDenied403 = "permission_403"       // HTTP 403 on specific API: key valid but service disabled / scope missing
	ClassRegionBlocked       = "region_blocked"       // HTTP 400 location is not supported (egress IP region)
	ClassRevoked             = "revoked"              // HTTP 401 / invalid_api_key / token invalid or revoked
	ClassOAuthRevoked        = "oauth_revoked"        // OAuth invalid_grant / refresh or access token revoked/expired
	ClassMalformedSecret     = "malformed_secret"     // corrupted/truncated JSON/PEM/parse failure
	ClassIncompletePair      = "incomplete_pair"      // e.g. AWS AccessKeyId without companion SecretAccessKey
	ClassUnsupportedVerifier = "unsupported_verifier" // no Stage-2 verifier pack for this platform token
	ClassUnverified          = "unverified"           // never probed yet
	ClassNetworkError        = "network_error"        // timeout / connection refused / unreachable (http_status=0)
	ClassProxyBlocked        = "proxy_blocked"        // blocked by egress/compliance policy
	ClassServerError         = "server_error"         // upstream HTTP 5xx
)

// Credential groups for collapsed UI sections and `?group=` API filtering.
const (
	CredGroupAvailable = "available"
	CredGroupPending   = "pending"
	CredGroupDead      = "dead"
)

var groupClasses = map[string][]string{
	CredGroupAvailable: {ClassLiveCallable, ClassLive, ClassRegionBlocked, ClassRateLimited, ClassQuotaLimited, ClassPermissionDenied403},
	CredGroupPending:   {ClassUnverified, ClassNetworkError, ClassProxyBlocked, ClassServerError},
	CredGroupDead:      {ClassRevoked, ClassOAuthRevoked, ClassBillingDepleted, ClassMalformedSecret, ClassIncompletePair, ClassUnsupportedVerifier},
}

// GroupForClass maps any canonical status_class to its group.
func GroupForClass(cls string) string {
	switch cls {
	case ClassLiveCallable, ClassLive, ClassRegionBlocked, ClassRateLimited, ClassQuotaLimited, ClassPermissionDenied403:
		return CredGroupAvailable
	case ClassUnverified, ClassNetworkError, ClassProxyBlocked, ClassServerError:
		return CredGroupPending
	case ClassRevoked, ClassOAuthRevoked, ClassBillingDepleted, ClassMalformedSecret, ClassIncompletePair, ClassUnsupportedVerifier:
		return CredGroupDead
	}
	return CredGroupPending
}

// ClassesForGroup returns the canonical class list belonging to group g (nil if unknown).
func ClassesForGroup(g string) []string {
	return groupClasses[g]
}

// CoarseFromClass maps fine-grained status_class back to the coarse status bucket.
func CoarseFromClass(cls string) (string, bool) {
	switch cls {
	case ClassLiveCallable, ClassLive, ClassRateLimited, ClassQuotaLimited, ClassPermissionDenied403, ClassRegionBlocked:
		return "live", true
	case ClassRevoked, ClassOAuthRevoked, ClassBillingDepleted:
		return "invalid", true
	case ClassNetworkError, ClassServerError:
		return "error", true
	case ClassProxyBlocked, ClassUnverified, ClassMalformedSecret, ClassIncompletePair, ClassUnsupportedVerifier:
		return "unverified", true
	}
	return "unverified", false
}

// InferStatusClass derives fine-grained class + HTTP status for stored rows from
// coarse status and stored status_detail text (e.g. "HTTP 429 · ... · liveness=limited").
func InferStatusClass(status, detail string) (string, int) {
	code := 0
	d := detail
	low := strings.ToLower(d)
	if i := strings.Index(d, "HTTP "); i >= 0 {
		rest := d[i+5:]
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		if n == 3 {
			if v, err := strconv.Atoi(rest[:n]); err == nil {
				code = v
			}
		}
	}
	// Extract trailing "liveness=xxx" hint stored by ProbeValue.
	liv := ""
	if j := strings.LastIndex(low, "liveness="); j >= 0 {
		tail := strings.Fields(low[j+len("liveness="):])
		if len(tail) > 0 {
			liv = strings.Trim(tail[0], ",;·")
		}
	}
	// Strip the synthetic "HTTP xxx · " prefix when matching summary keywords so
	// the HTTP code does not dominate the reason text.
	summary := strings.TrimSpace(strings.TrimPrefix(d, "HTTP "))
	if i := strings.Index(summary, "·"); i >= 0 && code > 0 {
		summary = strings.TrimSpace(summary[i+len("·"):])
	}
	return ClassifyByFields(status, liv, code, summary, ""), code
}

// ClassifyByFields computes status_class using an explicit precedence:
// proxy/network transport failure -> body/explicit semantic signals (region,
// Maps-only, invalid_grant, missing pair, malformed JSON, service disabled) ->
// billing/quota/rate-limit -> explicit invalid-key/revoked markers -> HTTP 401/403/429
// semantics (with summary text disambiguating 400/403) -> live proof -> server/unverified.
func ClassifyByFields(coarse, liveness string, code int, summary, excerpt string) string {
	liv := strings.ToLower(strings.TrimSpace(liveness))
	s := strings.ToLower(summary + " " + excerpt)

	// 1. Channel / compliance / transport outcomes: key validity is NOT disproven.
	if liv == "unreachable" || code == 0 && (strings.Contains(s, "timeout") || strings.Contains(s, "connection reset") || strings.Contains(s, "dial tcp") || strings.Contains(s, "no such host")) || strings.Contains(s, "unreachable") {
		return ClassNetworkError
	}
	if strings.Contains(s, "强制合规") || strings.Contains(s, "compliance") || (strings.Contains(s, "proxy") && (strings.Contains(s, "blocked") || strings.Contains(s, "denied"))) || strings.Contains(s, "ssrf guard") {
		return ClassProxyBlocked
	}
	if code >= 500 {
		return ClassServerError
	}

	// 2. Material / structural problems (never probed or invalid format).
	if strings.Contains(s, "no matching stage-2 verifier") || strings.Contains(s, "without companion secretaccesskey") {
		if strings.Contains(s, "no matching stage-2 verifier") {
			return ClassUnsupportedVerifier
		}
		return ClassIncompletePair
	}
	if strings.Contains(s, "failed to parse") || strings.Contains(s, "invalid pem") || strings.Contains(s, "invalid character") && strings.Contains(s, "json") || strings.Contains(s, "unexpected end of json") || strings.Contains(s, "asn1:") || strings.Contains(s, "invalid google oauth authorized_user json") || strings.Contains(s, "parse rsa private key") {
		return ClassMalformedSecret
	}

	// 3. Exact semantic reasons (beat generic HTTP codes so Google 403/400 never flip classes).
	if strings.Contains(s, "location is not supported") || strings.Contains(s, "egress region is not supported") || strings.Contains(s, "user location") {
		return ClassRegionBlocked
	}
	// AI Studio "invalid/Maps-only/rejected" can arrive with HTTP 403: the key
	// is rejected for the Gemini surface, not a service-disabled permission issue.
	if strings.Contains(s, "maps-only") || strings.Contains(s, "google ai studio key invalid") {
		return ClassRevoked
	}
	// OAuth token / grant failures map to oauth_revoked (not API-key malformed).
	if strings.Contains(s, "invalid_grant") || (strings.Contains(s, "oauth") && (strings.Contains(s, "revoked") || strings.Contains(s, "invalid") || strings.Contains(s, "expired") || liv == "revoked")) {
		if code >= 500 {
			return ClassServerError
		}
		return ClassOAuthRevoked
	}
	// Service-disabled / API-not-enabled 403: credential itself is authenticated,
	// only that specific Google Cloud API is not enabled for its project.
	if code == 403 && (strings.Contains(s, "has not been used") || strings.Contains(s, "service_disabled") || strings.Contains(s, "service blocked") || strings.Contains(s, "service_blocked") || strings.Contains(s, "api not enabled") || strings.Contains(s, "api has not been used") || strings.Contains(s, "disabled") && strings.Contains(s, "permission_denied")) {
		return ClassPermissionDenied403
	}

	// 4. Billing vs quota vs rate-limit (distinguish 402 hard funds from 429 quota/RPM).
	if code == 402 || strings.Contains(s, "insufficient balance") || strings.Contains(s, "billing depleted") || strings.Contains(s, "payment required") || strings.Contains(s, "no usable credit") || strings.Contains(s, "balance=") && strings.Contains(s, "0") && liv == "exhausted" {
		return ClassBillingDepleted
	}
	if liv == "exhausted" {
		return ClassQuotaLimited
	}
	if strings.Contains(s, "/models succeeded") && strings.Contains(s, "quota probe http 402") {
		return ClassBillingDepleted
	}
	if strings.Contains(s, "/models succeeded") && strings.Contains(s, "quota probe http 429") {
		return ClassQuotaLimited
	}
	if code == 429 {
		if (strings.Contains(s, "quota") && !strings.Contains(s, "rpm")) || strings.Contains(s, "rate-limited on /models") == false && strings.Contains(s, "hard") {
			return ClassQuotaLimited
		}
		return ClassRateLimited
	}
	if strings.Contains(s, "insufficient_quota") {
		// OpenAI/compatible providers often use HTTP 429 insufficient_quota for billing exhaustion.
		if code == 429 {
			return ClassQuotaLimited
		}
		return ClassBillingDepleted
	}

	// 5. Explicit invalid-key / revoked evidence (liveness=revoked or clear reason strings).
	if liv == "revoked" || strings.Contains(s, "api key not valid") || strings.Contains(s, "api_key_invalid") || strings.Contains(s, "api key expired") ||
		strings.Contains(s, "access_token_type_unsupported") || strings.Contains(s, "invalid x-api-key") || strings.Contains(s, "invalid_api_key") ||
		strings.Contains(s, "revoked/invalid") || strings.Contains(s, "revoked") || strings.Contains(s, "invalid/expired") || strings.Contains(s, "invalid or revoked") ||
		strings.Contains(s, "token revoked/invalid") {
		if code == 429 {
			return ClassRateLimited
		}
		return ClassRevoked
	}

	// 6. Remaining HTTP status semantics.
	if code == 401 {
		return ClassRevoked
	}
	if code == 403 {
		// A generic 403 with permission_denied/explicitly valid-key phrasing (Vertex 403 API restricted)
		// means the key authenticated (403 permission_denied on Cloud APIs happens AFTER API-key auth).
		if strings.Contains(s, "permission_denied") || strings.Contains(s, "authenticated but") || strings.Contains(s, "restricted") {
			return ClassPermissionDenied403
		}
		// Bare HTTP 403 with no disqualifying body: key identity rejected (AWS/Cloudflare/Google generic 403).
		return ClassRevoked
	}
	if code == 400 && coarse != "live" {
		// Unexpected 400 responses on key endpoints where verifier returned unverified.
		if strings.Contains(s, "unexpected") {
			return ClassUnverified
		}
	}

	// 7. Positive proof.
	if liv == "live" || coarse == "live" || code == 200 && liv != "unverified" {
		if strings.Contains(s, "model_callable") || strings.Contains(s, "generatecontent 200") || strings.Contains(s, "chat completions 200") || strings.Contains(s, "model callable") || strings.Contains(s, "chat 200") || strings.Contains(s, "confirmed via /v1/messages") || strings.Contains(s, "messages live") {
			return ClassLiveCallable
		}
		if liv == "limited" || strings.Contains(s, "quota-locked") || strings.Contains(s, "rate-limited") {
			return ClassRateLimited
		}
		return ClassLive
	}

	// 8. Remaining transport/unverified buckets.
	if coarse == "error" || liv == "unreachable" {
		return ClassNetworkError
	}
	if coarse == "invalid" {
		return ClassRevoked
	}
	return ClassUnverified
}

// Credential category taxonomy (orthogonal to liveness status_class).
const (
	CredCatLLMKey      = "llm_key"
	CredCatCloudIAM    = "cloud_iam"
	CredCatOAuth       = "oauth_identity"
	CredCatDevPlatform = "dev_platform"
	CredCatAppSaaS     = "app_saas"
	CredCatOther       = "other"
)

// DeriveCredentialCategory buckets a normalized provider/kind into a category.
func DeriveCredentialCategory(provider, kind string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	k := strings.ToLower(strings.TrimSpace(kind))
	switch {
	case strings.Contains(k, "oauth") || p == "google_oauth" || strings.HasPrefix(k, "ya29"):
		return CredCatOAuth
	case strings.Contains(k, "service_account") || p == "gcp_iam" || p == "aws_iam" || p == "aws_bedrock" || strings.HasPrefix(p, "aws") || strings.Contains(k, "aws_"):
		return CredCatCloudIAM
	case p == "aistudio" || p == "gemini" || p == "vertex_ai" || p == "openai" || p == "anthropic" || p == "claude" || p == "deepseek" ||
		p == "openrouter" || p == "xai" || p == "groq" || p == "together" || p == "azure_openai" || p == "mistral" || p == "cohere" ||
		p == "litellm" || p == "new_api" || strings.Contains(k, "api_key") && (strings.Contains(p, "api") || p == "moonshot" || p == "siliconflow") || k == "gemini":
		return CredCatLLMKey
	case p == "github" || p == "gitlab" || p == "slack" || p == "stripe" || p == "npm" || p == "pypi" || p == "docker" || strings.Contains(k, "github") || strings.Contains(k, "gitlab") || k == "slack_token" || k == "stripe_key":
		return CredCatDevPlatform
	case p == "n8n" || p == "dify" || p == "replicate" || p == "huggingface" || p == "hf" || p == "webhook" || strings.Contains(k, "n8n") || strings.Contains(k, "dify"):
		return CredCatAppSaaS
	}
	return CredCatOther
}

var reTrailingFingerprint = regexp.MustCompile(`[A-Za-z0-9_\-]{6,}$`)

// CredentialIdentityHint extracts a short human-readable identity descriptor
// for the collapsed list (never includes private keys or full secret bodies).
func CredentialIdentityHint(secret, provider, kind string) string {
	s := strings.TrimSpace(secret)
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) == nil {
			email, _ := m["client_email"].(string)
			proj, _ := m["project_id"].(string)
			if email != "" {
				if proj != "" {
					return email + " · " + proj
				}
				return email
			}
			if cid, _ := m["client_id"].(string); cid != "" {
				return "client_id …" + tailRunes(cid, 10)
			}
		}
	}
	if s == "" {
		return ""
	}
	return "…" + tailRunes(s, 6)
}

func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}
