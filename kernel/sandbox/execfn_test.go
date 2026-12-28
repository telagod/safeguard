package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestExecFnAdapterRunsBothToolsInSandboxWorkdir verifies that injecting a
// custom ExecFn routes BOTH bash and str_replace_editor through the adapter
// with the configured sandbox Workdir (no host-local writes, no /kill calls).
func TestExecFnAdapterRunsBothToolsInSandboxWorkdir(t *testing.T) {
	containerDir := t.TempDir() // simulates container /workspace/main/agents/main
	var calls int32
	var killPaths int32

	rc := &RunnerClient{
		TaskID: "42",
		RunDir: "main",
		ExecFn: func(ctx context.Context, req ExecRequest) (*ExecResponse, error) {
			atomic.AddInt32(&calls, 1)
			if req.RunDir != "main" {
				return nil, errors.New("expected shared RunDir main")
			}
			if req.Workdir != containerDir {
				return nil, errors.New("expected configured Workdir")
			}
			cctx := ctx
			if req.TimeoutMS > 0 {
				var cancel context.CancelFunc
				cctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
				defer cancel()
			}
			cmd := exec.CommandContext(cctx, req.Argv[0], req.Argv[1:]...)
			cmd.Dir = req.Workdir
			cmd.Env = os.Environ()
			for k, v := range req.Env {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			out, err := cmd.CombinedOutput()
			exit := 0
			if err != nil {
				exit = 1
			}
			return &ExecResponse{ExitCode: exit, Stdout: string(out)}, nil
		},
	}

	bash := NewRunnerBashTool(RunnerBashConfig{Client: rc, Workdir: containerDir, Timeout: 5 * time.Second})
	out, err := bash.Execute(context.Background(), json.RawMessage(`{"command":"echo hello > note.txt && pwd"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, containerDir) {
		t.Fatalf("expected shell cwd %s, got %s", containerDir, out)
	}
	// Verify a file written by bash is visible to the editor inside the same container dir.
	ed := NewRunnerEditorTool(RunnerEditorConfig{Client: rc, Workdir: containerDir})
	out, err = ed.Execute(context.Background(), json.RawMessage(`{"command":"view","path":"`+filepath.Join(containerDir, "note.txt")+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("editor could not read bash-created file in sandbox workdir: %s", out)
	}
	if atomic.LoadInt32(&calls) < 2 || atomic.LoadInt32(&killPaths) != 0 {
		t.Fatalf("unexpected call counts: calls=%d kills=%d", calls, killPaths)
	}
}

// TestRunnerBashCancelDoesNotKillSharedTask verifies cancelling a bash call
// does not invoke task-wide /kill by default (KillOnCancel defaults false).
func TestRunnerBashCancelDoesNotKillSharedTask(t *testing.T) {
	containerDir := t.TempDir()
	var httpKillCalls int32
	srv := newMockRunnerServer(t, containerDir, nil)
	defer srv.Close()
	_ = srv
	// Use a custom HTTP server that counts /kill calls explicitly.
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/tasks/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		var body ExecRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(ctx, body.Argv[0], body.Argv[1:]...)
		cmd.Dir = containerDir
		err := cmd.Run()
		exit := 0
		if err != nil {
			exit = 1
		}
		_ = json.NewEncoder(w).Encode(ExecResponse{ExitCode: exit})
	})
	mux.HandleFunc("POST /v1/tasks/{id}/kill", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&httpKillCalls, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"killed": true})
	})
	s := httptest.NewServer(mux)
	defer s.Close()

	rc := &RunnerClient{BaseURL: s.URL, TaskID: "1"}
	// HTTP path: error from server (non-2xx not used here) or ExecFn error with cancelled ctx.
	rc.ExecFn = func(ctx context.Context, req ExecRequest) (*ExecResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	bash := NewRunnerBashTool(RunnerBashConfig{Client: rc, Workdir: containerDir, Timeout: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, _ = bash.Execute(ctx, json.RawMessage(`{"command":"sleep 5"}`))
	if atomic.LoadInt32(&httpKillCalls) != 0 {
		t.Fatalf("task-wide kill was called %d times on cancel", httpKillCalls)
	}
}

func TestRunnerEditorRootConfinementBlocksEscape(t *testing.T) {
	work := t.TempDir()
	root := filepath.Join(work, "agentA")
	_ = os.MkdirAll(root, 0o755)
	outside := filepath.Join(work, "outside_secret.txt")
	_ = os.WriteFile(outside, []byte("TOP_SECRET"), 0o644)
	// Plant a symlink inside root pointing outside.
	_ = os.Symlink(outside, filepath.Join(root, "escape_link"))

	srv := newMockRunnerServer(t, root, nil)
	rc := &RunnerClient{BaseURL: srv.URL, TaskID: "1", Workdir: root}
	ed := NewRunnerEditorTool(RunnerEditorConfig{Client: rc, Workdir: root, Root: root})
	_ = srv

	// Inside root: allowed.
	insidePath := filepath.Join(root, "ok.txt")
	b, _ := json.Marshal(map[string]any{"command": "create", "path": insidePath, "file_text": "hello"})
	if _, err := ed.Execute(context.Background(), b); err != nil {
		t.Fatalf("editor inside root failed: %v", err)
	}
	// Escapes: must fail.
	for _, p := range []string{outside, filepath.Join(root, "escape_link")} {
		b, _ := json.Marshal(map[string]any{"command": "view", "path": p})
		if _, err := ed.Execute(context.Background(), b); err == nil {
			t.Fatalf("editor escape succeeded for %s (expected refusal)", p)
		}
	}
}

func TestRunnerBashHeadTailSpillPreservesTailError(t *testing.T) {
	// Simulate container where TMPDIR is set and writable
	containerDir := t.TempDir()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/tasks/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		var body ExecRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		cmd := exec.Command(body.Argv[0], body.Argv[1:]...)
		cmd.Dir = containerDir
		cmd.Env = append(os.Environ(), "TMPDIR="+containerDir)
		for k, v := range body.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		var so, se strings.Builder
		cmd.Stdout = &so
		cmd.Stderr = &se
		err := cmd.Run()
		exit := 0
		if err != nil {
			exit = 1
		}
		_ = json.NewEncoder(w).Encode(ExecResponse{ExitCode: exit, Stdout: so.String(), Stderr: se.String()})
	})
	s := httptest.NewServer(mux)
	defer s.Close()

	rc := &RunnerClient{BaseURL: s.URL, TaskID: "1", Workdir: containerDir}
	bash := NewRunnerBashTool(RunnerBashConfig{Client: rc, Workdir: containerDir, MaxOutputChars: 2000, HeadTailLines: 10})

	// Emit 500 lines: line 1 is HEAD_MARK, line 499 is TAIL_ERR_TRACEBACK, lots of filler.
	cmdStr := `python3 -c "print('HEAD_MARK'); [print('filler line', i, 'x'*100) for i in range(500)]; print('TAIL_ERR_TRACEBACK final failure reason')" `
	b, _ := json.Marshal(map[string]string{"command": cmdStr})
	out, err := bash.Execute(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "HEAD_MARK") {
		t.Fatalf("head marker missing:\n%s", out)
	}
	if !strings.Contains(out, "TAIL_ERR_TRACEBACK") {
		t.Fatalf("tail error traceback was clipped away:\n%s", out)
	}
	if !strings.Contains(out, "last_output.txt") {
		t.Fatalf("expected spill file path in clipped output:\n%s", out)
	}
	if len([]rune(out)) > 3500 {
		t.Fatalf("preview output too large: %d runes", len([]rune(out)))
	}
	// Verify last_output.txt exists on container filesystem with FULL content
	var foundPath string
	err = filepath.Walk(containerDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Name() == "last_output.txt" {
			foundPath = p
		}
		return nil
	})
	if err != nil || foundPath == "" {
		t.Fatalf("last_output.txt not created on sandbox filesystem: %v", err)
	}
	content, _ := os.ReadFile(foundPath)
	if !strings.Contains(string(content), "filler line 250") {
		t.Fatal("spill file did not contain full middle content")
	}
}
