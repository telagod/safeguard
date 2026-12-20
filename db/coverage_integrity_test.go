package db

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestCoverageSeparatesActorsAndDisclosesLimit(t *testing.T) {
	d := notifyTestDB(t)
	task, err := d.CreateTaskWithOptions("coverage data", "coverage", TaskCreateOptions{TaskMode: TaskModeCoverage, CoverageRiskClasses: []string{"idor_bola"}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	store := d.Assets()
	for _, e := range []CoverageEntry{
		{Surface: "sample", RiskArea: "idor_bola", Actor: "a", Outcome: OutcomeNeedsFollowUp},
		{Surface: "sample", RiskArea: "idor_bola", Actor: "b", Outcome: OutcomeNoIssueFound, Evidence: "ordinary note"},
	} {
		if err := store.RecordCoverage(task.ID, e); err != nil {
			t.Fatal(err)
		}
	}
	ledger, err := store.CoverageLedger(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Entries) != 2 || len(ledger.Gaps) != 1 || ledger.Gaps[0].Actor != "a" || ledger.Disposition == nil || ledger.Disposition.ReportedClean != 1 || ledger.Disposition.OpenStatic != 1 {
		t.Fatalf("actor results collapsed: %+v", ledger)
	}
	if _, err := d.Exec(`DELETE FROM coverage_frontier WHERE task_id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO coverage_frontier(task_id,surface,risk_area,state)
        SELECT $1,'sample-'||g,'review','waived' FROM generate_series(1,$2::int) g`, task.ID, MaxFrontierCellsPerTask); err != nil {
		t.Fatal(err)
	}
	ledger, err = store.CoverageLedger(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ledger.Disposition.Waived != MaxFrontierCellsPerTask || ledger.Disposition.ReportedClean != 0 || len(ledger.Gaps) < 1 || ledger.Gaps[0].Kind != GapFrontierLimit {
		t.Fatal("fully waived cells hid truncation or counted as assessments")
	}
}

// A pre-0041 database has one current row across all actors, with the prior
// actors' details only in history. A removed cell must stay removed.
func TestAssessmentUpgradePreservesHistoryAndTerminalState(t *testing.T) {
	dsn := scratchDSN(t, "assessment_upgrade")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationsFS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() >= "0041_" {
			continue
		}
		data, err := fs.ReadFile(migrationsFS(), e.Name())
		if err != nil {
			t.Fatal(err)
		}
		before[e.Name()] = &fstest.MapFile{Data: data}
	}
	old, err := openWithMigrations(dsn, before)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	task, err := old.CreateTask("upgrade", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.SetStatus(task.ID, "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`DROP INDEX IF EXISTS coverage_ledger_actor_cell_uidx;
  ALTER TABLE agents ALTER COLUMN trigger_merge_mode SET DEFAULT 'all';
  ALTER TABLE coverage_frontier ADD CONSTRAINT coverage_frontier_state_valid
   CHECK (state IN ('untested','running','verified_clean','vulnerable','waived','out_of_scope'))`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO coverage_ledger_history(task_id,surface,risk_area,actor,outcome,evidence)
  VALUES ($1,'cell','sample','A','reported','older'),($1,'cell','sample','A','needs_follow_up','newer'),
   ($1,'cell','sample','B','reported','obsolete'),($1,'removed','sample','C','reported','gone')`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO coverage_ledger(task_id,surface,risk_area,actor,outcome,evidence)
  VALUES ($1,'cell','sample','B','no_issue_found','current')`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO coverage_frontier(task_id,surface,risk_area,actor,state,evidence)
  VALUES ($1,'cell','sample','B','verified_clean','note')`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO exploration_nodes(exploration_id,kind,state,payload)
   VALUES ($1,'digest','active','{"body":"legacy draft"}')`, task.ExplorationID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`WITH channel AS (
    INSERT INTO notification_channels(name,kind) VALUES ('fixture','webhook') RETURNING id
  ), event AS (
    INSERT INTO notification_events(kind,finding_id,snapshot) VALUES ('finding_created',42,'{}') RETURNING id
  )
  INSERT INTO notification_deliveries(event_id,channel_id,state) SELECT event.id,channel.id,'pending' FROM event,channel`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`WITH job AS (
    INSERT INTO scheduled_jobs(name,cron_expr,goal_template) VALUES ('calendar','0 8 * * MON','fixture') RETURNING id
  )
  INSERT INTO scheduled_job_runs(job_id,task_id,status,resolved_findings) SELECT id,$1,'done',4 FROM job`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO agents(key,name,role,trigger_merge_mode) VALUES ('preserve_test','test','worker','none')`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`WITH lesson AS (
 INSERT INTO rsi_lessons(dedupe_key,kind,cue,action) VALUES('legacy','positive','old cue','legacy action') RETURNING id
 ), source AS (
 INSERT INTO findings(task_id,status,summary) VALUES($1,'confirmed','legacy finding') RETURNING id
 )
 INSERT INTO rsi_lesson_evidence(lesson_id,source_kind,source_id,detail)
 SELECT lesson.id,'finding',source.id,'legacy detail' FROM lesson,source`, task.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		d, err := Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		var valid bool
		err = d.QueryRow(`SELECT t.status='done' AND t.completed_at IS NOT NULL
   AND EXISTS(SELECT 1 FROM rsi_lesson_evidence WHERE detail='legacy detail' AND withdrawn_at IS NULL AND source_digest IS NULL)
   AND (SELECT count(*) FROM coverage_ledger WHERE task_id=t.id)=2
   AND (SELECT count(*) FROM coverage_ledger_history WHERE task_id=t.id)=4
   AND EXISTS(SELECT 1 FROM coverage_ledger WHERE task_id=t.id AND actor='A' AND evidence='newer')
   AND EXISTS(SELECT 1 FROM coverage_ledger WHERE task_id=t.id AND actor='B' AND evidence='current')
   AND EXISTS(SELECT 1 FROM coverage_frontier WHERE task_id=t.id AND actor='B' AND state='reported_clean')
   AND to_regclass('coverage_ledger_task_cell_uidx') IS NULL
   AND t.initialization_pending IS NULL AND t.initialization_attempt IS NULL
   AND EXISTS(SELECT 1 FROM notification_deliveries WHERE held AND state='skipped')
   AND EXISTS(SELECT 1 FROM agents WHERE key='preserve_test' AND trigger_merge_mode='none')
   AND EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='agents' AND column_name='trigger_merge_mode' AND column_default LIKE '%by_task%')
   AND EXISTS(SELECT 1 FROM scheduled_job_runs r JOIN scheduled_jobs j ON j.id=r.job_id
      WHERE r.task_id=t.id AND r.comparison_status='incomparable' AND r.resolved_findings=4
      AND NOT j.enabled AND j.last_status='invalid_interval')
   AND NOT EXISTS(SELECT 1 FROM sandbox_policy_leases WHERE task_id=t.id)
   AND NOT EXISTS(SELECT 1 FROM scheduler_deliveries)
   FROM tasks t WHERE t.id=$1`, task.ID).Scan(&valid)
		if err != nil || !valid {
			t.Fatalf("inconsistent upgrade: valid=%t err=%v", valid, err)
		}
		if block, _, err := d.TaskLessonBlock(t.Context(), task.ID, nil); err != nil || block != "" {
			t.Fatal("legacy evidence implicitly trusted", err)
		}
		es := d.Exploration(task.ExplorationID)
		if _, err := es.GoalRevisions(); err != nil {
			t.Fatal(err)
		}
		if a, err := es.ActiveDigests(); err != nil || len(a) != 0 {
			t.Fatal("legacy draft visible", err)
		}
	}
}
