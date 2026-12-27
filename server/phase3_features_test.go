package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/traffic"
)

func TestPhase3SARIFActionReportsEvolutionDelegationAndRollback(t *testing.T) {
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

	task, err := m.CreateTask("phase3 test task", "test phase3", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)

	var convID int64
	const gapTitle = "t-phase3-gap-mqtt"
	t.Cleanup(func() {
		if convID > 0 {
			_ = m.pg.DeleteConversation(convID)
		}
		_, _ = m.pg.Exec(`DELETE FROM capability_gaps WHERE title=$1`, gapTitle)
		_, _ = m.pg.Exec(`DELETE FROM action_reports WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM agent_delegation_spans WHERE task_id=$1`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}

	// Create finding -> test SARIF 2.1.0 + Action Report generation
	rec, err := s.evidenceStore().Record(ctx, db.RecordFindingInput{
		TaskID:        tid,
		ExplorationID: task.ExpID,
		VulnClass:     "ssrf",
		Name:          "t-phase3 Cloud Metadata SSRF",
		Severity:      "high",
		Summary:       "SSRF to metadata endpoint",
		Evidence:      "GET http://169.254.169.254/latest/meta-data/",
		Worker:        "worker-test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	wSarif := req(http.MethodGet, "/api/findings/export/sarif?scope=selected&ids="+strconv.FormatInt(rec.FindingID, 10), "")
	if wSarif.Code != 200 || !strings.Contains(wSarif.Body.String(), `"version": "2.1.0"`) || !strings.Contains(wSarif.Body.String(), `"safeguard/ssrf"`) {
		t.Fatalf("SARIF export failed: %d %s", wSarif.Code, wSarif.Body.String())
	}

	wGen := req(http.MethodPost, "/api/findings/"+strconv.FormatInt(rec.FindingID, 10)+"/action-report", `{"audience":"blue_team"}`)
	if wGen.Code != 201 || !strings.Contains(wGen.Body.String(), `"audience":"blue_team"`) {
		t.Fatalf("POST action-report failed: %d %s", wGen.Code, wGen.Body.String())
	}
	var rep db.ActionReport
	_ = json.Unmarshal(wGen.Body.Bytes(), &rep)
	if rep.ID <= 0 || rep.CVSSScore < 8.0 {
		t.Fatalf("unexpected generated report: %+v", rep)
	}
	if wList := req(http.MethodGet, "/api/action-reports?finding_id="+strconv.FormatInt(rec.FindingID, 10), ""); wList.Code != 200 || !strings.Contains(wList.Body.String(), "Cloud Metadata SSRF") {
		t.Fatalf("GET /api/action-reports failed: %d %s", wList.Code, wList.Body.String())
	}

	// Evolution Radar + report_capability_gap tool dedup (2 reports -> occurrences=2)
	gapArgs, _ := json.Marshal(map[string]string{
		"category":                   "tool",
		"title":                      gapTitle,
		"detail":                     "Need MQTT anonymous topic subscriber",
		"suggested_tool_or_verifier": "mqtt_probe",
	})
	scopeCtx := intercept.WithTargetScope(ctx, intercept.TargetScope{TaskID: task.ID})
	if res, rerr := s.toolReportCapabilityGap().Call(scopeCtx, gapArgs, nil); rerr != nil || res.IsError {
		t.Fatalf("report_capability_gap #1 failed: err=%v out=%s", rerr, res.Flatten())
	}
	if res, rerr := s.toolReportCapabilityGap().Call(scopeCtx, gapArgs, nil); rerr != nil || res.IsError || !strings.Contains(res.Flatten(), `"occurrences":2`) {
		t.Fatalf("report_capability_gap #2 failed: err=%v out=%s", rerr, res.Flatten())
	}
	if wRadar := req(http.MethodGet, "/api/evolution/radar", ""); wRadar.Code != 200 || !strings.Contains(wRadar.Body.String(), gapTitle) {
		t.Fatalf("GET /api/evolution/radar failed: %d %s", wRadar.Code, wRadar.Body.String())
	}

	// list_agents + delegate span recording + GET /api/tasks/{id}/delegations
	if res, lerr := s.toolListAgents().Call(scopeCtx, json.RawMessage(`{}`), nil); lerr != nil || res.IsError || !strings.Contains(res.Flatten(), `"worker"`) {
		t.Fatalf("toolListAgents failed: err=%v out=%s", lerr, res.Flatten())
	}
	dlgArgs, _ := json.Marshal(map[string]any{"tasks": []map[string]string{{"agent_key": "worker", "objective": "Inspect API docs"}}})
	// Without LLM configured, delegate cleanly records failed span without panicking.
	_, _ = s.toolDelegate().Call(scopeCtx, dlgArgs, nil)
	if wDlg := req(http.MethodGet, "/api/tasks/"+task.ID+"/delegations", ""); wDlg.Code != 200 || !strings.Contains(wDlg.Body.String(), `"callee_agent":"worker"`) {
		t.Fatalf("GET /api/tasks/{id}/delegations failed: %d %s", wDlg.Code, wDlg.Body.String())
	}

	// Conversation rollback + retry precheck
	conv, err := m.pg.CreateConversation("worker", "t-phase3-conv", nil)
	if err != nil {
		t.Fatal(err)
	}
	convID = conv.ID
	id1, _ := m.pg.AppendConvActivity(conv.ID, db.Activity{Worker: "worker", Kind: "user", Summary: "turn1", Detail: "turn1"})
	_, _ = m.pg.AppendConvActivity(conv.ID, db.Activity{Worker: "worker", Kind: "text", Summary: "reply1", Detail: "reply1"})
	_, _ = m.pg.AppendConvActivity(conv.ID, db.Activity{Worker: "worker", Kind: "user", Summary: "turn2", Detail: "turn2"})
	_, _ = m.pg.AppendConvActivity(conv.ID, db.Activity{Worker: "worker", Kind: "text", Summary: "reply2", Detail: "reply2"})

	trPath := filepath.Join(m.dir, "transcripts", s.convBusyKey(conv.ID)+".jsonl")
	_ = os.MkdirAll(filepath.Dir(trPath), 0o700)
	_ = os.WriteFile(trPath, []byte("{\"role\":\"user\",\"content\":\"turn1\"}\n{\"role\":\"assistant\",\"content\":\"reply1\"}\n{\"role\":\"user\",\"content\":\"turn2\"}\n{\"role\":\"assistant\",\"content\":\"reply2\"}\n"), 0o600)

	wRb := req(http.MethodPost, "/api/conversations/"+strconv.FormatInt(conv.ID, 10)+"/rollback", `{"message_id":`+strconv.FormatInt(id1, 10)+`}`)
	if wRb.Code != 200 || !strings.Contains(wRb.Body.String(), `"deleted_activities":3`) || !strings.Contains(wRb.Body.String(), `"remaining_user_turns":1`) {
		t.Fatalf("POST rollback failed: %d %s", wRb.Code, wRb.Body.String())
	}
	tb, _ := os.ReadFile(trPath)
	if strings.Contains(string(tb), "turn2") || !strings.Contains(string(tb), "turn1") {
		t.Fatalf("transcript truncation mismatch: %s", string(tb))
	}
	// Retry without active LLM returns 503 BEFORE mutating history.
	if wRetry := req(http.MethodPost, "/api/conversations/"+strconv.FormatInt(conv.ID, 10)+"/retry", `{}`); wRetry.Code != 503 {
		t.Fatalf("expected 503 when retrying without active LLM, got %d %s", wRetry.Code, wRetry.Body.String())
	}

	// Living Action Briefing: generate v1 -> v2 revision bump, status patch, and /api/assets/categories
	wGen1 := req(http.MethodPost, "/api/action-reports/generate", `{"task_id":`+task.ID+`,"use_llm":false}`)
	if wGen1.Code != 201 {
		t.Fatalf("POST /api/action-reports/generate v1 failed: %d %s", wGen1.Code, wGen1.Body.String())
	}
	var b1 db.ActionReport
	_ = json.Unmarshal(wGen1.Body.Bytes(), &b1)
	if b1.ID <= 0 || b1.Revision != 1 || b1.Status != "unread" {
		t.Fatalf("unexpected v1 briefing: %+v", b1)
	}
	defer func(id int64) { _ = m.pg.DeleteActionReport(id) }(b1.ID)

	if _, err := m.pg.AddFinding(tid, 0, "test", "Another finding", "low", "second observation", "", "test", nil); err != nil {
		t.Fatal(err)
	}
	wGen2 := req(http.MethodPost, "/api/action-reports/generate", `{"task_id":`+task.ID+`,"use_llm":false}`)
	if wGen2.Code != 201 {
		t.Fatalf("POST /api/action-reports/generate v2 failed: %d %s", wGen2.Code, wGen2.Body.String())
	}
	var b2 db.ActionReport
	_ = json.Unmarshal(wGen2.Body.Bytes(), &b2)
	if b2.ID != b1.ID || b2.Revision != 2 || b2.FindingCount != b1.FindingCount+1 || len(b2.History) != 1 || b2.Status != "unread" {
		t.Fatalf("expected v1->v2 living briefing update on same id, got: %+v", b2)
	}

	wPatch := req(http.MethodPatch, "/api/action-reports/"+strconv.FormatInt(b2.ID, 10)+"/status", `{"status":"read"}`)
	if wPatch.Code != 200 || !strings.Contains(wPatch.Body.String(), `"status":"read"`) {
		t.Fatalf("PATCH status failed: %d %s", wPatch.Code, wPatch.Body.String())
	}
	repeat := req(http.MethodPost, "/api/action-reports/generate", `{"task_id":`+task.ID+`,"use_llm":false}`)
	var same db.ActionReport
	if repeat.Code != 201 || json.Unmarshal(repeat.Body.Bytes(), &same) != nil ||
		same.ID != b2.ID || same.Revision != b2.Revision || same.Status != "read" {
		t.Fatalf("unchanged briefing was rewritten: id=%d revision=%d status=%s", same.ID, same.Revision, same.Status)
	}

	wCats := req(http.MethodGet, "/api/assets/categories", "")
	if wCats.Code != 200 || !strings.Contains(wCats.Body.String(), `"admin_control"`) {
		t.Fatalf("GET /api/assets/categories failed: %d %s", wCats.Code, wCats.Body.String())
	}
}
