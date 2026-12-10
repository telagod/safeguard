package server

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/sandbox"
)

func TestCustomPerfProcParsers(t *testing.T) {
	statRaw := `cpu  1000 100 300 5000 200 10 20 0 0 0
cpu0 500 50 150 2500 100 5 10 0 0 0`
	t1, ok := parseProcStatCPU(statRaw)
	if !ok {
		t.Fatal("parseProcStatCPU failed")
	}
	if t1.total != 6630 || t1.idle != 5200 {
		t.Fatalf("unexpected cpuTimes: %+v", t1)
	}
	t2 := cpuTimes{total: t1.total + 1000, idle: t1.idle + 250}
	pct, valid := calcCPUPercentDelta(t1, t2)
	if !valid || math.Abs(pct-75.0) > 0.01 {
		t.Fatalf("calcCPUPercentDelta = (%v, %v), want (75.0, true)", pct, valid)
	}

	l1, l5, l15, ok := parseProcLoadAvg("1.25 0.90 0.75 2/312 12345\n")
	if !ok || math.Abs(l1-1.25) > 0.001 || math.Abs(l5-0.90) > 0.001 || math.Abs(l15-0.75) > 0.001 {
		t.Fatalf("parseProcLoadAvg = (%v,%v,%v,%v)", l1, l5, l15, ok)
	}

	memRaw := `MemTotal:       16384000 kB
MemFree:         2000000 kB
MemAvailable:    8192000 kB
Buffers:          500000 kB
Cached:          3000000 kB
SwapTotal:       2097152 kB
SwapFree:        1048576 kB
`
	m, ok := parseProcMemInfo(memRaw)
	if !ok {
		t.Fatal("parseProcMemInfo failed")
	}
	if m.totalBytes != 16384000*1024 || m.availableBytes != 8192000*1024 ||
		m.swapTotalBytes != 2097152*1024 || m.swapFreeBytes != 1048576*1024 {
		t.Fatalf("unexpected mem snapshot: %+v", m)
	}

	// Fallback when MemAvailable is absent.
	noAvailRaw := `MemTotal: 1000 kB
MemFree: 100 kB
Buffers: 100 kB
Cached: 300 kB
`
	m2, ok := parseProcMemInfo(noAvailRaw)
	if !ok || m2.availableBytes != 500*1024 {
		t.Fatalf("MemAvailable fallback failed: %+v (ok=%v)", m2, ok)
	}

	if lim, used, ok := parseCgroupMemPair("4294967296\n", "1073741824\n"); !ok || lim != 4294967296 || used != 1073741824 {
		t.Fatalf("parseCgroupMemPair = (%d, %d, %v)", lim, used, ok)
	}
	if _, _, ok := parseCgroupMemPair("max\n", "100\n"); ok {
		t.Fatal("parseCgroupMemPair should reject 'max'")
	}
}

func TestCustomPerfRingBufferAndRunnerDegradation(t *testing.T) {
	stub := &stubSandboxClient{healthEr: errors.New("runner offline")}
	pm := newPerfMonitor("/", sandbox.ModeRequired, stub)

	tick := 0
	pm.sampleCPU = func() (cpuTimes, bool) {
		tick++
		return cpuTimes{total: uint64(tick * 1000), idle: uint64(tick * 600)}, true // 40% CPU
	}
	pm.sampleLoad = func() (float64, float64, float64, bool) { return 0.8, 0.7, 0.5, true }
	pm.sampleMem = func() (procMemSnapshot, bool) {
		return procMemSnapshot{totalBytes: 16 << 30, availableBytes: 8 << 30}, true
	}
	pm.sampleDisk = func(string) (uint64, uint64, uint64, float64) {
		return 100 << 30, 60 << 30, 40 << 30, 40.0
	}
	pm.sampleRSS = func() uint64 { return 64 << 20 }
	pm.sampleCores = func() int { return 8 }

	for i := 0; i < perfHistoryCap+10; i++ {
		pm.collectSample(context.Background())
	}

	snap := pm.Snapshot(context.Background())
	if len(snap.History) != perfHistoryCap {
		t.Fatalf("history len = %d, want %d", len(snap.History), perfHistoryCap)
	}
	if snap.Host.CPUCores != 8 || math.Abs(snap.Host.CPUPercent-40.0) > 0.01 {
		t.Fatalf("unexpected host CPU metrics: %+v", snap.Host)
	}
	if math.Abs(snap.Host.MemPercent-50.0) > 0.01 || snap.Host.Pressure != "normal" {
		t.Fatalf("unexpected host Mem/Pressure: %+v", snap.Host)
	}
	if snap.Runner.Reachable || snap.Runner.Error == "" {
		t.Fatalf("expected degraded runner status when runner offline, got %+v", snap.Runner)
	}
}

func TestCustomPerfMetricsEndpoint(t *testing.T) {
	pm := newPerfMonitor("/", sandbox.ModeOff, nil)
	pm.sampleCPU = func() (cpuTimes, bool) {
		return cpuTimes{total: 1000, idle: 600}, true
	}
	pm.sampleLoad = func() (float64, float64, float64, bool) { return 0.5, 0.4, 0.3, true }
	pm.sampleMem = func() (procMemSnapshot, bool) {
		return procMemSnapshot{totalBytes: 8 << 30, availableBytes: 4 << 30}, true
	}
	pm.sampleDisk = func(string) (uint64, uint64, uint64, float64) {
		return 100 << 30, 75 << 30, 25 << 30, 25.0
	}
	pm.sampleRSS = func() uint64 { return 32 << 20 }
	pm.sampleCores = func() int { return 4 }

	s := &Server{
		jwtKey:      []byte("0123456789abcdef0123456789abcdef"),
		sandboxMode: sandbox.ModeOff,
		perfMonitor: pm,
	}
	as := newWorkerAutoscaler(s, pm)
	pm.setHooks(as.Reconcile, as.PressureForHost)
	s.autoscaler = as
	h := s.Handler()

	// Unauthenticated request must be rejected with 401.
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/system/metrics", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/system/metrics = %d, want 401", unauthRec.Code)
	}

	tok, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatalf("signJWT: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/system/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated GET /api/system/metrics = %d, body=%s", rec.Code, rec.Body.String())
	}

	var decoded map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	for _, key := range []string{"timestamp_unix", "sample_interval_seconds", "host", "process", "runner", "autoscaler", "history"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing top-level JSON key %q in %v", key, decoded)
		}
	}
	hostMap, ok := decoded["host"].(map[string]any)
	if !ok || hostMap["pressure"] != "normal" || hostMap["cpu_cores"] != float64(4) {
		t.Fatalf("unexpected host payload: %v", decoded["host"])
	}
	autoMap, ok := decoded["autoscaler"].(map[string]any)
	if !ok || autoMap["mode"] != workerScaleModeAuto {
		t.Fatalf("unexpected autoscaler payload: %v", decoded["autoscaler"])
	}
	runnerMap, ok := decoded["runner"].(map[string]any)
	if !ok {
		t.Fatalf("unexpected runner payload: %v", decoded["runner"])
	}
	if containers, ok := runnerMap["containers"].([]any); !ok || containers == nil {
		t.Fatalf("runner.containers must serialize as JSON array [], got %T (%v)", runnerMap["containers"], runnerMap["containers"])
	}
	if tasks, ok := autoMap["tasks"].([]any); !ok || tasks == nil {
		t.Fatalf("autoscaler.tasks must serialize as JSON array [], got %T (%v)", autoMap["tasks"], autoMap["tasks"])
	}
	if hist, ok := decoded["history"].([]any); !ok || hist == nil {
		t.Fatalf("history must serialize as JSON array [], got %T (%v)", decoded["history"], decoded["history"])
	}

	statusBytes, err := json.Marshal(as.Status())
	if err != nil {
		t.Fatalf("marshal autoscaler Status: %v", err)
	}
	var statusMap map[string]any
	if err := json.Unmarshal(statusBytes, &statusMap); err != nil {
		t.Fatalf("unmarshal autoscaler Status: %v", err)
	}
	if tasks, ok := statusMap["tasks"].([]any); !ok || tasks == nil {
		t.Fatalf("autoscaler.Status().tasks must serialize as JSON array [], got %T (%v)", statusMap["tasks"], statusMap["tasks"])
	}
}

type countingRunnerMetricsClient struct {
	stubSandboxClient
	metricsCalls atomic.Int32
}

func (c *countingRunnerMetricsClient) Metrics(context.Context) (sandbox.RunnerMetrics, error) {
	c.metricsCalls.Add(1)
	return sandbox.RunnerMetrics{
		OK:             true,
		Docker:         true,
		RunningWorkers: 2,
		Containers:     []sandbox.ContainerMetric{},
	}, nil
}

func TestCustomPerfRunnerMetricsThrottled15s(t *testing.T) {
	client := &countingRunnerMetricsClient{}
	pm := newPerfMonitor("/", sandbox.ModeRequired, client)
	pm.sampleCPU = func() (cpuTimes, bool) { return cpuTimes{total: 1000, idle: 600}, true }
	pm.sampleLoad = func() (float64, float64, float64, bool) { return 0.5, 0.4, 0.3, true }
	pm.sampleMem = func() (procMemSnapshot, bool) {
		return procMemSnapshot{totalBytes: 8 << 30, availableBytes: 4 << 30}, true
	}
	pm.sampleDisk = func(string) (uint64, uint64, uint64, float64) { return 100 << 30, 75 << 30, 25 << 30, 25.0 }
	pm.sampleRSS = func() uint64 { return 32 << 20 }
	pm.sampleCores = func() int { return 4 }

	// Three immediate samples within 15s should only query runner Metrics() once.
	for i := 0; i < 3; i++ {
		snap := pm.collectSample(context.Background())
		if !snap.Runner.Reachable || snap.Runner.RunningWorkers != 2 {
			t.Fatalf("sample %d unexpected runner snapshot: %+v", i, snap.Runner)
		}
	}
	if got := client.metricsCalls.Load(); got != 1 {
		t.Fatalf("metricsCalls within 15s window = %d, want 1", got)
	}

	// Simulate cache older than perfRunnerRefreshInterval -> forces refresh.
	pm.sampleMu.Lock()
	pm.lastRunnerAt = time.Now().Add(-perfRunnerRefreshInterval - time.Second)
	pm.sampleMu.Unlock()

	pm.collectSample(context.Background())
	if got := client.metricsCalls.Load(); got != 2 {
		t.Fatalf("metricsCalls after cache expiry = %d, want 2", got)
	}
}
