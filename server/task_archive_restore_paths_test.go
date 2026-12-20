package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

func archiveRestorePathFixture(t *testing.T) (string, string) {
	t.Helper()
	data := t.TempDir()
	extracted := filepath.Join(taskArchiveRoot(data), ".restore", "61-test")
	for _, name := range []string{
		"tasks/7/main/note", "spill/tasks/7/i2/note", "transcripts/exp73-main.jsonl",
		"transcripts/exp73-worker-i2/part.jsonl",
	} {
		mustWriteFile(t, filepath.Join(extracted, "files", filepath.FromSlash(name)), "synthetic")
	}
	manifest := &pgdb.TaskArchiveSnapshot{TaskID: 7, ExplorationID: 73, FormatVersion: pgdb.TaskArchiveFormatVersion}
	if err := writeArchiveDocument(filepath.Join(extracted, "manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	return data, extracted
}

func TestTaskArchiveRestoreRejectsLinkedParentsBeforeMove(t *testing.T) {
	for _, path := range []string{"tasks", "spill", "spill/tasks", "transcripts"} {
		t.Run(path, func(t *testing.T) {
			data, extracted := archiveRestorePathFixture(t)
			link := filepath.Join(data, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
				t.Fatal(err)
			}
			other := t.TempDir()
			if path == "spill/tasks" {
				// An alias to a sibling stays inside os.Root, but it still
				// belongs to a different part of the panel's data directory.
				other = filepath.Join(data, "other")
				if err := os.Mkdir(other, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(other, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if _, err := installTaskArchiveFiles(data, extracted, "7", 61, ExecPrivilege{}); err == nil {
				t.Fatal("restore accepted a linked destination parent")
			}
			if _, err := os.Lstat(filepath.Join(extracted, restoreJournalName)); !os.IsNotExist(err) {
				t.Fatal("restore began before every destination was checked")
			}
			if files, err := os.ReadDir(other); err != nil || len(files) != 0 {
				t.Fatal("linked parent was modified", err)
			}
			if _, err := os.Stat(filepath.Join(extracted, "files", "tasks", "7", "main", "note")); err != nil {
				t.Fatal("restore moved a source before finishing preflight", err)
			}
		})
	}
}

func TestTaskArchiveRestoreRechecksParentsDuringRecovery(t *testing.T) {
	data, extracted := archiveRestorePathFixture(t)
	stage, err := installTaskArchiveFiles(data, extracted, "7", 61, ExecPrivilege{})
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(data, "tasks")
	if err := os.Rename(parent, parent+".original"); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	marker := filepath.Join(other, "7", "main", "note")
	mustWriteFile(t, marker, "synthetic")
	if err := os.Symlink(other, parent); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := stage.confirmInstall(); err == nil {
		t.Fatal("receipt accepted identical content behind a linked parent")
	}
	if err := stage.rollback(); err == nil {
		t.Fatal("rollback accepted a linked workspace parent")
	}
	for _, file := range []string{marker, filepath.Join(parent+".original", "7", "main", "note"), filepath.Join(extracted, restoreJournalName)} {
		if _, err := os.Lstat(file); err != nil {
			t.Fatalf("lost recovery file %s: %v", file, err)
		}
	}
}

func TestTaskArchiveRestoreRejectsLinkedTemporaryArea(t *testing.T) {
	data, other := t.TempDir(), t.TempDir()
	parent := taskArchiveRoot(data)
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	area := filepath.Join(parent, ".restore")
	marker := filepath.Join(other, "keep", "marker")
	mustWriteFile(t, marker, "synthetic")
	if err := os.Symlink(other, area); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := newRestoreExtraction(data, "61-"); err == nil {
		t.Fatal("created a temporary directory under a linked parent")
	}
	if _, err := listRestoreExtractions(data); err == nil {
		t.Fatal("enumerated a linked restore area")
	}
	path := taskArchivePath(data, 61, "7")
	snapshot := &pgdb.TaskArchiveSnapshot{TaskID: 7, ExplorationID: 73, FormatVersion: pgdb.TaskArchiveFormatVersion}
	_, _, sum, _, err := writeTaskArchivePackageWithReport(path, t.TempDir(), snapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got pgdb.TaskArchiveSnapshot
	if err := readRestorePayload(data, path, sum, filepath.Join(area, "keep"), false, &got); err == nil {
		t.Fatal("extracted a package under a linked parent")
	}
	if _, err := os.Lstat(filepath.Join(other, "keep", "manifest.json")); !os.IsNotExist(err) {
		t.Fatal("extraction wrote to a linked parent", err)
	}
	if err := removeArchiveTree(data, filepath.Join(area, "keep"), false); err == nil {
		t.Fatal("removed a temporary directory under a linked parent")
	}
	if files, err := os.ReadDir(other); err != nil || len(files) != 1 {
		t.Fatal("linked restore area was modified", err)
	}
	if _, err := os.Lstat(marker); err != nil {
		t.Fatal("lost the marker in the linked restore area", err)
	}
}

func TestTaskArchiveStagingRejectsParentAliases(t *testing.T) {
	for _, name := range []string{"tasks", "spill/tasks", "transcripts", "archives/tasks/.staging", "archives/tasks/.staging/61/payload"} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			other := filepath.Join(data, "other")
			link := filepath.Join(data, filepath.FromSlash(name))
			for _, dir := range []string{other, filepath.Dir(link)} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			// A relative link to a sibling would be followed by os.Root.
			rel, err := filepath.Rel(filepath.Dir(link), other)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(rel, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			mustWriteFile(t, filepath.Join(other, "7", "note"), "synthetic")
			mustWriteFile(t, filepath.Join(other, "exp73-main.jsonl"), "synthetic")
			if _, err := stageTaskArchiveFiles(data, 61, "7", 73); err == nil {
				t.Fatal("staging accepted a linked parent")
			}
			if entries, err := os.ReadDir(other); err != nil || len(entries) != 2 {
				t.Fatal("staging changed a sibling directory", err)
			}
			if _, err := os.Lstat(filepath.Join(taskArchiveRoot(data), ".staging", "61", "journal.json")); !os.IsNotExist(err) {
				t.Fatal("created a journal before checking all parents", err)
			}
		})
	}
}

func TestTaskArchiveStagingRechecksParentsOnRollback(t *testing.T) {
	data := t.TempDir()
	parent := filepath.Join(data, "tasks")
	mustWriteFile(t, filepath.Join(parent, "7", "note"), "synthetic")
	stage, err := stageTaskArchiveFiles(data, 61, "7", 73)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parent, parent+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(data, "other"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", parent); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := stage.rollback(); err == nil {
		t.Fatal("staging rollback accepted a linked parent")
	}
	if _, err := os.Lstat(filepath.Join(data, "other", "7")); !os.IsNotExist(err) {
		t.Fatal("rollback wrote into a sibling directory", err)
	}
	if _, err := os.Lstat(filepath.Join(stage.root, "journal.json")); err != nil {
		t.Fatal("lost the journal after rollback failed", err)
	}
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parent+".original", parent); err != nil {
		t.Fatal(err)
	}
	if err := stage.rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(parent, "7", "note")); err != nil {
		t.Fatal("rollback could not be retried", err)
	}
}

func TestTaskArchiveStagingRecoveryConfirmsTranscriptOwner(t *testing.T) {
	s, task, id, workspace := newArchiveSandboxFixture(t)
	job, err := s.m.pg.QueueTaskArchive(id)
	if err != nil {
		t.Fatal(err)
	}
	transcripts := filepath.Join(s.m.dir, "transcripts")
	name := fmt.Sprintf("exp%d-main.jsonl", task.ExpID)
	other := fmt.Sprintf("exp%d-main.jsonl", task.ExpID+1)
	mustWriteFile(t, filepath.Join(transcripts, name), "synthetic")
	stage, err := stageTaskArchiveFiles(s.m.dir, job.ID, task.ID, task.ExpID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stage.root, "journal.json")
	var saved archiveFileMove
	index := -1
	for i, move := range stage.journal.Moves {
		if move.Source == filepath.Join(transcripts, name) {
			index, saved = i, move
			break
		}
	}
	if index < 0 {
		t.Fatal("transcript was not staged")
	}
	foreign := archiveFileMove{Source: filepath.Join(transcripts, other), Relative: filepath.Join("files", "transcripts", other)}
	replace := func(from, to archiveFileMove) {
		t.Helper()
		if err := os.Rename(filepath.Join(stage.payload, from.Relative), filepath.Join(stage.payload, to.Relative)); err != nil {
			t.Fatal(err)
		}
		stage.journal.Moves[index] = to
		if err := writeArchiveJournal(path, stage.journal); err != nil {
			t.Fatal(err)
		}
	}
	replace(saved, foreign)
	if err := recoverTaskArchiveStages(s.m.dir, s.m.pg, ExecPrivilege{}); err == nil {
		t.Fatal("replayed a transcript belonging to a different exploration")
	}
	for _, file := range []string{foreign.Source, workspace} {
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Fatalf("replayed %s before confirming ownership: %v", file, err)
		}
	}
	replace(foreign, saved)
	if err := recoverTaskArchiveStages(s.m.dir, s.m.pg, ExecPrivilege{}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{saved.Source, workspace} {
		if _, err := os.Lstat(file); err != nil {
			t.Fatal("original journal did not recover", err)
		}
	}
}

func TestTaskArchiveRestoreBindsTranscriptToManifest(t *testing.T) {
	for _, name := range []string{"exp730-main.jsonl", "exp7-main.jsonl", "exp73-unexpected.txt", "exp74-worker-i2/part.jsonl"} {
		t.Run(name, func(t *testing.T) {
			data, extracted := archiveRestorePathFixture(t)
			mustWriteFile(t, filepath.Join(extracted, "files", "transcripts", filepath.FromSlash(name)), "synthetic")
			if _, err := installTaskArchiveFiles(data, extracted, "7", 61, ExecPrivilege{}); !errors.Is(err, pgdb.ErrTaskArchiveFormatMismatch) {
				t.Fatalf("invalid transcript accepted: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(data, "tasks")); !os.IsNotExist(err) {
				t.Fatal("installed workspace before checking transcript ownership")
			}
		})
	}
}

func TestTaskArchiveRestoreLegacyTranscriptJournal(t *testing.T) {
	data, extracted := archiveRestorePathFixture(t)
	stage, err := installTaskArchiveFiles(data, extracted, "7", 61, ExecPrivilege{})
	if err != nil {
		t.Fatal(err)
	}
	// Old restore journals have no exploration ID. Their extraction retains
	// the original manifest even after all files have moved.
	path := filepath.Join(extracted, restoreJournalName)
	j := archiveRestoreJournal{ArchiveID: 61, TaskID: 7, Moves: stage.moves}
	if err := writeArchiveDocument(path, j); err != nil {
		t.Fatal(err)
	}
	recovered, err := readRestoreJournal(data, extracted, nil)
	if err != nil || recovered.ExplorationID != 73 {
		t.Fatalf("failed to recover the manifest owner: %v", err)
	}
	for i, move := range j.Moves {
		if filepath.Base(move.Target) == "exp73-main.jsonl" {
			j.Moves[i].Source = filepath.Join(filepath.Dir(move.Source), "exp74-main.jsonl")
			j.Moves[i].Target = filepath.Join(filepath.Dir(move.Target), "exp74-main.jsonl")
		}
	}
	for _, id := range []int64{0, 73, 74} {
		j.ExplorationID = id
		if err := writeArchiveDocument(path, j); err != nil {
			t.Fatal(err)
		}
		if _, err := readRestoreJournal(data, extracted, nil); err == nil {
			t.Fatalf("mixed transcript owners accepted with exploration ID %d", id)
		}
	}
}
