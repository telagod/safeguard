package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

func localDeleteFixture(t *testing.T, data string) *pgdb.TaskArchive {
	t.Helper()
	path := taskArchivePath(data, 71, "7")
	mustWriteFile(t, path, "synthetic")
	return &pgdb.TaskArchive{
		ID: 71, TaskID: 7, ArchivePath: path, State: pgdb.Deleting,
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("synthetic"))),
	}
}

func TestTaskArchiveLocalDeleteRetainsReplacements(t *testing.T) {
	for _, change := range []string{"late original", "replacement", "edited"} {
		t.Run(change, func(t *testing.T) {
			data := t.TempDir()
			job := localDeleteFixture(t, data)
			stage, err := stageLocalArchiveDelete(data, job)
			if err != nil || stage == nil {
				t.Fatal("failed to stage package", err)
			}
			defer stage.dir.Close()
			defer stage.close()
			staged := filepath.Join(taskArchiveRoot(data), stage.staged)
			changed := staged
			switch change {
			case "late original":
				changed = job.ArchivePath
			case "replacement":
				if err := os.Rename(staged, staged+".saved"); err != nil {
					t.Fatal(err)
				}
			}
			mustWriteFile(t, changed, "another package")
			if err := stage.rename(stage.staged, stage.original); err == nil {
				t.Fatal("rollback moved or replaced a different file")
			}
			if change != "late original" && stage.commit() == nil {
				t.Fatal("cleanup deleted a different file")
			}
			if got, err := os.ReadFile(changed); err != nil || string(got) != "another package" {
				t.Fatal("lost the new file", err)
			}
		})
	}
}

func TestTaskArchiveLocalDeleteRecoversKnownNames(t *testing.T) {
	data := t.TempDir()
	job := localDeleteFixture(t, data)
	canonical := job.ArchivePath + ".deleting-71." + job.SHA256
	job.ArchivePath = filepath.Join(taskArchiveRoot(data), "legacy-fixture.tar.zst")
	legacy := job.ArchivePath + ".deleting-71"
	if err := os.Rename(taskArchivePath(data, 71, "7"), legacy); err != nil {
		t.Fatal(err)
	}
	other := []string{"notes.deleting-71", "other.tar.zst.deleting-71", "task-7-17.tar.zst.deleting-71", "task-7-71.tar.zst.deleting-071", "task-7-71.tar.zst.deleting-71.abc"}
	for _, name := range other {
		mustWriteFile(t, filepath.Join(taskArchiveRoot(data), name), "retain")
	}
	lookup := func(id int64) (*pgdb.TaskArchive, error) {
		if id != job.ID {
			t.Fatalf("unexpected archive ID %d", id)
		}
		return job, nil
	}
	if err := recoverLocalArchiveDeletes(data, lookup); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(legacy); err != nil {
		t.Fatal("removed a pending deletion", err)
	}
	job.State = pgdb.ArchiveReady
	if err := recoverLocalArchiveDeletes(data, lookup); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(job.ArchivePath); err != nil || string(got) != "synthetic" {
		t.Fatal("failed to roll back a legacy deletion", err)
	}
	if err := os.Rename(job.ArchivePath, legacy); err != nil {
		t.Fatal(err)
	}
	stage, err := stageLocalArchiveDelete(data, job)
	if err != nil || stage == nil {
		t.Fatal("failed to resume old package deletion", err)
	}
	if err := errors.Join(stage.close(), stage.dir.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(canonical); err != nil {
		t.Fatal("missing durable reservation", err)
	}
	// A pre-upgrade orphan with the exact server name is still recognized.
	previous := taskArchivePath(data, 72, "8") + ".deleting-72"
	mustWriteFile(t, previous, "old")
	if err := recoverLocalArchiveDeletes(data, func(int64) (*pgdb.TaskArchive, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{canonical, previous} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatal("failed to clean committed deletion", err)
		}
	}
	for _, name := range other {
		if _, err := os.Lstat(filepath.Join(taskArchiveRoot(data), name)); err != nil {
			t.Fatalf("removed unrelated file %s: %v", name, err)
		}
	}
}

func TestTaskArchiveLocalDeleteDigestSurvivesRestart(t *testing.T) {
	data := t.TempDir()
	job := localDeleteFixture(t, data)
	reservation := job.ArchivePath + ".deleting-71." + job.SHA256
	job.SHA256 = strings.ToUpper(job.SHA256)
	d, err := stageLocalArchiveDelete(data, job)
	if err != nil || d == nil {
		t.Fatal("failed to stage package", err)
	}
	if err := errors.Join(d.close(), d.dir.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(reservation); err != nil {
		t.Fatal("missing checksum on delete reservation", err)
	}
	job.SHA256 = strings.Repeat("0", 64)
	lookup := func(int64) (*pgdb.TaskArchive, error) { return job, nil }
	if err := recoverLocalArchiveDeletes(data, lookup); err == nil {
		t.Fatal("ignored a conflict between the reservation and database")
	}
	mustWriteFile(t, reservation, "different")
	noRow := func(int64) (*pgdb.TaskArchive, error) { return nil, nil }
	if err := recoverLocalArchiveDeletes(data, noRow); err == nil {
		t.Fatal("removed a replacement after the database row was deleted")
	}
	if got, err := os.ReadFile(reservation); err != nil || string(got) != "different" {
		t.Fatal("lost the replacement package", err)
	}
}

func TestTaskArchiveLocalDeleteNameLength(t *testing.T) {
	data := t.TempDir()
	job := localDeleteFixture(t, data)
	job.ArchivePath = filepath.Join(taskArchiveRoot(data), strings.Repeat("a", 247)+".tar.zst")
	job.ID, job.TaskID = 1<<63-1, 1<<63-1
	d, err := newLocalArchiveDelete(nil, data, job)
	if err != nil || len(d.staged) > 255 || !strings.HasSuffix(d.staged, "."+job.SHA256) {
		t.Fatal("a long package name cannot be staged", err)
	}
	job.ArchivePath = filepath.Join(taskArchiveRoot(data), "x"+d.original)
	if _, err := newLocalArchiveDelete(nil, data, job); err == nil {
		t.Fatal("accepted an oversized package name")
	}
}

func TestTaskArchiveLocalDeleteValidatesPackage(t *testing.T) {
	for _, kind := range []string{"directory", "symlink", "hardlink", "linked parent", "wrong task", "wrong archive", "checksum"} {
		t.Run(kind, func(t *testing.T) {
			data := t.TempDir()
			job := localDeleteFixture(t, data)
			path := job.ArchivePath
			other := filepath.Join(data, "other")
			switch kind {
			case "directory", "symlink":
				if err := os.Rename(path, other); err != nil {
					t.Fatal(err)
				}
				if kind == "directory" {
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Symlink(other, path); err != nil {
					t.Skipf("links unavailable: %v", err)
				}
			case "hardlink":
				if err := os.Link(path, other); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
			case "linked parent":
				if err := os.Rename(taskArchiveRoot(data), other); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("../other", taskArchiveRoot(data)); err != nil {
					t.Skipf("links unavailable: %v", err)
				}
				if err := recoverLocalArchiveDeletes(data, nil); err == nil {
					t.Fatal("recovery accepted a linked package directory")
				}
			case "wrong task":
				job.TaskID++
			case "wrong archive":
				job.ID++
			case "checksum":
				mustWriteFile(t, path, "different")
			}
			if stage, err := stageLocalArchiveDelete(data, job); err == nil || stage != nil {
				t.Fatal("accepted an invalid package")
			}
			if _, err := os.Lstat(path); err != nil {
				t.Fatal("original was moved", err)
			}
		})
	}
}

func TestTaskArchiveLocalDeleteDatabaseRollback(t *testing.T) {
	s, recorded := archiveEvidenceFixture(t)
	pg := s.m.pg
	finding, err := pg.GetFinding(recorded.FindingID)
	if err != nil || finding == nil || finding.TaskID == nil {
		t.Fatal("missing fixture", err)
	}
	id := *finding.TaskID
	if err := s.m.SetTaskPaused(strconv.FormatInt(id, 10), true); err != nil {
		t.Fatal(err)
	}
	queued, err := pg.QueueTaskArchive(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	job, err := pg.GetTaskArchive(queued.ID)
	if err != nil || job == nil || job.State != pgdb.ArchiveReady {
		t.Fatal("missing package", err)
	}
	// No deletion was claimed, so the database must reject this operation.
	if err := s.deleteTaskArchive(job); !errors.Is(err, pgdb.ErrTaskArchiveState) {
		t.Fatal("expected a failed metadata transaction", err)
	}
	if err := verifyStagedLocalPackage(s.m.dir, job); err != nil {
		t.Fatal("rollback did not restore the original package", err)
	}
	if _, err := pg.QueueTaskArchiveDelete(job.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	if item, err := pg.GetTaskArchive(job.ID); err != nil || item != nil {
		t.Fatal("archive metadata remained", err)
	}
	reservation := job.ArchivePath + fmt.Sprintf(".deleting-%d", job.ID)
	for _, path := range []string{job.ArchivePath, reservation, reservation + "." + job.SHA256} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("deleted package remained", err)
		}
	}
}
