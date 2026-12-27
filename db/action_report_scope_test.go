package db

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestBriefingSelectionOwnershipIdentityAndTruncation(t *testing.T) {
	d, task, first := archiveHistoryTask(t)
	companyA, _, err := d.Companies().UpsertCompany(fmt.Sprintf("report scope A %d", task.ID), "")
	if err != nil {
		t.Fatal(err)
	}
	companyB, _, err := d.Companies().UpsertCompany(fmt.Sprintf("report scope B %d", task.ID), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id IN ($1,$2)`, companyA, companyB) })
	if _, err := d.Exec(`INSERT INTO task_scope(task_id,kind,company_id) VALUES($1,'company',$2)`, task.ID, companyA); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO findings(task_id,summary,status)
 SELECT $1,'fixture '||i,CASE WHEN i=301 THEN 'ignored' ELSE 'pending' END FROM generate_series(1,301) i`, task.ID); err != nil {
		t.Fatal(err)
	}
	all, err := d.AssembleLivingBriefingInputs(task.ID, 0, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Findings) != 300 || all.ScopeStats == nil || *all.ScopeStats != (BriefingScopeStats{Total: 302, Excluded: 1, Truncated: 1}) {
		t.Fatalf("findings=%d stats=%+v", len(all.Findings), all.ScopeStats)
	}
	for _, tc := range []struct {
		tid, cid int64
		ids      []int64
	}{
		{0, companyB, []int64{first}},
		{task.ID, companyA, []int64{first}},
		{task.ID, 0, []int64{first, -1}},
		{task.ID, 0, []int64{first, 1 << 60}},
		{task.ID, 0, []int64{}},
	} {
		if _, err := d.AssembleLivingBriefingInputs(tc.tid, tc.cid, tc.ids, ""); !errors.Is(err, ErrBriefingScope) {
			t.Fatalf("invalid scope accepted: %v", err)
		}
	}
	if _, err := d.AssembleLivingBriefingInputs(0, companyA, []int64{first}, ""); err != nil {
		t.Fatal(err)
	}
	save := func(ids []int64, audience string) *ActionReport {
		t.Helper()
		in, err := d.AssembleLivingBriefingInputs(task.ID, 0, ids, "test")
		if err != nil {
			t.Fatal(err)
		}
		report, err := d.UpsertLivingActionReport(BuildDeterministicLivingBriefing(in, audience))
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	second, third := all.Findings[0].ID, all.Findings[1].ID
	a := save([]int64{first, second}, "blue_team")
	a2 := save([]int64{second, first, second}, "blue_team")
	b := save([]int64{first, third}, "blue_team")
	c := save([]int64{first, second}, "executive")
	full := save(nil, "blue_team")
	if a.ID != a2.ID || a2.Revision != 1 || b.ID == a.ID || c.ID == a.ID || full.ID == a.ID || full.ScopeStats == nil || full.ScopeStats.Truncated != 1 {
		t.Fatal("selection, full scope, audience or revision identity mismatch")
	}
}

func TestBriefingExcludesInactiveAndRepeatedFindings(t *testing.T) {
	d, task, first := archiveHistoryTask(t)
	if _, err := d.Exec(`UPDATE findings SET result_key='same', result_kind='vulnerability' WHERE id=$1`, first); err != nil {
		t.Fatal(err)
	}
	var latest int64
	if err := d.QueryRow(`INSERT INTO findings(task_id,summary,result_kind,result_key,severity)
VALUES($1,'updated observation','vulnerability','same','low') RETURNING id`, task.ID).Scan(&latest); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO findings(task_id,summary,result_kind,result_key,status)
VALUES ($1,'dismissed','vulnerability','same','duplicate'),
       ($1,'resolved','vulnerability','other','resolved'),
       ($1,'independent','data','same','pending'),
       ($1,'legacy a','','','pending'), ($1,'legacy b','','','pending')`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO findings(task_id,summary,verification_status,report_state)
VALUES ($1,'false alarm','false_positive','none'), ($1,'duplicate report','unverified','duplicate')`, task.ID); err != nil {
		t.Fatal(err)
	}
	var deleted int64
	if err := d.QueryRow(`INSERT INTO findings(task_id,summary,deleted_at)
VALUES ($1,'in trash',now()) RETURNING id`, task.ID).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	all, err := d.AssembleLivingBriefingInputs(task.ID, 0, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Findings) != 4 || *all.ScopeStats != (BriefingScopeStats{Total: 9, Excluded: 5}) {
		t.Fatalf("findings=%d stats=%+v", len(all.Findings), all.ScopeStats)
	}
	seen := map[int64]bool{}
	for _, f := range all.Findings {
		seen[f.ID] = true
	}
	if seen[first] || !seen[latest] || seen[deleted] {
		t.Fatalf("unexpected source IDs %v", seen)
	}
	// A later observation outside an explicit selection cannot replace it.
	selection, err := d.AssembleLivingBriefingInputs(task.ID, 0, []int64{first}, "")
	if err != nil || len(selection.Findings) != 1 || selection.Findings[0].ID != first {
		t.Fatal("selection widened beyond requested ID", err)
	}
	if _, err := d.AssembleLivingBriefingInputs(task.ID, 0, []int64{first, deleted}, ""); !errors.Is(err, ErrBriefingScope) {
		t.Fatal("deleted finding accepted in explicit selection", err)
	}
}

func TestLivingBriefingOnlyRevisesOnChange(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	assets := []*Asset{{ID: 1}, {ID: 2}}
	save := func() *ActionReport {
		t.Helper()
		in, err := d.AssembleLivingBriefingInputs(task.ID, 0, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		in.Assets = assets
		r, err := d.UpsertLivingActionReport(BuildDeterministicLivingBriefing(in, "blue_team"))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := save()
	read, err := d.SetActionReportStatus(first.ID, "read")
	if err != nil {
		t.Fatal(err)
	}
	// Assets are returned in last-seen order, which can change between reads.
	assets[0], assets[1] = assets[1], assets[0]
	if same := save(); same.ID != read.ID || same.Revision != 1 || same.Status != "read" ||
		len(same.History) != 0 || !same.UpdatedAt.Equal(read.UpdatedAt) {
		t.Fatalf("identical refresh rewrote report %d, revision=%d status=%s", same.ID, same.Revision, same.Status)
	}
	if _, err := d.Exec(`INSERT INTO findings(task_id,summary) VALUES ($1,'new issue')`, task.ID); err != nil {
		t.Fatal(err)
	}
	next := save()
	if next.ID != first.ID || next.Revision != 2 || next.FindingCount != 2 || next.Status != "unread" ||
		len(next.History) != 1 || next.History[0].FindingCount != 1 {
		t.Fatalf("unexpected update id=%d rev=%d count=%d", next.ID, next.Revision, next.FindingCount)
	}
	if same := save(); same.Revision != 2 || !same.UpdatedAt.Equal(next.UpdatedAt) {
		t.Fatal("generated revision header caused a spurious update")
	}
}

func TestLivingBriefingConcurrentRefresh(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	// Insert and comparison must apply identical defaults even for a sparse
	// report. All clients submit the same content.
	draft := ActionReport{
		Title: "  Weekly summary  ", TaskID: &task.ID, ScopeKey: fmt.Sprintf("task:%d", task.ID),
		Severity: "Low", Audience: "blue_team",
	}
	var wg sync.WaitGroup
	var saved [8]*ActionReport
	for i := range saved {
		wg.Go(func() {
			report, err := d.UpsertLivingActionReport(&draft)
			if err != nil {
				t.Error(err)
				return
			}
			saved[i] = report
		})
	}
	wg.Wait()
	for _, r := range saved {
		if r == nil || r.ID != saved[0].ID || r.Revision != 1 {
			t.Fatal("concurrent refresh did not return the same first revision")
		}
	}
}
