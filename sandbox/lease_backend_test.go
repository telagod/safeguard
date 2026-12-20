package sandbox

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLeasedDockerRecoveryRequiresPostDeleteProof(t *testing.T) {
	for _, lingers := range []bool{false, true} {
		ours := func(owner, component string) dockerInventoryItem {
			return dockerInventoryItem{ID: sha256Hex(owner + "-" + component), Labels: map[string]string{
				LabelManagedBy: ManagedByRunner, LabelDeployment: owner, LabelTask: "7", LabelComponent: component, labelMCPName: "fixture",
			}}
		}
		network := dockerNetworkReceipt{dockerInventoryItem: ours("own", "network"), Name: "safeguard-task-own-7", Driver: "bridge", Internal: true}
		var deleted int
		networkPresent := true
		b := &DockerBackend{cfg: DockerConfig{DeploymentID: "own", TaskNetPrefix: DefaultTaskNetPrefix, HostWorkspaceRoot: t.TempDir(), HostAuditRoot: t.TempDir()},
			tasks: make(map[string]*taskContainers), http: &http.Client{}}
		b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			switch {
			case r.Method == "GET" && r.URL.Path == "/containers/json":
				inv := []dockerInventoryItem{ours("foreign", ComponentWorker)}
				if lingers || deleted == 0 {
					for _, component := range []string{ComponentWorker, ComponentProxy, componentMCP} {
						inv = append(inv, ours("own", component))
					}
				}
				_ = json.NewEncoder(w).Encode(inv)
			case r.Method == "DELETE" && (r.URL.Path == "/containers/"+sha256Hex("own-"+componentMCP) ||
				r.URL.Path == "/containers/"+sha256Hex("own-"+ComponentProxy) || r.URL.Path == "/containers/"+sha256Hex("own-"+ComponentWorker)):
				deleted++
				w.WriteHeader(204)
			case r.Method == "GET" && r.URL.Path == "/networks":
				networks := []dockerNetworkReceipt{}
				if networkPresent {
					networks = append(networks, network)
				}
				_ = json.NewEncoder(w).Encode(networks)
			case r.Method == "GET" && r.URL.Path == "/networks/safeguard-task-own-7":
				if networkPresent {
					_ = json.NewEncoder(w).Encode(network)
				} else {
					w.WriteHeader(404)
				}
			case r.Method == "DELETE" && r.URL.Path == "/networks/"+network.ID:
				networkPresent = false
				w.WriteHeader(204)
			default:
				t.Fatalf("unexpected access %s %s", r.Method, r.URL.Path)
			}
			return w.Result(), nil
		})
		if _, err := NewRunnerServer("fixture", "fixture", b); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Recover(t.Context()); (err != nil) != lingers || deleted != 3 || networkPresent != lingers {
			t.Fatalf("lingers=%t err=%v deleted=%d network=%t", lingers, err, deleted, networkPresent)
		}
		if !lingers {
			if err := b.confirmStopped(t.Context(), "7"); err != nil {
				t.Fatal(err)
			}
			networkPresent = true
			if err := b.confirmStopped(t.Context(), "7"); err == nil {
				t.Fatal("residual network reported removed")
			}
			if err := b.Delete(t.Context(), "7"); err != nil || networkPresent {
				t.Fatal("orphan network retry failed", err)
			}
		}
	}
}

func TestLeasedKubeRecoveryIncludesOrphanPolicies(t *testing.T) {
	f, srv := newFakeKubeAPI(t)
	b := newTestKubeBackend(t, f, srv)
	for _, id := range []string{"7", "8"} {
		if _, err := b.Exec(t.Context(), id, execReq("fixture")); err != nil {
			t.Fatal(err)
		}
	}
	worker := f.pod("safeguard-w-" + kubeTaskHash("7"))
	if dig(worker, "spec", "restartPolicy") != "Never" || dig(worker, "spec", "activeDeadlineSeconds") != float64(containerLifetime/time.Second) ||
		dig(worker, "spec", "containers", 0, "command", 1) != "--init-v2" {
		t.Fatal("unbounded worker pod")
	}
	old := b.getTask("8")
	f.mu.Lock()
	delete(f.objs["pods"], old.workerPod)
	delete(f.objs["pods"], old.proxyPod)
	f.mu.Unlock()
	next := newTestKubeBackend(t, f, srv)
	if _, err := NewRunnerServer("fixture", "fixture", next); err != nil {
		t.Fatal(err)
	}
	if _, err := next.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"pods", "services", "networkpolicies"} {
		if f.count(kind) != 0 {
			t.Fatalf("lingering %s", kind)
		}
	}
}

func TestLeasedKubeRecoveryRejectsInconsistentOwners(t *testing.T) {
	f, srv := newFakeKubeAPI(t)
	b := newTestKubeBackend(t, f, srv)
	if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	name := "safeguard-p-" + kubeTaskHash("7")
	f.objs["services"][name]["metadata"].(map[string]any)["annotations"] = map[string]any{AnnotationTaskID: "8"}
	f.mu.Unlock()
	next := newTestKubeBackend(t, f, srv)
	if _, err := NewRunnerServer("fixture", "fixture", next); err != nil {
		t.Fatal(err)
	}
	if _, err := next.Recover(t.Context()); err == nil || f.count("services") != 1 || f.count("pods") != 2 {
		t.Fatalf("unconfirmed resources removed: %v", err)
	}
}

func TestLeasedKubeRejectsPartialStopEvidence(t *testing.T) {
	for _, page := range []string{
		`{"items":[],"metadata":{"continue":"more"}}`,
		`{"items":[],"metadata":{"remainingItemCount":1}}`,
		`{"items":null}`,
	} {
		f, _ := newFakeKubeAPI(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Error("mutated resources after incomplete inventory")
			}
			_, _ = w.Write([]byte(page))
		}))
		b := newTestKubeBackend(t, f, srv)
		b.enableLeases()
		if _, err := b.Recover(t.Context()); err == nil {
			t.Error("recovered from incomplete inventory")
		}
		if err := b.Delete(t.Context(), "7"); err == nil {
			t.Error("deleted with incomplete inventory")
		}
		if err := b.confirmStopped(t.Context(), "7"); err == nil {
			t.Error("confirmed stop with incomplete inventory")
		}
		srv.Close()
	}
}

func TestLeasedKubeRetainsPoliciesAcrossPodIdentityLoss(t *testing.T) {
	for _, mutation := range []string{"uid", "owner", "annotation"} {
		t.Run(mutation, func(t *testing.T) {
			f, srv := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, srv)
			b.enableLeases()
			if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err != nil {
				t.Fatal(err)
			}
			task := b.getTask("7")
			f.mu.Lock()
			m := f.objs["pods"][task.workerPod]["metadata"].(map[string]any)
			switch mutation {
			case "uid":
				m["uid"] = "replacement"
			case "owner":
				delete(m["labels"].(map[string]any), LabelManagedBy)
			case "annotation":
				m["annotations"].(map[string]any)[AnnotationTaskID] = "8"
			}
			f.mu.Unlock()
			if err := b.waitPodReady(t.Context(), task.workerPod, task.workerUID); err == nil {
				t.Error("unexpected pod passed readiness")
			}
			if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err == nil {
				t.Error("identity change accepted")
			}
			if err := b.Delete(t.Context(), "7"); err == nil || f.obj("pods", task.workerPod) == nil ||
				b.getTask("7") == nil || f.count("networkpolicies") != 2 {
				t.Fatalf("untrusted worker or isolation lost: %v", err)
			}
			f.mu.Lock()
			m["uid"] = task.workerUID
			m["labels"].(map[string]any)[LabelManagedBy] = ManagedByRunner
			m["annotations"].(map[string]any)[AnnotationTaskID] = "7"
			f.mu.Unlock()
			if err := b.Delete(t.Context(), "7"); err != nil {
				t.Fatal("retry after identity confirmation", err)
			}
		})
	}
}

func TestLeasedKubeRejectsConflictingPolicyAndService(t *testing.T) {
	for _, kind := range []string{"networkpolicies", "services"} {
		t.Run(kind, func(t *testing.T) {
			f, srv := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, srv)
			if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err != nil {
				t.Fatal(err)
			}
			name := "safeguard-p-" + kubeTaskHash("7")
			f.mu.Lock()
			foreign := f.objs[kind][name]
			foreign["metadata"].(map[string]any)["annotations"] = map[string]any{AnnotationTaskID: "8"}
			rv := dig(foreign, "metadata", "resourceVersion")
			f.mu.Unlock()
			next := newTestKubeBackend(t, f, srv)
			next.enableLeases()
			if _, err := next.Exec(t.Context(), "7", execReq("fixture")); err == nil {
				t.Fatal("accepted another task's resource")
			}
			if current := f.obj(kind, name); current == nil || dig(current, "metadata", "resourceVersion") != rv {
				t.Fatal("modified or removed conflicting resource")
			}
		})
	}
}
