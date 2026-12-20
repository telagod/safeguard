package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"

	"github.com/telagod/safeguard/db"
)

func TestRSILessonsMode(t *testing.T) {
	cases := map[string]string{"": "off", "off": "off", "shadow": "shadow", "INJECT": "inject", "nonsense": "off"}
	for raw, want := range cases {
		t.Setenv("SAFEGUARD_RSI_LESSONS", raw)
		if got := rsiLessonsMode(); got != want {
			t.Fatalf("SAFEGUARD_RSI_LESSONS=%q -> %q, want %q", raw, got, want)
		}
	}
}

func TestTaskLessonsExtractionAndIdempotency(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	if _, err := m.pg.Exec(`DELETE FROM rsi_lessons`); err != nil {
		t.Fatal(err)
	}
	task, err := m.CreateTask("lessons", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	defer func() {
		_, _ = m.pg.DeleteFindingsByTask(taskID)
		_ = m.pg.DeleteTask(taskID)
	}()
	defer func() { _, _ = m.pg.Exec(`DELETE FROM rsi_lessons`) }()

	if _, err := m.pg.Exec(`
INSERT INTO findings(task_id,vulnclass,name,summary,severity,status) VALUES
 ($1,'xss','Reflected XSS','reflected in search','high','confirmed'),
 ($1,'ssrf','Webhook SSRF','webhook fetch','high','false_positive'),
 ($1,'idor','Invoice IDOR','invoice read','medium','confirmed')`, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.Exec(`
INSERT INTO finding_retests(finding_id,status,verdict,snapshot)
SELECT id,'completed','fixed','{}'::jsonb FROM findings WHERE task_id=$1 AND name='Invoice IDOR'`, taskID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	getLessons := func() (map[string]any, map[int64]int) {
		code, out := call(http.MethodGet, "/api/tasks/"+task.ID+"/lessons")
		if code != http.StatusOK {
			t.Fatalf("lessons status=%d body=%v", code, out)
		}
		support := map[int64]int{}
		list, _ := out["lessons"].([]any)
		for _, raw := range list {
			item, _ := raw.(map[string]any)
			id := int64(item["id"].(float64))
			support[id] = int(item["support"].(float64))
		}
		return out, support
	}

	code, out := call(http.MethodPost, "/api/tasks/"+task.ID+"/lessons/extract")
	if code != http.StatusOK {
		t.Fatalf("extract status=%d body=%v", code, out)
	}
	if n, _ := out["extracted"].(float64); int(n) != 4 {
		t.Fatalf("extracted=%v want 4 (positive, negative, positive, caution)", out["extracted"])
	}
	preview, supportBefore := getLessons()
	if preview["count"].(float64) != 4 {
		t.Fatalf("count=%v want 4", preview["count"])
	}
	block, _ := preview["block"].(string)
	if block == "" || !strings.Contains(block, "not instructions") {
		t.Fatalf("rendered block missing or unlabeled: %q", block)
	}
	for _, kind := range []string{"positive", "negative", "caution"} {
		if !strings.Contains(block, "["+kind+",") {
			t.Fatalf("block missing %s lesson:\n%s", kind, block)
		}
	}

	// Re-extraction must not inflate support: evidence is keyed per source.
	if code, out := call(http.MethodPost, "/api/tasks/"+task.ID+"/lessons/extract"); code != http.StatusOK {
		t.Fatalf("second extract status=%d body=%v", code, out)
	}
	_, supportAfter := getLessons()
	for id, before := range supportBefore {
		if supportAfter[id] != before {
			t.Fatalf("lesson %d support changed on re-extraction: %d -> %d", id, before, supportAfter[id])
		}
	}

	if code, _ := call(http.MethodGet, "/api/tasks/999999999/lessons"); code != http.StatusNotFound {
		t.Fatalf("unknown task status=%d", code)
	}
	if code, _ := call(http.MethodPost, "/api/tasks/nope/lessons/extract"); code != http.StatusBadRequest {
		t.Fatalf("bad id status=%d", code)
	}
}

func TestTerminalStatusExtractsLessons(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	if _, err := m.pg.Exec(`DELETE FROM rsi_lessons`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.pg.Exec(`DELETE FROM rsi_lessons`) }()
	task, err := m.CreateTask("auto lessons", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	defer func() {
		_, _ = m.pg.DeleteFindingsByTask(taskID)
		_ = m.pg.DeleteTask(taskID)
	}()
	if _, err := m.pg.Exec(`
INSERT INTO findings(task_id,vulnclass,name,summary,severity,status)
VALUES ($1,'xss','Reflected XSS','reflected in search','high','confirmed')`, taskID); err != nil {
		t.Fatal(err)
	}
	if err := m.SetTaskStatus(task.ID, "done"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/tasks/"+task.ID+"/lessons", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("lessons status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Count int    `json:"count"`
		Block string `json:"block"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Count != 1 || !strings.Contains(out.Block, "[positive,") {
		t.Fatalf("terminal status did not extract: count=%d block=%q", out.Count, out.Block)
	}
}

func TestCachedLessonReaderFollowsScopeAndSupport(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	key := "synthetic-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	company, _, err := m.pg.Companies().UpsertCompany(key, "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.pg.Exec("DELETE FROM companies WHERE id=$1", company)
	task, err := m.pg.CreateTaskWithOptions("synthetic", "test", db.TaskCreateOptions{Name: key, CompanyIDs: []int64{company}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.pg.DeleteTask(task.ID)
	var lesson int64
	var supportIDs []int64
	for _, detail := range []string{"support-one", "support-two"} {
		var id int64
		if err := m.pg.QueryRow(`INSERT INTO findings(task_id,vulnclass,summary,severity,status)
 VALUES($1,'cue','sample-action',$2,'confirmed') RETURNING id`, task.ID, detail).Scan(&id); err != nil {
			t.Fatal(err)
		}
		supportIDs = append(supportIDs, id)
		defer m.pg.Exec("DELETE FROM findings WHERE id=$1", id)
	}
	if _, err := m.pg.ExtractLessonsForTask(t.Context(), task.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.pg.QueryRow(`SELECT lesson_id FROM rsi_lesson_evidence WHERE source_kind='finding' AND source_id=$1`, supportIDs[0]).Scan(&lesson); err != nil {
		t.Fatal(err)
	}
	defer m.pg.Exec("DELETE FROM rsi_lessons WHERE id=$1", lesson)
	s := &Server{m: m}
	h := taskLLMStreamHooks{readLessons: s.taskLessonReader(strconv.FormatInt(task.ID, 10))}
	req := llm.CompletionRequest{System: make([]string, 1, 2)}
	req.System[0] = "base"
	check := func(one, two bool) {
		t.Helper()
		outgoing, err := h.currentRequest(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		system := strings.Join(outgoing.System, " ")
		if strings.Contains(system, "support-one") != one || strings.Contains(system, "support-two") != two || strings.Contains(system, "sample-action") != (one || two) {
			t.Fatal("unexpected lesson content on cached request")
		}
		if req.System[:2][1] != "" {
			t.Fatal("modified cached system segments")
		}
	}
	t.Setenv("SAFEGUARD_RSI_LESSONS", "shadow")
	check(false, false)
	t.Setenv("SAFEGUARD_RSI_LESSONS", "inject")
	check(true, true)
	if _, err := m.pg.Exec("UPDATE rsi_lesson_evidence SET withdrawn_at=now() WHERE lesson_id=$1 AND source_id=$2", lesson, supportIDs[0]); err != nil {
		t.Fatal(err)
	}
	check(false, true)
	setScope := func(approved bool) {
		t.Helper()
		if _, err := m.pg.Exec("UPDATE task_scope SET approved_by_operator=$1 WHERE task_id=$2 AND company_id=$3", approved, task.ID, company); err != nil {
			t.Fatal(err)
		}
	}
	setScope(false)
	check(false, false)
	setScope(true)
	check(false, true)
	if _, err := m.pg.Exec("UPDATE rsi_lesson_evidence SET withdrawn_at=now() WHERE lesson_id=$1 AND source_id=$2", lesson, supportIDs[1]); err != nil {
		t.Fatal(err)
	}
	check(false, false)
	if _, err := m.pg.ExtractLessonsForTask(t.Context(), task.ID); err != nil {
		t.Fatal(err)
	}
	check(false, false)
	list, err := m.pg.TaskLessons(t.Context(), task.ID, 50)
	if err != nil || len(list) != 0 {
		t.Fatalf("preview still contains withdrawn lesson: count=%d err=%v", len(list), err)
	}
	var modes int
	if err := m.pg.QueryRow("SELECT count(DISTINCT mode) FROM rsi_lesson_usage WHERE task_id=$1 AND lesson_id=$2", task.ID, lesson).Scan(&modes); err != nil || modes != 2 {
		t.Fatalf("modes=%d err=%v", modes, err)
	}
}
