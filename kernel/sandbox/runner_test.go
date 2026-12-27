package sandbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunnerBashToolExecutesInSandboxAndPersistsCWD(t *testing.T) {
	workDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing bearer token")
		}
		var body ExecRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		// Execute the real bash script locally to emulate the runner container.
		cmd := exec.Command("bash", body.Argv[1:]...)
		cmd.Dir = workDir
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		_ = json.NewEncoder(w).Encode(ExecResponse{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()})
	}))
	defer srv.Close()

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
	if len(gotExec.Argv) != 3 || gotExec.Argv[0] != "bash" {
		t.Fatalf("unexpected argv: %v", gotExec.Argv)
	}
	if strings.Contains(gotExec.Argv[2], "weird") {
		t.Fatalf("raw argument leaked into shell command string: %s", gotExec.Argv[2])
	}
}

func TestRunnerEditorScriptRealExecution(t *testing.T) {
	workDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body ExecRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		cmd := exec.Command("bash", body.Argv[1:]...)
		cmd.Dir = workDir
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		_ = json.NewEncoder(w).Encode(ExecResponse{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()})
	}))
	defer srv.Close()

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
