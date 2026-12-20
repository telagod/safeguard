package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

// The connector never opens a network connection. It captures the projected
// query's ID array and returns its rows in an order unrelated to Manager.List.
type taskPreviewPG struct {
	calls [][]int64
	rows  [][]driver.Value
	err   error
}

func (p *taskPreviewPG) Driver() driver.Driver                        { return p }
func (p *taskPreviewPG) Open(string) (driver.Conn, error)             { return p, nil }
func (p *taskPreviewPG) Connect(context.Context) (driver.Conn, error) { return p, nil }
func (*taskPreviewPG) Close() error                                   { return nil }
func (*taskPreviewPG) Begin() (driver.Tx, error)                      { return nil, errors.New("unexpected transaction") }
func (*taskPreviewPG) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (*taskPreviewPG) CheckNamedValue(*driver.NamedValue) error { return nil }

func (p *taskPreviewPG) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if len(args) != 1 || !strings.Contains(query, "ANY($1::bigint[])") ||
		!strings.Contains(query, "deleted_at IS NULL") || strings.Contains(query, "input_tokens") ||
		strings.Contains(query, "FROM findings") {
		return nil, errors.New("unexpected preview query")
	}
	ids, ok := args[0].Value.([]int64)
	if !ok {
		return nil, errors.New("expected task IDs")
	}
	p.calls = append(p.calls, slices.Clone(ids))
	if p.err != nil {
		return nil, p.err
	}
	rows := taskPreviewRows(p.rows)
	return &rows, nil
}

type taskPreviewRows [][]driver.Value

func (*taskPreviewRows) Columns() []string {
	return []string{"id", "last_activity", "total", "met", "running", "initialization_pending", "state", "reason"}
}

func (*taskPreviewRows) Close() error { return nil }

func (r *taskPreviewRows) Next(dest []driver.Value) error {
	if len(*r) == 0 {
		return io.EOF
	}
	copy(dest, (*r)[0])
	*r = (*r)[1:]
	return nil
}

func newTaskPreviewServer(t *testing.T, pg *taskPreviewPG, tasks ...*Task) *Server {
	t.Helper()
	raw := sql.OpenDB(pg)
	t.Cleanup(func() { _ = raw.Close() })
	m := &Manager{pg: &db.DB{DB: raw}, tasks: make(map[string]*Task)}
	for _, task := range tasks {
		task.Store = m.pg.Exploration(task.ExpID)
		m.tasks[task.ID] = task
	}
	return &Server{m: m, engine: &Engine{}}
}

func taskPreviewRequest(s *Server, query string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.listTasks(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?"+query, nil))
	return rec
}

func TestTaskPreviewCompanyScopeOrderAndFields(t *testing.T) {
	pg := &taskPreviewPG{rows: [][]driver.Value{
		{int64(7), int64(22), int64(1), int64(1), int64(0), false, "", ""},
		{int64(18), int64(25), int64(0), int64(0), int64(0), false, "", ""},
		{int64(2), int64(10), int64(4), int64(3), int64(2), true, "needs_attention", deadlineReview},
	}}
	long := strings.Repeat("界", taskPreviewDescriptionLimit)
	s := newTaskPreviewServer(t, pg,
		&Task{ID: "2", ExpID: 102, CompanyIDs: []int64{5, 9}, PinnedAt: 50, Paused: true, Name: "First",
			Description: long + "hidden suffix", Goal: "hidden goal", CreatedAt: 12, SourceTaskIDs: []int64{3}},
		&Task{ID: "7", ExpID: 107, CompanyIDs: []int64{9}, Queued: true},
		&Task{ID: "18", ExpID: 118, CompanyIDs: []int64{9}},
		&Task{ID: "99", ExpID: 199, CompanyIDs: []int64{5}, PinnedAt: 80},
	)
	s.engine.lastAct.Store("2", int64(30))
	s.engine.lastAct.Store("7", int64(12))
	s.engine.SetAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		t.Fatal("inactive tasks must not look up provider bindings")
		return nil, nil
	})
	rec := taskPreviewRequest(s, "company=9&view=summary")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if len(pg.calls) != 1 || !slices.Equal(pg.calls[0], []int64{2, 18, 7}) {
		t.Fatalf("expected a single scoped query, got %v", pg.calls)
	}
	var result map[string][]map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || len(result) != 1 || len(result["tasks"]) != 3 {
		t.Fatalf("invalid projection: %v %s", err, rec.Body.String())
	}
	keys := strings.Fields("id name description status created_at created_unix last_activity_unix queued goals_total goals_met in_flight initialization_requires_review settlement_requires_review")
	for _, item := range result["tasks"] {
		if len(item) != len(keys) {
			t.Fatalf("unexpected fields: %v", item)
		}
		for _, key := range keys {
			if _, ok := item[key]; !ok {
				t.Fatalf("missing field %s", key)
			}
		}
	}
	var body struct{ Tasks []taskPreviewDTO }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	first, next, last := body.Tasks[0], body.Tasks[1], body.Tasks[2]
	if first.ID != "2" || next.ID != "18" || last.ID != "7" || first.Status != "paused" ||
		next.Status != "created" || last.Status != "queued" || !last.Queued {
		t.Fatalf("order or status mismatch: %+v", body.Tasks)
	}
	if first.Name != "First" || first.Description != long || !utf8.ValidString(first.Description) ||
		first.CreatedUnix != 12 || first.CreatedAt != rfc3339(time.Unix(12, 0)) ||
		first.LastActivity != 30 || last.LastActivity != 22 || first.GoalsTotal != 4 || first.GoalsMet != 3 ||
		first.InFlight != 2 || !first.InitializationRequiresReview || !first.SettlementRequiresReview {
		t.Fatalf("incorrect projection: %+v", body.Tasks)
	}
}

func TestTaskPreviewReviewAndLiveState(t *testing.T) {
	pg := &taskPreviewPG{rows: [][]driver.Value{
		{int64(4), int64(0), int64(1), int64(0), int64(0), false, "needs_attention", "ordinary planner error"},
		{int64(3), int64(0), int64(0), int64(0), int64(0), true, "", ""},
		{int64(2), int64(0), int64(1), int64(0), int64(1), true, "needs_attention", budgetReview},
		{int64(1), int64(0), int64(0), int64(0), int64(0), false, "", ""},
	}}
	s := newTaskPreviewServer(t, pg,
		&Task{ID: "4", QueueMode: "bootstrap", Paused: true}, &Task{ID: "3", Paused: true},
		&Task{ID: "2"}, &Task{ID: "1", Status: "done"})
	s.engine.started.Store("2", true)
	s.engine.SetAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return &agent.Planner{}, &agent.Worker{} })
	s.engine.settling.Store("1", &settleMarker{review: budgetReview})
	rec := taskPreviewRequest(s, "view=summary")
	var body struct{ Tasks []taskPreviewDTO }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Tasks) != 4 || len(pg.calls) != 1 {
		t.Fatalf("invalid response: %v %s", err, rec.Body.String())
	}
	if !body.Tasks[0].InitializationRequiresReview || body.Tasks[0].SettlementRequiresReview ||
		body.Tasks[1].InitializationRequiresReview || body.Tasks[2].Status != "running" ||
		body.Tasks[2].InitializationRequiresReview || body.Tasks[2].SettlementRequiresReview ||
		body.Tasks[3].Status != "done" || !body.Tasks[3].SettlementRequiresReview {
		t.Fatalf("review flags or live status mismatch: %+v", body.Tasks)
	}
}

func TestTaskPreviewInvalidScopeAndUnavailable(t *testing.T) {
	pg := &taskPreviewPG{err: errors.New("internal query error")}
	s := newTaskPreviewServer(t, pg, &Task{ID: "9", CompanyIDs: []int64{2}})
	for _, query := range []string{
		"view=summary&limit=5", "view=summary&view=summary", "view=all&view=summary",
		"view=summary&company=", "view=summary&company=0", "view=summary&company=-1",
		"view=summary&company=bad", "view=summary&company=9223372036854775808",
		"view=summary&company=2&company=3", "view=summary&company=%XX",
	} {
		if rec := taskPreviewRequest(s, query); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d", query, rec.Code)
		}
	}
	empty := taskPreviewRequest(s, "view=summary&company=3")
	if empty.Code != http.StatusOK || strings.TrimSpace(empty.Body.String()) != `{"tasks":[]}` || len(pg.calls) != 0 {
		t.Fatalf("empty scope should skip the query: %s, calls %v", empty.Body.String(), pg.calls)
	}
	failed := taskPreviewRequest(s, "view=summary")
	if failed.Code != http.StatusServiceUnavailable || strings.Contains(failed.Body.String(), pg.err.Error()) {
		t.Fatalf("unexpected error response %d %s", failed.Code, failed.Body.String())
	}
}

func TestTaskPreviewRechecksStartedAfterReadiness(t *testing.T) {
	s := &Server{engine: &Engine{}}
	task := &Task{ID: "5"}
	s.engine.started.Store(task.ID, true)
	s.engine.SetAgentResolver(func(current *Task) (*agent.Planner, *agent.Worker) {
		s.engine.started.Delete(current.ID)
		return &agent.Planner{}, &agent.Worker{}
	})
	if status := s.resolvedTaskStatus(task); status != "created" {
		t.Fatalf("task stopped during readiness check, got %q", status)
	}
}
