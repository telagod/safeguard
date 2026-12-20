package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
)

func TestInterceptPendingOverviewHTTP(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	before, _, err := d.PendingInterceptOverview(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{m: &Manager{pg: d, interceptor: intercept.New(d)}, jwtKey: []byte("overview-test")}
	h := s.Handler()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	get := func(query string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/intercept/pending-summary"+query, nil)
		if auth {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, query := range []string{"", "?preview=1"} {
		if get(query, false).Code != http.StatusUnauthorized {
			t.Fatal("queue overview requires authentication")
		}
	}
	if get("?preview=1&preview=1", true).Code != http.StatusBadRequest {
		t.Fatal("unexpected preview arguments were accepted")
	}
	enabled, expiry := true, time.Now().UTC().Add(time.Hour)
	audit := &db.InterceptAudit{TimeoutEnabled: &enabled, ExpiresAt: &expiry, TimeoutAction: "deny", UserMessage: "private-context"}
	input, _ := json.Marshal(map[string]string{"text": strings.Repeat("private-body", 4096)})
	var ids []int64
	for _, status := range []string{"pending", "allowed", "pending", "pending", "pending"} {
		id, err := d.CreateDecidedIntercept(0, 0, "overview-http", "agent", "fixture", input, status, "private-reason", audit)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		t.Cleanup(func() { _, _ = d.Exec("DELETE FROM intercept_pending WHERE id=$1", id) })
	}
	onlyCount := get("", true)
	var counts map[string]int64
	if onlyCount.Code != 200 || json.Unmarshal(onlyCount.Body.Bytes(), &counts) != nil || len(counts) != 1 || counts["total"] != before+4 {
		t.Fatal("the navigation endpoint must return only the pending count")
	}
	preview := get("?preview=1", true)
	var data struct {
		Total   int64                 `json:"total"`
		Pending []db.InterceptPreview `json:"pending"`
	}
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &data) != nil || data.Total != before+4 || len(data.Pending) != 3 {
		t.Fatal("preview must include exactly three pending rows and the full count")
	}
	for i, row := range data.Pending {
		if row.Status != "pending" || row.ID != ids[len(ids)-1-i] || (i > 0 && row.CreatedAt.After(data.Pending[i-1].CreatedAt)) {
			t.Fatal("unexpected preview status or order")
		}
		if row.TimeoutEnabled == nil || !*row.TimeoutEnabled || row.TimeoutAction != "deny" || row.ExpiresAt != expiry.Format(time.RFC3339Nano) {
			t.Fatal("approval deadline missing")
		}
	}
	if preview.Body.Len() > 1600 {
		t.Fatal("approval preview exceeds its size budget")
	}
	for _, key := range []string{"private-", "tool_input", "reason", "targets", "review_revision", "audit"} {
		if strings.Contains(preview.Body.String(), key) {
			t.Fatalf("approval preview included %q", key)
		}
	}
	if preview.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("approval previews must not be cached")
	}
}

func TestInterceptTaskPendingSummaryHTTP(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	task := "pending-summary-http"
	t.Cleanup(func() { _, _ = d.Exec("DELETE FROM intercept_pending WHERE task_id IN ($1,$2)", task, task+"-other") })
	s := &Server{m: &Manager{pg: d, interceptor: intercept.New(d)}, jwtKey: []byte("summary-test-signing-key")}
	h := s.Handler()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct{ task, status string }{{task, "pending"}, {task, "allowed"}, {task + "-other", "pending"}} {
		if _, err := d.CreateDecidedIntercept(0, 0, fixture.task, "mainagent", "Bash", []byte(`{"command":"private fixture"}`), fixture.status, "private reason"); err != nil {
			t.Fatal(err)
		}
	}
	do := func(task string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/intercept/task/"+task+"/pending-summary", nil)
		if auth {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := do(task, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unprotected summary: %d", rec.Code)
	}
	getQueue := func(filter string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/intercept/pending?"+filter, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for _, filter := range []string{"task_id=", "task_id=%20", "task_id=%00", "task_id=a&task_id=b", "task_id=%xx"} {
		if getQueue(filter).Code != http.StatusBadRequest {
			t.Fatalf("accepted malformed task scope %q", filter)
		}
	}
	for _, tc := range []struct {
		task  string
		total int64
	}{{task, 1}, {task + "-empty", 0}} {
		rec := do(tc.task, true)
		var summary db.InterceptPendingSummary
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &summary) != nil || summary.Total != tc.total || summary.Agents == nil {
			t.Fatalf("summary: %d %s", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() > 150 {
			t.Fatalf("summary unexpectedly includes request data: %d bytes", rec.Body.Len())
		}
		queue := getQueue("task_id=" + tc.task)
		var entries struct {
			Pending []db.InterceptPending `json:"pending"`
		}
		if queue.Code != http.StatusOK || json.Unmarshal(queue.Body.Bytes(), &entries) != nil || entries.Pending == nil || int64(len(entries.Pending)) != tc.total {
			t.Fatal("unexpected task review queue")
		}
		for _, row := range entries.Pending {
			if row.TaskID == nil || *row.TaskID != tc.task || row.Status != "pending" || !strings.Contains(string(row.ToolInput), "private fixture") {
				t.Fatal("task review queue lost the task filter or the request body")
			}
		}
	}
	// The existing history API still includes settled rows; it is not repurposed.
	req := httptest.NewRequest(http.MethodGet, "/api/intercept/task/"+task, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var history struct {
		Total int `json:"total"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &history) != nil || history.Total != 2 {
		t.Fatalf("history contract changed: %d %s", rec.Code, rec.Body.String())
	}
}
