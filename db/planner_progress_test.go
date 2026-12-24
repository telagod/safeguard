package db

import (
	"testing"
	"time"
)

func TestPlanningProgressWaitValidationAndRestart(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("isolated wait validation", "unfinished comparison", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	s := d.Exploration(task.ExplorationID)
	if _, err = s.AddGoal(map[string]any{"text": "unfinished comparison"}, "fixture"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	due := now.Add(time.Hour)
	intent, err := s.AddIntent(map[string]any{"summary": "future observation", "not_before": due.Format(time.RFC3339)}, 0, nil, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.ValidatePlanningWait(t.Context(), []int64{intent}, "requires future observation", now)
	if err != nil || !next.After(now) {
		t.Fatal(next, err)
	}
	for _, ids := range [][]int64{nil, {intent, intent}, {-1}, {999999999}} {
		if _, err = s.ValidatePlanningWait(t.Context(), ids, "waiting", now); err == nil {
			t.Fatal("accepted invalid references", ids)
		}
	}
	if _, err = s.ValidatePlanningWait(t.Context(), []int64{intent}, "waiting", due.Add(time.Second)); err == nil {
		t.Fatal("due work cannot justify waiting")
	}
	_, err = d.Exec(`UPDATE exploration_nodes SET payload=jsonb_set(payload,'{not_before_unix}',to_jsonb((payload->>'not_before_unix')::text)) WHERE id=$1`, intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ValidatePlanningWait(t.Context(), []int64{intent}, "waiting", now); err == nil {
		t.Fatal("string encoded due time cannot be claimed and must not justify waiting")
	}
	snap, err := s.PlanningSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err = s.SavePlanningProgress(t.Context(), snap, "stalled", "empty", &next); err != nil {
			t.Fatal(err)
		}
	}
	reopened := d.Exploration(task.ExplorationID)
	status, err := reopened.PlanningProgress(t.Context())
	if err != nil || status.State != "needs_attention" || status.Failures != 3 {
		t.Fatal(status, err)
	}
	if _, err = reopened.AppendActivity(Activity{Worker: "planner", Kind: "text", Summary: "another empty response"}); err != nil {
		t.Fatal(err)
	}
	allowed, err := reopened.PlanningAllowed(t.Context(), now.Add(24*time.Hour))
	if err != nil || allowed {
		t.Fatal("activity must not reset recovery", allowed, err)
	}
	if err = reopened.UpdateGoalPayload(mustPlanningGoal(t, d, task.ExplorationID), "updated user goal", ""); err != nil {
		t.Fatal(err)
	}
	allowed, err = reopened.PlanningAllowed(t.Context(), now)
	if err != nil || !allowed {
		t.Fatal("goal edit must reopen recovery", allowed, err)
	}
}
func mustPlanningGoal(t *testing.T, d *DB, exp int64) int64 {
	t.Helper()
	var id int64
	if err := d.QueryRow(`SELECT id FROM exploration_nodes WHERE exploration_id=$1 AND kind='goal'`, exp).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// A task parked on an operator-blocked fact has no concrete due time, so the
// wait must be rechecked on a growing interval instead of every 10 minutes.
func TestPlanningWaitBackoffOnRepeatedWait(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("wait backoff", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	s := d.Exploration(task.ExplorationID)
	if _, err = s.AddGoal(map[string]any{"text": "fixture goal"}, "fixture"); err != nil {
		t.Fatal(err)
	}
	blocked, err := s.AddNode("fact", map[string]any{
		"summary": "fixture unavailable", "outcome": "blocked",
		"evidence": "operator has not supplied the fixture", "revisit_condition": "operator supplies it",
	}, 0, "confirmed", "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i, want := range []time.Duration{PlanningWaitBase, 30 * time.Minute, time.Hour, 3 * time.Hour, PlanningWaitMaxDelay} {
		snap, err := s.PlanningSnapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		next, err := s.ValidatePlanningWait(t.Context(), []int64{blocked}, "waiting for operator", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SavePlanningProgress(t.Context(), snap, "waiting", "waiting for operator", &next); err != nil {
			t.Fatal(err)
		}
		state, err := s.PlanningProgress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := state.NextCheck.Sub(time.Now())
		if got < want-2*time.Minute || got > want+time.Minute {
			t.Fatalf("round %d: next check in %v, want about %v", i+1, got, want)
		}
		now = now.Add(want)
	}
}

// A wait with a real scheduled prerequisite keeps that due time, so the task
// wakes when the work is actually due instead of waiting out a backoff.
func TestPlanningWaitHonorsScheduledDueTime(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("wait due", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	s := d.Exploration(task.ExplorationID)
	if _, err = s.AddGoal(map[string]any{"text": "fixture goal"}, "fixture"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	due := now.Add(45 * time.Minute)
	intent, err := s.AddIntent(map[string]any{"summary": "scheduled work", "not_before": due.Format(time.RFC3339)}, 0, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.ValidatePlanningWait(t.Context(), []int64{intent}, "waiting for scheduled work", now)
	if err != nil || next.Sub(due) > time.Second || due.Sub(next) > time.Second {
		t.Fatalf("wait lost the scheduled due time: next=%v due=%v err=%v", next, due, err)
	}
}
