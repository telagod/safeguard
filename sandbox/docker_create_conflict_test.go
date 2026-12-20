package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeDockerConflict routes container create/inspect/remove against an
// in-memory holder so createContainer's 409 path can be exercised without a
// Docker daemon.
type fakeDockerConflict struct {
	mu          sync.Mutex
	creates     int
	removes     []string
	inspected   []string
	holder      *holderSpec
	createAfter int  // first createAfter creates return 409
	lostReply   bool // the first POST committed the holder before losing its receipt
	markers     []string
}
type holderSpec struct {
	id          string
	inspectName string
	image       string
	env         []string
	labels
}
type labels map[string]string

func (f *fakeDockerConflict) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			f.creates++
			var spec struct{ Labels map[string]string }
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.markers = append(f.markers, spec.Labels[labelDockerCreate])
			if f.lostReply && f.creates == 1 {
				f.holder.labels[labelDockerCreate] = spec.Labels[labelDockerCreate]
				f.holder.inspectName = "/" + r.URL.Query().Get("name")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"Id":`))
				return
			}
			if f.creates <= f.createAfter {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte("Conflict. The container name is already in use."))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("fresh-" + fmt.Sprint(f.creates))})
		case r.Method == http.MethodGet && len(r.URL.Path) > len("/containers/") && r.URL.Path[len(r.URL.Path)-5:] == "/json":
			name := r.URL.Path[len("/containers/") : len(r.URL.Path)-5]
			f.inspected = append(f.inspected, name)
			if f.holder == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			holder := f.holder.inspectName
			if holder == "" {
				holder = "/" + name
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":   f.holder.id,
				"Name": holder,
				"Config": map[string]any{
					"Image":  f.holder.image,
					"Env":    f.holder.env,
					"Labels": f.holder.labels,
				},
			})
		case r.Method == http.MethodDelete && len(r.URL.Path) > len("/containers/"):
			name := r.URL.Path[len("/containers/"):]
			f.removes = append(f.removes, name)
			if f.holder != nil && f.holder.id == name {
				f.holder = nil
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
}

func newConflictBackend(t *testing.T, fake *fakeDockerConflict) *DockerBackend {
	t.Helper()
	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture", WorkspaceRoot: t.TempDir(), AuditRoot: t.TempDir()})
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	transport := b.http.Transport.(*http.Transport)
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	t.Cleanup(transport.CloseIdleConnections)
	return b
}

func conflictSpec(taskID string) map[string]any {
	return map[string]any{
		"Image": "safeguard-egress:latest",
		"Labels": map[string]string{
			LabelTask:       taskID,
			LabelComponent:  ComponentProxy,
			LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner,
		},
		"Env": []string{"SAFEGUARD_TASK_ID=" + taskID, "SAFEGUARD_SCOPE_DOMAINS=example.com"},
	}
}

const conflictTarget = "safeguard-egress-fixture-t1"

// Simulate a committed POST whose response was lost, followed by a retry
// that encounters a transient name conflict during daemon cleanup. The
// trusted pending record authorizes exactly one removal. A 409 never does.
func retryLostCreate(t *testing.T, fake *fakeDockerConflict, spec map[string]any) (string, error) {
	t.Helper()
	fake.lostReply, fake.createAfter = true, 2
	b := newConflictBackend(t, fake)
	tc := seedTask(b, "t1", "", "", "")
	if id, err := b.createContainer(t.Context(), tc, conflictTarget, spec); id != "" || !errors.Is(err, errDockerCreatePending) ||
		tc.pendingCreate == nil || tc.pendingCreate.id != fake.holder.id || len(fake.removes) != 0 {
		t.Fatal("lost creation was adopted, deleted or forgotten")
	}
	if err := b.reconcileCreate(t.Context(), tc); err != nil || tc.pendingCreate != nil {
		t.Fatal("failed to confirm cleanup", err)
	}
	id, err := b.createContainer(t.Context(), tc, conflictTarget, spec)
	if fake.creates != 3 || len(fake.markers) != 3 || fake.markers[0] == "" || fake.markers[1] == "" || fake.markers[2] == "" ||
		fake.markers[0] == fake.markers[1] || fake.markers[0] == fake.markers[2] || fake.markers[1] == fake.markers[2] {
		t.Fatal("create attempts did not use distinct request identities")
	}
	return id, err
}

// TestCreateConflictReclaimsMatchingHolder: even a holder that matches the
// spec in labels, image and env is NEVER adopted — the inspect does not
// compare privileged, capabilities, network mode, mounts, user or DNS, so the
// only state the runner can vouch for is a fresh create from the current
// spec. A matching holder is removed by ID and recreated.
func TestCreateConflictReclaimsMatchingHolder(t *testing.T) {
	spec := conflictSpec("t1")
	fake := &fakeDockerConflict{createAfter: 1, holder: &holderSpec{
		id:     sha256Hex("existing-proxy"),
		image:  "safeguard-egress:latest",
		env:    []string{"SAFEGUARD_TASK_ID=t1", "SAFEGUARD_SCOPE_DOMAINS=example.com", "EXTRA=1"},
		labels: labels{LabelTask: "t1", LabelComponent: ComponentProxy, LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner},
	}}
	id, err := retryLostCreate(t, fake, spec)
	if err != nil {
		t.Fatalf("createContainer = %v, want reclaim+recreate", err)
	}
	if id == sha256Hex("existing-proxy") {
		t.Fatal("createContainer adopted a holder instead of recreating it")
	}
	if len(fake.removes) != 1 {
		t.Fatalf("matching holder must be reclaimed, got removes %v", fake.removes)
	}
	// The reclaim must delete by the inspected holder's ID, never by name.
	if fake.removes[0] != sha256Hex("existing-proxy") {
		t.Fatalf("reclaim must remove holder by ID %q, got remove of %q", sha256Hex("existing-proxy"), fake.removes[0])
	}
}

func TestCreateConflictReclaimsOutdatedHolder(t *testing.T) {
	spec := conflictSpec("t1")
	// Same task, but the holder predates a scope change: its env lacks the
	// SAFEGUARD_SCOPE_DOMAINS the spec carries. Even with verified creation
	// provenance it must be removed before using the new policy.
	fake := &fakeDockerConflict{createAfter: 1, holder: &holderSpec{
		id:     sha256Hex("stale-proxy"),
		image:  "safeguard-egress:latest",
		env:    []string{"SAFEGUARD_TASK_ID=t1"},
		labels: labels{LabelTask: "t1", LabelComponent: ComponentProxy, LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner},
	}}
	id, err := retryLostCreate(t, fake, spec)
	if err != nil {
		t.Fatalf("createContainer = %v, want reclaim+recreate", err)
	}
	if id == sha256Hex("stale-proxy") {
		t.Fatal("createContainer adopted a stale-scope holder")
	}
	if len(fake.removes) != 1 {
		t.Fatalf("want exactly one reclaim, got removes %v", fake.removes)
	}
	// The reclaim must delete by the inspected holder's ID, never by name:
	// a foreign container that takes the name between the inspect and the
	// remove must not be deletable through this path.
	if fake.removes[0] != sha256Hex("stale-proxy") {
		t.Fatalf("reclaim must remove holder by ID %q, got remove of %q", sha256Hex("stale-proxy"), fake.removes[0])
	}
}

// TestCreateConflictReclaimsRemovedSpecKey: once #821/#910 land, the spec may
// REMOVE an SAFEGUARD_* key (unset SAFEGUARD_DENY_RULES / SAFEGUARD_EGRESS_UPSTREAM). The
// holder that still carries the old value must be reclaimed, not adopted.
func TestCreateConflictReclaimsRemovedSpecKey(t *testing.T) {
	spec := conflictSpec("t1")
	// Same task and image, spec is a subset of the holder env, but the
	// holder carries an SAFEGUARD_* key the spec no longer sets.
	fake := &fakeDockerConflict{createAfter: 1, holder: &holderSpec{
		id:     sha256Hex("stale-rules"),
		image:  "safeguard-egress:latest",
		env:    []string{"SAFEGUARD_TASK_ID=t1", "SAFEGUARD_SCOPE_DOMAINS=example.com", "SAFEGUARD_DENY_RULES=old-value"},
		labels: labels{LabelTask: "t1", LabelComponent: ComponentProxy, LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner},
	}}
	id, err := retryLostCreate(t, fake, spec)
	if err != nil {
		t.Fatalf("createContainer = %v, want reclaim+recreate", err)
	}
	if id == sha256Hex("stale-rules") {
		t.Fatal("createContainer adopted a holder carrying a removed SAFEGUARD_* key")
	}
	if len(fake.removes) != 1 {
		t.Fatalf("want exactly one reclaim, got removes %v", fake.removes)
	}
	if fake.removes[0] != sha256Hex("stale-rules") {
		t.Fatalf("reclaim must remove holder by ID, got remove of %q", fake.removes[0])
	}
}

// TestCreateConflictVanishedHolderNeverRemovesByName: when the holder vanishes
// (inspect 404), the reclaim must go straight to the recreate without any
// remove call - a remove-by-name there could delete a foreign container that
// took the name in the meantime.
func TestCreateConflictVanishedHolderNeverRemovesByName(t *testing.T) {
	fake := &fakeDockerConflict{createAfter: 1, holder: nil}
	b := newConflictBackend(t, fake)
	id, err := b.createContainer(t.Context(), seedTask(b, "t1", "", "", ""), conflictTarget, conflictSpec("t1"))
	if err != nil {
		t.Fatalf("createContainer = %v, want recreate after vanished holder", err)
	}
	if id == "" {
		t.Fatal("createContainer returned empty ID")
	}
	if len(fake.removes) != 0 {
		t.Fatalf("vanished holder must not trigger any remove, got removes %v", fake.removes)
	}
}

// TestCreateConflictRefusesSpecWithoutLabels: when the spec's labels are
// missing or of an unexpected type, same-task ownership cannot be proven from
// the managed-by label alone — the reclaim must refuse instead of removing a
// holder that only looks runner-managed.
func TestCreateConflictRefusesSpecWithoutLabels(t *testing.T) {
	// Each subtest gets a fresh fake so the 409-on-first-create state is
	// not consumed by the previous subtest.
	newFake := func() *fakeDockerConflict {
		return &fakeDockerConflict{createAfter: 1, holder: &holderSpec{
			id:     sha256Hex("managed-holder"),
			image:  "safeguard-egress:latest",
			env:    []string{"SAFEGUARD_TASK_ID=t1", "SAFEGUARD_SCOPE_DOMAINS=example.com"},
			labels: labels{LabelTask: "t1", LabelComponent: ComponentProxy, LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner},
		}}
	}
	for name, mutate := range map[string]func(map[string]any){
		"missing labels":    func(spec map[string]any) { delete(spec, "Labels") },
		"wrong label type":  func(spec map[string]any) { spec["Labels"] = []string{"not", "a", "map"} },
		"nil labels":        func(spec map[string]any) { spec["Labels"] = nil },
		"typed nil":         func(spec map[string]any) { spec["Labels"] = map[string]string(nil) },
		"empty map":         func(spec map[string]any) { spec["Labels"] = map[string]string{} },
		"missing task":      func(spec map[string]any) { delete(spec["Labels"].(map[string]string), LabelTask) },
		"missing owner":     func(spec map[string]any) { delete(spec["Labels"].(map[string]string), LabelDeployment) },
		"missing component": func(spec map[string]any) { delete(spec["Labels"].(map[string]string), LabelComponent) },
		"missing manager":   func(spec map[string]any) { delete(spec["Labels"].(map[string]string), LabelManagedBy) },
	} {
		t.Run(name, func(t *testing.T) {
			spec := conflictSpec("t1")
			mutate(spec)
			fake := newFake()
			b := newConflictBackend(t, fake)
			_, err := b.createContainer(t.Context(), seedTask(b, "t1", "", "", ""), conflictTarget, spec)
			if err == nil {
				t.Fatal("createContainer reclaimed a holder without provable same-task ownership")
			}
			if len(fake.removes) != 0 {
				t.Fatalf("holder must never be removed on unprovable ownership, got removes %v", fake.removes)
			}
		})
	}
}

func TestCreateConflictRefusesForeignHolder(t *testing.T) {
	spec := conflictSpec("t1")
	fake := &fakeDockerConflict{createAfter: 1, holder: &holderSpec{
		id:     sha256Hex("foreign"),
		image:  "safeguard-egress:latest",
		env:    []string{"SAFEGUARD_TASK_ID=t1", "SAFEGUARD_SCOPE_DOMAINS=example.com"},
		labels: labels{}, // no runner trust labels
	}}
	b := newConflictBackend(t, fake)
	_, err := b.createContainer(t.Context(), seedTask(b, "t1", "", "", ""), conflictTarget, spec)
	if err == nil {
		t.Fatal("createContainer adopted a foreign container")
	}
	if len(fake.removes) != 0 {
		t.Fatalf("foreign holder must never be removed, got removes %v", fake.removes)
	}
}

func TestCreateConflictRefusesOtherTasksHolder(t *testing.T) {
	spec := conflictSpec("t1")
	fake := &fakeDockerConflict{createAfter: 1, holder: &holderSpec{
		id:     sha256Hex("other-task-proxy"),
		image:  "safeguard-egress:latest",
		env:    []string{"SAFEGUARD_TASK_ID=t2", "SAFEGUARD_SCOPE_DOMAINS=example.com"},
		labels: labels{LabelTask: "t2", LabelComponent: ComponentProxy, LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner},
	}}
	b := newConflictBackend(t, fake)
	_, err := b.createContainer(t.Context(), seedTask(b, "t1", "", "", ""), conflictTarget, spec)
	if err == nil {
		t.Fatal("createContainer adopted another task's container")
	}
	if len(fake.removes) != 0 {
		t.Fatalf("another task's holder must never be removed, got removes %v", fake.removes)
	}
}

func TestCreateConflictRequiresCompleteContainerIdentity(t *testing.T) {
	valid := sha256Hex("existing")
	for _, tc := range []struct{ name, id, inspectName string }{
		{"missing", "", ""}, {"name", "safeguard-egress-t1", ""},
		{"prefix", valid[:12], ""}, {"too long", valid + "a", ""},
		{"uppercase", strings.ToUpper(valid), ""}, {"non hexadecimal", valid[:63] + "z", ""},
		{"whitespace", " " + valid, ""}, {"wrong holder", valid, "/unrelated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := conflictSpec("t1")
			fake := &fakeDockerConflict{createAfter: 1, holder: &holderSpec{
				id: tc.id, inspectName: tc.inspectName, labels: labels(spec["Labels"].(map[string]string)),
			}}
			b := newConflictBackend(t, fake)
			if _, err := b.createContainer(t.Context(), seedTask(b, "t1", "", "", ""), conflictTarget, spec); err == nil || fake.creates != 1 || len(fake.removes) != 0 {
				t.Fatalf("unverified conflict retried or deleted: creates=%d removals=%v err=%v", fake.creates, fake.removes, err)
			}
			receipt, _ := json.Marshal(map[string]string{"Id": tc.id})
			if id, err := createdDockerID(strings.NewReader(string(receipt))); (err == nil) != (tc.id == valid) || (err == nil && id != valid) {
				t.Fatalf("create receipt returned id=%q err=%v", id, err)
			}
		})
	}
}
