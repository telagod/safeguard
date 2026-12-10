package traffic

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestSetUpstreamProxyPickerRoundRobinAndClear(t *testing.T) {
	tr := &Traffic{}
	if err := tr.SetUpstreamProxy("http://127.0.0.1:9999"); err != nil {
		t.Fatalf("SetUpstreamProxy: %v", err)
	}

	u1, _ := url.Parse("http://127.0.0.1:8001")
	u2, _ := url.Parse("http://127.0.0.1:8002")
	u3, _ := url.Parse("http://127.0.0.1:8003")
	urls := []*url.URL{u1, u2, u3}
	var seq atomic.Uint64

	tr.SetUpstreamProxyPicker(func(*http.Request) *url.URL {
		idx := seq.Add(1) - 1
		return urls[idx%uint64(len(urls))]
	})

	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	wantOrder := []string{"127.0.0.1:8001", "127.0.0.1:8002", "127.0.0.1:8003", "127.0.0.1:8001"}
	for i, wantHost := range wantOrder {
		got, err := tr.resolveUpstreamProxy(req)
		if err != nil {
			t.Fatalf("call %d unexpected error: %v", i, err)
		}
		if got == nil || got.Host != wantHost {
			t.Fatalf("call %d host = %v, want %s", i, got, wantHost)
		}
	}

	// Clearing the picker falls back to the static upstream.
	tr.SetUpstreamProxyPicker(nil)
	got, err := tr.resolveUpstreamProxy(req)
	if err != nil {
		t.Fatalf("fallback unexpected error: %v", err)
	}
	if got == nil || got.Host != "127.0.0.1:9999" {
		t.Fatalf("fallback host = %v, want 127.0.0.1:9999", got)
	}
}
