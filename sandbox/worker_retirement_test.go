package sandbox

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestDockerWorkerRetirementRequiresConfirmedCleanup(t *testing.T) {
	b, _ := newFakeProxyDocker(t)
	b.enableLeases()
	old, command := sha256Hex("original-worker"), sha256Hex("interrupted")
	tc := seedTask(b, "n1", old, sha256Hex("egress-fixture-n1"), b.resourceName(b.cfg.TaskNetPrefix, "n1"))
	tc.scopeHash, tc.verifiedAt = scopeFingerprint(nil, nil), time.Now()
	transport := b.http.Transport
	var dispatches, deletions int
	var allowRemoval bool
	b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.Method + " " + r.URL.Path {
		case "POST /containers/" + old + "/exec":
			dispatches++
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": command})
		case "POST /exec/" + command + "/start":
			w.WriteHeader(http.StatusInternalServerError)
		case "POST /containers/" + old + "/start":
			t.Fatal("unconfirmed worker restarted")
		case "DELETE /containers/" + old:
			deletions++
			if allowRemoval {
				w.WriteHeader(http.StatusNoContent)
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		default:
			return transport.RoundTrip(r)
		}
		return w.Result(), nil
	})
	req := ExecRequest{RunDir: "main", Argv: []string{"fixture"}}
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := b.Exec(t.Context(), "n1", req); err == nil || tc.retiringWorker != old || tc.workerID != old || !tc.verifiedAt.IsZero() || dispatches != 1 || deletions != attempt {
			t.Fatalf("attempt %d reused or lost an unconfirmed worker", attempt)
		}
	}
	allowRemoval = true
	if _, err := b.Exec(t.Context(), "n1", req); err != nil || tc.workerID == old || tc.workerID == "" || tc.retiringWorker != "" || dispatches != 1 || deletions != 3 {
		t.Fatal("retry did not replace the confirmed old worker", err)
	}
	// A sibling's late cleanup concerns its original immutable ID only.
	next, verifiedAt := tc.workerID, tc.verifiedAt
	allowRemoval = false
	if err := b.removeExecWorker(t.Context(), tc, old); err == nil || tc.retiringWorker != "" || tc.workerID != next || !tc.verifiedAt.Equal(verifiedAt) {
		t.Fatal("late failed cleanup tainted replacement worker")
	}
	if _, err := b.Exec(t.Context(), "n1", req); err != nil || tc.workerID != next || deletions != 4 || dispatches != 1 {
		t.Fatal("replacement could not be reused", err)
	}
}

func TestKubeWorkerRetirementRequiresConfirmedCleanup(t *testing.T) {
	for _, fault := range []string{"inspection", "delete"} {
		t.Run(fault, func(t *testing.T) {
			f, b, old := runningKubeTask(t)
			transport := b.http.Transport
			denyInspection := fault == "inspection"
			b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
				if denyInspection && r.Method == "GET" && r.URL.Path == b.nsPath("pods")+"/"+old.workerPod {
					w := httptest.NewRecorder()
					w.WriteHeader(http.StatusServiceUnavailable)
					return w.Result(), nil
				}
				return transport.RoundTrip(r)
			})
			f.mu.Lock()
			f.execFn = func(_ string, argv []string) (string, string, int) {
				if slices.Contains(argv, "--kill-uid") {
					return "", "", 1
				}
				return "", "", 0
			}
			f.failDelete[old.workerPod] = true
			f.mu.Unlock()
			if err := b.killWorker(t.Context(), "7", old.workerUID); err == nil {
				t.Fatal("simulated cleanup failure succeeded")
			}
			cur := b.getTask("7")
			if cur == nil || cur.workerUID != old.workerUID || cur.verified || !cur.workerRetiring || !old.verified || old.workerRetiring {
				t.Fatal("failed stop lost the UID, allowed reuse, or mutated a published snapshot")
			}
			denyInspection = false
			if _, err := b.Exec(t.Context(), "7", execReq("do-not-reuse")); err == nil || slices.Contains(f.lastExec(), "do-not-reuse") || f.obj("pods", old.workerPod) == nil {
				t.Fatal("unconfirmed worker reached execution")
			}
			f.mu.Lock()
			delete(f.failDelete, old.workerPod)
			f.execFn = nil
			f.mu.Unlock()
			if _, err := b.Exec(t.Context(), "7", execReq("replacement")); err != nil {
				t.Fatal("failed to retry retirement", err)
			}
			next := b.getTask("7")
			if next == nil || next.workerUID == old.workerUID || !next.verified || next.workerRetiring || f.obj("pods", old.workerPod) != nil || !slices.Contains(f.lastExec(), "replacement") {
				t.Fatal("unconfirmed pod was reused after a cleanup failure")
			}
			if err := b.killWorker(t.Context(), "7", old.workerUID); err != nil || b.getTask("7") != next {
				t.Fatal("late cleanup disturbed the replacement", err)
			}
		})
	}
}

func TestKubeWorkerRetirementPreservesAdmittedLeaf(t *testing.T) {
	f, b, old := runningKubeTask(t)
	unlock, _ := b.lockTask("7")
	defer unlock()
	main := *old
	main.run = runChecks{leaf: "main"}
	b.setTask("7", &main)
	// Simulate the setup phase after assigning the desired leaf but before
	// retiring the old worker. A failed cleanup must preserve its real mount.
	switching := main
	switching.run = runChecks{leaf: "i1"}
	f.mu.Lock()
	f.failDelete[old.workerPod] = true
	f.mu.Unlock()
	if err := b.retireReplacedPods(t.Context(), &switching, true, false); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatal("expected retirement failure")
	}
	b.rejectWorker(&switching)
	got := b.getTask("7")
	if got.workerUID != old.workerUID || got.run.leaf != "main" || !got.workerRetiring || got.verified || switching.run.leaf != "i1" {
		t.Fatal("failed handoff relabeled the old pod or allowed it to run")
	}
	// A newly created worker with a different UID keeps its own receipt.
	switching.workerUID = "new-uid"
	b.rejectWorker(&switching)
	if got := b.getTask("7"); got.run.leaf != "i1" || !got.workerRetiring || got.verified {
		t.Fatal("replacement UID inherited the previous generation's leaf")
	}
}
