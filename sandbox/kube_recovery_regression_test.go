package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The second backend shares only the fake API and the synthetic volume.
// It has no reference to the previous backend's task or ownership maps.
func restartFixture(t *testing.T, f *fakeKubeAPI, api *httptest.Server, before *KubernetesBackend) *KubernetesBackend {
	t.Helper()
	b := newTestKubeBackend(t, f, api, func(c *KubeConfig) {
		c.WorkspaceRoot, c.AuditRoot = before.cfg.WorkspaceRoot, before.cfg.AuditRoot
	})
	b.enableLeases()
	return b
}

func TestKubeJournalRestartKeepsOriginalIdentities(t *testing.T) {
	for _, kind := range []string{"pods", "services", "networkpolicies"} {
		for _, fault := range []string{"replaced", "hidden orphan"} {
			t.Run(kind+"/"+fault, func(t *testing.T) {
				f, api := newFakeKubeAPI(t)
				b := newTestKubeBackend(t, f, api)
				b.enableLeases()
				if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err != nil {
					t.Fatal(err)
				}
				task := b.getTask("7")
				name := map[string]string{
					"pods":            task.workerPod,
					"services":        "safeguard-p-" + task.hash,
					"networkpolicies": "safeguard-w-" + task.hash,
				}[kind]
				f.mu.Lock()
				meta := dig(f.objs[kind][name], "metadata").(map[string]any)
				original := meta["uid"]
				if fault == "hidden orphan" {
					// No selector can discover the last object on this volume.
					for k, objects := range f.objs {
						for n := range objects {
							if k != kind || n != name {
								delete(objects, n)
							}
						}
					}
					delete(meta["labels"].(map[string]any), LabelManagedBy)
				} else {
					meta["uid"] = "replacement"
				}
				f.mu.Unlock()

				for range 2 {
					fresh := restartFixture(t, f, api, b)
					if _, err := fresh.Recover(t.Context()); err == nil {
						t.Fatal("restart lost the original UID")
					}
					if err := fresh.Delete(t.Context(), "7"); err == nil || f.obj(kind, name) == nil {
						t.Fatal("retry removed an unverified object")
					}
					if _, err := fresh.Exec(t.Context(), "7", execReq("unverified")); err == nil {
						t.Fatal("unresolved cleanup admitted a new worker")
					}
				}
				f.mu.Lock()
				meta["uid"] = original
				meta["labels"].(map[string]any)[LabelManagedBy] = ManagedByRunner
				f.mu.Unlock()
				fresh := restartFixture(t, f, api, b)
				if _, err := fresh.Recover(t.Context()); err != nil {
					t.Fatal("retry after restoring evidence", err)
				}
				if saved, err := fresh.readJournal("7"); err != nil || saved != nil ||
					f.count("pods")+f.count("services")+f.count("networkpolicies") != 0 {
					t.Fatal("confirmed recovery left a record or resources", err)
				}
			})
		}
	}
}

func TestKubeJournalLostPOSTAcrossRestart(t *testing.T) {
	for _, kind := range []string{"pods", "services", "networkpolicies"} {
		t.Run(kind, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, api)
			b.enableLeases()
			transport := b.http.Transport
			var name string
			b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
				if name != "" || r.Method != "POST" || r.URL.Path != b.nsPath(kind) {
					return transport.RoundTrip(r)
				}
				// A kill immediately after sending the POST would leave only
				// this pre-existing record for another runner to read.
				records, err := b.readJournal("7")
				if err != nil || !records.pending() {
					t.Errorf("POST issued before its intent became durable: %v", err)
				}
				resp, err := transport.RoundTrip(r)
				if err != nil {
					return nil, err
				}
				defer resp.Body.Close()
				var obj kubeMetadataOnly
				if err := json.NewDecoder(resp.Body).Decode(&obj); err != nil {
					return nil, err
				}
				name = obj.Metadata.Name
				return nil, errors.New("simulated interrupted POST")
			})
			if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err == nil || name == "" || f.lastExec() != nil {
				t.Fatal("missing creation response admitted a command")
			}
			fresh := restartFixture(t, f, api, b)
			if _, err := fresh.Recover(t.Context()); err == nil || f.obj(kind, name) == nil {
				t.Fatal("restart used a label match to resolve a missing receipt")
			}
			// Independent removal is the only source of a definite 404 here.
			f.mu.Lock()
			delete(f.objs[kind], name)
			f.mu.Unlock()
			if _, err := fresh.Recover(t.Context()); err != nil || fresh.WorkerCount() != 0 {
				t.Fatal("confirmed absence did not allow cleanup", err)
			}
		})
	}
}

func TestKubeJournalReuseAndRotation(t *testing.T) {
	_, b, old := runningKubeTask(t)
	records, err := b.readJournal("7")
	if err != nil || len(records) != 5 || records["pods/"+old.workerPod].UID != old.workerUID {
		t.Fatal("missing initial identities", err)
	}
	file := filepath.Join(b.cfg.AuditRoot, ".runner-kube", "7")
	st, err := os.Lstat(file)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("journal is not private", err)
	}
	if _, err := b.Exec(t.Context(), "7", execReq("reuse")); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Lstat(file); err != nil || !os.SameFile(st, after) || !st.ModTime().Equal(after.ModTime()) {
		t.Fatal("ordinary reuse rewrote a stable record", err)
	}
	if _, err := b.Exec(t.Context(), "7", changedKubeScope()); err != nil {
		t.Fatal(err)
	}
	current := b.getTask("7")
	records, err = b.readJournal("7")
	if err != nil || len(records) != 5 || current.workerUID == old.workerUID ||
		records["pods/"+current.workerPod].UID != current.workerUID || records["pods/"+current.proxyPod].UID != current.proxyUID {
		t.Fatal("stale generation in persisted record", err)
	}
}

func TestKubeJournalRejectsUntrustedStorage(t *testing.T) {
	for _, fault := range []string{"unwritable", "linked directory", "linked file", "corrupt", "wrong namespace"} {
		t.Run(fault, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, api)
			b.enableLeases()
			dir := filepath.Join(b.cfg.AuditRoot, ".runner-kube")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			filename := filepath.Join(dir, "7")
			var err error
			switch fault {
			case "unwritable":
				err = os.Chmod(dir, 0500)
				t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
			case "linked directory":
				if err = os.Remove(dir); err == nil {
					err = os.Symlink(t.TempDir(), dir)
				}
			case "linked file":
				err = os.Symlink(filepath.Join(t.TempDir(), "missing"), filename)
			case "corrupt":
				err = os.WriteFile(filename, []byte("{"), 0600)
			case "wrong namespace":
				other := kubeJournal{Task: "7", Namespace: "foreign", Objects: kubeReceipts{
					"services/safeguard-p-" + kubeTaskHash("7"): {UID: "uid-1"},
				}}
				raw, _ := json.Marshal(other)
				err = os.WriteFile(filename, raw, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err == nil {
				t.Fatal("started work with an untrusted journal")
			}
			if _, err := b.Recover(t.Context()); err == nil || len(f.opsSnapshot()) != 0 {
				t.Fatal("untrusted journal authorized a mutation", err)
			}
		})
	}
}

func TestKubeRecoveryRejectsForeignMetadata(t *testing.T) {
	for _, fault := range []string{"owner", "namespace"} {
		t.Run(fault, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			legacy := newTestKubeBackend(t, f, api)
			if _, err := legacy.Exec(t.Context(), "7", execReq("fixture")); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			policy := f.objs["networkpolicies"]["safeguard-w-"+kubeTaskHash("7")]
			meta := policy["metadata"].(map[string]any)
			if fault == "owner" {
				meta["ownerReferences"] = []any{map[string]any{"uid": "other-controller"}}
			} else {
				meta["namespace"] = "other"
			}
			f.mu.Unlock()
			mark := len(f.opsSnapshot())
			fresh := restartFixture(t, f, api, legacy)
			if _, err := fresh.Recover(t.Context()); err == nil || len(f.opsSnapshot()) != mark {
				t.Fatal("migration mutated resources before confirming the last owner", err)
			}
		})
	}
}

func TestKubeResponseBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		size int64
		list bool
	}{
		{"large declared object", "{}", kubeMaxObjectBytes + 1, false},
		{"large declared list, small body", `{"items":[]}`, kubeMaxListBytes + 1, true},
		{"unknown size, trailing padding", "{}" + strings.Repeat(" ", kubeMaxObjectBytes), -1, false},
		{"duplicate items", `{"items":[{}],"items":[]}`, -1, true},
		{"duplicate metadata", `{"metadata":{"continue":"next"},"items":[],"metadata":{}}`, -1, true},
		{"too many items", `{"items":[` + strings.Repeat("{},", kubeMaxListItems) + `{}]}`, -1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{ContentLength: tc.size, Body: io.NopCloser(strings.NewReader(tc.raw))}
			var out any = &kubeMetadataOnly{}
			if tc.list {
				out = &kubeInventory[kubeMetadataOnly]{}
			}
			if err := readKubeResponse(resp, out); err == nil {
				t.Fatal("invalid Kubernetes response accepted")
			}
		})
	}
}

func TestKubeWorkerChecksAdmittedMount(t *testing.T) {
	for _, fault := range []string{"sibling", "other task", "wrong target", "other claim", "alias", "overlay", "expression"} {
		t.Run(fault, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, api, func(c *KubeConfig) { c.RestrictRunAccess = true })
			kt := &kubeTask{taskID: "7", hash: kubeTaskHash("7"), run: runChecks{leaf: "i1"}}
			name := kubePodName("safeguard-w-", kt.hash, "")
			var pod kubePod
			if err := b.create(t.Context(), "pods", b.workerPodObj(name, kt), &pod); err != nil || !b.workerMountMatches(kt, &pod) {
				t.Fatal("valid worker assignment rejected", err)
			}
			f.mu.Lock()
			spec := f.objs["pods"][name]["spec"].(map[string]any)
			ctr := dig(spec, "containers", 0).(map[string]any)
			mounts := ctr["volumeMounts"].([]any)
			data := mounts[0].(map[string]any)
			switch fault {
			case "sibling":
				data["subPath"] = "tasks/7/main"
			case "other task":
				data["subPath"] = "tasks/8/i1"
			case "wrong target":
				data["mountPath"] = "/workspace"
			case "other claim":
				dig(spec, "volumes", 0, "persistentVolumeClaim").(map[string]any)["claimName"] = "other"
			case "alias":
				ctr["volumeMounts"] = append(mounts, map[string]any{"name": "data", "mountPath": "/extra", "subPath": "tasks/7"})
			case "overlay":
				ctr["volumeMounts"] = append(mounts, map[string]any{"name": "tmp", "mountPath": "/workspace/i1"})
			case "expression":
				data["subPathExpr"] = "tasks/7/main"
			}
			f.mu.Unlock()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if err := b.waitAssignedPod(ctx, name, pod.Metadata.UID, kt); err == nil {
				t.Fatal("unverified worker reached readiness")
			}
			if alive, err := b.podAlive(ctx, name, pod.Metadata.UID, kt); err == nil || alive {
				t.Fatal("reused worker with a changed workspace")
			}
		})
	}
}

func TestKubeJournalMigrationIsOneTime(t *testing.T) {
	f, api := newFakeKubeAPI(t)
	legacy := newTestKubeBackend(t, f, api)
	if _, err := legacy.Exec(t.Context(), "7", execReq("legacy")); err != nil {
		t.Fatal(err)
	}
	first := restartFixture(t, f, api, legacy)
	if _, err := first.Recover(t.Context()); err != nil || f.count("pods") != 0 {
		t.Fatal("verified legacy inventory was not retired", err)
	}
	if state, err := first.readMigration(); err != nil || state == nil || len(state.Pending) != 0 {
		t.Fatal("migration was not finalized", err)
	}
	// Later appearances with the same labels and task id are not a
	// reason to repeat migration, even if there are no current records.
	other := newTestKubeBackend(t, f, api)
	if _, err := other.Exec(t.Context(), "7", execReq("later")); err != nil {
		t.Fatal(err)
	}
	fresh := restartFixture(t, f, api, legacy)
	mark := len(f.opsSnapshot())
	if _, err := fresh.Recover(t.Context()); err == nil {
		t.Fatal("repeated migration after successful recovery")
	}
	if err := fresh.Delete(t.Context(), "7"); err == nil || len(f.opsSnapshot()) != mark {
		t.Fatal("unknown object removed after migration", err)
	}
}

func TestKubeJournalInterruptedMigration(t *testing.T) {
	f, api := newFakeKubeAPI(t)
	legacy := newTestKubeBackend(t, f, api)
	for _, id := range []string{"7", "8"} {
		if _, err := legacy.Exec(t.Context(), id, execReq("fixture")); err != nil {
			t.Fatal(err)
		}
	}
	first := restartFixture(t, f, api, legacy)
	items, err := first.cleanupInventory(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after publishing only the first of two task records.
	raw, err := json.Marshal(kubeMigration{Namespace: first.cfg.Namespace, Pending: items})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.publishRecord(kubeInitialized, raw); err != nil {
		t.Fatal(err)
	}
	if err := first.saveJournal("7", items["7"]); err != nil {
		t.Fatal(err)
	}
	name := legacy.getTask("8").workerPod
	f.mu.Lock()
	meta := dig(f.objs["pods"][name], "metadata").(map[string]any)
	original := meta["uid"]
	meta["uid"] = "replacement"
	f.mu.Unlock()
	fresh := restartFixture(t, f, api, legacy)
	if _, err := fresh.Recover(t.Context()); err == nil || dig(f.obj("pods", name), "metadata", "uid") != "replacement" {
		t.Fatal("resumed migration adopted a new UID")
	}
	if rec, err := fresh.readJournal("8"); err != nil || rec["pods/"+name].UID != original {
		t.Fatal("original pending UID lost", err)
	}
	f.mu.Lock()
	meta["uid"] = original
	f.mu.Unlock()
	retry := restartFixture(t, f, api, legacy)
	if _, err := retry.Recover(t.Context()); err != nil || f.count("pods")+f.count("services")+f.count("networkpolicies") != 0 {
		t.Fatal("resumed migration could not finish with original UIDs", err)
	}
}

func TestKubeJournalUnableToCommitCreation(t *testing.T) {
	f, api := newFakeKubeAPI(t)
	b := newTestKubeBackend(t, f, api)
	b.enableLeases()
	dir := filepath.Join(b.cfg.AuditRoot, ".runner-kube")
	transport := b.http.Transport
	var name string
	b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
		resp, err := transport.RoundTrip(r)
		if err != nil || name != "" || r.Method != "POST" || r.URL.Path != b.nsPath("pods") {
			return resp, err
		}
		// The pod exists. Prevent both publishing its UID and finishing
		// cleanup in this process, then consult only the volume on restart.
		f.mu.Lock()
		for n := range f.objs["pods"] {
			name = n
			f.failDelete[n] = true
		}
		f.mu.Unlock()
		if err := os.Chmod(dir, 0500); err != nil {
			t.Error(err)
		}
		return resp, nil
	})
	_, err := b.Exec(t.Context(), "7", execReq("fixture"))
	if restoreErr := os.Chmod(dir, 0700); restoreErr != nil {
		t.Fatal(restoreErr)
	}
	if err == nil || name == "" || f.lastExec() != nil || f.count("pods") != 1 {
		t.Fatal("continued setup without a durable creation receipt")
	}
	f.mu.Lock()
	delete(f.failDelete, name)
	f.mu.Unlock()
	fresh := restartFixture(t, f, api, b)
	if records, err := fresh.readJournal("7"); err != nil || !records.pending() {
		t.Fatal("write failure lost the creation intent", err)
	}
	if _, err := fresh.Recover(t.Context()); err == nil || f.obj("pods", name) == nil || f.count("networkpolicies") != 2 {
		t.Fatal("unknown pod or its policies removed on restart")
	}
}

func TestKubeJournalRejectsPodReplacementDuringProbes(t *testing.T) {
	for _, prefix := range []string{"safeguard-p-", "safeguard-w-"} {
		t.Run(prefix, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, api)
			b.enableLeases()
			var replaced string
			f.mu.Lock()
			f.denyFn = func(pod string, _ []string) (string, string, int) {
				if strings.HasPrefix(pod, "safeguard-p-") {
					f.mu.Lock()
					for name, obj := range f.objs["pods"] {
						if strings.HasPrefix(name, prefix) {
							dig(obj, "metadata").(map[string]any)["uid"] = "replacement"
							replaced = name
						}
					}
					f.mu.Unlock()
				}
				return kubeProbeBlocked, "", 0
			}
			f.mu.Unlock()
			_, err := b.Exec(t.Context(), "7", execReq("must-not-run"))
			f.mu.Lock()
			name := replaced
			for _, args := range f.execs {
				for _, arg := range args {
					if arg == "must-not-run" {
						t.Error("command reached an unverified pod")
					}
				}
			}
			f.mu.Unlock()
			if err == nil || name == "" || dig(f.obj("pods", name), "metadata", "uid") != "replacement" || f.count("networkpolicies") != 2 {
				t.Fatal("unverified generation accepted or deleted")
			}
		})
	}
}

func TestKubeJournalRefusesAliasedWorkspace(t *testing.T) {
	f, api := newFakeKubeAPI(t)
	b := newTestKubeBackend(t, f, api)
	b.enableLeases()
	target := filepath.Join(b.cfg.WorkspaceRoot, "7", "audit")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(target), alias); err != nil {
		t.Fatal(err)
	}
	b.cfg.AuditRoot = filepath.Join(alias, "audit")
	if _, err := b.Recover(t.Context()); err == nil {
		t.Fatal("workspace accepted as a journal parent")
	}
	if _, err := os.Lstat(filepath.Join(target, ".runner-kube")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recovery wrote journal state into a workspace", err)
	}
}
