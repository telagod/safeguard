package sandbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

func TestCustomUpstreamProxyStoreModesAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, UpstreamProxyFileName)
	store := NewUpstreamProxyStore(path)

	cfg, err := store.Config()
	if err != nil {
		t.Fatalf("Config(missing): %v", err)
	}
	if cfg.Mode != UpstreamProxyModeDirect {
		t.Fatalf("missing file Mode = %q, want %q", cfg.Mode, UpstreamProxyModeDirect)
	}

	if err := os.WriteFile(path, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _ = store.Config()
	if cfg.Mode != UpstreamProxyModeBlocked {
		t.Fatalf("corrupt file Mode = %q, want %q", cfg.Mode, UpstreamProxyModeBlocked)
	}

	if err := writeUpstreamProxyFile(path, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "per_request",
		Proxies:    []string{"http://user:s3cret@127.0.0.1:8080"},
	}, false); err != nil {
		t.Fatalf("writeUpstreamProxyFile: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %o, want 0600", st.Mode().Perm())
	}
	cfg, _ = store.Config()
	if cfg.Mode != UpstreamProxyModeProxy || len(cfg.Proxies) != 1 {
		t.Fatalf("valid file config = %+v", cfg)
	}
}

func startMockAuthUpstreamProxy(t *testing.T, tag, wantUser, wantPass string, force407 *atomic.Bool, hits *atomic.Int64) *httptest.Server {
	t.Helper()
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if force407 != nil && force407.Load() {
			w.Header().Set("Proxy-Authenticate", `Basic realm="proxy"`)
			http.Error(w, "proxy auth required", http.StatusProxyAuthRequired)
			return
		}
		if r.Header.Get("Proxy-Authorization") != wantAuth {
			w.Header().Set("Proxy-Authenticate", `Basic realm="proxy"`)
			http.Error(w, "bad proxy credentials", http.StatusProxyAuthRequired)
			return
		}
		if hits != nil {
			hits.Add(1)
		}
		if r.Method == http.MethodConnect {
			upConn, err := net.DialTimeout("tcp", r.Host, 5*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				_ = upConn.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			cc, buf, err := hj.Hijack()
			if err != nil {
				_ = upConn.Close()
				return
			}
			_, _ = io.WriteString(cc, "HTTP/1.1 200 Connection Established\r\n\r\n")
			go func() {
				defer upConn.Close()
				_, _ = io.Copy(upConn, buf)
			}()
			go func() {
				defer cc.Close()
				_, _ = io.Copy(cc, upConn)
			}()
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "via-%s:%s", tag, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func socks5ConnectVia(proxyAddr, targetHost string, targetPort int) (byte, error) {
	c, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return 0, err
	}
	var method [2]byte
	if _, err := io.ReadFull(c, method[:]); err != nil {
		return 0, err
	}
	ip := net.ParseIP(targetHost).To4()
	if ip == nil {
		return 0, fmt.Errorf("expected IPv4 literal, got %q", targetHost)
	}
	req := []byte{0x05, 0x01, 0x00, 0x01, ip[0], ip[1], ip[2], ip[3], byte(targetPort >> 8), byte(targetPort)}
	if _, err := c.Write(req); err != nil {
		return 0, err
	}
	var resp [10]byte
	if _, err := io.ReadFull(c, resp[:]); err != nil {
		return 0, err
	}
	return resp[1], nil
}

func TestCustomEgressProxyUpstreamIsolationAndFailClosed(t *testing.T) {
	var targetHits atomic.Int64
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, "target-ok")
	}))
	defer targetSrv.Close()
	tu, _ := url.Parse(targetSrv.URL)
	targetHost := tu.Hostname()
	var targetPort int
	_, _ = fmt.Sscanf(tu.Port(), "%d", &targetPort)

	var force407 atomic.Bool
	var up1Hits, up2Hits atomic.Int64
	up1 := startMockAuthUpstreamProxy(t, "up1", "alice", "pass1!", &force407, &up1Hits)
	up2 := startMockAuthUpstreamProxy(t, "up2", "bob", "pass2!", &force407, &up2Hits)
	up1AuthURL := strings.Replace(up1.URL, "http://", "http://alice:pass1!@", 1)
	up2AuthURL := strings.Replace(up2.URL, "http://", "http://bob:pass2!@", 1)

	cfgFile := filepath.Join(t.TempDir(), UpstreamProxyFileName)
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "off",
		Proxies:    []string{up1AuthURL},
	}, false); err != nil {
		t.Fatal(err)
	}

	policy, err := NewEgressPolicy("iso-1", nil, []string{targetHost + "/32"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := NewEgressProxy(policy)
	ep.Upstream = NewUpstreamProxyStore(cfgFile)

	hln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = hln.Close()
		t.Fatal(err)
	}
	defer ep.Close()
	go func() { _ = ep.httpServer.Serve(hln) }()
	go func() { _ = ep.ServeSOCKS5(context.Background(), sln) }()

	epURL, _ := url.Parse("http://" + hln.Addr().String())
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(epURL), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}

	// 1. Plain HTTP routes via upstream proxy with auth.
	resp, err := client.Get("http://" + net.JoinHostPort(targetHost, tu.Port()) + "/hello")
	if err != nil {
		t.Fatalf("plain HTTP through upstream: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "via-up1:/hello" {
		t.Fatalf("plain HTTP got status=%d body=%q", resp.StatusCode, string(body))
	}
	if targetHits.Load() != 0 || up1Hits.Load() != 1 {
		t.Fatalf("expected 0 direct target hits and 1 upstream hit, got target=%d up1=%d", targetHits.Load(), up1Hits.Load())
	}

	// 2. CONNECT tunnel routes via upstream proxy and reaches target only via upstream.
	conn, err := net.DialTimeout("tcp", hln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", tu.Host, tu.Host)
	cResp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil || cResp.StatusCode != 200 {
		_ = conn.Close()
		t.Fatalf("CONNECT through upstream failed: resp=%v err=%v", cResp, err)
	}
	_, _ = fmt.Fprintf(conn, "GET /tunnel HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", tu.Host)
	tunnelRaw, _ := io.ReadAll(conn)
	_ = conn.Close()
	if !strings.Contains(string(tunnelRaw), "target-ok") || up1Hits.Load() != 2 || targetHits.Load() != 1 {
		t.Fatalf("tunnel unexpected: raw=%q up1=%d target=%d", string(tunnelRaw), up1Hits.Load(), targetHits.Load())
	}

	// 3. SOCKS5 routes via upstream proxy as well.
	sc, err := net.DialTimeout("tcp", sln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = sc.Write([]byte{0x05, 0x01, 0x00})
	var m [2]byte
	_, _ = io.ReadFull(sc, m[:])
	ip4 := net.ParseIP(targetHost).To4()
	_, _ = sc.Write([]byte{0x05, 0x01, 0x00, 0x01, ip4[0], ip4[1], ip4[2], ip4[3], byte(targetPort >> 8), byte(targetPort)})
	var srep [10]byte
	if _, err := io.ReadFull(sc, srep[:]); err != nil || srep[1] != 0x00 {
		_ = sc.Close()
		t.Fatalf("SOCKS5 via upstream failed: rep=%v err=%v", srep[1], err)
	}
	_, _ = fmt.Fprintf(sc, "GET /socks HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", tu.Host)
	_, _ = io.ReadAll(sc)
	_ = sc.Close()
	if up1Hits.Load() != 3 || targetHits.Load() != 2 {
		t.Fatalf("SOCKS5 counts unexpected: up1=%d target=%d", up1Hits.Load(), targetHits.Load())
	}

	// 4. Out-of-scope private / metadata IP is STILL rejected by Policy (403 / 0x02) BEFORE touching upstream.
	if resp, err := client.Get("http://169.254.169.254/latest/meta-data/"); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("IMDS status = %d, want 403", resp.StatusCode)
		}
	}
	if up1Hits.Load() != 3 {
		t.Fatalf("out-of-scope IMDS reached upstream proxy! up1=%d", up1Hits.Load())
	}

	// 5. When upstream proxy returns 407, EgressProxy returns 503 / 0x02 and NEVER falls back to direct target.
	force407.Store(true)
	prevTarget := targetHits.Load()
	resp407, err := client.Get("http://" + net.JoinHostPort(targetHost, tu.Port()) + "/should-fail")
	if err == nil {
		_, _ = io.ReadAll(resp407.Body)
		_ = resp407.Body.Close()
		if resp407.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("plain HTTP when upstream 407 = %d, want 503", resp407.StatusCode)
		}
	}
	if rep, err := socks5ConnectVia(sln.Addr().String(), targetHost, targetPort); err != nil || rep != 0x02 {
		t.Fatalf("SOCKS5 when upstream 407 = rep %x err %v, want rep 0x02", rep, err)
	}
	if targetHits.Load() != prevTarget {
		t.Fatalf("DIRECT FALLBACK LEAK DETECTED when upstream returned 407: direct target hits %d -> %d", prevTarget, targetHits.Load())
	}

	// 6. Mode="blocked" immediately refuses all HTTP/CONNECT/SOCKS5 requests without dialing anything.
	force407.Store(false)
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:   UpstreamProxyModeBlocked,
		Reason: "proxy authentication failed (407)",
	}, false); err != nil {
		t.Fatal(err)
	}
	// Nudge mtime past any coarse filesystem timestamp granularity if needed.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgFile, future, future)

	respBlk, err := client.Get("http://" + net.JoinHostPort(targetHost, tu.Port()) + "/blocked")
	if err == nil {
		bodyBlk, _ := io.ReadAll(respBlk.Body)
		_ = respBlk.Body.Close()
		if respBlk.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(bodyBlk), "407") {
			t.Fatalf("blocked plain HTTP status=%d body=%q", respBlk.StatusCode, string(bodyBlk))
		}
	}
	if rep, err := socks5ConnectVia(sln.Addr().String(), targetHost, targetPort); err != nil || rep != 0x02 {
		t.Fatalf("SOCKS5 when blocked = rep %x err %v, want 0x02", rep, err)
	}
	if targetHits.Load() != prevTarget || up1Hits.Load() != 3 {
		t.Fatalf("blocked mode dialed direct/upstream: target=%d up1=%d", targetHits.Load(), up1Hits.Load())
	}

	// 7. per_request rotates across up1 and up2 cleanly.
	if err := writeUpstreamProxyFile(cfgFile, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "per_request",
		Proxies:    []string{up1AuthURL, up2AuthURL},
	}, false); err != nil {
		t.Fatal(err)
	}
	future2 := future.Add(2 * time.Second)
	_ = os.Chtimes(cfgFile, future2, future2)

	for i := 0; i < 4; i++ {
		r, err := client.Get("http://" + net.JoinHostPort(targetHost, tu.Port()) + "/rr")
		if err != nil {
			t.Fatalf("rr request %d: %v", i, err)
		}
		_, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("rr request %d status=%d", i, r.StatusCode)
		}
	}
	if up1Hits.Load() < 4 || up2Hits.Load() < 2 {
		t.Fatalf("expected round-robin across both proxies, got up1=%d up2=%d", up1Hits.Load(), up2Hits.Load())
	}
}

func TestCustomRunnerUpstreamProxySyncAndBlockedExec(t *testing.T) {
	auditDir := t.TempDir()
	wsDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(auditDir, "42"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := NewDockerBackend(DockerConfig{
		WorkspaceRoot:     wsDir,
		HostWorkspaceRoot: wsDir,
		AuditRoot:         auditDir,
		HostAuditRoot:     auditDir,
	})
	rs, err := NewRunnerServer("tok-up", "v-test", b)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(rs.Handler())
	defer ts.Close()

	stopTestLeaseTimers(t, rs, "42")
	client, err := NewPolicyClient(PanelConfig{RunnerURL: ts.URL, RunnerToken: "tok-up", RunIsolation: IsolationShared}, func(context.Context, string, int64) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Reject invalid proxy config with ErrBadRequest.
	if err := client.SetUpstreamProxy(ctx, UpstreamProxyConfig{Mode: UpstreamProxyModeProxy}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("SetUpstreamProxy(empty proxies) = %v, want ErrBadRequest", err)
	}

	// Pushing blocked mode persists runner file, fans out to task audit dir, and blocks Exec.
	if err := client.SetUpstreamProxy(ctx, UpstreamProxyConfig{
		Mode:   UpstreamProxyModeBlocked,
		Reason: "proxy authentication failed (407)",
	}); err != nil {
		t.Fatalf("SetUpstreamProxy(blocked): %v", err)
	}

	// Verify task audit file written.
	taskFile := filepath.Join(auditDir, "42", UpstreamProxyFileName)
	raw, err := os.ReadFile(taskFile)
	if err != nil {
		t.Fatalf("task upstream file missing: %v", err)
	}
	var gotCfg UpstreamProxyConfig
	if err := json.Unmarshal(raw, &gotCfg); err != nil || gotCfg.Mode != UpstreamProxyModeBlocked {
		t.Fatalf("task upstream file = %+v, err=%v", gotCfg, err)
	}

	// Restarting DockerBackend reloads persisted blocked mode from AuditRoot/_upstream_proxy.json.
	b2 := NewDockerBackend(DockerConfig{AuditRoot: auditDir})
	if b2.currentUpstreamProxy().Mode != UpstreamProxyModeBlocked {
		t.Fatalf("reloaded backend mode = %q, want blocked", b2.currentUpstreamProxy().Mode)
	}

	// Client Exec sees ErrProxyBlocked and IsUnavailable == false.
	_, err = client.Exec(ctx, "42", ExecRequest{Argv: []string{"true"}, PolicyRevision: 1})
	if !errors.Is(err, ErrProxyBlocked) || IsUnavailable(err) {
		t.Fatalf("Exec when blocked = %v (IsUnavailable=%v), want ErrProxyBlocked without ErrRunnerUnavailable", err, IsUnavailable(err))
	}

	// Unused import guard for netip in this file if needed.
	_ = netip.Addr{}
}

func TestPerRequestRotationShuffleBagFair(t *testing.T) {
	store := NewUpstreamProxyStore("")
	cfg := UpstreamProxyConfig{Mode: UpstreamProxyModeProxy, RotateMode: "per_request"}
	var urls []*url.URL
	for i := 0; i < 5; i++ {
		u, err := url.Parse(fmt.Sprintf("http://proxy-%d.example:8080", i))
		if err != nil {
			t.Fatal(err)
		}
		urls = append(urls, u)
	}
	counts := map[string]int{}
	for i := 0; i < 5; i++ {
		cands := store.selectCandidates(cfg, urls)
		if len(cands) != 3 {
			t.Fatalf("candidates = %d, want 3 fallback candidates", len(cands))
		}
		if cands[0] == cands[1] || cands[0] == cands[2] || cands[1] == cands[2] {
			t.Fatalf("candidates not distinct: %v", cands)
		}
		counts[cands[0].String()]++
	}
	for _, u := range urls {
		if counts[u.String()] != 1 {
			t.Fatalf("primary rotation counts = %v, want each proxy once per cycle", counts)
		}
	}
	// The next cycle must also cover every proxy exactly once.
	counts = map[string]int{}
	for i := 0; i < 5; i++ {
		counts[store.selectCandidates(cfg, urls)[0].String()]++
	}
	for _, u := range urls {
		if counts[u.String()] != 1 {
			t.Fatalf("second cycle counts = %v, want each proxy once", counts)
		}
	}
}
