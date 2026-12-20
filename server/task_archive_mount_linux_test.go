//go:build linux

package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

// Use a real mount boundary. A copy inside one filesystem cannot exercise
// the EXDEV fallback or the ordering of the two recovery journals.
func TestTaskArchiveAcrossSeparateMounts(t *testing.T) {
	data := t.TempDir()
	tasks := filepath.Join(data, "tasks")
	mountTmpfs(t, tasks)
	leaf := filepath.Join(tasks, "7", "main", "note.txt")
	mustWriteFile(t, leaf, "synthetic")
	check := func(path string) {
		t.Helper()
		v, err := os.ReadFile(path)
		if err != nil || string(v) != "synthetic" {
			t.Fatalf("bad copy at %q: %v", path, err)
		}
	}
	for _, commit := range []bool{false, true} {
		stage, err := stageTaskArchiveFiles(data, 71, "7", 5)
		if err != nil {
			t.Fatal(err)
		}
		move := stage.journal.Moves[0]
		check(filepath.Join(stage.payload, move.Relative, "main", "note.txt"))
		check(filepath.Join(data, archiveWorkspaceStage(move.WorkspaceToken), "main", "note.txt"))
		if commit {
			if err := stage.commit(); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := stage.rollback(); err != nil {
				t.Fatal(err)
			}
			check(leaf)
		}
	}
	for _, commit := range []bool{false, true} {
		extracted := filepath.Join(taskArchiveRoot(data), ".restore", "71-install")
		source := filepath.Join(extracted, "files", "tasks", "7", "main", "note.txt")
		mustWriteFile(t, source, "synthetic")
		stage, err := installTaskArchiveFiles(data, extracted, "7", 71, ExecPrivilege{})
		if err != nil {
			t.Fatal(err)
		}
		check(leaf)
		check(source)
		if commit {
			if err := stage.commit(); err != nil {
				t.Fatal(err)
			}
			check(leaf)
		} else {
			if err := stage.rollback(); err != nil {
				t.Fatal(err)
			}
			check(source)
			if _, err := os.Lstat(leaf); !os.IsNotExist(err) {
				t.Fatal("rollback retained installed file", err)
			}
			if err := os.RemoveAll(extracted); err != nil {
				t.Fatal(err)
			}
		}
	}
	if entries, err := os.ReadDir(tasks); err != nil || len(entries) != 1 || entries[0].Name() != "7" {
		t.Fatal("staging reservation leaked", err)
	}
}

func TestTaskArchiveCleanupMountBoundariesAsRoot(t *testing.T) {
	data := t.TempDir()
	archives, tasks := taskArchiveRoot(data), filepath.Join(data, "tasks")
	mountTmpfs(t, filepath.Dir(archives), archives, tasks)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Stay on mountTmpfs's private thread throughout each mount and cleanup.
	check := func(volume, tree, journal string, cleanup func() error) {
		t.Helper()
		other := filepath.Join(volume, ".fixture")
		nested := filepath.Join(tree, "nested")
		marker := filepath.Join(tree, "before")
		mustWriteFile(t, marker, "local")
		mustWriteFile(t, filepath.Join(other, "marker"), "private")
		mustWriteFile(t, filepath.Join(nested, "marker"), "local")
		for _, rel := range []string{".", "marker"} {
			target := filepath.Join(nested, rel)
			must(syscall.Mount(filepath.Join(other, rel), target, "", syscall.MS_BIND, ""))
			func() {
				defer func() { must(syscall.Unmount(target, syscall.MNT_DETACH)) }()
				if err := cleanup(); err == nil {
					t.Fatalf("cleanup accepted a mount at %s", target)
				}
				for _, name := range []string{marker, journal, filepath.Join(other, "marker"), filepath.Join(nested, "marker")} {
					if _, err := os.Lstat(name); err != nil {
						t.Fatalf("cleanup removed %s before checking all mounts: %v", name, err)
					}
				}
			}()
		}
		must(cleanup())
		if _, err := os.Lstat(tree); !os.IsNotExist(err) {
			t.Fatalf("cleanup left %s behind after unmount: %v", tree, err)
		}
	}

	mustWriteFile(t, filepath.Join(tasks, "7", "main", "note"), "synthetic")
	stage, err := stageTaskArchiveFiles(data, 71, "7", 73)
	must(err)
	path := taskArchivePath(data, 71, "7")
	snapshot := &pgdb.TaskArchiveSnapshot{TaskID: 7, ExplorationID: 73, FormatVersion: pgdb.TaskArchiveFormatVersion}
	_, _, sum, _, err := writeTaskArchivePackageWithReport(path, stage.payload, snapshot, nil)
	must(err)
	journal := filepath.Join(stage.root, "journal.json")
	local := filepath.Join(data, archiveWorkspaceStage(stage.journal.Moves[0].WorkspaceToken))
	check(tasks, local, journal, stage.removeLocalStage)
	check(archives, stage.root, journal, stage.commit)

	extracted, err := newRestoreExtraction(data, "71-")
	must(err)
	var manifest pgdb.TaskArchiveSnapshot
	must(readRestorePayload(data, path, sum, extracted, false, &manifest))
	installed, err := installTaskArchiveFiles(data, extracted, "7", 71, ExecPrivilege{})
	must(err)
	receipt := filepath.Join(extracted, restoreJournalName)
	reservation := filepath.Join(tasks, ".restore-"+installed.moves[0].WorkspaceToken)
	check(tasks, reservation, receipt, installed.confirmInstall)
	check(archives, extracted, receipt, installed.release)
	if raw, err := os.ReadFile(filepath.Join(tasks, "7", "main", "note")); err != nil || string(raw) != "synthetic" {
		t.Fatal("cleanup changed restored content", err)
	}
}
