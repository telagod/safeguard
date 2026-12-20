package intercept

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

// The conversation and task event consumers are not needed for these tests.
// A local callback only signals that the waiter has been registered.
func reviewAsk(t *testing.T, d *db.DB, dec Decision) (int64, <-chan bool) {
	t.Helper()
	ic := New(d)
	scope := taskScope(t, d, ic, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	started := make(chan struct{})
	ctx = WithTaskContext(ctx, scope.TaskID, "review", func(db.Activity) { close(started) })
	result := make(chan bool, 1)
	go func() { result <- ic.HandleAsk(ctx, 0, dec, "fixture", []byte(`{"value":"sample"}`)) }()
	select {
	case <-started:
	case <-result:
		t.Fatal("review was not opened")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for review")
	}
	rows, err := d.ListTaskIntercepts(scope.TaskID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("opened rows=%d, err=%v", len(rows), err)
	}
	return rows[0].ID, result
}

func reviewResult(t *testing.T, result <-chan bool) bool {
	t.Helper()
	select {
	case allowed := <-result:
		return allowed
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not observe the committed result")
	}
	return false
}

func TestApprovalStaleSweepReleasesUntimedAsk(t *testing.T) {
	d := targetTestDB(t)
	id, result := reviewAsk(t, d, Decision{Action: "ask"})
	row, err := d.GetInterceptPending(id)
	if err != nil || row.TimeoutEnabled == nil || *row.TimeoutEnabled || row.ExpiresAt != nil || row.TimeoutAction != "" {
		t.Fatal("missing explicit untimed policy", err)
	}
	if _, err = d.Exec(`UPDATE intercept_pending SET created_at=now()-interval '2 hours' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if n, err := d.ExpireStalePendingIntercepts(30 * time.Minute); err != nil || n < 1 {
		t.Fatalf("expiration=%d, err=%v", n, err)
	}
	if reviewResult(t, result) {
		t.Fatal("cleanup allowed an abandoned call")
	}
	saved, err := d.GetInterceptDetail(id)
	if err != nil || saved.Status != "timeout" || saved.DecidedBy != "system" || saved.EffectiveAction != "deny" || saved.ExecutionStatus != "not_executed" || saved.Audit == nil || saved.Audit.DecisionReason == "" {
		t.Fatal("cleanup left outcome ambiguous", err)
	}
}

func TestApprovalExternalDecisionReleasesWaiter(t *testing.T) {
	d := targetTestDB(t)
	id, result := reviewAsk(t, d, Decision{Action: "ask", TimeoutEnabled: true, TimeoutSeconds: 45, TimeoutAction: "allow"})
	row, err := d.GetInterceptPending(id)
	if err != nil || row.TimeoutEnabled == nil || !*row.TimeoutEnabled || row.ExpiresAt == nil || !row.ExpiresAt.After(time.Now()) || row.TimeoutAction != "allow" || row.ReviewRevision == "" {
		t.Fatal("missing deadline or policy", err)
	}
	// A different interceptor has no in-process notification channel.
	if err := New(d).DecideReviewed(id, false, "operator", "", row.ReviewRevision); err != nil {
		t.Fatal(err)
	}
	if reviewResult(t, result) {
		t.Fatal("denial did not win")
	}
}

func TestApprovalTimeoutPreservesConfiguredOutcome(t *testing.T) {
	d := targetTestDB(t)
	for _, allow := range []bool{true, false} {
		action := "deny"
		if allow {
			action = "allow"
		}
		id, result := reviewAsk(t, d, Decision{Action: "ask", TimeoutEnabled: true, TimeoutSeconds: 1, TimeoutAction: action})
		if reviewResult(t, result) != allow {
			t.Fatal("incorrect timeout outcome")
		}
		row, err := d.GetInterceptPending(id)
		if err != nil || row.Status != "timeout" || row.EffectiveAction != action || row.ExecutionStatus == "" || row.TimeoutAction != action {
			t.Fatal("timeout and effective action must remain distinct", err)
		}
	}
}

func TestApprovalTargetReviewBoundToSnapshot(t *testing.T) {
	d := targetTestDB(t)
	ic := New(d)
	scope := taskScope(t, d, ic, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ask := askRule(t, d, true, 30, "allow")
	out := request(ctx, ic, scope, &ask, target("approval.example.test", 443, "192.0.2.1"))
	id := oneOpenRow(t, d, scope)
	p, err := d.GetInterceptPending(id)
	if err != nil || p.ReviewRevision == "" || len(p.Targets) != 1 || p.Targets[0].Host != "approval.example.test" || p.Targets[0].Port != 443 || p.ExpiresAt == nil || p.TimeoutAction != "deny" || !p.MergedAsk {
		t.Fatal("unsafe target projection", err)
	}
	if _, err := d.Exec(`UPDATE intercept_pending SET reason='updated review' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := ic.DecideReviewed(id, true, "operator", "", p.ReviewRevision); !errors.Is(err, ErrAlreadyDecided) {
		t.Fatal("stale target revision was accepted", err)
	}
	if _, ok, err := d.ResolveReviewedTarget(id, true, "operator", "", nil, p.ReviewRevision); err != nil || ok {
		t.Fatal("stale target version passed locked validation", err)
	}
	if _, err := d.Exec(`UPDATE intercept_pending SET audit=jsonb_set(audit,'{targets,0,port}','80') WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.ResolveTargetRequest(id, true, "operator", ""); err == nil || ok {
		t.Fatal("mismatched destination accepted")
	}
	if len(pins(t, d, scope)) != 0 {
		t.Fatal("unreviewed binding created")
	}
	cancel()
	if result(t, out).Code != TargetDenied {
		t.Fatal("cancelled merged request must fail closed")
	}
}

func TestApprovalDurableDestinationDoesNotInheritCallerDeadline(t *testing.T) {
	d := targetTestDB(t)
	ic := New(d)
	scope := taskScope(t, d, ic, 10*time.Millisecond)
	out := request(context.Background(), ic, scope, nil, target("approval.example.test", 0, "192.0.2.1"))
	res := result(t, out)
	p, err := d.GetInterceptPending(res.PendingID)
	if err != nil || p == nil || p.MergedAsk || p.ExpiresAt != nil || p.TimeoutEnabled == nil || *p.TimeoutEnabled || p.Status != "pending" || p.Targets[0].Port != 0 {
		t.Fatal("caller wait and binding deadlines were conflated", err)
	}
	if err := ic.DecideReviewed(res.PendingID, false, "operator", "", p.ReviewRevision); err != nil {
		t.Fatal(err)
	}
}
