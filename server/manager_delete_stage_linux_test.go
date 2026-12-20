//go:build linux

package server

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// Mount all fixtures for a test together on one private thread. Leave the
// thread locked until the test goroutine exits so Go discards its namespace.
func mountTmpfs(t *testing.T, dirs ...string) {
	t.Helper()
	if os.Getenv("SAFEGUARD_ISOLATED_MOUNT_TEST") != "1" {
		t.Skip("requires an explicitly enabled disposable Linux VM")
	}
	if os.Geteuid() != 0 {
		t.Fatal("isolated mount tests require root")
	}
	runtime.LockOSThread()
	tid := syscall.Gettid()
	if err := syscall.Unshare(syscall.CLONE_NEWNS); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "size=8m"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if syscall.Gettid() != tid {
				t.Error("mount cleanup left its private namespace")
				return
			}
			if err := syscall.Unmount(dir, syscall.MNT_DETACH); err != nil {
				t.Error(err)
			}
		})
	}
}

func writeStageFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// stageFixtureFiles are the files task 78 (exploration 5) owns in every parent
// stageTaskFiles stages in.
var stageFixtureFiles = map[string]string{
	filepath.Join("tasks", "78", "main", "notes.txt"):                 "workspace",
	filepath.Join("spill", "tasks", "78", "output-1-1.txt"):           "spill",
	filepath.Join("transcripts", "exp5-main.jsonl"):                   "transcript",
	filepath.Join("transcripts", "exp5-worker-i2", "sidechain.jsonl"): "sidechain",
}

// The task workspace, spill and transcript parents can each be a separate mount.
// Staging, rollback and commit must stay on each source mount (no EXDEV).
func TestStageTaskFilesAcrossMounts(t *testing.T) {
	dataDir := t.TempDir()
	mountTmpfs(t, filepath.Join(dataDir, "tasks"), filepath.Join(dataDir, "spill", "tasks"), filepath.Join(dataDir, "transcripts"))
	for rel, body := range stageFixtureFiles {
		writeStageFixture(t, filepath.Join(dataDir, rel), body)
	}

	stage, err := stageTaskFiles(dataDir, "78", 5)
	if err != nil {
		t.Fatalf("stage across mounts: %v", err)
	}
	for rel := range stageFixtureFiles {
		assertPathMissing(t, filepath.Join(dataDir, rel))
	}
	if err := stage.rollback(); err != nil {
		t.Fatalf("rollback across mounts: %v", err)
	}
	for rel, body := range stageFixtureFiles {
		if got, err := os.ReadFile(filepath.Join(dataDir, rel)); err != nil || string(got) != body {
			t.Fatalf("%s after rollback = %q, %v; want %q", rel, got, err, body)
		}
	}

	deleted, err := deleteTaskFiles(dataDir, "78", 5)
	if err != nil || !deleted {
		t.Fatalf("delete across mounts: deleted=%v err=%v", deleted, err)
	}
	for rel := range stageFixtureFiles {
		assertPathMissing(t, filepath.Join(dataDir, rel))
	}
	for _, sub := range []string{"tasks", filepath.Join("spill", "tasks"), "transcripts"} {
		if left, _ := filepath.Glob(filepath.Join(dataDir, sub, ".delete-staging-*")); len(left) != 0 {
			t.Fatalf("staging left in %s: %v", sub, left)
		}
	}
}

// A deletion interrupted between staging and its commit leaves an owner-only
// staging directory in data/tasks. Preparing the executor drop at the next start
// must not share it with the executor group.
func TestShareRunDirsSkipsDeleteStagingAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	dataDir := t.TempDir()
	writeStageFixture(t, filepath.Join(dataDir, "tasks", "78", "main", "notes.txt"), "workspace")
	writeStageFixture(t, filepath.Join(dataDir, "tasks", "79", "main", "notes.txt"), "other task")
	if _, err := stageTaskFiles(dataDir, "78", 5); err != nil {
		t.Fatal(err)
	}
	stages, err := filepath.Glob(filepath.Join(dataDir, "tasks", ".delete-staging-78-*"))
	if err != nil || len(stages) != 1 {
		t.Fatalf("staging directories = %v (%v), want one", stages, err)
	}
	type snapshot struct {
		mode     os.FileMode
		uid, gid uint32
	}
	take := func() map[string]snapshot {
		out := map[string]snapshot{}
		err := filepath.Walk(stages[0], func(path string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			st := fi.Sys().(*syscall.Stat_t)
			out[path] = snapshot{fi.Mode(), st.Uid, st.Gid}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := take()
	if got := before[stages[0]].mode.Perm(); got != 0o700 {
		t.Fatalf("staging directory mode = %v, want 0700", got)
	}

	if err := shareRunDirs(dataDir, DefaultExecUID, os.Getgid()); err != nil {
		t.Fatalf("shareRunDirs: %v", err)
	}
	after := take()
	if len(after) != len(before) {
		t.Fatalf("staging entries changed: before %v, after %v", before, after)
	}
	for path, want := range before {
		if got := after[path]; got != want {
			t.Errorf("%s: %v uid %d gid %d after shareRunDirs, want %v uid %d gid %d", path, got.mode, got.uid, got.gid, want.mode, want.uid, want.gid)
		}
	}
	// A real task directory is still shared.
	checkDir(t, filepath.Join(dataDir, "tasks", "79", "main"), uint32(os.Getgid()), leafDirMode)
}

func TestRecoverTaskFileStagesRefusesSubmountsAsRoot(t *testing.T) {
	data := t.TempDir()
	tasks := filepath.Join(data, "tasks")
	chat := filepath.Join(data, "spill", "sessions")
	mountTmpfs(t, tasks, chat)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	bind := func(volume, dir string, f func() error) {
		t.Helper()
		source := filepath.Join(volume, ".source")
		target := filepath.Join(dir, "nested")
		writeStageFixture(t, filepath.Join(source, "body"), "private")
		writeStageFixture(t, filepath.Join(target, "body"), "original")
		writeStageFixture(t, filepath.Join(dir, "before"), "keep")
		must(syscall.Mount(source, target, "", syscall.MS_BIND, ""))
		func() {
			defer func() { must(syscall.Unmount(target, syscall.MNT_DETACH)) }()
			if err := f(); err == nil {
				t.Errorf("unexpectedly accepted a nested mount under %s", dir)
			}
			if got, err := os.ReadFile(filepath.Join(source, "body")); err != nil || string(got) != "private" {
				t.Fatal("mounted source changed")
			}
			if got, err := os.ReadFile(filepath.Join(dir, "before")); err != nil || string(got) != "keep" {
				t.Fatal("partially removed the tree")
			}
		}()
	}
	bind(chat, filepath.Join(chat, "conv-1"), func() error { return removeSessionSpill(data, "conv-1") })
	must(removeSessionSpill(data, "conv-1"))
	assertPathMissing(t, filepath.Join(chat, "conv-1"))
	bind(tasks, filepath.Join(tasks, "78"), func() error { _, err := stageTaskFiles(data, "78", 5); return err })
	stage, err := stageTaskFiles(data, "78", 5)
	must(err)
	dir := stage.moves[0].staged
	bind(tasks, dir, stage.commit)
	bind(tasks, dir, func() error { return recoverTaskFileStages(data, ExecPrivilege{}, taskAliveFunc(nil)) })
	bind(tasks, dir, func() error {
		return recoverTaskFileStages(data, ExecPrivilege{}, taskAliveFunc(map[int64]bool{78: true}))
	})
	must(recoverTaskFileStages(data, ExecPrivilege{}, taskAliveFunc(map[int64]bool{78: true})))
	assertPathExists(t, filepath.Join(tasks, "78", "nested", "body"))
}
