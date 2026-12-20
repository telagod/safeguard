package db

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

// Two writers allocate IDs in one order and commit in the other. Even after
// the cursor has advanced, the lower ID must have one final skip and must not
// authorize any input. This uses a fresh database to avoid touching other jobs.
func TestTriggerAuditLateCommitHasNoHandoff(t *testing.T) {
	d, err := Open(scratchDSN(t, fmt.Sprintf("late_%x", time.Now().UnixNano())))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := t.Context()
	if _, err := d.InitializeScheduler(ctx, true); err != nil {
		t.Fatal(err)
	}
	sub, err := d.CreateTrigger(&AgentTrigger{AgentKey: "synthetic_late", OnTaskCreate: true, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var late int64
	if err := tx.QueryRow(`WITH exp AS (INSERT INTO explorations(description,goal) VALUES('first','data') RETURNING id)
 INSERT INTO tasks(name,description,goal,exploration_id) SELECT 'first','first','data',id FROM exp RETURNING id`).Scan(&late); err != nil {
		t.Fatal(err)
	}
	early, err := d.CreateTaskWithOptions("second", "data", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.NewTasksSince(0)
	if err != nil || len(rows) != 1 || rows[0].TaskID != early.ID || late >= early.ID {
		t.Fatal("missing out-of-order fixture", rows, err)
	}
	next := strconv.FormatInt(early.ID, 10)
	event := TriggerDelivery{AgentKey: sub.AgentKey, TriggerID: sub.ID, Revision: sub.SubscriptionRevision, EventKind: "task_create", TaskID: early.ID, EventID: early.ID, Outcome: "unknown"}
	ids, won, err := d.AdvanceTriggerCursor("last_taskcreate_id", "0", next, []TriggerDelivery{event})
	if err != nil || !won || len(ids) != 1 || ids[0] == 0 {
		t.Fatal("ordinary claim", ids, won, err)
	}
	if count, err := d.ReconcileTriggerSources(ctx); err != nil || count != 0 {
		t.Fatal("normal scan was counted as late", count, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if events, err := d.NewTasksSince(early.ID); err != nil || len(events) != 0 {
		t.Fatal(events, err)
	}
	// A failed audit transaction must retain the original marker.
	if _, err := d.Exec(`ALTER TABLE scheduler_deliveries ADD CONSTRAINT reject_gap CHECK(reason<>'cursor_passed')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ReconcileTriggerSources(ctx); err == nil {
		t.Fatal("audit failure was swallowed")
	}
	if _, err := d.Exec(`ALTER TABLE scheduler_deliveries DROP CONSTRAINT reject_gap`); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []int64{1, 0, 0} {
		if count, err := d.ReconcileTriggerSources(ctx); err != nil || count != expected {
			t.Fatalf("audit count %d want %d: %v", count, expected, err)
		}
	}
	history, err := d.ListTriggerDeliveries(sub.AgentKey, 0, 10)
	if err != nil || len(history) != 2 {
		t.Fatal(history, err)
	}
	gap := history[0]
	if gap.EventID != late || gap.Outcome != "skipped" || gap.Reason != "cursor_passed" || gap.InputActivityID != nil || gap.ConversationID != nil || history[1].ID != ids[0] || history[1].Reason != "awaiting_input" {
		t.Fatalf("incorrect gap %+v", history)
	}
	if ok, err := d.TriggerDeliveryCurrent([]int64{gap.ID}); err != nil || ok {
		t.Fatal("gap became an input", err)
	}
	if cur, err := d.GetSchedState("last_taskcreate_id"); err != nil || cur != next {
		t.Fatal("watermark changed", cur, err)
	}
	if _, won, err := d.AdvanceTriggerCursor("last_taskcreate_id", "0", next, []TriggerDelivery{event}); err != nil || won {
		t.Fatal("recovered an old cursor", err)
	}
}

func TestTriggerSourceMarksRespectSubscriptions(t *testing.T) {
	d, err := Open(scratchDSN(t, fmt.Sprintf("sources_%x", time.Now().UnixNano())))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTaskWithOptions("fixture", "data", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := d.CreateTrigger(&AgentTrigger{AgentKey: "synthetic_sources", OnAssetDrift: true, OnFinding: true, OnToolCall: true, ToolNames: []string{"Fixture", "report_finding"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO agent_triggers(agent_key,enabled,on_tool_call,tool_names) VALUES('invalid_fixture',true,true,'[')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO activity(exploration_id,kind,tool,is_error) VALUES
 ($1,'tool_result','fixture',false),($1,'tool_result','other',false),($1,'tool_result','report_finding',true),($1,'tool_use','fixture',false)`, task.ExplorationID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO exploration_nodes(exploration_id,kind,state) VALUES($1,'finding','confirmed'),($1,'goal','open')`, task.ExplorationID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO asset_drift_events(drift_kind) VALUES('new_asset')`); err != nil {
		t.Fatal(err)
	}
	var marks int
	if err := d.QueryRow(`SELECT COUNT(*) FROM scheduler_source_marks WHERE trigger_id=$1 OR agent_key='invalid_fixture'`, sub.ID).Scan(&marks); err != nil || marks != 3 {
		t.Fatal("wrong subscription marks", marks, err)
	}
	sub.Enabled = false
	if err := d.UpdateTrigger(sub); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO asset_drift_events(drift_kind) VALUES('new_asset')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.InitializeScheduler(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ReconcileTriggerSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ListTriggerDeliveries(sub.AgentKey, 0, 10)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		if r.Outcome != "skipped" || r.Reason != "subscription_changed" || r.Revision != sub.SubscriptionRevision {
			t.Fatal(r)
		}
		got[r.EventKind] = true
	}
	if !got["finding"] || !got["tool_call"] || !got["asset_drift"] {
		t.Fatal(got)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM scheduler_source_marks WHERE trigger_id=$1`, sub.ID).Scan(&marks); err != nil || marks != 0 {
		t.Fatal("marks were retained", marks, err)
	}
}
