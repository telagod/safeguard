package agents

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/telagod/safeguard/next/store"
)

// Verification workers (origin='verification') must bypass the target-host lease
// so a Bot can run an interactive check on the same host a deep run is working on.
func TestVerificationRunBypassesTargetLease(t *testing.T) {
	svc, mgr, st := testSetup(t, nil)
	_ = svc
	ctx := context.Background()
	if _, err := mgr.Settings().Update(ctx, json.RawMessage(`{"autoscale":{"target_lease_enabled":true}}`)); err != nil {
		t.Fatal(err)
	}
	running := &store.Run{ID: "run-host-a", Target: "https://leased.example.com/", Status: store.RunStatusRunning, MaxRounds: 5, MaxDurationSec: 60}
	if err := st.InsertRun(ctx, running); err != nil {
		t.Fatal(err)
	}
	ordinary := &store.Run{ID: "run-host-b", Target: "https://leased.example.com/x", Status: store.RunStatusQueued, MaxRounds: 5, MaxDurationSec: 60}
	verify := &store.Run{ID: "run-ver-c", Target: "https://leased.example.com/verify", Origin: "verification", Status: store.RunStatusQueued, MaxRounds: 5, MaxDurationSec: 60}
	for _, r := range []*store.Run{ordinary, verify} {
		if err := st.InsertRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	mgr.ScheduleOnceNow()
	r1, _ := st.GetRun(ctx, "run-host-a")
	r2, _ := st.GetRun(ctx, "run-host-b")
	r3, _ := st.GetRun(ctx, "run-ver-c")
	if r2.Status != store.RunStatusQueued {
		t.Fatalf("ordinary run sharing leased host must stay queued, got %s", r2.Status)
	}
	if r3.Status != store.RunStatusRunning {
		t.Fatalf("verification run must bypass target lease and start, got %s", r3.Status)
	}
	for _, id := range []string{"run-host-a", "run-host-b", "run-ver-c"} {
		_ = mgr.Stop(context.Background(), id)
	}
	_ = r1
}
