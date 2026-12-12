package agent

import "testing"

func TestContextWindowTokensDoesNotApplyCompactionFloor(t *testing.T) {
	cases := []struct {
		k, wantTokens, wantCompaction int
	}{
		{0, 200_000, 200_000},
		{-1, 200_000, 200_000},
		{8, 8_000, 32_000},
		{16, 16_000, 32_000},
		{31, 31_000, 32_000},
		{32, 32_000, 32_000},
		{200, 200_000, 200_000},
		{1000, 1_000_000, 1_000_000},
		{2000, 1_000_000, 1_000_000},
	}
	for _, tc := range cases {
		cfg := Config{ContextWindowK: tc.k}
		if got := cfg.ContextWindowTokens(); got != tc.wantTokens {
			t.Errorf("ContextWindowK=%d: ContextWindowTokens()=%d, want %d", tc.k, got, tc.wantTokens)
		}
		if got := cfg.CompactionWindow(); got != tc.wantCompaction {
			t.Errorf("ContextWindowK=%d: CompactionWindow()=%d, want %d", tc.k, got, tc.wantCompaction)
		}
	}
}

func TestSoftCompactionWindowByRoleAndEnv(t *testing.T) {
	if got := softCompactionWindow("worker", 1_000_000); got != 64_000 {
		t.Fatalf("worker 1M soft window = %d, want 64000", got)
	}
	if got := softCompactionWindow("planner", 1_000_000); got != 56_000 {
		t.Fatalf("planner 1M soft window = %d, want 56000", got)
	}
	if got := softCompactionWindow("reporter", 1_000_000); got != 56_000 {
		t.Fatalf("chat/reporter 1M soft window = %d, want 56000", got)
	}
	if got := softCompactionWindow("worker", 32_000); got != 32_000 {
		t.Fatalf("worker 32K model window = %d, want 32000", got)
	}
	t.Run("role env override", func(t *testing.T) {
		t.Setenv("SAFEGUARD_COMPACTION_TARGET_WORKER", "80000")
		if got := softCompactionWindow("worker", 1_000_000); got != 80_000 {
			t.Fatalf("worker override = %d, want 80000", got)
		}
	})
	t.Run("model mode disables soft cap", func(t *testing.T) {
		t.Setenv("SAFEGUARD_COMPACTION_TARGET_TOKENS", "model")
		if got := softCompactionWindow("worker", 1_000_000); got != 1_000_000 {
			t.Fatalf("model override = %d, want 1000000", got)
		}
	})
}
