package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/sandbox"
)

// Use the very same disposable Engine as the backend. A CLI could target a
// different context, and pre-v2 name filters cannot identify hashed resources.
func archiveDockerHTTP(t *testing.T, cfg sandbox.DockerConfig) *http.Client {
	t.Helper()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", cfg.SocketPath)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// archiveStrictRunner runs the real entrypoint inside the disposable Engine.
// A strict Runner must discover its own bind mounts using its container ID.
// Do not disable that check (or use the host's Docker CLI context) in tests.
func archiveStrictRunner(t *testing.T, cfg sandbox.DockerConfig, token string) string {
	t.Helper()
	image := os.Getenv("SAFEGUARD_TEST_RUNNER_IMAGE")
	if image == "" {
		t.Fatal("preload a trusted runner image and set SAFEGUARD_TEST_RUNNER_IMAGE")
	}
	client := archiveDockerHTTP(t, cfg)
	call := func(method, path string, payload, result any, want int) {
		t.Helper()
		var body bytes.Buffer
		if payload != nil {
			if err := json.NewEncoder(&body).Encode(payload); err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequest(method, "http://docker"+path, &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if method == http.MethodDelete && resp.StatusCode == http.StatusNotFound {
			return
		}
		// The inspect response includes Env (and therefore the test token).
		if resp.StatusCode != want || result != nil && json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(result) != nil {
			t.Fatalf("invalid Docker response for %s %s, HTTP %d", method, path, resp.StatusCode)
		}
	}
	var created struct{ ID string }
	call(http.MethodPost, "/containers/create", map[string]any{
		"Image": image,
		"Env": []string{
			sandbox.EnvRunnerToken + "=" + token,
			sandbox.EnvRunIsolation + "=" + sandbox.ModeRequired,
			sandbox.EnvWorkerImage + "=" + cfg.WorkerImage,
			sandbox.EnvProxyImage + "=" + cfg.ProxyImage,
			sandbox.EnvEgressNet + "=" + cfg.EgressNet,
		},
		"HostConfig": map[string]any{
			"Mounts": []map[string]any{
				{"Type": "bind", "Source": cfg.SocketPath, "Target": "/var/run/docker.sock", "ReadOnly": true},
				{"Type": "bind", "Source": cfg.WorkspaceRoot, "Target": sandbox.DefaultWorkspaceRoot},
				{"Type": "bind", "Source": cfg.AuditRoot, "Target": sandbox.DefaultAuditRoot},
			},
			"ReadonlyRootfs": true,
			"NetworkMode":    "bridge",
			"SecurityOpt":    []string{"no-new-privileges:true"},
			"CapDrop":        []string{"ALL"},
			"CapAdd":         []string{"CHOWN", "DAC_OVERRIDE", "FOWNER"},
		},
	}, &created, http.StatusCreated)
	if _, err := hex.DecodeString(created.ID); err != nil || len(created.ID) != 64 || strings.ToLower(created.ID) != created.ID {
		t.Fatal("invalid runner container ID")
	}
	path := "/containers/" + created.ID
	t.Cleanup(func() { call(http.MethodDelete, path+"?force=true&v=1", nil, nil, http.StatusNoContent) })
	call(http.MethodPost, path+"/start", nil, nil, http.StatusNoContent)
	var inspect struct {
		ID              string
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	call(http.MethodGet, path+"/json", nil, &inspect, http.StatusOK)
	ip := net.ParseIP(inspect.NetworkSettings.Networks["bridge"].IPAddress)
	if inspect.ID != created.ID || !ip.IsPrivate() {
		t.Fatal("runner not on a private test bridge")
	}
	return "http://" + net.JoinHostPort(ip.String(), "8789")
}

func archiveDockerInventory(t *testing.T, cfg sandbox.DockerConfig) func() {
	t.Helper()
	client := archiveDockerHTTP(t, cfg)
	type item struct {
		ID     string `json:"Id"`
		Name   string
		Labels map[string]string
	}
	filter, err := json.Marshal(map[string][]string{"label": {sandbox.LabelDeployment + "=" + cfg.DeploymentID}})
	if err != nil {
		t.Fatal(err)
	}
	list := func(path string) []item {
		t.Helper()
		resp, err := client.Get("http://docker/" + path + "filters=" + url.QueryEscape(string(filter)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var items []item
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&items) != nil || items == nil {
			t.Fatalf("cannot verify %s inventory, HTTP %d", path, resp.StatusCode)
		}
		return items
	}
	t.Cleanup(func() {
		for _, n := range list("networks?") {
			if n.Name != cfg.EgressNet || n.ID == "" || n.Labels[sandbox.LabelDeployment] != cfg.DeploymentID ||
				n.Labels[sandbox.LabelManagedBy] != sandbox.ManagedByRunner || n.Labels[sandbox.LabelTask] != "" {
				t.Error("unexpected network, refusing to remove it")
				continue
			}
			req, err := http.NewRequest(http.MethodDelete, "http://docker/networks/"+url.PathEscape(n.ID), nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
				t.Errorf("egress cleanup HTTP %d", resp.StatusCode)
			}
		}
	})
	return func() {
		t.Helper()
		if len(list("containers/json?all=true&")) != 0 {
			t.Fatal("deployment retained task containers")
		}
		for _, n := range list("networks?") {
			if n.Name != cfg.EgressNet || n.Labels[sandbox.LabelTask] != "" {
				t.Fatal("deployment retained task network")
			}
		}
	}
}

// Requires a disposable PostgreSQL database, a local Docker daemon and prebuilt
// worker/proxy/runner images. The VM runs this fixture as root to restore worker access.
func TestTaskArchiveSandboxDocker(t *testing.T) {
	if os.Getenv("SAFEGUARD_SANDBOX_DOCKER_TEST") != "1" {
		t.Skip("set SAFEGUARD_SANDBOX_DOCKER_TEST=1 for live archive/restore execution")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root in a disposable VM for archive ownership restoration")
	}
	if !filepath.IsAbs(os.Getenv("SAFEGUARD_TEST_DOCKER_SOCKET")) {
		t.Fatal("set SAFEGUARD_TEST_DOCKER_SOCKET to the disposable Engine's absolute socket path")
	}
	for _, name := range []string{"local", "s3", "required-local", "required-s3"} {
		t.Run(name, func(t *testing.T) {
			storage, strict := strings.CutPrefix(name, "required-")
			s, task, id, file := newArchiveSandboxFixture(t)
			if storage == "s3" {
				s.archiveStore, _ = newRecoveryObjectStore(t)
			}
			audit := filepath.Join(s.m.dir, "audit")
			owner, err := sandbox.DockerDeploymentID(audit, "")
			if err != nil {
				t.Fatal(err)
			}
			cfg := sandbox.DockerConfig{
				DeploymentID: owner, SocketPath: os.Getenv("SAFEGUARD_TEST_DOCKER_SOCKET"),
				WorkerImage: os.Getenv("SAFEGUARD_TEST_WORKER_IMAGE"), ProxyImage: os.Getenv("SAFEGUARD_TEST_PROXY_IMAGE"),
				WorkspaceRoot: filepath.Join(s.m.dir, "tasks"), AuditRoot: audit, EgressNet: "safeguard-archive-test-" + owner,
			}
			assertEmpty := archiveDockerInventory(t, cfg)
			assertEmpty()
			token := rand.Text()
			var backend *sandbox.DockerBackend
			var runnerURL string
			isolation := sandbox.IsolationShared
			if strict {
				isolation = sandbox.ModeRequired
				runnerURL = archiveStrictRunner(t, cfg, token)
			} else {
				runner, err := sandbox.OpenActiveRunner(s.ctx, audit, token, "fixture", func() (sandbox.Backend, error) {
					backend = sandbox.NewDockerBackend(cfg)
					return backend, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := runner.Close(); err != nil {
						t.Error(err)
					}
				})
				httpRunner := httptest.NewServer(runner)
				t.Cleanup(httpRunner.Close)
				runnerURL = httpRunner.URL
			}
			client, err := sandbox.NewPolicyClient(sandbox.PanelConfig{
				RunnerURL: runnerURL, RunnerToken: token, RunIsolation: isolation,
			}, s.m.pg.CheckSandboxLease)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if _, err := client.Delete(ctx, task.ID); err != nil {
					t.Error(err)
				}
			})
			ready, cancel := context.WithTimeout(s.ctx, 15*time.Second)
			defer cancel()
			for {
				health, err := client.Health(ready)
				if err == nil && health.OK {
					break
				}
				if ready.Err() != nil {
					t.Fatalf("runner health: %+v %v", health, err)
				}
				time.Sleep(100 * time.Millisecond)
			}
			cancel()
			s.sandboxClient = client
			s.engine.SetSandbox(client, sandbox.ModeRequired, s.m.dir)
			t.Cleanup(func() { s.engine.SetSandbox(nil, sandbox.ModeOff, "") })
			s.execPriv = ExecPrivilege{Enabled: true, UID: sandbox.WorkerUID, GID: sandbox.WorkerGID}
			taskDir := filepath.Dir(filepath.Dir(file))
			sibling := filepath.Join(taskDir, "main", "private.txt")
			if err := os.MkdirAll(filepath.Dir(sibling), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(sibling, []byte("sibling"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := shareRestoredTaskDir(s.execPriv, taskDir); err != nil {
				t.Fatal(err)
			}
			run := func(command string, old int64) int64 {
				t.Helper()
				if err := s.m.pg.SetPaused(id, false); err != nil {
					t.Fatal(err)
				}
				rev, err := s.m.pg.SandboxDispatchRevision(s.ctx, id, task.ID)
				if err != nil || rev <= old {
					t.Fatalf("missing fresh dispatch revision: %d %v", rev, err)
				}
				if old != 0 && s.m.pg.CheckSandboxLease(s.ctx, task.ID, old) == nil {
					t.Fatal("restoration reopened a stale lease")
				}
				if strict {
					command = "test ! -e /workspace/main && test ! -e ../main/private.txt && " + command
				}
				response, err := client.Exec(s.ctx, task.ID, sandbox.ExecRequest{
					Argv: []string{"sh", "-ec", command}, Workdir: "/workspace/i1", RunDir: "i1", TimeoutMS: 10000, PolicyRevision: rev,
				})
				if err != nil || response.ExitCode != 0 {
					t.Fatalf("worker command: %+v, %v", response, err)
				}
				if err := s.m.pg.SetPaused(id, true); err != nil {
					t.Fatal(err)
				}
				if _, err := client.Exec(s.ctx, task.ID, sandbox.ExecRequest{
					Argv: []string{"cat", "result.txt"}, Workdir: "/workspace/i1", RunDir: "i1", PolicyRevision: rev,
				}); !errors.Is(err, sandbox.ErrRunnerUnavailable) {
					t.Fatalf("paused task retained lease: %v", err)
				}
				return rev
			}
			old := run(`test "$(cat result.txt)" = 'archive fixture'`, 0)
			job, err := s.m.pg.QueueTaskArchive(id)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.runOneTaskArchiveJob(); err != nil {
				t.Fatal(err)
			}
			if backend != nil && backend.WorkerCount() != 0 {
				t.Errorf("archived task retained runner resources: %d", backend.WorkerCount())
			}
			assertEmpty()
			if _, err := s.m.pg.QueueTaskArchiveRestore(job.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.runOneTaskArchiveJob(); err != nil {
				t.Fatal(err)
			}
			run(`test "$(cat result.txt)" = 'archive fixture' && printf resumed > after.txt`, old)
			if got, err := os.ReadFile(sibling); err != nil || string(got) != "sibling" {
				t.Fatalf("missing sibling canary after restoration: %q, %v", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(filepath.Dir(file), "after.txt")); err != nil || string(got) != "resumed" {
				t.Fatalf("panel cannot read post-restore worker output: %q, %v", got, err)
			}
		})
	}
}
