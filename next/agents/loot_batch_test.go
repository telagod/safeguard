package agents

import (
	"context"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/store"
)

// CountVerifiedLootByRun replaces the per-run ListLoot loop that made
// GET /api/runs N+1 (it is polled every 4–5s by home, runs and system pages).
func TestCountVerifiedLootByRunMatchesPerRunCounts(t *testing.T) {
	_, _, st := testSetup(t, nil)
	ctx := context.Background()
	now := time.Now()
	ids := []string{"run_a", "run_b", "run_c"}
	for _, id := range ids {
		if err := st.InsertRun(ctx, &store.Run{
			ID: id, Target: "example.com", Objective: "test", MaxRounds: 1,
			MaxDurationSec: 60, CreatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// run_a: two verified + one sealed; run_b: one verified; run_c: none.
	loots := []*store.Loot{
		{RunID: "run_a", DedupKey: "a1", Kind: "vuln", Verdict: string(orch.VerdictVerified), Target: "example.com"},
		{RunID: "run_a", DedupKey: "a2", Kind: "vuln", Verdict: string(orch.VerdictVerified), Target: "example.com"},
		{RunID: "run_a", DedupKey: "a3", Kind: "vuln", Verdict: string(orch.VerdictSealed), Target: "example.com"},
		{RunID: "run_b", DedupKey: "b1", Kind: "vuln", Verdict: string(orch.VerdictVerified), Target: "example.com"},
	}
	for _, l := range loots {
		if err := st.UpsertLoot(ctx, l); err != nil {
			t.Fatal(err)
		}
	}

	got, err := st.CountVerifiedLootByRun(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"run_a": 2, "run_b": 1}
	if len(got) != len(want) {
		t.Fatalf("counts = %v, want %v (run_c must be absent)", got, want)
	}
	for id, n := range want {
		if got[id] != n {
			t.Errorf("%s verified = %d, want %d", id, got[id], n)
		}
		// Must agree with the single-run query it replaces.
		if single, err := st.CountVerifiedLoot(ctx, id); err != nil || int(single) != n {
			t.Errorf("%s single-run count = %d (err %v), want %d", id, single, err, n)
		}
	}
	if got["run_c"] != 0 {
		t.Errorf("run_c verified = %d, want 0", got["run_c"])
	}
	// Empty input must not query; no error, empty map.
	if empty, err := st.CountVerifiedLootByRun(ctx, nil); err != nil || len(empty) != 0 {
		t.Errorf("empty input = %v (err %v), want empty map", empty, err)
	}
}
