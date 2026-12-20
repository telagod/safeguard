package sandbox

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCustomPerfTuningFastPathAndCPULimits(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}

	var startCalls atomic.Int32
	var execCreateCalls atomic.Int32
	var mu sync.Mutex
	createCPUs := map[string]int64{}

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/networks":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Name": "egress-net", "Id": sha256Hex("egress-bridge"), "Driver": "bridge", "IPAM": map[string]any{"Config": []map[string]string{{"Subnet": "172.30.0.0/24", "Gateway": "172.30.0.1"}}}},
				{"Name": "safeguard-task-fixture-tfast", "Internal": true, "Id": sha256Hex("network-id"), "Driver": "bridge", "IPAM": map[string]any{"Config": []map[string]string{{"Subnet": "172.31.0.0/24", "Gateway": "172.31.0.1"}}}},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/safeguard-task-"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Name": r.URL.Path[len("/networks/"):], "Id": sha256Hex("network-id"), "Driver": "bridge", "Internal": true,
				"Labels": map[string]string{LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner, LabelTask: "tfast"},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/"):
			_, _ = w.Write([]byte(fixtureEgress))
		case r.Method == http.MethodPost && p == "/containers/create":
			name := r.URL.Query().Get("name")
			var spec struct {
				HostConfig struct {
					NanoCpus int64 `json:"NanoCpus"`
				} `json:"HostConfig"`
			}
			_ = json.NewDecoder(r.Body).Decode(&spec)
			mu.Lock()
			createCPUs[name] = spec.HostConfig.NanoCpus
			mu.Unlock()
			if strings.HasPrefix(name, "safeguard-worker-") {
				_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("worker-fast-1")})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("proxy-fast-1")})
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
			startCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/exec"):
			execCreateCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("exec-1")})
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/start"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte{1, 0, 0, 0, 0, 0, 0, 3, 'o', 'k', '\n'})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": sha256Hex("exec-1"), "ContainerID": sha256Hex("worker-fast-1"), "ExitCode": 0, "Running": false})
		default:
			w.WriteHeader(http.StatusOK)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	ws := t.TempDir()
	au := t.TempDir()
	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture",
		SocketPath:        sock,
		WorkspaceRoot:     ws,
		HostWorkspaceRoot: ws,
		AuditRoot:         au,
		HostAuditRoot:     au,
		WorkerCPUs:        4.0,
		ProxyCPUs:         1.0,
	})

	for i := 0; i < 4; i++ {
		resp, err := b.Exec(context.Background(), "tfast", ExecRequest{Argv: []string{"echo", "ok"}})
		if err != nil {
			t.Fatalf("Exec #%d failed: %v", i, err)
		}
		if resp.Stdout != "ok\n" {
			t.Fatalf("unexpected stdout %q", resp.Stdout)
		}
	}

	if got := execCreateCalls.Load(); got != 4 {
		t.Fatalf("execCreateCalls = %d, want 4", got)
	}
	// First Exec creates + starts proxy and worker once (2 start calls).
	// Subsequent 3 Execs within TTL reuse fast path with zero container start calls.
	if got := startCalls.Load(); got != 2 {
		t.Fatalf("startCalls = %d, want 2 (fast path should avoid redundant /start calls)", got)
	}

	mu.Lock()
	wCPU := createCPUs["safeguard-worker-fixture-tfast"]
	pCPU := createCPUs["safeguard-egress-fixture-tfast"]
	mu.Unlock()
	if wCPU != 4_000_000_000 {
		t.Fatalf("worker NanoCpus = %d, want 4000000000", wCPU)
	}
	if pCPU != 1_000_000_000 {
		t.Fatalf("proxy NanoCpus = %d, want 1000000000", pCPU)
	}
}

func TestCustomPerfTuningStaleContainerRetryOn409(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}

	var workerSeq atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/networks":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Name": "egress-net", "Id": sha256Hex("egress-bridge"), "Driver": "bridge", "IPAM": map[string]any{"Config": []map[string]string{{"Subnet": "172.30.0.0/24", "Gateway": "172.30.0.1"}}}},
				{"Name": "safeguard-task-fixture-tstale", "Internal": true, "Id": sha256Hex("network-id"), "Driver": "bridge", "IPAM": map[string]any{"Config": []map[string]string{{"Subnet": "172.31.0.0/24", "Gateway": "172.31.0.1"}}}},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/safeguard-task-"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Name": r.URL.Path[len("/networks/"):], "Id": sha256Hex("network-id"), "Driver": "bridge", "Internal": true,
				"Labels": map[string]string{LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner, LabelTask: "tstale"},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/"):
			_, _ = w.Write([]byte(fixtureEgress))
		case r.Method == http.MethodPost && p == "/containers/create":
			name := r.URL.Query().Get("name")
			if strings.HasPrefix(name, "safeguard-worker-") {
				n := workerSeq.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("w-" + string(rune('0'+n)))})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("p-1")})
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(p, "/containers/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && p == "/containers/"+sha256Hex("w-1")+"/exec":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte("container is not running"))
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/exec"):
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("exec-ok")})
		case r.Method == http.MethodPost && p == "/exec/"+sha256Hex("exec-ok")+"/start":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte{1, 0, 0, 0, 0, 0, 0, 3, 'o', 'k', '\n'})
		case r.Method == http.MethodGet && p == "/exec/"+sha256Hex("exec-ok")+"/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": sha256Hex("exec-ok"), "ContainerID": sha256Hex("w-2"), "ExitCode": 0, "Running": false})
		default:
			w.WriteHeader(http.StatusOK)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	ws := t.TempDir()
	au := t.TempDir()
	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture",
		SocketPath:        sock,
		WorkspaceRoot:     ws,
		HostWorkspaceRoot: ws,
		AuditRoot:         au,
		HostAuditRoot:     au,
	})
	b.tasks["tstale"] = &taskContainers{
		taskID:     "tstale",
		workerID:   sha256Hex("w-1"),
		proxyID:    sha256Hex("p-1"),
		netName:    "safeguard-task-fixture-tstale",
		scopeHash:  scopeFingerprint(nil, nil),
		verifiedAt: time.Now(),
	}
	workerSeq.Store(1)

	resp, err := b.Exec(context.Background(), "tstale", ExecRequest{Argv: []string{"echo", "ok"}})
	if err != nil {
		t.Fatalf("expected transparent retry after 409 stale container, got error: %v", err)
	}
	if resp.Stdout != "ok\n" {
		t.Fatalf("unexpected stdout: %q", resp.Stdout)
	}
	if b.tasks["tstale"].workerID != sha256Hex("w-2") {
		t.Fatalf("expected workerID refreshed to w-2, got %q", b.tasks["tstale"].workerID)
	}
}

func TestCustomPerfTuningIdleReaperAndInfoCache(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var deletedIDs []string
	var infoCalls atomic.Int32

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/info":
			infoCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"NCPU": 7, "MemTotal": uint64(8 << 30)})
		case r.Method == http.MethodGet && p == "/containers/json":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodDelete && strings.HasPrefix(p, "/containers/"):
			mu.Lock()
			deletedIDs = append(deletedIDs, strings.TrimPrefix(p, "/containers/"))
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	ws := t.TempDir()
	au := t.TempDir()
	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture",
		SocketPath:        sock,
		WorkspaceRoot:     ws,
		HostWorkspaceRoot: ws,
		AuditRoot:         au,
		HostAuditRoot:     au,
		WorkerIdleTimeout: 5 * time.Minute,
	})

	now := time.Now()
	idleTC := &taskContainers{taskID: "t-idle", workerID: "w-idle", verifiedAt: now}
	idleTC.lastExecAt.Store(now.Add(-10 * time.Minute).UnixNano())

	busyTC := &taskContainers{taskID: "t-busy", workerID: "w-busy", verifiedAt: now}
	busyTC.lastExecAt.Store(now.Add(-10 * time.Minute).UnixNano())
	busyTC.activeExecs.Store(1)

	freshTC := &taskContainers{taskID: "t-fresh", workerID: "w-fresh", verifiedAt: now}
	freshTC.lastExecAt.Store(now.Add(-1 * time.Minute).UnixNano())

	mcpTC := &taskContainers{taskID: "t-mcp", workerID: "w-mcp", verifiedAt: now, mcps: map[string]*mcpContainer{"m": {id: "m1"}}}
	mcpTC.lastExecAt.Store(now.Add(-10 * time.Minute).UnixNano())

	b.tasks["t-idle"] = idleTC
	b.tasks["t-busy"] = busyTC
	b.tasks["t-fresh"] = freshTC
	b.tasks["t-mcp"] = mcpTC

	reaped := b.reapIdleWorkersOnce(context.Background(), now)
	if reaped != 1 {
		t.Fatalf("reaped = %d, want 1", reaped)
	}
	if idleTC.workerID != "" || !idleTC.verifiedAt.IsZero() {
		t.Fatalf("idle task should have cleared workerID and verifiedAt: %+v", idleTC)
	}
	if busyTC.workerID == "" || freshTC.workerID == "" || mcpTC.workerID == "" {
		t.Fatalf("non-eligible containers should not have been reaped")
	}
	mu.Lock()
	if len(deletedIDs) != 1 || deletedIDs[0] != "w-idle" {
		t.Fatalf("deletedIDs = %v, want [w-idle]", deletedIDs)
	}
	mu.Unlock()

	// Multiple Metrics() calls within 10 minutes hit Docker /info only once.
	for i := 0; i < 3; i++ {
		if _, err := b.Metrics(context.Background()); err != nil {
			t.Fatalf("Metrics #%d: %v", i, err)
		}
	}
	if got := infoCalls.Load(); got != 1 {
		t.Fatalf("infoCalls = %d, want 1", got)
	}
}
