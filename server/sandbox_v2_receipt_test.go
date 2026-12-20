package server

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

// Use the real runner's strict v3 ticket on the /v2 route and its revocation journal. Only its
// read-only empty inventory is simulated. All paths, identity fixtures and
// addresses are local to this test, including the TLS trust root.
func receiptRunnerFactory(t *testing.T, reads *atomic.Int32) func() *sandbox.RunnerServer {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	inventory := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/fixture/pods", "/api/v1/namespaces/fixture/services",
			"/apis/networking.k8s.io/v1/namespaces/fixture/networkpolicies":
			if r.Method == http.MethodGet && r.URL.Query().Get("labelSelector") != "" {
				reads.Add(1)
				_, _ = io.WriteString(w, `{"items":[]}`)
				return
			}
		}
		t.Error("unexpected operation on the synthetic inventory")
		http.Error(w, "read-only fixture", http.StatusForbidden)
	}))
	t.Cleanup(inventory.Close)
	root := t.TempDir()
	cfg := sandbox.KubeConfig{
		APIServer: inventory.URL, Namespace: "fixture", DataClaim: "fixture", RestrictRunAccess: true,
		CAPath: filepath.Join(root, "fixture.pem"), TokenPath: filepath.Join(root, "fixture-name"),
		WorkspaceRoot: filepath.Join(root, "tasks"), AuditRoot: filepath.Join(root, "audit"),
	}
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: inventory.Certificate().Raw})
	if err := os.WriteFile(cfg.CAPath, cert, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.TokenPath, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	return func() *sandbox.RunnerServer {
		t.Helper()
		backend, err := sandbox.NewKubernetesBackend(cfg)
		if err != nil {
			t.Fatal(err)
		}
		runner, err := sandbox.NewRunnerServer(t.Name(), "fixture", backend)
		if err != nil {
			t.Fatal(err)
		}
		if err := runner.RestorePolicyFences(cfg.AuditRoot); err != nil {
			t.Fatal(err)
		}
		return runner
	}
}

func TestSandboxV2ReceiptAcrossPauseAndRestart(t *testing.T) {
	for _, action := range []string{"pause", "narrow"} {
		t.Run(action, func(t *testing.T) {
			g := newGateServer(t)
			task := g.newTask(t, db.TaskCreateOptions{})
			pg, id := g.m.pg, taskRef(t, task).TaskID
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var reads, leases, blocked, revokes atomic.Int32
			var stoppedRevision atomic.Int64
			var runner atomic.Pointer[sandbox.RunnerServer]
			restart := receiptRunnerFactory(t, &reads)
			runner.Store(restart())
			wire := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Error("unexpected runner method")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				switch r.URL.Path {
				case "/v2/tasks/" + task.ID + "/lease":
					attempt := leases.Add(1)
					rec := httptest.NewRecorder()
					runner.Load().Handler().ServeHTTP(rec, r)
					if (attempt == 1 && rec.Code != http.StatusOK) || (attempt == 2 && rec.Code != http.StatusConflict) || attempt > 2 {
						t.Errorf("unexpected lease status at request %d: %d", attempt, rec.Code)
					}
					w.WriteHeader(rec.Code)
					_, _ = w.Write(rec.Body.Bytes())
				case "/v2/tasks/" + task.ID + "/exec":
					// No command is supplied and this route never reaches the runner.
					blocked.Add(1)
					w.WriteHeader(http.StatusBadRequest)
				case "/v1/tasks/" + task.ID + "/revoke":
					rec := httptest.NewRecorder()
					runner.Load().Handler().ServeHTTP(rec, r)
					var receipt sandbox.RevocationReceipt
					if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil ||
						!receipt.Deleted || receipt.Consumer != task.ID || receipt.Revision <= 0 {
						t.Error("synthetic cleanup did not produce a verified receipt")
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					attempt := revokes.Add(1)
					if attempt > 1 && receipt.Revision != stoppedRevision.Load() {
						t.Error("receipt recovery requested a different stop revision")
					}
					switch attempt {
					case 1:
						stoppedRevision.Store(receipt.Revision)
						w.WriteHeader(http.StatusNoContent) // successful cleanup, lost receipt
						return
					case 2:
						if action == "pause" {
							receipt.Revision--
						} else {
							receipt.Consumer = "unrelated"
						}
					}
					_ = json.NewEncoder(w).Encode(receipt)
				default:
					t.Error("unexpected runner route, including unversioned cleanup")
					w.WriteHeader(http.StatusForbidden)
				}
			}))
			defer wire.Close()
			client := func(check func(context.Context, string, int64) error) *sandbox.Client {
				t.Helper()
				c, err := sandbox.NewPolicyClient(sandbox.PanelConfig{
					RunnerURL: wire.URL, RunnerToken: t.Name(), RunIsolation: sandbox.ModeRequired,
				}, check)
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			active := client(pg.CheckSandboxLease)
			g.s.engine.SetSandbox(active, sandbox.ModeRequired, g.m.dir)
			g.s.sandboxClient, g.s.sandboxMode = active, sandbox.ModeRequired
			old, err := pg.SandboxDispatchRevision(ctx, id, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			unassigned := sandbox.ExecRequest{PolicyRevision: old}
			if _, err := active.Exec(ctx, task.ID, unassigned); !errors.Is(err, sandbox.ErrBadRequest) ||
				leases.Load() != 0 || blocked.Load() != 0 || reads.Load() != 0 {
				t.Fatal("unassigned execution reached the lease endpoint", err)
			}
			probe := sandbox.ExecRequest{PolicyRevision: old, RunDir: "main"}
			if _, err := active.Exec(ctx, task.ID, probe); !errors.Is(err, sandbox.ErrBadRequest) ||
				leases.Load() != 1 || blocked.Load() != 1 || reads.Load() != 0 {
				t.Fatal("registered revision never reached the synthetic operation barrier", err)
			}

			// Deterministically stop between preflight and the lease HTTP request.
			// A delayed request must be refused even after replacing the runner.
			late := client(func(check context.Context, consumer string, revision int64) error {
				if err := pg.CheckSandboxLease(check, consumer, revision); err != nil {
					return err
				}
				if action == "pause" {
					result, err := g.s.applyTaskControl(task, "pause")
					if !errors.Is(err, errStopUnconfirmed) || result.Status != "stop_unconfirmed" {
						t.Fatal("lost stop receipt reported success", err)
					}
				} else {
					if _, err := pg.Assets().CreateTaskInterceptRule(id, "block", "exact_domain", "fixture.invalid", "", true); err != nil {
						t.Fatal(err)
					}
					if err := g.s.drainPolicyRevocations(id); err == nil {
						t.Fatal("lost revocation receipt reported success")
					}
				}
				runner.Store(restart())
				return nil
			})
			if _, err := late.Exec(ctx, task.ID, probe); !errors.Is(err, sandbox.ErrRunnerUnavailable) ||
				leases.Load() != 2 || blocked.Load() != 1 {
				t.Fatal("runner restart lost the revocation fence", err)
			}
			inventoryReads := reads.Load()
			if inventoryReads == 0 || revokes.Load() != 1 {
				t.Fatal("no verified cleanup was attempted")
			}
			assertPending := func(s *Server) {
				t.Helper()
				rows, err := pg.PendingSandboxRevocations(ctx, id)
				if err != nil || len(rows) != 1 || rows[0].SandboxID != task.ID || rows[0].Revision <= old ||
					rows[0].Revision != stoppedRevision.Load() ||
					!task.lifecycleSnapshot().Paused || s.resolvedTaskStatus(task) != "stop_unconfirmed" {
					t.Fatal("missing or mismatched receipt released the pause", err)
				}
				if pending, confirmed, err := pg.SandboxRevocationStatusContext(ctx, id); err != nil || !pending || confirmed != nil {
					t.Fatal("unexpected confirmation timestamp for pending cleanup", err)
				}
				if ok, err := pg.PausedSandboxReceipt(ctx, id); ok || !errors.Is(err, db.ErrSandboxRevocationPending) {
					t.Fatal("unconfirmed cleanup was recorded as complete", err)
				}
				if _, err := active.Exec(ctx, task.ID, probe); !errors.Is(err, sandbox.ErrRunnerUnavailable) || leases.Load() != 2 {
					t.Fatal("retired revision reached the wire", err)
				}
			}
			assertPending(g.s)
			fresh := &Server{m: g.m, engine: NewEngine(g.m), ctx: ctx}
			fresh.engine.SetSandbox(client(pg.CheckSandboxLease), sandbox.ModeRequired, g.m.dir)
			if err := fresh.drainPolicyRevocations(id); err == nil {
				t.Fatal("mismatched version or consumer released the recovered task")
			}
			assertPending(fresh)
			if err := fresh.drainPolicyRevocations(id); err != nil {
				t.Fatal(err)
			}
			if ok, err := pg.PausedSandboxReceipt(ctx, id); err != nil || !ok {
				t.Fatal("valid matching receipt did not settle the stop", err)
			}
			if err := fresh.restorePausedStop(task); err != nil || fresh.engine.StopUnconfirmed(task.ID) ||
				fresh.engine.Started(task.ID) || fresh.resolvedTaskStatus(task) != "paused" ||
				!fresh.engine.IsPaused(task.ID) || !task.lifecycleSnapshot().Paused || revokes.Load() != 3 ||
				reads.Load() != inventoryReads || blocked.Load() != 1 {
				t.Fatal("recovery repeated cleanup or resumed a paused task", err)
			}
			for _, revision := range []int64{old, stoppedRevision.Load()} {
				if err := pg.CheckSandboxLease(ctx, task.ID, revision); !errors.Is(err, db.ErrSandboxRevocationPending) {
					t.Fatal("acknowledging removal revived a retired revision", err)
				}
			}
		})
	}
}
