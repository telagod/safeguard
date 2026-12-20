package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func u64Ptr(v uint64) *uint64 { return &v }

func TestComputeDockerMemoryUsage(t *testing.T) {
	t.Run("cgroup v2 inactive_file", func(t *testing.T) {
		var st dockerStatsPayload
		st.MemoryStats.Usage = 100 << 20
		st.MemoryStats.Limit = 200 << 20
		st.MemoryStats.Stats.InactiveFile = u64Ptr(20 << 20)
		st.MemoryStats.Stats.Cache = u64Ptr(99 << 20) // ignored when inactive_file is present
		mem, limit, pct := computeDockerMemoryUsage(st)
		if mem != 80<<20 || limit != 200<<20 || math.Abs(pct-40.0) > 0.01 {
			t.Fatalf("got mem=%d limit=%d pct=%v, want 80MiB / 200MiB (40%%)", mem, limit, pct)
		}
	})

	t.Run("cgroup v1 cache fallback and zero floor", func(t *testing.T) {
		var st dockerStatsPayload
		st.MemoryStats.Usage = 50 << 20
		st.MemoryStats.Limit = 100 << 20
		st.MemoryStats.Stats.Cache = u64Ptr(10 << 20)
		mem, _, pct := computeDockerMemoryUsage(st)
		if mem != 40<<20 || math.Abs(pct-40.0) > 0.01 {
			t.Fatalf("got mem=%d pct=%v, want 40MiB (40%%)", mem, pct)
		}

		st.MemoryStats.Stats.Cache = u64Ptr(80 << 20)
		mem, _, pct = computeDockerMemoryUsage(st)
		if mem != 0 || pct != 0 {
			t.Fatalf("underflow should floor to 0, got mem=%d pct=%v", mem, pct)
		}
	})
}

func TestDockerBackendMetricsOneShotCPUAndStalePrune(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "sgm-*")
	if err != nil {
		sockDir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	}
	sockPath := filepath.Join(sockDir, "d.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer l.Close()

	var mu sync.Mutex
	callNum := 0
	showProxy := true

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/_ping":
				_, _ = w.Write([]byte("OK"))
			case "/info":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"NCPU":     4,
					"MemTotal": uint64(16) << 30,
				})
			case "/containers/json":
				mu.Lock()
				includeProxy := showProxy
				mu.Unlock()
				list := []map[string]any{
					{
						"Id":    "111122223333444455556666",
						"Names": []string{"/safeguard-worker-7"},
						"State": "running",
						"Labels": map[string]string{
							LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner,
							LabelTask:      "7",
							LabelComponent: ComponentWorker,
						},
					},
					{
						"Id":    "foreign0000111122223333",
						"Names": []string{"/unrelated"},
						"State": "running",
						"Labels": map[string]string{
							LabelManagedBy: "other",
						},
					},
				}
				if includeProxy {
					list = append(list, map[string]any{
						"Id":    "aaaabbbbccccddddeeeeffff",
						"Names": []string{"/safeguard-egress-7"},
						"State": "running",
						"Labels": map[string]string{
							LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner,
							LabelTask:      "7",
							LabelComponent: ComponentProxy,
						},
					})
				}
				_ = json.NewEncoder(w).Encode(list)
			case "/containers/111122223333444455556666/stats":
				if r.URL.Query().Get("one-shot") != "true" || r.URL.Query().Get("stream") != "false" {
					t.Errorf("unexpected stats query: %s", r.URL.RawQuery)
				}
				mu.Lock()
				n := callNum
				mu.Unlock()
				// Sample 1: total=100, sys=1000 (precpu empty -> 0%).
				// Sample 2: total=350, sys=2000 (deltaCPU=250, deltaSys=1000, online=2 -> 50%).
				total := uint64(100)
				sys := uint64(1000)
				if n >= 1 {
					total = 350
					sys = 2000
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pids_stats": map[string]any{"current": 9},
					"cpu_stats": map[string]any{
						"cpu_usage":        map[string]any{"total_usage": total},
						"system_cpu_usage": sys,
						"online_cpus":      2,
					},
					"precpu_stats": map[string]any{
						"cpu_usage":        map[string]any{"total_usage": 0},
						"system_cpu_usage": 0,
					},
					"memory_stats": map[string]any{
						"usage": 300 << 20,
						"limit": 1024 << 20,
						"stats": map[string]any{"inactive_file": 44 << 20},
					},
				})
			case "/containers/aaaabbbbccccddddeeeeffff/stats":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pids_stats": map[string]any{"current": 3},
					"cpu_stats": map[string]any{
						"cpu_usage":        map[string]any{"total_usage": 50},
						"system_cpu_usage": 1000,
						"online_cpus":      1,
					},
					"precpu_stats": map[string]any{
						"cpu_usage":        map[string]any{"total_usage": 25},
						"system_cpu_usage": 500,
					},
					"memory_stats": map[string]any{
						"usage": 40 << 20,
						"limit": 256 << 20,
						"stats": map[string]any{"cache": 8 << 20},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}),
	}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture", SocketPath: sockPath, WorkerMemoryMB: 1536})
	rs, err := NewRunnerServer("tok-metrics", "v-test", b)
	if err != nil {
		t.Fatalf("NewRunnerServer: %v", err)
	}
	ts := httptest.NewServer(rs.Handler())
	defer ts.Close()

	// Unauthenticated call must fail.
	unauth := NewClient(ts.URL, "wrong")
	if _, err := unauth.Metrics(context.Background()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unauthenticated Metrics = %v, want ErrUnauthorized", err)
	}

	cli := NewClient(ts.URL, "tok-metrics")
	m1, err := cli.Metrics(context.Background())
	if err != nil {
		t.Fatalf("first Metrics: %v", err)
	}
	if !m1.OK || !m1.Docker || m1.Version != "v-test" || m1.HostCPUCores != 4 || m1.WorkerMemoryMB != 1536 {
		t.Fatalf("unexpected m1 metadata: %+v", m1)
	}
	if m1.ManagedContainers != 2 || m1.RunningWorkers != 1 || m1.RunningProxies != 1 {
		t.Fatalf("unexpected m1 counts: %+v", m1)
	}
	if len(m1.Containers) != 2 {
		t.Fatalf("m1 containers len = %d, want 2", len(m1.Containers))
	}
	// Proxy uses precpu_stats (delta 25/500 * 1 * 100 = 5%), worker has no precpu yet (0%).
	if m1.Containers[0].Component != ComponentProxy || math.Abs(m1.Containers[0].CPUPercent-5.0) > 0.01 {
		t.Fatalf("expected proxy cpu=5%%, got %+v", m1.Containers[0])
	}
	if m1.Containers[1].Component != ComponentWorker || m1.Containers[1].CPUPercent != 0 || m1.Containers[1].MemBytes != 256<<20 {
		t.Fatalf("unexpected worker m1: %+v", m1.Containers[1])
	}

	// Second sample: remove proxy container and advance worker one-shot CPU counters.
	mu.Lock()
	callNum = 1
	showProxy = false
	mu.Unlock()

	m2, err := cli.Metrics(context.Background())
	if err != nil {
		t.Fatalf("second Metrics: %v", err)
	}
	if m2.ManagedContainers != 1 || m2.RunningWorkers != 1 || m2.RunningProxies != 0 || len(m2.Containers) != 1 {
		t.Fatalf("unexpected m2 counts: %+v", m2)
	}
	if math.Abs(m2.Containers[0].CPUPercent-50.0) > 0.01 || math.Abs(m2.TotalCPUPercent-50.0) > 0.01 {
		t.Fatalf("expected second one-shot sample cpu=50%%, got container=%+v total=%v", m2.Containers[0], m2.TotalCPUPercent)
	}
	// Proxy container ID should have been pruned from CPU history.
	if _, ok := cpuHistoryForBackend(b).get("aaaabbbbccccddddeeeeffff"); ok {
		t.Fatal("stale container sample was not pruned")
	}
}

func TestRunnerServerMetricsNonMetricsBackendAndDockerDown(t *testing.T) {
	fb := newFakeBackend()
	fb.workers["1"] = true
	rs, err := NewRunnerServer("tok", "v1", fb)
	if err != nil {
		t.Fatalf("NewRunnerServer: %v", err)
	}
	ts := httptest.NewServer(rs.Handler())
	defer ts.Close()

	cli := NewClient(ts.URL, "tok")
	m, err := cli.Metrics(context.Background())
	if err != nil {
		t.Fatalf("Metrics on fakeBackend: %v", err)
	}
	if !m.OK || !m.Docker || m.RunningWorkers != 1 || m.Version != "v1" {
		t.Fatalf("unexpected fakeBackend metrics: %+v", m)
	}

	fb.mu.Lock()
	fb.pingErr = errors.New("socket closed")
	fb.mu.Unlock()
	if _, err := cli.Metrics(context.Background()); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("expected ErrDockerUnavailable when ping fails, got %v", err)
	}
}
