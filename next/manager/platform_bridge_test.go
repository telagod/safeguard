package manager

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/next/platformtools"
	"github.com/telagod/safeguard/next/store"
)

func TestPlatformBridgeEndToEndHTTPAndAssets(t *testing.T) {
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NEXT_TEST_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := store.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM v2_assets WHERE dedup_key LIKE 'bridge-e2e-%' OR domain LIKE '%bridge-e2e%'`)
	defer pool.Exec(ctx, `DELETE FROM v2_http_records WHERE run_id = 'bridge_e2e_run'`)

	// Local upstream test server (not loopback-allowed by ScopeCheck unless scope allows; run=nil skips scope, SSRF guard for loopback is permissive? check)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("<html><title>Bridge Test Portal</title><body>token-marker-xyz</body></html>"))
	}))
	defer upstream.Close()

	// Test via broker directly (host-side): launch runPlatformBroker with a scoped run allowing 127.0.0.1 via CIDR.
	r := &store.Run{ID: "bridge_e2e_run", ScopeCIDRs: []string{"127.0.0.0/8"}, AllowPublicEgress: false}
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	bridgeDir := filepath.Join(t.TempDir(), "work")
	_ = os.MkdirAll(bridgeDir, 0o755)
	m := &Manager{store: st}
	go m.runPlatformBroker(runCtx, r, bridgeDir, platformtools.New(st))

	// Place orch-platform script in work dir and run it like the sandbox agent does.
	binDir := filepath.Join(bridgeDir, ".orch-bin")
	_ = os.MkdirAll(binDir, 0o755)
	script := filepath.Join(binDir, "orch-platform")
	if err := os.WriteFile(script, []byte(orchPlatformHelper), 0o755); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)

	// 1. HTTP via script
	cmd := exec.Command("python3", script, "http", "GET", upstream.URL+"/admin")
	cmd.Dir = bridgeDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("orch-platform http failed: %v %s", err, out)
	}
	var httpResp map[string]any
	if err := json.Unmarshal(out, &httpResp); err != nil {
		t.Fatalf("bad json: %s", out)
	}
	if int(httpResp["status"].(float64)) != 200 || !strings.Contains(httpResp["body"].(string), "token-marker-xyz") {
		t.Fatalf("unexpected http result: %v", httpResp)
	}

	// 2. Verify traffic recorded in DB
	recs, err := st.QueryHTTPRecords(ctx, "token-marker-xyz", "", "", "bridge_e2e_run", 0, 10)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 recorded http row, got %d err=%v", len(recs), err)
	}

	// 3. Record assets via script
	assetJSON := `[{"type":"subdomain","domain":"bridge-e2e.example.com"}]`
	cmd2 := exec.Command("python3", script, "record_assets", assetJSON)
	cmd2.Dir = bridgeDir
	out2, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("record_assets failed: %v %s", err, out2)
	}
	// Query global dedup
	all, _, _ := st.QueryAssets(ctx, store.AssetFilter{Type: "subdomain", Q: "bridge-e2e", Limit: 5})
	if len(all) == 0 {
		t.Fatal("asset saved by script not found in inventory")
	}
	pool.Exec(ctx, `DELETE FROM v2_assets WHERE domain LIKE '%bridge-e2e%'`)
}
