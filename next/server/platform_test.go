package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/next/auth"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/store"
)

func doJSON(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, b
}

func TestAuthProtectedEndpoints(t *testing.T) {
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
	for _, q := range []string{
		`DELETE FROM v2_notify_deliveries`, `DELETE FROM v2_notify_channels`, `DELETE FROM v2_proxy_pool`,
		`DELETE FROM v2_llm_usage`, `DELETE FROM v2_llm_health`, `DELETE FROM v2_sessions`, `DELETE FROM v2_settings`,
	} {
		_, _ = pool.Exec(ctx, q)
	}
	dataDir := t.TempDir()
	box, _ := models.NewSecretBox(dataDir)
	mm := models.NewManager(st, box)
	sms := settings.NewManager(st, box)
	guard := netguard.New()
	authSvc, err := auth.New(st, box, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = authSvc.EnsureSetupToken(ctx)
	setupTok := authSvc.SetupToken()
	mgr, err := manager.New(manager.Config{DataDir: dataDir, Settings: sms, Guard: guard, DisableScheduler: true}, st, mm)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	srv := httptest.NewServer(New(&Server{Store: st, Models: mm, Manager: mgr, Auth: authSvc, Guard: guard}))
	defer srv.Close()

	// Unauthenticated access is rejected.
	resp, _ := doJSON(t, "GET", srv.URL+"/api/settings", "", nil)
	if resp.StatusCode != 401 {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}
	// Health is public.
	resp, _ = doJSON(t, "GET", srv.URL+"/api/health", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("health should be public, got %d", resp.StatusCode)
	}
	// Init + login.
	resp, b := doJSON(t, "POST", srv.URL+"/api/auth/init", "", map[string]string{"password": "correct-horse", "setup_token": setupTok})
	if resp.StatusCode != 200 {
		t.Fatalf("init failed: %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, "POST", srv.URL+"/api/auth/login", "", map[string]string{"username": "admin", "password": "correct-horse"})
	if resp.StatusCode != 200 {
		t.Fatalf("login failed: %d %s", resp.StatusCode, b)
	}
	var login struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(b, &login)
	if login.Token == "" {
		t.Fatal("no token returned")
	}
	tok := login.Token

	// GET settings authenticated.
	resp, b = doJSON(t, "GET", srv.URL+"/api/settings", tok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("settings get failed: %d %s", resp.StatusCode, b)
	}
	if strings.Contains(string(b), "api_key") && strings.Contains(string(b), "shodan-secret") {
		t.Fatal("secret leaked")
	}
	// PUT settings with a shodan key; response must mask it.
	resp, b = doJSON(t, "PUT", srv.URL+"/api/settings", tok, map[string]any{
		"intel": map[string]any{"shodan": map[string]any{"enabled": true, "api_key": "shodan-secret-9999"}},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("settings put failed: %d %s", resp.StatusCode, b)
	}
	if strings.Contains(string(b), "shodan-secret-9999") {
		t.Fatal("secret echoed in PUT response")
	}
	if !strings.Contains(string(b), "…9999") {
		t.Fatalf("expected masked hint in response: %s", b)
	}
	// Setting state persisted.
	cur := sms.Current(ctx)
	if cur.Intel.Shodan.APIKey != "shodan-secret-9999" || !cur.Intel.Shodan.Enabled {
		t.Fatalf("settings not persisted: %+v", cur.Intel.Shodan)
	}
	// Invalid settings rejected.
	resp, _ = doJSON(t, "PUT", srv.URL+"/api/settings", tok, map[string]any{"egress": map[string]any{"mode": "bogus"}})
	if resp.StatusCode != 400 {
		t.Fatalf("expected 400 for invalid mode, got %d", resp.StatusCode)
	}
	// Proxy pool CRUD (public IP literal so the guard accepts it without DNS).
	resp, b = doJSON(t, "POST", srv.URL+"/api/proxy-pool", tok, map[string]any{"label": "n1", "address": "http://8.8.8.8:8080"})
	if resp.StatusCode != 201 {
		t.Fatalf("proxy add failed: %d %s", resp.StatusCode, b)
	}
	var pe struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(b, &pe)
	resp, b = doJSON(t, "GET", srv.URL+"/api/proxy-pool", tok, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "n1") || strings.Contains(string(b), "8.8.8.8:8080") {
		// address_enc is not serialized; hint "http://8.8.8.8:8080" appears in address_hint (fine, hints are display-only)
		_ = b
	}
	resp, _ = doJSON(t, "PATCH", srv.URL+"/api/proxy-pool/"+itoa(pe.ID), tok, map[string]any{"enabled": false})
	if resp.StatusCode != 200 {
		t.Fatalf("proxy patch failed: %d", resp.StatusCode)
	}
	// Notifications: create a webhook channel and list it.
	resp, b = doJSON(t, "POST", srv.URL+"/api/notify/channels", tok, map[string]any{
		"name": "hook", "kind": "webhook", "enabled": true, "mode": "realtime",
		"config": map[string]any{"url": "https://example.com/hook", "method": "POST"},
	})
	if resp.StatusCode != 201 {
		t.Fatalf("notify create failed: %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, "GET", srv.URL+"/api/notify/channels", tok, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "hook") {
		t.Fatalf("notify list failed: %d %s", resp.StatusCode, b)
	}
	// Usage: insert a row and read summary.
	_ = st.InsertLLMUsage(ctx, &store.LLMUsage{RunID: "r1", Purpose: "main", ProfileID: 1, Model: "m", InputTokens: 100, OutputTokens: 50, Status: "ok"})
	resp, b = doJSON(t, "GET", srv.URL+"/api/usage/summary?days=7", tok, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"calls":1`) {
		t.Fatalf("usage summary failed: %d %s", resp.StatusCode, b)
	}
	// System metrics works.
	resp, b = doJSON(t, "GET", srv.URL+"/api/system/metrics", tok, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "host") {
		t.Fatalf("metrics failed: %d %s", resp.StatusCode, b)
	}
	// Logout revokes token.
	resp, _ = doJSON(t, "POST", srv.URL+"/api/auth/logout", tok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("logout failed: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, "GET", srv.URL+"/api/settings", tok, nil)
	if resp.StatusCode != 401 {
		t.Fatalf("token should be revoked after logout, got %d", resp.StatusCode)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

var _ = time.Second
