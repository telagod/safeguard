package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Live tests run as root in a disposable Linux VM, with preloaded local
// images. Even two simultaneous suites must never share an owner, a network
// or an audit mount. Only the individual run leaves are group writable.
func liveDockerConfig(t *testing.T, tasks ...string) DockerConfig {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Fatal("live Docker tests need root in a disposable VM to prepare root:10001 run leaves")
	}
	socket := os.Getenv("SAFEGUARD_TEST_DOCKER_SOCKET")
	if !filepath.IsAbs(socket) {
		t.Fatal("set SAFEGUARD_TEST_DOCKER_SOCKET to the disposable Engine's absolute socket path")
	}
	ws, au := t.TempDir(), t.TempDir()
	for _, root := range []string{ws, au} {
		if err := os.Chmod(root, 0755); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := DockerDeploymentID(au, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if err := prepareTaskDirectories(ws, au, task); err != nil {
			t.Fatal(err)
		}
		if err := newLiveRunLeaves(filepath.Join(ws, task)); err != nil {
			t.Fatal(err)
		}
	}
	return DockerConfig{
		DeploymentID: owner, SocketPath: socket,
		WorkerImage: os.Getenv("SAFEGUARD_TEST_WORKER_IMAGE"), ProxyImage: os.Getenv("SAFEGUARD_TEST_PROXY_IMAGE"),
		WorkspaceRoot: ws, AuditRoot: au, EgressNet: "safeguard-test-" + owner,
	}
}

// Reproduce the test-only PVC setup used by TestKubeSandboxE2E. A runner
// with CAP_CHOWN but no CAP_FSETID sets the mode before changing the group.
// Production accepts only panel-provisioned leaves and never repairs them here.
func newLiveRunLeaves(task string) error {
	if _, err := trustedDirectory(task); err != nil {
		return err
	}
	root, err := os.OpenRoot(task)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, leaf := range []string{"main", "i1"} {
		if err := root.Mkdir(leaf, 0700); err != nil {
			return err
		}
		if err := root.Chmod(leaf, os.ModeSetgid|0770); err != nil {
			return err
		}
		if err := root.Chown(leaf, 0, WorkerGID); err != nil {
			return err
		}
		st, err := root.Lstat(leaf)
		if err != nil || !st.IsDir() || !validRunOwner(st, 0, WorkerGID, true) {
			return errors.New("cannot provision a private root:10001 run leaf")
		}
	}
	return nil
}

type liveDockerRunner struct {
	cfg     DockerConfig
	tasks   []string
	backend *DockerBackend
	client  *Client
	active  *ActiveRunner
	wire    *httptest.Server
}

// Shared-mode fixtures exercise the actual HTTP v2 lease and recovery paths.
// They cover task-wide MCP and scratch behavior separately from Landlock.
func startLiveDocker(t *testing.T, cfg DockerConfig, tasks ...string) *liveDockerRunner {
	t.Helper()
	d := &liveDockerRunner{cfg: cfg, tasks: tasks}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if d.client != nil {
			for _, task := range tasks {
				if _, err := d.client.Delete(ctx, task); err != nil {
					t.Errorf("cleanup task %s: %v", task, err)
				}
			}
		}
		d.close(t)
		if d.backend != nil {
			// Match both the unique deployment and the absence of a task
			// label, and remove the inspected ID only.
			if err := d.backend.removeTaskNetwork(ctx, cfg.EgressNet, ""); err != nil {
				t.Errorf("test egress cleanup: %v", err)
			}
		}
	})
	d.restart(t)
	return d
}

func (d *liveDockerRunner) close(t *testing.T) {
	t.Helper()
	if d.wire != nil {
		d.wire.Close()
		d.wire, d.client = nil, nil
	}
	if d.active != nil {
		if err := d.active.Close(); err != nil {
			t.Error(err)
		}
		d.active = nil
	}
}

func (d *liveDockerRunner) restart(t *testing.T) {
	t.Helper()
	d.close(t)
	token := rand.Text()
	var err error
	d.active, err = OpenActiveRunner(t.Context(), d.cfg.AuditRoot, token, "fixture", func() (Backend, error) {
		d.backend = NewDockerBackend(d.cfg)
		return d.backend, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	d.wire = httptest.NewServer(d.active)
	d.client, err = NewPolicyClient(PanelConfig{
		RunnerURL: d.wire.URL, RunnerToken: token, RunIsolation: IsolationShared,
	}, func(_ context.Context, id string, revision int64) error {
		if !slices.Contains(d.tasks, id) || revision != 1 {
			return errors.New("unexpected test consumer or revision")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if health, err := d.client.Health(t.Context()); err != nil || !health.OK {
		t.Fatalf("runner health: %+v, %v", health, err)
	}
}

func (d *liveDockerRunner) exec(ctx context.Context, id string, req ExecRequest) (ExecResponse, error) {
	req.PolicyRevision = 1
	return d.client.Exec(ctx, id, req)
}

func (d *liveDockerRunner) mcp(ctx context.Context, id string, req MCPRequest) (MCPResponse, error) {
	req.PolicyRevision = 1
	return d.client.MCP(ctx, id, req)
}

func requireLiveContainer(t *testing.T, b *DockerBackend, id string, status int) {
	t.Helper()
	if id == "" {
		t.Fatal("missing container ID")
	}
	r, err := b.dockerDo(t.Context(), http.MethodGet, "/containers/"+id+"/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != status {
		t.Fatalf("container %s: HTTP %d, want %d", id, r.StatusCode, status)
	}
}

// TestDockerOfflineRunIsolation directly exercises the Docker backend and
// --restrict-run-v3 wrapper on the Engine host. No network request is needed.
// A minimal image with sh, cat, id and the wrapper is sufficient.
func TestDockerOfflineRunIsolation(t *testing.T) {
	if os.Getenv("SAFEGUARD_SANDBOX_DOCKER_TEST") != "1" {
		t.Skip("requires a disposable Linux Docker host, Landlock and local test images")
	}
	const task = "offline"
	cfg := liveDockerConfig(t, task)
	cfg.RestrictRunAccess = true
	b := NewDockerBackend(cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := b.Delete(ctx, task); err != nil {
			t.Error(err)
		}
		if err := b.removeTaskNetwork(ctx, cfg.EgressNet, ""); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dir := filepath.Join(cfg.WorkspaceRoot, task)
	for _, leaf := range []string{"main", "i1"} {
		if err := os.WriteFile(filepath.Join(dir, leaf, "canary"), []byte(leaf), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../i1/canary", filepath.Join(dir, "main", "alias")); err != nil {
		t.Fatal(err)
	}
	var checks runChecks
	for _, leaf := range []string{"main", "i1"} {
		if err := checks.verify(ctx, cfg.WorkspaceRoot, task, leaf, 0, WorkerGID); err != nil {
			t.Fatal(err)
		}
	}
	for _, invalid := range []ExecRequest{{}, {RunDir: "main", Workdir: "/workspace/i1"}} {
		invalid.Argv = []string{"/bin/sh", "-c", "exit 0"}
		if _, err := b.Exec(ctx, task, invalid); !errors.Is(err, ErrBadRequest) || b.WorkerCount() != 0 {
			t.Fatal("unbound request reached the worker", err)
		}
	}
	// Same-leaf reuse is cheap. Switching removes the entire PID namespace
	// and every previous mount, while the persistent files remain.
	var priorID, priorLeaf string
	seen := make(map[string]bool)
	for _, pair := range [][2]string{{"main", "i1"}, {"main", "i1"}, {"i1", "main"}, {"main", "i1"}} {
		leaf, other := pair[0], pair[1]
		res, err := b.Exec(ctx, task, ExecRequest{
			RunDir: leaf, Workdir: "/workspace/" + leaf, TimeoutMS: 10000,
			Argv: []string{"/bin/sh", "-ec", `
				test "$(id -u):$(id -g)" = 10001:10001
				test "$PWD" = "/workspace/$1"
				test ! -e "/workspace/$2"
				test ! -e "/workspace/$2/canary"
				test "$(cat canary)" = "$1"
				printf '%s' "$1" > own
				test "$(cat own)" = "$1"
				if cat "../$2/canary" >/dev/null 2>&1; then exit 71; fi
				if (printf leak > "../$2/unexpected") 2>/dev/null; then exit 72; fi
				if [ "$1" = main ] && cat alias >/dev/null 2>&1; then exit 73; fi
				if (printf leak > /workspace/unexpected) 2>/dev/null; then exit 74; fi
				if (printf leak > /tmp/unexpected) 2>/dev/null; then exit 75; fi
				test ! -e /var/run/docker.sock
				test ! -e /audit
				printf isolated
			`, "fixture", leaf, other},
		})
		if err != nil || res.ExitCode != 0 || res.Stdout != "isolated" {
			t.Fatalf("%s: %v %+v", leaf, err, res)
		}
		id, _, _ := (&liveDockerRunner{backend: b}).ids(t, task)
		if priorLeaf == leaf {
			if priorID != id {
				t.Fatal("same assignment unnecessarily recreated the worker")
			}
		} else if priorID != "" {
			if seen[id] {
				t.Fatal("stale worker reused after assignment change")
			}
			requireLiveContainer(t, b, priorID, http.StatusNotFound)
		}
		requireOnlyRunBind(t, b, id, dir, leaf)
		seen[id] = true
		priorID, priorLeaf = id, leaf
	}
	// A replaced directory cannot share the old bind, even under the same
	// leaf name. The worker is never allowed to repair the replacement.
	if err := os.Rename(filepath.Join(dir, "main"), filepath.Join(dir, "previous")); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(dir, "main")
	if err := os.Mkdir(newDir, 0700); err != nil {
		t.Fatal(err)
	}
	req := ExecRequest{RunDir: "main", Argv: []string{"sh", "-ec", "test ! -e own && printf main > own"}, TimeoutMS: 10000}
	if _, err := b.Exec(ctx, task, req); !errors.Is(err, errUntrustedRun) {
		t.Fatalf("unverified replacement accepted: %v", err)
	}
	if err := os.Chmod(newDir, os.ModeSetgid|0770); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(newDir, 0, WorkerGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "i1", "canary"), filepath.Join(newDir, "planted")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Exec(ctx, task, req); !errors.Is(err, errUntrustedRun) {
		t.Fatalf("cross-leaf hardlink accepted: %v", err)
	}
	if err := os.Remove(filepath.Join(newDir, "planted")); err != nil {
		t.Fatal(err)
	}
	if res, err := b.Exec(ctx, task, req); err != nil || res.ExitCode != 0 {
		t.Fatalf("new assignment still bound old files: %v %+v", err, res)
	}
	requireLiveContainer(t, b, priorID, http.StatusNotFound)
	t.Run("kill_invalidates_waiting_assignments", func(t *testing.T) {
		checkDockerQueueRevocation(t, b, task, dir)
	})
	if err := b.Delete(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := b.confirmStopped(ctx, task); err != nil {
		t.Fatal(err)
	}
	for _, leaf := range []string{"main", "i1"} {
		if own, err := os.ReadFile(filepath.Join(dir, leaf, "own")); err != nil || string(own) != leaf {
			t.Fatalf("own write missing for %s: %v", leaf, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, leaf, "unexpected")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("sibling write in %s: %v", leaf, err)
		}
	}
}

// Copy IDs under the lifecycle locks. HTTP responses can race with the
// server's lease release and subsequent cleanup.
func (d *liveDockerRunner) ids(t *testing.T, task string) (worker, proxy string, mcps map[string]string) {
	t.Helper()
	d.backend.mu.Lock()
	tc := d.backend.tasks[task]
	d.backend.mu.Unlock()
	if tc == nil {
		t.Fatal("missing live task", task)
	}
	tc.cleanupMu.Lock()
	defer tc.cleanupMu.Unlock()
	mcps = make(map[string]string)
	for name, mcp := range tc.mcps {
		mcps[name] = mcp.id
	}
	return tc.workerID, tc.proxyID, mcps
}

func requireOnlyRunBind(t *testing.T, b *DockerBackend, id, dir, leaf string) {
	t.Helper()
	resp, err := b.dockerDo(t.Context(), http.MethodGet, "/containers/"+id+"/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var info struct {
		ID     string `json:"Id"`
		Mounts []struct {
			Type, Source, Destination, Propagation string
			RW                                     bool
		}
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&info) != nil || info.ID != id {
		t.Fatal("unverifiable test worker")
	}
	assigned := 0
	for _, mount := range info.Mounts {
		if mount.Type == "bind" || mount.Destination == "/workspace" || strings.HasPrefix(mount.Destination, "/workspace/") {
			if mount.Type != "bind" || mount.Source != filepath.Join(dir, leaf) || mount.Destination != "/workspace/"+leaf || mount.Propagation != "rprivate" || !mount.RW {
				t.Fatal("unexpected worker bind or workspace mount")
			}
			assigned++
		}
	}
	if assigned != 1 {
		t.Fatalf("got %d workspace binds", assigned)
	}
}

// Exercise the real process and the queue, including the interval after
// registration but before the second Exec can take its lifecycle lock.
func checkDockerQueueRevocation(t *testing.T, b *DockerBackend, task, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	id, _, _ := (&liveDockerRunner{backend: b}).ids(t, task)
	run := func(leaf, script string) <-chan error {
		done := make(chan error, 1)
		go func() {
			res, err := b.Exec(ctx, task, ExecRequest{
				RunDir: leaf, Argv: []string{"sh", "-ec", script}, TimeoutMS: 30000,
			})
			if err == nil && res.ExitCode != 0 {
				err = errors.New("command terminated")
			}
			done <- err
		}()
		return done
	}
	active := run("main", "printf active > started && exec sleep 45")
	wait := func(ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case err := <-active:
				t.Fatal("active command ended before revocation", err)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	wait(func() bool {
		data, err := os.ReadFile(filepath.Join(dir, "main", "started"))
		return err == nil && string(data) == "active"
	})
	queued := run("i1", "printf stale > stale")
	wait(func() bool {
		b.runs.mu.Lock()
		defer b.runs.mu.Unlock()
		pending := b.runs.tasks[task]
		return len(pending) == 2 && pending[1].leaf == "i1"
	})
	if err := b.Kill(ctx, task); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case err := <-queued:
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("queued command was not fenced: %v", err)
		}
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-active:
	}
	requireLiveContainer(t, b, id, http.StatusNotFound)
	if _, err := os.Lstat(filepath.Join(dir, "i1", "stale")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("queued command left a file", err)
	}
	if worker, _, _ := (&liveDockerRunner{backend: b}).ids(t, task); worker != "" {
		t.Fatal("old assignment recreated a worker")
	}
	if err := <-run("i1", "test ! -e stale && test ! -e /workspace/main"); err != nil {
		t.Fatal("new request after revocation failed", err)
	}
}
