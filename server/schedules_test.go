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
)

func TestAssetsTriageDriftAndSchedulesEndpoints(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })

	var assetID, jobID, launchedTaskID int64
	t.Cleanup(func() {
		if launchedTaskID > 0 {
			_ = m.pg.DeleteTask(launchedTaskID)
		}
		if jobID > 0 {
			_, _ = m.pg.Exec(`DELETE FROM scheduled_jobs WHERE id=$1`, jobID)
		}
		if assetID > 0 {
			_, _ = m.pg.Exec(`DELETE FROM asset_drift_events WHERE asset_id=$1`, assetID)
			_, _ = m.pg.Exec(`DELETE FROM assets WHERE id=$1`, assetID)
		}
	})

	if err := m.pg.QueryRow(`
		INSERT INTO assets(type, url, domain, port, page_title, status_code)
		VALUES ('service', 'https://grafana-test.example:3000', 'grafana-test.example', 3000, 'Grafana Console', 200)
		RETURNING id`,
	).Scan(&assetID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := func(method, path, body string, reviewed ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		for _, revision := range reviewed {
			r.Header.Add("If-Match", revision)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}

	if w := req(http.MethodPost, "/api/assets/triage", `{}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"triaged":`) {
		t.Fatalf("POST /api/assets/triage failed: %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodPut, "/api/assets/"+strconv.FormatInt(assetID, 10)+"/triage", `{"triage_category":"admin_control","triage_score":91,"triage_reason":"verified console"}`); w.Code != 200 {
		t.Fatalf("PUT /api/assets/{id}/triage failed: %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodGet, "/api/assets/drift?unacknowledged_only=true", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "new_asset") {
		t.Fatalf("GET /api/assets/drift failed: %d %s", w.Code, w.Body.String())
	}

	for _, body := range []string{
		`{"name":"reject","goal_template":"review","interval_minutes":60,"agent_key":"ignored"}`,
		`{"name":"reject","goal_template":"review","interval_minutes":60,"verify_funnel":false}`,
		`{"name":"reject","goal_template":"review","cron_expr":"0 9 * * 1"}`,
		`{"name":"reject","goal_template":"review","interval_minutes":15,"timezone":"UTC"}`,
		`{"name":"reject","goal_template":"review","interval_minutes":1440,"cron_expr":"0 */6 * * *"}`,
		`{"name":"reject","goal_template":"review","interval_minutes":0}`,
	} {
		if bad := req(http.MethodPost, "/api/schedules", body); bad.Code != 400 {
			t.Fatalf("invalid interval HTTP %d: %s", bad.Code, bad.Body.String())
		}
	}
	// Create schedule -> run now -> list runs
	w := req(http.MethodPost, "/api/schedules", `{"name":"server-test-sweep","interval_minutes":60,"goal_template":"Audit all services"}`)
	if w.Code != 201 {
		t.Fatalf("POST /api/schedules failed: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		ID        int64  `json:"id"`
		UpdatedAt string `json:"updated_at"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	jobID = created.ID
	if jobID <= 0 {
		t.Fatalf("expected positive schedule id, got %s", w.Body.String())
	}

	path := "/api/schedules/" + strconv.FormatInt(jobID, 10)
	revision := strconv.Quote(created.UpdatedAt)
	first := revision
	for _, op := range []struct{ method, route string }{{http.MethodPut, path}, {http.MethodDelete, path}, {http.MethodPost, path + "/run"}} {
		if w := req(op.method, op.route, `{}`); w.Code != http.StatusPreconditionRequired {
			t.Fatalf("missing schedule precondition %s: %d", op.method, w.Code)
		}
	}
	for _, tags := range [][]string{{revision, revision}, {"W/" + revision}, {revision + " "}, {revision + "," + revision}, {strings.Trim(revision, "\\\"")}} {
		if w := req(http.MethodDelete, path, "", tags...); w.Code != http.StatusPreconditionFailed {
			t.Fatalf("ambiguous review headers %q: %d", tags, w.Code)
		}
	}
	for _, edit := range []struct{ body, expected string }{
		{`{"cron_expr":"0 */6 * * *"}`, `"interval_minutes":360`},
		{`{"interval_minutes":17}`, `"interval_minutes":17`},
	} {
		resp := req(http.MethodPut, path, edit.body, revision)
		if resp.Code != 200 || !strings.Contains(resp.Body.String(), edit.expected) {
			t.Fatalf("schedule edit %d: %s", resp.Code, resp.Body.String())
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		revision = strconv.Quote(created.UpdatedAt)
	}
	for _, old := range []string{first, "*", "invalid"} {
		for _, op := range []struct{ method, route string }{{http.MethodPut, path}, {http.MethodDelete, path}, {http.MethodPost, path + "/run"}} {
			if w := req(op.method, op.route, `{}`, old); w.Code != http.StatusPreconditionFailed {
				t.Fatalf("unsafe %s accepted for stale job: %d", op.method, w.Code)
			}
		}
	}
	if got := req(http.MethodDelete, path, "", revision, revision); got.Code != http.StatusPreconditionFailed {
		t.Fatalf("ambiguous schedule precondition: %d", got.Code)
	}
	wRun := req(http.MethodPost, path+"/run", `{}`, revision)
	if wRun.Code != 202 {
		t.Fatalf("POST /api/schedules/{id}/run failed: %d %s", wRun.Code, wRun.Body.String())
	}
	var runResp struct {
		TaskID *int64 `json:"task_id"`
		Status string `json:"status"`
	}
	_ = json.Unmarshal(wRun.Body.Bytes(), &runResp)
	if runResp.TaskID != nil {
		launchedTaskID = *runResp.TaskID
	}
	if runResp.TaskID == nil || *runResp.TaskID <= 0 || runResp.Status != "launched" {
		t.Fatalf("unexpected run response: %+v (%s)", runResp, wRun.Body.String())
	}
	loaded, err := m.pg.GetScheduledJob(jobID)
	if err != nil || loaded == nil {
		t.Fatalf("reload job %v", err)
	}
	rev, err := json.Marshal(loaded.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if w := req(http.MethodDelete, path, "", string(rev)); w.Code != http.StatusConflict {
		t.Fatalf("delete with unconfirmed receipt: %d", w.Code)
	}
	if wRuns := req(http.MethodGet, "/api/schedules/"+strconv.FormatInt(jobID, 10)+"/runs", ""); wRuns.Code != 200 || !strings.Contains(wRuns.Body.String(), `"comparison_status":"pending"`) || strings.Contains(wRuns.Body.String(), `"finished_at"`) || strings.Contains(wRuns.Body.String(), `"finding_diff"`) {
		t.Fatalf("GET /api/schedules/{id}/runs failed: %d %s", wRuns.Code, wRuns.Body.String())
	}
}

func TestUnboundScheduleSeedsCompanyScope(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })

	var companyID, jobID, taskID int64
	name := "sweep-scope-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := m.pg.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, name).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if taskID > 0 {
			_ = m.pg.DeleteTask(taskID)
		}
		if jobID > 0 {
			_, _ = m.pg.Exec(`DELETE FROM scheduled_jobs WHERE id=$1`, jobID)
		}
		_, _ = m.pg.Exec(`DELETE FROM companies WHERE id=$1`, companyID)
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := func(method, path, body string, reviewed ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		for _, revision := range reviewed {
			r.Header.Add("If-Match", revision)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := req(http.MethodPost, "/api/schedules", `{"name":"unbound-sweep","interval_minutes":60,"goal_template":"Audit all services"}`)
	if w.Code != 201 {
		t.Fatalf("create schedule: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		ID        int64  `json:"id"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	jobID = created.ID
	revision, err := json.Marshal(created.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	wRun := req(http.MethodPost, "/api/schedules/"+strconv.FormatInt(jobID, 10)+"/run", `{}`, string(revision))
	if wRun.Code != 202 {
		t.Fatalf("run schedule: %d %s", wRun.Code, wRun.Body.String())
	}
	var runResp struct {
		TaskID *int64 `json:"task_id"`
	}
	if err := json.Unmarshal(wRun.Body.Bytes(), &runResp); err != nil || runResp.TaskID == nil {
		t.Fatalf("run response: %v %s", err, wRun.Body.String())
	}
	taskID = *runResp.TaskID
	var seeded, approved int
	if err := m.pg.QueryRow(`SELECT count(*), count(*) FILTER (WHERE approved_by_operator) FROM task_scope WHERE task_id=$1 AND kind='company'`, taskID).Scan(&seeded, &approved); err != nil {
		t.Fatal(err)
	}
	if seeded == 0 {
		t.Fatal("unbound sweep did not seed any company scope")
	}
	if approved != 0 {
		t.Fatal("seeded sweep scope must be coverage-only, not operator-approved")
	}
}
