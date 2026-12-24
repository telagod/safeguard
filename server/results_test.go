package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/telagod/safeguard/db"
)

func newResultsServer(t *testing.T) (*Server, *db.DB) {
	t.Helper()
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = pg.Close() })
	s := &Server{ctx: context.Background(), m: &Manager{pg: pg, dir: t.TempDir(), tasks: map[string]*Task{}}}
	return s, pg
}

func resultsRequest(handler http.HandlerFunc, method, target, body string, id int64) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	if id > 0 {
		r.SetPathValue("id", strconv.FormatInt(id, 10))
	}
	rec := httptest.NewRecorder()
	handler(rec, r)
	return rec
}

func TestResultsEndpointsListFilterAndPatch(t *testing.T) {
	s, pg := newResultsServer(t)
	tk, err := pg.CreateTaskWithOptions("results server test", "verify results api", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.DeleteFindingsByTask(tk.ID)
		_ = pg.DeleteTask(tk.ID)
	})

	add := func(vc, name, status, report string) int64 {
		t.Helper()
		fid, err := pg.AddFinding(tk.ID, 0, vc, name, "high", "summary "+name, "evidence "+name, "w", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pg.Exec(`UPDATE findings SET status=$2, report_state=$3 WHERE id=$1`, fid, status, report); err != nil {
			t.Fatal(err)
		}
		return fid
	}
	openID := add("sqli", "server open sqli", db.FindingPending, db.FindingReportNone)
	confirmedID := add("credential_exposure", "server confirmed key", db.FindingConfirmed, db.FindingReportNone)
	reportedID := add("info_disclosure", "server reported leak", db.FindingConfirmed, db.FindingReportSubmitted)
	closedID := add("xss", "server fixed xss", db.FindingFixed, db.FindingReportNone)

	// Default list: closed rows hidden; envelope has summary + results array.
	rec := resultsRequest(s.listResultsHandler, http.MethodGet, "/api/results?task_id="+strconv.FormatInt(tk.ID, 10), "", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp db.ResultsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	if resp.Summary.Total != 4 || resp.Summary.Open != 1 || resp.Summary.Confirmed != 1 || resp.Summary.Reported != 1 || resp.Summary.Closed != 1 {
		t.Fatalf("summary=%+v", resp.Summary)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("default results=%d, want 3", len(resp.Results))
	}
	// Contract field names and empty array for tags.
	raw := rec.Body.String()
	for _, field := range []string{`"id"`, `"finding_id"`, `"task_id"`, `"kind"`, `"title"`, `"target"`, `"provider"`, `"severity"`, `"evidence_state"`, `"disposition"`, `"note"`, `"tags"`, `"has_report"`, `"report_updated"`, `"updated_at"`} {
		if !strings.Contains(raw, field) {
			t.Fatalf("response missing %s: %s", field, raw)
		}
	}
	for _, row := range resp.Results {
		if row.Tags == nil {
			t.Fatalf("row %d tags is nil, want []", row.ID)
		}
	}

	// include_closed=true returns all 4.
	rec = resultsRequest(s.listResultsHandler, http.MethodGet, "/api/results?task_id="+strconv.FormatInt(tk.ID, 10)+"&include_closed=true", "", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("include_closed status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 4 {
		t.Fatalf("include_closed results=%d, want 4", len(resp.Results))
	}

	// Filters: kind, state, q.
	rec = resultsRequest(s.listResultsHandler, http.MethodGet, "/api/results?task_id="+strconv.FormatInt(tk.ID, 10)+"&kind=vulnerability&include_closed=true", "", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("kind filter status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("kind=vulnerability results=%d, want 2", len(resp.Results))
	}
	rec = resultsRequest(s.listResultsHandler, http.MethodGet, "/api/results?task_id="+strconv.FormatInt(tk.ID, 10)+"&state=closed", "", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("state=closed status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 1 || resp.Results[0].Disposition != db.ResultDispositionFixed {
		t.Fatalf("state=closed results=%+v", resp.Results)
	}
	rec = resultsRequest(s.listResultsHandler, http.MethodGet, "/api/results?task_id="+strconv.FormatInt(tk.ID, 10)+"&q=confirmed+key", "", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("q status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 1 || resp.Results[0].ID != confirmedID {
		t.Fatalf("q results=%+v", resp.Results)
	}

	// Invalid filters are 400s.
	for _, qs := range []string{"kind=bogus", "state=bogus", "task_id=abc"} {
		rec = resultsRequest(s.listResultsHandler, http.MethodGet, "/api/results?"+qs, "", 0)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400: %s", qs, rec.Code, rec.Body.String())
		}
	}

	// PATCH: disposition reported keeps status and sets report_state; note/tags stored.
	rec = resultsRequest(s.patchResultHandler, http.MethodPatch, "/api/results/"+strconv.FormatInt(openID, 10),
		`{"disposition":"reported","note":"sent to triage","tags":["sqli","high"]}`, openID)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	var row db.ResultRow
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.ID != openID || row.Disposition != db.ResultDispositionReported || row.Note != "sent to triage" || len(row.Tags) != 2 {
		t.Fatalf("patched row=%+v", row)
	}
	var status, reportState, markedBy string
	if err := pg.QueryRow(`SELECT status, report_state, result_marked_by FROM findings WHERE id=$1`, openID).Scan(&status, &reportState, &markedBy); err != nil {
		t.Fatal(err)
	}
	if status != db.FindingPending || reportState != db.FindingReportSubmitted || markedBy != "operator" {
		t.Fatalf("columns: status=%s report_state=%s marked_by=%s", status, reportState, markedBy)
	}

	// Partial PATCH preserves omitted fields.
	rec = resultsRequest(s.patchResultHandler, http.MethodPatch, "/api/results/"+strconv.FormatInt(openID, 10), `{"note":"edited only"}`, openID)
	if rec.Code != http.StatusOK {
		t.Fatalf("partial patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.Disposition != db.ResultDispositionReported || row.Note != "edited only" || len(row.Tags) != 2 {
		t.Fatalf("partial patch row=%+v", row)
	}

	// PATCH errors: invalid disposition, empty body, missing id, bad json.
	for _, tc := range []struct {
		name string
		id   int64
		body string
		want int
	}{
		{"bad disposition", openID, `{"disposition":"bogus"}`, 400},
		{"empty patch", openID, `{}`, 400},
		{"missing", 999999999, `{"note":"x"}`, 404},
		{"bad json", openID, `{`, 400},
	} {
		rec = resultsRequest(s.patchResultHandler, http.MethodPatch, "/api/results/"+strconv.FormatInt(tc.id, 10), tc.body, tc.id)
		if rec.Code != tc.want {
			t.Fatalf("%s: status=%d want %d body=%s", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	rec = resultsRequest(s.patchResultHandler, http.MethodPatch, "/api/results/abc", `{"note":"x"}`, 0)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id status=%d", rec.Code)
	}

	// Marked actor comes from the session claims when present.
	claims := &sessionClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: "alice"}}
	req := httptest.NewRequest(http.MethodPatch, "/api/results/"+strconv.FormatInt(confirmedID, 10), strings.NewReader(`{"disposition":"accepted"}`))
	req.SetPathValue("id", strconv.FormatInt(confirmedID, 10))
	req = req.WithContext(context.WithValue(req.Context(), sessionClaimsKey{}, claims))
	rec = httptest.NewRecorder()
	s.patchResultHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("claims patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := pg.QueryRow(`SELECT COALESCE(result_marked_by,'') FROM findings WHERE id=$1`, confirmedID).Scan(&markedBy); err != nil {
		t.Fatal(err)
	}
	if markedBy != "alice" {
		t.Fatalf("marked_by=%q, want alice", markedBy)
	}

	_ = reportedID
	_ = closedID
}

// TestResultsNonRegressionFindingEndpoints verifies the unified Results layer
// did not change the existing finding list, status, or report-state semantics.
func TestResultsNonRegressionFindingEndpoints(t *testing.T) {
	s, pg := newResultsServer(t)
	tk, err := pg.CreateTaskWithOptions("results non-regression", "existing endpoints", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.DeleteFindingsByTask(tk.ID)
		_ = pg.DeleteTask(tk.ID)
	})
	fid, err := pg.AddFinding(tk.ID, 0, "sqli", "existing finding", "high", "summary", "evidence", "w", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Existing list query still returns the finding with its DTO status/report_state.
	fs, total, err := pg.ListFindingsPage(db.FindingFilter{TaskID: strconv.FormatInt(tk.ID, 10)}, 1, 20)
	if err != nil || total != 1 || len(fs) != 1 || fs[0].ID != fid || fs[0].Status != db.FindingPending {
		t.Fatalf("ListFindingsPage: total=%d fs=%v err=%v", total, fs, err)
	}

	// Existing status patch still works independently of the result layer.
	rec := resultsRequest(s.patchFinding, http.MethodPatch, "/", `{"status":"confirmed"}`, fid)
	if rec.Code != http.StatusOK {
		t.Fatalf("patchFinding status=%d body=%s", rec.Code, rec.Body.String())
	}
	f, err := pg.GetFinding(fid)
	if err != nil || f == nil || f.Status != db.FindingConfirmed {
		t.Fatalf("finding after patch: %+v err=%v", f, err)
	}
	// The unified view derives disposition=confirmed from the same row.
	row, err := pg.GetResult(fid)
	if err != nil || row == nil || row.Disposition != db.ResultDispositionConfirmed {
		t.Fatalf("result after finding status patch: %+v err=%v", row, err)
	}

	// Existing report-state endpoint still records submitted.
	rec = resultsRequest(s.patchFinding, http.MethodPatch, "/", `{"report_state":"submitted"}`, fid)
	if rec.Code != http.StatusOK {
		t.Fatalf("patchFinding report_state status=%d body=%s", rec.Code, rec.Body.String())
	}
	row, err = pg.GetResult(fid)
	if err != nil || row == nil || row.Disposition != db.ResultDispositionReported {
		t.Fatalf("result after report_state patch: %+v err=%v", row, err)
	}
}
