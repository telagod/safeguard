package server

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestSchedulerHistoryNoReplayOnUnavailableRuntime(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { m.Close() })
	s := &Server{ctx: t.Context(), m: m} // No provider and no chat runtime.
	sc := newScheduler(s)
	key := fmt.Sprintf("synthetic-scheduler-%d", time.Now().UnixNano())
	trigger, err := m.pg.CreateTrigger(&db.AgentTrigger{AgentKey: key, Enabled: true, OnTaskCreate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer m.pg.DeleteTrigger(trigger.ID)
	defer m.pg.Exec("DELETE FROM scheduler_deliveries WHERE trigger_id=$1", trigger.ID)
	prior, err := m.pg.GetSchedState(schedKeyLastTaskCreate)
	if err != nil {
		t.Fatal(err)
	}
	if prior != "" {
		defer m.pg.SetSchedState(schedKeyLastTaskCreate, prior)
	} else {
		defer m.pg.Exec("DELETE FROM scheduler_state WHERE key=$1", schedKeyLastTaskCreate)
	}
	create := func() int64 {
		task, err := m.pg.CreateTaskWithOptions("fixture", "synthetic", db.TaskCreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.pg.DeleteTask(task.ID) })
		return task.ID
	}
	state := func(v string) {
		if err := m.pg.SetSchedState(schedKeyLastTaskCreate, v); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id int64, outcome, reason string) {
		t.Helper()
		rows, err := m.pg.ListTriggerDeliveries(key, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, r := range rows {
			if r.EventID != id {
				continue
			}
			count++
			if r.Outcome != outcome || r.Reason != reason {
				t.Fatalf("unexpected result %s %s", r.Outcome, r.Reason)
			}
		}
		if (outcome == "" && count != 0) || (outcome != "" && count != 1) {
			t.Fatalf("history count=%d for event %d", count, id)
		}
	}
	old := create()
	state(strconv.FormatInt(old-1, 10))
	sc.init()
	if !sc.ready {
		t.Fatal("initialization failed")
	}
	current := create()
	enabled := []*db.AgentTrigger{trigger}
	sc.fireTaskCreates(enabled)
	check(old, "skipped", "before_scan_cutoff")
	check(current, "failed", "runtime_unavailable")
	offline := create()
	sc = newScheduler(s)
	sc.init()
	sc.fireTaskCreates(enabled)
	check(offline, "skipped", "before_scan_cutoff")
	check(current, "failed", "runtime_unavailable")
	trigger.Enabled = false
	if err := m.pg.UpdateTrigger(trigger); err != nil {
		t.Fatal(err)
	}
	disabled := create()
	sc.fireTaskCreates(nil)
	check(disabled, "", "")
	during := create()
	trigger.Enabled = true
	if err := m.pg.UpdateTrigger(trigger); err != db.ErrTriggerChanged {
		t.Fatalf("stale trigger reactivated: %v", err)
	}
	if err := m.pg.DeleteReviewedTrigger(trigger.ID, trigger.SubscriptionRevision); err != db.ErrTriggerChanged {
		t.Fatalf("stale trigger deleted: %v", err)
	}
	changed, err := m.pg.ListTriggersFor(key)
	if err != nil || len(changed) != 1 || changed[0].Enabled {
		t.Fatalf("read disabled trigger after conflict %v", err)
	}
	trigger = changed[0]
	trigger.Enabled = true
	if err := m.pg.UpdateTrigger(trigger); err != nil {
		t.Fatal(err)
	}
	enabled, err = m.pg.ListTriggersFor(key)
	if err != nil {
		t.Fatal(err)
	}
	sc.fireTaskCreates(enabled)
	check(during, "skipped", "before_subscription")
	state("invalid")
	missing := create()
	sc.fireTaskCreates(enabled)
	if sc.ready {
		t.Fatal("malformed cursor was accepted")
	}
	check(missing, "", "")
	state(strconv.FormatInt(during, 10))
	sc.init()
	sc.fireTaskCreates(enabled)
	check(missing, "skipped", "before_scan_cutoff")
}

func TestSchedulerHistoryMergePreservesAuditIDs(t *testing.T) {
	first := triggeredRun{agentKey: "fixture", taskID: 1, sourceTaskIDs: []int64{1}, mergeable: true, deliveryIDs: []int64{12}}
	second := first
	second.deliveryIDs = []int64{13}
	merged := mergeTriggeredRuns([]triggeredRun{first, second})
	if len(merged.deliveryIDs) != 2 || merged.deliveryIDs[0] != 12 || merged.deliveryIDs[1] != 13 {
		t.Fatal("missing audit records after merge")
	}
}
