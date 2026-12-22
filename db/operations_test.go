package db

import (
	"testing"
	"time"
)

func TestBatchOperationsAndPlans(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	key := "test-op-" + time.Now().Format("20060102150405.000000000")
	op, err := d.CreateBatchOperation(&BatchOperation{
		Actor: "test-actor", Entity: "conversations", Action: "archive",
		Scope: []byte(`{"mode":"ids","ids":["1"]}`), IdempotencyKey: key, Total: 1, Undoable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM batch_operations WHERE id=$1`, op.ID) })
	if op.Status != "queued" || op.Total != 1 {
		t.Fatalf("op = %+v", op)
	}
	again, err := d.CreateBatchOperation(&BatchOperation{
		Actor: "test-actor", Entity: "conversations", Action: "archive",
		Scope: []byte(`{}`), IdempotencyKey: key, Total: 1,
	})
	if err != nil || again == nil || again.ID != op.ID {
		t.Fatalf("idempotency failed: %+v err=%v", again, err)
	}
	if err := d.AddBatchOperationItems(op.ID, []BatchOperationItem{{EntityID: "1", EntityLabel: "one"}}); err != nil {
		t.Fatal(err)
	}
	items, err := d.ListBatchOperationItems(op.ID, "", 0, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %+v err=%v", items, err)
	}
	if err := d.UpdateBatchOperationItem(items[0].ID, "failed", "boom", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n, err := d.ResetFailedBatchOperationItems(op.ID); err != nil || n != 1 {
		t.Fatalf("reset failed = %d err=%v", n, err)
	}
	if err := d.MarkBatchOperationRunning(op.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateBatchOperationProgress(op.ID, 1, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishBatchOperation(op.ID, "completed", "", []byte(`{"ok":true}`), true, nil); err != nil {
		t.Fatal(err)
	}
	done, err := d.GetBatchOperation(op.ID)
	if err != nil || done == nil || done.Status != "completed" || done.Succeeded != 1 {
		t.Fatalf("done = %+v err=%v", done, err)
	}

	token := "plan-" + time.Now().Format("20060102150405.000000000")
	plan, err := d.CreateBatchPlan(&BatchPlan{
		Actor: "test-actor", Utterance: "archive stale", Entity: "conversations", Action: "archive",
		Filter: []byte(`{"view":"active"}`), Params: []byte(`{}`), Explanation: "test", Risk: "low",
		EstimatedCount: 3, Token: token, ExpiresAt: time.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM batch_plans WHERE id=$1`, plan.ID) })
	gotPlan, err := d.GetBatchPlanByToken(token)
	if err != nil || gotPlan == nil || gotPlan.EstimatedCount != 3 {
		t.Fatalf("plan = %+v err=%v", gotPlan, err)
	}
	if err := d.MarkBatchPlanUsed(plan.ID); err != nil {
		t.Fatal(err)
	}
	used, _ := d.GetBatchPlanByToken(token)
	if used == nil || used.UsedAt == nil {
		t.Fatalf("plan not marked used: %+v", used)
	}
}
