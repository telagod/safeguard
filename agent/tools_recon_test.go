package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	actool "github.com/Autumn-27/norma/tool"
)

func TestReconRouteExtractComputeTOTPAndProvenance(t *testing.T) {
	ts := NewToolSet(nil, "")

	// 1. route_extract (inline text)
	rawJS := `
const base = "https://api.example.com/v2/users";
fetch('/api/v1/admin/users');
const ws = new WebSocket("wss://stream.example.com/events");
const bkt = "https://corp-assets.s3.us-east-1.amazonaws.com/backup.tar.gz";
const tok = "sk-proj-RealHighEntropyKey987654ZyXwVuTsRq";
`
	inRoute, _ := json.Marshal(map[string]string{"text": rawJS})
	res, err := ts.routeExtract().Call(context.Background(), inRoute, nil)
	if err != nil || res.IsError {
		t.Fatalf("route_extract inline failed: err=%v out=%s", err, res.Flatten())
	}
	flat := res.Flatten()
	for _, want := range []string{"/api/v1/admin/users", "wss://stream.example.com/events", "corp-assets.s3.us-east-1.amazonaws.com", "openai", `"secret":"sk-proj-RealHighEntropyKey987654ZyXwVuTsRq"`, `"masked":"sk-proj-RealHighEntropyKey987654ZyXwVuTsRq"`} {
		if !strings.Contains(flat, want) {
			t.Fatalf("route_extract output missing %q: %s", want, flat)
		}
	}

	// Confined workspace file read via route_extract + lookup_secret_provenance
	base := t.TempDir()
	workDir := filepath.Join(base, "run1")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "bundle.js"), []byte(rawJS), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.txt")
	_ = os.WriteFile(outside, []byte("SECRET"), 0o600)

	confinedTS := NewToolSet(nil, base)
	tc := &actool.ToolContext{WorkingDir: workDir}
	inFile, _ := json.Marshal(map[string]string{"path": "bundle.js"})
	if res, err := confinedTS.routeExtract().Call(context.Background(), inFile, tc); err != nil || res.IsError || !strings.Contains(res.Flatten(), "/api/v1/admin/users") {
		t.Fatalf("route_extract confined file failed: err=%v res=%s", err, res.Flatten())
	}
	inEscape, _ := json.Marshal(map[string]string{"path": "../outside.txt"})
	if res, _ := confinedTS.routeExtract().Call(context.Background(), inEscape, tc); !res.IsError {
		t.Fatalf("expected path escape error, got %s", res.Flatten())
	}

	// 2. compute_totp RFC 6238 test vector (secret "12345678901234567890" -> GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ at t=59 => 94287082)
	code, _, err := ComputeTOTP("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", time.Unix(59, 0).UTC(), 30, 8, "SHA1")
	if err != nil || code != "94287082" {
		t.Fatalf("RFC 6238 vector mismatch: code=%q err=%v", code, err)
	}
	inTOTP, _ := json.Marshal(map[string]any{"secret": "JBSWY3DPEHPK3PXP", "timestamp": 1700000000, "digits": 6})
	if res, err := ts.computeTOTP().Call(context.Background(), inTOTP, nil); err != nil || res.IsError || !strings.Contains(res.Flatten(), `"code":`) {
		t.Fatalf("compute_totp tool failed: err=%v out=%s", err, res.Flatten())
	}

	// 3. lookup_secret_provenance
	inProv, _ := json.Marshal(map[string]string{
		"secret": "sk-proj-RealHighEntropyKey987654ZyXwVuTsRq",
		"path":   "bundle.js",
	})
	if res, err := confinedTS.lookupSecretProvenance().Call(context.Background(), inProv, tc); err != nil || res.IsError || !strings.Contains(res.Flatten(), `"openai"`) {
		t.Fatalf("lookup_secret_provenance failed: err=%v out=%s", err, res.Flatten())
	}
}

func TestReconHTTPHelpersJSHarvestMPASpiderAndWayback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>App Home</title><script src="/app.js"></script></head><body><a href="/admin">Admin</a><form action="/api/login"></form></body></html>`))
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`fetch("/api/v1/secrets"); //# sourceMappingURL=/app.js.map`))
		case "/admin":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>Admin Panel</title></head><body><a href="/admin/users">Users</a></body></html>`))
		case "/cdx/search/cdx":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[["original","statuscode","mimetype","timestamp"],["https://example.com/old-api","200","application/json","20230101000000"]]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := srv.Client()
	ctx := context.Background()

	jsOut, err := HarvestJS(ctx, client, srv.URL+"/", 5)
	if err != nil {
		t.Fatalf("HarvestJS: %v", err)
	}
	bJS, _ := json.Marshal(jsOut)
	if !strings.Contains(string(bJS), "/api/v1/secrets") || !strings.Contains(string(bJS), "/app.js.map") {
		t.Fatalf("HarvestJS output mismatch: %s", string(bJS))
	}

	spOut, err := SpiderMPA(ctx, client, srv.URL+"/", 10, 2)
	if err != nil {
		t.Fatalf("SpiderMPA: %v", err)
	}
	bSp, _ := json.Marshal(spOut)
	if !strings.Contains(string(bSp), "Admin Panel") || !strings.Contains(string(bSp), "/api/login") {
		t.Fatalf("SpiderMPA output mismatch: %s", string(bSp))
	}

	cdxOut, err := QueryWaybackCDX(ctx, client, srv.URL+"/cdx/search/cdx", "example.com", 10)
	if err != nil {
		t.Fatalf("QueryWaybackCDX: %v", err)
	}
	bCDX, _ := json.Marshal(cdxOut)
	if !strings.Contains(string(bCDX), "https://example.com/old-api") {
		t.Fatalf("QueryWaybackCDX output mismatch: %s", string(bCDX))
	}
}
