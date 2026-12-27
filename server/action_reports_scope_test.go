package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestBriefingRequestCannotFallBackToGlobal(t *testing.T) {
	s, f, request := trafficEvidenceServer(t)
	latest, err := s.m.pg.GetFinding(f.FindingID)
	if err != nil || latest == nil || latest.TaskID == nil {
		t.Fatal("finding missing", err)
	}
	id := *latest.TaskID
	for _, body := range []string{"", "{}", "null", "{", `{"global":true} {}`, `{"global":true,"unknown":1}`,
		`{"global":true,"global":false}`, `{"finding_ids":[]}`,
		fmt.Sprintf(`{"task_id":%d,"global":true}`, id),
		fmt.Sprintf(`{"task_id":%d,"finding_ids":null}`, id),
		fmt.Sprintf(`{"task_id":%d,"finding_ids":[%d,999999999999],"use_llm":true}`, id, f.FindingID),
		fmt.Sprintf(`{"task_id":%d,"audience":"unexpected"}`, id)} {
		w := request(http.MethodPost, "/api/action-reports/generate", body)
		if w.Code != 400 {
			t.Fatalf("request %q returned %d", body, w.Code)
		}
	}
	var count int
	if err := s.m.pg.QueryRow(`SELECT count(*) FROM action_reports WHERE task_id=$1`, id).Scan(&count); err != nil || count != 0 {
		t.Fatal("rejected request persisted a report", err)
	}
}

func generateFindingReport(t *testing.T, request func(string, string, string) *httptest.ResponseRecorder, fid int64, audience string) db.ActionReport {
	t.Helper()
	path := fmt.Sprintf("/api/findings/%d/action-report", fid)
	w := request(http.MethodPost, path, fmt.Sprintf(`{"audience":%q,"language":"en"}`, audience))
	var report db.ActionReport
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.ID <= 0 {
		t.Fatalf("generating report returned HTTP %d", w.Code)
	}
	return report
}

func TestFindingReportRefreshBySourceAndAudience(t *testing.T) {
	s, f, request := trafficEvidenceServer(t)
	first := generateFindingReport(t, request, f.FindingID, "blue_team")
	same := generateFindingReport(t, request, f.FindingID, "blue_team")
	if same.ID != first.ID || same.Revision != 1 || len(same.History) != 0 || !same.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("repeated generation created a duplicate: %d -> %d revision %d", first.ID, same.ID, same.Revision)
	}
	if other := generateFindingReport(t, request, f.FindingID, "executive"); other.ID == first.ID {
		t.Fatal("different audiences share a report")
	}
	if _, err := s.m.pg.SetFindingName(f.FindingID, "Updated finding"); err != nil {
		t.Fatal(err)
	}
	next := generateFindingReport(t, request, f.FindingID, "blue_team")
	if next.ID != first.ID || next.Revision != 2 || next.Title != "Updated finding" ||
		len(next.History) != 1 || next.History[0].Title != first.Title || next.Status != "final" {
		t.Fatalf("unexpected update id=%d revision=%d status=%s", next.ID, next.Revision, next.Status)
	}
	if !strings.Contains(next.BodyMD, next.ReproductionMD) || !strings.Contains(next.BodyMD, next.Title) {
		t.Fatal("lost the individual report format")
	}
	if _, err := s.m.pg.SetActionReportStatus(next.ID, "archived"); err != nil {
		t.Fatal(err)
	}
	if fresh := generateFindingReport(t, request, f.FindingID, "blue_team"); fresh.ID == next.ID || fresh.Revision != 1 {
		t.Fatal("regeneration overwrote archived report")
	}
}

func TestFindingReportPreservesManualEdits(t *testing.T) {
	s, f, request := trafficEvidenceServer(t)
	edited := generateFindingReport(t, request, f.FindingID, "blue_team")
	save := func() {
		t.Helper()
		data, err := json.Marshal(edited)
		if err != nil {
			t.Fatal(err)
		}
		w := request(http.MethodPut, fmt.Sprintf("/api/action-reports/%d", edited.ID), string(data))
		if w.Code != http.StatusOK {
			t.Fatalf("save returned HTTP %d", w.Code)
		}
	}
	save()
	if generateFindingReport(t, request, f.FindingID, "blue_team").ID != edited.ID {
		t.Fatal("unchanged save detached the report")
	}
	edited.BodyMD = "Operator's reviewed copy"
	save()
	if generateFindingReport(t, request, f.FindingID, "blue_team").ID == edited.ID {
		t.Fatal("regeneration replaced a manually edited report")
	}
	saved, err := s.m.pg.GetActionReport(edited.ID)
	if err != nil || saved == nil || saved.BodyMD != edited.BodyMD {
		t.Fatal("reviewed copy was lost", err)
	}
}

func TestFindingReportRejectsEvidenceFromAnotherTask(t *testing.T) {
	s, f, request := trafficEvidenceServer(t)
	path := fmt.Sprintf("/api/findings/%d/action-report", f.FindingID)
	const body = `{"audience":"blue_team"}`
	before := generateFindingReport(t, request, f.FindingID, "blue_team")
	other, err := s.m.pg.CreateTask("unrelated source", "scope test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.m.pg.DeleteTask(other.ID)
	if _, err := s.m.pg.Exec(`INSERT INTO verification_runs(finding_id,task_id,verifier_key,verdict)
VALUES ($1,$2,'fixture','inconclusive')`, f.FindingID, other.ID); err != nil {
		t.Fatal(err)
	}
	if w := request(http.MethodPost, path, body); w.Code != http.StatusBadRequest {
		t.Fatalf("inconsistent evidence ownership returned HTTP %d", w.Code)
	}
	after, err := s.m.pg.GetActionReport(before.ID)
	if err != nil || after == nil || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatal("failed generation overwrote the stored report", err)
	}
}
