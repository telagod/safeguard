package server

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

func TestTaskArchiveSyncBarrierBeforeSourceMove(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		t.Run(strconv.Itoa(failAt), func(t *testing.T) {
			data := t.TempDir()
			stage := newRootStageFixture(t, data, 9, "11")
			original := filepath.Join(stage.journal.Moves[0].Source, "record.txt")
			mustWriteFile(t, original, "keep")
			if err := writeArchiveJournal(filepath.Join(stage.root, "journal.json"), stage.journal); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("simulated directory flush failure")
			calls := 0
			err := stage.applyMovesWithSync(func(root *os.Root, names ...string) error {
				calls++
				if _, err := os.Stat(original); err != nil {
					t.Fatal("source moved before sync", err)
				}
				if calls == failAt {
					return failure
				}
				return syncArchiveParents(root, names...)
			})
			if !errors.Is(err, failure) || calls != failAt {
				t.Fatalf("unexpected barrier error %v at call %d", err, calls)
			}
			if raw, err := os.ReadFile(original); err != nil || string(raw) != "keep" {
				t.Fatal("original unavailable", err)
			}
		})
	}
}

// Stop at the precise boundary where PostgreSQL and installed files are
// authoritative but neither the archive nor the restore stub was consumed.
func installedArchiveFixture(t *testing.T) (*Server, *pgdb.TaskArchive, *taskArchiveRestoreFiles, string) {
	t.Helper()
	return restoreReceiptFixture(t, true)
}

func restoreReceiptFixture(t *testing.T, commit bool) (*Server, *pgdb.TaskArchive, *taskArchiveRestoreFiles, string) {
	t.Helper()
	s, f := archiveEvidenceFixture(t)
	pg := s.m.pg
	finding, err := pg.GetFinding(f.FindingID)
	if err != nil || finding == nil || finding.TaskID == nil {
		t.Fatal("missing finding", err)
	}
	id := *finding.TaskID
	key := strconv.FormatInt(id, 10)
	file := filepath.Join(s.m.dir, "tasks", key, "main", "record.txt")
	mustWriteFile(t, file, "version-A")
	if err := s.m.SetTaskPaused(key, true); err != nil {
		t.Fatal(err)
	}
	queued, err := pg.QueueTaskArchive(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.QueueTaskArchiveRestore(queued.ID); err != nil {
		t.Fatal(err)
	}
	job, err := pg.ClaimTaskArchiveJob(t.Context())
	if err != nil || job == nil || job.ID != queued.ID {
		t.Fatal("claim restore", err)
	}
	extracted := filepath.Join(taskArchiveRoot(s.m.dir), ".restore", "receipt-test")
	if err := extractTaskArchivePackage(job.ArchivePath, job.SHA256, extracted); err != nil {
		t.Fatal(err)
	}
	var manifest pgdb.TaskArchiveSnapshot
	if err := readArchiveMetadata(extracted, &manifest); err != nil {
		t.Fatal(err)
	}
	stage, err := installArchivePackageFiles(s.m.dir, extracted, key, job.ID, s.execPriv, job.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if !commit {
		return s, job, stage, file
	}
	records, err := os.Open(filepath.Join(extracted, pgdb.TaskArchiveLLMRecordsPath))
	if err != nil {
		t.Fatal(err)
	}
	defer records.Close()
	if _, err := pg.RestoreTaskArchiveWithLLMRecords(job.ID, &manifest, 0, records); err != nil {
		t.Fatal(err)
	}
	return s, job, stage, file
}

func TestTaskArchiveReceiptSurvivesConsumptionFailure(t *testing.T) {
	for _, mode := range []string{"current", "legacy-layout", "legacy-no-journal", "after-delete"} {
		t.Run(mode, func(t *testing.T) {
			s, job, stage, file := installedArchiveFixture(t)
			journalPath := filepath.Join(stage.extracted, restoreJournalName)
			saved := job.ArchivePath + ".saved"
			switch mode {
			case "current":
				// A non-empty destination directory makes removal fail on
				// every platform, including when the test runs as root.
				if err := os.Rename(job.ArchivePath, saved); err != nil {
					t.Fatal(err)
				}
				mustWriteFile(t, filepath.Join(job.ArchivePath, "busy"), "busy")
				if err := s.consumeRestoredArchive(job, stage); err == nil {
					t.Fatal("expected cleanup failure")
				}
				if err := os.RemoveAll(job.ArchivePath); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(saved, job.ArchivePath); err != nil {
					t.Fatal(err)
				}
			case "legacy-layout":
				stage.packageSHA256 = ""
				for i := range stage.moves {
					stage.moves[i].ContentSHA256 = ""
				}
				if err := stage.writeJournal(s.m.dir, job.ID, job.TaskID); err != nil {
					t.Fatal(err)
				}
			case "legacy-no-journal":
				if err := stage.commit(); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(job.ArchivePath, saved); err != nil {
					t.Fatal(err)
				}
				if err := s.restoreTaskArchive(job); err == nil {
					t.Fatal("completed old restore without package or receipt")
				}
				if err := os.Rename(saved, job.ArchivePath); err != nil {
					t.Fatal(err)
				}
			case "after-delete":
				if err := os.Remove(job.ArchivePath); err != nil {
					t.Fatal(err)
				}
			}
			if err := recoverTaskArchiveRestoreStages(s.m.dir, s.m.pg); err != nil {
				t.Fatal(err)
			}
			if mode != "legacy-no-journal" {
				if _, err := os.Stat(journalPath); err != nil {
					t.Fatal("startup discarded pending receipt", err)
				}
			}
			if mode == "current" {
				if err := os.Rename(job.ArchivePath, saved); err != nil {
					t.Fatal(err)
				}
				mustWriteFile(t, job.ArchivePath, "another package")
				if err := s.restoreTaskArchive(job); err == nil {
					t.Fatal("consumed a different package")
				}
				if data, err := os.ReadFile(job.ArchivePath); err != nil || string(data) != "another package" {
					t.Fatal("replacement package was removed", err)
				}
				if err := os.Remove(job.ArchivePath); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(saved, job.ArchivePath); err != nil {
					t.Fatal(err)
				}
			}
			// Equal lengths would have bypassed the former layout-only check.
			mustWriteFile(t, file, "version-B")
			if err := s.restoreTaskArchive(job); err == nil {
				t.Fatal("completed restore after same-size content change")
			}
			if mode != "after-delete" {
				if _, err := os.Stat(job.ArchivePath); err != nil {
					t.Fatal("lost only complete package", err)
				}
			}
			if item, err := s.m.pg.GetTaskArchive(job.ID); err != nil || item == nil {
				t.Fatal("lost pending restore", err)
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != "version-B" {
				t.Fatal("cleanup changed installed file", err)
			}
			mustWriteFile(t, file, "version-A")
			if err := s.restoreTaskArchive(job); err != nil {
				t.Fatal("retry after repair", err)
			}
			if item, err := s.m.pg.GetTaskArchive(job.ID); err != nil || item != nil {
				t.Fatal("stub remains", err)
			}
			if _, err := os.Stat(job.ArchivePath); !os.IsNotExist(err) {
				t.Fatal("package remains", err)
			}
			if entries, err := os.ReadDir(filepath.Dir(stage.extracted)); err != nil || len(entries) != 0 {
				t.Fatal("unexpected leftover restore directories", err, len(entries))
			}
		})
	}
}

func TestTaskArchiveFinalizedReceiptNeverRollsBackLaterFiles(t *testing.T) {
	s, job, stage, file := installedArchiveFixture(t)
	stage.databaseRestored = true
	if err := stage.writeJournal(s.m.dir, job.ID, job.TaskID); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(job.ArchivePath); err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.CompleteTaskArchiveRestore(job.ID); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash before journal cleanup and a subsequent change to
	// the live workspace before another archive worker is started.
	mustWriteFile(t, file, "newer live contents")
	if err := recoverTaskArchiveRestoreStages(s.m.dir, s.m.pg); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "newer live contents" {
		t.Fatal("changed later files", err)
	}
	if _, err := os.Stat(stage.extracted); !os.IsNotExist(err) {
		t.Fatal("stale journal remains", err)
	}
}
