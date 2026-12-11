package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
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
	req := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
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

	// Create schedule -> run now -> list runs
	w := req(http.MethodPost, "/api/schedules", `{"name":"server-test-sweep","interval_minutes":60,"goal_template":"Audit all services"}`)
	if w.Code != 201 {
		t.Fatalf("POST /api/schedules failed: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	jobID = created.ID
	if jobID <= 0 {
		t.Fatalf("expected positive schedule id, got %s", w.Body.String())
	}

	wRun := req(http.MethodPost, "/api/schedules/"+strconv.FormatInt(jobID, 10)+"/run", `{}`)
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
	if wRuns := req(http.MethodGet, "/api/schedules/"+strconv.FormatInt(jobID, 10)+"/runs", ""); wRuns.Code != 200 || !strings.Contains(wRuns.Body.String(), "launched") {
		t.Fatalf("GET /api/schedules/{id}/runs failed: %d %s", wRuns.Code, wRuns.Body.String())
	}
}
