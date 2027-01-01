package agents

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/telagod/safeguard/next/store"
)

// During a CPU-only pressure pause, interactive verification runs are still
// admitted; ordinary queued runs stay queued.
func TestCPUPressurePauseStillAdmitsVerificationRun(t *testing.T) {
	svc, mgr, st := testSetup(t, nil)
	_ = svc
	ctx := context.Background()
	if _, err := mgr.Settings().Update(ctx, json.RawMessage(`{"autoscale":{"mode":"pressure_aware","pressure_cpu_high":85,"pressure_mem_high":85,"pressure_disk_high":88}}`)); err != nil {
		t.Fatal(err)
	}
	mgr.Monitor().OverrideHostSample(96, 20, 30)
	// Four consecutive high-CPU ticks trip the pressure pause.
	for i := 0; i < 5; i++ {
		mgr.Monitor().OverrideHostSample(96, 20, 30)
		mgr.ScheduleOnceNow()
	}
	ordinary := &store.Run{ID: "run-p1", Target: "https://p1.example.com/", Status: store.RunStatusQueued, MaxRounds: 5, MaxDurationSec: 60}
	verify := &store.Run{ID: "run-p2", Target: "https://p2.example.com/", Origin: "verification", Status: store.RunStatusQueued, MaxRounds: 5, MaxDurationSec: 60}
	for _, r := range []*store.Run{ordinary, verify} {
		if err := st.InsertRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	mgr.ScheduleOnceNow()
	r1, _ := st.GetRun(ctx, "run-p1")
	r2, _ := st.GetRun(ctx, "run-p2")
	if r1.Status != store.RunStatusQueued {
		t.Fatalf("ordinary run must stay queued during pressure pause, got %s", r1.Status)
	}
	if r2.Status != store.RunStatusRunning {
		t.Fatalf("verification run must be admitted during CPU-only pressure pause, got %s", r2.Status)
	}
	for _, id := range []string{"run-p1", "run-p2"} {
		_ = mgr.Stop(context.Background(), id)
	}
}
