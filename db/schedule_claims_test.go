package db

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestScheduleDurableClaimAndPhase(t *testing.T) {
	d, err := Open(scratchDSN(t, fmt.Sprintf("claims_%x", time.Now().UnixNano())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	const minutes = 60
	const step = minutes * time.Minute
	past := time.Now().UTC().Add(-170*step - 17*time.Minute).Truncate(time.Microsecond)
	makeJob := func() *ScheduledJob {
		j, err := d.CreateScheduledJob(&ScheduledJob{Name: "synthetic", Enabled: true, VerifyFunnel: true, GoalTemplate: "receipt only", IntervalMinutes: minutes, NextRunAt: &past})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	claim := func(j *ScheduledJob) *ScheduledJob {
		t.Helper()
		rows, err := d.ClaimDueScheduledJobs(10)
		if err != nil || len(rows) != 1 || rows[0].ID != j.ID {
			t.Fatalf("claim %v %d", err, len(rows))
		}
		return rows[0]
	}
	receipt := func(j *ScheduledJob, state string) *ScheduledJobRun {
		t.Helper()
		runs, err := d.ListScheduledJobRuns(j.ID, 10)
		if err != nil || len(runs) != 1 || runs[0].Status != state {
			t.Fatalf("expected one %s receipt %v %+v", state, err, runs)
		}
		return runs[0]
	}

	j := makeJob()
	var wg sync.WaitGroup
	winners := make(chan *ScheduledJob, 10)
	for range 10 {
		wg.Go(func() {
			rows, err := d.ClaimDueScheduledJobs(10)
			if err != nil {
				t.Error(err)
				return
			}
			for _, row := range rows {
				winners <- row
			}
		})
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 {
		t.Fatalf("claim count %d", len(winners))
	}
	c := <-winners
	r := receipt(j, "claimed")
	if r.ComparisonStatus != "reserved" || r.ScheduledFor == nil || !r.ScheduledFor.Equal(past.Add(170*step)) || r.SkippedIntervals != 170 || r.FinishedAt != nil || r.TaskID != nil {
		t.Fatalf("reservation lost its original phase: %+v", r)
	}
	if c.LastRunAt != nil || c.NextRunAt == nil || !c.NextRunAt.Equal(past.Add(171*step)) || r.ClaimedAt == nil || c.EligibleAfter == nil || !c.EligibleAfter.Equal(r.ClaimedAt.Add(step)) {
		t.Fatal("deadline shifted or actual spacing lost")
	}
	if err := d.ExpireScheduledClaims(t.Context()); err != nil {
		t.Fatal(err)
	}
	receipt(j, "claimed")
	fresh, err := d.GetScheduledJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteReviewedScheduledJob(fresh); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("reservation deleted %v", err)
	}
	if _, err := d.RecordScheduledLaunchError(fresh, errors.New("manual overwrite")); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("manual launch displaced a reservation %v", err)
	}
	if _, err := d.InitializeScheduler(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := receipt(j, "interrupted"); got.ID != r.ID || got.FinishedAt == nil || got.TaskID != nil {
		t.Fatal("startup recovery forged or replaced a receipt")
	}
	if _, err := d.RecordScheduledLaunchError(c, errors.New("late")); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("old claim %v", err)
	}
	if rows, err := d.ClaimDueScheduledJobs(1); err != nil || len(rows) > 0 {
		t.Fatalf("replayed missed slots %v", err)
	}

	j = makeJob()
	c = claim(j)
	edited, err := d.GetScheduledJob(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	edited.Enabled = false
	if _, err = d.UpdateScheduledJob(edited); err != nil {
		t.Fatal(err)
	}
	receipt(j, "interrupted")
	if _, err := d.CreateTaskWithOptions("fixture", c.GoalTemplate, TaskCreateOptions{Schedule: &ScheduledLaunch{Job: c}}); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("created task on disabled claim %v", err)
	}

	j = makeJob()
	c = claim(j)
	r = receipt(j, "claimed")
	failed, err := d.RecordScheduledLaunchError(c, errors.New("fixture failure"))
	if err != nil || failed.ID != r.ID || failed.ScheduledFor == nil || failed.FinishedAt == nil {
		t.Fatalf("failed receipt %v %+v", err, failed)
	}
	receipt(j, "error")
	if _, err := d.RecordScheduledLaunchError(c, errors.New("late")); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("double failure %v", err)
	}

	j = makeJob()
	c = claim(j)
	r = receipt(j, "claimed")
	launch := &ScheduledLaunch{Job: c}
	task, err := d.CreateTaskWithOptions("fixture", c.GoalTemplate, TaskCreateOptions{Schedule: launch})
	if err != nil || launch.Run == nil || launch.Run.ID != r.ID || launch.Run.TaskID == nil || *launch.Run.TaskID != task.ID {
		t.Fatalf("launch receipt %v %+v", err, launch.Run)
	}
	if _, err := d.InitializeScheduler(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if actual := receipt(j, "launched"); actual.ComparisonStatus != "pending" || actual.ScheduledFor == nil || !actual.ScheduledFor.Equal(*r.ScheduledFor) {
		t.Fatal("recovery overwrote active receipt")
	}
	if _, err := d.CreateTaskWithOptions("duplicate", c.GoalTemplate, TaskCreateOptions{Schedule: &ScheduledLaunch{Job: c}}); !errors.Is(err, ErrScheduleConflict) {
		t.Fatalf("duplicate task %v", err)
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM tasks`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("task rollback %d %v", count, err)
	}
}
