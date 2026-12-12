package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
	"github.com/telagod/safeguard/verifier"
)

func TestLootFunnelEndpoint(t *testing.T) {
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

	task, err := m.CreateTask("server loot funnel test", "hunt keys", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	fid, err := m.pg.AddFinding(tid, 0, "ai_key_leak", "Exposed AI Studio key", "high", "Gemini key in config", "AIzaSyK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.RecordVerificationOutcome(fid, tid, verifier.Outcome{
		VerifierKey: "gemini_key",
		GateStage:   2,
		Verdict:     verifier.VerdictConfirmed,
		Liveness:    verifier.LivenessLive,
		ValueTier:   "P0",
		Provider:    "aistudio",
		Summary:     "Live AI Studio key",
		Metadata:    map[string]any{"quota_note": "40 models · live"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	getReq := func(urlPath string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, urlPath, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}

	wBad := getReq("/api/loot/funnel?task_id=not-a-number")
	if wBad.Code != 400 {
		t.Fatalf("expected 400 for bad task_id, got %d", wBad.Code)
	}

	w := getReq("/api/loot/funnel?task_id=" + task.ID + "&stage=usable&category=ai_llm_keys&provider=aistudio&q=40+models")
	if w.Code != 200 {
		t.Fatalf("GET /api/loot/funnel status=%d body=%s", w.Code, w.Body.String())
	}
	var resp db.LootFunnelResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Summary.VerifiedLive != 1 || len(resp.Items) != 1 || resp.Items[0].Provider != "aistudio" {
		t.Fatalf("unexpected loot funnel HTTP response: %+v", resp)
	}
}

func TestExtractReportFindingIDsAndFunnelReporterGating(t *testing.T) {
	fid, nid := extractReportFindingIDs("finding recorded: 405\n{\"finding_id\":88,\"finding_node_id\":405}")
	if fid != 88 || nid != 405 {
		t.Fatalf("extractReportFindingIDs = (%d, %d), want (88, 405)", fid, nid)
	}

	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	task, err := m.CreateTask("reporter gate test", "verify gate", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})
	fidRej, err := m.pg.AddFinding(tid, 0, "ai_key_leak", "Dead key", "medium", "dead", "sk-deadbeef0000111122223333", "w-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.RecordVerificationOutcome(fidRej, tid, verifier.Outcome{
		VerifierKey: "openai_key", GateStage: 2, Verdict: verifier.VerdictRejected, Liveness: verifier.LivenessRevoked, ValueTier: "P3",
	}, ""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	s.seedOrchestrationTools()

	fRej, _ := m.pg.GetFinding(fidRej)
	if n := s.maybeAutoEscalateLootVerifier(fRej, verifier.Outcome{Verdict: verifier.VerdictRejected}); n != 0 {
		t.Fatalf("rejected finding must never auto-escalate, got %d", n)
	}
	// triggerReporterForFinding must ignore rejected finding and create 0 conversations.
	s.triggerReporterForFinding(fidRej, tid, "test_rejected")
	convs, err := m.pg.ListFindingConversations(fidRej, 10)
	if err != nil || len(convs) != 0 {
		t.Fatalf("expected 0 reporter conversations for rejected finding, got %d (err=%v)", len(convs), err)
	}
}

func TestGetTaskBlackboardToolAndPermissions(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	task, err := m.CreateTask("blackboard tool test", "share handles", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM task_credentials WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM dead_ends WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM exploration_leads WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM capability_handles WHERE task_id=$1`, tid)
		_ = m.pg.DeleteTask(tid)
	})

	if _, err := m.pg.UpsertCapabilityHandle(db.CapabilityHandleInput{
		TaskID: &tid, Kind: "api_key", Label: "OpenAI Live", TargetScope: "https://api.openai.com",
		SecretPlain: "sk-proj-secretvalue123456", Liveness: "verified_live",
		Capabilities: map[string]any{"billing_tier": "Tier 2"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.InsertExplorationLead(db.ExplorationLeadInput{
		TaskID: tid, TargetURL: "https://api.openai.com/v1/models", VulnClass: "ai_key_leak",
		Hypothesis: "Check flagship models", EVScore: 90,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.UpsertTaskCredential(tid, db.TaskCredentialInput{
		Domain: "app.example.com", Username: "alice", Password: "super-secret-password", Source: "user",
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	s.seedOrchestrationTools()

	toolRow, err := m.pg.GetTool("get_task_blackboard")
	if err != nil || toolRow == nil {
		t.Fatalf("missing get_task_blackboard tool row: %v", err)
	}
	for _, wantAgent := range []string{"auto", "pentest", "mainagent", "planner", "worker"} {
		found := false
		for _, ag := range toolRow.Agents {
			if ag == wantAgent {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("get_task_blackboard not bound to %s: %v", wantAgent, toolRow.Agents)
		}
	}

	callCtx := agent.WithRunInfo(ctx, agent.RunInfo{TaskID: tid})
	res, err := s.toolGetTaskBlackboard().Call(callCtx, json.RawMessage(`{"section":"all","limit":10}`), &actool.ToolContext{})
	if err != nil {
		t.Fatal(err)
	}
	flat := res.Flatten()
	if strings.Contains(flat, "sk-proj-secretvalue123456") || strings.Contains(flat, "super-secret-password") {
		t.Fatalf("get_task_blackboard leaked plaintext secret/password: %s", flat)
	}
	if !strings.Contains(flat, "OpenAI Live") || !strings.Contains(flat, "Check flagship models") || !strings.Contains(flat, `"has_password":true`) {
		t.Fatalf("unexpected get_task_blackboard output: %s", flat)
	}
}
