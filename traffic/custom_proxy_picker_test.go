package traffic

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestSetUpstreamProxyPickerRoundRobinAndClear(t *testing.T) {
	tr := &Traffic{}
	if tr.UpstreamProxyRequired() {
		t.Fatal("UpstreamProxyRequired = true on empty Traffic, want false")
	}
	if err := tr.SetUpstreamProxy("http://127.0.0.1:9999"); err != nil {
		t.Fatalf("SetUpstreamProxy: %v", err)
	}
	if !tr.UpstreamProxyRequired() {
		t.Fatal("UpstreamProxyRequired = false with static upstream, want true")
	}

	u1, _ := url.Parse("http://127.0.0.1:8001")
	u2, _ := url.Parse("http://127.0.0.1:8002")
	u3, _ := url.Parse("http://127.0.0.1:8003")
	urls := []*url.URL{u1, u2, u3}
	var seq atomic.Uint64

	tr.SetUpstreamProxyPicker(func(*http.Request) (*url.URL, error) {
		idx := seq.Add(1) - 1
		return urls[idx%uint64(len(urls))], nil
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

	// Returning an error from the picker must fail closed without falling back
	// to the static upstream or returning nil/nil (direct).
	wantErr := errors.New("all configured proxies unavailable")
	tr.SetUpstreamProxyPicker(func(*http.Request) (*url.URL, error) {
		return nil, wantErr
	})
	if !tr.UpstreamProxyRequired() {
		t.Fatal("UpstreamProxyRequired = false with error picker, want true")
	}
	got, err := tr.CheckUpstreamProxy(req)
	if !errors.Is(err, wantErr) || got != nil {
		t.Fatalf("fail-closed picker returned (%v, %v), want (nil, %v)", got, err, wantErr)
	}

	// Clearing the picker falls back to the static upstream.
	tr.SetUpstreamProxyPicker(nil)
	got, err = tr.resolveUpstreamProxy(req)
	if err != nil {
		t.Fatalf("fallback unexpected error: %v", err)
	}
	if got == nil || got.Host != "127.0.0.1:9999" {
		t.Fatalf("fallback host = %v, want 127.0.0.1:9999", got)
	}
	_ = tr.SetUpstreamProxy("")
	if tr.UpstreamProxyRequired() {
		t.Fatal("UpstreamProxyRequired = true after clearing static upstream, want false")
	}
}
