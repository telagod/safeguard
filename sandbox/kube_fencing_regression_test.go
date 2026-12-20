package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// All resources and exec streams belong to the in-memory API fixture.
func runningKubeTask(t *testing.T) (*fakeKubeAPI, *KubernetesBackend, *kubeTask) {
	t.Helper()
	f, api := newFakeKubeAPI(t)
	b := newTestKubeBackend(t, f, api)
	b.enableLeases()
	if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err != nil {
		t.Fatal(err)
	}
	return f, b, b.getTask("7")
}

func changedKubeScope() ExecRequest {
	req := execReq("next")
	req.ScopeDomains = []string{"fixture.invalid"}
	req.ScopeCIDRs = []string{"192.0.2.0/24"}
	return req
}

func TestKubeFencingWaitsForBothOldPodsBeforePolicyChange(t *testing.T) {
	f, b, old := runningKubeTask(t)
	mark := len(f.opsSnapshot())
	f.mu.Lock()
	f.podLinger = 1 // DELETE is acknowledged before a GET can prove absence.
	f.mu.Unlock()
	if _, err := b.Exec(t.Context(), "7", changedKubeScope()); err != nil {
		t.Fatal(err)
	}
	next := b.getTask("7")
	if next == nil || !next.verified || next.workerUID == "" || next.proxyUID == "" ||
		next.workerUID == old.workerUID || next.proxyUID == old.proxyUID ||
		next.workerPod == old.workerPod || next.proxyPod == old.proxyPod {
		t.Fatal("scope change reused a pod identity")
	}
	ops := f.opsSnapshot()[mark:]
	lastGone := -1
	for _, name := range []string{old.workerPod, old.proxyPod} {
		deleted, gone := slices.Index(ops, "delete pods/"+name), slices.Index(ops, "gone pods/"+name)
		if deleted < 0 || gone <= deleted || f.obj("pods", name) != nil {
			t.Fatalf("old pod %s did not finish terminating: %v", name, ops)
		}
		lastGone = max(lastGone, gone)
	}
	lastPolicy := -1
	for _, name := range []string{"safeguard-w-" + old.hash, "safeguard-p-" + old.hash} {
		updated := slices.Index(ops, "update networkpolicies/"+name)
		if updated <= lastGone {
			t.Fatalf("policy changed before both pods were absent: %v", ops)
		}
		lastPolicy = max(lastPolicy, updated)
	}
	for _, name := range []string{next.workerPod, next.proxyPod} {
		if slices.Index(ops, "create pods/"+name) <= lastPolicy {
			t.Fatalf("replacement started before both policies were applied: %v", ops)
		}
	}
}

func TestKubeFencingRefusesUnprovenRetirement(t *testing.T) {
	for _, problem := range []string{"delete failed", "missing UID", "changed UID", "missing label"} {
		t.Run(problem, func(t *testing.T) {
			f, b, old := runningKubeTask(t)
			mark := len(f.opsSnapshot())
			transport := b.http.Transport
			var changed bool
			b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
				// A mutation after the individual liveness GETs must be caught
				// by the selector inventory and the captured pod name.
				if !changed && r.Method == "GET" && r.URL.Path == b.nsPath("pods") {
					changed = true
					f.mu.Lock()
					meta := f.objs["pods"][old.workerPod]["metadata"].(map[string]any)
					switch problem {
					case "delete failed":
						f.failDelete[old.workerPod] = true
					case "missing UID":
						delete(meta, "uid")
					case "changed UID":
						meta["uid"] = "replacement"
					case "missing label":
						delete(meta["labels"].(map[string]any), LabelManagedBy)
					}
					f.mu.Unlock()
				}
				return transport.RoundTrip(r)
			})
			if _, err := b.Exec(t.Context(), "7", changedKubeScope()); err == nil || !changed {
				t.Fatal("unverified pod handoff")
			}
			if f.obj("pods", old.workerPod) == nil || f.count("networkpolicies") != 2 || b.getTask("7") == nil {
				t.Fatal("failed retirement discarded a pod, its isolation or its receipt")
			}
			for _, op := range f.opsSnapshot()[mark:] {
				if !strings.HasPrefix(op, "delete pods/") || op == "delete pods/"+old.workerPod {
					t.Fatalf("changed resources without proving retirement: %s", op)
				}
			}
			f.mu.Lock()
			meta := f.objs["pods"][old.workerPod]["metadata"].(map[string]any)
			meta["uid"] = old.workerUID
			meta["labels"].(map[string]any)[LabelManagedBy] = ManagedByRunner
			delete(f.failDelete, old.workerPod)
			f.mu.Unlock()
			if err := b.Delete(t.Context(), "7"); err != nil || f.count("pods")+f.count("networkpolicies")+f.count("services") != 0 {
				t.Fatal("retry after restoring identity", err)
			}
		})
	}
}

func TestKubeFencingRequiresCreationUIDBeforeAnyExec(t *testing.T) {
	for _, component := range []string{ComponentProxy, ComponentWorker} {
		t.Run(component, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, api)
			b.enableLeases()
			transport := b.http.Transport
			var dropped bool
			b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
				resp, err := transport.RoundTrip(r)
				if err != nil || r.Method != "POST" || r.URL.Path != b.nsPath("pods") {
					return resp, err
				}
				defer resp.Body.Close()
				var pod map[string]any
				if err := json.NewDecoder(resp.Body).Decode(&pod); err != nil {
					return nil, err
				}
				if dig(pod, "metadata", "labels", LabelComponent) == component {
					delete(pod["metadata"].(map[string]any), "uid")
					dropped = true
				}
				rec := httptest.NewRecorder()
				rec.WriteHeader(resp.StatusCode)
				writeJSON(rec, pod)
				return rec.Result(), nil
			})
			if _, err := b.Exec(t.Context(), "7", execReq("fixture")); err == nil || !dropped || f.lastExec() != nil {
				t.Fatal("missing create UID reached a command or a probe")
			}
			if f.count("pods")+f.count("networkpolicies")+f.count("services") != 0 || b.WorkerCount() != 0 {
				t.Fatal("lost creation receipt left untracked resources", f.opsSnapshot())
			}
		})
	}
}

func TestKubeFencingCapturedStopConflictKeepsUID(t *testing.T) {
	f, b, old := runningKubeTask(t)
	mark := len(f.opsSnapshot())
	f.mu.Lock()
	f.execFn = func(pod string, argv []string) (string, string, int) {
		if pod == old.workerPod && slices.Contains(argv, "--kill-uid") {
			// The API now has a different pod under the captured name.
			f.mu.Lock()
			f.objs["pods"][pod]["metadata"].(map[string]any)["uid"] = "replacement"
			f.mu.Unlock()
			return "", "", 1
		}
		return "", "", 0
	}
	f.mu.Unlock()
	if err := b.killWorker(t.Context(), "7", old.workerUID); err == nil {
		t.Fatal("UID precondition conflict reported as a successful stop")
	}
	kt := b.getTask("7")
	if kt == nil || kt.workerPod != old.workerPod || kt.workerUID != old.workerUID {
		t.Fatal("lost captured UID on an unconfirmed stop")
	}
	if _, err := b.Exec(t.Context(), "7", changedKubeScope()); err == nil ||
		dig(f.obj("pods", old.workerPod), "metadata", "uid") != "replacement" || len(f.opsSnapshot()) != mark {
		t.Fatal("replacement pod adopted or removed after stop conflict")
	}
}

func TestKubeFencingRejectsTrailingInventory(t *testing.T) {
	for _, trailing := range []string{`{"items":[{}]}`, `[`} {
		f, api := newFakeKubeAPI(t)
		b := newTestKubeBackend(t, f, api)
		b.enableLeases()
		b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" {
				t.Errorf("mutation on ambiguous snapshot: %s", r.Method)
			}
			w := httptest.NewRecorder()
			_, _ = w.Write([]byte(`{"items":[]}` + trailing))
			return w.Result(), nil
		})
		if _, err := b.Recover(t.Context()); err == nil {
			t.Error("recovery accepted trailing inventory")
		}
		if err := b.confirmStopped(t.Context(), "7"); err == nil {
			t.Error("stop accepted trailing inventory")
		}
	}
}

func TestKubeFencingServiceConflictOnReuseAndRebuild(t *testing.T) {
	for _, change := range []string{"UID", "owner", "selector", "address", "external IP", "missing port", "changed target", "duplicate port"} {
		t.Run(change, func(t *testing.T) {
			f, b, old := runningKubeTask(t)
			name := "safeguard-p-" + old.hash
			f.mu.Lock()
			svc := f.objs["services"][name]
			meta := svc["metadata"].(map[string]any)
			spec := svc["spec"].(map[string]any)
			ports := spec["ports"].([]any)
			switch change {
			case "UID":
				meta["uid"] = "replacement"
			case "owner":
				meta["annotations"].(map[string]any)[AnnotationTaskID] = "other"
			case "selector":
				spec["selector"] = map[string]any{LabelComponent: ComponentProxy}
			case "address":
				spec["clusterIP"] = "10.43.0.250"
			case "external IP":
				spec["externalIPs"] = []string{"192.0.2.1"}
			case "missing port":
				spec["ports"] = ports[:1]
			case "changed target":
				ports[0].(map[string]any)["targetPort"] = DefaultSocksPort
			case "duplicate port":
				spec["ports"] = append(ports, ports[0])
			}
			execs := len(f.execs)
			f.mu.Unlock()
			for _, req := range []ExecRequest{execReq("reuse"), changedKubeScope()} {
				if _, err := b.Exec(t.Context(), "7", req); err == nil {
					t.Fatal("exec accepted changed proxy service", change)
				}
			}
			f.mu.Lock()
			called := len(f.execs) != execs
			f.mu.Unlock()
			if called {
				t.Fatal("unverified service reached an exec or probe")
			}
			if change == "UID" {
				if err := b.Delete(t.Context(), "7"); err == nil || dig(f.obj("services", name), "metadata", "uid") != "replacement" {
					t.Fatal("service replacement lost on delete", err)
				}
			}
		})
	}
}

func TestKubeFencingRetainsUnconfirmedServiceReceipt(t *testing.T) {
	for _, problem := range []string{"label lost", "lookup failed"} {
		t.Run(problem, func(t *testing.T) {
			f, b, old := runningKubeTask(t)
			name := "safeguard-p-" + old.hash
			transport := b.http.Transport
			if problem == "label lost" {
				f.mu.Lock()
				delete(dig(f.objs["services"][name], "metadata", "labels").(map[string]any), LabelManagedBy)
				f.mu.Unlock()
			} else {
				b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method == "GET" && r.URL.Path == b.nsPath("services")+"/"+name {
						w := httptest.NewRecorder()
						w.WriteHeader(http.StatusServiceUnavailable)
						return w.Result(), nil
					}
					return transport.RoundTrip(r)
				})
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if err := b.Delete(ctx, "7"); err == nil {
				t.Fatal("stop succeeded without proving the captured Service absent")
			}
			if kt := b.getTask("7"); kt == nil || kt.serviceUID == "" || kt.serviceUID != old.serviceUID {
				t.Fatal("unconfirmed stop discarded the Service UID")
			}
			if problem == "label lost" {
				if dig(f.obj("services", name), "metadata", "uid") != old.serviceUID {
					t.Fatal("removed a Service whose ownership could not be established")
				}
				f.mu.Lock()
				dig(f.objs["services"][name], "metadata", "labels").(map[string]any)[LabelManagedBy] = ManagedByRunner
				f.mu.Unlock()
			}
			b.http.Transport = transport
			if err := b.Delete(t.Context(), "7"); err != nil || b.WorkerCount() != 0 ||
				f.count("services")+f.count("pods")+f.count("networkpolicies") != 0 {
				t.Fatal("could not retry after restoring Service evidence", err)
			}
		})
	}
}

func TestKubeFencingServiceUIDThroughFirstExec(t *testing.T) {
	for _, fault := range []string{
		"missing creation UID", "missing UID and replaced", "missing UID and owner",
		"lost creation response", "replaced after create", "replaced during probes",
	} {
		t.Run(fault, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, api)
			b.enableLeases()
			name := "safeguard-p-" + kubeTaskHash("7")
			var changed bool
			replace := func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				meta := dig(f.objs["services"][name], "metadata").(map[string]any)
				meta["uid"], meta["resourceVersion"] = "replacement", "next-version"
				changed = true
			}
			if fault == "replaced during probes" {
				// The last deny probe completes after both readiness checks.
				f.mu.Lock()
				f.denyFn = func(pod string, _ []string) (string, string, int) {
					if strings.HasPrefix(pod, "safeguard-p-") {
						replace()
					}
					return kubeProbeBlocked, "", 0
				}
				f.mu.Unlock()
			} else {
				transport := b.http.Transport
				b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
					resp, err := transport.RoundTrip(r)
					if err != nil || r.Method != "POST" || r.URL.Path != b.nsPath("services") {
						return resp, err
					}
					if fault == "replaced after create" {
						// The server has already written the original UID into the response.
						replace()
						return resp, nil
					}
					defer resp.Body.Close()
					f.mu.Lock()
					changed = true
					f.mu.Unlock()
					if fault == "lost creation response" {
						return nil, errors.New("simulated interrupted response")
					}
					var service map[string]any
					if err := json.NewDecoder(resp.Body).Decode(&service); err != nil {
						return nil, err
					}
					meta := service["metadata"].(map[string]any)
					delete(meta, "uid")
					switch fault {
					case "missing UID and replaced":
						replace()
					case "missing UID and owner":
						delete(meta, "annotations")
					}
					w := httptest.NewRecorder()
					w.WriteHeader(resp.StatusCode)
					writeJSON(w, service)
					return w.Result(), nil
				})
			}
			_, err := b.Exec(t.Context(), "7", execReq("service-command"))
			f.mu.Lock()
			injected := changed
			execs := slices.Clone(f.execs)
			f.mu.Unlock()
			if err == nil || !injected {
				t.Fatal("unverified Service handed to the first command", err)
			}
			for _, argv := range execs {
				if fault != "replaced during probes" || slices.Contains(argv, "service-command") {
					t.Fatal("unverified Service reached exec", argv)
				}
			}
			if fault == "missing creation UID" {
				if f.count("services")+f.count("networkpolicies")+b.WorkerCount() != 0 {
					t.Fatal("an unchanged, verified object version was not cleaned up")
				}
				return
			}
			uid := dig(f.obj("services", name), "metadata", "uid")
			if uid == nil || strings.Contains(fault, "replaced") && uid != "replacement" {
				t.Fatal("cleanup removed a Service without proving its identity")
			}
			if err := b.Delete(t.Context(), "7"); err == nil || dig(f.obj("services", name), "metadata", "uid") != uid ||
				f.count("networkpolicies") != 2 || b.getTask("7") == nil {
				t.Fatal("cleanup retry lost the original Service identity or policies", err)
			}
			if _, err := b.Exec(t.Context(), "7", execReq("retry")); err == nil {
				t.Fatal("retry adopted an unconfirmed Service")
			}
			// An independent removal gives the runner definite proof of
			// absence, even if it never received the original POST response.
			f.mu.Lock()
			delete(f.objs["services"], name)
			f.mu.Unlock()
			if err := b.Delete(t.Context(), "7"); err != nil || b.WorkerCount()+f.count("networkpolicies") != 0 {
				t.Fatal("a confirmed 404 did not release the cleanup receipt", err)
			}
		})
	}
}

func TestKubeFencingRecoveryPinsInitialUIDs(t *testing.T) {
	for _, kind := range []string{"pods", "services", "networkpolicies"} {
		for _, fault := range []string{"missing UID", "changed UID", "replacement lost label"} {
			t.Run(kind+"/"+fault, func(t *testing.T) {
				f, b, old := runningKubeTask(t)
				b.setTask("7", nil) // A restarted runner has no in-memory receipts.
				name := old.workerPod
				switch kind {
				case "services":
					name = "safeguard-p-" + old.hash
				case "networkpolicies":
					name = "safeguard-w-" + old.hash
				}
				original := dig(f.obj(kind, name), "metadata", "uid")
				mark := len(f.opsSnapshot())
				var changed bool
				if fault == "missing UID" {
					f.mu.Lock()
					delete(dig(f.objs[kind][name], "metadata").(map[string]any), "uid")
					f.mu.Unlock()
					changed = true
				} else {
					transport := b.http.Transport
					b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
						resp, err := transport.RoundTrip(r)
						if err == nil && !changed && r.Method == "GET" && r.URL.Path == b.nsPath(kind) {
							// The original UID is in the first inventory. Cleanup
							// must not switch to a new one in the next inventory.
							f.mu.Lock()
							meta := dig(f.objs[kind][name], "metadata").(map[string]any)
							meta["uid"] = "replacement"
							if fault == "replacement lost label" {
								delete(meta["labels"].(map[string]any), LabelManagedBy)
							}
							f.mu.Unlock()
							changed = true
						}
						return resp, err
					})
				}
				if _, err := b.Recover(t.Context()); err == nil || !changed {
					t.Fatal("recovery confirmed cleanup with an unverified object", err)
				}
				if obj := f.obj(kind, name); obj == nil || fault != "missing UID" && dig(obj, "metadata", "uid") != "replacement" {
					t.Fatal("recovery removed an unverified object", f.opsSnapshot())
				}
				if kind == "pods" && f.count("networkpolicies") != 2 {
					t.Fatal("recovery removed isolation for an unconfirmed pod")
				}
				if fault == "missing UID" {
					if len(f.opsSnapshot()) != mark {
						t.Fatal("recovery started deletion before validating the entire inventory")
					}
					return
				}
				if _, err := b.Recover(t.Context()); err == nil {
					t.Fatal("recovery retry adopted a replacement")
				}
				if err := b.Delete(t.Context(), "7"); err == nil || dig(f.obj(kind, name), "metadata", "uid") != "replacement" {
					t.Fatal("delete retry lost the original receipt", err)
				}
				if _, err := b.Exec(t.Context(), "7", execReq("unconfirmed")); err == nil {
					t.Fatal("reused a task with unresolved recovery")
				}
				f.mu.Lock()
				meta := dig(f.objs[kind][name], "metadata").(map[string]any)
				meta["uid"] = original
				meta["labels"].(map[string]any)[LabelManagedBy] = ManagedByRunner
				f.mu.Unlock()
				if _, err := b.Recover(t.Context()); err != nil || b.WorkerCount() != 0 ||
					f.count("pods")+f.count("services")+f.count("networkpolicies") != 0 {
					t.Fatal("valid receipts did not allow recovery to finish", err)
				}
			})
		}
	}
}

func TestKubeFencingRecoveryValidatesLastInventoryBeforeDeletion(t *testing.T) {
	for _, fault := range []string{"partial", "duplicate"} {
		t.Run(fault, func(t *testing.T) {
			f, b, _ := runningKubeTask(t)
			b.setTask("7", nil)
			transport := b.http.Transport
			var changed bool
			b.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" {
					t.Errorf("mutation before a complete snapshot: %s", r.Method)
				}
				resp, err := transport.RoundTrip(r)
				if err != nil || r.Method != "GET" || r.URL.Path != b.nsPath("networkpolicies") {
					return resp, err
				}
				defer resp.Body.Close()
				var list kubeInventory[kubeMetadataOnly]
				if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
					return nil, err
				}
				if fault == "partial" {
					list.Metadata.Continue = "next"
				} else {
					list.Items = append(list.Items, list.Items[0])
				}
				changed = true
				w := httptest.NewRecorder()
				writeJSON(w, list)
				return w.Result(), nil
			})
			mark := len(f.opsSnapshot())
			if _, err := b.Recover(t.Context()); err == nil || !changed || len(f.opsSnapshot()) != mark {
				t.Fatal("incomplete final inventory authorized cleanup", err)
			}
			b.http.Transport = transport
			if _, err := b.Recover(t.Context()); err != nil {
				t.Fatal("recovery after valid inventory", err)
			}
		})
	}
}

func TestKubeFencingRecreatesServiceAfterPartialCleanup(t *testing.T) {
	f, b, old := runningKubeTask(t)
	workerPolicy := "safeguard-w-" + old.hash
	service := "safeguard-p-" + old.hash
	// Fail worker startup, then fail final policy deletion. A retained
	// task record must not make its former ClusterIP authoritative.
	f.mu.Lock()
	f.podMode[workerPolicy] = "pull-error"
	f.failDelete[workerPolicy] = true
	f.mu.Unlock()
	if _, err := b.Exec(t.Context(), "7", changedKubeScope()); err == nil ||
		f.count("pods") != 0 || f.count("services") != 0 || f.count("networkpolicies") == 0 || b.getTask("7") == nil {
		t.Fatal("did not retain a partially cleaned task", f.opsSnapshot())
	}
	f.mu.Lock()
	delete(f.podMode, workerPolicy)
	delete(f.failDelete, workerPolicy)
	f.mu.Unlock()
	if _, err := b.Exec(t.Context(), "7", changedKubeScope()); err != nil {
		t.Fatal("failed to retry partial cleanup", err)
	}
	next := b.getTask("7")
	addr, _ := dig(f.obj("services", service), "spec", "clusterIP").(string)
	if next == nil || addr == "" || addr == old.proxyIP || next.proxyIP != addr {
		t.Fatal("reused stale service address", addr)
	}
	if proxy := envOf(dig(f.obj("pods", next.workerPod), "spec", "containers", 0))["HTTP_PROXY"]; proxy != "http://"+addr+":3128" {
		t.Fatal("new worker retained another service address", proxy)
	}
}

// Synchronize on the real queue state. Do not rely on sleeps to establish
// that an exec pinned its generation before a stop or a policy change.
func waitKubeAssignment(t *testing.T, b *KubernetesBackend, done <-chan error) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		b.runs.mu.Lock()
		waiting := len(b.runs.tasks["7"]) == 2
		b.runs.mu.Unlock()
		if waiting {
			return
		}
		select {
		case err := <-done:
			t.Fatal("assignment finished before the previous one was released", err)
		case <-deadline.C:
			t.Fatal("exec never entered assignment queue")
		case <-tick.C:
		}
	}
}

func assertKubeLifecycleReleased(t *testing.T, b *KubernetesBackend) {
	t.Helper()
	b.mu.Lock()
	locks := len(b.locks)
	b.mu.Unlock()
	b.runs.mu.Lock()
	queues := len(b.runs.tasks)
	b.runs.mu.Unlock()
	if locks != 0 || queues != 0 {
		t.Fatalf("leaked lifecycle state: locks=%d queues=%d", locks, queues)
	}
}

func TestKubeFencingWaitingLeafInvalidatedByStop(t *testing.T) {
	for _, stop := range []string{"delete", "failed delete", "kill", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			f, api := newFakeKubeAPI(t)
			b := newTestKubeBackend(t, f, api, func(cfg *KubeConfig) { cfg.RestrictRunAccess = true })
			b.enableLeases()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			// Reserve the active assignment without running any workload.
			// The waiting leaf must fail before touching its absent workspace.
			release, err := b.runs.acquire(ctx, "7", ExecRequest{RunDir: "main", restrictRun: true})
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			waiting, cancelWait := context.WithCancel(ctx)
			defer cancelWait()
			done := make(chan error, 1)
			go func() {
				_, err := b.Exec(waiting, "7", ExecRequest{RunDir: "i1", Argv: []string{"fixture"}})
				done <- err
			}()
			waitKubeAssignment(t, b, done)
			want := ErrNotFound
			switch stop {
			case "delete":
				if err := b.Delete(ctx, "7"); err != nil {
					t.Fatal(err)
				}
			case "failed delete":
				f.failPing.Store(true)
				if err := b.Delete(ctx, "7"); err == nil {
					t.Fatal("delete succeeded with missing inventory")
				}
				f.failPing.Store(false)
			case "kill":
				if err := b.Kill(ctx, "7"); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancelWait()
				want = context.Canceled
			}
			if stop != "cancel" {
				release()
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("stale assignment returned %v, want %v", err, want)
				}
			case <-ctx.Done():
				t.Fatal("stale assignment hung")
			}
			release()
			if len(f.opsSnapshot()) != 0 || f.lastExec() != nil || b.WorkerCount() != 0 {
				t.Fatal("queued call resurrected a stopped task")
			}
			assertKubeLifecycleReleased(t, b)
		})
	}
}

func TestKubeFencingLeasedSharedScopeWaitsForActiveExec(t *testing.T) {
	f, b, old := runningKubeTask(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started, finish := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	defer release()
	f.mu.Lock()
	f.execFn = func(_ string, argv []string) (string, string, int) {
		if slices.Contains(argv, "inflight") {
			close(started)
			select {
			case <-finish:
			case <-ctx.Done():
			}
		}
		return "", "", 0
	}
	f.mu.Unlock()
	call := func(ctx context.Context, req ExecRequest) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := b.Exec(ctx, "7", req)
			done <- err
		}()
		return done
	}
	mark := len(f.opsSnapshot())
	first := call(ctx, execReq("inflight"))
	select {
	case <-started:
	case err := <-first:
		t.Fatal("first call ended before queueing", err)
	case <-ctx.Done():
		t.Fatal("first call never started")
	}
	waiting, cancelWaiting := context.WithCancel(ctx)
	defer cancelWaiting()
	withdrawn := call(waiting, changedKubeScope())
	waitKubeAssignment(t, b, withdrawn)
	cancelWaiting()
	if err := <-withdrawn; !errors.Is(err, context.Canceled) {
		t.Fatal("queued cancellation", err)
	}
	next := call(ctx, changedKubeScope())
	waitKubeAssignment(t, b, next)
	if len(f.opsSnapshot()) != mark || b.getTask("7").workerUID != old.workerUID {
		t.Fatal("policy or worker changed during the active exec")
	}
	release()
	if err := <-first; err != nil {
		t.Fatal("first exec disturbed", err)
	}
	if err := <-next; err != nil {
		t.Fatal("next scope was not admitted", err)
	}
	if cur := b.getTask("7"); cur == nil || cur.workerUID == old.workerUID || cur.proxyUID == old.proxyUID {
		t.Fatal("old scope survived assignment switch")
	}
	assertKubeLifecycleReleased(t, b)
}

func TestKubeFencingRevocationCancelsWaitingLease(t *testing.T) {
	f, api := newFakeKubeAPI(t)
	b := newTestKubeBackend(t, f, api, func(cfg *KubeConfig) { cfg.RestrictRunAccess = true })
	rs, err := NewRunnerServer(t.Name(), "fixture", b)
	if err != nil {
		t.Fatal(err)
	}
	stopTestLeaseTimers(t, rs, "7")
	c := leaseClientFixture(t, rs, func(context.Context, string, int64) error { return nil })
	c.isolation = ModeRequired
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	release, err := b.runs.acquire(ctx, "7", ExecRequest{RunDir: "main", restrictRun: true})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	req := ExecRequest{RunDir: "i1", PolicyRevision: 1, Argv: []string{"fixture"}}
	grant := func(r ExecRequest) leaseGrant {
		t.Helper()
		g, err := c.requestLease(ctx, "7", leaseGrant{
			Protocol: protocolForIsolation(ModeRequired), RequestDigest: executionDigest(r),
			Consumer: "7", Operation: "exec", Revision: r.PolicyRevision, Isolation: ModeRequired,
		})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	unused := grant(req)
	done := make(chan error, 1)
	go func() { _, err := c.Exec(ctx, "7", req); done <- err }()
	waitKubeAssignment(t, b, done)
	if _, err := c.Revoke(ctx, "7", 2); err != nil {
		t.Fatal("revocation could not drain the queued call", err)
	}
	if err := <-done; !errors.Is(err, ErrDockerUnavailable) {
		t.Fatal("revoked worker request was not rejected", err)
	}
	release()
	fence := rs.fence("7")
	fence.mu.Lock()
	drained := fence.minimum == 2 && !fence.pending && !fence.draining && len(fence.active) == 0 && len(fence.tickets) == 0
	fence.mu.Unlock()
	if !drained {
		t.Fatal("revocation left an admission or an unused ticket active")
	}
	oldCtx := context.WithValue(ctx, executionTicketKey{}, unused.Ticket)
	if err := c.doJSON(oldCtx, http.MethodPost, "/v2/tasks/7/exec", req, nil); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatal("revoked unused ticket admitted", err)
	}
	// A missing workspace would also produce HTTP 409. Verify the stale
	// request was rejected before binding a ticket and starting a worker.
	fence.mu.Lock()
	admitted := !fence.rotateAt.IsZero() || fence.reap != nil
	fence.mu.Unlock()
	if admitted {
		t.Fatal("a stale ticket started a new worker lifetime")
	}
	req.PolicyRevision = 2
	newTicket := grant(req)
	if _, err := c.Revoke(ctx, "7", 2); err != nil {
		t.Fatal("idempotent revoke", err)
	}
	fence.mu.Lock()
	retained := len(fence.tickets) == 1 && fence.tickets[newTicket.Ticket] != nil && len(fence.active) == 0
	fence.mu.Unlock()
	if !retained || len(f.opsSnapshot()) != 0 || f.lastExec() != nil {
		t.Fatal("stale work reached the backend or invalidated a fresh permit")
	}
	assertKubeLifecycleReleased(t, b)
}
