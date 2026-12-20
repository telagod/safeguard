package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestCoverageAssessmentReconcilesScopeAndSources(t *testing.T) {
	d := notifyTestDB(t)
	s := d.Assets()
	src, err := d.CreateTaskWithOptions("synthetic source", "test", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(src.ID)
	task, err := d.CreateTaskWithOptions("synthetic coverage", "test", TaskCreateOptions{SourceTaskIDs: []int64{src.ID}, TaskMode: TaskModeCoverage, CoverageRiskClasses: []string{"test"}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	var ids []int64
	defer func() { s.DeleteByIDs(ids) }()
	var domains []string
	for i := range 4 {
		domain := fmt.Sprintf("basis-%d-%d.invalid", task.ID, i)
		id, err := s.UpsertRootDomain(UpsertRootDomainReq{Domain: domain, TaskID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		domains = append(domains, domain)
	}
	if _, err = s.AddOperatorScope(task.ID, "root_domain", domains[0], "synthetic"); err != nil {
		t.Fatal(err)
	}
	for _, domain := range domains[:2] {
		if _, err = s.AddOperatorScope(src.ID, "root_domain", domain, "synthetic"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.AddAgentScope(task.ID, "root_domain", domains[2], "synthetic", "agent"); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exploration(src.ExplorationID).AddNode(KindFact, map[string]any{"summary": "inherited"}, 0, "confirmed", "worker", []int64{ids[0], ids[3]}); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exploration(task.ExplorationID).AddNode(KindFact, map[string]any{"summary": "withdrawn"}, 0, "dismissed", "worker", []int64{ids[0]}); err != nil {
		t.Fatal(err)
	}
	read := func() *Coverage {
		t.Helper()
		cov, err := s.CoverageSnapshot(t.Context(), task.ID, 5, nil)
		if err != nil {
			t.Fatal(err)
		}
		if cov.Assessment == nil || cov.Frontier == nil {
			t.Fatal("missing assessment")
		}
		return cov
	}
	cov := read()
	b := cov.Assessment.Assets
	if cov.Denominator != 4 || cov.Tested != 2 || b != (CoverageAssetBasis{ApprovedLocal: 1, ApprovedSourceOnly: 1, UnapprovedOnly: 1, FactOnly: 1, WithoutCell: 1, DirectSources: 1}) {
		t.Fatalf("denominator=%d linked=%d groups=%+v", cov.Denominator, cov.Tested, b)
	}
	if _, err = d.Exploration(task.ExplorationID).AddNode(KindFact, map[string]any{"summary": "local"}, 0, "confirmed", "worker", []int64{ids[0]}); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec(`INSERT INTO coverage_frontier(task_id,surface,risk_area,state,asset_id) VALUES ($1,$2,'test','waived',$3)`, task.ID, domains[0], ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec(`UPDATE tasks SET deleted_at=now() WHERE id=$1`, src.ID); err != nil {
		t.Fatal(err)
	}
	cov = read()
	b = cov.Assessment.Assets
	if cov.Denominator != 2 || b.ApprovedLocal != 1 || b.LocalFactsInApproved != 1 || b.UnavailableSources != 1 || b.WithoutCell != 0 || cov.Disposition.Waived != 1 || cov.Assessment.Cells.LinkedResults != 0 {
		t.Fatalf("unavailable source or waiver counted: %+v", cov.Assessment)
	}
}

func TestCoverageAssessmentLiteralHostAndIPAgreeWithRegistration(t *testing.T) {
	d := notifyTestDB(t)
	s := d.Assets()
	src, err := d.CreateTaskWithOptions("source fixture", "test", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(src.ID)
	task, err := d.CreateTaskWithOptions("coverage fixture", "test", TaskCreateOptions{SourceTaskIDs: []int64{src.ID}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	prefix := fmt.Sprintf("2001:db8:%x::", task.ID%65536)
	if _, err := s.AddOperatorScope(src.ID, "cidr", prefix+"/64", "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddOperatorScope(task.ID, "ip", prefix+"1", "fixture"); err != nil {
		t.Fatal(err)
	}
	// First address matches local IP and source CIDR. A second row for it
	// also stores the IP in its separate column. Neither should count twice.
	var ids []int64
	defer func() { s.DeleteByIDs(ids) }()
	for i, addr := range []string{prefix + "1", prefix + "1", prefix + "2"} {
		var id int64
		var ip any
		if i == 1 {
			ip = addr
		}
		err := d.QueryRow(`INSERT INTO assets(type,domain,url,method,ip,last_seen)
 VALUES('endpoint',$1,$2,'GET',$3,now()) RETURNING id`,
			addr, fmt.Sprintf("https://[%s]/fixture-%d-%d", addr, task.ID, i), ip).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for _, facts := range []int{0, 1} {
		if facts == 1 {
			if _, err := d.Exploration(task.ExplorationID).AddNode(KindFact, map[string]any{"summary": "fixture"}, 0, "confirmed", "worker", ids[:1]); err != nil {
				t.Fatal(err)
			}
		}
		cov, err := s.CoverageSnapshot(t.Context(), task.ID, 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		assets := cov.Assessment.Assets
		if cov.Denominator != 3 || assets.ApprovedLocal != 2 || assets.ApprovedSourceOnly != 1 || assets.FactOnly != 0 ||
			assets.WithoutCell != 2 || assets.LocalFactsInApproved != facts {
			t.Fatalf("denominator=%d assets=%+v", cov.Denominator, assets)
		}
		graph, err := s.BuildCoverageGraph(task.ID, task.ExplorationID)
		if err != nil {
			t.Fatal(err)
		}
		members := map[int64]bool{}
		for _, node := range graph.Nodes {
			if node.InScope {
				if _, duplicate := members[node.AssetID]; duplicate {
					t.Fatal("duplicate graph member", node.AssetID)
				}
				members[node.AssetID] = node.Tested
			}
		}
		if len(members) != cov.Denominator {
			t.Fatalf("graph members=%d denominator=%d", len(members), cov.Denominator)
		}
		for i, id := range ids {
			if tested, ok := members[id]; !ok || tested != (facts == 1 && i == 0) {
				t.Fatalf("graph member %d found=%v fact=%v", id, ok, tested)
			}
		}
		// The separate task reader retains its previous membership rule.
		legacy, err := s.TaskCoverageWithSources(task.ID)
		if err != nil || legacy.Denominator != 1+facts {
			t.Fatal("operator graph affected legacy membership", err)
		}
	}
}

func TestCoverageAssessmentRecoveredActorsBoundPreviewOnly(t *testing.T) {
	d := notifyTestDB(t)
	d.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	task, err := d.CreateTaskWithOptions("large historical ledger", "fixture", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	s := d.Assets()
	domain := fmt.Sprintf("ledger-%d.invalid", task.ID)
	asset, err := s.UpsertRootDomain(UpsertRootDomainReq{Domain: domain, TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer s.DeleteByIDs([]int64{asset})
	if _, err = s.AddOperatorScope(task.ID, "root_domain", domain, "fixture"); err != nil {
		t.Fatal(err)
	}
	// Model rows recovered for many historical actors, followed by a
	// class and a result cell whose only matching row lies past the window.
	const extra = 2*coveragePreviewBatch + 1
	const n = MaxCoverageRowsPerTask + extra
	if _, err = d.Exec(`INSERT INTO coverage_ledger(task_id,surface,risk_area,actor,outcome,evidence)
 SELECT $1,'fixture',CASE WHEN g=$2 THEN 'tail' ELSE 'sample' END,lpad(g::text,5,'0'),
        CASE WHEN g=$2 THEN 'no_issue_found' ELSE 'needs_follow_up' END,
        CASE WHEN g>$3 THEN '1234567890-'||lpad(g::text,4,'0') ELSE '' END
 FROM generate_series(1,$2::int) g`, task.ID, n, MaxCoverageRowsPerTask); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec(`INSERT INTO coverage_frontier(task_id,surface,risk_area,actor,state,evidence,asset_id)
 SELECT task_id,surface,risk_area,actor,'reported_clean',evidence,$2 FROM coverage_ledger
 WHERE task_id=$1 AND risk_area='tail'`, task.ID, asset); err != nil {
		t.Fatal(err)
	}
	for _, area := range []string{"sample", "tail", "absent"} {
		if _, err = d.Exploration(task.ExplorationID).AddNode(KindGoal, map[string]any{"vulnclass": area}, 0, "open", "system", nil); err != nil {
			t.Fatal(err)
		}
	}
	check := func(_ context.Context, id int64, ids []string) (map[string]bool, error) {
		if id != task.ID || len(ids) > coveragePreviewBatch {
			t.Fatal("unexpected citation batch", id, len(ids))
		}
		owners := make(map[string]bool, len(ids))
		for _, ref := range ids {
			if ref != fmt.Sprintf("1234567890-%04d", MaxCoverageRowsPerTask+1) {
				owners[ref] = true
			}
		}
		return owners, nil
	}
	for range 2 {
		cov, err := s.CoverageSnapshot(ctx, task.ID, 1, check)
		if err != nil {
			t.Fatal(err)
		}
		if cov.Denominator != 1 || cov.Assessment.Assets.WithoutCell != 0 || cov.Assessment.Cells != (CoverageCellBasis{LinkedResults: 1}) ||
			cov.Assessment.Ledger != (CoverageSourceCounts{None: MaxCoverageRowsPerTask, TaskLinked: extra - 1, Missing: 1}) {
			t.Fatalf("incomplete aggregate: %+v", cov.Assessment)
		}
		if len(cov.Entries) != MaxCoverageRowsPerTask || cov.EntriesOmitted != extra || cov.OmissionReason != "preview_limit" ||
			len(cov.Gaps) != MaxCoverageRowsPerTask || cov.GapsOmitted != extra+1 || !slices.Equal(cov.Unexamined, []string{"absent"}) ||
			cov.Gaps[0].Kind != GapUnrecordedRiskClass || cov.Entries[0].Actor != "00001" || cov.Entries[len(cov.Entries)-1].Actor != "02000" {
			t.Fatalf("entries=%d + %d gaps=%d + %d mandatory=%v", len(cov.Entries), cov.EntriesOmitted, len(cov.Gaps), cov.GapsOmitted, cov.Unexamined)
		}
	}
	full, err := s.CoverageLedger(task.ID)
	if err != nil || len(full.Entries) != n || len(full.Gaps) != n || full.OmissionReason != "" {
		t.Fatal("preview changed the original ledger", err)
	}
}

func TestCoverageAssessmentPreviewSeparateGapLimit(t *testing.T) {
	entries := make([]CoverageEntry, MaxCoverageRowsPerTask)
	for i := range entries {
		entries[i] = CoverageEntry{Surface: fmt.Sprint(i), RiskArea: "fixture", Outcome: OutcomeNeedsFollowUp}
	}
	// Exactly the preview size is complete. A missing citation on the
	// last row adds a second gap without omitting the record itself.
	for _, omitted := range []int{0, 1} {
		if omitted == 1 {
			entries[len(entries)-1].Evidence = "1234567890-4567"
		}
		p := newCoveragePreview(nil, func(context.Context, int64, []string) (map[string]bool, error) {
			return map[string]bool{}, nil
		})
		l := BuildCoverageLedger(entries, nil, CoverageCompleteness{})
		p.finish(t.Context(), 1, l)
		if l.EntriesOmitted != 0 || len(l.Gaps) != MaxCoverageRowsPerTask || l.GapsOmitted != omitted ||
			(l.OmissionReason == "preview_limit") != (omitted != 0) || p.assessment.Ledger.Missing != omitted {
			t.Fatalf("unexpected gap preview: omitted=%d reason=%q", l.GapsOmitted, l.OmissionReason)
		}
	}
}

func TestCoverageAssessmentCurrentEvidenceOnly(t *testing.T) {
	d := notifyTestDB(t)
	s := d.Assets()
	task, err := d.CreateTaskWithOptions("assessment test", "test", TaskCreateOptions{TaskMode: TaskModeCoverage, CoverageRiskClasses: []string{"test"}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	record := func(surface, evidence string, intent int64, outcome string) {
		t.Helper()
		if err := s.RecordCoverage(task.ID, CoverageEntry{Surface: surface, RiskArea: "test", Evidence: evidence, Outcome: outcome, IntentID: intent}); err != nil {
			t.Fatal(err)
		}
	}
	const local = "1234567890-1234"
	const unknown = "1234567890-1235"
	record("active", local+" "+local, 0, OutcomeNoIssueFound)
	record("stale", local, 0, OutcomeNoIssueFound)
	record("stale", "", 0, OutcomeNeedsFollowUp)
	record("unowned", unknown, 0, OutcomeNoIssueFound)
	record("mixed", local+" 1234567890-1236", 0, OutcomeNoIssueFound)
	record("dangling", local, 999999999, OutcomeNoIssueFound)
	record("text", "a narrative", 0, OutcomeNoIssueFound)
	if _, err = d.Exec(`INSERT INTO coverage_frontier(task_id,surface,risk_area,state,asset_id)
 VALUES($1,'orphan','test','reported_clean',999999999)`, task.ID); err != nil {
		t.Fatal(err)
	}
	calls := 0
	check := func(_ context.Context, taskID int64, ids []string) (map[string]bool, error) {
		calls++
		if taskID != task.ID || len(ids) != 3 {
			t.Fatal("unbounded or incorrectly scoped lookup")
		}
		return map[string]bool{local: true, unknown: false}, nil
	}
	cov, err := s.CoverageSnapshot(t.Context(), task.ID, 5, check)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || cov.Assessment.Ledger != (CoverageSourceCounts{TaskLinked: 1, Missing: 2, Unavailable: 1, TextOnly: 1, None: 1}) || cov.Assessment.Cells != (CoverageCellBasis{LinkedResults: 1, MissingAssets: 1, UnmatchedResults: 1}) {
		t.Fatalf("incorrect citation classification: %+v", cov.Assessment)
	}
	if len(cov.Frontier.TopUncovered) != 1 || cov.Frontier.TopUncovered[0].Evidence != "" {
		t.Fatal("previous evidence retained after superseding entry")
	}
	cov, err = s.CoverageSnapshot(t.Context(), task.ID, 5, func(context.Context, int64, []string) (map[string]bool, error) {
		return map[string]bool{local: true}, errors.New("index unavailable")
	})
	if err != nil {
		t.Fatal(err)
	}
	if cov.Assessment.Ledger.Unavailable != 3 || cov.Assessment.Cells.LinkedResults != 0 {
		t.Fatalf("capture read error credited: %+v", cov.Assessment)
	}
}
