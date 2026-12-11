package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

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
