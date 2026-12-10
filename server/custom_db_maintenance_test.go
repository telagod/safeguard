package server

import (
	"testing"
	"time"
)

func TestCustomDBMaintenanceRetentionConfig(t *testing.T) {
	t.Setenv("SAFEGUARD_DB_RETENTION_DAYS", "")
	if got := resolveDBRetentionDuration(); got != 7*24*time.Hour {
		t.Fatalf("default retention = %v, want 168h", got)
	}

	t.Setenv("SAFEGUARD_DB_RETENTION_DAYS", "3")
	if got := resolveDBRetentionDuration(); got != 3*24*time.Hour {
		t.Fatalf("3-day retention = %v, want 72h", got)
	}

	t.Setenv("SAFEGUARD_DB_RETENTION_DAYS", "0")
	if got := resolveDBRetentionDuration(); got != 0 {
		t.Fatalf("disabled retention = %v, want 0", got)
	}

	t.Setenv("SAFEGUARD_DB_RETENTION_DAYS", "bad")
	if got := resolveDBRetentionDuration(); got != 7*24*time.Hour {
		t.Fatalf("invalid env retention = %v, want default 168h", got)
	}
}
