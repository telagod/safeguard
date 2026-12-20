package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDockerUntrackedStopReservesNameThroughNetworkRemoval(t *testing.T) {
	const task = "7"
	started, proceed := make(chan struct{}), make(chan struct{})
	network := sha256Hex("orphan")
	b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /containers/json":
			_, _ = w.Write([]byte("[]"))
		case "GET /networks/safeguard-task-fixture-7":
			close(started)
			select {
			case <-proceed:
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(dockerNetworkReceipt{
				Name: "safeguard-task-fixture-7", Driver: "bridge", Internal: true,
				dockerInventoryItem: dockerInventoryItem{ID: network, Labels: map[string]string{LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner, LabelTask: task}},
			})
		case "DELETE /networks/" + network:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected operation during stop: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	b.enableLeases()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	resume := sync.OnceFunc(func() { close(proceed) })
	defer resume()
	done := make(chan error, 1)
	go func() { done <- b.Delete(ctx, task) }()
	waitSignal(t, ctx, started)
	if _, err := b.Exec(ctx, task, ExecRequest{Argv: []string{"fixture"}}); !errors.Is(err, ErrNotFound) {
		t.Fatal("admitted an exec during orphan removal", err)
	}
	if err := b.Kill(ctx, task); err == nil {
		t.Error("reported a completed stop before network removal")
	}
	resume()
	if err := <-done; err != nil || b.WorkerCount() != 0 {
		t.Fatal("untracked stop did not finish cleanly", err)
	}
	if _, _, err := b.pinTask(task); err != nil {
		t.Fatal("task name left reserved", err)
	}
}

func TestDockerFailedStopFencesEarlierAndConcurrentPins(t *testing.T) {
	for _, action := range []string{"kill", "delete"} {
		t.Run(action, func(t *testing.T) {
			attempted, proceed := make(chan struct{}), make(chan struct{})
			b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || r.URL.Path != "/containers/old" {
					t.Errorf("unexpected task reentry %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				close(attempted)
				select {
				case <-proceed:
				case <-r.Context().Done():
				}
				http.Error(w, "synthetic failure", 500)
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			resume := sync.OnceFunc(func() { close(proceed) })
			defer resume()
			tc := seedTask(b, "7", "old", "proxy", "net")
			tc.activeExecs.Store(1)
			_, before, err := b.pinTask("7")
			if err != nil {
				t.Fatal(err)
			}
			stop := b.Kill
			if action == "delete" {
				stop = b.Delete
			}
			done := make(chan error, 1)
			go func() { done <- stop(ctx, "7") }()
			waitSignal(t, ctx, attempted)
			_, during, err := b.pinTask("7")
			if err != nil {
				t.Fatal(err)
			}
			resume()
			if err := <-done; err == nil || tc.workerID != "old" {
				t.Fatal("cleanup lost a failed worker", err)
			}
			for _, epoch := range []uint64{before, during} {
				if _, err := b.ensureTaskState(ctx, tc, nil, nil, &epoch); !errors.Is(err, ErrNotFound) {
					t.Error("stale generation remained valid", err)
				}
			}
		})
	}
}

func TestDockerScopeLossCannotKeepCallers(t *testing.T) {
	f := &fakeDocker{}
	b := newFakeDockerBackend(t, f)
	b.enableLeases()
	tc := seedMCP(t, b)
	tc.proxyID, tc.scopeHash = "", ""
	// Force the next setup to stop at mount inspection. The old callers
	// must be retired before any attempt to publish a replacement policy.
	b.cfg.RequireMountInspection = true
	if _, err := b.ensureTask(t.Context(), "t1", []string{"fixture.invalid"}, nil); err == nil {
		t.Fatal("incomplete mount inspection succeeded")
	}
	if !f.seen("DELETE /containers/mcp-1") || !f.seen("DELETE /containers/worker-1") || tc.workerID != "" || len(tc.mcps) != 0 {
		t.Fatal("lost scope left a previous caller alive")
	}
}

func TestDockerConflictWithoutRemovalProofKeepsWorker(t *testing.T) {
	f := &fakeDocker{execStatus: 409, deleteCode: map[string]int{"stale": 500}}
	b := newFakeDockerBackend(t, f)
	tc := seedTask(b, "7", "stale", "proxy", "net")
	tc.scopeHash = scopeFingerprint(nil, nil)
	if _, err := b.Exec(t.Context(), "7", ExecRequest{Argv: []string{"fixture"}}); err == nil {
		t.Fatal("reported a successful execution after a creation conflict")
	}
	if tc.workerID != "stale" || !f.seen("DELETE /containers/stale") || f.seen("POST /containers/create") {
		t.Fatal("worker ID lost before confirmed removal")
	}
}

func TestDockerTaskNetworkCreationAndDeletionUseSameID(t *testing.T) {
	for _, fault := range []string{"creationID", "sameName", "differentDriver", "lostLabels", "incomplete", "complete"} {
		t.Run(fault, func(t *testing.T) {
			const name = "safeguard-task-fixture-7"
			original := sha256Hex("origin")
			var mu sync.Mutex
			reads, removals := 0, 0
			b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.Method + " " + r.URL.Path {
				case "GET /networks":
					_, _ = w.Write([]byte("[]"))
				case "GET /networks/" + name:
					reads++
					if reads == 1 {
						http.NotFound(w, r)
						return
					}
					receipt := dockerNetworkReceipt{
						Name: name, Driver: "bridge", Internal: true,
						dockerInventoryItem: dockerInventoryItem{ID: original, Labels: map[string]string{LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner, LabelTask: "7"}},
					}
					if reads >= 3 {
						switch fault {
						case "sameName":
							receipt.ID = sha256Hex("replacement")
						case "differentDriver":
							receipt.Driver = "host"
						case "lostLabels":
							delete(receipt.Labels, LabelDeployment)
						case "incomplete":
							receipt.ID = original[:12]
						}
					}
					_ = json.NewEncoder(w).Encode(receipt)
				case "POST /networks/create":
					id := original
					if fault == "creationID" {
						id = sha256Hex("changed")
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"Id": id})
				case "DELETE /networks/" + original:
					removals++
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected operation %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			tc := seedTask(b, "7", "", "", name)
			err := b.inspectOrCreateNetwork(t.Context(), name, true, "7", &tc.netID, true)
			if (err != nil) != (fault == "creationID") {
				t.Fatalf("creation identity validation: %v", err)
			}
			if tc.netID == "" {
				t.Fatal("creation identity forgotten")
			}
			err = b.Delete(t.Context(), "7")
			mu.Lock()
			defer mu.Unlock()
			if fault == "complete" {
				if err != nil || removals != 1 || b.WorkerCount() != 0 {
					t.Fatal("failed to remove confirmed network", err)
				}
			} else if err == nil || removals != 0 || b.WorkerCount() != 1 || tc.netID == "" {
				t.Fatal("network ownership uncertainty was lost", err)
			}
		})
	}
}

func TestDockerExecReceiptMustMatchWorkerAndCommand(t *testing.T) {
	id := sha256Hex("exec")
	for _, body := range []string{
		`{"ID":"` + id + `","ContainerID":"other","Running":false,"ExitCode":0}`,
		`{"ID":"` + sha256Hex("other") + `","ContainerID":"worker","Running":false,"ExitCode":0}`,
		`{"ID":"` + id + `","ContainerID":"worker","Running":false,"ExitCode":0}{}`,
		`{"ID":"` + id + `","ContainerID":"worker","Running":false,"ExitCode":0}x`,
	} {
		b := newFakeDockerBackend(t, &fakeDocker{inspectBody: body})
		if _, err := b.completedExec(t.Context(), id, "worker"); err == nil {
			t.Error("unverified exec completion")
		}
	}
}

func TestDockerDaemonErrorsNeverEchoRequest(t *testing.T) {
	const marker = "SYNTHETIC-REQUEST-CONTENT"
	b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, marker, 500)
	}))
	if _, err := b.createContainer(t.Context(), seedTask(b, "t1", "", "", ""), conflictTarget, conflictSpec("t1")); err == nil || strings.Contains(err.Error(), marker) {
		t.Fatal("daemon error body escaped")
	}
	if _, err := b.execContainer(t.Context(), "fixture", ExecRequest{Argv: []string{"fixture"}}, nil); err == nil || strings.Contains(err.Error(), marker) {
		t.Fatal("exec error body escaped")
	}
}
