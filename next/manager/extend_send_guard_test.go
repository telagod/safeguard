package manager

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/telagod/safeguard/next/store"
)

func TestExtendAndSendRunMessageStateGuards(t *testing.T) {
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NEXT_TEST_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := store.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	m := &Manager{store: st, subs: map[string]map[chan *store.Event]struct{}{}}
	const id = "r_test_guard_000001"
	_, _ = pool.Exec(ctx, `DELETE FROM v2_runs WHERE id = $1`, id)
	_, _ = pool.Exec(ctx, `DELETE FROM v2_run_messages WHERE run_id = $1`, id)
	defer pool.Exec(ctx, `DELETE FROM v2_runs WHERE id = $1`, id)
	defer pool.Exec(ctx, `DELETE FROM v2_run_messages WHERE run_id = $1`, id)

	// 1) Unlimited run (max_duration_sec=0): Extend must refuse rather than silently impose a cap.
	if err := st.InsertRun(ctx, &store.Run{ID: id, Target: "t.example", Status: store.RunStatusRunning, MaxDurationSec: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Extend(ctx, id, 1800); err == nil || !strings.Contains(err.Error(), "unlimited") {
		t.Fatalf("Extend on unlimited run: err=%v, want refusal mentioning unlimited", err)
	}
	r, _ := st.GetRun(ctx, id)
	if r.MaxDurationSec != 0 {
		t.Fatalf("unlimited run must keep max_duration_sec=0, got %d", r.MaxDurationSec)
	}

	// 2) Capped running run: Extend adds seconds.
	_, _ = pool.Exec(ctx, `UPDATE v2_runs SET max_duration_sec = 3600 WHERE id = $1`, id)
	upd, err := m.Extend(ctx, id, 600)
	if err != nil {
		t.Fatalf("Extend on capped run: %v", err)
	}
	if upd.MaxDurationSec != 4200 {
		t.Fatalf("max_duration_sec = %d, want 4200", upd.MaxDurationSec)
	}

	// 3) SendRunMessage on running run works.
	rm, err := m.SendRunMessage(ctx, id, "bot_x", "hello", "append")
	if err != nil || rm == nil || rm.ID == 0 {
		t.Fatalf("SendRunMessage running: rm=%v err=%v", rm, err)
	}

	// 4) SendRunMessage on terminal run must be rejected (no phantom "sent" toast).
	_, _ = pool.Exec(ctx, `UPDATE v2_runs SET status = 'stopped' WHERE id = $1`, id)
	if _, err := m.SendRunMessage(ctx, id, "bot_x", "late msg", "append"); err == nil || !strings.Contains(err.Error(), "not active") {
		t.Fatalf("SendRunMessage on stopped run: err=%v, want not active", err)
	}
	msgs, _ := st.ListRunMessages(ctx, id, 50)
	if len(msgs) != 1 {
		t.Fatalf("rejected message must not be persisted, got %d messages", len(msgs))
	}
	// 5) Unknown run id -> clear error, not a DB FK error.
	if _, err := m.SendRunMessage(ctx, "r_does_not_exist_zz", "", "x", "append"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("SendRunMessage unknown run: err=%v, want not found", err)
	}
}
