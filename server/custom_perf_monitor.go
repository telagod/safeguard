package server

import (
	"context"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/sandbox"
)

const (
	perfSampleInterval        = 5 * time.Second
	perfRunnerRefreshInterval = 15 * time.Second
	perfHistoryCap            = 60
	perfRunnerTimeout         = 3 * time.Second
	perfInitialCPUProbe       = 80 * time.Millisecond
	perfEMAAlpha              = 0.5 // 3-sample EMA (~ 2/(N+1))
)

// HostMetrics captures OS-level CPU, load, memory, swap, disk, and cgroup bounds.
type HostMetrics struct {
	CPUCores            int     `json:"cpu_cores"`
	CPUPercent          float64 `json:"cpu_percent"`
	CPUEMA              float64 `json:"cpu_ema"`
	Load1               float64 `json:"load1"`
	Load5               float64 `json:"load5"`
	Load15              float64 `json:"load15"`
	MemTotalBytes       uint64  `json:"mem_total_bytes"`
	MemAvailableBytes   uint64  `json:"mem_available_bytes"`
	MemUsedBytes        uint64  `json:"mem_used_bytes"`
	MemPercent          float64 `json:"mem_percent"`
	MemEMA              float64 `json:"mem_ema"`
	CgroupMemLimitBytes uint64  `json:"cgroup_mem_limit_bytes,omitempty"`
	CgroupMemUsedBytes  uint64  `json:"cgroup_mem_used_bytes,omitempty"`
	CgroupMemPercent    float64 `json:"cgroup_mem_percent,omitempty"`
	SwapTotalBytes      uint64  `json:"swap_total_bytes"`
	SwapUsedBytes       uint64  `json:"swap_used_bytes"`
	DiskPath            string  `json:"disk_path"`
	DiskTotalBytes      uint64  `json:"disk_total_bytes"`
	DiskFreeBytes       uint64  `json:"disk_free_bytes"`
	DiskUsedBytes       uint64  `json:"disk_used_bytes"`
	DiskPercent         float64 `json:"disk_percent"`
	Pressure            string  `json:"pressure"`
}

// ProcessMetrics captures Go process telemetry for the safeguard panel server.
type ProcessMetrics struct {
	UptimeSeconds  int64  `json:"uptime_seconds"`
	Goroutines     int    `json:"goroutines"`
	HeapAllocBytes uint64 `json:"heap_alloc_bytes"`
	HeapSysBytes   uint64 `json:"heap_sys_bytes"`
	RSSBytes       uint64 `json:"rss_bytes,omitempty"`
}

// RunnerPerfStatus captures safeguard-runner reachability and managed container stats.
type RunnerPerfStatus struct {
	SandboxMode       string                    `json:"sandbox_mode"`
	Reachable         bool                      `json:"reachable"`
	Docker            bool                      `json:"docker"`
	Error             string                    `json:"error,omitempty"`
	WorkerMemoryMB    int64                     `json:"worker_memory_mb,omitempty"`
	ManagedContainers int                       `json:"managed_containers"`
	RunningWorkers    int                       `json:"running_workers"`
	RunningProxies    int                       `json:"running_proxies"`
	TotalCPUPercent   float64                   `json:"total_cpu_percent"`
	TotalMemBytes     uint64                    `json:"total_mem_bytes"`
	Containers        []sandbox.ContainerMetric `json:"containers"`
}

// TaskAutoscalerStatus describes autoscaling telemetry for one running task.
type TaskAutoscalerStatus struct {
	Budget           *taskBudgetStatus `json:"budget,omitempty"`
	TaskID           string            `json:"task_id"`
	TaskName         string            `json:"task_name"`
	DesiredWorkers   int               `json:"desired_workers"`
	ActiveWorkers    int               `json:"active_workers"`
	BusyWorkers      int               `json:"busy_workers"`
	LLMCap           int               `json:"llm_cap"`
	ServerCap        int               `json:"server_cap"`
	RateLimitBackoff int               `json:"rate_limit_backoff"`
	EffectiveRPS     float64           `json:"effective_rps"`
	EffectiveRPM     float64           `json:"effective_rpm"`
	ProfileCount     int               `json:"profile_count"`
	Rotating         bool              `json:"rotating"`
	Reason           string            `json:"reason"`
}

// AutoscalerStatus summarizes dynamic worker autoscaling state across the server.
type AutoscalerStatus struct {
	DispatchLimit       int                    `json:"dispatch_limit"`
	DispatchHeld        int                    `json:"dispatch_held"`
	DispatchBlockReason string                 `json:"dispatch_block_reason,omitempty"`
	Mode                string                 `json:"mode"`
	FixedWorkers        int                    `json:"fixed_workers"`
	MinWorkers          int                    `json:"min_workers"`
	MaxWorkers          int                    `json:"max_workers"`
	CPUHighPercent      int                    `json:"cpu_high_percent"`
	MemHighPercent      int                    `json:"mem_high_percent"`
	Pressure            string                 `json:"pressure"`
	ActiveTasks         int                    `json:"active_tasks"`
	TotalActiveWorkers  int                    `json:"total_active_workers"`
	TotalBusyWorkers    int                    `json:"total_busy_workers"`
	TotalDesiredWorkers int                    `json:"total_desired_workers"`
	RateLimitedProfiles int                    `json:"rate_limited_profiles"`
	Tasks               []TaskAutoscalerStatus `json:"tasks"`
}

// PerfHistoryPoint is one time-series sample kept in the monitor ring buffer.
type PerfHistoryPoint struct {
	TimestampUnix       int64   `json:"timestamp_unix"`
	CPUPercent          float64 `json:"cpu_percent"`
	MemPercent          float64 `json:"mem_percent"`
	DiskPercent         float64 `json:"disk_percent"`
	Load1               float64 `json:"load1"`
	ActiveWorkers       int     `json:"active_workers"`
	DesiredWorkersTotal int     `json:"desired_workers_total"`
	RunnerCPUPercent    float64 `json:"runner_cpu_percent"`
	RunnerMemMB         float64 `json:"runner_mem_mb"`
}

// SystemMetricsSnapshot is the response payload for GET /api/system/metrics.
type SystemMetricsSnapshot struct {
	TimestampUnix         int64              `json:"timestamp_unix"`
	SampleIntervalSeconds int                `json:"sample_interval_seconds"`
	Host                  HostMetrics        `json:"host"`
	Process               ProcessMetrics     `json:"process"`
	Runner                RunnerPerfStatus   `json:"runner"`
	Autoscaler            AutoscalerStatus   `json:"autoscaler"`
	History               []PerfHistoryPoint `json:"history"`
}

type sandboxMetricsClient interface {
	Metrics(ctx context.Context) (sandbox.RunnerMetrics, error)
}

type perfMonitor struct {
	startedAt     time.Time
	diskPath      string
	sandboxMode   string
	sandboxClient SandboxClient

	sampleCPU   func() (cpuTimes, bool)
	sampleLoad  func() (float64, float64, float64, bool)
	sampleMem   func() (procMemSnapshot, bool)
	sampleDisk  func(string) (uint64, uint64, uint64, float64)
	sampleRSS   func() uint64
	sampleCores func() int

	mu             sync.RWMutex
	sampleMu       sync.Mutex // serializes collectSample so prevCPU / EMA / history remain monotonic
	hasSample      bool
	incompleteHost bool
	hasPrevCPU     bool
	prevCPU        cpuTimes
	lastRunner     RunnerPerfStatus
	lastRunnerAt   time.Time
	cpuEMA         float64
	memEMA         float64
	hasEMA         bool
	latest         SystemMetricsSnapshot
	history        []PerfHistoryPoint
	onSample       func() AutoscalerStatus
	pressureLookup func(HostMetrics) string
}

func newPerfMonitor(diskPath, sandboxMode string, client SandboxClient) *perfMonitor {
	if strings.TrimSpace(diskPath) == "" {
		diskPath = "/"
	}
	return &perfMonitor{
		startedAt:     time.Now(),
		diskPath:      diskPath,
		sandboxMode:   sandboxMode,
		sandboxClient: client,
		sampleCPU:     readHostCPUTimes,
		sampleLoad:    readHostLoadAvg,
		sampleMem:     readHostMemInfo,
		sampleDisk:    readDiskUsage,
		sampleRSS:     readProcessRSSBytes,
		sampleCores:   hostCPUCores,
		history:       make([]PerfHistoryPoint, 0, perfHistoryCap),
	}
}

func (pm *perfMonitor) setHooks(onSample func() AutoscalerStatus, pressureLookup func(HostMetrics) string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.onSample = onSample
	pm.pressureLookup = pressureLookup
}

func (pm *perfMonitor) Start(ctx context.Context) {
	if pm == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		pm.collectSample(ctx)
		ticker := time.NewTicker(perfSampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pm.collectSample(ctx)
			}
		}
	}()
}

func roundMetricPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		v = 100
	}
	return math.Round(v*100) / 100
}

func roundMetric2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func calcCPUPercentDelta(prev, cur cpuTimes) (float64, bool) {
	if cur.total <= prev.total || cur.idle < prev.idle {
		return 0, false
	}
	totalDelta := cur.total - prev.total
	idleDelta := cur.idle - prev.idle
	if totalDelta == 0 {
		return 0, false
	}
	if idleDelta > totalDelta {
		idleDelta = totalDelta
	}
	busy := float64(totalDelta - idleDelta)
	return roundMetricPct((busy / float64(totalDelta)) * 100.0), true
}

func (pm *perfMonitor) resolveDiskPath() string {
	if _, err := os.Stat(pm.diskPath); err == nil {
		return pm.diskPath
	}
	return "/"
}

func (pm *perfMonitor) collectRunnerStatus(ctx context.Context) RunnerPerfStatus {
	st := RunnerPerfStatus{
		SandboxMode: pm.sandboxMode,
		Containers:  []sandbox.ContainerMetric{},
	}
	if pm.sandboxMode != sandbox.ModeRequired {
		return st
	}
	if pm.sandboxClient == nil {
		st.Error = "runner client unavailable"
		return st
	}
	rctx, cancel := context.WithTimeout(ctx, perfRunnerTimeout)
	defer cancel()
	if mc, ok := pm.sandboxClient.(sandboxMetricsClient); ok {
		rm, err := mc.Metrics(rctx)
		if err != nil {
			st.Error = err.Error()
			return st
		}
		st.Reachable = rm.OK
		st.Docker = rm.Docker
		st.WorkerMemoryMB = rm.WorkerMemoryMB
		st.ManagedContainers = rm.ManagedContainers
		st.RunningWorkers = rm.RunningWorkers
		st.RunningProxies = rm.RunningProxies
		st.TotalCPUPercent = roundMetric2(rm.TotalCPUPercent)
		st.TotalMemBytes = rm.TotalMemBytes
		if len(rm.Containers) > 0 {
			st.Containers = append(make([]sandbox.ContainerMetric, 0, len(rm.Containers)), rm.Containers...)
		}
		return st
	}
	h, err := pm.sandboxClient.Health(rctx)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Reachable = h.OK
	st.Docker = h.Docker
	st.RunningWorkers = h.Workers
	st.ManagedContainers = h.Workers
	return st
}

func (pm *perfMonitor) collectSample(ctx context.Context) SystemMetricsSnapshot {
	pm.sampleMu.Lock()
	defer pm.sampleMu.Unlock()

	now := time.Now()
	nowUnix := now.Unix()

	cores := pm.sampleCores()
	if cores <= 0 {
		cores = 1
	}

	var cpuPct float64
	var cpuValid bool
	if curCPU, ok := pm.sampleCPU(); ok {
		if !pm.hasPrevCPU {
			// Brief initial delta so the very first snapshot is populated immediately.
			if !sleepCtx(ctx, perfInitialCPUProbe) {
				if cur2, ok2 := pm.sampleCPU(); ok2 {
					if p, valid := calcCPUPercentDelta(curCPU, cur2); valid {
						cpuPct = p
						cpuValid = true
					}
					curCPU = cur2
				}
			}
			pm.hasPrevCPU = true
		} else if p, valid := calcCPUPercentDelta(pm.prevCPU, curCPU); valid {
			cpuPct = p
			cpuValid = true
		}
		pm.prevCPU = curCPU
	}

	l1, l5, l15, _ := pm.sampleLoad()
	memSnap, hasMem := pm.sampleMem()
	var memUsedBytes uint64
	var memPct, cgMemPct float64
	if hasMem && memSnap.totalBytes > 0 {
		if memSnap.totalBytes > memSnap.availableBytes {
			memUsedBytes = memSnap.totalBytes - memSnap.availableBytes
		}
		memPct = roundMetricPct((float64(memUsedBytes) / float64(memSnap.totalBytes)) * 100.0)
	}
	if memSnap.cgroupLimit > 0 {
		cgMemPct = roundMetricPct((float64(memSnap.cgroupUsed) / float64(memSnap.cgroupLimit)) * 100.0)
	}

	var swapUsed uint64
	if memSnap.swapTotalBytes > memSnap.swapFreeBytes {
		swapUsed = memSnap.swapTotalBytes - memSnap.swapFreeBytes
	}

	dPath := pm.resolveDiskPath()
	dTotal, dFree, dUsed, dPct := pm.sampleDisk(dPath)

	pm.mu.RLock()
	prevHasEMA := pm.hasEMA
	prevCPUEMA := pm.cpuEMA
	prevMemEMA := pm.memEMA
	onSample := pm.onSample
	pressureLookup := pm.pressureLookup
	pm.mu.RUnlock()

	effMemForEMA := max(memPct, cgMemPct)
	var nextCPUEMA, nextMemEMA float64
	if !prevHasEMA {
		nextCPUEMA = cpuPct
		nextMemEMA = effMemForEMA
	} else {
		nextCPUEMA = roundMetric2(perfEMAAlpha*cpuPct + (1-perfEMAAlpha)*prevCPUEMA)
		nextMemEMA = roundMetric2(perfEMAAlpha*effMemForEMA + (1-perfEMAAlpha)*prevMemEMA)
	}

	host := HostMetrics{
		CPUCores:            cores,
		CPUPercent:          cpuPct,
		CPUEMA:              nextCPUEMA,
		Load1:               roundMetric2(l1),
		Load5:               roundMetric2(l5),
		Load15:              roundMetric2(l15),
		MemTotalBytes:       memSnap.totalBytes,
		MemAvailableBytes:   memSnap.availableBytes,
		MemUsedBytes:        memUsedBytes,
		MemPercent:          memPct,
		MemEMA:              nextMemEMA,
		CgroupMemLimitBytes: memSnap.cgroupLimit,
		CgroupMemUsedBytes:  memSnap.cgroupUsed,
		CgroupMemPercent:    cgMemPct,
		SwapTotalBytes:      memSnap.swapTotalBytes,
		SwapUsedBytes:       swapUsed,
		DiskPath:            dPath,
		DiskTotalBytes:      dTotal,
		DiskFreeBytes:       dFree,
		DiskUsedBytes:       dUsed,
		DiskPercent:         dPct,
		Pressure:            "normal",
	}
	if pressureLookup != nil {
		host.Pressure = pressureLookup(host)
	} else {
		host.Pressure = defaultHostPressure(host, 80, 85)
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	proc := ProcessMetrics{
		UptimeSeconds:  max(int64(0), int64(now.Sub(pm.startedAt).Seconds())),
		Goroutines:     runtime.NumGoroutine(),
		HeapAllocBytes: ms.HeapAlloc,
		HeapSysBytes:   ms.HeapSys,
		RSSBytes:       pm.sampleRSS(),
	}

	var runner RunnerPerfStatus
	if pm.lastRunnerAt.IsZero() || now.Sub(pm.lastRunnerAt) >= perfRunnerRefreshInterval {
		runner = pm.collectRunnerStatus(ctx)
		pm.lastRunner = runner
		pm.lastRunnerAt = now
	} else {
		runner = pm.lastRunner
	}

	// Publish host metrics before calling onSample so autoscaler sees the fresh host state.
	pm.mu.Lock()
	pm.hasEMA = true
	pm.cpuEMA = nextCPUEMA
	pm.memEMA = nextMemEMA
	pm.latest.TimestampUnix = nowUnix
	pm.latest.SampleIntervalSeconds = int(perfSampleInterval.Seconds())
	pm.latest.Host = host
	pm.latest.Process = proc
	pm.latest.Runner = runner
	// On Linux a failed probe must not look like a genuinely idle machine.
	// Other platforms deliberately lack these probes (custom_perf_other.go).
	pm.incompleteHost = runtime.GOOS == "linux" && (!cpuValid || !hasMem || memSnap.totalBytes == 0 || dTotal == 0)
	pm.hasSample = true
	pm.mu.Unlock()

	autoStatus := AutoscalerStatus{
		Mode:     "fixed",
		Pressure: host.Pressure,
		Tasks:    []TaskAutoscalerStatus{},
	}
	if onSample != nil {
		autoStatus = onSample()
	}

	pt := PerfHistoryPoint{
		TimestampUnix:       nowUnix,
		CPUPercent:          cpuPct,
		MemPercent:          effMemForEMA,
		DiskPercent:         dPct,
		Load1:               host.Load1,
		ActiveWorkers:       autoStatus.TotalActiveWorkers,
		DesiredWorkersTotal: autoStatus.TotalDesiredWorkers,
		RunnerCPUPercent:    runner.TotalCPUPercent,
		RunnerMemMB:         roundMetric2(float64(runner.TotalMemBytes) / (1024 * 1024)),
	}

	pm.mu.Lock()
	if len(pm.history) >= perfHistoryCap {
		copy(pm.history, pm.history[1:])
		pm.history[len(pm.history)-1] = pt
	} else {
		pm.history = append(pm.history, pt)
	}
	pm.latest.Autoscaler = autoStatus
	snap := cloneSystemMetricsSnapshot(pm.latest, pm.history)
	pm.mu.Unlock()
	return snap
}

func defaultHostPressure(h HostMetrics, cpuHigh, memHigh int) string {
	cpuH := float64(cpuHigh)
	memH := float64(memHigh)
	cpuWarn := math.Max(20, cpuH-15)
	memWarn := math.Max(20, memH-12)
	cpuCrit := math.Min(98, cpuH+10)
	memCrit := math.Min(95, memH+7)

	effMem := max(h.MemEMA, h.MemPercent, h.CgroupMemPercent)
	effCPU := max(h.CPUEMA, h.CPUPercent)
	if h.CgroupMemLimitBytes > 0 && h.CgroupMemUsedBytes >= h.CgroupMemLimitBytes {
		return "critical"
	}
	availMB := h.MemAvailableBytes / (1 << 20)
	if h.CgroupMemLimitBytes > 0 && h.CgroupMemLimitBytes >= h.CgroupMemUsedBytes {
		cgAvailMB := (h.CgroupMemLimitBytes - h.CgroupMemUsedBytes) / (1 << 20)
		if h.MemTotalBytes == 0 || cgAvailMB < availMB {
			availMB = cgAvailMB
		}
	}
	loadRatio := 0.0
	if h.CPUCores > 0 {
		loadRatio = h.Load1 / float64(h.CPUCores)
	}

	if effCPU >= cpuCrit || effMem >= memCrit || h.DiskPercent >= 95 || (h.MemTotalBytes > 0 && availMB < 512) {
		return "critical"
	}
	if effCPU >= cpuH || effMem >= memH || loadRatio >= 1.25 {
		return "high"
	}
	if effCPU >= cpuWarn || effMem >= memWarn || loadRatio >= 0.90 {
		return "elevated"
	}
	return "normal"
}

func cloneSystemMetricsSnapshot(base SystemMetricsSnapshot, history []PerfHistoryPoint) SystemMetricsSnapshot {
	out := base
	out.Runner.Containers = append(make([]sandbox.ContainerMetric, 0, len(base.Runner.Containers)), base.Runner.Containers...)
	out.Autoscaler.Tasks = append(make([]TaskAutoscalerStatus, 0, len(base.Autoscaler.Tasks)), base.Autoscaler.Tasks...)
	out.History = append(make([]PerfHistoryPoint, 0, len(history)), history...)
	return out
}

func (pm *perfMonitor) LatestHost() (HostMetrics, bool) {
	if pm == nil {
		return HostMetrics{}, false
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.latest.Host, pm.hasSample
}

// Read the timestamp, health and measurements atomically. An old snapshot
// cannot keep authorizing new work if the sampler becomes unresponsive.
func (pm *perfMonitor) admissionHost(now time.Time) (HostMetrics, time.Time, string) {
	if pm == nil {
		return HostMetrics{}, time.Time{}, "telemetry_missing"
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	at := time.Unix(pm.latest.TimestampUnix, 0)
	if !pm.hasSample || pm.latest.TimestampUnix <= 0 {
		return HostMetrics{}, time.Time{}, "telemetry_missing"
	}
	if at.After(now) || now.Sub(at) > 3*perfSampleInterval {
		return HostMetrics{}, at, "telemetry_stale"
	}
	h := pm.latest.Host
	if pm.incompleteHost || h.CPUCores <= 0 || h.MemAvailableBytes > h.MemTotalBytes || (runtime.GOOS == "linux" && h.MemTotalBytes == 0) {
		return HostMetrics{}, at, "telemetry_incomplete"
	}
	for _, v := range []float64{h.CPUPercent, h.CPUEMA, h.MemPercent, h.MemEMA, h.CgroupMemPercent, h.DiskPercent} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
			return HostMetrics{}, at, "telemetry_invalid"
		}
	}
	return h, at, ""
}

func (pm *perfMonitor) Snapshot(ctx context.Context) SystemMetricsSnapshot {
	if pm == nil {
		return SystemMetricsSnapshot{
			TimestampUnix:         time.Now().Unix(),
			SampleIntervalSeconds: int(perfSampleInterval.Seconds()),
			Runner:                RunnerPerfStatus{Containers: []sandbox.ContainerMetric{}},
			Autoscaler:            AutoscalerStatus{Tasks: []TaskAutoscalerStatus{}},
			History:               []PerfHistoryPoint{},
		}
	}
	pm.mu.RLock()
	ready := pm.hasSample
	snap := cloneSystemMetricsSnapshot(pm.latest, pm.history)
	pm.mu.RUnlock()
	if !ready {
		return pm.collectSample(ctx)
	}
	return snap
}
