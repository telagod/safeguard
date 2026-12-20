package db

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func triggerInputFixture(t *testing.T, d *DB) (TriggerInput, *AgentTrigger) {
	t.Helper()
	key := fmt.Sprintf("atomic_input_%d", time.Now().UnixNano())
	if _, err := d.Exec("INSERT INTO agents(key,name,role) VALUES($1,'fixture','worker')", key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec("DELETE FROM conversations WHERE agent_key=$1", key)
		_, _ = d.Exec("DELETE FROM scheduler_deliveries WHERE agent_key=$1", key)
		_, _ = d.Exec("DELETE FROM agent_triggers WHERE agent_key=$1", key)
		_, _ = d.Exec("DELETE FROM agents WHERE key=$1", key)
	})
	tr, err := d.CreateTrigger(&AgentTrigger{AgentKey: key, Enabled: true, IntervalSec: 600})
	if err != nil {
		t.Fatal(err)
	}
	id, err := d.ReserveTriggerInterval(tr, time.Time{})
	if err != nil || id <= 0 {
		t.Fatal(id, err)
	}
	return TriggerInput{AgentKey: key, DeliveryIDs: []int64{id}, Title: "fixture", Summary: "sample", Message: "plain input"}, tr
}
func TestTriggerInputSingleDurableReceipt(t *testing.T) {
	d := notifyTestDB(t)
	input, _ := triggerInputFixture(t, d)
	var winners atomic.Int64
	var group sync.WaitGroup
	for range 10 {
		group.Add(1)
		go func() {
			defer group.Done()
			c, err := d.RecordTriggerInput(t.Context(), input)
			switch {
			case err == nil && c != nil:
				winners.Add(1)
			case errors.Is(err, ErrTriggerInputConflict):
			default:
				t.Errorf("record: %v", err)
			}
		}()
	}
	group.Wait()
	if winners.Load() != 1 {
		t.Fatalf("accepted %d inputs", winners.Load())
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM conversations WHERE agent_key=$1`, input.AgentKey).Scan(&count); err != nil || count != 1 {
		t.Fatal("extra conversations", count, err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM scheduler_deliveries d
 JOIN conversation_activities a ON a.id=d.input_activity_id AND a.conversation_id=d.conversation_id
 WHERE d.id=$1 AND d.outcome='recorded' AND a.worker=$2 AND a.kind='user' AND a.detail=$3`, input.DeliveryIDs[0], input.AgentKey, input.Message).Scan(&count); err != nil || count != 1 {
		t.Fatal("broken input link", count, err)
	}
	// A late failure callback cannot undo the durable input.
	if err := d.FinishTriggerDeliveries(input.DeliveryIDs, "failed", "late", 0); err == nil {
		t.Fatal("late error overwrote success")
	}
}
func TestTriggerInputRollbackAndColdStart(t *testing.T) {
	d := notifyTestDB(t)
	input, _ := triggerInputFixture(t, d)
	id := input.DeliveryIDs[0]
	name := fmt.Sprintf("synthetic_reject_input_%d", id)
	if _, err := d.Exec(fmt.Sprintf(`CREATE FUNCTION %s() RETURNS TRIGGER LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'synthetic failure'; END; $$;
 CREATE TRIGGER %s BEFORE UPDATE ON scheduler_deliveries FOR EACH ROW WHEN (OLD.id=%d AND NEW.outcome='recorded') EXECUTE FUNCTION %s()`, name, name, id, name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec("DROP FUNCTION IF EXISTS " + name + "() CASCADE") })
	if _, err := d.RecordTriggerInput(t.Context(), input); err == nil {
		t.Fatal("ignored receipt failure")
	}
	var count int
	if err := d.QueryRow("SELECT count(*) FROM conversations WHERE agent_key=$1", input.AgentKey).Scan(&count); err != nil || count != 0 {
		t.Fatal("conversation survived transaction rollback", count, err)
	}
	// Recovery must not infer the fate of older, non-atomic inputs.
	legacy, _ := triggerInputFixture(t, d)
	if _, err := d.Exec("UPDATE scheduler_deliveries SET reason='unconfirmed' WHERE id=$1", legacy.DeliveryIDs[0]); err != nil {
		t.Fatal(err)
	}
	var cutoff time.Time
	if err := d.QueryRow("SELECT clock_timestamp()").Scan(&cutoff); err != nil {
		t.Fatal(err)
	}
	fresh, _ := triggerInputFixture(t, d)
	tx, err := d.beginDispatchTx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := closeInterruptedTriggerInputs(t.Context(), tx, cutoff); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		in            TriggerInput
		state, reason string
	}{{input, "failed", "interrupted_before_input"}, {legacy, "unknown", "unconfirmed"}, {fresh, "unknown", "awaiting_input"}} {
		result, err := d.ListTriggerDeliveries(sample.in.AgentKey, 0, 4)
		if err != nil || len(result) != 1 || result[0].Outcome != sample.state || result[0].Reason != sample.reason {
			t.Fatal("bad recovery", result, err)
		}
	}
	if _, err := d.RecordTriggerInput(t.Context(), input); !errors.Is(err, ErrTriggerInputConflict) {
		t.Fatalf("replayed failed reservation: %v", err)
	}
}
func TestTriggerInputVerifiesSubscriptionAndSource(t *testing.T) {
	d := notifyTestDB(t)
	input, tr := triggerInputFixture(t, d)
	other, _ := triggerInputFixture(t, d)
	var attempts []TriggerInput
	for i := 0; i < 4; i++ {
		candidate := input
		switch i {
		case 0:
			candidate.AgentKey = other.AgentKey
		case 1:
			candidate.TaskID = 1
		case 2:
			candidate.DeliveryIDs = []int64{input.DeliveryIDs[0], other.DeliveryIDs[0]}
		case 3:
			candidate.DeliveryIDs = []int64{input.DeliveryIDs[0], input.DeliveryIDs[0]}
		}
		attempts = append(attempts, candidate)
	}
	for _, candidate := range attempts {
		if _, err := d.RecordTriggerInput(t.Context(), candidate); !errors.Is(err, ErrTriggerInputConflict) {
			t.Fatalf("mismatched source: %v", err)
		}
	}
	if err := d.UpdateTrigger(tr); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RecordTriggerInput(t.Context(), input); !errors.Is(err, ErrTriggerInputConflict) {
		t.Fatalf("edited subscription: %v", err)
	}
}
