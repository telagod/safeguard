package db

import (
	"errors"
	"maps"
	"strconv"
	"testing"
	"time"
)

func TestDispatchSettingsAtomicSaveAndOwnerHandoff(t *testing.T) {
	ctx := t.Context()
	dsn := scratchDSN(t, "dispatchcfg_"+strconv.FormatInt(time.Now().UnixNano(), 16))
	old, lease := openLifecycleOwner(t, ctx, dsn)
	initial := map[string]string{
		DispatchEnabledKey: "true", DispatchLimitKey: "3", DispatchWorkersKey: "2",
		DispatchModeKey: "fixed", DispatchMinKey: "1", DispatchMaxKey: "5",
		DispatchCPUKey: "78", DispatchMemKey: "86",
	}
	if err := old.UpdateDispatchSettings(ctx, func(v map[string]string, _ bool) error {
		maps.Copy(v, initial)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`ALTER TABLE settings ADD CONSTRAINT synthetic_rejection
	CHECK (key!='worker_auto_mem_high' OR value!='91')`); err != nil {
		t.Fatal(err)
	}
	if err := old.UpdateDispatchSettings(ctx, func(v map[string]string, _ bool) error {
		v[DispatchEnabledKey], v[DispatchLimitKey], v[DispatchWorkersKey] = "false", "1", "4"
		v[DispatchModeKey], v[DispatchMemKey] = "auto", "91"
		return nil
	}); err == nil {
		t.Fatal("expected injected statement failure")
	}
	if v, legacy, err := old.DispatchSettings(ctx); err != nil || legacy || !maps.Equal(v, initial) {
		t.Fatal("a failed write changed the settings", err)
	}
	// Leave the old Go object alive, but hand ownership to a new session.
	if _, err := lease.conn.ExecContext(ctx, "SELECT pg_advisory_unlock_all()"); err != nil {
		t.Fatal(err)
	}
	now, _ := openLifecycleOwner(t, ctx, dsn)
	if err := old.UpdateDispatchSettings(ctx, func(v map[string]string, _ bool) error {
		t.Fatal("stale owner reached the merge callback")
		return nil
	}); !errors.Is(err, ErrDispatchLost) {
		t.Fatal("stale owner could save a more permissive policy", err)
	}
	if v, legacy, err := now.DispatchSettings(ctx); err != nil || legacy || !maps.Equal(v, initial) {
		t.Fatal("owner handoff lost the policy", err)
	}
}
