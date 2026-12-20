package db

import (
	"errors"
	"fmt"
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
	if a.ID != a2.ID || a2.Revision != 2 || b.ID == a.ID || c.ID == a.ID || full.ID == a.ID || full.ScopeStats == nil || full.ScopeStats.Truncated != 1 {
		t.Fatal("selection, full scope, audience or revision identity mismatch")
	}
}
