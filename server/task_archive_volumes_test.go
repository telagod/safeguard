package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTaskArchiveWorkspaceVolumeCopy(t *testing.T) {
	for _, commit := range []bool{false, true} {
		dir := t.TempDir()
		stage := newRootStageFixture(t, dir, 71, "7")
		token := newWorkspaceStage()
		stage.journal.Moves[0].WorkspaceToken = token
		move := stage.journal.Moves[0]
		mustWriteFile(t, filepath.Join(move.Source, "main", "original.txt"), "synthetic")
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		target, _ := archiveRelUnder(dir, filepath.Join(stage.payload, move.Relative))
		if err := root.MkdirAll(filepath.Dir(target), archiveDirMode); err != nil {
			t.Fatal(err)
		}
		// Simulate interruption between the same-volume move and publication
		// of the completed cross-volume copy.
		if err := root.Rename("tasks/7", archiveWorkspaceStage(token)); err != nil {
			t.Fatal(err)
		}
		if err := root.Mkdir(target+".partial-"+token, archiveDirMode); err != nil {
			t.Fatal(err)
		}
		if err := stage.applyMoves(); err != nil {
			t.Fatal(err)
		}
		if err := stage.applyMoves(); err != nil {
			t.Fatal(err)
		}
		if raw, err := root.ReadFile(filepath.Join(target, "main", "original.txt")); err != nil || string(raw) != "synthetic" {
			t.Fatal("incomplete staged copy", err)
		}
		if commit {
			if err := stage.commit(); err != nil {
				t.Fatal(err)
			}
			if _, err := root.Lstat("tasks/7"); !os.IsNotExist(err) {
				t.Fatal("committed task still live")
			}
		} else {
			if err := stage.rollback(); err != nil {
				t.Fatal(err)
			}
			if raw, err := root.ReadFile("tasks/7/main/original.txt"); err != nil || string(raw) != "synthetic" {
				t.Fatal("failed to restore original", err)
			}
		}
		if _, err := root.Lstat(archiveWorkspaceStage(token)); !os.IsNotExist(err) {
			t.Fatal("original copy was stranded")
		}
		root.Close()
	}
}

func TestTaskArchiveRestoreVolumeCopy(t *testing.T) {
	for _, commit := range []bool{false, true} {
		dir := t.TempDir()
		extracted := filepath.Join(dir, "extracted")
		work := filepath.Join(dir, "tasks")
		if err := os.Mkdir(work, archiveDirMode); err != nil {
			t.Fatal(err)
		}
		move := restoredArchivePath{Source: filepath.Join(extracted, "files", "tasks", "7"), Target: filepath.Join(work, "7"), WorkspaceToken: newWorkspaceStage()}
		mustWriteFile(t, filepath.Join(move.Source, "main", "original.txt"), "synthetic")
		if err := installWorkspaceOnVolume(move); err != nil {
			t.Fatal(err)
		}
		stage := &taskArchiveRestoreFiles{extracted: extracted, moves: []restoredArchivePath{move}}
		if commit {
			if err := stage.commit(); err != nil {
				t.Fatal(err)
			}
			if raw, err := os.ReadFile(filepath.Join(move.Target, "main", "original.txt")); err != nil || string(raw) != "synthetic" {
				t.Fatal("installed copy missing", err)
			}
		} else {
			if err := stage.rollback(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(move.Target); !os.IsNotExist(err) {
				t.Fatal("rolled back task still live")
			}
			if raw, err := os.ReadFile(filepath.Join(move.Source, "main", "original.txt")); err != nil || string(raw) != "synthetic" {
				t.Fatal("recovery source missing", err)
			}
		}
		if _, err := os.Lstat(filepath.Join(work, ".restore-"+move.WorkspaceToken)); !os.IsNotExist(err) {
			t.Fatal("temporary restore directory remains")
		}
	}
	if validWorkspaceStage("../invalid") {
		t.Fatal("invalid reservation accepted")
	}
}

func TestTaskArchiveStageRejectsMissingSources(t *testing.T) {
	dir := t.TempDir()
	stage := newRootStageFixture(t, dir, 71, "7")
	if err := stage.applyMoves(); err == nil {
		t.Fatal("missing planned workspace was silently skipped")
	}
	if err := stage.rollbackFiles(); err == nil {
		t.Fatal("rollback with neither copy present was accepted")
	}
	move := stage.journal.Moves[0]
	file := filepath.Join(stage.payload, move.Relative, "original.txt")
	mustWriteFile(t, file, "synthetic")
	if err := recoverTaskArchiveStages(dir, nil, ExecPrivilege{}); err == nil {
		t.Fatal("an unjournalled original was discarded")
	}
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "synthetic" {
		t.Fatal("missing retained workspace", err)
	}
}

func TestTaskArchiveWorkspaceMultipleLinksRetainOriginal(t *testing.T) {
	dir := t.TempDir()
	stage := newRootStageFixture(t, dir, 71, "7")
	move := stage.journal.Moves[0]
	file := filepath.Join(move.Source, "original.txt")
	mustWriteFile(t, file, "synthetic")
	if err := os.Link(file, filepath.Join(dir, "peer.txt")); err != nil {
		t.Skip("hard links unavailable")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	target, _ := archiveRelUnder(dir, filepath.Join(stage.payload, move.Relative))
	if err := root.MkdirAll(filepath.Dir(target), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	token := newWorkspaceStage()
	stage.journal.Moves[0].WorkspaceToken = token
	if err := stageWorkspaceOnVolume(root, "tasks/7", target, token); err == nil {
		t.Fatal("ambiguous workspace file was copied")
	}
	if err := stage.rollback(); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "synthetic" {
		t.Fatal("workspace source was lost", err)
	}
}
