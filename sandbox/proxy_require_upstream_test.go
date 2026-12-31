package sandbox

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestRequireUpstreamBlocksDirectMode(t *testing.T) {
	pol, err := NewEgressPolicy("t", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pol.AllowPublicEgress = true
	p := NewEgressProxy(pol)
	// No upstream store attached (would default to direct): RequireUpstream must refuse.
	p.RequireUpstream = true
	if got := p.publicUpstreamMode(); got != UpstreamProxyModeBlocked {
		t.Fatalf("publicUpstreamMode = %s, want blocked", got)
	}
	// Also when store explicitly reports direct (empty path -> direct mode).
	store := NewUpstreamProxyStore("")
	p.Upstream = store
	if got := p.publicUpstreamMode(); got != UpstreamProxyModeBlocked {
		t.Fatalf("publicUpstreamMode with empty store = %s, want blocked", got)
	}
	u, err := url.Parse("http://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	req := &http.Request{Method: http.MethodGet, URL: u, Header: http.Header{}}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code < 500 {
		t.Fatalf("expected upstream-unavailable 5xx, got %d", rec.Code)
	}
}
