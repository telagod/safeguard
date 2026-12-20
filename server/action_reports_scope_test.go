package server

import (
	"fmt"
	"net/http"
	"testing"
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
