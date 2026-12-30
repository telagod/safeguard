package orch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

func TestExtraHelpersDeployedIntoSandbox(t *testing.T) {
	backend, err := NewBackend(BackendConfig{Local: true})
	if err != nil {
		t.Fatal(err)
	}
	ap := true
	work := t.TempDir()
	o, err := New(Config{
		WorkDir: work,
		Provider: &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
			return textMsg("ok"), llm.StopEndTurn, nil
		}},
		Model: "m", Backend: backend, DisableForks: true,
		ExtraHelpers: map[string]string{
			"orch-intel":   "#!/bin/sh\necho EXTRA_INTEL_OK\n",
			"../evil":      "bad",
			"orch-cve":     "#!/bin/sh\necho EXTRA_CVE_OK\n",
		},
	}, Brief{Target: "http://127.0.0.1", AllowPublicEgress: &ap})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sandWork := filepath.Join(backend.Root(), "work")
	if err := os.MkdirAll(sandWork, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := o.deploySandboxHelpers(ctx, sandWork); err != nil {
		t.Fatalf("deploySandboxHelpers: %v", err)
	}
	res, err := backend.Exec(ctx, ExecRequest{Argv: []string{"bash", "-c", "cd " + sandWork + " && ./.orch-bin/orch-intel && ./.orch-bin/orch-cve && test ! -e ../evil"}, Workdir: sandWork, TimeoutMS: 10000})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Stdout, "EXTRA_INTEL_OK") || !strings.Contains(res.Stdout, "EXTRA_CVE_OK") {
		t.Fatalf("extra helpers not executable in sandbox: res=%+v err=%v", res, err)
	}
}
