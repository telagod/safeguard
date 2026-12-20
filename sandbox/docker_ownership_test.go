package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestDockerDeploymentIdentityStableAndBoundToVolume(t *testing.T) {
	root := t.TempDir()
	var ids [8]string
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := DockerDeploymentID(root, "")
			if err != nil {
				t.Errorf("identity: %v", err)
			}
			ids[i] = id
		}(i)
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatal("identity changed")
		}
	}
	other, err := DockerDeploymentID(t.TempDir(), "")
	if err != nil || ids[0] == other {
		t.Fatal("identity collision")
	}
	if _, err := DockerDeploymentID(root, "another"); err == nil {
		t.Fatal("configuration took ownership of existing data")
	}
	if _, err := DockerDeploymentID(root, "bad/owner"); err == nil {
		t.Fatal("accepted unsafe owner name")
	}
	if err := os.WriteFile(filepath.Join(root, deploymentFile), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := DockerDeploymentID(root, ""); err == nil {
		t.Fatal("silently replaced damaged owner")
	}
}

func TestDockerTwoDeploymentsCannotRecoverOrDeleteEachOther(t *testing.T) {
	own := func(id, owner, component string) dockerInventoryItem {
		return dockerInventoryItem{ID: sha256Hex(id), Labels: map[string]string{LabelManagedBy: ManagedByRunner, LabelTask: "7", LabelComponent: component, LabelDeployment: owner}}
	}
	inv := []dockerInventoryItem{own("myworker", "fixture", ComponentWorker), own("myproxy", "fixture", ComponentProxy),
		own("otherworker", "other", ComponentWorker), own("otherproxy", "other", ComponentProxy), own("legacy", "", ComponentWorker)}
	var calls []string
	var mu sync.Mutex
	networkOwner := "other"
	b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/containers/json":
			_ = json.NewEncoder(w).Encode(inv)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/networks/"):
			_ = json.NewEncoder(w).Encode(dockerNetworkReceipt{dockerInventoryItem: own("immutable", networkOwner, ""), Name: strings.TrimPrefix(r.URL.Path, "/networks/"), Driver: "bridge", Internal: true})
		case r.Method == "DELETE":
			calls = append(calls, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	ctx := context.Background()
	other := NewDockerBackend(DockerConfig{DeploymentID: "other"})
	for _, prefix := range []string{"safeguard-egress-", "safeguard-worker-", DefaultTaskNetPrefix} {
		if b.resourceName(prefix, "7") == other.resourceName(prefix, "7") {
			t.Fatal("same resource name across deployments")
		}
	}
	if n, err := b.Recover(ctx); err != nil || n != 1 || b.tasks["7"].workerID != sha256Hex("myworker") {
		t.Fatalf("recovery %d %v", n, err)
	}
	if err := b.Delete(ctx, "7"); err == nil {
		t.Fatal("accepted network with foreign ownership")
	}
	mu.Lock()
	networkOwner = "fixture"
	mu.Unlock()
	if err := b.Delete(ctx, "7"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) < 3 {
		t.Fatalf("missing removals %v", calls)
	}
	for _, p := range calls {
		switch p {
		case "/containers/" + sha256Hex("myproxy"), "/containers/" + sha256Hex("myworker"), "/networks/" + sha256Hex("immutable"):
		default:
			t.Fatalf("removed an unverified name or owner: %q", p)
		}
	}
}

func TestRunnerStopRequiresInventoryForAbsentTask(t *testing.T) {
	for _, tc := range []struct {
		payload string
		ok      bool
	}{
		{"[]", true}, {"null", false}, {"{}", false},
		{`[{"Id":"` + sha256Hex("worker") + `","Labels":{"safeguard.managed_by":"safeguard-runner","safeguard.task":"7","safeguard.deployment":"fixture"}}]`, false},
	} {
		t.Run(fmt.Sprint(tc.payload), func(t *testing.T) {
			b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/containers/json" {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
				_, _ = w.Write([]byte(tc.payload))
			}))
			for _, stop := range []func(context.Context, string) error{b.Kill, b.Delete} {
				if err := stop(context.Background(), "7"); (err == nil) != tc.ok {
					t.Fatalf("unverified inventory success=%v err=%v", tc.ok, err)
				}
			}
		})
	}
}

func TestDockerPauseFencesInflightAndDelayedSetup(t *testing.T) {
	f := &fakeDocker{}
	b := newFakeDockerBackend(t, f)
	tc := seedTask(b, "7", "active-id", "proxy-id", "net")
	_, epoch, err := b.pinTask("7")
	if err != nil {
		t.Fatal(err)
	}
	tc.activeExecs.Store(1)
	if err := b.Kill(t.Context(), "7"); err != nil {
		t.Fatal(err)
	}
	if !f.seen("DELETE /containers/active-id") || tc.workerID != "" {
		t.Fatal("in-flight exec retained the ability to start")
	}
	if _, err := b.ensureTaskState(t.Context(), tc, nil, nil, &epoch); err == nil {
		t.Fatal("old request recreated a worker after stop")
	}
}
func TestDockerRecoveryDiscardsSharedProcessesOnlyForOwner(t *testing.T) {
	inventory := []dockerInventoryItem{}
	for _, owner := range []string{"fixture", "foreign"} {
		for _, component := range []string{ComponentProxy, ComponentWorker, componentMCP} {
			inventory = append(inventory, dockerInventoryItem{ID: sha256Hex(owner + "-" + component), Labels: map[string]string{
				LabelManagedBy: ManagedByRunner, LabelDeployment: owner, LabelTask: "8", LabelComponent: component, labelMCPName: "test",
			}})
		}
	}
	var mu sync.Mutex
	var deleted []string
	b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/containers/json" {
			_ = json.NewEncoder(w).Encode(inventory)
			return
		}
		if r.Method == "DELETE" && (r.URL.Path == "/containers/"+sha256Hex("fixture-"+componentMCP) ||
			r.URL.Path == "/containers/"+sha256Hex("fixture-"+ComponentProxy) || r.URL.Path == "/containers/"+sha256Hex("fixture-"+ComponentWorker)) {
			mu.Lock()
			deleted = append(deleted, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		t.Errorf("unverified access %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	b.cfg.RestrictRunAccess = true
	if _, err := b.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(deleted) != 3 || b.tasks["8"].workerID != "" || b.tasks["8"].proxyID != "" || len(b.tasks["8"].mcps) > 0 {
		t.Fatal("unconfined process survived restart")
	}
}

func dockerRecoveryFixture(t *testing.T, handler http.HandlerFunc) *DockerBackend {
	t.Helper()
	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture", WorkspaceRoot: t.TempDir(), AuditRoot: t.TempDir()})
	b.enableLeases()
	b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Result(), nil
	})
	return b
}

func TestLeasedDockerRecoveryEmptyDeployment(t *testing.T) {
	var containers, networks int
	b := dockerRecoveryFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /containers/json":
			containers++
		case "GET /networks":
			networks++
		default:
			t.Fatalf("unexpected mutation on empty deployment: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte("[]"))
	})
	if n, err := b.Recover(t.Context()); err != nil || n != 0 || len(b.tasks) != 0 || containers != 2 || networks != 2 {
		t.Fatalf("empty deployment recovered %d tasks, %d container and %d network lists, err=%v", n, containers, networks, err)
	}
}

func TestLeasedDockerRecoveryRejectsIncompleteInventories(t *testing.T) {
	worker := dockerInventoryItem{ID: sha256Hex("worker"), Labels: map[string]string{
		LabelManagedBy: ManagedByRunner, LabelDeployment: "fixture", LabelTask: "t1", LabelComponent: ComponentWorker,
	}}
	invalid := func(item dockerInventoryItem) string {
		raw, err := json.Marshal([]dockerInventoryItem{worker, item})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for name, body := range map[string]string{
		"missing": "", "null": "null", "truncated": "[", "trailing": "[]{}", "empty object": "[{}]",
		"duplicate id":   invalid(worker),
		"missing id":     invalid(dockerInventoryItem{Labels: worker.Labels}),
		"prefix":         invalid(dockerInventoryItem{ID: worker.ID[:12], Labels: worker.Labels}),
		"name as id":     invalid(dockerInventoryItem{ID: "safeguard-worker-fixture-t1", Labels: worker.Labels}),
		"missing labels": invalid(dockerInventoryItem{ID: sha256Hex("unlabelled")}),
	} {
		for _, endpoint := range []string{"/containers/json", "/networks"} {
			t.Run(endpoint+"/"+name, func(t *testing.T) {
				b := dockerRecoveryFixture(t, func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.Method == "GET" && r.URL.Path == endpoint:
						_, _ = w.Write([]byte(body))
					case r.Method == "GET" && r.URL.Path == "/containers/json":
						_ = json.NewEncoder(w).Encode([]dockerInventoryItem{worker})
					default:
						t.Fatalf("incomplete inventory triggered %s %s", r.Method, r.URL.Path)
					}
				})
				if _, err := b.Recover(t.Context()); err == nil {
					t.Fatal("incomplete inventory accepted")
				}
			})
		}
	}
}

func TestLeasedDockerRecoveryOrphanNetworks(t *testing.T) {
	const task = "orphan-7"
	network := func(owner, id string) dockerNetworkReceipt {
		return dockerNetworkReceipt{dockerInventoryItem: dockerInventoryItem{
			ID: sha256Hex(id), Labels: map[string]string{LabelManagedBy: ManagedByRunner, LabelDeployment: owner, LabelTask: task},
		}, Name: dockerResourceName(owner, DefaultTaskNetPrefix, task), Driver: "bridge", Internal: true}
	}
	foreign := network("other", "foreign")
	egress := network("fixture", "egress")
	egress.Name, egress.Internal = DefaultEgressNet, false
	delete(egress.Labels, LabelTask)
	original := network("fixture", "orphan")
	for _, tc := range []struct {
		name                                    string
		list, inspect                           func(*dockerNetworkReceipt)
		duplicate, vanished, lingers, lostProof bool
		wantDelete, wantOK                      bool
	}{
		{name: "only orphan removed", wantDelete: true, wantOK: true},
		{name: "already vanished", vanished: true, wantOK: true},
		{name: "vanished but still listed", vanished: true, lingers: true},
		{name: "lingering after delete", lingers: true, wantDelete: true},
		{name: "post-delete inventory unavailable", lostProof: true, wantDelete: true},
		{name: "duplicate task", duplicate: true},
		{name: "missing network id", list: func(n *dockerNetworkReceipt) { n.ID = "" }},
		{name: "short network id", list: func(n *dockerNetworkReceipt) { n.ID = n.ID[:12] }},
		{name: "missing task", list: func(n *dockerNetworkReceipt) { delete(n.Labels, LabelTask) }},
		{name: "missing deployment", list: func(n *dockerNetworkReceipt) { delete(n.Labels, LabelDeployment) }},
		{name: "foreign name", list: func(n *dockerNetworkReceipt) { n.Name = foreign.Name }},
		{name: "unexpected driver", list: func(n *dockerNetworkReceipt) { n.Driver = "overlay" }},
		{name: "non internal", list: func(n *dockerNetworkReceipt) { n.Internal = false }},
		{name: "substituted after inventory", inspect: func(n *dockerNetworkReceipt) { n.ID = sha256Hex("replacement") }},
		{name: "inspect missing id", inspect: func(n *dockerNetworkReceipt) { n.ID = "" }},
		{name: "inspect name as id", inspect: func(n *dockerNetworkReceipt) { n.ID = n.Name }},
		{name: "inspect wrong name", inspect: func(n *dockerNetworkReceipt) { n.Name = foreign.Name }},
		{name: "inspect changed deployment", inspect: func(n *dockerNetworkReceipt) { n.Labels[LabelDeployment] = "other" }},
		{name: "inspect changed task", inspect: func(n *dockerNetworkReceipt) { n.Labels[LabelTask] = "t2" }},
		{name: "inspect changed driver", inspect: func(n *dockerNetworkReceipt) { n.Driver = "overlay" }},
		{name: "inspect changed internal", inspect: func(n *dockerNetworkReceipt) { n.Internal = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lists, inspections, deletes := 0, 0, 0
			b := dockerRecoveryFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /containers/json":
					_, _ = w.Write([]byte("[]"))
				case "GET /networks":
					lists++
					filters := r.URL.Query().Get("filters")
					if !strings.Contains(filters, LabelDeployment+"=fixture") || !strings.Contains(filters, LabelManagedBy+"="+ManagedByRunner) {
						t.Fatalf("network query lacks ownership labels: %s", filters)
					}
					if lists > 1 && tc.lostProof {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					inventory := []dockerNetworkReceipt{egress, foreign}
					if lists == 1 || tc.lingers {
						n := network("fixture", "orphan")
						if tc.list != nil {
							tc.list(&n)
						}
						inventory = append(inventory, n)
					}
					if tc.duplicate {
						inventory = append(inventory, network("fixture", "duplicate"))
					}
					_ = json.NewEncoder(w).Encode(inventory)
				case "GET /networks/" + original.Name:
					inspections++
					if tc.vanished {
						http.NotFound(w, r)
						return
					}
					n := network("fixture", "orphan")
					if tc.inspect != nil {
						tc.inspect(&n)
					}
					_ = json.NewEncoder(w).Encode(n)
				case "DELETE /networks/" + original.ID:
					if inspections != 1 {
						t.Fatal("delete without fresh inspection")
					}
					deletes++
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Fatalf("unverified access %s %s", r.Method, r.URL.Path)
				}
			})
			if count, err := b.Recover(t.Context()); count != 0 || (err == nil) != tc.wantOK || (deletes == 1) != tc.wantDelete || deletes > 1 {
				t.Fatalf("recovered=%d deletes=%d err=%v", count, deletes, err)
			}
			if tc.wantOK && (lists != 2 || inspections != 1) {
				t.Fatalf("recovery lacks post-delete proof: lists=%d inspections=%d", lists, inspections)
			}
		})
	}
}
