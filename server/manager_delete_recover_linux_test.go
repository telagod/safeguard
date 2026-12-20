//go:build linux

package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

// leaveTaskFileStage stages task 78 without committing or rolling back, as a crash
// between the two would, and returns the staging directories.
func leaveTaskFileStage(t *testing.T, dataDir string) []string {
	t.Helper()
	for rel, body := range stageFixtureFiles {
		writeStageFixture(t, filepath.Join(dataDir, rel), body)
	}
	stage, err := stageTaskFiles(dataDir, "78", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(stage.stageDirs) != 3 {
		t.Fatalf("staging directories = %v, want one per parent", stage.stageDirs)
	}
	return stage.stageDirs
}

func taskAliveFunc(alive map[int64]bool) func(int64) (*pgdb.Task, error) {
	return func(id int64) (*pgdb.Task, error) {
		if !alive[id] {
			return nil, nil
		}
		return &pgdb.Task{ID: id, ExplorationID: 5}, nil
	}
}

func TestRecoverTaskFileStagesRemovesStagingOfDeletedTask(t *testing.T) {
	dataDir := t.TempDir()
	stages := leaveTaskFileStage(t, dataDir)
	if err := recoverTaskFileStages(dataDir, ExecPrivilege{}, taskAliveFunc(nil)); err != nil {
		t.Fatal(err)
	}
	for _, dir := range stages {
		assertPathMissing(t, dir)
	}
	for rel := range stageFixtureFiles {
		assertPathMissing(t, filepath.Join(dataDir, rel))
	}
}

func TestRecoverTaskFileStagesRestoresLiveTask(t *testing.T) {
	dataDir := t.TempDir()
	stages := leaveTaskFileStage(t, dataDir)
	if err := recoverTaskFileStages(dataDir, ExecPrivilege{}, taskAliveFunc(map[int64]bool{78: true})); err != nil {
		t.Fatal(err)
	}
	for _, dir := range stages {
		assertPathMissing(t, dir)
	}
	for rel, body := range stageFixtureFiles {
		if got, err := os.ReadFile(filepath.Join(dataDir, rel)); err != nil || string(got) != body {
			t.Fatalf("%s after recovery = %q, %v; want %q", rel, got, err, body)
		}
	}
}

// A live task whose workspace exists again keeps the staged copy: nothing is
// overwritten, the other entries come back, and the staging directory stays
// owner-only and unshared at the next start.
func TestRecoverTaskFileStagesKeepsConflictUnsharedAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	dataDir := t.TempDir()
	stages := leaveTaskFileStage(t, dataDir)
	writeStageFixture(t, filepath.Join(dataDir, "tasks", "78", "main", "new.txt"), "new workspace")

	err := recoverTaskFileStages(dataDir, ExecPrivilege{}, taskAliveFunc(map[int64]bool{78: true}))
	if err == nil || !strings.Contains(err.Error(), "restore destination already exists") {
		t.Fatalf("recovery err = %v, want the conflict reported", err)
	}
	if got, err := os.ReadFile(filepath.Join(dataDir, "tasks", "78", "main", "new.txt")); err != nil || string(got) != "new workspace" {
		t.Fatalf("existing workspace changed: %q, %v", got, err)
	}
	assertPathMissing(t, filepath.Join(dataDir, "tasks", "78", "main", "notes.txt"))
	var kept string
	for _, dir := range stages {
		if filepath.Dir(dir) == filepath.Join(dataDir, "tasks") {
			kept = dir
			continue
		}
		assertPathMissing(t, dir)
	}
	if got, err := os.ReadFile(filepath.Join(kept, "78", "main", "notes.txt")); err != nil || string(got) != "workspace" {
		t.Fatalf("staged workspace = %q, %v; want it kept", got, err)
	}
	for _, rel := range []string{filepath.Join("spill", "tasks", "78", "output-1-1.txt"), filepath.Join("transcripts", "exp5-main.jsonl")} {
		assertPathExists(t, filepath.Join(dataDir, rel))
	}

	if err := shareRunDirs(dataDir, DefaultExecUID, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{kept, filepath.Join(kept, "78"), filepath.Join(kept, "78", "main")} {
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode()&(os.ModeSetgid|0o020) != 0 || (path == kept && fi.Mode().Perm() != 0o700) {
			t.Errorf("%s shared after recovery and shareRunDirs: %v", path, fi.Mode())
		}
	}
}

// Only .delete-staging-<canonical task ID>-<digits> directories are recovered.
// Other names, symlinks and files are left alone, whatever the database says.
func TestRecoverTaskFileStagesIgnoresOtherNames(t *testing.T) {
	dataDir := t.TempDir()
	tasks := filepath.Join(dataDir, "tasks")
	outside := t.TempDir()
	writeStageFixture(t, filepath.Join(outside, "78", "keep"), "outside")
	names := []string{
		".delete-staging-078-123",
		".delete-staging-+78-123",
		".delete-staging-0-123",
		".delete-staging--1-123",
		".delete-staging-78-",
		".delete-staging-78-12a",
		".delete-staging-78",
		".delete-staging-abc-123",
		"delete-staging-78-123",
		".delete-stagingx78-123",
	}
	for _, name := range names {
		writeStageFixture(t, filepath.Join(tasks, name, "78", "keep"), "x")
	}
	if err := os.Symlink(outside, filepath.Join(tasks, ".delete-staging-78-555")); err != nil {
		t.Fatal(err)
	}
	writeStageFixture(t, filepath.Join(tasks, ".delete-staging-78-556"), "a file")

	called := false
	err := recoverTaskFileStages(dataDir, ExecPrivilege{}, func(int64) (*pgdb.Task, error) {
		called = true
		return nil, nil
	})
	if err != nil || called {
		t.Fatalf("recovery err=%v, task lookup called=%v; want neither", err, called)
	}
	for _, name := range names {
		assertPathExists(t, filepath.Join(tasks, name, "78", "keep"))
	}
	assertPathExists(t, filepath.Join(tasks, ".delete-staging-78-555"))
	assertPathExists(t, filepath.Join(tasks, ".delete-staging-78-556"))
	assertPathExists(t, filepath.Join(outside, "78", "keep"))
	assertPathMissing(t, filepath.Join(tasks, "78"))
}

// An unexpected entry inside a staging directory is never moved into the parent,
// and a failed task lookup leaves the staging untouched.
func TestRecoverTaskFileStagesKeepsUnexpectedEntriesAndLookupErrors(t *testing.T) {
	dataDir := t.TempDir()
	tasks := filepath.Join(dataDir, "tasks")
	writeStageFixture(t, filepath.Join(tasks, ".delete-staging-78-1", "79", "keep"), "other task")
	writeStageFixture(t, filepath.Join(dataDir, "transcripts", ".delete-staging-78-2", "notes.jsonl"), "not a transcript")
	writeStageFixture(t, filepath.Join(tasks, ".delete-staging-80-3", "80", "keep"), "lookup failed")

	lookupErr := errors.New("database unavailable")
	err := recoverTaskFileStages(dataDir, ExecPrivilege{}, func(id int64) (*pgdb.Task, error) {
		if id == 80 {
			return nil, lookupErr
		}
		return &pgdb.Task{ID: id, ExplorationID: 5}, nil
	})
	if err == nil || !errors.Is(err, lookupErr) || !strings.Contains(err.Error(), "unexpected entry") {
		t.Fatalf("recovery err = %v, want the unexpected entries and the lookup error", err)
	}
	assertPathExists(t, filepath.Join(tasks, ".delete-staging-78-1", "79", "keep"))
	assertPathMissing(t, filepath.Join(tasks, "79"))
	assertPathExists(t, filepath.Join(dataDir, "transcripts", ".delete-staging-78-2", "notes.jsonl"))
	assertPathMissing(t, filepath.Join(dataDir, "transcripts", "notes.jsonl"))
	assertPathExists(t, filepath.Join(tasks, ".delete-staging-80-3", "80", "keep"))
	assertPathMissing(t, filepath.Join(tasks, "80"))
}

func TestRecoverTaskFileStagesBindsExploration(t *testing.T) {
	data := t.TempDir()
	path := filepath.Join(data, "transcripts", "exp5-main.jsonl")
	writeStageFixture(t, path, "transcript")
	stage, err := stageTaskFiles(data, "78", 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := recoverTaskFileStages(data, ExecPrivilege{}, func(id int64) (*pgdb.Task, error) {
		return &pgdb.Task{ID: id, ExplorationID: 51}, nil
	}); err == nil || !strings.Contains(err.Error(), "unexpected entry") {
		t.Fatalf("wrong exploration: %v", err)
	}
	assertPathMissing(t, path)
	assertPathExists(t, stage.moves[0].staged)
	if err := recoverTaskFileStages(data, ExecPrivilege{}, taskAliveFunc(map[int64]bool{78: true})); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "transcript" {
		t.Fatal("could not restore the original transcript")
	}
}

func TestStageTaskFilesRefusesLinkedAndReplacedParents(t *testing.T) {
	for _, mode := range []string{"stage", "rollback", "commit", "recover"} {
		t.Run(mode, func(t *testing.T) {
			data := t.TempDir()
			dir := filepath.Join(data, "tasks")
			spare := filepath.Join(data, "other")
			writeStageFixture(t, filepath.Join(dir, "78", "saved"), "here")
			writeStageFixture(t, filepath.Join(spare, "78", "saved"), "there")
			var stage *taskFileDeleteStage
			var err error
			if mode != "stage" {
				stage, err = stageTaskFiles(data, "78", 5)
				if err != nil {
					t.Fatal(err)
				}
				writeStageFixture(t, filepath.Join(spare, filepath.Base(stage.stageDirs[0]), "78", "other"), "pending")
			}
			if err := os.Rename(dir, dir+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("other", dir); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "stage":
				_, err = stageTaskFiles(data, "78", 5)
			case "rollback":
				err = stage.rollback()
			case "commit":
				err = stage.commit()
			case "recover":
				err = recoverTaskFileStages(data, ExecPrivilege{}, taskAliveFunc(nil))
			}
			if err == nil {
				t.Fatalf("%s followed a linked parent", mode)
			}
			if got, err := os.ReadFile(filepath.Join(spare, "78", "saved")); err != nil || string(got) != "there" {
				t.Fatal("modified the replacement tree")
			}
			if stage != nil {
				name := filepath.Base(stage.stageDirs[0])
				assertPathExists(t, filepath.Join(spare, name, "78", "other"))
				assertPathExists(t, filepath.Join(dir+".old", name, "78", "saved"))
			}
		})
	}
}

func TestRecoverTaskFileStagesPreservesUnknownEntries(t *testing.T) {
	for _, volume := range []string{"tasks", "spill/tasks", "transcripts"} {
		t.Run(volume, func(t *testing.T) {
			data := t.TempDir()
			name, unexpected := "78/marker", "79"
			if volume == "transcripts" {
				name, unexpected = "exp5-main.jsonl", "exp51-main.jsonl"
			}
			writeStageFixture(t, filepath.Join(data, volume, name), "stage")
			stage, err := stageTaskFiles(data, "78", 5)
			if err != nil {
				t.Fatal(err)
			}
			extra := filepath.Join(stage.stageDirs[0], unexpected)
			writeStageFixture(t, extra, "keep")
			if err := stage.commit(); err == nil {
				t.Fatal("commit removed an unexpected entry")
			}
			if err := recoverTaskFileStages(data, ExecPrivilege{}, taskAliveFunc(nil)); err == nil {
				t.Fatal("recovery removed an unexpected entry")
			}
			assertPathExists(t, extra)
			assertPathExists(t, stage.moves[0].staged)
			if err := os.Remove(extra); err != nil {
				t.Fatal(err)
			}
			if err := recoverTaskFileStages(data, ExecPrivilege{}, taskAliveFunc(nil)); err != nil {
				t.Fatal(err)
			}
			assertPathMissing(t, stage.stageDirs[0])
		})
	}
}

func TestStageTaskFilesRefusesChangedStageIdentity(t *testing.T) {
	for _, restore := range []bool{false, true} {
		data := t.TempDir()
		writeStageFixture(t, filepath.Join(data, "tasks", "78", "marker"), "first")
		stage, err := stageTaskFiles(data, "78", 5)
		if err != nil {
			t.Fatal(err)
		}
		dir := stage.stageDirs[0]
		if err := os.Rename(dir, dir+".saved"); err != nil {
			t.Fatal(err)
		}
		writeStageFixture(t, filepath.Join(dir, "78", "marker"), "replacement")
		if err := stage.finish(restore); err == nil {
			t.Fatal("different stage identity was accepted")
		}
		assertPathExists(t, filepath.Join(dir, "78", "marker"))
		assertPathExists(t, filepath.Join(dir+".saved", "78", "marker"))
		assertPathMissing(t, stage.moves[0].source)
	}
}
