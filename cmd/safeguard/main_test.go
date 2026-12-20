package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/server"
)

func TestWorkspaceLocksNoMigrationOnDevelopmentBuild(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "untouched")
	locks, err := acquireWorkspaceLocks(dir, server.ExecPrivilege{})
	if err != nil {
		t.Fatal(err)
	}
	defer locks.Close()
	if err := locks.Check(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("disabled permission migration affected a development directory", err)
	}
}

// The snapshot must be serializable and must not add fields. Password masking
// itself is config.Redact's contract, covered by config/config_test.go;
// cmd/safeguard only passes its result through to the log line.
func TestConfigSnapshotSerializesRedactedDSN(t *testing.T) {
	redacted := "postgres://safeguard:***@localhost:5432/safeguard?sslmode=disable"
	s := configSnapshot{
		Version:         "test",
		ConfigFileFound: true,
		PGDSN:           redacted,
		PGDSNSource:     "environment variable SAFEGUARD_PG_DSN",
		TrustedProxies:  []string{},
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	if !strings.Contains(out, `"pg_dsn":"`+redacted+`"`) {
		t.Fatalf("snapshot did not serialize the redacted DSN: %s", out)
	}
}

// The shutdown cause must survive the parent context being cancelled first;
// losing it would drop the diagnostic on every graceful stop.
func TestShutdownContextPreservesNamedCause(t *testing.T) {
	signalCtx, signalCancel := context.WithCancel(context.Background())
	ctx, shutdown := shutdownContext(signalCtx)
	defer shutdown(nil)
	signalCancel()
	<-ctx.Done()
	if code, _, _, ok := agent.AbortReason(ctx); !ok || code != "shutdown" {
		t.Fatalf("code=%q ok=%v, want shutdown", code, ok)
	}
}
