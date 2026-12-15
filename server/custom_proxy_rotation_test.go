package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
	"github.com/telagod/safeguard/traffic"
)

func boolPtr(v bool) *bool { return &v }

func TestCustomProxyRotationConfigValidation(t *testing.T) {
	cfg, err := validateProxyPoolRotationConfig(ProxyPoolRotationConfig{
		Mode:          " interval ",
		IntervalSec:   120,
		SkipUnhealthy: true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Mode != "interval" || cfg.IntervalSec != 120 || !cfg.SkipUnhealthy {
		t.Fatalf("normalized config = %+v", cfg)
	}

	cfg, err = validateProxyPoolRotationConfig(ProxyPoolRotationConfig{Mode: "", IntervalSec: 0})
	if err != nil {
		t.Fatalf("empty defaults error: %v", err)
	}
	if cfg.Mode != "off" || cfg.IntervalSec != defaultProxyRotateIntervalSec {
		t.Fatalf("defaulted config = %+v", cfg)
	}

	for _, bad := range []ProxyPoolRotationConfig{
		{Mode: "random", IntervalSec: 300},
		{Mode: "interval", IntervalSec: 10},
		{Mode: "interval", IntervalSec: 999999},
	} {
		if _, err := validateProxyPoolRotationConfig(bad); err == nil {
			t.Fatalf("expected error for invalid config %+v", bad)
		}
	}
}

func TestCustomProxySelectNextCandidate(t *testing.T) {
	entries := []db.ProxyPoolEntry{
		{ID: 1, Label: "p1", Address: "http://127.0.0.1:1001", Enabled: true, Active: true, LastCheckOK: boolPtr(true)},
		{ID: 2, Label: "p2-down", Address: "http://127.0.0.1:1002", Enabled: true, Active: false, LastCheckOK: boolPtr(false)},
		{ID: 3, Label: "p3-disabled", Address: "http://127.0.0.1:1003", Enabled: false, Active: false, LastCheckOK: boolPtr(true)},
		{ID: 4, Label: "p4", Address: "http://127.0.0.1:1004", Enabled: true, Active: false, LastCheckOK: nil},
	}

	// skipUnhealthy=true skips p2-down and disabled p3, advancing from p1 -> p4.
	next, count, ok := selectNextProxyPoolCandidate(entries, true)
	if !ok || count != 2 || next.ID != 4 {
		t.Fatalf("got next=%d count=%d ok=%v, want next=4 count=2 ok=true", next.ID, count, ok)
	}

	// skipUnhealthy=false includes p2-down as long as at least one healthy/untested node remains.
	next, count, ok = selectNextProxyPoolCandidate(entries, false)
	if !ok || count != 3 || next.ID != 2 {
		t.Fatalf("got next=%d count=%d ok=%v, want next=2 count=3 ok=true", next.ID, count, ok)
	}

	// Active node unhealthy while another healthy/untested node exists -> jumps to node 4.
	entries[0].LastCheckOK = boolPtr(false)
	next, count, ok = selectNextProxyPoolCandidate(entries, true)
	if !ok || count != 1 || next.ID != 4 || next.Active {
		t.Fatalf("expected switch to eligible node 4, got next=%+v count=%d ok=%v", next, count, ok)
	}

	// Fail-closed: when ALL enabled entries failed health checks, BOTH skipUnhealthy=true
	// and skipUnhealthy=false return no candidate (never rotate through a dead pool).
	entries[3].LastCheckOK = boolPtr(false)
	for _, skip := range []bool{true, false} {
		if _, count, ok := selectNextProxyPoolCandidate(entries, skip); ok || count != 0 {
			t.Fatalf("skipUnhealthy=%v with all failed: got count=%d ok=%v, want count=0 ok=false", skip, count, ok)
		}
	}

	// All disabled -> no candidate.
	for i := range entries {
		entries[i].Enabled = false
	}
	if _, _, ok := selectNextProxyPoolCandidate(entries, true); ok {
		t.Fatal("expected no candidate when all entries disabled")
	}
}

func TestCustomProxyProbeAddressSuccessAndHidesSecrets(t *testing.T) {
	var gotAuth string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Proxy-Authorization")
		_, _ = w.Write([]byte("198.51.100.42\n"))
	}))
	defer proxy.Close()

	oldURL := globalProxyTestURL
	globalProxyTestURL = "http://egress-check.test/"
	defer func() { globalProxyTestURL = oldURL }()

	addr := strings.Replace(proxy.URL, "http://", "http://u:topsecretpw@", 1)
	ok, latencyMS, ip, errMsg := probeProxyAddress(context.Background(), addr)
	if !ok || ip != "198.51.100.42" || errMsg != "" || latencyMS < 0 {
		t.Fatalf("probe failed: ok=%v latency=%d ip=%q err=%q", ok, latencyMS, ip, errMsg)
	}
	if gotAuth == "" {
		t.Fatal("expected Proxy-Authorization header to be forwarded")
	}

	// Unreachable proxy must fail with connection refused without leaking credentials.
	ok, _, _, errMsg = probeProxyAddress(context.Background(), "http://u:topsecretpw@127.0.0.1:1")
	if ok || errMsg == "" {
		t.Fatalf("expected error for unreachable proxy, got ok=%v err=%q", ok, errMsg)
	}
	if strings.Contains(errMsg, "topsecretpw") {
		t.Fatalf("error message leaked credentials: %q", errMsg)
	}

	// HTTP 407 on CONNECT / plain GET classifies to "proxy authentication failed".
	proxy407 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy407.Close()
	addr407 := strings.Replace(proxy407.URL, "http://", "http://u:topsecretpw@", 1)
	ok, _, _, errMsg = probeProxyAddress(context.Background(), addr407)
	if ok || errMsg != "proxy authentication failed" {
		t.Fatalf("407 probe got ok=%v err=%q, want proxy authentication failed", ok, errMsg)
	}

	if got := classifyProxyProbeError(errors.New("CONNECT tunnel failed: 407 Proxy Authentication Required")); got != "proxy authentication failed" {
		t.Fatalf("classify CONNECT 407 = %q", got)
	}
	if got := classifyProxyProbeError(context.DeadlineExceeded); got != "proxy did not respond within 15s" {
		t.Fatalf("classify timeout = %q", got)
	}
}

type mockUpstreamSyncSandbox struct {
	mu      sync.Mutex
	configs []sandbox.UpstreamProxyConfig
}

func (m *mockUpstreamSyncSandbox) Health(context.Context) (sandbox.HealthResponse, error) {
	return sandbox.HealthResponse{OK: true, Docker: true}, nil
}
func (m *mockUpstreamSyncSandbox) Exec(context.Context, string, sandbox.ExecRequest) (sandbox.ExecResponse, error) {
	return sandbox.ExecResponse{}, nil
}
func (m *mockUpstreamSyncSandbox) Kill(context.Context, string) (sandbox.KillResponse, error) {
	return sandbox.KillResponse{}, nil
}
func (m *mockUpstreamSyncSandbox) Delete(context.Context, string) (sandbox.DeleteResponse, error) {
	return sandbox.DeleteResponse{}, nil
}
func (m *mockUpstreamSyncSandbox) SetUpstreamProxy(_ context.Context, cfg sandbox.UpstreamProxyConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configs = append(m.configs, cfg)
	return nil
}
func (m *mockUpstreamSyncSandbox) last() sandbox.UpstreamProxyConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.configs) == 0 {
		return sandbox.UpstreamProxyConfig{}
	}
	return m.configs[len(m.configs)-1]
}

func TestCustomProxyIsolationSyncAndEngineFailClosed(t *testing.T) {
	tr, err := traffic.Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatalf("traffic.Open: %v", err)
	}
	defer tr.Close()

	// Point globalProxy at a closed port (deterministic connection refused).
	deadProxy := "http://u:s3cret@127.0.0.1:1"
	if err := tr.SetUpstreamProxy(deadProxy); err != nil {
		t.Fatal(err)
	}
	sb := &mockUpstreamSyncSandbox{}
	m := &Manager{traffic: tr, globalProxy: deadProxy}
	eng := NewEngine(m)
	s := &Server{m: m, engine: eng, sandboxClient: sb}
	r := newProxyPoolRotator(s)
	s.proxyRotator = r
	eng.SetProxyCheck(s.checkProxyIsolationForEngine)

	// 1. Live EnsureProxyAvailable detects failure, locks traffic picker + runner into blocked,
	// and refuses execution with ErrProxyUnavailable.
	if err := r.EnsureProxyAvailable(context.Background(), true); !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("EnsureProxyAvailable = %v, want ErrProxyUnavailable", err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	if u, perr := tr.CheckUpstreamProxy(req); !errors.Is(perr, ErrProxyUnavailable) || u != nil {
		t.Fatalf("CheckUpstreamProxy after failure = (%v, %v), want ErrProxyUnavailable", u, perr)
	}
	if got := sb.last(); got.Mode != sandbox.UpstreamProxyModeBlocked {
		t.Fatalf("runner upstream config mode = %q, want blocked", got.Mode)
	}

	// 2. Engine.Run refuses to start task loops when proxyCheck fails.
	task := &Task{ID: "iso-task-1"}
	eng.Run(context.Background(), task)
	if !eng.IsPaused(task.ID) {
		t.Fatal("expected Engine.Run to pause task when proxy isolation blocks startup")
	}

	// 3. Recovery with a live mock proxy restores runner mode=proxy and clears error picker.
	goodProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("203.0.113.99\n"))
	}))
	defer goodProxy.Close()
	oldURL := globalProxyTestURL
	globalProxyTestURL = "http://egress-check.test/"
	defer func() { globalProxyTestURL = oldURL }()

	m.mu.Lock()
	m.globalProxy = goodProxy.URL
	m.mu.Unlock()
	_ = tr.SetUpstreamProxy(goodProxy.URL)
	r.ClearManualProxyCheckIfChanged(goodProxy.URL)

	if err := r.EnsureProxyAvailable(context.Background(), true); err != nil {
		t.Fatalf("EnsureProxyAvailable(healthy) = %v", err)
	}
	if u, perr := tr.CheckUpstreamProxy(req); perr != nil || u == nil || u.String() != goodProxy.URL {
		t.Fatalf("CheckUpstreamProxy(healthy) = (%v, %v), want %s", u, perr, goodProxy.URL)
	}
	if got := sb.last(); got.Mode != sandbox.UpstreamProxyModeProxy || len(got.Proxies) != 1 || got.Proxies[0] != goodProxy.URL {
		t.Fatalf("runner upstream config = %+v", got)
	}

	// 4. Clearing proxy transitions back to direct.
	m.mu.Lock()
	m.globalProxy = ""
	m.mu.Unlock()
	_ = tr.SetUpstreamProxy("")
	r.ClearManualProxyCheckIfChanged("")
	r.Sync()
	if got := sb.last(); got.Mode != sandbox.UpstreamProxyModeDirect {
		t.Fatalf("runner upstream config after direct = %+v", got)
	}
}

func TestCustomWorkspaceDeniesEgressAudit(t *testing.T) {
	root := t.TempDir()
	denied := filepath.Join(root, "egress-audit", "upstream-proxy.json")
	if !workspacePathDenied(root, denied) {
		t.Fatalf("workspacePathDenied(%q) = false, want true", denied)
	}
}

func TestCustomHTTPToolProxyFollowsGlobalIsolation(t *testing.T) {
	s := &Server{m: &Manager{globalProxy: "http://127.0.0.1:8080"}}
	// Even when use_recording_proxy=false, global proxy must NOT be bypassed.
	got := s.chooseHTTPToolProxy(httpExec{URL: "https://example.com/"})
	if got.err != "" || got.url != "http://127.0.0.1:8080" || got.own != "" {
		t.Fatalf("chooseHTTPToolProxy(global active) = %+v", got)
	}
	// Invalid spec.Proxy must fail closed instead of falling back to direct.
	bad := s.chooseHTTPToolProxy(httpExec{URL: "https://example.com/", Proxy: "ftp://bad:21"})
	if bad.err == "" || bad.url != "" {
		t.Fatalf("chooseHTTPToolProxy(bad proxy) = %+v, want non-empty err", bad)
	}
}

// Keep unused json import only if needed, check compile cleanly.
var _ = json.Marshal
var _ = time.Second

func TestStaleProxyPoolEntries(t *testing.T) {
	now := time.Now()
	old := now.Add(-2 * time.Hour)
	fresh := now.Add(-time.Minute)
	okTrue, okFalse := true, false
	entries := []db.ProxyPoolEntry{
		{ID: 1, Enabled: true, LastCheckAt: &fresh, LastCheckOK: &okTrue},  // fresh healthy -> skip
		{ID: 2, Enabled: true, LastCheckAt: &old, LastCheckOK: &okTrue},    // stale healthy -> refresh
		{ID: 3, Enabled: true, LastCheckAt: &fresh, LastCheckOK: &okFalse}, // freshly failed -> skip until TTL
		{ID: 4, Enabled: true, LastCheckAt: &old, LastCheckOK: &okFalse},   // stale failed -> refresh
		{ID: 5, Enabled: true}, // never checked -> refresh
		{ID: 6, Enabled: false, LastCheckAt: &old, LastCheckOK: &okTrue}, // disabled -> skip
	}
	got := staleProxyPoolEntries(entries, now, time.Hour)
	var ids []int64
	for _, e := range got {
		ids = append(ids, e.ID)
	}
	want := []int64{2, 4, 5}
	if len(ids) != len(want) {
		t.Fatalf("stale ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("stale ids = %v, want %v", ids, want)
		}
	}
}

func TestProbeProxyEntriesEachHasOwnTimeout(t *testing.T) {
	oldFn, oldTimeout := proxyProbeFn, proxyProbeTimeout
	t.Cleanup(func() { proxyProbeFn, proxyProbeTimeout = oldFn, oldTimeout })
	proxyProbeTimeout = 40 * time.Millisecond
	proxyProbeFn = func(ctx context.Context, addr string) (bool, int64, string, string) {
		if strings.Contains(addr, "slow") {
			<-ctx.Done()
			return false, 0, "", classifyProxyProbeError(ctx.Err())
		}
		if ctx.Err() != nil {
			return false, 0, "", "shared context already expired"
		}
		return true, 1, "203.0.113.7", ""
	}
	entries := []db.ProxyPoolEntry{
		{ID: 1, Address: "http://slow.invalid:1"},
		{ID: 2, Address: "http://fast.invalid:1"},
	}
	out := probeProxyEntries(context.Background(), entries)
	if len(out) != 2 {
		t.Fatalf("outcomes = %d, want 2", len(out))
	}
	if out[0].ok || out[0].skipped || out[0].errMsg == "" {
		t.Fatalf("slow entry outcome = %+v, want unskipped timeout failure", out[0])
	}
	if !out[1].ok || out[1].skipped {
		t.Fatalf("fast entry outcome = %+v, want success (must not inherit slow entry's deadline)", out[1])
	}
}
