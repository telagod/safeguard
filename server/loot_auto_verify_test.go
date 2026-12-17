package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
	"github.com/telagod/safeguard/verifier"
)

func TestFindingRecordAutoVerifiesOfficialKeyAndSeparatesGateway(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	m.traffic, err = traffic.Open(filepath.Join(m.dir, "traffic"), ":0")
	if err != nil {
		t.Fatal(err)
	}

	gatewayKey := "sk-gw-QSOWKFwbrJWZ9dLiteLLMabc123"
	officialKey := "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`))
		case "/v1/chat/completions":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"ok"}}]}`))
		case "/key/info":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"info":{"max_budget":100,"spend":0,"key_alias":"gw-demo"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()

	task, err := m.CreateTask("auto verify mixed keys", "official vs gateway", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	var fid int64
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM traffic_evidence_snapshots WHERE id IN (SELECT evidence_snapshot_id FROM verification_runs WHERE finding_id=$1)`, fid)
		_, _ = m.pg.Exec(`DELETE FROM finding_traffic_bindings WHERE finding_id=$1`, fid)
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id=$2`, tid, fid)
		_, _ = m.pg.Exec(`DELETE FROM capability_handles WHERE task_id=$1 OR source_finding_id=$2`, tid, fid)
		_, _ = m.pg.Exec(`DELETE FROM exploration_leads WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM dead_ends WHERE task_id=$1`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	s.allowVerifierLoopback = true
	s.verifierDispatcher.Close()
	s.verifierDispatcher = verifier.NewDispatcher(s.verifierHTTPClient, func() bool { return false }, true)
	t.Cleanup(func() { s.verifierDispatcher.Close() })

	rec, err := s.evidenceStore().Record(ctx, db.RecordFindingInput{
		TaskID:        tid,
		ExplorationID: task.ExpID,
		VulnClass:     "secrets_config_leak",
		Name:          "Mixed config leak",
		Severity:      "high",
		Summary:       "Leaked env has both official OpenAI key and self-hosted LiteLLM gateway key at " + target.URL,
		Evidence:      "OPENAI_API_KEY=" + officialKey + "\nLITELLM_API_KEY=" + gatewayKey + "\nLITELLM_BASE_URL=" + target.URL,
		Worker:        "w-test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fid = rec.FindingID

	// Immediate auto-verification is triggered by OnFindingRecorded; poll until
	// both official and gateway keys have been separately verified.
	deadline := time.Now().Add(8 * time.Second)
	var items []db.LootFunnelItem
	var summary db.LootFunnelSummary
	for time.Now().Before(deadline) {
		resp, ferr := m.pg.BuildLootFunnel(db.LootFunnelFilter{FindingID: fid, Stage: "all"})
		if ferr == nil && resp != nil {
			summary = resp.Summary
			items = resp.Items
			live := 0
			for _, it := range items {
				if it.Liveness == "live" {
					live++
				}
			}
			if len(items) >= 2 && live >= 2 {
				break
			}
		}
		time.Sleep(75 * time.Millisecond)
	}

	if len(items) < 2 {
		t.Fatalf("expected auto-verification to record both keys, got %d items: %+v", len(items), items)
	}
	bySHA := map[string]db.LootFunnelItem{}
	for _, it := range items {
		bySHA[it.SecretSHA16] = it
	}
	off := bySHA[verifier.SecretSHA16(officialKey)]
	if off.Category != db.FindingCatAILLMKeys || off.Provider != "openai" || off.Origin != verifier.KeyOriginOfficial || off.Liveness != "live" {
		t.Fatalf("official key must be auto-verified as official/live in ai_llm_keys, got %+v", off)
	}
	gw := bySHA[verifier.SecretSHA16(gatewayKey)]
	if gw.Category != db.FindingCatAILLMEndpoints || gw.Provider != "litellm" || gw.Origin != verifier.KeyOriginGateway || gw.Liveness != "live" {
		t.Fatalf("gateway key must be separated into ai_llm_endpoints as gateway origin, got %+v", gw)
	}
	if summary.OfficialKeys != 1 || summary.OfficialLive != 1 || summary.GatewayKeys != 1 {
		t.Fatalf("unexpected summary origin counts: %+v", summary)
	}

	// The agent-recorded/persisted verification must not carry a fabricated billing tier.
	if strings.Contains(strings.ToLower(gw.BillingTier), "paid") && gw.BillingTier == "" {
		t.Fatalf("unexpected gateway billing tier: %q", gw.BillingTier)
	}
}
