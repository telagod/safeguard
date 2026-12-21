package db

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func scheduleFixtureDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func scheduleFixtureRun(t *testing.T, d *DB, jobID int64) (*ScheduledJob, *ScheduledJobRun) {
	t.Helper()
	var job *ScheduledJob
	var err error
	if jobID == 0 {
		job, err = d.CreateScheduledJob(&ScheduledJob{Name: "receipt fixture", GoalTemplate: "compare", IntervalMinutes: 60})
	} else {
		job, err = d.GetScheduledJob(jobID)
	}
	if err != nil || job == nil {
		t.Fatalf("fixture job: %v", err)
	}
	if jobID == 0 {
		t.Cleanup(func() { _, _ = d.Exec("DELETE FROM scheduled_jobs WHERE id=$1", job.ID) })
	}
	launch := &ScheduledLaunch{Job: job}
	task, err := d.CreateTaskWithOptions("receipt fixture", job.GoalTemplate, TaskCreateOptions{Schedule: launch})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(task.ID, false, true) })
	return job, launch.Run
}

func TestScheduleIntervalContract(t *testing.T) {
	for _, tc := range []struct {
		expr           string
		explicit, want int
	}{
		{"", 1, 1}, {"", 525600, 525600}, {"", -1, 0}, {"", 525601, 0}, {"", 0, 0},
		{"*/15 * * * *", 0, 15}, {"0 * * * *", 60, 60}, {"0 */6 * * *", 0, 360},
		{"0 */6 * * *", 1440, 0}, {"0 */6 * * 1", 0, 0}, {"*/7 * * * *", 0, 0},
		{"0 0 * * 1", 1440, 0}, {"*/-5 * * * *", 0, 0}, {"*/15 1 * * *", 0, 0},
		{"0 */9999999999999999999999 * * *", 0, 0}, {"@daily", 0, 0},
	} {
		if got := ResolveIntervalMinutes(tc.expr, tc.explicit); got != tc.want {
			t.Errorf("%+v got %d", tc, got)
		}
	}
}

func TestScheduleFindingIdentityAndNoImplicitRepair(t *testing.T) {
	item := func(id, asset int64, status string) DiffFindingItem {
		return DiffFindingItem{ID: id, Name: "same", VulnClass: "sample", Status: status, AssetIDs: []int64{asset}}
	}
	prev := []DiffFindingItem{item(1, 11, "confirmed"), item(2, 22, "pending"), item(3, 22, "pending"), item(4, 33, "fixed")}
	cur := []DiffFindingItem{item(5, 44, "pending"), item(6, 22, "fixed"), item(7, 22, "pending")}
	id := int64(1)
	diff := findingDelta(&id, 2, prev, cur)
	if len(diff.New) != 1 || diff.New[0].ID != 5 || len(diff.Persisting) != 1 || diff.Persisting[0].ID != 7 || len(diff.Resolved) != 1 || diff.Resolved[0].ID != 6 || len(diff.NoLongerObserved) != 1 || diff.NoLongerObserved[0].ID != 1 {
		t.Fatalf("bad identity match %+v", diff)
	}
	diff = findingDelta(&id, 2, prev, nil)
	if len(diff.NoLongerObserved) != 3 || len(diff.Resolved) > 0 {
		t.Fatalf("empty run invented a repair: %+v", diff)
	}
}

func TestScheduleReceiptsAndScope(t *testing.T) {
	d := scheduleFixtureDB(t)
	job, err := d.CreateScheduledJob(&ScheduledJob{Name: "review", GoalTemplate: "compare", Enabled: true, IntervalMinutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec("DELETE FROM scheduled_jobs WHERE id=$1", job.ID) })
	stale := *job
	job.IntervalMinutes = 45
	job, err = d.UpdateScheduledJob(job)
	if err != nil {
		t.Fatal(err)
	}
	if job.NextRunAt == nil || time.Until(*job.NextRunAt) < 44*time.Minute || time.Until(*job.NextRunAt) > 46*time.Minute {
		t.Fatalf("next %v", job.NextRunAt)
	}
	if _, err := d.UpdateScheduledJob(&stale); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	launch := func() *Task {
		t.Helper()
		j, err := d.GetScheduledJob(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		receipt := &ScheduledLaunch{Job: j}
		task, err := d.CreateTaskWithOptions("report", j.GoalTemplate, TaskCreateOptions{Schedule: receipt})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
		if receipt.Run == nil || receipt.Run.Status != "launched" || receipt.Run.FinishedAt != nil || receipt.Run.FindingDiff != nil {
			t.Fatalf("receipt %+v", receipt.Run)
		}
		return task
	}
	check := func(want string) *ScheduledJobRun {
		t.Helper()
		runs, err := d.ListScheduledJobRuns(job.ID, 5)
		if err != nil || len(runs) == 0 {
			t.Fatalf("list: %v", err)
		}
		r := runs[0]
		if r.ComparisonStatus != want || r.ResolvedFindings != 0 || ((want == "pending") != (r.FinishedAt == nil)) {
			t.Fatalf("want %s, got %+v", want, r)
		}
		return r
	}
	set := func(task *Task, s string) {
		t.Helper()
		if err := d.SetStatus(task.ID, s); err != nil {
			t.Fatal(err)
		}
	}
	first := launch()
	if _, err = d.Exec(`INSERT INTO findings(task_id,name) values ($1,'one'),($1,'two')`, first.ID); err != nil {
		t.Fatal(err)
	}
	check("pending")
	j, err := d.GetScheduledJob(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	collision := &ScheduledLaunch{Job: j}
	if _, err := d.CreateTaskWithOptions("schedule-duplicate", j.GoalTemplate, TaskCreateOptions{Schedule: collision}); !errors.Is(err, ErrScheduleConflict) || collision.Run != nil {
		t.Fatalf("overlap err=%v", err)
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM tasks WHERE description='schedule-duplicate'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan %d %v", count, err)
	}
	set(first, "running")
	check("pending")
	set(first, "done")
	check("baseline")
	if _, err = d.Exec(`DELETE FROM findings WHERE task_id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	second := launch()
	check("pending")
	set(second, "failed")
	check("error")
	third := launch()
	check("pending")
	set(third, "done")
	if r := check("compared"); r.NoLongerObserved != 2 || r.FindingDiff == nil || r.FindingDiff.PrevTaskID == nil || *r.FindingDiff.PrevTaskID != first.ID {
		t.Fatalf("lost immutable baseline: %+v", r)
	}
	fourth := launch()
	if _, err := d.Assets().AddOperatorScope(fourth.ID, "subdomain", "unit.invalid", "review"); err != nil {
		t.Fatal(err)
	}
	set(fourth, "done")
	if r := check("incomparable"); r.FindingDiff != nil {
		t.Fatalf("scope mismatch got diff: %+v", r)
	}
	fifth := launch()
	if err := d.DeleteTask(fifth.ID); err != nil {
		t.Fatal(err)
	}
	check("error")
}

func TestScheduleSweepLooksPastParkedTasks(t *testing.T) {
	d := scheduleFixtureDB(t)
	var parkedIDs []int64
	for i := range 100 {
		_, r := scheduleFixtureRun(t, d, 0)
		parkedIDs = append(parkedIDs, r.ID)
		if _, err := d.Exec(`UPDATE tasks SET status='running',paused=$2,queued=NOT $2 WHERE id=$1`, *r.TaskID, i%2 == 0); err != nil {
			t.Fatal(err)
		}
	}
	j, r := scheduleFixtureRun(t, d, 0)
	if err := d.SetStatus(*r.TaskID, "done"); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleScheduledRuns(0); err != nil {
		t.Fatal(err)
	}
	// Read the stored state directly. Reading this job's history would
	// perform another, targeted sweep and hide the global starvation bug.
	var parked int
	if err := d.QueryRow(`SELECT count(*) FROM scheduled_job_runs WHERE id=ANY($1::bigint[])
 AND comparison_status='pending' AND status='launched' AND finished_at IS NULL AND comparison_checked_at IS NULL`, parkedIDs).Scan(&parked); err != nil || parked != 100 {
		t.Fatalf("parked receipts changed, remaining=%d: %v", parked, err)
	}
	jobs, err := d.ListScheduledJobs()
	if err != nil {
		t.Fatal(err)
	}
	var saved *ScheduledJob
	for _, item := range jobs {
		if item.ID == j.ID {
			saved = item
		}
	}
	if saved == nil || saved.LastStatus != "completed" || saved.NextRunAt == nil || !saved.NextRunAt.Equal(*j.NextRunAt) {
		t.Fatalf("late job was starved or rescheduled: %+v", saved)
	}

	// If every row in one batch fails decoding, the next sweep must still
	// reach jobs behind those rows. Never settle the failures as successes.
	if _, err := d.Exec(`INSERT INTO findings(task_id,name,asset_ids)
 SELECT task_id,'broken fixture','{}'::jsonb FROM scheduled_job_runs WHERE id=ANY($1::bigint[])`, parkedIDs); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE tasks SET status='done',paused=false,queued=false,completed_at=now()
 WHERE id IN (SELECT task_id FROM scheduled_job_runs WHERE id=ANY($1::bigint[]))`, parkedIDs); err != nil {
		t.Fatal(err)
	}
	late, next := scheduleFixtureRun(t, d, 0)
	if err := d.SetStatus(*next.TaskID, "done"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := d.SettleScheduledRuns(0); err == nil {
			t.Fatal("unreadable receipts were discarded")
		}
	}
	if saved, err := d.GetScheduledJob(late.ID); err != nil || saved.LastStatus != "completed" {
		t.Fatalf("broken batch blocked the next job: %+v %v", saved, err)
	}
}

func TestScheduleSweepSettlesNeedsAttentionTask(t *testing.T) {
	d := scheduleFixtureDB(t)
	j, r := scheduleFixtureRun(t, d, 0)
	if _, err := d.Exec(`INSERT INTO planner_progress(exploration_id,state,reason,fingerprint,failures)
 SELECT exploration_id,'needs_attention','planning made no dispatchable progress','fp',3 FROM tasks WHERE id=$1
 ON CONFLICT (exploration_id) DO UPDATE SET state='needs_attention',failures=3`, *r.TaskID); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleScheduledRuns(j.ID); err != nil {
		t.Fatal(err)
	}
	var status, comparison, note string
	if err := d.QueryRow(`SELECT status,comparison_status,error_text FROM scheduled_job_runs WHERE id=$1`, r.ID).
		Scan(&status, &comparison, &note); err != nil {
		t.Fatal(err)
	}
	if status != "incomparable" || comparison != "incomparable" || !strings.Contains(note, "needs attention") {
		t.Fatalf("needs_attention receipt = %s/%s %q", status, comparison, note)
	}
	// The stuck sweep no longer blocks the next interval.
	_, next := scheduleFixtureRun(t, d, j.ID)
	if next == nil || next.TaskID == nil {
		t.Fatal("next sweep did not launch after the stuck receipt settled")
	}
}

func TestScheduleFirstTerminalSurvivesReopen(t *testing.T) {
	d := scheduleFixtureDB(t)
	for _, original := range []string{"timeout", "failed", "done"} {
		t.Run(original, func(t *testing.T) {
			j, r := scheduleFixtureRun(t, d, 0)
			var finished time.Time
			if err := d.QueryRow(`UPDATE tasks SET status=$2,completed_at=clock_timestamp() WHERE id=$1 RETURNING completed_at`,
				*r.TaskID, original).Scan(&finished); err != nil {
				t.Fatal(err)
			}
			for _, status := range []string{"running", "failed", "running", "done"} {
				if err := d.SetStatus(*r.TaskID, status); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := d.Exec(`INSERT INTO findings(task_id,name) VALUES ($1,'later fixture')`, *r.TaskID); err != nil {
				t.Fatal(err)
			}
			runs, err := d.ListScheduledJobRuns(j.ID, 2)
			if err != nil || len(runs) != 1 {
				t.Fatalf("receipts: %v", err)
			}
			got := runs[0]
			if got.FinishedAt == nil || !got.FinishedAt.Equal(finished) || got.FindingDiff != nil {
				t.Fatalf("later execution replaced original outcome: %+v", got)
			}
			if original == "done" {
				if got.ComparisonStatus != "incomparable" || !strings.Contains(got.ErrorText, "completed") {
					t.Fatalf("unfrozen completion became comparable: %+v", got)
				}
			} else if got.ComparisonStatus != "error" || got.ErrorText != "task "+original {
				t.Fatalf("original %s lost: %+v", original, got)
			}
			_, next := scheduleFixtureRun(t, d, j.ID)
			if err := d.SetStatus(*next.TaskID, "done"); err != nil {
				t.Fatal(err)
			}
			if err := d.settleScheduledRun(j.ID, r.ID); err != nil {
				t.Fatal(err)
			}
			if current, err := d.GetScheduledJob(j.ID); err != nil || current.LastStatus != "launched" {
				t.Fatal("stale sweep consumed a newer receipt")
			}
			if runs, err := d.ListScheduledJobRuns(j.ID, 1); err != nil || len(runs) != 1 || runs[0].ComparisonStatus != "baseline" {
				t.Fatalf("later observations contaminated baseline: %+v %v", runs, err)
			}
		})
	}
}

func TestScheduleSweepSkipsUncommittedReopen(t *testing.T) {
	d := scheduleFixtureDB(t)
	j, r := scheduleFixtureRun(t, d, 0)
	if err := d.SetStatus(*r.TaskID, "timeout"); err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tasks SET status='running',completed_at=NULL WHERE id=$1`, *r.TaskID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.SettleScheduledRuns(j.ID) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		_ = tx.Rollback()
		<-done
		t.Fatal("sweep waited for the re-opening task")
	}
	if current, err := d.GetScheduledJob(j.ID); err != nil || current.LastStatus != "launched" {
		t.Fatal("uncommitted reopen changed the job")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if runs, err := d.ListScheduledJobRuns(j.ID, 1); err != nil || len(runs) != 1 || runs[0].ErrorText != "task timeout" {
		t.Fatalf("committed original timeout lost: %+v %v", runs, err)
	}
}

func TestScheduleUnreadableObservationsStayPending(t *testing.T) {
	d := scheduleFixtureDB(t)
	j, first := scheduleFixtureRun(t, d, 0)
	if _, err := d.Exec(`INSERT INTO findings(task_id,name,asset_ids) VALUES ($1,'fixture','{}'::jsonb)`, *first.TaskID); err != nil {
		t.Fatal(err)
	}
	unreadable := func(run *ScheduledJobRun) {
		t.Helper()
		if err := d.SetStatus(*run.TaskID, "done"); err != nil {
			t.Fatal(err)
		}
		if err := d.SettleScheduledRuns(j.ID); err == nil {
			t.Fatal("discarded an observation error")
		}
		var pending bool
		if err := d.QueryRow(`SELECT comparison_status='pending' AND finished_at IS NULL AND observations IS NULL
 FROM scheduled_job_runs WHERE id=$1`, run.ID).Scan(&pending); err != nil || !pending {
			t.Fatalf("failed read cleared the overlap guard: %v", err)
		}
	}
	unreadable(first)
	if _, err := d.Exec(`UPDATE findings SET asset_ids='[]'::jsonb WHERE task_id=$1`, *first.TaskID); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleScheduledRuns(j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE scheduled_job_runs SET observations='{}'::jsonb WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	_, second := scheduleFixtureRun(t, d, j.ID)
	unreadable(second)
}

func TestScheduleDeletePreservesPendingAndEditedJobs(t *testing.T) {
	d := scheduleFixtureDB(t)
	job, err := d.CreateScheduledJob(&ScheduledJob{Name: "review", GoalTemplate: "compare", IntervalMinutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM scheduled_jobs WHERE id=$1`, job.ID) })
	old := *job
	job.Name = "changed"
	job, err = d.UpdateScheduledJob(job)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteReviewedScheduledJob(&old); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("stale delete: %v", err)
	}
	_, run := scheduleFixtureRun(t, d, job.ID)
	if err := d.DeleteScheduledJob(job.ID); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("pending delete: %v", err)
	}
	if _, err := d.Exec(`UPDATE scheduled_job_runs SET comparison_status='incomparable' WHERE id=$1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteScheduledJob(job.ID); err != nil {
		t.Fatal(err)
	}
	if final, err := d.GetScheduledJob(job.ID); err != nil || final != nil {
		t.Fatal("completed schedule could not be removed")
	}
}
