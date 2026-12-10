package db

import (
	"testing"
	"time"
)

func TestCustomPGPoolLimits(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		t.Setenv("SAFEGUARD_PG_MAX_OPEN_CONNS", "")
		t.Setenv("SAFEGUARD_PG_MAX_IDLE_CONNS", "")
		open, idle, idleTime := resolvePGPoolLimits()
		if open != 16 || idle != 4 || idleTime != 60*time.Second {
			t.Fatalf("got (%d, %d, %v), want (16, 4, 60s)", open, idle, idleTime)
		}
	})

	t.Run("env overrides and clamping", func(t *testing.T) {
		t.Setenv("SAFEGUARD_PG_MAX_OPEN_CONNS", "100")
		t.Setenv("SAFEGUARD_PG_MAX_IDLE_CONNS", "12")
		open, idle, _ := resolvePGPoolLimits()
		if open != 64 || idle != 12 {
			t.Fatalf("got (%d, %d), want (64, 12)", open, idle)
		}

		t.Setenv("SAFEGUARD_PG_MAX_OPEN_CONNS", "2")
		t.Setenv("SAFEGUARD_PG_MAX_IDLE_CONNS", "10")
		open, idle, _ = resolvePGPoolLimits()
		if open != 4 || idle != 4 {
			t.Fatalf("got (%d, %d), want (4, 4)", open, idle)
		}

		t.Setenv("SAFEGUARD_PG_MAX_OPEN_CONNS", "invalid")
		t.Setenv("SAFEGUARD_PG_MAX_IDLE_CONNS", "0")
		open, idle, _ = resolvePGPoolLimits()
		if open != 16 || idle != 1 {
			t.Fatalf("got (%d, %d), want (16, 1)", open, idle)
		}
	})
}
