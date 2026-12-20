package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func parseTestURLs(t *testing.T, raw ...string) []*url.URL {
	t.Helper()
	out := make([]*url.URL, 0, len(raw))
	for _, r := range raw {
		u, err := url.Parse(r)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

func TestUpstreamSmartSelectionHealthAndSticky(t *testing.T) {
	store := NewUpstreamProxyStore("")
	urls := parseTestURLs(t, "http://p1.test:8080", "http://p2.test:8080", "http://p3.test:8080")
	ids := []string{"1", "2", "3"}
	cfg := UpstreamProxyConfig{Mode: UpstreamProxyModeProxy, RotateMode: "per_request"}
	key := normalizeUpstreamTarget("target.test:443")

	first := store.pickCandidates(cfg, urls, ids, "target.test:443")
	if len(first) != 3 {
		t.Fatalf("per_request candidates = %d, want 3", len(first))
	}
	if first[0].id == "" || first[1].id == "" || first[2].id == "" {
		t.Fatalf("candidate ids missing: %+v", first)
	}
	failed := first[0].idx
	store.recordFailure(failed, key, EgressErrorUpstreamTimeout, false)
	next := store.pickCandidates(cfg, urls, ids, "target.test:443")
	for _, c := range next {
		if c.idx == failed {
			t.Fatalf("cooldown candidate %d returned immediately: %+v", failed, next)
		}
	}
	for i := range urls {
		store.recordFailure(i, key, EgressErrorUpstreamTimeout, false)
	}
	if got := store.pickCandidates(cfg, urls, ids, "target.test:443"); len(got) != 0 {
		t.Fatalf("all-cooldown pickCandidates = %+v, want nil (fail fast)", got)
	}

	stickyStore := NewUpstreamProxyStore("")
	stickyCfg := UpstreamProxyConfig{Mode: UpstreamProxyModeProxy, RotateMode: "sticky"}
	primary := stickyStore.pickCandidates(stickyCfg, urls, ids, "sticky.test:443")
	if len(primary) == 0 {
		t.Fatal("sticky first pick returned no candidate")
	}
	for i := 0; i < 6; i++ {
		got := stickyStore.pickCandidates(stickyCfg, urls, ids, "sticky.test:443")
		if len(got) == 0 || got[0].idx != primary[0].idx {
			t.Fatalf("sticky call %d primary = %+v, want idx %d", i, got, primary[0].idx)
		}
	}
	// A failure on the sticky primary clears the affinity and selects a different primary.
	stickyStore.recordFailure(primary[0].idx, normalizeUpstreamTarget("sticky.test:443"), EgressErrorUpstreamTimeout, false)
	after := stickyStore.pickCandidates(stickyCfg, urls, ids, "sticky.test:443")
	if len(after) == 0 || after[0].idx == primary[0].idx {
		t.Fatalf("after primary failure candidates = %+v, want a different primary than %d", after, primary[0].idx)
	}
}

func TestUpstreamHedgeFastSuccessAndErrorStatus(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "target-ok")
	}))
	defer target.Close()
	tu, _ := url.Parse(target.URL)

	var goodHits atomic.Int64
	good := startMockAuthUpstreamProxy(t, "good", "u", "p", nil, &goodHits)
	goodURL := strings.Replace(good.URL, "http://", "http://u:p@", 1)

	// A proxy that accepts the connection but never answers CONNECT.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer bad.Close()
	badURL := strings.Replace(bad.URL, "http://", "http://u:p@", 1)
	badU, _ := url.Parse(badURL)
	goodU, _ := url.Parse(goodURL)

	store := NewUpstreamProxyStore("")
	cands := []upstreamCandidate{
		{idx: 0, url: badU, id: "bad"},
		{idx: 1, url: goodU, id: "good"},
	}
	start := time.Now()
	conn, meta, err := store.dialCandidatesHedged(context.Background(), tu.Host, cands)
	if err != nil {
		t.Fatalf("hedged dial through good candidate failed: %v", err)
	}
	_ = conn.Close()
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("hedged dial took %v; expected second candidate to hedge in quickly", elapsed)
	}
	if meta.ProxyID != "good" {
		t.Fatalf("hedged dial meta = %+v, want good", meta)
	}

	// A proxy that answers 502 on CONNECT must surface as 502 upstream_unavailable.
	failingProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream failed", http.StatusBadGateway)
	}))
	defer failingProxy.Close()
	cfgFile := filepath.Join(t.TempDir(), UpstreamProxyFileName)
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "off",
		Proxies:    []string{failingProxy.URL},
	}, false); err != nil {
		t.Fatal(err)
	}
	policy, err := NewEgressPolicy("routing-502", nil, []string{"127.0.0.1/32"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := NewEgressProxy(policy)
	ep.Upstream = NewUpstreamProxyStore(cfgFile)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	defer ep.Close()
	go func() { _ = ep.httpServer.Serve(ln) }()

	conn2, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(conn2, "CONNECT 127.0.0.1:8080 HTTP/1.1\r\nHost: 127.0.0.1:8080\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn2), &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn2.Close()
		t.Fatalf("read CONNECT error response: %v", err)
	}
	_ = resp.Body.Close()
	_ = conn2.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("CONNECT upstream failure status = %d, want 502", resp.StatusCode)
	}
	if got := resp.Header.Get(EgressErrorHeader); got != EgressErrorUpstreamUnavailable {
		t.Fatalf("egress error header = %q, want %q", got, EgressErrorUpstreamUnavailable)
	}
}

func TestPlainHTTP429RotatesThroughAnotherProxy(t *testing.T) {
	var hits429, hitsOK atomic.Int64
	proxy429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits429.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "rate limited")
	}))
	defer proxy429.Close()
	proxyOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsOK.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok-via-second")
	}))
	defer proxyOK.Close()

	cfgFile := filepath.Join(t.TempDir(), UpstreamProxyFileName)
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "sticky",
		Proxies:    []string{proxy429.URL, proxyOK.URL},
	}, false); err != nil {
		t.Fatal(err)
	}
	store := NewUpstreamProxyStore(cfgFile)
	if _, err := store.Config(); err != nil {
		t.Fatal(err)
	}
	target := "target.test:80"
	store.healthMu.Lock()
	store.affinity = map[string]upstreamAffinity{normalizeUpstreamTarget(target): {idx: 0, expires: time.Now().Add(time.Minute)}}
	store.healthMu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "http://"+target+"/path", nil)
	resp, meta, err := store.RoundTripPlainHTTPMeta(context.Background(), req)
	if err != nil {
		t.Fatalf("RoundTripPlainHTTPMeta after 429 should rotate: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok-via-second" {
		t.Fatalf("response after 429 rotation = %d %q (meta=%+v)", resp.StatusCode, body, meta)
	}
	if hits429.Load() == 0 || hitsOK.Load() == 0 {
		t.Fatalf("expected both proxies hit, got 429=%d ok=%d", hits429.Load(), hitsOK.Load())
	}
}

func TestEgressProxyPrivateRouteSelection(t *testing.T) {
	var publicHits, privateHits atomic.Int64
	publicProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		publicHits.Add(1)
		_, _ = io.WriteString(w, "public-ok")
	}))
	defer publicProxy.Close()
	privateProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		privateHits.Add(1)
		_, _ = io.WriteString(w, "private-ok")
	}))
	defer privateProxy.Close()
	cfgFile := filepath.Join(t.TempDir(), UpstreamProxyFileName)
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:           UpstreamProxyModeProxy,
		RotateMode:     "off",
		Proxies:        []string{publicProxy.URL},
		PrivateProxies: []string{privateProxy.URL},
	}, false); err != nil {
		t.Fatal(err)
	}
	policy, err := NewEgressPolicy("private-route", nil, []string{"10.0.0.0/8", "203.0.113.0/24"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := NewEgressProxy(policy)
	ep.Upstream = NewUpstreamProxyStore(cfgFile)
	ep.PrivateUpstream = NewPrivateUpstreamProxyStore(cfgFile)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	defer ep.Close()
	go func() { _ = ep.httpServer.Serve(ln) }()
	pURL, _ := url.Parse("http://" + ln.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pURL), DisableKeepAlives: true}}

	resp, err := client.Get("http://10.0.0.1:8080/secret")
	if err != nil {
		t.Fatalf("private HTTP request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "private-ok" || privateHits.Load() != 1 || publicHits.Load() != 0 {
		t.Fatalf("private route result = %d %q public=%d private=%d", resp.StatusCode, body, publicHits.Load(), privateHits.Load())
	}
	resp, err = client.Get("http://203.0.113.10/pub")
	if err != nil {
		t.Fatalf("public HTTP request failed: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "public-ok" || privateHits.Load() != 1 || publicHits.Load() != 1 {
		t.Fatalf("public route result = %d %q public=%d private=%d", resp.StatusCode, body, publicHits.Load(), privateHits.Load())
	}
}

func TestEgressRouterAuthAndForwarding(t *testing.T) {
	var upHits atomic.Int64
	up := startMockAuthUpstreamProxy(t, "router-up", "bob", "pw", nil, &upHits)
	upURL := strings.Replace(up.URL, "http://", "http://bob:pw@", 1)
	cfgFile := filepath.Join(t.TempDir(), EgressRouterPublicConfigFile)
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "per_request",
		Proxies:    []string{upURL},
		ProxyIDs:   []string{"pool-1"},
	}, false); err != nil {
		t.Fatal(err)
	}
	secret := "router-secret"
	handler := &EgressRouterHandler{Store: NewUpstreamProxyStore(cfgFile), Secret: secret}
	router := httptest.NewServer(handler)
	defer router.Close()
	ru, _ := url.Parse(router.URL)

	// Unauthorized proxy request returns 407.
	noAuthClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(ru)}, Timeout: 2 * time.Second}
	resp, err := noAuthClient.Get("http://target.test/unauth")
	if err != nil {
		t.Fatalf("unauthorized request transport error: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("unauthorized status = %d, want 407", resp.StatusCode)
	}

	taskURL, err := EgressRouterProxyURL(router.URL, secret, "42")
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(taskURL)
	authClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 3 * time.Second}
	resp, err = authClient.Get("http://target.test/hello")
	if err != nil {
		t.Fatalf("authorized router plain HTTP failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "via-router-up:/hello" || upHits.Load() == 0 {
		t.Fatalf("router forwarding = %d %q hits=%d", resp.StatusCode, body, upHits.Load())
	}

	// CONNECT through the router to a real local target.
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "through-router-tunnel")
	}))
	defer targetSrv.Close()
	tu, _ := url.Parse(targetSrv.URL)
	token := EgressRouterTaskToken(secret, "42")
	raw, _ := net.DialTimeout("tcp", router.Listener.Addr().String(), 3*time.Second)
	auth := base64.StdEncoding.EncodeToString([]byte("42:" + token))
	_, _ = fmt.Fprintf(raw, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", tu.Host, tu.Host, auth)
	br := bufio.NewReader(raw)
	cresp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || cresp.StatusCode != 200 {
		_ = raw.Close()
		t.Fatalf("router CONNECT failed: resp=%v err=%v", cresp, err)
	}
	_, _ = fmt.Fprintf(raw, "GET /tunnel HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", tu.Host)
	rawResp, _ := io.ReadAll(raw)
	_ = raw.Close()
	if !strings.Contains(string(rawResp), "through-router-tunnel") {
		t.Fatalf("router tunnel body = %q", rawResp)
	}
}

func TestDockerBackendRouterConfigIsolatesPoolCredentials(t *testing.T) {
	auditRoot := t.TempDir()
	const secret = "router-secret"
	b := NewDockerBackend(DockerConfig{
		AuditRoot:              auditRoot,
		EgressRouterURL:        "http://safeguard-egress-router:8790",
		EgressRouterPrivateURL: "http://safeguard-egress-router:8791",
		EgressRouterToken:      secret,
	})
	cfg := UpstreamProxyConfig{
		Mode:           UpstreamProxyModeProxy,
		RotateMode:     "per_request",
		Proxies:        []string{"http://pooluser:poolpass@pool.example:3128"},
		ProxyIDs:       []string{"42"},
		PrivateProxies: []string{"http://vpcuser:VPC-SECRET@vpc-connector.example:3128"},
	}
	if err := b.SetUpstreamProxy(context.Background(), cfg); err != nil {
		t.Fatalf("SetUpstreamProxy: %v", err)
	}
	if err := b.syncTaskUpstreamProxyFile("7", cfg); err != nil {
		t.Fatalf("syncTaskUpstreamProxyFile: %v", err)
	}
	taskRaw, err := os.ReadFile(filepath.Join(auditRoot, "7", UpstreamProxyFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(taskRaw), "pool.example") || strings.Contains(string(taskRaw), "poolpass") ||
		strings.Contains(string(taskRaw), "vpc-connector") || strings.Contains(string(taskRaw), "VPC-SECRET") {
		t.Fatalf("task upstream config leaked pool/private credentials: %s", taskRaw)
	}
	var taskCfg UpstreamProxyConfig
	if err := json.Unmarshal(taskRaw, &taskCfg); err != nil {
		t.Fatal(err)
	}
	if len(taskCfg.Proxies) != 1 || len(taskCfg.PrivateProxies) != 1 {
		t.Fatalf("task router config = %+v", taskCfg)
	}
	for _, raw := range []string{taskCfg.Proxies[0], taskCfg.PrivateProxies[0]} {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() != "safeguard-egress-router" || u.User.Username() != "7" {
			t.Fatalf("task router URL = %q err=%v", raw, err)
		}
		if _, ok := ParseEgressRouterProxyAuth("Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.String())), secret); !ok {
			t.Fatalf("task router URL auth did not validate: %q", raw)
		}
	}
	pubRaw, err := os.ReadFile(filepath.Join(auditRoot, EgressRouterPublicConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pubRaw), "pool.example") || !strings.Contains(string(pubRaw), `"proxy_ids":["42"]`) {
		t.Fatalf("router public config missing pool config: %s", pubRaw)
	}
	privRaw, err := os.ReadFile(filepath.Join(auditRoot, EgressRouterPrivateConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(privRaw), "vpc-connector.example") {
		t.Fatalf("router private config missing private proxy: %s", privRaw)
	}
}

func TestTaskSubnetAllocatorAvoidsExistingNetworks(t *testing.T) {
	pool := netip.MustParsePrefix("100.64.0.0/10")
	slots := uint64(1) << (taskNetSubnetBits - pool.Bits())
	slot := taskIDHash("task-a") % slots
	conflict := netip.PrefixFrom(taskNetSlotBase(pool, slot), taskNetSubnetBits).Masked()
	other := netip.PrefixFrom(taskNetSlotBase(pool, (slot+1)%slots), taskNetSubnetBits).Masked()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"Name": "existing-1", "IPAM": map[string]any{"Config": []map[string]string{{"Subnet": conflict.String()}}}},
			{"Name": "existing-2", "IPAM": map[string]any{"Config": []map[string]string{{"Subnet": other.String()}}}},
		})
	}))
	defer fake.Close()
	b := NewDockerBackend(DockerConfig{TaskNetPool: "100.64.0.0/10"})
	tr := b.http.Transport.(*http.Transport)
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", fake.Listener.Addr().String())
	}
	t.Cleanup(tr.CloseIdleConnections)
	pfx, gw, ok, err := b.allocateTaskSubnet(context.Background(), "task-a")
	if err != nil || !ok {
		t.Fatalf("allocateTaskSubnet = (%v,%v,%v,%v)", pfx, gw, ok, err)
	}
	if pfx.Bits() != taskNetSubnetBits || !pool.Contains(pfx.Addr()) || pfx.Overlaps(conflict) || pfx.Overlaps(other) {
		t.Fatalf("allocated subnet %v overlaps existing networks", pfx)
	}
	if gw != pfx.Addr().Next() || !pfx.Contains(gw) {
		t.Fatalf("gateway %v not first host of %v", gw, pfx)
	}
	// Invalid pool fails closed.
	bad := NewDockerBackend(DockerConfig{TaskNetPool: "172.16.0.0/28"})
	if _, _, _, err := bad.allocateTaskSubnet(context.Background(), "task-a"); err == nil {
		t.Fatal("pool 172.16.0.0/28 is too small for per-task /27 and should fail")
	}
}

func TestEgressSidecarThroughSharedRouterChain(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "chain-target-ok")
	}))
	defer targetSrv.Close()
	tu, _ := url.Parse(targetSrv.URL)

	var upHits atomic.Int64
	up := startMockAuthUpstreamProxy(t, "chain-up", "u", "p", nil, &upHits)
	upURL := strings.Replace(up.URL, "http://", "http://u:p@", 1)
	routerCfg := filepath.Join(t.TempDir(), EgressRouterPublicConfigFile)
	if err := writeUpstreamProxyFile(routerCfg, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "per_request",
		Proxies:    []string{upURL},
		ProxyIDs:   []string{"pool-9"},
	}, false); err != nil {
		t.Fatal(err)
	}
	const secret = "chain-router-secret"
	router := httptest.NewServer(&EgressRouterHandler{Store: NewUpstreamProxyStore(routerCfg), Secret: secret})
	defer router.Close()
	routerURL, err := EgressRouterProxyURL(router.URL, secret, "7")
	if err != nil {
		t.Fatal(err)
	}
	taskCfg := filepath.Join(t.TempDir(), UpstreamProxyFileName)
	if err := writeUpstreamProxyFile(taskCfg, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "off",
		Proxies:    []string{routerURL},
		ProxyIDs:   []string{"egress-router"},
	}, false); err != nil {
		t.Fatal(err)
	}
	policy, err := NewEgressPolicy("chain-task", nil, []string{"127.0.0.1/32", "203.0.113.0/24"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := NewEgressProxy(policy)
	ep.Upstream = NewUpstreamProxyStore(taskCfg)
	ep.PrivateUpstream = NewPrivateUpstreamProxyStore(taskCfg)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	defer ep.Close()
	go func() { _ = ep.httpServer.Serve(ln) }()
	pURL, _ := url.Parse("http://" + ln.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pURL), DisableKeepAlives: true}, Timeout: 5 * time.Second}

	// Plain HTTP through sidecar -> router -> pool proxy.
	resp, err := client.Get("http://203.0.113.10/plain")
	if err != nil {
		t.Fatalf("sidecar plain through router failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "via-chain-up:/plain" {
		t.Fatalf("sidecar plain through router = %d %q", resp.StatusCode, body)
	}

	// CONNECT through sidecar -> router -> pool proxy -> local target.
	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", tu.Host, tu.Host)
	cresp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil || cresp.StatusCode != 200 {
		_ = conn.Close()
		t.Fatalf("sidecar CONNECT through router: resp=%v err=%v", cresp, err)
	}
	_, _ = fmt.Fprintf(conn, "GET /tunnel HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", tu.Host)
	raw, _ := io.ReadAll(conn)
	_ = conn.Close()
	if !strings.Contains(string(raw), "chain-target-ok") {
		t.Fatalf("sidecar tunnel body = %q", raw)
	}
	if upHits.Load() < 2 {
		t.Fatalf("upstream hits = %d, want >=2", upHits.Load())
	}
}

func TestRouterHealthSnapshotIsSanitized(t *testing.T) {
	cfgFile := filepath.Join(t.TempDir(), UpstreamProxyFileName)
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "per_request",
		Proxies:    []string{"http://u:supersecret@proxy-one.example:3128", "http://proxy-two.example:3128"},
		ProxyIDs:   []string{"101", "102"},
	}, false); err != nil {
		t.Fatal(err)
	}
	store := NewUpstreamProxyStore(cfgFile)
	if _, err := store.Config(); err != nil {
		t.Fatal(err)
	}
	store.recordFailure(0, normalizeUpstreamTarget("target.example:443"), EgressErrorUpstreamTimeout, false)
	store.recordSuccess(1, normalizeUpstreamTarget("target.example:443"), 120*time.Millisecond)
	healthFile := filepath.Join(t.TempDir(), "egress-router", "router-health.json")
	if err := WriteEgressRouterHealth(healthFile, store, nil); err != nil {
		t.Fatalf("WriteEgressRouterHealth: %v", err)
	}
	raw, err := os.ReadFile(healthFile)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("proxy-one.example")) || bytes.Contains(raw, []byte("supersecret")) {
		t.Fatalf("health snapshot leaked proxy address/credentials: %s", raw)
	}
	var snap EgressRouterHealth
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode health snapshot: %v\n%s", err, raw)
	}
	if len(snap.Public.Proxies) != 2 || snap.Public.Proxies[0].ProxyID != "101" || snap.Public.Proxies[1].ProxyID != "102" {
		t.Fatalf("health proxies = %+v", snap.Public.Proxies)
	}
	if snap.Public.Proxies[0].CooldownTargets != 1 || snap.Public.Proxies[0].LastErrorCode != EgressErrorUpstreamTimeout {
		t.Fatalf("proxy 101 health = %+v", snap.Public.Proxies[0])
	}
	if snap.Public.Proxies[1].LastSuccess == "" || snap.Public.Proxies[1].FailingTargets != 0 {
		t.Fatalf("proxy 102 health = %+v", snap.Public.Proxies[1])
	}
}
