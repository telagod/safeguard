package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestManageSkill functionally exercises manage_skill (action=create|write_file)
// against a temp skill dir (no DB needed — these tools only touch the filesystem).
func TestManageSkill(t *testing.T) {
	dir := t.TempDir()
	s := &Server{skillDir: dir}
	tool := s.toolManageSkill()

	// action=create writes a spec-compliant SKILL.md.
	in, _ := json.Marshal(map[string]any{
		"action": "create", "name": "my-skill", "description": "does X", "instructions": "## do\n1. a",
	})
	res, err := tool.Call(context.Background(), in, nil)
	if err != nil || res.IsError {
		t.Fatalf("manage_skill create: err=%v result=%+v", err, res)
	}
	md, err := os.ReadFile(filepath.Join(dir, "my-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("SKILL.md not written: %v", err)
	}
	if !strings.Contains(string(md), "name: my-skill") || !strings.Contains(string(md), "description: does X") || !strings.Contains(string(md), "1. a") {
		t.Fatalf("SKILL.md content:\n%s", md)
	}

	// creating the same skill again fails.
	if r, _ := tool.Call(context.Background(), in, nil); !r.IsError {
		t.Fatal("duplicate create should error")
	}

	// invalid name rejected.
	bad, _ := json.Marshal(map[string]any{"action": "create", "name": "Bad Name", "description": "x"})
	if r, _ := tool.Call(context.Background(), bad, nil); !r.IsError {
		t.Fatal("invalid skill name should error")
	}

	// action=write_file writes a nested script; path traversal is rejected.
	up, _ := json.Marshal(map[string]any{"action": "write_file", "name": "my-skill", "file": "scripts/run.py", "content": "print(1)"})
	if r, err := tool.Call(context.Background(), up, nil); err != nil || r.IsError {
		t.Fatalf("manage_skill write_file: err=%v result=%+v", err, r)
	}
	got, err := os.ReadFile(filepath.Join(dir, "my-skill", "scripts", "run.py"))
	if err != nil || string(got) != "print(1)" {
		t.Fatalf("nested file not written: %v %q", err, got)
	}
	evil, _ := json.Marshal(map[string]any{"action": "write_file", "name": "my-skill", "file": "../escape.txt", "content": "x"})
	if r, _ := tool.Call(context.Background(), evil, nil); !r.IsError {
		t.Fatal("path traversal should be rejected")
	}

	// unknown action rejected with an actionable error.
	unknown, _ := json.Marshal(map[string]any{"action": "delete", "name": "my-skill"})
	if r, _ := tool.Call(context.Background(), unknown, nil); !r.IsError || !strings.Contains(r.Flatten(), "action must be create or write_file") {
		t.Fatalf("unknown action result = %+v", r)
	}
}
