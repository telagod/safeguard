package sandbox

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestHedgedPlainHTTPBodyNotCancelledOnReturn(t *testing.T) {
	payload := bytes.Repeat([]byte("abcdef0123456789"), 8192) // 128 KB body
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(200)
		_, _ = w.Write(payload)
	}))
	defer target.Close()
	tURL, _ := url.Parse(target.URL)

	// Transparent plain-HTTP upstream proxy that forwards absolute-URI requests to target.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := r.Clone(r.Context())
		req.URL.Scheme = tURL.Scheme
		req.URL.Host = tURL.Host
		req.Host = tURL.Host
		req.RequestURI = ""
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, UpstreamProxyFileName)
	if err := writeUpstreamProxyFile(path, UpstreamProxyConfig{
		Mode:       UpstreamProxyModeProxy,
		RotateMode: "per_request",
		Proxies:    []string{upstream.URL},
	}, false); err != nil {
		t.Fatal(err)
	}
	// Ensure file readable by store
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	store := NewUpstreamProxyStore(path)
	req, _ := http.NewRequest(http.MethodGet, target.URL+"/data", nil)
	resp, _, err := store.RoundTripPlainHTTPMeta(context.Background(), req)
	if err != nil {
		t.Fatalf("RoundTripPlainHTTPMeta: %v", err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("body truncated or corrupted: got %d bytes, want %d", len(got), len(payload))
	}
}
