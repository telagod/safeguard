package sandbox

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

var (
	// A scope domain: labels of letters, digits, '-' or '_', optionally "*." first.
	// Used as fallback for non-ASCII Unicode domains; ASCII domains use a zero-alloc fast path.
	scopeDomainRE = regexp.MustCompile(`^(\*\.)?[\p{L}\p{N}_-]+(\.[\p{L}\p{N}_-]+)*\.?$`)
)

func isValidTaskID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	c0 := id[0]
	if !(c0 >= 'a' && c0 <= 'z' || c0 >= 'A' && c0 <= 'Z' || c0 >= '0' && c0 <= '9') {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			return false
		}
		if c == '.' && id[i-1] == '.' {
			return false
		}
	}
	return true
}

func isValidEnvName(k string) bool {
	if len(k) == 0 || len(k) > 128 {
		return false
	}
	c0 := k[0]
	if !(c0 >= 'A' && c0 <= 'Z' || c0 >= 'a' && c0 <= 'z' || c0 == '_') {
		return false
	}
	for i := 1; i < len(k); i++ {
		c := k[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func toUpperFast(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 0x80 {
			return strings.ToUpper(s)
		}
	}
	return s
}

// MaxScopeEntries caps scope_domains and scope_cidrs (each) in one request, and
// MaxScopeBytes their comma-joined length: the egress proxy gets each list as one
// environment string, which Linux limits to 128 KiB.
const (
	MaxScopeEntries    = 8192
	MaxScopeBytes      = 120 << 10
	MaxDenyRuleEntries = 2048
)

// ValidateTaskID verifies a task ID is safe for Docker names, labels, and workspace paths.
func ValidateTaskID(id string) error {
	if id != strings.TrimSpace(id) || !isValidTaskID(id) {
		return fmt.Errorf("%w: invalid task id %q", ErrBadRequest, id)
	}
	return nil
}

// IsForbiddenEnvName reports whether name matches any forbidden secret/cloud/DB pattern
// pinned in CONTRACT.md §3: SAFEGUARD_*, *_KEY, *_TOKEN, *_PASSWORD, *_SECRET, PG*, AWS_*, GCP_*, AZURE_*.
func IsForbiddenEnvName(name string) bool {
	u := toUpperFast(strings.TrimSpace(name))
	if u == "" {
		return true
	}
	if strings.HasPrefix(u, "SAFEGUARD_") || strings.HasPrefix(u, "PG") ||
		strings.HasPrefix(u, "AWS_") || strings.HasPrefix(u, "GCP_") || strings.HasPrefix(u, "AZURE_") {
		return true
	}
	return strings.HasSuffix(u, "_KEY") || strings.HasSuffix(u, "_TOKEN") ||
		strings.HasSuffix(u, "_PASSWORD") || strings.HasSuffix(u, "_SECRET")
}

// isReservedEnvName reports whether name is set by the worker itself (proxy
// routing, PATH, where Python reads bytecode) or makes a shell, the loader or
// Python run code the command did not ask for (LD_*, BASH_ENV, ENV, GCONV_PATH,
// PYTHONPATH). A request may not set these in either backend.
func isReservedEnvName(name string) bool {
	u := toUpperFast(name)
	switch u {
	case "PATH", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"PYTHONPYCACHEPREFIX", "PYTHONDONTWRITEBYTECODE", "PYTHONNOUSERSITE",
		"BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS", "PS4", "IFS", "PROMPT_COMMAND",
		"GCONV_PATH", "GLIBC_TUNABLES", "PYTHONPATH", "PYTHONSTARTUP", "PYTHONHOME",
		"NODE_OPTIONS", "PERL5OPT", "PERL5LIB", "RUBYOPT", "JAVA_TOOL_OPTIONS",
		"GIT_SSH_COMMAND", "GIT_CONFIG_PARAMETERS":
		return true
	}
	return strings.HasPrefix(u, "LD_")
}

// ValidateEnv rejects forbidden or reserved variable names, invalid names, NUL bytes, or values > 8192 bytes.
// Per CONTRACT.md §3 this is always a 400 validation error, never a silent drop.
func ValidateEnv(env map[string]string) error {
	for k, v := range env {
		if !isValidEnvName(k) {
			return fmt.Errorf("%w: invalid env variable name %q", ErrBadRequest, k)
		}
		if IsForbiddenEnvName(k) || isReservedEnvName(k) {
			return fmt.Errorf("%w: forbidden env variable %q", ErrBadRequest, k)
		}
		if len(v) > MaxEnvValueBytes {
			return fmt.Errorf("%w: env variable %q exceeds %d bytes", ErrBadRequest, k, MaxEnvValueBytes)
		}
		if strings.IndexByte(v, 0) >= 0 {
			return fmt.Errorf("%w: env variable %q contains NUL byte", ErrBadRequest, k)
		}
	}
	return nil
}

// FilterPanelEnv strips forbidden variables from an ambient/session env slice before
// sending additive env vars from the panel to the runner (the runner still validates strictly).
func FilterPanelEnv(kvs []string) map[string]string {
	out := make(map[string]string)
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isValidEnvName(k) || IsForbiddenEnvName(k) || isReservedEnvName(k) || len(v) > MaxEnvValueBytes || strings.IndexByte(v, 0) >= 0 {
			continue
		}
		// Never override worker home variables from panel process env.
		switch toUpperFast(k) {
		case "HOME", "XDG_CACHE_HOME":
			continue
		// The panel's CA trust variables point at the panel's recording-proxy
		// CA (e.g. /app/data/traffic/_ca/mitmproxy-ca-cert.pem), which is not
		// mounted in the worker container. The sandbox egress proxy is a plain
		// CONNECT forwarder that preserves destination certificates, so the
		// worker must keep its own system CA bundle.
		case "SSL_CERT_FILE", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "GIT_SSL_CAINFO", "NODE_EXTRA_CA_CERTS":
			continue
		}
		out[k] = v
	}
	return out
}

// ValidateExecRequest validates and normalizes an ExecRequest in place.
func ValidateExecRequest(req *ExecRequest) error {
	if req == nil {
		return fmt.Errorf("%w: missing request body", ErrBadRequest)
	}
	if len(req.Argv) == 0 || strings.TrimSpace(req.Argv[0]) == "" {
		return fmt.Errorf("%w: argv must be non-empty", ErrBadRequest)
	}
	for i, arg := range req.Argv {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: argv[%d] contains NUL byte", ErrBadRequest, i)
		}
	}
	if req.TimeoutMS < 0 || req.TimeoutMS > MaxTimeoutMS {
		return fmt.Errorf("%w: timeout_ms must be between 0 and %d", ErrBadRequest, MaxTimeoutMS)
	}
	if req.TimeoutMS == 0 {
		req.TimeoutMS = DefaultTimeoutMS
	}
	if strings.TrimSpace(req.Workdir) == "" {
		req.Workdir = "/workspace"
	} else {
		clean := path.Clean(req.Workdir)
		if clean != "/workspace" && !strings.HasPrefix(clean, "/workspace/") {
			return fmt.Errorf("%w: workdir must stay inside /workspace (got %q)", ErrBadRequest, req.Workdir)
		}
		req.Workdir = clean
	}
	if len(req.ScopeDomains) > MaxScopeEntries || len(req.ScopeCIDRs) > MaxScopeEntries {
		return fmt.Errorf("%w: more than %d scope entries", ErrBadRequest, MaxScopeEntries)
	}
	var d1, d2 int
	req.ScopeDomains, d1 = filterScope(req.ScopeDomains, canonScopeDomainEntry)
	req.ScopeCIDRs, d2 = filterScope(req.ScopeCIDRs, canonScopeCIDR)
	req.droppedScope = d1 + d2
	if joinedLen(req.ScopeDomains) > MaxScopeBytes || joinedLen(req.ScopeCIDRs) > MaxScopeBytes {
		return fmt.Errorf("%w: scope lists longer than %d bytes", ErrBadRequest, MaxScopeBytes)
	}
	if len(req.DenyRules) > 0 {
		canonDeny, err := ValidateDenyRules(req.DenyRules)
		if err != nil {
			return err
		}
		req.DenyRules = canonDeny
	}
	return ValidateEnv(req.Env)
}

// filterScope keeps the canonical form of each entry canon accepts and returns
// the number rejected. Backends join scope entries with commas into the egress
// proxy's environment, so only the canonical form (which never holds a comma,
// space or IPv6 zone) is passed on, and an invalid entry is dropped whole,
// never split. The panel builds scope from free-text fields, so one odd entry
// must not fail every command: a narrower scope fails closed at the
// deny-by-default proxy.
func filterScope(entries []string, canon func(string) (string, bool)) (kept []string, dropped int) {
	kept = make([]string, 0, len(entries))
	for _, e := range entries {
		if c, ok := canon(e); ok {
			kept = append(kept, c)
		} else {
			dropped++
		}
	}
	return kept, dropped
}

func joinedLen(entries []string) int {
	n := 0
	for _, e := range entries {
		n += len(e) + 1
	}
	return n
}

// Exact hosts use a non-DNS prefix on the existing scope wire (including
// MCP, proxy environment and policy fingerprint). Older runners drop the
// unrecognised entry rather than granting the parent suffix.
const ExactDomainPrefix = "="

func canonScopeDomainEntry(d string) (string, bool) {
	host, exact := strings.CutPrefix(d, ExactDomainPrefix)
	if !exact {
		return canonScopeDomain(d)
	}
	if strings.HasPrefix(host, "*.") {
		return d, false
	}
	name, ok := canonScopeDomain(host)
	return ExactDomainPrefix + name, ok
}

func canonScopeDomain(d string) (string, bool) {
	if len(d) == 0 || len(d) > 253 {
		return d, false
	}
	s := strings.TrimPrefix(d, "*.")
	if len(s) == 0 {
		return d, false
	}
	if s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	if len(s) == 0 {
		return d, false
	}
	labelLen := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			return d, scopeDomainRE.MatchString(d)
		}
		if c == '.' {
			if labelLen == 0 {
				return d, false
			}
			labelLen = 0
			continue
		}
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return d, false
		}
		labelLen++
	}
	return d, labelLen > 0
}

// canonScopeCIDR returns a prefix or address in canonical form. An address with
// a zone is refused (the zone may hold any text, commas included), and an
// IPv4-mapped IPv6 entry becomes the IPv4 range it maps.
func canonScopeCIDR(c string) (string, bool) {
	if strings.IndexByte(c, '/') >= 0 {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return "", false
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked().String(), true
	}
	a, err := netip.ParseAddr(c)
	if err != nil || a.Zone() != "" {
		return "", false
	}
	return a.Unmap().String(), true
}

func canonicalDenyDomain(s string) string {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if d == "" {
		return ""
	}
	if ascii, err := idna.Lookup.ToASCII(d); err == nil && ascii != "" {
		return ascii
	}
	return d
}

// ValidateDenyRules validates, canonicalizes, deduplicates, and deterministically
// sorts egress block rules so runner policy and container fingerprints agree.
func ValidateDenyRules(rules []EgressDenyRule) ([]EgressDenyRule, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if len(rules) > MaxDenyRuleEntries {
		return nil, fmt.Errorf("%w: more than %d deny rules", ErrBadRequest, MaxDenyRuleEntries)
	}
	seen := make(map[EgressDenyRule]struct{}, len(rules))
	out := make([]EgressDenyRule, 0, len(rules))
	for _, r := range rules {
		kind := strings.ToLower(strings.TrimSpace(r.Kind))
		pat := strings.TrimSpace(r.Pattern)
		if kind == "" || pat == "" {
			return nil, fmt.Errorf("%w: empty deny rule kind or pattern", ErrBadRequest)
		}
		for _, ch := range pat {
			if unicode.IsControl(ch) {
				return nil, fmt.Errorf("%w: deny rule pattern contains control character", ErrBadRequest)
			}
		}
		var canon string
		switch kind {
		case "exact_domain":
			canon = canonicalDenyDomain(pat)
			if canon == "" {
				return nil, fmt.Errorf("%w: invalid exact_domain deny rule %q", ErrBadRequest, pat)
			}
		case "domain_suffix":
			trimmed := pat
			if rest, ok := strings.CutPrefix(trimmed, "*."); ok {
				trimmed = rest
			} else {
				trimmed = strings.TrimPrefix(trimmed, ".")
			}
			canon = canonicalDenyDomain(trimmed)
			if canon == "" {
				return nil, fmt.Errorf("%w: invalid domain_suffix deny rule %q", ErrBadRequest, pat)
			}
		case "fuzzy_domain":
			canon = canonicalDenyDomain(pat)
			if canon == "" {
				return nil, fmt.Errorf("%w: invalid fuzzy_domain deny rule %q", ErrBadRequest, pat)
			}
		case "exact_ip":
			addr, err := netip.ParseAddr(pat)
			if err != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("%w: invalid exact_ip deny rule %q", ErrBadRequest, pat)
			}
			canon = addr.Unmap().String()
		case "cidr":
			pfx, err := netip.ParsePrefix(pat)
			if err != nil || pfx.Addr().Zone() != "" {
				return nil, fmt.Errorf("%w: invalid cidr deny rule %q", ErrBadRequest, pat)
			}
			if pfx.Addr().Is4In6() && pfx.Bits() >= 96 {
				pfx = netip.PrefixFrom(pfx.Addr().Unmap(), pfx.Bits()-96)
			}
			canon = pfx.Masked().String()
		case "fuzzy_ip":
			if addr, err := netip.ParseAddr(pat); err == nil {
				canon = addr.Unmap().WithZone("").String()
			} else {
				canon = strings.ToLower(pat)
			}
		default:
			return nil, fmt.Errorf("%w: unsupported deny rule kind %q", ErrBadRequest, kind)
		}
		item := EgressDenyRule{Kind: kind, Pattern: canon}
		if _, exists := seen[item]; !exists {
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Pattern < out[j].Pattern
	})
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxScopeBytes {
		return nil, fmt.Errorf("%w: deny rules payload longer than %d bytes", ErrBadRequest, MaxScopeBytes)
	}
	return out, nil
}
