package agents

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/telagod/safeguard/next/store"
)

func TestRunStatsAggregatesBeyondListCap(t *testing.T) {
	_, _, st := testSetup(t, nil)
	ctx := context.Background()
	now := time.Now()

	// Insert 215 runs (more than handleListRuns' 200-row cap) across statuses.
	statuses := []string{"queued", "running", "done", "done", "error"}
	for i := 0; i < 215; i++ {
		stVal := statuses[i%len(statuses)]
		r := &store.Run{
			ID:             "stats_run_" + strconv.Itoa(i),
			Target:         "stats.example.com",
			Objective:      "aggregate test",
			MaxRounds:      1,
			MaxDurationSec: 60,
			CreatedAt:      now,
		}
		if err := st.InsertRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		if stVal != "queued" {
			if err := st.FinishRun(ctx, r.ID, stVal, "test", "", "", 1, 0, int64(100+i)); err != nil {
				t.Fatal(err)
			}
		}
	}

	s, err := st.RunStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Total < 215 {
		t.Fatalf("RunStats total = %d, want >= 215 (not capped at 200)", s.Total)
	}
	sum := int64(0)
	for _, n := range s.ByStatus {
		sum += n
	}
	if sum != s.Total {
		t.Fatalf("sum(by_status)=%d != total=%d", sum, s.Total)
	}
	if s.VerifiedLoot < 0 || s.TokensUsed < 0 {
		t.Fatalf("negative aggregates: %+v", s)
	}
}
