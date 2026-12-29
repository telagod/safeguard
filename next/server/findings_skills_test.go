package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/telagod/safeguard/next/findings"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/skillsvc"
	"github.com/telagod/safeguard/next/store"
)

func TestFindingsPolicyAndSkillsEndpoints(t *testing.T) {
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
	defer pool.Exec(context.Background(), `DELETE FROM v2_settings WHERE key='findings_severity_policy_v1'`)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	box, _ := models.NewSecretBox(dataDir)
	mm := models.NewManager(st, box)
	sms := settings.NewManager(st, box)
	guard := netguard.New()
	mgr, err := manager.New(manager.Config{DataDir: dataDir, Settings: sms, Guard: guard, DisableScheduler: true}, st, mm)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	skillLib := skillsvc.New(dataDir+"/skills", "")
	_ = skillLib.Init()
	srv := httptest.NewServer(New(&Server{Store: st, Models: mm, Manager: mgr, Guard: guard, Skills: skillLib}))
	defer srv.Close()

	// 1. GET & PUT findings policy.
	resp, b := doJSON(t, "GET", srv.URL+"/api/findings/policy", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("policy GET: %d %s", resp.StatusCode, b)
	}
	var polResp struct {
		Policy findings.Policy `json:"policy"`
	}
	_ = json.Unmarshal(b, &polResp)
	pol := polResp.Policy
	for i := range pol.Categories {
		if pol.Categories[i].Key == "unauth" {
			pol.Categories[i].DefaultSeverity = "critical" // operator overrides unauth to critical
		}
	}
	resp, b = doJSON(t, "PUT", srv.URL+"/api/findings/policy", "", pol)
	if resp.StatusCode != 200 {
		t.Fatalf("policy PUT: %d %s", resp.StatusCode, b)
	}
	saved := findings.LoadPolicy(ctx, st)
	cat, sev := saved.Classify("vuln", "unauth", "", "unauthorized admin access", "")
	if cat != "unauth" || sev != "critical" {
		t.Fatalf("custom policy not applied: cat=%s sev=%s", cat, sev)
	}

	// 2. UpsertLoot and manual override protection.
	_, _ = pool.Exec(ctx, `DELETE FROM v2_runs WHERE id=$1`, "loot_test_r1")
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM v2_runs WHERE id=$1`, "loot_test_r1") })
	r := &store.Run{ID: "loot_test_r1", Target: "example.com", MaxRounds: 1, MaxDurationSec: 60}
	_ = st.InsertRun(ctx, r)
	_ = st.UpsertLoot(ctx, &store.Loot{
		RunID: r.ID, DedupKey: "k1", Kind: "vuln", Target: "https://example.com/admin",
		VulnClass: "unauth", Category: cat, Severity: sev, SeveritySource: "auto", Plain: "未授权访问后台管理接口泄露数据", Verdict: "verified",
	})
	items, err := st.QueryLoot(ctx, store.LootFilter{Verdict: "verified", Severity: "critical", Category: "unauth", Limit: 10})
	if err != nil || len(items) == 0 {
		t.Fatalf("expected critical unauth loot in query, got %d err=%v", len(items), err)
	}
	// Manual severity patch to low.
	lid := items[0].ID
	resp, b = doJSON(t, "PATCH", srv.URL+"/api/loot/"+fmtInt64(lid), "", map[string]any{"severity": "low"})
	if resp.StatusCode != 200 {
		t.Fatalf("patch loot: %d %s", resp.StatusCode, b)
	}
	// Subsequent UpsertLoot must NOT overwrite manual severity.
	_ = st.UpsertLoot(ctx, &store.Loot{
		RunID: r.ID, DedupKey: "k1", Kind: "vuln", VulnClass: "unauth", Severity: "high", Category: "unauth",
		Plain: "未授权访问后台管理接口泄露数据（补充证据）", Verdict: "verified",
	})
	after, _ := st.GetLoot(ctx, lid)
	if after.Severity != "low" || after.SeveritySource != "manual" {
		t.Fatalf("manual severity was overwritten: %s (%s)", after.Severity, after.SeveritySource)
	}

	// 3. Skills CRUD.
	resp, b = doJSON(t, "POST", srv.URL+"/api/skills", "", map[string]any{"name": "my-skill", "description": "Test playbook"})
	if resp.StatusCode != 200 {
		t.Fatalf("create skill: %d %s", resp.StatusCode, b)
	}
	resp, b = doJSON(t, "PATCH", srv.URL+"/api/skills/my-skill/meta", "", map[string]bool{"enabled": false})
	if resp.StatusCode != 200 {
		t.Fatalf("disable skill: %d %s", resp.StatusCode, b)
	}
	en, _ := skillsvc.ListEnabledSummaries(skillLib.Dir)
	for _, it := range en {
		if it.Name == "my-skill" {
			t.Fatal("disabled skill still in enabled list")
		}
	}
}
