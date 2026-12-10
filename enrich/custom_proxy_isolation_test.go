package enrich

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/telagod/safeguard/sandbox"
)

func TestCustomEnrichSandboxProxyClientAndGuard(t *testing.T) {
	var targetHits, proxyHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("<title>Direct</title>"))
	}))
	defer target.Close()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		_, _ = w.Write([]byte("<title>Proxied</title>"))
	}))
	defer proxy.Close()

	policy, err := sandbox.NewEgressPolicy("t-iso", nil, []string{"127.0.0.1/32"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	e := New(nil, func() string { return proxy.URL }, 1)
	defer e.Close()
	e.SetSandboxPolicy(func(context.Context) *sandbox.EgressPolicy { return policy })

	// 1. Guard blocks before any connection is made (0 direct hits, 0 proxy hits).
	e.SetProxyGuard(func(context.Context) error { return errors.New("all proxies unavailable") })
	e.doHTTP(context.Background(), 1, target.URL)
	if targetHits.Load() != 0 || proxyHits.Load() != 0 {
		t.Fatalf("guard failed to block probe: target=%d proxy=%d", targetHits.Load(), proxyHits.Load())
	}

	// 2. When guard passes and proxy is configured, sandbox mode uses sandboxProxyClient (0 direct hits).
	e.SetProxyGuard(nil)
	tu, _ := url.Parse(target.URL)
	// e.as is nil only before UpsertHTTPService; use client directly to assert zero direct fallback.
	req, err := http.NewRequest(http.MethodGet, "http://"+tu.Host+"/ok", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := sandboxProxyClient(e.proxyFn).Do(req)
	if err != nil {
		t.Fatalf("sandboxProxyClient.Do: %v", err)
	}
	_ = resp.Body.Close()
	if proxyHits.Load() != 1 || targetHits.Load() != 0 {
		t.Fatalf("expected 1 proxy hit and 0 direct target hits, got proxy=%d target=%d", proxyHits.Load(), targetHits.Load())
	}
}
