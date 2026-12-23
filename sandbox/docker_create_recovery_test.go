package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// This transport records exactly what was submitted, even when the caller
// never receives the create reply. It uses no socket or live Docker service.
type dockerCreationEngine struct {
	t               *testing.T
	task            *taskContainers
	name, id        string
	labels          map[string]string
	code            int
	reply           string
	badOwner        bool
	createErr       error
	cancel          context.CancelFunc
	hidden          bool
	byID            int
	byName          int
	renamed         bool
	keepAfterDelete bool
	deleteCode      int
	deletes         []string
	posts           int
}

func creationFixture(t *testing.T) (*DockerBackend, *taskContainers, *dockerCreationEngine) {
	t.Helper()
	engine := &dockerCreationEngine{t: t, code: http.StatusCreated, id: sha256Hex("created")}
	b := &DockerBackend{
		cfg:   DockerConfig{DeploymentID: "fixture", TaskNetPrefix: "safeguard-task-", RestrictRunAccess: true},
		http:  dockerEngineClient(engine),
		tasks: make(map[string]*taskContainers),
	}
	engine.task = seedTask(b, "t1", "", "", b.resourceName(b.cfg.TaskNetPrefix, "t1"))
	return b, engine.task, engine
}

func (e *dockerCreationEngine) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	switch {
	case r.Method == "POST" && r.URL.Path == "/containers/create":
		e.posts++
		defer r.Body.Close()
		var spec struct{ Labels map[string]string }
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			e.t.Fatal("invalid creation request")
		}
		e.labels = spec.Labels
		e.name = r.URL.Query().Get("name")
		if p := e.task.pendingCreate; p == nil || p.name != e.name || e.labels[labelDockerCreate] == "" || p.labels[labelDockerCreate] != e.labels[labelDockerCreate] {
			e.t.Fatal("creation dispatched before registration")
		}
		if e.cancel != nil {
			e.cancel()
		}
		if e.createErr != nil {
			return nil, e.createErr
		}
		if e.badOwner {
			e.labels[LabelManagedBy] = "untrusted"
		}
		if e.code == http.StatusTemporaryRedirect {
			w.Header().Set("Location", "/containers/create?name="+e.name)
		}
		w.WriteHeader(e.code)
		if e.reply == "" {
			e.reply = `{"Id":`
		}
		_, _ = io.WriteString(w, e.reply)
	case r.Method == "GET" && r.URL.Path == "/containers/json":
		items := []dockerInventoryItem{}
		if !e.hidden {
			items = append(items, dockerInventoryItem{ID: e.id, Labels: e.labels})
		}
		_ = json.NewEncoder(w).Encode(items)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/networks/"):
		if e.task.pendingCreate != nil {
			e.t.Fatal("network released while creation was pending")
		}
		w.WriteHeader(http.StatusNotFound)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/containers/"):
		if err := r.Context().Err(); err != nil {
			e.t.Fatal("inspection inherited canceled creation")
		}
		byName := r.URL.Path == "/containers/"+e.name+"/json"
		byID := r.URL.Path == "/containers/"+e.id+"/json"
		switch {
		case byName && e.byName != 0:
			w.WriteHeader(e.byName)
		case byID && e.byID != 0:
			w.WriteHeader(e.byID)
		case e.hidden || (!byID && (!byName || e.renamed)):
			w.WriteHeader(http.StatusNotFound)
		default:
			name := "/" + e.name
			if e.renamed {
				name = "/renamed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": e.id, "Name": name, "Config": map[string]any{"Labels": e.labels}})
		}
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/containers/"):
		e.deletes = append(e.deletes, strings.TrimPrefix(r.URL.Path, "/containers/"))
		if !e.keepAfterDelete {
			e.hidden = true
		}
		if e.deleteCode != 0 {
			w.WriteHeader(e.deleteCode)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		e.t.Fatal("unexpected container operation")
	}
	return w.Result(), nil
}

func TestDockerCreateRejectedWithoutCleanupAuthority(t *testing.T) {
	for _, fault := range []string{"cancel before POST", "serialization", "dial", "400", "404", "409 matching all labels", "409 twice", "forged marker", "wrong target"} {
		t.Run(fault, func(t *testing.T) {
			b, tc, e := creationFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			name, spec := conflictTarget, conflictSpec("t1")
			wantRequests := 1
			switch fault {
			case "cancel before POST":
				cancel()
				wantRequests = 0
			case "serialization":
				spec["invalid"] = make(chan bool)
				wantRequests = 0
			case "dial":
				e.createErr = &net.OpError{Op: "dial", Net: "unix", Err: io.EOF}
			case "400":
				e.code = 400
			case "404":
				e.code = 404
			case "409 matching all labels":
				e.code = 409
			case "409 twice":
				e.code, e.hidden, wantRequests = 409, true, 2
			case "forged marker":
				spec["Labels"].(map[string]string)[labelDockerCreate] = "not-registered"
				wantRequests = 0
			case "wrong target":
				name = "another-name"
				wantRequests = 0
			}
			if id, err := b.createContainer(ctx, tc, name, spec); err == nil || id != "" || errors.Is(err, errDockerCreatePending) ||
				tc.pendingCreate != nil || len(e.deletes) != 0 || e.posts != wantRequests {
				t.Fatalf("rejection authorized cleanup or retained a pending creation: requests=%d", e.posts)
			}
			if err := b.Delete(t.Context(), "t1"); err != nil || len(e.deletes) != 0 || b.WorkerCount() != 0 {
				t.Fatal("rejected creation leaked authority into deletion", err)
			}
		})
	}
}

func TestDockerCreateUnconfirmedIdentityNeverReplaced(t *testing.T) {
	for _, fault := range []string{LabelTask, LabelManagedBy, LabelDeployment, LabelComponent, labelDockerCreate, "custom", "replaced", "missing ID", "prefix", "name inspection", "ID inspection", "renamed"} {
		t.Run(fault, func(t *testing.T) {
			b, tc, e := creationFixture(t)
			spec := conflictSpec("t1")
			labels := spec["Labels"].(map[string]string)
			labels["custom"] = "exact"
			if id, err := b.createContainer(t.Context(), tc, conflictTarget, spec); id != "" || !errors.Is(err, errDockerCreatePending) || tc.pendingCreate == nil ||
				tc.pendingCreate.id != e.id || strings.Contains(err.Error(), e.labels[labelDockerCreate]) {
				t.Fatal("failed to pin the exact lost creation or leaked request marker")
			}
			initial := e.id
			switch fault {
			case "replaced":
				e.id = sha256Hex("replacement")
			case "missing ID":
				e.id = ""
			case "prefix":
				e.id = e.id[:12]
			case "name inspection":
				e.byName = 503
			case "ID inspection":
				e.byID = 404
			case "renamed":
				e.renamed = true
			default:
				// Mutating the original spec must not change the registration.
				labels[fault] = "other"
				e.labels[fault] = "other"
			}
			if err := b.Delete(t.Context(), "t1"); err == nil || len(e.deletes) != 0 || tc.pendingCreate == nil || tc.pendingCreate.id != initial || b.WorkerCount() != 1 {
				t.Fatal("unverified or replaced holder deleted, forgotten or adopted")
			}
			if _, err := b.ensureAssignedTask(t.Context(), tc, nil, nil, false, nil, nil, "main"); err == nil || e.posts != 1 || len(e.deletes) != 0 {
				t.Fatal("task setup reused an unconfirmed creation")
			}
			e.hidden, e.byName, e.byID = true, 0, 0
			if err := b.Delete(t.Context(), "t1"); err != nil || len(e.deletes) != 0 || b.WorkerCount() != 0 {
				t.Fatal("could not settle after administrator removal", err)
			}
		})
	}
}

func TestDockerCreateLateWorkerFencesLeaseUntilRetriedRemoval(t *testing.T) {
	for _, fault := range []string{"cancel during POST", "transport failure", "redirect", "408", "503"} {
		t.Run(fault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, tc, e := creationFixture(t)
				rs, err := NewRunnerServer("synthetic", "fixture", b)
				if err != nil {
					t.Fatal(err)
				}
				stopTestLeaseTimers(t, rs, "t1")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				e.hidden = true
				switch fault {
				case "cancel during POST":
					e.cancel, e.createErr = cancel, context.Canceled
				case "transport failure":
					e.createErr = io.ErrUnexpectedEOF
				case "redirect":
					e.code = http.StatusTemporaryRedirect
				case "408":
					e.code = 408
				case "503":
					e.code = 503
				}
				spec := conflictSpec("t1")
				spec["Labels"].(map[string]string)[LabelComponent] = ComponentWorker
				name := b.resourceName("safeguard-worker-", "t1")
				if id, err := b.createContainer(ctx, tc, name, spec); !errors.Is(err, errDockerCreatePending) || id != "" || tc.pendingCreate == nil || tc.pendingCreate.id != "" || e.posts != 1 {
					t.Fatal("late worker was not fenced")
				}
				g := leaseGrant{Protocol: protocolForIsolation(ModeRequired), Isolation: ModeRequired, Consumer: "t1", Revision: 4, Operation: "exec", RequestDigest: sha256Hex("request")}
				if err := rs.revokePolicy(t.Context(), "t1", 4); !errors.Is(err, errDockerCreatePending) {
					t.Fatal("absence before commit accepted as final proof", err)
				}
				if _, err := rs.grantLease(g); err == nil || b.WorkerCount() != 1 || len(e.deletes) != 0 {
					t.Fatal("lease reopened before the delayed create was settled")
				}
				retry := func(keep bool, status int) {
					// The timer was already scheduled. Publish the simulated
					// daemon transition under the same lock Delete takes before
					// querying it. Advancing synthetic time alone is not a lock.
					tc.cleanupMu.Lock()
					e.hidden, e.keepAfterDelete, e.deleteCode = false, keep, status
					tc.cleanupMu.Unlock()
					time.Sleep(leaseRetry + time.Millisecond)
					synctest.Wait()
				}
				// The first retry sees the committed worker but the delete fails.
				retry(true, 503)
				if _, err := rs.grantLease(g); err == nil || tc.pendingCreate == nil || tc.pendingCreate.id != e.id || !slices.Equal(e.deletes, []string{e.id}) {
					t.Fatal("failed removal lost its fence or immutable ID")
				}
				retry(false, 0)
				if _, err := rs.grantLease(g); err != nil || b.WorkerCount() != 0 || tc.pendingCreate != nil || !slices.Equal(e.deletes, []string{e.id, e.id}) {
					t.Fatal("verified cleanup did not release the lease", err)
				}
			})
		})
	}
}

func TestDockerCreatePartialIdentityCannotAuthorizeReplacement(t *testing.T) {
	for _, fault := range []string{"trailing response", "duplicate identity", "wrong first owner", "renamed before inspection"} {
		t.Run(fault, func(t *testing.T) {
			b, tc, e := creationFixture(t)
			first, replacement := e.id, sha256Hex("later-holder")
			switch fault {
			case "trailing response":
				e.reply = `{"Id":"` + first + `"}{}`
				e.id = replacement
			case "duplicate identity":
				e.reply = `{"Id":"` + first + `","ID":"` + replacement + `"}`
				e.id = replacement
			case "wrong first owner":
				e.badOwner = true
			case "renamed before inspection":
				e.renamed = true
			}
			if id, err := b.createContainer(t.Context(), tc, conflictTarget, conflictSpec("t1")); id != "" || !errors.Is(err, errDockerCreatePending) || tc.pendingCreate == nil || tc.pendingCreate.id != "" {
				t.Fatal("ambiguous receipt became an authorized container identity")
			}
			if err := b.Delete(t.Context(), "t1"); err == nil || tc.pendingCreate == nil || tc.pendingCreate.observed != first || len(e.deletes) != 0 {
				t.Fatal("untrusted observation authorized cleanup or was forgotten")
			}
			// Even an exact copy of all labels on the new holder must fail.
			e.labels[LabelManagedBy] = ManagedByRunner
			e.renamed, e.id = false, replacement
			if err := b.Delete(t.Context(), "t1"); err == nil || tc.pendingCreate == nil || tc.pendingCreate.id != "" || len(e.deletes) != 0 {
				t.Fatal("replacement authorized by a partial receipt")
			}
		})
	}
}

func TestDockerCreateRetainsRemovalUntilAbsenceConfirmed(t *testing.T) {
	for _, fault := range []string{"lost delete response", "success but still present", "replaced after delete failure", "different backend"} {
		t.Run(fault, func(t *testing.T) {
			b, tc, e := creationFixture(t)
			if _, err := b.createContainer(t.Context(), tc, conflictTarget, conflictSpec("t1")); !errors.Is(err, errDockerCreatePending) {
				t.Fatal("missing temporary creation record")
			}
			if fault == "different backend" {
				other, _, engine := creationFixture(t)
				if err := other.reconcileCreate(t.Context(), tc); err == nil || tc.pendingCreate == nil || len(engine.deletes) != 0 || len(e.deletes) != 0 {
					t.Fatal("a different instance accepted local creation authority")
				}
				return
			}
			initial := e.id
			e.keepAfterDelete = fault != "lost delete response"
			if fault != "success but still present" {
				e.deleteCode = 503
			}
			if err := b.Kill(t.Context(), "t1"); err == nil || tc.pendingCreate == nil || tc.pendingCreate.id != initial || !slices.Equal(e.deletes, []string{initial}) {
				t.Fatal("ambiguous container removal accepted or forgotten")
			}
			if fault == "replaced after delete failure" {
				e.id = sha256Hex("replacement")
				if err := b.Delete(t.Context(), "t1"); err == nil || tc.pendingCreate == nil || tc.pendingCreate.id != initial || len(e.deletes) != 1 {
					t.Fatal("delete retry accepted a replacement")
				}
			}
			e.hidden = true
			if err := b.Delete(t.Context(), "t1"); err != nil || tc.pendingCreate != nil || b.WorkerCount() != 0 || len(e.deletes) != 1 {
				t.Fatal("confirmed removal did not retire the original receipt", err)
			}
		})
	}
}

func TestDockerCreateLateWorkerAbsenceAfterGraceReleasesFence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, tc, e := creationFixture(t)
		rs, err := NewRunnerServer("synthetic", "fixture", b)
		if err != nil {
			t.Fatal(err)
		}
		stopTestLeaseTimers(t, rs, "t1")
		e.hidden = true
		e.createErr = io.ErrUnexpectedEOF
		spec := conflictSpec("t1")
		spec["Labels"].(map[string]string)[LabelComponent] = ComponentWorker
		name := b.resourceName("safeguard-worker-", "t1")
		if id, err := b.createContainer(t.Context(), tc, name, spec); !errors.Is(err, errDockerCreatePending) || id != "" || tc.pendingCreate == nil {
			t.Fatal("late worker was not fenced")
		}
		if err := rs.revokePolicy(t.Context(), "t1", 4); !errors.Is(err, errDockerCreatePending) {
			t.Fatal("absence before grace accepted as final proof", err)
		}
		time.Sleep(lateCreateGrace + time.Second)
		if err := rs.revokePolicy(t.Context(), "t1", 4); err != nil || tc.pendingCreate != nil || b.WorkerCount() != 0 {
			t.Fatal("late create absence after grace did not release the fence", err)
		}
	})
}
