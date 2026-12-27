package db

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestResultStateMappings(t *testing.T) {
	// evidence state mapping from verification_status
	for in, want := range map[string]string{
		"verified":       ResultEvidenceVerified,
		"false_positive": ResultEvidenceDisproven,
		"unverified":     ResultEvidenceUnverified,
		"blocked":        ResultEvidenceUnverified,
		"not_assessed":   ResultEvidenceUnverified,
		"":               ResultEvidenceUnverified,
	} {
		if got := ResultEvidenceStateForVerification(in); got != want {
			t.Errorf("verification %q -> %q, want %q", in, got, want)
		}
	}

	// disposition mapping from (status, report_state)
	cases := []struct {
		status, report, want string
	}{
		{"pending", "none", ResultDispositionOpen},
		{"in_progress", "none", ResultDispositionOpen},
		{"confirmed", "none", ResultDispositionConfirmed},
		{"confirmed", "submitted", ResultDispositionReported},
		{"pending", "submitted", ResultDispositionReported},
		{"confirmed", "accepted", ResultDispositionAccepted},
		{"confirmed", "rejected", ResultDispositionRejected},
		{"confirmed", "duplicate", ResultDispositionDuplicate},
		{"fixed", "none", ResultDispositionFixed},
		{"resolved", "none", ResultDispositionFixed},
		{"false_positive", "none", ResultDispositionIgnored},
		{"ignored", "none", ResultDispositionIgnored},
		{"duplicate", "none", ResultDispositionDuplicate},
		{"sealed", "none", ResultDispositionSealed},
		{"risk_accepted", "none", ResultDispositionAccepted},
	}
	for _, c := range cases {
		if got := ResultDispositionFor(c.status, c.report); got != c.want {
			t.Errorf("(%s,%s) -> %q, want %q", c.status, c.report, got, c.want)
		}
	}

	// PATCH mapping back
	for disp, want := range map[string][2]string{
		ResultDispositionOpen:      {FindingPending, FindingReportNone},
		ResultDispositionConfirmed: {FindingConfirmed, FindingReportNone},
		ResultDispositionReported:  {"", FindingReportSubmitted},
		ResultDispositionAccepted:  {"", FindingReportAccepted},
		ResultDispositionRejected:  {"", FindingReportRejected},
		ResultDispositionFixed:     {FindingFixed, FindingReportNone},
		ResultDispositionIgnored:   {FindingIgnored, FindingReportNone},
		ResultDispositionDuplicate: {FindingDuplicate, FindingReportNone},
		ResultDispositionSealed:    {FindingSealed, FindingReportNone},
	} {
		st, rs, ok := ResultDispositionToColumns(disp)
		if !ok || st != want[0] || rs != want[1] {
			t.Errorf("toColumns(%s) = (%q,%q,%v), want (%q,%q,true)", disp, st, rs, ok, want[0], want[1])
		}
	}
	if _, _, ok := ResultDispositionToColumns("bogus"); ok {
		t.Fatal("bogus disposition accepted")
	}
	if ValidResultDisposition("bogus") {
		t.Fatal("bogus disposition reported valid")
	}
}

func TestDeriveResultKind(t *testing.T) {
	cases := []struct {
		vc, fc, want string
	}{
		{"ai_key_leak", "ai_llm_keys", ResultKindCredential},
		{"credential_exposure", "secrets_config_leak", ResultKindCredential},
		{"secrets_config_leak", "ai_llm_keys", ResultKindCredential},
		{"sqli", "web_api_vulns", ResultKindVulnerability},
		{"xss", "", ResultKindVulnerability},
		{"storage_misconfig", "data_infra_unauth", ResultKindData},
		{"info_disclosure", "web_api_vulns", ResultKindData},
		{"unauth_access", "data_infra_unauth", ResultKindAccess},
		{"misconfiguration", "network_other", ResultKindAccess},
		{"ai_endpoint_exposure", "ai_llm_endpoints", ResultKindAccess},
		{"", "network_other", ResultKindAccess},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := DeriveResultKind(c.vc, c.fc); got != c.want {
			t.Errorf("DeriveResultKind(%q,%q)=%q, want %q", c.vc, c.fc, got, c.want)
		}
	}
}

func TestListResultsFiltersSummaryAndMark(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	// Keep this test isolated from pre-existing dev rows: use a dedicated task.
	tk, err := d.CreateTaskWithOptions("results model test", "verify results", TaskCreateOptions{})
	if err != nil {
		t.Fatalf("CreateTaskWithOptions: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})

	mk := func(vc, name, sev, status, report string) int64 {
		t.Helper()
		fid, err := d.AddFinding(tk.ID, 0, vc, name, sev, "summary "+name, "evidence "+name, "w-test", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(`UPDATE findings SET status=$2, report_state=$3, verification_status=$4 WHERE id=$1`, fid, status, report, "unverified"); err != nil {
			t.Fatal(err)
		}
		return fid
	}

	// Kind classification comes from AddFinding's deterministic derivation:
	// sqli -> vulnerability, credential_exposure -> credential, info_disclosure -> data.
	fVulnOpen := mk("sqli", "open sqli", "high", FindingPending, FindingReportNone)
	fCredConfirmed := mk("credential_exposure", "confirmed key", "high", FindingConfirmed, FindingReportNone)
	fDataReported := mk("info_disclosure", "reported leak", "medium", FindingConfirmed, FindingReportSubmitted)
	fVulnFixed := mk("xss", "fixed xss", "low", FindingFixed, FindingReportNone)
	fAccessIgnored := mk("info_disclosure", "ignored access", "low", FindingIgnored, FindingReportNone)

	if _, err := d.Exec(`UPDATE findings SET verification_status='verified' WHERE id=$1`, fCredConfirmed); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET verification_status='false_positive' WHERE id=$1`, fAccessIgnored); err != nil {
		t.Fatal(err)
	}

	// Default list (task-scoped): closed rows excluded; summary counts the scope.
	resp, err := d.ListResults(ResultFilter{TaskID: tk.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Summary.Open != 1 || resp.Summary.Confirmed != 1 || resp.Summary.Reported != 1 || resp.Summary.Closed != 2 || resp.Summary.Total != 5 {
		t.Fatalf("summary = %+v, want open=1 confirmed=1 reported=1 closed=2 total=5", resp.Summary)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("default results = %d, want 3 (closed hidden)", len(resp.Results))
	}
	for _, r := range resp.Results {
		if r.Disposition == ResultDispositionFixed || r.Disposition == ResultDispositionIgnored {
			t.Fatalf("closed row %d leaked into default list", r.ID)
		}
	}

	// include_closed returns all 5.
	resp, err = d.ListResults(ResultFilter{TaskID: tk.ID, IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 5 {
		t.Fatalf("include_closed results = %d, want 5", len(resp.Results))
	}

	// state=closed narrows rows but summary still counts the whole scope.
	resp, err = d.ListResults(ResultFilter{TaskID: tk.ID, State: "closed"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 2 || resp.Summary.Total != 5 {
		t.Fatalf("state=closed results=%d summary=%+v", len(resp.Results), resp.Summary)
	}

	if _, err := d.ListResults(ResultFilter{State: "bogus"}); !errors.Is(err, ErrInvalidResultState) {
		t.Fatalf("invalid state err = %v", err)
	}
	if _, err := d.ListResults(ResultFilter{Kind: "bogus"}); !errors.Is(err, ErrInvalidResultKind) {
		t.Fatalf("invalid kind err = %v", err)
	}

	// Result row fields: evidence state, kind, title, target/provider never fabricated.
	row, err := d.GetResult(fCredConfirmed)
	if err != nil || row == nil {
		t.Fatalf("GetResult: %v %v", row, err)
	}
	if row.Kind != ResultKindCredential || row.EvidenceState != ResultEvidenceVerified || row.Title != "confirmed key" {
		t.Fatalf("row = %+v", row)
	}
	if row.Target != "" || row.Provider != "" {
		t.Fatalf("target/provider fabricated: %+v", row)
	}
	if row.Tags == nil || len(row.Tags) != 0 || row.HasReport {
		t.Fatalf("tags/has_report = %v / %v", row.Tags, row.HasReport)
	}

	// MarkResult: disposition confirmed -> status confirmed, note/tags stored.
	disp := ResultDispositionReported
	note := "ready to send"
	tags := []string{"sqli", " sqli ", "", "high"}
	updated, err := d.MarkResult(fVulnOpen, ResultPatch{Disposition: &disp, Note: &note, Tags: &tags}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Disposition != ResultDispositionReported || updated.Note != note || len(updated.Tags) != 2 {
		t.Fatalf("updated = %+v", updated)
	}
	var status, reportState, markedBy string
	var markedAt time.Time
	if err := d.QueryRow(`SELECT status, report_state, result_marked_by, result_marked_at FROM findings WHERE id=$1`, fVulnOpen).
		Scan(&status, &reportState, &markedBy, &markedAt); err != nil {
		t.Fatal(err)
	}
	if status != FindingPending || reportState != FindingReportSubmitted || markedBy != "alice" || markedAt.IsZero() {
		t.Fatalf("columns after reported mark: status=%s report_state=%s marked_by=%s marked_at=%v", status, reportState, markedBy, markedAt)
	}

	// Partial update preserves omitted fields (note/tags untouched, disposition cleared back to open).
	open := ResultDispositionOpen
	updated, err = d.MarkResult(fVulnOpen, ResultPatch{Disposition: &open}, "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Disposition != ResultDispositionOpen || updated.Note != note || len(updated.Tags) != 2 {
		t.Fatalf("partial update changed omitted fields: %+v", updated)
	}
	if err := d.QueryRow(`SELECT status, report_state, result_marked_by FROM findings WHERE id=$1`, fVulnOpen).Scan(&status, &reportState, &markedBy); err != nil {
		t.Fatal(err)
	}
	if status != FindingPending || reportState != FindingReportNone || markedBy != "operator" {
		t.Fatalf("columns after open mark: status=%s report_state=%s marked_by=%s", status, reportState, markedBy)
	}

	// Note-only update preserves disposition.
	note2 := "still needs repro"
	updated, err = d.MarkResult(fVulnOpen, ResultPatch{Note: &note2}, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Disposition != ResultDispositionOpen || updated.Note != note2 {
		t.Fatalf("note-only update = %+v", updated)
	}

	// Invalid inputs.
	if _, err := d.MarkResult(fVulnOpen, ResultPatch{}, "bob"); !errors.Is(err, ErrResultEmptyPatch) {
		t.Fatalf("empty patch err = %v", err)
	}
	bad := "bogus"
	if _, err := d.MarkResult(fVulnOpen, ResultPatch{Disposition: &bad}, "bob"); !errors.Is(err, ErrInvalidResultDisposition) {
		t.Fatalf("bad disposition err = %v", err)
	}
	if _, err := d.MarkResult(999999999, ResultPatch{Note: &note2}, "bob"); !errors.Is(err, ErrFindingNotFound) {
		t.Fatalf("missing finding err = %v", err)
	}

	// Search matches title, target, note, and #id.
	for _, q := range []string{"reported leak", fmt.Sprintf("#%d", fDataReported), "still needs repro"} {
		got, err := d.ListResults(ResultFilter{TaskID: tk.ID, Query: q, IncludeClosed: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Results) != 1 {
			t.Fatalf("query %q matched %d rows, want 1", q, len(got.Results))
		}
	}

	// Kind filter narrows rows and summary.
	got, err := d.ListResults(ResultFilter{TaskID: tk.ID, Kind: ResultKindVulnerability, IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 2 || got.Summary.Total != 2 {
		t.Fatalf("kind=vulnerability results=%d summary=%+v", len(got.Results), got.Summary)
	}
	_ = fAccessIgnored
	_ = fVulnFixed
}
