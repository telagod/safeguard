package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/sandbox"
)

type fakeShellRunner struct {
	mu    sync.Mutex
	calls []sandbox.ExecRequest
	fn    func(taskID string, req sandbox.ExecRequest) (sandbox.ExecResponse, error)
}

func (f *fakeShellRunner) Exec(_ context.Context, taskID string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(taskID, req)
	}
	return sandbox.ExecResponse{}, nil
}

func (f *fakeShellRunner) recorded() []sandbox.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]sandbox.ExecRequest, len(f.calls))
	copy(out, f.calls)
	return out
}

// The real tmux client, server and shells share only this test's home and socket.
type realTmuxRunner struct {
	workDir, taskID  string
	tmux, bash, path string
}

func (r *realTmuxRunner) command(ctx context.Context, args ...string) *exec.Cmd {
	argv := []string{"-S", filepath.Join(r.workDir, "tmux.sock"), "-f", os.DevNull}
	cmd := exec.CommandContext(ctx, r.tmux, append(argv, args...)...)
	cmd.Dir = r.workDir
	cmd.Env = []string{"HOME=" + r.workDir, "TMPDIR=" + r.workDir, "SHELL=" + r.bash,
		"PATH=" + r.path, "TERM=xterm", "LANG=C.UTF-8"}
	return cmd
}

func (r *realTmuxRunner) Exec(ctx context.Context, taskID string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
	if taskID != r.taskID || len(req.Argv) < 4 || !slices.Equal(req.Argv[:3], []string{"tmux", "-S", sandboxShellSocket(r.taskID)}) {
		return sandbox.ExecResponse{}, fmt.Errorf("tmux test received a command outside its task socket")
	}
	argv := slices.Clone(req.Argv[3:])
	if len(argv) >= 2 && argv[0] == "-f" && argv[1] == os.DevNull {
		argv = argv[2:]
	}
	if len(argv) == 0 || strings.HasPrefix(argv[0], "-") {
		return sandbox.ExecResponse{}, fmt.Errorf("unexpected tmux test client options")
	}
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == "-c" && argv[i+1] == "/workspace" {
			argv[i+1] = r.workDir
		}
	}
	cmd := r.command(ctx, argv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if ok := errorAs(err, &exitErr); ok {
			code = exitErr.ExitCode()
			err = nil
		}
	}
	return sandbox.ExecResponse{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code}, err
}

func errorAs(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}

func findShellTool(t *testing.T, name string) actool.CoreTool {
	t.Helper()
	for _, tl := range SandboxShellSessionTools() {
		if tl.Name() == name {
			return tl
		}
	}
	t.Fatalf("missing tool %q", name)
	return nil
}

func resultText(r actool.Result) string {
	var b strings.Builder
	for _, blk := range r.Content {
		b.WriteString(blk.Text)
	}
	return b.String()
}

func TestSandboxInteractiveShellOptInDefaultOff(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want bool
	}{
		{"", false},
		{"0", false},
		{"false", false},
		{"1", true},
		{"true", true},
		{"ON", true},
		{"yes", true},
	} {
		t.Run("val="+tc.val, func(t *testing.T) {
			t.Setenv(SandboxInteractiveShellEnv, tc.val)
			if got := SandboxInteractiveShellEnabled(); got != tc.want {
				t.Fatalf("SandboxInteractiveShellEnabled(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

func TestSandboxShellToolsFailClosedWithoutSandboxOrContext(t *testing.T) {
	prev := CurrentSandboxExecutor()
	t.Cleanup(func() { SetSandboxExecutor(prev) })

	openTool := findShellTool(t, "shell_open")

	// 1. Sandbox off -> refuses without local fallback.
	SetSandboxExecutor(nil)
	res, err := openTool.Call(t.Context(), json.RawMessage(`{"command":"python3"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(resultText(res), "ARTEX_SANDBOX=required") {
		t.Fatalf("expected sandbox-required error, got %+v", res)
	}

	// 2. Sandbox required, missing task context -> fails closed with zero runner calls.
	runner := &fakeShellRunner{}
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	res, err = openTool.Call(t.Context(), json.RawMessage(`{"command":"python3"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(resultText(res), "sandbox") {
		t.Fatalf("expected missing sandbox context error, got %+v", res)
	}
	if len(runner.recorded()) != 0 {
		t.Fatalf("runner must not be called without sandbox context, got %d calls", len(runner.recorded()))
	}

	// 3. Globally disabled -> fails closed.
	t.Setenv("AGENT_CORE_DISABLE_INTERACTIVE_SHELL", "1")
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "42", TaskDir: "/data/tasks/42"})
	res, err = openTool.Call(ctx, json.RawMessage(`{"command":"python3"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(resultText(res), "globally disabled") {
		t.Fatalf("expected globally disabled error, got %+v", res)
	}
}

func TestSandboxShellRejectsBadSessionIDsKeysAndModes(t *testing.T) {
	prev := CurrentSandboxExecutor()
	t.Cleanup(func() { SetSandboxExecutor(prev) })
	runner := &fakeShellRunner{}
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "77", TaskDir: "/data/tasks/77"})

	sendTool := findShellTool(t, "shell_send")
	readTool := findShellTool(t, "shell_read")
	closeTool := findShellTool(t, "shell_close")
	openTool := findShellTool(t, "shell_open")

	for _, input := range []string{`{"mode":"interactive"}`, `{"mode":"interactive","command":"  "}`} {
		res, err := openTool.Call(ctx, json.RawMessage(input), nil)
		if err != nil || !res.IsError || len(runner.recorded()) != 0 {
			t.Fatal("empty interactive command reached the runner")
		}
	}

	for _, badID := range []string{"", "-t", "s1:0.0", "s1;id", "../s1", "foo"} {
		for _, tl := range []actool.CoreTool{readTool, closeTool} {
			res, err := tl.Call(ctx, json.RawMessage(`{"session_id":`+mustJSONStr(t, badID)+`}`), nil)
			if err != nil {
				t.Fatal(err)
			}
			if !res.IsError {
				t.Errorf("%s accepted invalid session_id %q", tl.Name(), badID)
			}
		}
		res, err := sendTool.Call(ctx, json.RawMessage(`{"session_id":`+mustJSONStr(t, badID)+`,"text":"id"}`), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError {
			t.Errorf("shell_send accepted invalid session_id %q", badID)
		}
	}

	res, _ := sendTool.Call(ctx, json.RawMessage(`{"session_id":"s1","keys":["not-a-key"]}`), nil)
	if !res.IsError || !strings.Contains(resultText(res), "unknown key") {
		t.Fatalf("expected unknown key error, got %+v", res)
	}

	res, _ = sendTool.Call(ctx, json.RawMessage(`{"session_id":"s1","hex":["0xZZ"]}`), nil)
	if !res.IsError || !strings.Contains(resultText(res), "invalid hex") {
		t.Fatalf("expected invalid hex error, got %+v", res)
	}

	for _, mode := range []string{"dispatch", "monitor", "bogus"} {
		res, _ = openTool.Call(ctx, json.RawMessage(`{"command":"python3","mode":"`+mode+`"}`), nil)
		if !res.IsError {
			t.Errorf("shell_open accepted unsupported mode %q", mode)
		}
	}

	if len(runner.recorded()) != 0 {
		t.Fatalf("invalid inputs must not invoke runner, got %d calls", len(runner.recorded()))
	}
}

func TestSandboxShellEnforcesMaxSessionsCap(t *testing.T) {
	prev := CurrentSandboxExecutor()
	t.Cleanup(func() { SetSandboxExecutor(prev) })
	runner := &fakeShellRunner{
		fn: func(_ string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
			if slices.Contains(req.Argv, "list-sessions") {
				var lines []string
				for i := 1; i <= sandboxShellMaxSessions; i++ {
					lines = append(lines, "s"+string(rune('0'+i))+"\t0\tbash")
				}
				return sandbox.ExecResponse{Stdout: strings.Join(lines, "\n")}, nil
			}
			return sandbox.ExecResponse{}, nil
		},
	}
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "99", TaskDir: "/data/tasks/99"})

	res, err := findShellTool(t, "shell_open").Call(ctx, json.RawMessage(`{"command":"python3"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(resultText(res), "maximum concurrent interactive sessions") {
		t.Fatalf("expected session cap error, got %+v", res)
	}
}

func TestSandboxShellFullLifecycleUsesExactTargetsAndHexSend(t *testing.T) {
	prev := CurrentSandboxExecutor()
	t.Cleanup(func() { SetSandboxExecutor(prev) })

	sessions := map[string]bool{}
	paneOutput := "Python 3.11\n>>> "
	runner := &fakeShellRunner{
		fn: func(taskID string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
			if taskID != "task-7" {
				t.Errorf("unexpected taskID %q", taskID)
			}
			if len(req.Argv) < 4 || req.Argv[0] != "tmux" || req.Argv[1] != "-S" || req.Argv[2] != "/tmp/artex-shell-task-7.sock" {
				t.Errorf("unexpected tmux prefix argv: %#v", req.Argv)
			}
			switch {
			case slices.Contains(req.Argv, "list-sessions"):
				if len(sessions) == 0 {
					return sandbox.ExecResponse{ExitCode: 1, Stderr: "no server running"}, nil
				}
				var lines []string
				for sid := range sessions {
					lines = append(lines, sid+"\t0\tpython3")
				}
				return sandbox.ExecResponse{Stdout: strings.Join(lines, "\n")}, nil
			case slices.Contains(req.Argv, "new-session"):
				idx := slices.Index(req.Argv, "-s")
				sessions[req.Argv[idx+1]] = true
				return sandbox.ExecResponse{}, nil
			case req.Argv[3] == "has-session":
				sid := strings.TrimPrefix(req.Argv[5], "=")
				if !strings.HasPrefix(req.Argv[5], "=") {
					t.Errorf("has-session must use exact target '=sid', got %q", req.Argv[5])
				}
				if sessions[sid] {
					return sandbox.ExecResponse{}, nil
				}
				return sandbox.ExecResponse{ExitCode: 1}, nil
			case req.Argv[3] == "display-message":
				if !strings.HasPrefix(req.Argv[6], "=") || !strings.HasSuffix(req.Argv[6], ":") {
					t.Errorf("display-message must use exact pane target '=sid:', got %q", req.Argv[6])
				}
				return sandbox.ExecResponse{Stdout: "0\t"}, nil
			case req.Argv[3] == "send-keys":
				if !strings.HasPrefix(req.Argv[5], "=") || !strings.HasSuffix(req.Argv[5], ":") {
					t.Errorf("send-keys must use exact pane target '=sid:', got %q", req.Argv[5])
				}
				paneOutput += "SELECT 1;\n>>> "
				return sandbox.ExecResponse{}, nil
			case req.Argv[3] == "capture-pane":
				return sandbox.ExecResponse{Stdout: paneOutput}, nil
			case req.Argv[3] == "kill-session":
				if !strings.HasPrefix(req.Argv[5], "=") {
					t.Errorf("kill-session must use exact target '=sid', got %q", req.Argv[5])
				}
				delete(sessions, strings.TrimPrefix(req.Argv[5], "="))
				return sandbox.ExecResponse{}, nil
			default:
				t.Errorf("unexpected tmux argv: %#v", req.Argv)
				return sandbox.ExecResponse{ExitCode: 1}, nil
			}
		},
	}
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "task-7", TaskDir: "/data/tasks/task-7"})
	tc := &actool.ToolContext{WorkingDir: "/data/tasks/task-7/i5"}

	openRes, err := findShellTool(t, "shell_open").Call(ctx, json.RawMessage(`{"command":"python3","mode":"interactive","prompt_regex":">>>\\s*$"}`), tc)
	if err != nil || openRes.IsError {
		t.Fatalf("shell_open failed: %v %+v", err, openRes)
	}
	var opened struct {
		SessionID string `json:"session_id"`
		DoneBy    string `json:"done_by"`
	}
	if err := json.Unmarshal([]byte(resultText(openRes)), &opened); err != nil {
		t.Fatal(err)
	}
	if !validSandboxSessionID(opened.SessionID) || opened.DoneBy != "prompt" {
		t.Fatalf("unexpected open result: %+v", opened)
	}

	sendRes, err := findShellTool(t, "shell_send").Call(ctx, json.RawMessage(`{"session_id":"`+opened.SessionID+`","text":"SELECT 1;","submit":true,"prompt_regex":">>>\\s*$"}`), tc)
	if err != nil || sendRes.IsError {
		t.Fatalf("shell_send failed: %v %+v", err, sendRes)
	}

	// Verify trailing ';' (0x3b) was encoded via -H hex send-keys.
	foundHexSemicolon := false
	for _, c := range runner.recorded() {
		if len(c.Argv) >= 8 && c.Argv[3] == "send-keys" && c.Argv[6] == "-H" && slices.Contains(c.Argv[7:], "3b") {
			foundHexSemicolon = true
		}
	}
	if !foundHexSemicolon {
		t.Fatal("expected shell_send text 'SELECT 1;' to be encoded with tmux send-keys -H including 3b")
	}

	closeRes, err := findShellTool(t, "shell_close").Call(ctx, json.RawMessage(`{"session_id":"`+opened.SessionID+`"}`), tc)
	if err != nil || closeRes.IsError || !strings.Contains(resultText(closeRes), `"closed":true`) {
		t.Fatalf("shell_close failed: %v %+v", err, closeRes)
	}
}

func TestSandboxShellPaneState(t *testing.T) {
	const unknown = -1
	for _, tc := range []struct {
		name, snapshot string
		running        bool
		code           int
	}{
		{"running_ignores_pending_status", "0\t\t\t7\n", true, unknown},
		{"native_wins", "1\t7\t\t0\n", false, 7},
		{"native_zero", "1\t0\t\t7\n", false, 0},
		{"signal_wins", "1\t\t15\t0\n", false, 143},
		{"unknown_signal", "1\t\tinvalid\t0\n", false, unknown},
		{"native_unparseable", "1\tbad\t\t0\n", false, unknown},
		{"native_overflow", "1\t256\t\t0\n", false, unknown},
		{"missing", "1\t\t\t\n", false, unknown},
		{"saved", "1\t\t\t7\n", false, 7},
		{"saved_zero", "1\t\t\t0\n", false, 0},
		{"saved_max", "1\t\t\t255\n", false, 255},
		{"saved_overflow", "1\t\t\t256\n", false, unknown},
		{"saved_negative", "1\t\t\t-1\n", false, unknown},
		{"saved_extra_field", "1\t\t\t0\t7\n", false, unknown},
		{"saved_multiline", "1\t\t\t0\n7\n", false, unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			running, code, err := sandboxTmuxPaneState(tc.snapshot)
			got := unknown
			if code != nil {
				got = *code
			}
			if err != nil || running != tc.running || got != tc.code {
				t.Fatalf("unexpected state for %q, running=%v, exit=%d, err=%v", tc.snapshot, running, got, err)
			}
		})
	}
	if _, code, err := sandboxTmuxPaneState("unknown\t0\t\t0\n"); err == nil || code != nil {
		t.Fatal("malformed pane state supplied an exit code")
	}
}

func TestSandboxShellReadRejectsPrivateStatusText(t *testing.T) {
	const canary = "synthetic-private-value"
	prev := CurrentSandboxExecutor()
	t.Cleanup(func() { SetSandboxExecutor(prev) })
	runner := &fakeShellRunner{fn: func(_ string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
		if len(req.Argv) < 4 || req.Argv[0] != "tmux" || strings.Contains(strings.Join(req.Argv, " "), canary) {
			t.Fatal("read exposed private status data or invoked a different executable")
		}
		switch req.Argv[3] {
		case "has-session":
			return sandbox.ExecResponse{}, nil
		case "display-message":
			return sandbox.ExecResponse{Stdout: "1\t\t\tpassword=" + canary + "\n"}, nil
		case "capture-pane":
			return sandbox.ExecResponse{Stdout: "finished"}, nil
		default:
			t.Fatal("read attempted to modify or replay a session")
			return sandbox.ExecResponse{}, nil
		}
	}}
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "test", TaskDir: "/data/tasks/test"})
	res, err := findShellTool(t, "shell_read").Call(ctx, json.RawMessage(`{"session_id":"s1"}`), nil)
	body := resultText(res)
	if err != nil || res.IsError || !strings.Contains(body, "finished") || strings.Contains(body, canary) ||
		strings.Contains(body, "exit_code") || len(runner.recorded()) != 3 {
		t.Fatal("invalid private status must be discarded without replaying the command")
	}
}

// Exercise the fixture's containment without starting a process or needing tmux.
func TestSyntheticTmuxClientIsolation(t *testing.T) {
	dir := t.TempDir()
	r := realTmuxRunner{workDir: dir, tmux: filepath.Join(dir, "tmux"), bash: filepath.Join(dir, "bash"), path: dir}
	t.Setenv("TMUX_TEST_CANARY", "private-parent-value")
	cmd := r.command(t.Context(), "list-sessions")
	if cmd.Dir != dir || !slices.Equal(cmd.Args, []string{r.tmux, "-S", filepath.Join(dir, "tmux.sock"), "-f", os.DevNull, "list-sessions"}) {
		t.Fatal("tmux client escaped the private working directory, configuration or socket")
	}
	if len(cmd.Env) != 6 || !slices.Contains(cmd.Env, "HOME="+dir) || !slices.Contains(cmd.Env, "TMPDIR="+dir) ||
		!slices.Contains(cmd.Env, "PATH="+dir) || slices.Contains(cmd.Environ(), "TMUX_TEST_CANARY=private-parent-value") {
		t.Fatal("tmux client environment was not isolated")
	}
}

// TestSandboxShellRealTmuxIntegration runs against the real tmux binary when
// installed, proving:
//  1. Trailing ';' in shell_send.text is preserved verbatim (SELECT 1;).
//  2. Trailing '\;' in shell_open.command is preserved verbatim.
//  3. A stale session_id (e.g. s1) never writes to or kills another session
//     sharing its prefix (e.g. s10).
//  4. A command that exits immediately stays readable with running=false and
//     its exact exit_code via remain-on-exit.
func TestSandboxShellRealTmuxIntegration(t *testing.T) {
	bins := map[string]string{}
	var dirs []string
	for _, name := range []string{"tmux", "bash", "base64", "cat"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s not installed on this host", name)
		}
		bins[name] = bin
		if !slices.Contains(dirs, filepath.Dir(bin)) {
			dirs = append(dirs, filepath.Dir(bin))
		}
	}

	prev := CurrentSandboxExecutor()
	t.Cleanup(func() { SetSandboxExecutor(prev) })

	workDir := t.TempDir()
	const taskID = "realtmux"
	runner := &realTmuxRunner{workDir: workDir, taskID: taskID, tmux: bins["tmux"],
		bash: bins["bash"], path: strings.Join(dirs, string(os.PathListSeparator))}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := runner.command(ctx, "kill-server").Run(); err != nil && !t.Failed() {
			t.Errorf("stop private tmux server: %v", err)
		}
	})

	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: taskID, TaskDir: workDir})
	tc := &actool.ToolContext{WorkingDir: workDir}

	openTool := findShellTool(t, "shell_open")
	sendTool := findShellTool(t, "shell_send")
	readTool := findShellTool(t, "shell_read")
	closeTool := findShellTool(t, "shell_close")

	// 1. Immediate exit remains inspectable with exit_code=7 and trailing '\;' intact.
	res, err := openTool.Call(ctx, json.RawMessage(`{"command":"printf 'esc=%s\\n' 'ok\\;'; exit 7","mode":"interactive","quiet_ms":300,"startup_grace_ms":3000}`), tc)
	if err != nil || res.IsError {
		t.Fatalf("immediate-exit shell_open failed: %v %+v", err, res)
	}
	var imm struct {
		SessionID string `json:"session_id"`
		State     string `json:"state"`
		Running   bool   `json:"running"`
		ExitCode  *int   `json:"exit_code"`
		Output    string `json:"output"`
	}
	if err := json.Unmarshal([]byte(resultText(res)), &imm); err != nil {
		t.Fatal(err)
	}
	if imm.Running || imm.State != "exited" || imm.ExitCode == nil || *imm.ExitCode != 7 {
		t.Fatalf("expected exited with code 7, got %+v", imm)
	}
	saved, err := runner.command(ctx, "display-message", "-p", "-t", "="+imm.SessionID+":", "#{@safeguard_exit_status}").Output()
	if err != nil || string(saved) != "7\n" {
		t.Fatalf("pane did not retain just the numeric exit status: %v", err)
	}
	if n := strings.Count(imm.Output, `esc=ok\;`); n != 1 {
		t.Fatalf("expected a single intact backslash-semicolon result, got %d", n)
	}

	// 2. Open cat session and verify trailing ';' in shell_send.text is preserved verbatim.
	catRes, err := openTool.Call(ctx, json.RawMessage(`{"command":"cat","mode":"hands-free"}`), tc)
	if err != nil || catRes.IsError {
		t.Fatalf("cat shell_open failed: %v %+v", err, catRes)
	}
	var catSess struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(resultText(catRes)), &catSess); err != nil || !validSandboxSessionID(catSess.SessionID) {
		t.Fatalf("invalid cat session: %v", err)
	}

	sendRes, err := sendTool.Call(ctx, json.RawMessage(`{"session_id":"`+catSess.SessionID+`","text":"SELECT 1;","submit":true,"quiet_ms":400,"timeout_ms":4000}`), tc)
	if err != nil || sendRes.IsError {
		t.Fatalf("shell_send SELECT 1; failed: %v %+v", err, sendRes)
	}
	if !strings.Contains(resultText(sendRes), "SELECT 1;") {
		t.Fatalf("trailing semicolon was stripped! output=%s", resultText(sendRes))
	}

	// 3. Exact target isolation: create s9001 directly on the same socket, ensure
	// closed/nonexistent s900 cannot read, send to, or kill s9001.
	if err := runner.command(ctx, "new-session", "-d", "-s", "s9001", "-x", "80", "-y", "24", "--", "cat").Run(); err != nil {
		t.Fatalf("spawn s9001: %v", err)
	}
	_ = runner.command(ctx, "kill-session", "-t", "=s900").Run()

	if r, _ := readTool.Call(ctx, json.RawMessage(`{"session_id":"s900"}`), tc); !r.IsError {
		t.Fatalf("stale session s900 read s9001: %+v", r)
	}
	if r, _ := sendTool.Call(ctx, json.RawMessage(`{"session_id":"s900","text":"SHOULD_NOT_HIT_S9001","submit":true,"wait":false}`), tc); !r.IsError {
		t.Fatalf("stale session s900 wrote to s9001: %+v", r)
	}
	if r, _ := closeTool.Call(ctx, json.RawMessage(`{"session_id":"s900"}`), tc); !r.IsError {
		t.Fatalf("stale session s900 closed s9001: %+v", r)
	}
	// s9001 must still be alive and clean.
	r9001, err := readTool.Call(ctx, json.RawMessage(`{"session_id":"s9001"}`), tc)
	if err != nil || r9001.IsError || strings.Contains(resultText(r9001), "SHOULD_NOT_HIT_S9001") {
		t.Fatalf("s9001 was affected by stale s900 calls: %v %+v", err, r9001)
	}
}

func mustJSONStr(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
