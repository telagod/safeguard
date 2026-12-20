package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTaskArchiveRollbackChecksEachInstalledEntry(t *testing.T) {
	for _, rel := range []string{"tasks/7/main/note", "spill/tasks/7/i2/note", "transcripts/exp73-main.jsonl", "transcripts/exp73-worker-i2/part.jsonl"} {
		t.Run(rel, func(t *testing.T) {
			data, extracted := archiveRestorePathFixture(t)
			stage, err := installTaskArchiveFiles(data, extracted, "7", 61, ExecPrivilege{})
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(data, rel)
			// Preserve both size and layout. Only the content hash changes.
			mustWriteFile(t, file, "different")
			if err := stage.rollback(); err == nil {
				t.Fatal("moved an unverified replacement")
			}
			checkRollbackFile(t, file, "different")
			if _, err := os.Lstat(filepath.Join(extracted, restoreJournalName)); err != nil {
				t.Fatal("lost journal", err)
			}
			mustWriteFile(t, file, "synthetic")
			if err := stage.rollback(); err != nil {
				t.Fatal(err)
			}
			checkRollbackFile(t, filepath.Join(extracted, "files", rel), "synthetic")
			assertRollbackMissing(t, file)
		})
	}
}

func assertRollbackMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected remaining path %s: %v", path, err)
	}
}

func checkRollbackFile(t *testing.T, path, want string) {
	t.Helper()
	if raw, err := os.ReadFile(path); err != nil || string(raw) != want {
		t.Fatalf("unexpected recovery content at %s: %v", path, err)
	}
}

func TestTaskArchiveRollbackChecksPublishedVolume(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		data, extracted := archiveRestorePathFixture(t)
		if err := os.Mkdir(filepath.Join(data, "tasks"), 0700); err != nil {
			t.Fatal(err)
		}
		plan, err := planArchiveRestoreFiles(data, extracted, "7", 73)
		if err != nil {
			t.Fatal(err)
		}
		move := plan.moves[0]
		move.WorkspaceToken = newWorkspaceStage()
		if legacy {
			move.LayoutSHA256, move.ContentSHA256 = "", ""
		}
		plan.moves = []restoredArchivePath{move}
		if err := installWorkspaceOnVolume(move); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(move.Target, "main", "note")
		mustWriteFile(t, file, "different")
		if err := plan.rollback(); err == nil {
			t.Fatal("discarded a changed volume target")
		}
		checkRollbackFile(t, file, "different")
		checkRollbackFile(t, filepath.Join(move.Source, "main", "note"), "synthetic")
		marker := filepath.Join(data, "tasks", ".restore-"+move.WorkspaceToken, "ready")
		if _, err := os.Stat(marker); err != nil {
			t.Fatal("lost reservation", err)
		}
		mustWriteFile(t, file, "synthetic")
		if err := plan.rollback(); err != nil {
			t.Fatal(err)
		}
		assertRollbackMissing(t, move.Target)
		checkRollbackFile(t, filepath.Join(move.Source, "main", "note"), "synthetic")
	}
}

func TestTaskArchiveRollbackUsesVerifiedLegacyPackage(t *testing.T) {
	for _, mode := range []string{"current", "legacy", "legacy-missing", "foreign-task"} {
		t.Run(mode, func(t *testing.T) {
			s, job, stage, file := restoreReceiptFixture(t, false)
			path := filepath.Join(stage.extracted, restoreJournalName)
			recoverStage := func() error { return recoverTaskArchiveRestoreStages(s.m.dir, s.m.pg) }
			if mode == "legacy" || mode == "legacy-missing" {
				stage.packageSHA256 = ""
				for i := range stage.moves {
					stage.moves[i].LayoutSHA256, stage.moves[i].ContentSHA256 = "", ""
				}
				if err := stage.writeJournal(s.m.dir, job.ID, job.TaskID); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "legacy-missing" {
				if err := os.Rename(job.ArchivePath, job.ArchivePath+".held"); err != nil {
					t.Fatal(err)
				}
				if err := recoverStage(); err == nil {
					t.Fatal("rolled back without a verified package or a receipt")
				}
				checkRollbackFile(t, file, "version-A")
				if err := os.Rename(job.ArchivePath+".held", job.ArchivePath); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "foreign-task" {
				stage.taskID = job.TaskID + 1
				if err := stage.confirmRollbackReceipts(s.m.pg, job.ID); err == nil {
					t.Fatal("accepted an archive owned by another task")
				}
				checkRollbackFile(t, file, "version-A")
			}
			mustWriteFile(t, file, "version-B")
			if err := recoverStage(); err == nil {
				t.Fatal("discarded a same-size replacement")
			}
			checkRollbackFile(t, file, "version-B")
			for _, name := range []string{path, job.ArchivePath} {
				if _, err := os.Stat(name); err != nil {
					t.Fatal("missing retained evidence", err)
				}
			}
			mustWriteFile(t, file, "version-A")
			if err := recoverStage(); err != nil {
				t.Fatal(err)
			}
			assertRollbackMissing(t, file)
			assertRollbackMissing(t, stage.extracted)
			if _, err := os.Stat(job.ArchivePath); err != nil {
				t.Fatal("rollback consumed the archive", err)
			}
		})
	}
}
