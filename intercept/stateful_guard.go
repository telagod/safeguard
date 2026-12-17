package intercept

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// StatefulGuardEnv controls whether the per-(task, host) stateful destination
	// guard is active ("on" by default; "off"/"false"/"0"/"no" disables it).
	StatefulGuardEnv = "SAFEGUARD_STATEFUL_GUARD"
	// StatefulLeaseTTLEnv sets the heartbeat inactivity TTL in integer seconds
	// before a held mutation lease becomes stale and reclaimable (default 900).
	StatefulLeaseTTLEnv = "SAFEGUARD_STATEFUL_LEASE_TTL_S"
	// DefaultStatefulLeaseTTL is 900s (15m): provides a 300s safety margin over
	// Norma's 600s maximum Bash tool timeout so a single legitimate long tool
	// call cannot lose its lease mid-call while a pathological hang (ignoring
	// context past 900s) still frees the host.
	//
	// Residual risk: if a subprocess ignores cancellation and remains in-flight
	// past the 900s TTL, another intent may take over the lease; any subsequent
	// mutation call from the old holder is rejected once the new holder owns it.
	DefaultStatefulLeaseTTL    = 900 * time.Second
	maxStatefulLeaseTTLSeconds = 86400 // 24h cap to prevent time.Duration overflow

	DefaultLeaseWait = 120 * time.Second
	MaxLeaseWait     = 300 * time.Second
)

// StatefulGuardEnabled reports whether the stateful destination guard is enabled
// (default on; disabled only by SAFEGUARD_STATEFUL_GUARD=off|false|0|no,
// case-insensitive).
func StatefulGuardEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(StatefulGuardEnv))) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// StatefulLeaseTTL returns the mutation-lease heartbeat TTL configured via
// SAFEGUARD_STATEFUL_LEASE_TTL_S (integer seconds), defaulting to 900s.
// Zero, negative, non-numeric, or oversized values (>86400s) fall back safely
// to DefaultStatefulLeaseTTL without disabling the guard or overflowing.
func StatefulLeaseTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv(StatefulLeaseTTLEnv))
	if raw == "" {
		return DefaultStatefulLeaseTTL
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 || secs > maxStatefulLeaseTTLSeconds {
		return DefaultStatefulLeaseTTL
	}
	return time.Duration(secs) * time.Second
}

// LeaseStatus describes an active (or stale) per-host mutation lease.
type LeaseStatus struct {
	Host                    string    `json:"host"`
	HolderIntentID          int64     `json:"holder_intent_id"`
	AcquiredAt              time.Time `json:"acquired_at"`
	AgeSeconds              int64     `json:"age_seconds"`
	LastHeartbeat           time.Time `json:"last_heartbeat"`
	LastHeartbeatAgeSeconds int64     `json:"last_heartbeat_age_seconds"`
	TTLSeconds              int64     `json:"ttl_seconds"`
	Stale                   bool      `json:"stale"`
}

// WaitLeaseResult is returned by WaitForMutationLease / the wait_for_lease tool.
type WaitLeaseResult struct {
	Acquired                bool   `json:"acquired"`
	Host                    string `json:"host"`
	HolderIntentID          int64  `json:"holder_intent_id"`
	WaitedSeconds           int64  `json:"waited_s"`
	LastHeartbeatAgeSeconds int64  `json:"last_heartbeat_age_s"`
	TTLSeconds              int64  `json:"ttl_s"`
	Stale                   bool   `json:"stale"`
}

type mutationLease struct {
	intentID   int64
	acquiredAt time.Time
	lastBeat   time.Time
}

// StatefulTargetGuard enforces two per-(task, host) safety invariants on
// stateful targets, completely independent of the MITM traffic store:
//  1. Pre-mutation baseline gate: any mutating HTTP call is refused until at
//     least one read-only GET/HEAD call to that task+host has completed.
//  2. Mutation lease: only one intent per task may hold the mutation lease for
//     a given host at a time (scoped to the intent run, kept alive by tool
//     heartbeats up to SAFEGUARD_STATEFUL_LEASE_TTL_S); read-only calls remain parallel.
type StatefulTargetGuard struct {
	mu        sync.Mutex
	leases    map[string]mutationLease // taskID+"\x00"+host -> lease entry
	baselines map[string]bool          // taskID+"\x00"+host -> true once read-only GET completed
	now       func() time.Time
}

func NewStatefulTargetGuard() *StatefulTargetGuard {
	return &StatefulTargetGuard{
		leases:    map[string]mutationLease{},
		baselines: map[string]bool{},
		now:       time.Now,
	}
}

// SetClock overrides the clock used for lease timestamps and staleness checks (tests).
func (g *StatefulTargetGuard) SetClock(fn func() time.Time) {
	if g == nil || fn == nil {
		return
	}
	g.mu.Lock()
	g.now = fn
	g.mu.Unlock()
}

func (g *StatefulTargetGuard) clockNow() time.Time {
	if g.now != nil {
		return g.now().UTC()
	}
	return time.Now().UTC()
}

func (g *StatefulTargetGuard) effectiveTTL() time.Duration {
	return StatefulLeaseTTL()
}

// EffectiveTTL returns the heartbeat TTL currently applied by this guard.
func (g *StatefulTargetGuard) EffectiveTTL() time.Duration {
	if g == nil {
		return StatefulLeaseTTL()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.effectiveTTL()
}

type statefulGuardKey struct{}
type statefulActorKey struct{}

// StatefulActor identifies the task and intent executing a tool call.
type StatefulActor struct {
	TaskID   string
	IntentID int64
}

func WithStatefulGuard(ctx context.Context, g *StatefulTargetGuard) context.Context {
	if g == nil {
		return ctx
	}
	return context.WithValue(ctx, statefulGuardKey{}, g)
}

func StatefulGuardFromContext(ctx context.Context) *StatefulTargetGuard {
	g, _ := ctx.Value(statefulGuardKey{}).(*StatefulTargetGuard)
	return g
}

func WithStatefulActor(ctx context.Context, taskID string, intentID int64) context.Context {
	return context.WithValue(ctx, statefulActorKey{}, StatefulActor{TaskID: taskID, IntentID: intentID})
}

func StatefulActorFromContext(ctx context.Context) (StatefulActor, bool) {
	a, ok := ctx.Value(statefulActorKey{}).(StatefulActor)
	return a, ok && a.TaskID != ""
}

func canonicalHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.TrimSuffix(h, ".")
}

func canonicalGuardKey(taskID, host string) string {
	return taskID + "\x00" + canonicalHost(host)
}

func nonNegDuration(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}

func buildLeaseStatus(host string, entry mutationLease, now time.Time, ttl time.Duration) LeaseStatus {
	heldAge := nonNegDuration(now.Sub(entry.acquiredAt))
	beatAge := nonNegDuration(now.Sub(entry.lastBeat))
	return LeaseStatus{
		Host:                    canonicalHost(host),
		HolderIntentID:          entry.intentID,
		AcquiredAt:              entry.acquiredAt.UTC(),
		AgeSeconds:              int64(heldAge / time.Second),
		LastHeartbeat:           entry.lastBeat.UTC(),
		LastHeartbeatAgeSeconds: int64(beatAge / time.Second),
		TTLSeconds:              int64(ttl / time.Second),
		Stale:                   beatAge >= ttl,
	}
}

// RecordBaseline records that a read-only baseline request succeeded for host
// in taskID.
func (g *StatefulTargetGuard) RecordBaseline(taskID, host string) {
	if g == nil || taskID == "" || strings.TrimSpace(host) == "" {
		return
	}
	g.mu.Lock()
	g.baselines[canonicalGuardKey(taskID, host)] = true
	g.mu.Unlock()
}

// HasBaseline reports whether a read-only baseline has been recorded for host
// in taskID.
func (g *StatefulTargetGuard) HasBaseline(taskID, host string) bool {
	if g == nil || taskID == "" || strings.TrimSpace(host) == "" {
		return false
	}
	g.mu.Lock()
	ok := g.baselines[canonicalGuardKey(taskID, host)]
	g.mu.Unlock()
	return ok
}

// AcquireMutationLease acquires the per-(taskID, host) mutation lease for
// intentID (re-entrant for the same intentID). Returns false and the holding
// intentID if another non-stale intent currently holds the lease.
func (g *StatefulTargetGuard) AcquireMutationLease(taskID, host string, intentID int64) (bool, int64) {
	ok, status := g.AcquireMutationLeaseStatus(taskID, host, intentID)
	return ok, status.HolderIntentID
}

// AcquireMutationLeaseStatus behaves like AcquireMutationLease and also returns
// the full LeaseStatus for diagnostics and conflict reporting.
func (g *StatefulTargetGuard) AcquireMutationLeaseStatus(taskID, host string, intentID int64) (bool, LeaseStatus) {
	if g == nil || taskID == "" || strings.TrimSpace(host) == "" || intentID <= 0 {
		return true, LeaseStatus{}
	}
	chost := canonicalHost(host)
	key := taskID + "\x00" + chost
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clockNow()
	ttl := g.effectiveTTL()

	if entry, ok := g.leases[key]; ok && entry.intentID != 0 {
		if entry.intentID == intentID {
			entry.lastBeat = now
			g.leases[key] = entry
			return true, buildLeaseStatus(chost, entry, now, ttl)
		}
		beatAge := nonNegDuration(now.Sub(entry.lastBeat))
		if beatAge < ttl {
			return false, buildLeaseStatus(chost, entry, now, ttl)
		}
		heldAge := nonNegDuration(now.Sub(entry.acquiredAt))
		slog.Warn("[stateful-guard] taking over stale mutation lease",
			"task_id", taskID,
			"host", chost,
			"old_holder_intent_id", entry.intentID,
			"new_holder_intent_id", intentID,
			"held_age_s", int64(heldAge/time.Second),
			"last_heartbeat_age_s", int64(beatAge/time.Second),
			"ttl_s", int64(ttl/time.Second),
		)
	}

	entry := mutationLease{
		intentID:   intentID,
		acquiredAt: now,
		lastBeat:   now,
	}
	g.leases[key] = entry
	return true, buildLeaseStatus(chost, entry, now, ttl)
}

// WaitForMutationLease polls the internal guard (never the network) until the
// lease for (taskID, host) is free/stale/acquired by intentID or maxWait expires.
func (g *StatefulTargetGuard) WaitForMutationLease(ctx context.Context, taskID, host string, intentID int64, maxWait, pollInterval time.Duration) WaitLeaseResult {
	chost := canonicalHost(host)
	if maxWait <= 0 {
		maxWait = DefaultLeaseWait
	}
	if maxWait > MaxLeaseWait {
		maxWait = MaxLeaseWait
	}
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	if !StatefulGuardEnabled() || g == nil || taskID == "" || chost == "" {
		ttlS := int64(StatefulLeaseTTL() / time.Second)
		if g != nil {
			ttlS = int64(g.EffectiveTTL() / time.Second)
		}
		return WaitLeaseResult{
			Acquired:       true,
			Host:           chost,
			HolderIntentID: intentID,
			TTLSeconds:     ttlS,
		}
	}

	startWall := time.Now()
	startClock := g.clockNowSnapshot()
	elapsedSeconds := func() int64 {
		wallS := int64(time.Since(startWall) / time.Second)
		clkS := int64(nonNegDuration(g.clockNowSnapshot().Sub(startClock)) / time.Second)
		if clkS > wallS {
			return clkS
		}
		return wallS
	}

	tryOnce := func() (WaitLeaseResult, bool) {
		if intentID > 0 {
			ok, st := g.AcquireMutationLeaseStatus(taskID, chost, intentID)
			return WaitLeaseResult{
				Acquired:                ok,
				Host:                    chost,
				HolderIntentID:          st.HolderIntentID,
				WaitedSeconds:           elapsedSeconds(),
				LastHeartbeatAgeSeconds: st.LastHeartbeatAgeSeconds,
				TTLSeconds:              st.TTLSeconds,
				Stale:                   st.Stale,
			}, ok
		}
		sts := g.LeaseStatuses(taskID, chost)
		ttlS := int64(g.EffectiveTTL() / time.Second)
		if len(sts) == 0 {
			return WaitLeaseResult{
				Acquired:      true,
				Host:          chost,
				WaitedSeconds: elapsedSeconds(),
				TTLSeconds:    ttlS,
			}, true
		}
		st := sts[0]
		return WaitLeaseResult{
			Acquired:                st.Stale,
			Host:                    chost,
			HolderIntentID:          st.HolderIntentID,
			WaitedSeconds:           elapsedSeconds(),
			LastHeartbeatAgeSeconds: st.LastHeartbeatAgeSeconds,
			TTLSeconds:              st.TTLSeconds,
			Stale:                   st.Stale,
		}, st.Stale
	}

	for {
		res, done := tryOnce()
		if done {
			return res
		}
		rem := maxWait - time.Since(startWall)
		if rem <= 0 {
			return res
		}
		step := pollInterval
		if rem < step {
			step = rem
		}
		timer := time.NewTimer(step)
		select {
		case <-ctx.Done():
			timer.Stop()
			res, _ = tryOnce()
			return res
		case <-timer.C:
		}
	}
}

func (g *StatefulTargetGuard) clockNowSnapshot() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.clockNow()
}

// Heartbeat refreshes lastBeat on all active mutation leases currently held by
// (taskID, intentID). Does nothing for hosts held by a different intent.
func (g *StatefulTargetGuard) Heartbeat(taskID string, intentID int64) {
	if g == nil || taskID == "" || intentID <= 0 {
		return
	}
	prefix := taskID + "\x00"
	g.mu.Lock()
	now := g.clockNow()
	for k, entry := range g.leases {
		if strings.HasPrefix(k, prefix) && entry.intentID == intentID {
			entry.lastBeat = now
			g.leases[k] = entry
		}
	}
	g.mu.Unlock()
}

// TouchStatefulHeartbeat refreshes the lease heartbeat for the actor on ctx if
// both guard and actor are present and the stateful guard is enabled.
func TouchStatefulHeartbeat(ctx context.Context) {
	if !StatefulGuardEnabled() {
		return
	}
	g := StatefulGuardFromContext(ctx)
	actor, ok := StatefulActorFromContext(ctx)
	if g == nil || !ok {
		return
	}
	g.Heartbeat(actor.TaskID, actor.IntentID)
}

// LeaseStatuses returns sorted lease status entries for taskID (optionally
// filtered to a single canonical host when hostFilter is non-empty).
func (g *StatefulTargetGuard) LeaseStatuses(taskID, hostFilter string) []LeaseStatus {
	if g == nil || taskID == "" {
		return []LeaseStatus{}
	}
	prefix := taskID + "\x00"
	filter := canonicalHost(hostFilter)
	g.mu.Lock()
	now := g.clockNow()
	ttl := g.effectiveTTL()
	out := make([]LeaseStatus, 0, len(g.leases))
	for k, entry := range g.leases {
		if !strings.HasPrefix(k, prefix) || entry.intentID <= 0 {
			continue
		}
		host := strings.TrimPrefix(k, prefix)
		if filter != "" && host != filter {
			continue
		}
		out = append(out, buildLeaseStatus(host, entry, now, ttl))
	}
	g.mu.Unlock()
	slices.SortFunc(out, func(a, b LeaseStatus) int {
		return strings.Compare(a.Host, b.Host)
	})
	return out
}

// ReleaseIntent releases all mutation leases held by (taskID, intentID).
func (g *StatefulTargetGuard) ReleaseIntent(taskID string, intentID int64) {
	if g == nil || taskID == "" || intentID <= 0 {
		return
	}
	prefix := taskID + "\x00"
	g.mu.Lock()
	for k, entry := range g.leases {
		if strings.HasPrefix(k, prefix) && entry.intentID == intentID {
			delete(g.leases, k)
		}
	}
	g.mu.Unlock()
}

var (
	mutatingScriptCallRe = regexp.MustCompile(`(?i)(?:\.(?:post|put|patch|delete)\s*\(|http\.Post|method\s*[=:]\s*["'](?:POST|PUT|PATCH|DELETE)["']|urlopen\s*\([^)]*data\s*=)`)
	scriptURLRe          = regexp.MustCompile(`(?i)https?://[^\s"'<>\\)\]]+`)
)

func isMutatingHTTPMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "POST", "PUT", "PATCH", "DELETE":
		return true
	default:
		return false
	}
}

// shellSegments splits a shell command into simple-command token lists while
// respecting quotes and backslashes. Command substitutions and subshells are
// split out so a curl/wget inside $(...) is parsed like a top-level command.
func shellSegments(s string) [][]string {
	var (
		segs [][]string
		cur  []string
		word strings.Builder
		has  bool
	)
	flushWord := func() {
		if has {
			cur = append(cur, word.String())
			word.Reset()
			has = false
		}
	}
	flushSeg := func() {
		flushWord()
		if len(cur) > 0 {
			segs = append(segs, cur)
			cur = nil
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case ' ', '\t', '\r':
			flushWord()
		case '\n', ';', '(', ')':
			flushSeg()
		case '|', '&':
			// && and || are separators too; a standalone & (background) splits.
			// A single & that is part of a redirection (2>&1) is kept as a word
			// character only when directly after > or < was handled by quoting;
			// treating it as a separator still leaves the relevant curl command
			// intact on the left side.
			if c == '|' && i+1 < len(s) && s[i+1] == '|' {
				i++
			} else if c == '&' && i+1 < len(s) && s[i+1] == '&' {
				i++
			}
			flushSeg()
		case '\'':
			has = true
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == '\'' {
					break
				}
				word.WriteByte(s[j])
			}
			i = j
		case '"':
			has = true
			for j := i + 1; j < len(s); j++ {
				if s[j] == '"' {
					i = j
					break
				}
				if s[j] == '\\' && j+1 < len(s) {
					j++
					if s[j] == '"' || s[j] == '\\' || s[j] == '$' || s[j] == '`' {
						word.WriteByte(s[j])
					} else {
						word.WriteByte('\\')
						word.WriteByte(s[j])
					}
					i = j
					continue
				}
				word.WriteByte(s[j])
				i = j
			}
		case '\\':
			if i+1 < len(s) {
				i++
				has = true
				word.WriteByte(s[i])
			}
		default:
			has = true
			word.WriteByte(c)
		}
	}
	flushSeg()
	return segs
}

type shellHTTPInvocation struct {
	mutating bool
	hosts    []string
}

func hostOfTargetText(s string) []string {
	var l targetList
	l.scan(s)
	out := make([]string, 0, len(l.targets))
	for _, t := range l.targets {
		if t.Host != "" {
			out = append(out, t.Host)
		}
	}
	return out
}

// parseCurlWget parses one curl or wget invocation's arguments. Only actual
// request operands become hosts: header values, JSON bodies, cookies, output
// paths and proxy operands are consumed as option values and never mistaken
// for destinations. Mutation is decided per invocation (so tr -d, grep -F and
// a read-only second curl in the same script no longer make a script mutating).
func parseCurlWget(cmd string, args []string) shellHTTPInvocation {
	var inv shellHTTPInvocation
	isCurl := cmd == "curl"
	addURL := func(v string) {
		inv.hosts = append(inv.hosts, hostOfTargetText(v)...)
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			for _, rest := range args[i+1:] {
				addURL(rest)
			}
			break
		}
		if strings.HasPrefix(a, "--") {
			name, val, hasVal := strings.Cut(a[2:], "=")
			name = strings.ToLower(name)
			needVal := func() string {
				if hasVal {
					return val
				}
				if i+1 < len(args) {
					i++
					return args[i]
				}
				return ""
			}
			switch name {
			case "request", "method":
				if isMutatingHTTPMethod(needVal()) {
					inv.mutating = true
				}
			case "data", "data-raw", "data-binary", "data-urlencode", "data-ascii",
				"json", "form", "form-string", "upload-file", "post-data", "post-file":
				inv.mutating = true
				if !hasVal {
					_ = needVal()
				}
			case "url":
				addURL(needVal())
			case "proxy", "proxy-user", "proxy-header",
				"header", "output", "dump-header", "write-out", "user", "user-agent",
				"cookie", "cookie-jar", "save-cookies", "connect-timeout", "max-time",
				"retry", "retry-delay", "retry-max-time", "referer", "resolve", "connect-to",
				"interface", "cacert", "capath", "cert", "key", "cipher", "tls-max",
				"local-port", "max-filesize", "range", "time-cond", "output-dir",
				"oauth2-bearer", "unix-socket", "abstract-unix-socket", "aws-sigv4",
				"limit-rate", "speed-limit", "speed-time", "dns-servers", "trace",
				"trace-ascii", "stderr", "input-file", "body-data", "body-file":
				if !hasVal {
					_ = needVal()
				}
			}
			continue
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			if !isCurl {
				// wget short options: only ones with values need consuming; none
				// of wget's short flags send a request body.
				ch := a[1]
				if len(a) == 2 && strings.ContainsRune("OoaPtTwUeiBlARDIX", rune(ch)) && i+1 < len(args) {
					i++
				}
				continue
			}
			s := a[1:]
			for j := 0; j < len(s); j++ {
				ch := s[j]
				switch ch {
				case 'd', 'F', 'T':
					inv.mutating = true
					if j == len(s)-1 && i+1 < len(args) {
						i++
					}
					j = len(s)
				case 'X':
					var method string
					if j+1 < len(s) {
						method = s[j+1:]
					} else if i+1 < len(args) {
						i++
						method = args[i]
					}
					if isMutatingHTTPMethod(method) {
						inv.mutating = true
					}
					j = len(s)
				case 'H', 'o', 'D', 'w', 'b', 'c', 'x', 'u', 'A', 'e', 'm', 'K', 'E', 'Q', 'r', 'y', 'Y', 'z', 'C':
					if j == len(s)-1 && i+1 < len(args) {
						i++
					}
					j = len(s)
				}
			}
			continue
		}
		addURL(a)
	}
	return inv
}

func parseShellHTTPInvocations(text string) []shellHTTPInvocation {
	var invs []shellHTTPInvocation
	for _, toks := range shellSegments(text) {
		for i, tok := range toks {
			base := tok
			if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
				base = base[slash+1:]
			}
			if base == "curl" || base == "wget" {
				invs = append(invs, parseCurlWget(base, toks[i+1:]))
				continue
			}
			// A command wrapped in a quoted argument (ssh host 'curl ...',
			// bash -c 'curl ...', a variable assignment holding a command) is
			// still parsed, conservatively, when it carries curl/wget.
			if strings.ContainsAny(tok, " \t\n") && (strings.Contains(tok, "curl") || strings.Contains(tok, "wget")) {
				invs = append(invs, parseShellHTTPInvocations(tok)...)
			}
		}
	}
	return invs
}

func shellActionText(toolName string, input json.RawMessage, renderedText string) string {
	if renderedText != "" {
		return renderedText
	}
	fields := declaredFields(input)
	switch toolName {
	case "Bash", "shell_open", "Monitor":
		return fields.Command
	case "shell_send":
		return fields.Text + "\n" + fields.Paste + "\n" + decodeDeclaredHex(fields.Hex)
	}
	if len(input) > 0 {
		return string(input)
	}
	return ""
}

// ClassifyHTTPAction extracts destination hosts and whether the action performs a
// mutating HTTP request across WebFetch, Bash/shell tools, and custom tools
// (including runScriptTool).
func ClassifyHTTPAction(toolName string, input json.RawMessage, renderedText string, explicitMethod string) (hosts []string, mutating bool) {
	seen := map[string]bool{}
	addHost := func(h string) {
		h = canonicalHost(h)
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		hosts = append(hosts, h)
	}
	legacyHosts := func() {
		if len(input) > 0 {
			for _, t := range ExtractTargets(toolName, input) {
				addHost(t.Host)
			}
		}
		if renderedText != "" {
			var l targetList
			l.scan(renderedText)
			for _, t := range l.targets {
				addHost(t.Host)
			}
			for _, raw := range scriptURLRe.FindAllString(renderedText, 16) {
				if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
					addHost(u.Hostname())
				}
			}
		}
	}

	if explicitMethod != "" {
		legacyHosts()
		return hosts, isMutatingHTTPMethod(explicitMethod)
	}
	if toolName == "WebFetch" {
		legacyHosts()
		var in struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(input, &in)
		return hosts, isMutatingHTTPMethod(in.Method)
	}
	text := shellActionText(toolName, input, renderedText)
	invs := parseShellHTTPInvocations(text)
	if len(invs) > 0 {
		anyMutating := false
		var mutHosts, allHosts []string
		for _, inv := range invs {
			if inv.mutating {
				anyMutating = true
				mutHosts = append(mutHosts, inv.hosts...)
			}
			allHosts = append(allHosts, inv.hosts...)
		}
		if anyMutating {
			for _, h := range mutHosts {
				addHost(h)
			}
			if len(hosts) == 0 {
				// Destination came through an unresolved shell variable; fall
				// back to the broad declaration scan so the guard stays closed.
				legacyHosts()
			}
			return hosts, true
		}
		if mutatingScriptCallRe.MatchString(text) {
			legacyHosts()
			return hosts, true
		}
		for _, h := range allHosts {
			addHost(h)
		}
		return hosts, false
	}
	mutating = mutatingScriptCallRe.MatchString(text)
	legacyHosts()
	return hosts, mutating
}

// CheckStatefulTool enforces the pre-mutation baseline gate and per-(task, host)
// mutation lease using the StatefulTargetGuard and StatefulActor on ctx.
func CheckStatefulTool(ctx context.Context, toolName string, input json.RawMessage, renderedText string, explicitMethod string) error {
	if !StatefulGuardEnabled() {
		return nil
	}
	g := StatefulGuardFromContext(ctx)
	actor, ok := StatefulActorFromContext(ctx)
	if g == nil || !ok {
		return nil
	}
	g.Heartbeat(actor.TaskID, actor.IntentID)
	hosts, mutating := ClassifyHTTPAction(toolName, input, renderedText, explicitMethod)
	if len(hosts) == 0 || !mutating {
		return nil
	}
	for _, h := range hosts {
		if !g.HasBaseline(actor.TaskID, h) {
			return fmt.Errorf("pre-mutation baseline required for host %s: perform a read-only GET baseline before mutating state", h)
		}
	}
	for _, h := range hosts {
		if acquired, st := g.AcquireMutationLeaseStatus(actor.TaskID, h, actor.IntentID); !acquired {
			return fmt.Errorf(
				"mutation lease for host %s is held by intent #%d (held %ds, last heartbeat %ds ago, ttl %ds); "+
					"call lease_status or wait_for_lease (never sleep in Bash), do read-only work on this host, or report blocked if it remains stuck",
				h, st.HolderIntentID, st.AgeSeconds, st.LastHeartbeatAgeSeconds, st.TTLSeconds,
			)
		}
	}
	return nil
}

// RecordStatefulReadOnly records a baseline snapshot for each host touched by a
// completed non-mutating HTTP call, and refreshes the holder's heartbeat.
func RecordStatefulReadOnly(ctx context.Context, toolName string, input json.RawMessage, renderedText string, explicitMethod string) {
	if !StatefulGuardEnabled() {
		return
	}
	g := StatefulGuardFromContext(ctx)
	actor, ok := StatefulActorFromContext(ctx)
	if g == nil || !ok {
		return
	}
	g.Heartbeat(actor.TaskID, actor.IntentID)
	hosts, mutating := ClassifyHTTPAction(toolName, input, renderedText, explicitMethod)
	if mutating || len(hosts) == 0 {
		return
	}
	for _, h := range hosts {
		g.RecordBaseline(actor.TaskID, h)
	}
}
