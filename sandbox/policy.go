package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Metadata and reserved private prefixes denied by default unless explicitly
// listed in SAFEGUARD_SCOPE_CIDRS (CONTRACT.md §§1, 5).
var defaultDeniedPrefixes = mustParsePrefixes([]string{
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"100.100.100.200/32", // Alibaba Cloud metadata
	"127.0.0.0/8",
	"168.63.129.16/32", // Azure wireserver / metadata
	"169.254.0.0/16",   // AWS/GCP/Azure link-local & 169.254.169.254 metadata
	"172.16.0.0/12",
	"192.168.0.0/16",
	"224.0.0.0/4",
	"240.0.0.0/4",
	"::/128",
	"::1/128",
	"fc00::/7",
	"fe80::/10",
	"fd00:ec2::254/128", // AWS IPv6 IMDS
	"ff00::/8",
	"2001::/23",     // IETF Protocol Assignments (Teredo 2001::/32, Benchmarking, ORCHID)
	"2001:db8::/32", // IPv6 documentation (RFC 3849)
	"3fff::/20",     // IPv6 documentation (RFC 9637)
	"2002::/16",     // 6to4 (RFC 3056, embeds arbitrary IPv4)
})

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

func mustParsePrefixes(raw []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

// EgressLogEntry is one JSON line logged per connection per CONTRACT.md §5.
type EgressLogEntry struct {
	TaskID     string `json:"task_id"`
	TS         string `json:"ts"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	ResolvedIP string `json:"resolved_ip"`
	Protocol   string `json:"protocol"`
	Decision   string `json:"decision"`
	Bytes      int64  `json:"bytes"`
	UpstreamID string `json:"upstream_id,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
	Attempts   int    `json:"attempts,omitempty"`
	StatusCode int    `json:"status_code,omitempty"`
}

const defaultEgressLogMaxMB = 10

func resolveEgressLogMaxBytes() int64 {
	raw := strings.TrimSpace(os.Getenv("SAFEGUARD_EGRESS_LOG_MAX_MB"))
	if raw == "" {
		return defaultEgressLogMaxMB << 20
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return defaultEgressLogMaxMB << 20
	}
	return n << 20
}

// EgressLogger writes JSONL connection records to stdout and optionally a per-task file.
type EgressLogger struct {
	mu       sync.Mutex
	stdout   io.Writer
	file     *os.File
	logPath  string
	written  int64
	maxBytes int64
	taskID   string
}

// NewEgressLogger creates a logger writing to stdout (or w) and optionally logPath.
func NewEgressLogger(taskID, logPath string, stdout io.Writer) *EgressLogger {
	if stdout == nil {
		stdout = os.Stdout
	}
	l := &EgressLogger{
		taskID:   taskID,
		stdout:   stdout,
		logPath:  strings.TrimSpace(logPath),
		maxBytes: resolveEgressLogMaxBytes(),
	}
	if l.logPath != "" {
		_ = os.MkdirAll(filepath.Dir(l.logPath), 0o755)
		if f, err := os.OpenFile(l.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			l.file = f
			if st, serr := f.Stat(); serr == nil {
				l.written = st.Size()
			}
		}
	}
	return l
}

func (l *EgressLogger) rotateLocked() {
	if l.file == nil || l.logPath == "" {
		return
	}
	_ = l.file.Close()
	l.file = nil
	_ = os.Rename(l.logPath, l.logPath+".1")
	if f, err := os.OpenFile(l.logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644); err == nil {
		l.file = f
		l.written = 0
	}
}

// Close closes the underlying log file if open.
func (l *EgressLogger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

// Log emits one JSONL line to both stdout and the per-task egress.jsonl file.
func (l *EgressLogger) Log(e EgressLogEntry) {
	if l == nil {
		return
	}
	if e.TaskID == "" {
		e.TaskID = l.taskID
	}
	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stdout != nil {
		_, _ = l.stdout.Write(raw)
	}
	if l.file != nil {
		if n, err := l.file.Write(raw); err == nil {
			l.written += int64(n)
			if l.maxBytes > 0 && l.written >= l.maxBytes {
				l.rotateLocked()
			}
		}
	}
}

// EgressPolicy enforces per-task domain/CIDR allowlists with DNS pinning.

// egressScopeHint makes sandbox egress denials non-silent regarding target-gate approvals.
const egressScopeHint = " (approve destination in Task Scope; target-gate approval only clears the tool gate and does not widen worker egress)"

type EgressPolicy struct {
	TaskID            string
	Domains           []string
	CIDRs             []netip.Prefix
	AllowPublicEgress bool
	DenyRules         []EgressDenyRule
	Resolver          func(ctx context.Context, host string) ([]netip.Addr, error)
	Dialer            func(ctx context.Context, network, addr string) (net.Conn, error)
	Logger            *EgressLogger
	// Never lists prefixes denied even when a scope CIDR covers them (the
	// Kubernetes backend passes cluster and metadata ranges here).
	Never []netip.Prefix

	domainSet        map[string]struct{}
	domainSetLen     int
	denyCompiledLen  int
	denyExactDomains map[string]struct{}
	denySuffixes     []string
	denyFuzzyDomains []string
	denyExactIPs     map[netip.Addr]struct{}
	denyCIDRs        []netip.Prefix
	denyFuzzyIPs     []string
	// Reload is panel-owned. The container proxy receives an immutable policy.
	Reload func(context.Context) (*EgressPolicy, error)
}

// SetDenyRules validates and compiles operator block rules onto p.
func (p *EgressPolicy) SetDenyRules(rules []EgressDenyRule) error {
	canon, err := ValidateDenyRules(rules)
	if err != nil {
		return err
	}
	p.DenyRules = canon
	p.compileDenyRules(canon)
	return nil
}

func (p *EgressPolicy) compileDenyRules(rules []EgressDenyRule) {
	p.denyCompiledLen = len(rules)
	p.denyExactDomains = nil
	p.denySuffixes = nil
	p.denyFuzzyDomains = nil
	p.denyExactIPs = nil
	p.denyCIDRs = nil
	p.denyFuzzyIPs = nil
	for _, r := range rules {
		switch r.Kind {
		case "exact_domain":
			if p.denyExactDomains == nil {
				p.denyExactDomains = make(map[string]struct{})
			}
			p.denyExactDomains[r.Pattern] = struct{}{}
		case "domain_suffix":
			p.denySuffixes = append(p.denySuffixes, r.Pattern)
		case "fuzzy_domain":
			p.denyFuzzyDomains = append(p.denyFuzzyDomains, r.Pattern)
		case "exact_ip":
			if addr, err := netip.ParseAddr(r.Pattern); err == nil {
				if p.denyExactIPs == nil {
					p.denyExactIPs = make(map[netip.Addr]struct{})
				}
				p.denyExactIPs[addr.Unmap()] = struct{}{}
			}
		case "cidr":
			if pfx, err := netip.ParsePrefix(r.Pattern); err == nil {
				p.denyCIDRs = append(p.denyCIDRs, pfx.Masked())
			}
		case "fuzzy_ip":
			p.denyFuzzyIPs = append(p.denyFuzzyIPs, r.Pattern)
		}
	}
}

func (p *EgressPolicy) isBlockedHost(host string) bool {
	if len(p.DenyRules) == 0 {
		return false
	}
	cd := canonicalDenyDomain(host)
	if cd == "" {
		return false
	}
	if p.denyCompiledLen == len(p.DenyRules) {
		if _, ok := p.denyExactDomains[cd]; ok {
			return true
		}
		for _, suffix := range p.denySuffixes {
			if cd == suffix || (len(cd) > len(suffix) && cd[len(cd)-len(suffix)-1] == '.' && strings.HasSuffix(cd, suffix)) {
				return true
			}
		}
		for _, sub := range p.denyFuzzyDomains {
			if sub != "" && strings.Contains(cd, sub) {
				return true
			}
		}
		return false
	}
	for _, r := range p.DenyRules {
		switch strings.ToLower(strings.TrimSpace(r.Kind)) {
		case "exact_domain":
			if cd == canonicalDenyDomain(r.Pattern) {
				return true
			}
		case "domain_suffix":
			trimmed := strings.TrimSpace(r.Pattern)
			if rest, ok := strings.CutPrefix(trimmed, "*."); ok {
				trimmed = rest
			} else {
				trimmed = strings.TrimPrefix(trimmed, ".")
			}
			want := canonicalDenyDomain(trimmed)
			if want != "" && (cd == want || strings.HasSuffix(cd, "."+want)) {
				return true
			}
		case "fuzzy_domain":
			sub := canonicalDenyDomain(r.Pattern)
			if sub != "" && strings.Contains(cd, sub) {
				return true
			}
		}
	}
	return false
}

func (p *EgressPolicy) isBlockedAddr(addr netip.Addr) bool {
	if len(p.DenyRules) == 0 || !addr.IsValid() {
		return false
	}
	addr = addr.Unmap().WithZone("")
	ipStr := addr.String()
	if p.denyCompiledLen == len(p.DenyRules) {
		if _, ok := p.denyExactIPs[addr]; ok {
			return true
		}
		for _, pfx := range p.denyCIDRs {
			if pfx.Contains(addr) {
				return true
			}
		}
		for _, sub := range p.denyFuzzyIPs {
			if sub != "" && strings.Contains(ipStr, sub) {
				return true
			}
		}
		return false
	}
	for _, r := range p.DenyRules {
		switch strings.ToLower(strings.TrimSpace(r.Kind)) {
		case "exact_ip":
			if want, err := netip.ParseAddr(strings.TrimSpace(r.Pattern)); err == nil && want.Unmap().WithZone("") == addr {
				return true
			}
		case "cidr":
			if pfx, err := netip.ParsePrefix(strings.TrimSpace(r.Pattern)); err == nil {
				if pfx.Addr().Is4In6() && pfx.Bits() >= 96 {
					pfx = netip.PrefixFrom(pfx.Addr().Unmap(), pfx.Bits()-96)
				}
				if pfx.Masked().Contains(addr) {
					return true
				}
			}
		case "fuzzy_ip":
			pat := strings.ToLower(strings.TrimSpace(r.Pattern))
			if wa, err := netip.ParseAddr(pat); err == nil {
				pat = wa.Unmap().WithZone("").String()
			}
			if pat != "" && strings.Contains(ipStr, pat) {
				return true
			}
		}
	}
	return false
}

// IsDefaultDeniedAddr reports whether addr falls in any reserved, loopback,
// private, CGNAT, link-local, cloud-metadata, multicast, or non-global range.
func IsDefaultDeniedAddr(addr netip.Addr) bool {
	return isDefaultDeniedAddr(addr) || IsNeverAllowedIP(addr)
}

// PrefixOverlapsDefaultDenied reports whether pfx covers any reserved, private,
// loopback, link-local, metadata, multicast, or non-global IPv6 address.
func PrefixOverlapsDefaultDenied(pfx netip.Prefix) bool {
	if !pfx.IsValid() || pfx.Bits() == 0 {
		return true
	}
	if pfx.Addr().Is4In6() {
		if pfx.Bits() < 96 {
			return true
		}
		pfx = netip.PrefixFrom(pfx.Addr().Unmap(), pfx.Bits()-96)
	}
	pfx = pfx.Masked()
	if pfx.Addr().Is6() {
		if pfx.Bits() < ipv6GlobalUnicast.Bits() || !ipv6GlobalUnicast.Contains(pfx.Addr()) {
			return true
		}
	}
	for _, d := range defaultDeniedPrefixes {
		if pfx.Overlaps(d) {
			return true
		}
	}
	for _, raw := range neverCIDRs {
		if n := netip.MustParsePrefix(raw); pfx.Overlaps(n) {
			return true
		}
	}
	return pfx.Overlaps(nat64WKP)
}

// PrefixWithinDefaultDenied reports whether every address in pfx falls inside
// one of the default-denied ranges (private, reserved, loopback, metadata,
// non-global IPv6, never-list, or the NAT64 well-known prefix). A broad prefix
// that merely overlaps those ranges while also spanning public addresses — for
// example 0.0.0.0/0 — returns false: it cannot be auto-approved as a public
// scope, because approving it would open private ranges as well.
func PrefixWithinDefaultDenied(pfx netip.Prefix) bool {
	if !pfx.IsValid() {
		return false
	}
	pfx = pfx.Masked()
	if pfx.Bits() == 0 {
		return false
	}
	for _, raw := range neverCIDRs {
		if d := netip.MustParsePrefix(raw); d.Bits() <= pfx.Bits() && d.Contains(pfx.Addr()) {
			return true
		}
	}
	if nat64WKP.Bits() <= pfx.Bits() && nat64WKP.Contains(pfx.Addr()) {
		return true
	}
	for _, d := range defaultDeniedPrefixes {
		if d.Bits() <= pfx.Bits() && d.Contains(pfx.Addr()) {
			return true
		}
	}
	return false
}

// IsNeverAllowedIP checks the common runner hard denies without resolving a name.
// Runner-specific networks are checked by the runtime proxy.
func IsNeverAllowedIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range neverCIDRs {
		if netip.MustParsePrefix(prefix).Contains(addr) {
			return true
		}
	}
	if nat64WKP.Contains(addr) {
		b := addr.As16()
		return isDefaultDeniedAddr(netip.AddrFrom4([4]byte(b[12:])))
	}
	return false
}

// HostInScope checks a declaration without DNS. Runtime address checks still apply.
func (p *EgressPolicy) HostInScope(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		if p.isBlockedAddr(addr) || p.inNever(addr) {
			return false
		}
		if p.ipInScopeCIDR(addr) {
			return true
		}
		return p.AllowPublicEgress && !IsDefaultDeniedAddr(addr)
	}
	if p.isBlockedHost(host) {
		return false
	}
	return p.domainAllowed(host) || p.AllowPublicEgress
}

// NewEgressPolicy parses suffixes, exact hosts (=name) and IP/CIDR entries.
func NewEgressPolicy(taskID string, domains, cidrs []string, logger *EgressLogger) (*EgressPolicy, error) {
	p := &EgressPolicy{
		TaskID: taskID,
		Logger: logger,
	}
	if len(domains) > 0 {
		p.Domains = make([]string, 0, len(domains))
		p.domainSet = make(map[string]struct{}, len(domains))
	}
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSpace(d))
		if strings.HasPrefix(d, ExactDomainPrefix) {
			if _, ok := canonScopeDomainEntry(d); !ok {
				return nil, fmt.Errorf("invalid exact domain scope")
			}
		}
		d = strings.TrimPrefix(d, "*.")
		d = strings.TrimPrefix(d, ".")
		d = strings.TrimSuffix(d, ".")
		if d != "" {
			p.Domains = append(p.Domains, d)
			p.domainSet[d] = struct{}{}
		}
	}
	p.domainSetLen = len(p.Domains)
	if len(cidrs) > 0 {
		p.CIDRs = make([]netip.Prefix, 0, len(cidrs))
	}
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.IndexByte(raw, '/') >= 0 {
			pfx, err := netip.ParsePrefix(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid scope CIDR %q: %w", raw, err)
			}
			p.CIDRs = append(p.CIDRs, pfx.Masked())
		} else {
			addr, err := netip.ParseAddr(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid scope IP %q: %w", raw, err)
			}
			addr = addr.Unmap()
			p.CIDRs = append(p.CIDRs, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return p, nil
}

// ParseCSV splits a comma-separated environment value into trimmed non-empty items.
func ParseCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func toLowerFast(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 0x80 {
			return strings.ToLower(s)
		}
	}
	return s
}

func (p *EgressPolicy) domainAllowed(host string) bool {
	h := toLowerFast(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	if p.domainSet != nil && len(p.Domains) == p.domainSetLen {
		if _, exact := p.domainSet[ExactDomainPrefix+h]; exact {
			return true
		}
		for rem := h; ; {
			if _, ok := p.domainSet[rem]; ok {
				return true
			}
			dot := strings.IndexByte(rem, '.')
			if dot < 0 || dot+1 >= len(rem) {
				return false
			}
			rem = rem[dot+1:]
		}
	}
	for _, suffix := range p.Domains {
		if exact, ok := strings.CutPrefix(suffix, ExactDomainPrefix); ok {
			if h == exact {
				return true
			}
			continue
		}
		if h == suffix || (len(h) > len(suffix) && h[len(h)-len(suffix)-1] == '.' && strings.HasSuffix(h, suffix)) {
			return true
		}
	}
	return false
}

// AllowsDomain reports whether host matches the scope domains, the check
// ResolveAndCheck makes on a name before it resolves it. It resolves nothing.
func (p *EgressPolicy) AllowsDomain(host string) bool {
	current, err := p.current(context.Background())
	if err != nil || current.isBlockedHost(host) {
		return false
	}
	return current.domainAllowed(host) || current.AllowPublicEgress
}

// Refresh only scope; preserve caller-owned transport and hard-deny constraints.
func (p *EgressPolicy) current(ctx context.Context) (*EgressPolicy, error) {
	if p.Reload == nil {
		return p, nil
	}
	fresh, err := p.Reload(ctx)
	if err != nil {
		return nil, err
	}
	if fresh == nil {
		return nil, errors.New("egress policy refresh returned no policy")
	}
	current := *fresh
	current.Reload = nil
	current.Never = append(append([]netip.Prefix{}, fresh.Never...), p.Never...)
	if len(p.DenyRules) > 0 {
		merged := append(append([]EgressDenyRule{}, fresh.DenyRules...), p.DenyRules...)
		if err := current.SetDenyRules(merged); err != nil {
			return nil, err
		}
	} else if len(fresh.DenyRules) > 0 && fresh.denyCompiledLen != len(fresh.DenyRules) {
		current.compileDenyRules(fresh.DenyRules)
	}
	if p.Resolver != nil {
		current.Resolver = p.Resolver
	}
	if p.Dialer != nil {
		current.Dialer = p.Dialer
	}
	if p.Logger != nil {
		current.Logger = p.Logger
	}
	return &current, nil
}

func (p *EgressPolicy) inNever(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, pfx := range p.Never {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// ipInScopeCIDR reports whether a scope CIDR opens addr. A NAT64 gateway
// connects 64:ff9b::a.b.c.d (nat64WKP) to a.b.c.d, so no scope opens such an
// address when a.b.c.d is in Never or default-denied. RFC 6052 does not allow
// that prefix for non-global IPv4, and the Kubernetes backend's never-list
// holds the same forms.
func (p *EgressPolicy) ipInScopeCIDR(addr netip.Addr) bool {
	addr = addr.Unmap()
	if p.inNever(addr) {
		return false
	}
	if nat64WKP.Contains(addr) {
		b := addr.As16()
		if v4 := netip.AddrFrom4([4]byte(b[12:])); p.inNever(v4) || isDefaultDeniedAddr(v4) {
			return false
		}
	}
	for _, pfx := range p.CIDRs {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func isDefaultDeniedAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	// Only allow public global unicast IPv6 (2000::/3) minus special-use/transition
	// prefixes in defaultDeniedPrefixes; everything else requires SAFEGUARD_SCOPE_CIDRS.
	if addr.Is6() {
		if !ipv6GlobalUnicast.Contains(addr) {
			return true
		}
		for _, pfx := range defaultDeniedPrefixes {
			if pfx.Contains(addr) {
				return true
			}
		}
		return false
	}
	if !addr.Is4() {
		return true
	}
	b := addr.As4()
	switch b[0] {
	case 0, 10, 127:
		return true // 0.0.0.0/8, 10.0.0.0/8, 127.0.0.0/8
	case 100:
		return (b[1] >= 64 && b[1] <= 127) || (b[1] == 100 && b[2] == 100 && b[3] == 200) // 100.64.0.0/10, 100.100.100.200/32
	case 168:
		return b[1] == 63 && b[2] == 129 && b[3] == 16 // 168.63.129.16/32
	case 169:
		return b[1] == 254 // 169.254.0.0/16
	case 172:
		return b[1] >= 16 && b[1] <= 31 // 172.16.0.0/12
	case 192:
		return b[1] == 168 // 192.168.0.0/16
	default:
		return b[0] >= 224 // 224.0.0.0/4, 240.0.0.0/4
	}
}

type resolverCtxKey struct{}

// WithResolver returns ctx carrying fn: a policy without its own Resolver
// resolves names through fn for calls made with ctx (or a context derived from
// it). It is the seam tests use to answer lookups without the network, for the
// policies the panel tools build themselves; production code does not set it.
func WithResolver(ctx context.Context, fn func(ctx context.Context, host string) ([]netip.Addr, error)) context.Context {
	return context.WithValue(ctx, resolverCtxKey{}, fn)
}

func (p *EgressPolicy) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	var ips []netip.Addr
	var err error
	switch {
	case p.Resolver != nil:
		ips, err = p.Resolver(ctx, host)
	default:
		if fn, ok := ctx.Value(resolverCtxKey{}).(func(ctx context.Context, host string) ([]netip.Addr, error)); ok && fn != nil {
			ips, err = fn(ctx, host)
		} else {
			ips, err = lookupCachedNetIP(ctx, host)
		}
	}
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if ip.Zone() == "" {
			ip = ip.Unmap()
		}
		out = append(out, ip)
	}
	return out, nil
}

// ResolveAndCheck validates host against the allowlist, resolves DNS once if host is
// a domain name, checks every resolved IP against default-deny/private/metadata/non-public
// rules, and returns the pinned IP address to dial directly (zero rebinding window).
// On dual-stack hosts it prefers an allowed IPv4 address over IPv6.
func (p *EgressPolicy) ResolveAndCheck(ctx context.Context, host string) (netip.Addr, error) {
	if p.Reload != nil {
		current, err := p.current(ctx)
		if err != nil {
			return netip.Addr{}, err
		}
		return current.ResolveAndCheck(ctx, host)
	}
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if h == "" {
		return netip.Addr{}, errors.New("egress denied: empty host")
	}

	// Literal IP target: check operator block & hard-deny rules first, then allow
	// if explicitly scoped or public when AllowPublicEgress is active.
	if addr, err := netip.ParseAddr(h); err == nil {
		addr = addr.Unmap()
		if p.isBlockedAddr(addr) {
			return addr, fmt.Errorf("egress denied: IP %s matched operator block rule", addr)
		}
		if p.inNever(addr) {
			return addr, fmt.Errorf("egress denied: IP %s is in hard-denied range", addr)
		}
		if p.ipInScopeCIDR(addr) {
			return addr, nil
		}
		if p.AllowPublicEgress && !IsDefaultDeniedAddr(addr) {
			return addr, nil
		}
		return addr, fmt.Errorf("egress denied: IP %s is not in task scope CIDRs%s", addr, egressScopeHint)
	}

	// Domain target: operator block rules precede scope/public checks before DNS lookup.
	if p.isBlockedHost(h) {
		return netip.Addr{}, fmt.Errorf("egress denied: domain %q matched operator block rule", h)
	}
	if !p.domainAllowed(h) && !p.AllowPublicEgress {
		return netip.Addr{}, fmt.Errorf("egress denied: domain %q is not in task scope%s", h, egressScopeHint)
	}

	addrs, err := p.resolve(ctx, h)
	if err != nil || len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("egress denied: dns lookup failed for %q: %v", h, err)
	}
	// Prefer an allowed IPv4 address over IPv6 so dual-stack domains work on
	// IPv4-only Docker/Kubernetes egress networks where DialPinned dials once.
	var fallbackV6 netip.Addr
	var blockedAddr netip.Addr
	for _, rawAddr := range addrs {
		addr := rawAddr.Unmap()
		if p.isBlockedAddr(addr) {
			if !blockedAddr.IsValid() {
				blockedAddr = addr
			}
			continue
		}
		allowed := (rawAddr.Zone() == "" && p.ipInScopeCIDR(addr)) || (!isDefaultDeniedAddr(rawAddr) && !p.inNever(addr))
		if !allowed {
			continue
		}
		if addr.Is4() {
			return addr, nil
		}
		if !fallbackV6.IsValid() {
			fallbackV6 = addr
		}
	}
	if fallbackV6.IsValid() {
		return fallbackV6, nil
	}
	if blockedAddr.IsValid() {
		return blockedAddr, fmt.Errorf("egress denied: %q resolved to operator-blocked address %s", h, blockedAddr)
	}
	return addrs[0].Unmap(), fmt.Errorf("egress denied: %q resolved only to disallowed/private/non-public address %s", h, addrs[0].Unmap())
}

// DialPinned enforces the policy, pins the resolved IP, and dials directly to that IP.
func (p *EgressPolicy) DialPinned(ctx context.Context, host string, port int, protocol string) (net.Conn, netip.Addr, error) {
	if port <= 0 || port > 65535 {
		p.logDecision(host, port, "", protocol, "deny", 0)
		return nil, netip.Addr{}, fmt.Errorf("egress denied: invalid port %d", port)
	}
	addr, err := p.ResolveAndCheck(ctx, host)
	if err != nil {
		ipStr := ""
		if addr.IsValid() {
			ipStr = addr.String()
		}
		p.logDecision(host, port, ipStr, protocol, "deny", 0)
		return nil, addr, err
	}
	conn, err := p.DialResolved(ctx, host, port, addr, protocol)
	if err != nil {
		return nil, addr, err
	}
	return conn, addr, nil
}

// DialResolved dials an address that a preceding ResolveAndCheck approved for
// host, without resolving again. It logs a failed connection as an error.
func (p *EgressPolicy) DialResolved(ctx context.Context, host string, port int, addr netip.Addr, protocol string) (net.Conn, error) {
	target := net.JoinHostPort(addr.String(), strconv.Itoa(port))
	dialFn := p.Dialer
	if dialFn == nil {
		d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		dialFn = d.DialContext
	}
	conn, err := dialFn(ctx, "tcp", target)
	if err != nil {
		p.logDecision(host, port, addr.String(), protocol, "error", 0)
		return nil, err
	}
	return conn, nil
}

func (p *EgressPolicy) logDecision(host string, port int, ip, protocol, decision string, n int64) {
	p.logDecisionMeta(host, port, ip, protocol, decision, n, UpstreamMeta{})
}

func (p *EgressPolicy) logDecisionMeta(host string, port int, ip, protocol, decision string, n int64, meta UpstreamMeta) {
	if p.Logger != nil {
		p.Logger.Log(EgressLogEntry{
			TaskID:     p.TaskID,
			Host:       host,
			Port:       port,
			ResolvedIP: ip,
			Protocol:   protocol,
			Decision:   decision,
			Bytes:      n,
			UpstreamID: meta.ProxyID,
			ErrorCode:  meta.ErrorCode,
			Attempts:   meta.Attempts,
			StatusCode: meta.StatusCode,
		})
	}
}

// CheckURL validates a navigation/fetch URL against the task scope allowlist.
// Only http/https/ws/wss schemes are permitted. Literal IPs must match
// ScopeCIDRs (blocking IMDS, loopback, RFC1918, and arbitrary non-scope IPs).
// Domains must match ScopeDomains and must resolve, and every resolved address
// must be allowed: a lookup error or an empty answer is a denial, and so is a
// name answering a public address next to a private/IMDS/non-public one. CheckURL
// pins nothing, and the connection may be made by someone else (a proxy, the
// browser) that picks any of the answers.
func (p *EgressPolicy) CheckURL(ctx context.Context, rawURL string) error {
	if p.Reload != nil {
		current, err := p.current(ctx)
		if err != nil {
			return err
		}
		return current.CheckURL(ctx, rawURL)
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("egress denied: empty URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("egress denied: invalid URL %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "http", "https", "ws", "wss":
	default:
		return fmt.Errorf("egress denied: scheme %q is not allowed in sandbox mode", scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return fmt.Errorf("egress denied: URL %q has no host", rawURL)
	}
	// Literal IP target: block rules & Never always apply; otherwise ScopeCIDRs or public when AllowPublicEgress is set.
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if p.isBlockedAddr(addr) {
			return fmt.Errorf("egress denied: IP %s matched operator block rule", addr)
		}
		if p.inNever(addr) {
			return fmt.Errorf("egress denied: IP %s is in hard-denied range", addr)
		}
		if p.ipInScopeCIDR(addr) {
			return nil
		}
		if p.AllowPublicEgress && !IsDefaultDeniedAddr(addr) {
			return nil
		}
		return fmt.Errorf("egress denied: IP %s is not in task scope CIDRs%s", addr, egressScopeHint)
	}
	if p.isBlockedHost(host) {
		return fmt.Errorf("egress denied: domain %q matched operator block rule", host)
	}
	if !p.domainAllowed(host) && !p.AllowPublicEgress {
		return fmt.Errorf("egress denied: domain %q is not in task scope%s", host, egressScopeHint)
	}
	addrs, err := p.resolve(ctx, host)
	if err != nil {
		return fmt.Errorf("egress denied: dns lookup failed for %q: %v", host, err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("egress denied: dns lookup for %q returned no addresses", host)
	}
	for _, rawAddr := range addrs {
		addr := rawAddr.Unmap()
		if p.isBlockedAddr(addr) {
			return fmt.Errorf("egress denied: %q resolved to operator-blocked address %s", host, addr)
		}
		allowedByScope := rawAddr.Zone() == "" && p.ipInScopeCIDR(addr)
		if !allowedByScope && (isDefaultDeniedAddr(rawAddr) || p.inNever(addr)) {
			return fmt.Errorf("egress denied: %q resolved to disallowed/private/non-public address %s", host, addr)
		}
	}
	return nil
}
