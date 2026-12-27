package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrReplaceEditorSemantics(t *testing.T) {
	dir := t.TempDir()
	tool := NewStrReplaceEditor(EditorConfig{Root: dir})
	run := func(payload map[string]any) (string, error) {
		b, _ := json.Marshal(payload)
		return tool.Execute(context.Background(), b)
	}
	p := filepath.Join(dir, "notes.txt")
	out, err := run(map[string]any{"command": "create", "path": p, "file_text": "alpha\nbeta\ngamma\n"})
	if err != nil || !strings.Contains(out, "New file created successfully") {
		t.Fatalf("create: %q %v", out, err)
	}
	// Cannot create twice.
	if _, err := run(map[string]any{"command": "create", "path": p, "file_text": "x"}); err == nil {
		t.Fatal("create over existing file must fail")
	}
	// View with range.
	out, err = run(map[string]any{"command": "view", "path": p, "view_range": []int{2, 3}})
	if err != nil || !strings.Contains(out, "2  beta") || !strings.Contains(out, "3  gamma") {
		t.Fatalf("view range: %q %v", out, err)
	}
	// str_replace unique.
	if _, err := run(map[string]any{"command": "str_replace", "path": p, "old_str": "beta", "new_str": "BETA"}); err != nil {
		t.Fatal(err)
	}
	// Ambiguous replace fails and leaves file intact.
	_, _ = run(map[string]any{"command": "create", "path": filepath.Join(dir, "dup.txt"), "file_text": "x\nx\n"})
	if _, err := run(map[string]any{"command": "str_replace", "path": filepath.Join(dir, "dup.txt"), "old_str": "x", "new_str": "y"}); err == nil || !strings.Contains(err.Error(), "Multiple occurrences") {
		t.Fatalf("ambiguous replace: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "dup.txt"))
	if string(b) != "x\nx\n" {
		t.Fatalf("ambiguous replace modified file: %q", b)
	}
	// Insert.
	if _, err := run(map[string]any{"command": "insert", "path": p, "insert_line": 0, "new_str": "top"}); err != nil {
		t.Fatal(err)
	}
	// Relative path rejected.
	if _, err := run(map[string]any{"command": "view", "path": "notes.txt"}); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Fatalf("relative path: %v", err)
	}
	// Escape workspace root rejected.
	if _, err := run(map[string]any{"command": "view", "path": "/etc/hostname"}); err == nil {
		t.Fatal("path outside Root must be rejected")
	}
}

func TestPersistentBashLocalKeepsStateAcrossCalls(t *testing.T) {
	dir := t.TempDir()
	tool := NewPersistentBash(BashConfig{CWD: dir, Timeout: 15000 * 1000 * 1000})
	defer func() { _ = tool }()
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	runBash := func(cmd string) string {
		b, _ := json.Marshal(map[string]any{"command": cmd})
		out, err := tool.Execute(ctx, b)
		if err != nil {
			t.Fatalf("bash %q err: %v", cmd, err)
		}
		return out
	}

	out := runBash("export MYVAR=hello123 && cd /tmp && pwd")
	if !strings.Contains(out, "/tmp") {
		t.Fatalf("first command output: %q", out)
	}
	// Second call must still see cwd=/tmp and MYVAR=hello123 (same persistent shell).
	out = runBash("pwd && echo VAL=$MYVAR")
	if !strings.Contains(out, "VAL=hello123") {
		t.Fatalf("shell env not persistent: %q", out)
	}
	if !strings.Contains(strings.TrimSpace(out), "/tmp") {
		t.Fatalf("shell cwd not persistent: %q", out)
	}
	// Non-zero command exit code reported (shell stays alive).
	out = runBash("(exit 7)")
	if !strings.Contains(out, "[exit code: 7]") {
		t.Fatalf("exit code marker missing: %q", out)
	}
	// Exiting the shell itself resets it and reports shell exit, then recovers next call.
	out = runBash("exit 7")
	if !strings.Contains(out, "[shell exited: code 7]") {
		t.Fatalf("shell exit marker missing: %q", out)
	}
	out = runBash("echo recovered")
	if !strings.Contains(out, "recovered") {
		t.Fatalf("shell did not recover after exit: %q", out)
	}
}
