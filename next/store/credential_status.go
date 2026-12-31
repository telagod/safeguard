package store

import (
	"strconv"
	"strings"
)

// CredentialStatusClass is a fine-grained reason for a credential's state. The
// coarse Status field remains one of live | invalid | unverified | error for
// backward compatibility, while StatusClass + HTTPStatus explain *why* and
// carry the exact HTTP status code observed.
const (
	ClassLiveCallable        = "live_callable"    // authenticated AND model call succeeded (200)
	ClassLive                = "live"             // authenticated OK (200 / /models ok)
	ClassQuotaLimited        = "quota_limited"    // quota exhausted / billing limit (liveness exhausted or quota metadata)
	ClassRateLimited         = "rate_limited"     // HTTP 429 transient rate limit
	ClassBillingDepleted     = "billing_depleted" // HTTP 402 / insufficient funds
	ClassPermissionDenied403 = "permission_403"   // HTTP 403 restricted / API not enabled / bound to other surface
	ClassRegionBlocked       = "region_blocked"   // HTTP 400 location not supported (egress IP region)
	ClassRevoked             = "revoked"          // HTTP 401/400 API key invalid/expired
	ClassUnverified          = "unverified"       // insufficient evidence
	ClassNetworkError        = "network_error"    // timeout / connection refused / unreachable (http_status=0)
	ClassProxyBlocked        = "proxy_blocked"    // blocked by egress/compliance policy
	ClassServerError         = "server_error"     // upstream HTTP 5xx
)

// CoarseFromClass maps fine-grained status_class back to the coarse status bucket.
func CoarseFromClass(cls string) (string, bool) {
	switch cls {
	case ClassLiveCallable, ClassLive, ClassRateLimited, ClassQuotaLimited, ClassPermissionDenied403, ClassRegionBlocked:
		return "live", true
	case ClassRevoked, ClassBillingDepleted:
		return "invalid", true
	case ClassNetworkError, ClassServerError:
		return "error", true
	case ClassProxyBlocked, ClassUnverified:
		return "unverified", true
	}
	return "unverified", false
}

// InferStatusClass derives fine-grained class + HTTP status for legacy rows from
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
	return ClassifyByFields(status, "", code, low, low), code
}

// ClassifyByFields computes the fine-grained status_class from coarse status,
// liveness, HTTP status code, summary and response excerpt (already secret-redacted).
func ClassifyByFields(coarse, liveness string, code int, summary, excerpt string) string {
	liv := strings.ToLower(liveness)
	s := strings.ToLower(summary + " " + excerpt)
	switch {
	case liv == "unreachable" || strings.Contains(s, "unreachable") || strings.Contains(s, "timeout") || strings.Contains(s, "connection reset"):
		return ClassNetworkError
	case strings.Contains(s, "proxy") && (strings.Contains(s, "blocked") || strings.Contains(s, "denied") || strings.Contains(s, "compliance")):
		return ClassProxyBlocked
	case code == 402 || strings.Contains(s, "insufficient_quota") || strings.Contains(s, "insufficient balance") || strings.Contains(s, "billing depleted") || strings.Contains(s, "payment required"):
		return ClassBillingDepleted
	case strings.Contains(s, "location is not supported") || strings.Contains(s, "region_blocked") || strings.Contains(s, "region blocked") || strings.Contains(s, "failed_precondition") && strings.Contains(s, "location"):
		return ClassRegionBlocked
	case code == 429 || liv == "exhausted":
		// 429 can be RPM burst vs hard quota cap: if summary says quota-locked treat as quota_limited else rate_limited.
		if strings.Contains(s, "quota") && !strings.Contains(s, "rpm") {
			return ClassQuotaLimited
		}
		return ClassRateLimited
	case strings.Contains(s, "api key not valid") || strings.Contains(s, "api_key_invalid") || strings.Contains(s, "api key expired") ||
		strings.Contains(s, "access_token_type_unsupported") || strings.Contains(s, "invalid x-api-key") || strings.Contains(s, "invalid_api_key") || strings.Contains(s, "revoked"):
		return ClassRevoked
	case code == 401 || strings.Contains(s, "unauthenticated"):
		return ClassRevoked
	case code == 403 || strings.Contains(s, "permission_denied"):
		if strings.Contains(s, "has not been used") || strings.Contains(s, "service_disabled") || strings.Contains(s, "service_blocked") ||
			strings.Contains(s, "api not enabled") || strings.Contains(s, "restricted") || strings.Contains(s, "permission") {
			return ClassPermissionDenied403
		}
		return ClassPermissionDenied403
	case liv == "live" || coarse == "live" || code == 200:
		if strings.Contains(s, "model_callable") || strings.Contains(s, "generatecontent 200") || strings.Contains(s, "chat completions 200") || strings.Contains(s, "model callable") {
			return ClassLiveCallable
		}
		return ClassLive
	case code >= 500:
		return ClassServerError
	case coarse == "invalid":
		return ClassRevoked
	case coarse == "error":
		return ClassNetworkError
	}
	return ClassUnverified
}
