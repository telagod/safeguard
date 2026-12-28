package sandbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// execResult mirrors the subset of exec.Cmd result data the mock runner needs.
type mockResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	TimedOut bool
}

// runLocalArgv emulates safeguard-runner executing req.Argv locally with the
// request's environment (env overrides rather than replaces the host env, like
// an additive exec env).
func runLocalArgv(t *testing.T, req ExecRequest, dir string) mockResult {
	t.Helper()
	if len(req.Argv) == 0 {
		return mockResult{ExitCode: 127, Stderr: "empty argv"}
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if req.TimeoutMS > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, req.Argv[0], req.Argv[1:]...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for k, v := range req.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := mockResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = 124
		return res
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.ExitCode = 1
			res.Stderr += err.Error()
		}
	}
	return res
}

// newMockRunnerServer starts an httptest server emulating safeguard-runner's
// exec endpoint by executing req.Argv locally in workDir.
func newMockRunnerServer(t *testing.T, workDir string, execFn func(ExecRequest) mockResult) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body ExecRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var res mockResult
		if execFn != nil {
			res = execFn(body)
		} else {
			res = runLocalArgv(t, body, workDir)
		}
		_ = json.NewEncoder(w).Encode(ExecResponse{
			ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, TimedOut: res.TimedOut,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func callBash(t *testing.T, tool *kernelTool.Tool, cmd string) (string, error) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"command": cmd})
	return tool.Execute(context.Background(), b)
}

func TestRunnerBashToolExecutesInSandboxAndPersistsCWD(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)

	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "42", Workdir: workDir}
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, Timeout: 10 * time.Second})

	run := func(cmd string) string {
		b, _ := json.Marshal(map[string]any{"command": cmd})
		out, err := tool.Execute(context.Background(), b)
		if err != nil {
			t.Fatalf("bash %q failed: %v", cmd, err)
		}
		return out
	}
	sub := filepath.Join(workDir, "subdir")
	_ = os.MkdirAll(sub, 0o755)
	run("cd subdir && export PERSIST_ME=abc99")
	out := run("pwd && echo GOT=$PERSIST_ME")
	if !strings.Contains(out, "GOT=abc99") || !strings.Contains(out, "subdir") {
		t.Fatalf("runner bash state not persistent: %q", out)
	}
	out = run("exit 3")
	if !strings.Contains(out, "[exit code: 3]") {
		t.Fatalf("exit code missing: %q", out)
	}
}

func TestRunnerEditorToolCallsSandboxPython(t *testing.T) {
	var gotExec ExecRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotExec)
		_ = json.NewEncoder(w).Encode(ExecResponse{ExitCode: 0, Stdout: "The file /workspace/a.txt has been edited successfully."})
	}))
	defer srv.Close()
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "7", Workdir: "/workspace"}
	ed := NewRunnerEditorTool(RunnerEditorConfig{Client: client})

	b, _ := json.Marshal(map[string]any{
		"command": "create", "path": "/workspace/a.txt", "file_text": "hi", "special": "'\"$`\\weird",
	})
	out, err := ed.Execute(context.Background(), b)
	if err != nil || !strings.Contains(out, "edited successfully") {
		t.Fatalf("editor err: %v out=%q", err, out)
	}
	if len(gotExec.Argv) < 3 || gotExec.Argv[0] != "python3" || gotExec.Argv[1] != "-c" {
		t.Fatalf("unexpected argv prefix: %v", gotExec.Argv[:3])
	}
	// The raw request must never appear in argv (argv carries only the fixed
	// Python script) nor with a shell-quoted heredoc: it travels in Env.
	for _, a := range gotExec.Argv {
		if strings.Contains(a, "weird") {
			t.Fatalf("raw argument leaked into argv: %s", a)
		}
	}
	if len(gotExec.Env) == 0 {
		t.Fatalf("expected chunked request env, got none")
	}
	if gotExec.Env[editorPayloadPartsEnv] == "" {
		t.Fatalf("missing chunk count env: %v", gotExec.Env)
	}
}

func TestRunnerEditorScriptRealExecution(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)

	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "7", Workdir: workDir}
	ed := NewRunnerEditorTool(RunnerEditorConfig{Client: client})

	run := func(args map[string]any) (string, error) {
		b, _ := json.Marshal(args)
		return ed.Execute(context.Background(), b)
	}
	p := filepath.Join(workDir, "code.py")
	if _, err := run(map[string]any{"command": "create", "path": p, "file_text": "a = 1\nb = 2\n"}); err != nil {
		t.Fatal(err)
	}
	out, err := run(map[string]any{"command": "view", "path": p})
	if err != nil || !strings.Contains(out, "a = 1") {
		t.Fatalf("view failed: %q %v", out, err)
	}
	if _, err := run(map[string]any{"command": "str_replace", "path": p, "old_str": "b = 2", "new_str": "b = 42"}); err != nil {
		t.Fatal(err)
	}
	// Check runner bash sees the edited file through sandbox shell too!
	bashTool := NewRunnerBashTool(RunnerBashConfig{Client: client})
	bb, _ := json.Marshal(map[string]any{"command": "cat " + p})
	bout, err := bashTool.Execute(context.Background(), bb)
	if err != nil || !strings.Contains(bout, "b = 42") {
		t.Fatalf("bash cannot see editor change: %q %v", bout, err)
	}
}

// ---- Regression tests for verified findings -------------------------------

// Finding #18: the state file must never live in / overwrite a user file in the
// working directory, must not follow a pre-existing symlink at the state path,
// and must reject pre-planted state directories.
func TestBashStateIsolatedFromWorkspaceAndUserFiles(t *testing.T) {
	workDir := t.TempDir()
	// A user file that previously collided with the default state path.
	userFile := filepath.Join(workDir, ".kernel_bash_state.sh")
	if err := os.WriteFile(userFile, []byte("USER DATA MUST SURVIVE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A symlink target that must never be truncated.
	secret := filepath.Join(workDir, "important.txt")
	if err := os.WriteFile(secret, []byte("IMPORTANT\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, Timeout: 10 * time.Second})

	out, err := callBash(t, tool, "echo hi")
	if err != nil {
		t.Fatalf("bash failed: %v", err)
	}
	if !strings.Contains(out, "hi") {
		t.Fatalf("unexpected output %q", out)
	}
	if got, err := os.ReadFile(userFile); err != nil || string(got) != "USER DATA MUST SURVIVE\n" {
		t.Fatalf("user file was clobbered: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(secret); err != nil || string(got) != "IMPORTANT\n" {
		t.Fatalf("symlink target was clobbered: %q err=%v", got, err)
	}
	// No new state file should appear in the workspace: only the two
	// pre-existing user files remain.
	entries, _ := os.ReadDir(workDir)
	if len(entries) != 2 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("unexpected entries in workspace: %v", names)
	}
}

func TestBashStateRejectsPrePlantedStateDirAndSymlink(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}

	// Attempt to pre-plant the state dir path. The first command must fail
	// (exit 97 on create), then the tool retries with a fresh random name.
	stateDir := filepath.Join(t.TempDir(), "planted")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(stateDir, "marker")
	if err := os.WriteFile(marker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, StateDir: stateDir, Timeout: 10 * time.Second})
	if _, err := callBash(t, tool, "echo alive"); err == nil {
		t.Fatalf("expected error for pre-existing StateDir")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("pre-planted dir contents lost: %v", err)
	}
	// The tool must not have written state into the pre-planted directory.
	if _, err := os.Stat(filepath.Join(stateDir, bashStateName)); err == nil {
		t.Fatalf("tool adopted pre-planted state dir")
	}

	// With the default (random) state dir, a pre-planted path cannot collide
	// because the name is 128-bit random; the tool creates its own 0700 dir.
	defaultTool := NewRunnerBashTool(RunnerBashConfig{Client: client, Timeout: 10 * time.Second})
	if out, err := callBash(t, defaultTool, "echo alive"); err != nil || !strings.Contains(out, "alive") {
		t.Fatalf("default state dir call failed: out=%q err=%v", out, err)
	}
}

func TestBashStateSymlinkStateFileIsNotFollowed(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}

	// stateDir is a legitimate private dir created by the tool; verify that a
	// symlink planted at state.sh is replaced, not followed.
	stateDir := filepath.Join(t.TempDir(), "priv")
	// Pre-create with 0700 owned by us? The tool requires mkdir succeed, so let
	// the first call create the dir; then plant a symlink before the second.
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, StateDir: stateDir, Timeout: 10 * time.Second})
	if _, err := callBash(t, tool, "export X=1"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(workDir, "victim.txt")
	if err := os.WriteFile(target, []byte("VICTIM\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Replace state.sh with a symlink to victim.txt.
	sf := filepath.Join(stateDir, bashStateName)
	_ = os.Remove(sf)
	if err := os.Symlink(target, sf); err != nil {
		t.Fatal(err)
	}
	if _, err := callBash(t, tool, "echo step2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "VICTIM\n" {
		t.Fatalf("symlink target clobbered: %q", got)
	}
	// The symlink should now be replaced by a regular state file.
	if fi, err := os.Lstat(sf); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("state.sh should have been atomically replaced by a regular file: err=%v", err)
	}
}

func TestBashStateDirPermissionsArePrivate(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}
	root := t.TempDir()
	stateDir := filepath.Join(root, "sd")
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, StateDir: stateDir, Timeout: 10 * time.Second})
	if _, err := callBash(t, tool, "echo hi"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("state dir mode = %o, want 0700", fi.Mode().Perm())
	}
	sfi, err := os.Stat(filepath.Join(stateDir, bashStateName))
	if err != nil {
		t.Fatal(err)
	}
	if sfi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %o, want 0600", sfi.Mode().Perm())
	}
}

// Finding #19: modifications to baseline variables such as PATH must persist.
func TestBashBaselineEnvModificationsPersist(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, Timeout: 10 * time.Second})

	origPath := os.Getenv("PATH")
	out, err := callBash(t, tool, "export PATH=/custom/bin:$PATH; export LANG=C; echo done")
	if err != nil || !strings.Contains(out, "done") {
		t.Fatalf("first call: out=%q err=%v", out, err)
	}
	out, err = callBash(t, tool, "printf 'PATHVAL=%s\\nLANGVAL=%s\\n' \"$PATH\" \"$LANG\"")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "PATHVAL=/custom/bin:") {
		t.Fatalf("PATH modification lost: %q (orig PATH len=%d)", out, len(origPath))
	}
	if !strings.Contains(out, "LANGVAL=C\n") {
		t.Fatalf("LANG modification lost: %q", out)
	}
}

// Finding #19 (secrets): secret-looking vars must never be written to disk.
func TestBashStateExcludesSecretEnvFromDisk(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}
	stateDir := filepath.Join(t.TempDir(), "sd")
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, StateDir: stateDir, Timeout: 10 * time.Second})

	cmd := "export SAFEGUARD_RUNNER_TOKEN=SAFEGUARD_SECRET_VALUE; export MY_API_KEY=APIKEY_VAL; export ANTHROPIC_API_KEY=ANTHRO_VAL; export AWS_SECRET_ACCESS_KEY=AWS_SECRET_VAL; export DB_PASSWORD=PW_VAL; export MY_PERSIST=keepme; echo ok"
	if _, err := callBash(t, tool, cmd); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, bashStateName))
	if err != nil {
		t.Fatal(err)
	}
	state := string(raw)
	for _, secret := range []string{"SAFEGUARD_SECRET_VALUE", "APIKEY_VAL", "ANTHRO_VAL", "AWS_SECRET_VAL", "PW_VAL"} {
		if strings.Contains(state, secret) {
			t.Fatalf("secret %q leaked into state file", secret)
		}
	}
	if !strings.Contains(state, "keepme") {
		t.Fatalf("non-secret variable missing from state file: %s", state)
	}
}

// Finding #18: even if a caller-configures StateFile pointing into the
// workspace, the tool must never write to (or truncate) that path.
func TestBashStateFileConfigCannotClobberWorkspace(t *testing.T) {
	workDir := t.TempDir()
	userScript := filepath.Join(workDir, "foo.sh")
	if err := os.WriteFile(userScript, []byte("echo HACKED\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, StateFile: userScript, Timeout: 10 * time.Second})
	if _, err := callBash(t, tool, "export PERSIST_X=1; echo ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := callBash(t, tool, "echo P=$PERSIST_X"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(userScript)
	if err != nil || string(got) != "echo HACKED\n" {
		t.Fatalf("user state file was clobbered: %q err=%v", got, err)
	}
}

// Finding #28: a failed base-env snapshot must not leave an empty baseline
// that would persist all vars (including secrets). Also verifies there is no
// snapshot Exec step that could silently fail and poison later calls.
func TestBashSnapshotFailureDoesNotPersistSecrets(t *testing.T) {
	workDir := t.TempDir()
	var execCount int32
	srv := newMockRunnerServer(t, workDir, func(req ExecRequest) mockResult {
		n := atomic.AddInt32(&execCount, 1)
		if n == 1 {
			// Simulate a transient runner failure on the very first Exec: the
			// command never ran, so nothing was created in the sandbox.
			return mockResult{ExitCode: 124, TimedOut: true}
		}
		return runLocalArgv(t, req, workDir)
	})
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}
	stateDir := filepath.Join(t.TempDir(), "sd")
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, StateDir: stateDir, Timeout: 10 * time.Second})

	// First call times out before the sandbox created the state dir. The tool
	// must not mark the directory as ready, and must not persist any secrets.
	out, err := callBash(t, tool, "echo first")
	if err != nil {
		t.Fatalf("expected timeout string, got err: %v", err)
	}
	if !strings.Contains(out, "timed out") {
		t.Fatalf("expected timeout message, got %q", out)
	}
	// Second call succeeds and creates the state dir, then persists only the
	// filtered (non-secret) variables.
	if _, err := callBash(t, tool, "export MY_PERSIST_2=zzz; echo second"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, bashStateName))
	if err != nil {
		t.Fatalf("state file missing after recovery: %v", err)
	}
	if strings.Contains(string(raw), "SAFEGUARD_") {
		t.Fatalf("SAFEGUARD_ secret leaked into state file after failed first call")
	}
	if !strings.Contains(string(raw), "zzz") {
		t.Fatalf("persistence broken after recover: %s", raw)
	}
}

// Finding #26: editor writes must be atomic, preserve mode, and insert must
// validate existence/regular-file like str_replace.
func TestEditorInsertGuardsAndPreservesMode(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "7", Workdir: workDir}
	ed := NewRunnerEditorTool(RunnerEditorConfig{Client: client})

	run := func(args map[string]any) (string, error) {
		b, _ := json.Marshal(args)
		return ed.Execute(context.Background(), b)
	}

	// insert on a missing file must return a clear error, not raw traceback.
	missing := filepath.Join(workDir, "missing.txt")
	_, err := run(map[string]any{"command": "insert", "path": missing, "insert_line": 0, "new_str": "x"})
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("insert missing: err=%v", err)
	}

	// insert on a directory must return a clear error.
	dir := filepath.Join(workDir, "adir")
	_ = os.MkdirAll(dir, 0o755)
	_, err = run(map[string]any{"command": "insert", "path": dir, "insert_line": 0, "new_str": "x"})
	if err == nil || !strings.Contains(err.Error(), "does not exist or is a directory") {
		t.Fatalf("insert dir: err=%v", err)
	}

	// insert on an executable file must preserve mode 0755.
	p := filepath.Join(workDir, "script.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := run(map[string]any{"command": "insert", "path": p, "insert_line": 1, "new_str": "echo mid"}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("insert changed mode: %o", fi.Mode().Perm())
	}
	got, _ := os.ReadFile(p)
	if !strings.Contains(string(got), "echo mid") {
		t.Fatalf("insert content missing: %q", got)
	}

	// Atomic write: temp files named .str-replace-* should not linger.
	entries, _ := os.ReadDir(workDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".str-replace-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

// Finding #26: str_replace preserves file mode through atomic replacement.
func TestEditorStrReplacePreservesModeAndAtomicity(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "7", Workdir: workDir}
	ed := NewRunnerEditorTool(RunnerEditorConfig{Client: client})

	p := filepath.Join(workDir, "code.go")
	if err := os.WriteFile(p, []byte("package main\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"command": "str_replace", "path": p, "old_str": "main", "new_str": "other"})
	if _, err := ed.Execute(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode changed: %o", fi.Mode().Perm())
	}
	got, _ := os.ReadFile(p)
	if string(got) != "package other\n" {
		t.Fatalf("content: %q", got)
	}
}

// Finding #27: large file_text (>100KB) must not hit Linux MAX_ARG_STRLEN.
func TestEditorLargeFileTextSucceeds(t *testing.T) {
	workDir := t.TempDir()
	srv := newMockRunnerServer(t, workDir, nil)
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "7", Workdir: workDir}
	ed := NewRunnerEditorTool(RunnerEditorConfig{Client: client})

	// 200 KiB payload (well above the 128 KiB per-arg limit).
	var sb strings.Builder
	for i := 0; i < 4000; i++ {
		sb.WriteString("line content 0123456789abcdef\n")
	}
	content := sb.String()
	p := filepath.Join(workDir, "big.txt")
	b, _ := json.Marshal(map[string]any{"command": "create", "path": p, "file_text": content})
	if _, err := ed.Execute(context.Background(), b); err != nil {
		t.Fatalf("create large file failed: %v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(content))
	}
}

// The bash tool serializes calls; a cancelled context waiting on the lock
// must return promptly rather than deadlock/hang.
func TestBashToolCancelledContextDoesNotDeadlock(t *testing.T) {
	workDir := t.TempDir()
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	srv := newMockRunnerServer(t, workDir, func(req ExecRequest) mockResult {
		entered <- struct{}{}
		<-release
		return mockResult{ExitCode: 0, Stdout: "ok"}
	})
	client := &RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "1", Workdir: workDir}
	tool := NewRunnerBashTool(RunnerBashConfig{Client: client, Timeout: 5 * time.Second})

	done := make(chan error, 1)
	go func() {
		done <- func() error {
			_, err := callBash(t, tool, "echo first")
			return err
		}()
	}()
	// Wait until the first call is in-flight inside Exec.
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first call never reached runner")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	b, _ := json.Marshal(map[string]any{"command": "echo second"})
	start := time.Now()
	_, err := tool.Execute(ctx, b)
	if err == nil {
		t.Fatal("expected cancelled error while waiting for lock")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("cancelled call took too long: %v", time.Since(start))
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("first call hung")
	}
}

// Finding #27: request env chunks stay below the runner's per-variable limit
// and reassemble to the exact JSON payload.
func TestEditorRequestEnvChunksWithinLimit(t *testing.T) {
	raw := json.RawMessage(`{"command":"create","path":"/workspace/a","file_text":"` + strings.Repeat("x", 9000) + `"}`)
	env, err := editorRequestEnv(16000, "", raw)
	if err != nil {
		t.Fatal(err)
	}
	partsStr := env[editorPayloadPartsEnv]
	if partsStr == "" {
		t.Fatal("missing parts count")
	}
	var parts int
	if _, err := fmt.Sscanf(partsStr, "%d", &parts); err != nil || parts < 2 {
		t.Fatalf("expected multiple chunks, parts=%q err=%v", partsStr, err)
	}
	var joined strings.Builder
	for i := 0; i < parts; i++ {
		v, ok := env[fmt.Sprintf("%s%d", editorPayloadEnvPrefix, i)]
		if !ok {
			t.Fatalf("missing chunk %d", i)
		}
		if len(v) > editorRequestChunkBytes {
			t.Fatalf("chunk %d exceeds limit: %d > %d", i, len(v), editorRequestChunkBytes)
		}
		if len(v) > 8192 {
			t.Fatalf("chunk %d exceeds runner MaxEnvValueBytes: %d", i, len(v))
		}
		joined.WriteString(v)
	}
	if joined.String() != base64.StdEncoding.EncodeToString(raw) {
		t.Fatalf("chunks do not reassemble to the request payload")
	}
}
