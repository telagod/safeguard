package server

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	pgdb "github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
)

// The test drives each job itself. Avoid starting the HTTP server and its
// background consumers, which would share the context and claim queued jobs.
func archiveEvidenceFixture(t *testing.T) (*Server, *pgdb.RecordedFinding) {
	t.Helper()
	skipWithoutDSN(t)
	t.Setenv("SAFEGUARD_CONFIG", filepath.Join(t.TempDir(), "absent.json"))
	t.Setenv("SAFEGUARD_JWT_KEY_DIR", t.TempDir())
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	m.traffic, err = traffic.Open(filepath.Join(m.dir, "traffic"), ":0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ctx: t.Context(), m: m, engine: NewEngine(m)}
	task, err := m.CreateTask("traffic evidence API", "local evidence", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	id, err := strconv.ParseInt(task.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.engine.StopTask(task.ID)
		_, _ = m.pg.DeleteFindingsByTask(id)
		_, _ = m.pg.Exec(`DELETE FROM task_archives WHERE task_id=$1`, id)
		_ = m.pg.DeleteTask(id)
	})
	f, err := m.pg.Exploration(task.ExpID).RecordFinding(s.ctx, pgdb.RecordFindingInput{
		TaskID: id, ExplorationID: task.ExpID, Worker: "test", VulnClass: "TEST", Summary: "bound evidence", Name: "Evidence API", Severity: "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, f
}

// Leave the restore worker one free connection throughout the real package
// round trip. The empty archive must also ignore a busy evidence lock.
func TestTaskArchiveRestoreOneFreeConnection(t *testing.T) {
	for _, bound := range []bool{true, false} {
		t.Run("evidence="+strconv.FormatBool(bound), func(t *testing.T) {
			s, recorded := archiveEvidenceFixture(t)
			pg, store := s.m.pg, s.evidenceStore()
			finding, err := pg.GetFinding(recorded.FindingID)
			if err != nil || finding == nil || finding.TaskID == nil {
				t.Fatal("missing test finding", err)
			}
			id := *finding.TaskID
			var snapshot pgdb.TrafficEvidenceSnapshot
			if bound {
				seedServerEvidenceFlow(t, s, "fixture", []byte("test body for archive restore"))
				bindings, err := store.Bind(s.ctx, recorded.FindingID, []pgdb.TrafficRef{{TrafficID: "fixture"}})
				if err != nil {
					t.Fatal(err)
				}
				snapshot = bindings.Bindings[0].Snapshot
			}
			if err := s.m.SetTaskPaused(strconv.FormatInt(id, 10), true); err != nil {
				t.Fatal(err)
			}
			job, err := pg.QueueTaskArchive(id)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.runOneTaskArchiveJob(); err != nil {
				t.Fatal(err)
			}
			if bound {
				now := time.Now()
				for _, at := range []time.Time{now, now.Add(48 * time.Hour)} {
					if err := store.Collect(s.ctx, at); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := pg.QueueTaskArchiveRestore(job.ID); err != nil {
				t.Fatal(err)
			}
			defer pg.SetMaxOpenConns(pg.Stats().MaxOpenConnections)
			pg.SetMaxOpenConns(1)
			release := make(chan struct{})
			lockDone := make(chan error, 1)
			if !bound {
				pg.SetMaxOpenConns(2)
				locked := make(chan struct{})
				go func() {
					lockDone <- pg.WithEvidenceTx(s.ctx, func(*sql.Tx) error {
						close(locked)
						<-release
						return nil
					})
				}()
				select {
				case <-locked:
				case err := <-lockDone:
					t.Fatal("locking empty archive fixture", err)
				}
			}
			finished := make(chan error, 1)
			go func() { finished <- s.runOneTaskArchiveJob() }()
			select {
			case err = <-finished:
				close(release)
			case <-time.After(8 * time.Second):
				// Unblock the worker before fixture cleanup on regression.
				close(release)
				pg.SetMaxOpenConns(4)
				err = <-finished
				t.Error("restore blocked on an additional connection or an unnecessary evidence lock")
			}
			if !bound {
				if lockErr := <-lockDone; lockErr != nil {
					t.Fatal(lockErr)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := pg.GetFindingTraffic(s.ctx, recorded.FindingID)
			expected := 0
			if bound {
				expected = 1
			}
			if err != nil || got == nil || len(got.Bindings) != expected {
				t.Fatal("unexpected restored bindings", err)
			}
			if bound {
				if got.Bindings[0].Snapshot.ID != snapshot.ID {
					t.Fatal("restored evidence identity changed")
				}
				body, _, err := store.OpenBody(snapshot, "response")
				if err != nil {
					t.Fatal(err)
				}
				_ = body.Close()
			}
		})
	}
}
