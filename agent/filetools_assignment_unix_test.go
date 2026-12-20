//go:build unix

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/sandbox"
)

func TestWorkerFileIsolation(t *testing.T) {
	checkWorkerFileIsolation(t, t.TempDir())
}

// Every target is readable by the test identity. Only the worker assignment
// and the confined handles should prevent reads across intents.
func checkWorkerFileIsolation(t *testing.T, base string) {
	t.Helper()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(nil) })
	task := filepath.Join(base, "tasks", "1")
	main, own, peer := filepath.Join(task, "main"), filepath.Join(task, "i3"), filepath.Join(task, "i4")
	spill := TaskSpillDir(base, "1")
	mine := filepath.Join(spill, "i3", "own.txt")
	other := filepath.Join(spill, "i4", "other.txt")
	legacy := filepath.Join(spill, "legacy.txt")
	private := filepath.Join(peer, "private.txt")
	for path, data := range map[string]string{
		mine:                                 "mine",
		other:                                "peer output",
		legacy:                               "legacy output",
		private:                              "peer file",
		filepath.Join(own, "own.txt"):        "mine",
		filepath.Join(peer, "peer-only.txt"): "peer file",
		filepath.Join(main, "main.txt"):      "main file",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../i4", filepath.Join(own, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(private, filepath.Join(own, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../i4", filepath.Join(spill, "i3", "link")); err != nil {
		t.Fatal(err)
	}
	assignment := RunInfo{TaskID: 1, IntentID: 3}
	contextFor := func(leaf string, ri RunInfo) context.Context {
		return WithRunInfo(WithSandboxRunInfo(context.Background(), SandboxRunInfo{
			TaskID: "1", TaskDir: task, RunDir: leaf,
		}), ri)
	}
	ctx := contextFor("i3", assignment)
	tools := map[string]*confinedFileTool{}
	for _, tool := range defaultTools(base) {
		if f, ok := tool.(*confinedFileTool); ok {
			f.assigned = assignment
			tools[f.Name()] = f
		}
	}
	call := func(c context.Context, dir, tool, path string) actool.Result {
		t.Helper()
		pattern := "peer"
		if tool == "Glob" {
			pattern = "**/*.txt"
		}
		raw, _ := json.Marshal(map[string]string{"file_path": path, "path": path, "pattern": pattern, "output_mode": "content", "content": "changed"})
		out, err := tools[tool].Call(c, raw, &actool.ToolContext{WorkingDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, p := range []string{"own.txt", "/workspace/i3/own.txt", mine} {
		if out := call(ctx, own, "Read", p); out.IsError || !strings.Contains(out.Flatten(), "mine") {
			t.Errorf("own file %s: %s", p, out.Flatten())
		}
	}
	for _, path := range []string{private, "../i4/private.txt", "/workspace/i4/private.txt", "/workspace/main/main.txt",
		"link/private.txt", "hardlink", other, legacy, filepath.Join(spill, "i3", "link", "other.txt")} {
		for _, name := range []string{"Read", "Write"} {
			if out := call(ctx, own, name, path); !out.IsError {
				t.Errorf("%s allowed %s", name, path)
			}
		}
	}
	for _, path := range []string{peer, main, spill, filepath.Join(spill, "i4"), "link"} {
		if out := call(ctx, own, "LS", path); !out.IsError {
			t.Errorf("listed %s", path)
		}
	}
	for _, name := range []string{"Grep", "Glob"} {
		for _, path := range []string{".", peer, spill} {
			out := call(ctx, own, name, path)
			if strings.Contains(out.Flatten(), "peer file") || strings.Contains(out.Flatten(), "peer output") || strings.Contains(out.Flatten(), "peer-only.txt") {
				t.Errorf("%s exposed sibling content through %s", name, path)
			}
		}
	}
	for _, stale := range []context.Context{ctx, context.Background(), contextFor("i4", RunInfo{TaskID: 1, IntentID: 4})} {
		if out := call(stale, peer, "Read", "peer-only.txt"); !out.IsError {
			t.Error("worker accepted a changed SDK working directory")
		}
	}
	if out := call(contextFor("i4", assignment), own, "Read", "own.txt"); !out.IsError {
		t.Error("worker accepted inconsistent sandbox attribution")
	}
	set := &ToolSet{workBase: base, taskID: 1, ownerNode: 3}
	if err := set.checkImportRoot(ctx, peer); err == nil {
		t.Error("worker import accepted a changed working directory")
	}
	for _, open := range []func(string, string, string) (*os.File, error){openBbotOutput, openScanOutputInBase} {
		for _, path := range []string{"link/private.txt", "hardlink"} {
			if f, err := open(base, own, path); err == nil {
				f.Close()
				t.Errorf("import opened %s", path)
			}
		}
	}
	// A separate main/planner tool keeps task-wide output review.
	tools["Read"].assigned = RunInfo{}
	for path, want := range map[string]string{mine: "mine", other: "peer output", legacy: "legacy output"} {
		out := call(contextFor("main", RunInfo{TaskID: 1}), main, "Read", path)
		if out.IsError || !strings.Contains(out.Flatten(), want) {
			t.Errorf("main cannot review %s: %s", path, out.Flatten())
		}
	}
}
