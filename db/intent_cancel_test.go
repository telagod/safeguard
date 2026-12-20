package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

func controlSnapshot(t *testing.T, store *ExplorationStore, id int64) *IntentControlSnapshot {
	t.Helper()
	n, err := store.IntentForControl(t.Context(), id)
	if err != nil || n == nil {
		t.Fatalf("control snapshot missing: %v", err)
	}
	return n
}

func TestIntentCancelRejectsReplacedOrNewClaim(t *testing.T) {
	d, a, b := openClaimInstances(t)
	id := addClaimIntent(t, a)
	original := controlSnapshot(t, a, id)
	first := claimIntentToken(t, b, id, "first")
	stale := controlSnapshot(t, a, id)
	for _, hard := range []bool{false, true} {
		if _, err := a.CancelIntentControlled(t.Context(), original, "test", hard, nil); !errors.Is(err, ErrIntentStateConflict) {
			t.Fatalf("stale open snapshot allowed cancellation, hard=%t: %v", hard, err)
		}
	}
	if _, err := a.SoftDeleteIntent(id, "test"); !errors.Is(err, ErrIntentStateConflict) {
		t.Fatalf("deleted live intent without acknowledgement: %v", err)
	}
	if _, err := a.CancelIntent(id); !errors.Is(err, ErrIntentStateConflict) {
		t.Fatalf("removed live intent without acknowledgement: %v", err)
	}
	ageClaimHeartbeat(t, d, id, IntentClaimTTL+time.Second)
	mustResetRunning(t, b, 1)
	next := claimIntentToken(t, b, id, "second")
	if next == first {
		t.Fatal("fixture expected a new claim")
	}
	if _, err := a.CancelIntentControlled(t.Context(), stale, "test", true, func() error {
		t.Fatal("stopped a replacement worker")
		return nil
	}); !errors.Is(err, ErrIntentStateConflict) {
		t.Fatalf("stale running snapshot allowed cancellation: %v", err)
	}
	if err := b.HeartbeatIntentClaim(id, next); err != nil {
		t.Fatal("replacement claim was disturbed")
	}
}

func TestIntentCancelFencesNewClaimsUntilCleanup(t *testing.T) {
	d, a, b := openClaimInstances(t)
	for _, hard := range []bool{true, false} {
		id := addClaimIntent(t, a)
		claim := claimIntentToken(t, b, id, "worker")
		active := controlSnapshot(t, a, id)
		cleanup, err := a.CancelIntentControlled(t.Context(), active, "requested", hard, func() error {
			ageClaimHeartbeat(t, d, id, IntentClaimTTL+time.Second)
			mustResetRunning(t, b, 0)
			if err := b.SettleIntentClaim(id, claim, "paused"); err != nil {
				return err
			}
			if candidate, err := b.ClaimPausedIntentToken(id); err != nil || candidate != "" {
				t.Fatal("worker reclaimed the intent before cleanup")
			}
			paused := controlSnapshot(t, b, id)
			if err := b.ResumeIntent(t.Context(), paused); !errors.Is(err, ErrIntentStateConflict) {
				t.Fatalf("concurrent resume: %v", err)
			}
			if changed, err := b.CompareAndSetIntentState(id, "paused", "open"); err != nil || changed {
				t.Fatalf("unfenced concurrent resume: changed=%t err=%v", changed, err)
			}
			if _, err := b.CancelIntent(id); !errors.Is(err, ErrIntentStateConflict) {
				t.Fatalf("concurrent cancel: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if hard {
			if cleanup.Intents != 1 || !gone(t, a, id) {
				t.Fatal("hard cancellation did not clean the intent")
			}
		} else if got := controlSnapshot(t, a, id); got.State != StateIntentDeleted {
			t.Fatalf("soft cancellation left state %q", got.State)
		}
	}
}

func TestIntentCancelAndResumeFailClosed(t *testing.T) {
	_, a, b := openClaimInstances(t)
	id := addClaimIntent(t, a)
	claim := claimIntentToken(t, b, id, "worker")
	active := controlSnapshot(t, a, id)
	if _, err := a.CancelIntentControlled(t.Context(), active, "test", true, func() error { return nil }); !errors.Is(err, ErrIntentStateConflict) {
		t.Fatalf("stop without fenced settlement was accepted: %v", err)
	}
	if _, err := a.CancelIntentControlled(t.Context(), active, "test", false, func() error {
		if err := b.SettleIntentClaim(id, claim, "paused"); err != nil {
			return err
		}
		return context.DeadlineExceeded
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel error was hidden: %v", err)
	}
	paused := controlSnapshot(t, b, id)
	if paused.State != "paused" {
		t.Fatal("failed cancellation must leave the worker paused")
	}
	next, err := b.ClaimPausedIntentToken(id)
	if err != nil || next == "" {
		t.Fatal("failed cancellation kept the lock")
	}
	if err := b.SettleIntentClaim(id, next, "paused"); err != nil {
		t.Fatal(err)
	}
	if err := a.ResumeIntent(t.Context(), paused); !errors.Is(err, ErrIntentStateConflict) {
		t.Fatalf("stale resume: %v", err)
	}
	if err := a.ResumeIntent(t.Context(), controlSnapshot(t, a, id)); err != nil {
		t.Fatal(err)
	}
}

func TestIntentCancelProtectsActiveDescendants(t *testing.T) {
	_, a, b := openClaimInstances(t)
	root := mustIntent(t, a, "parent")
	fact := mustNode(t, a, KindFact, "fact")
	child := mustIntent(t, a, "child")
	mustLink(t, a, root, RelYields, fact)
	mustLink(t, a, fact, RelDerivedFrom, child)
	claim := claimIntentToken(t, b, child, "child")
	if _, err := a.CancelIntent(root); !errors.Is(err, ErrIntentStateConflict) {
		t.Fatalf("cleanup ignored an active descendant: %v", err)
	}
	if gone(t, a, root) || gone(t, a, fact) || gone(t, a, child) {
		t.Fatal("partial deletion on rejected cancellation")
	}
	if err := b.SettleIntentClaim(child, claim, "paused"); err != nil {
		t.Fatal(err)
	}
	if cleanup, err := a.CancelIntent(root); err != nil || cleanup.Intents != 2 || cleanup.Facts != 1 {
		t.Fatalf("retry after descendant stop failed: cleanup=%+v err=%v", cleanup, err)
	}
}
