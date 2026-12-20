package db

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestTriggerHistoryAtomicCursorAndRestart(t *testing.T) {
	d := notifyTestDB(t)
	key := fmt.Sprintf("synthetic-trigger-%d", time.Now().UnixNano())
	tr, err := d.CreateTrigger(&AgentTrigger{AgentKey: key, Enabled: true, OnTaskCreate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTrigger(tr.ID)
	defer d.Exec("DELETE FROM scheduler_deliveries WHERE trigger_id=$1", tr.ID)
	defer d.Exec("DELETE FROM scheduler_state WHERE key=$1", key)
	if err := d.SetSchedState(key, "0"); err != nil {
		t.Fatal(err)
	}
	event := TriggerDelivery{TriggerID: tr.ID, AgentKey: key, Revision: tr.SubscriptionRevision, EventKind: "task_create", EventID: 1, TaskID: 1, Outcome: "unknown", Reason: "unconfirmed"}
	bad := event
	bad.EventID = 2
	bad.Outcome = "invalid"
	if _, ok, err := d.AdvanceTriggerCursor(key, "0", "2", []TriggerDelivery{event, bad}); err == nil || ok {
		t.Fatal("partial write allowed")
	}
	if prior, err := d.GetSchedState(key); err != nil || prior != "0" {
		t.Fatal("cursor advanced despite failed audit insert", prior, err)
	}
	if rows, err := d.ListTriggerDeliveries(key, 0, 5); err != nil || len(rows) != 0 {
		t.Fatal("audit write not rolled back", err)
	}
	// Competing scans see the same prior watermark, only one may hand off.
	var wg sync.WaitGroup
	winners := make(chan int64, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids, ok, err := d.AdvanceTriggerCursor(key, "0", "1", []TriggerDelivery{event})
			if err != nil {
				t.Error(err)
				return
			}
			if ok && len(ids) == 1 && ids[0] > 0 {
				winners <- ids[0]
			}
		}()
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatalf("handoffs=%d", len(winners))
	}
	id := <-winners
	// The process can stop here. A cursor rewind or a changed subscription must
	// never grant another handoff for the uncertain event.
	if err := d.UpdateTrigger(tr); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.TriggerDeliveryCurrent([]int64{id}); err != nil || ok {
		t.Fatal("stale subscription remained eligible", err)
	}
	updated, err := d.ListTriggersFor(key)
	if err != nil || len(updated) != 1 {
		t.Fatal(err)
	}
	event.Revision = updated[0].SubscriptionRevision
	if err := d.SetSchedState(key, "0"); err != nil {
		t.Fatal(err)
	}
	ids, ok, err := d.AdvanceTriggerCursor(key, "0", "1", []TriggerDelivery{event})
	if err != nil || !ok || len(ids) != 1 || ids[0] != 0 {
		t.Fatal("reservation reused after restart", ids, ok, err)
	}
	rows, err := d.ListTriggerDeliveries(key, 0, 5)
	if err != nil || len(rows) != 1 || rows[0].Outcome != "unknown" || rows[0].Revision != tr.SubscriptionRevision {
		t.Fatal("lost uncertain result", rows, err)
	}
	if err := d.FinishTriggerDeliveries([]int64{id}, "failed", "runtime_unavailable", 0); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishTriggerDeliveries([]int64{id}, "failed", "runtime_unavailable", 0); err != nil {
		t.Fatal("duplicate acknowledgement", err)
	}
	if err := d.FinishTriggerDeliveries([]int64{id}, "recorded", "conversation_input_recorded", 123); err == nil {
		t.Fatal("contradictory outcome changed final record")
	}
}

func TestTriggerHistoryIntervalAndMergedConfirmation(t *testing.T) {
	d := notifyTestDB(t)
	key := fmt.Sprintf("synthetic_interval_%d", time.Now().UnixNano())
	if _, err := d.Exec(`INSERT INTO agents(key,name,role) VALUES($1,'fixture','worker')`, key); err != nil {
		t.Fatal(err)
	}
	defer d.Exec("DELETE FROM agents WHERE key=$1", key)
	defer d.Exec("DELETE FROM conversations WHERE agent_key=$1", key)
	defer d.Exec("DELETE FROM scheduler_deliveries WHERE agent_key=$1", key)
	var ids []int64
	for range 2 {
		tr, err := d.CreateTrigger(&AgentTrigger{AgentKey: key, Enabled: true, IntervalSec: 300})
		if err != nil {
			t.Fatal(err)
		}
		defer d.DeleteTrigger(tr.ID)
		id, err := d.ReserveTriggerInterval(tr, time.Time{})
		if err != nil || id <= 0 {
			t.Fatal(err)
		}
		if again, err := d.ReserveTriggerInterval(tr, time.Time{}); err != nil || again != 0 {
			t.Fatal("interval fired twice", again, err)
		}
		ids = append(ids, id)
	}
	if err := d.FinishTriggerDeliveries([]int64{ids[0], -1}, "recorded", "conversation_input_recorded", 25); err == nil {
		t.Fatal("partial confirmation allowed")
	}
	if ok, err := d.TriggerDeliveryCurrent(ids); err != nil || !ok {
		t.Fatal("partial confirmation not rolled back", err)
	}
	if err := d.FinishTriggerDeliveries(ids, "recorded", "conversation_input_recorded", 25); err == nil {
		t.Fatal("unsupported receipt number was accepted without recording an input")
	}
	input := TriggerInput{AgentKey: key, DeliveryIDs: ids, Title: "sample", Summary: "text", Message: "text"}
	c, err := d.RecordTriggerInput(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.FinishTriggerDeliveries(ids, "recorded", "conversation_input_recorded", c.ID); err != nil {
		t.Fatal("idempotent receipt", err)
	}
	before := int64(0)
	for i := 1; i >= 0; i-- {
		rows, err := d.ListTriggerDeliveries(key, before, 1)
		if err != nil || len(rows) != 1 || rows[0].Outcome != "recorded" || rows[0].ID != ids[i] || rows[0].ConversationID == nil || *rows[0].ConversationID != c.ID || rows[0].InputActivityID == nil {
			t.Fatal("history page", rows, err)
		}
		before = rows[0].ID
	}
	if rows, err := d.ListTriggerDeliveries(key+"-other", 0, 50); err != nil || len(rows) != 0 {
		t.Fatal("history crossed agent boundary", err)
	}
}

func TestTriggerHistorySkipsOverdueIntervalAtStartup(t *testing.T) {
	d := notifyTestDB(t)
	key := fmt.Sprintf("skipped-interval-%d", time.Now().UnixNano())
	defer d.Exec("DELETE FROM scheduler_deliveries WHERE agent_key=$1", key)
	tr, err := d.CreateTrigger(&AgentTrigger{AgentKey: key, Enabled: true, IntervalSec: 30})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTrigger(tr.ID)
	if _, err := d.Exec("UPDATE agent_triggers SET last_fire=now()-interval '1 hour' WHERE id=$1", tr.ID); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListTriggersFor(key)
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	cutoff, err := d.InitializeScheduler(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := d.ReserveTriggerInterval(list[0], cutoff); err != nil || id != 0 {
		t.Fatal("replayed overdue interval", id, err)
	}
	rows, err := d.ListTriggerDeliveries(key, 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Outcome != "skipped" || rows[0].Reason != "before_scan_cutoff" {
		t.Fatal("missing startup audit record", rows, err)
	}
}
