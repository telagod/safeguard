// Package metrics samples host CPU / memory / load / disk usage and polls the
// runner's /v1/metrics for container-level telemetry, keeping a short history
// for the system monitor page and for the pressure-aware scheduler.
package metrics

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// HostSample is one host metrics point.
type HostSample struct {
	TS           int64   `json:"ts"`
	CPUPercent   float64 `json:"cpu_percent"`
	CPUEMA       float64 `json:"cpu_ema"`
	CPUCount     int     `json:"cpu_count"`
	Load1        float64 `json:"load1"`
	Load5        float64 `json:"load5"`
	Load15       float64 `json:"load15"`
	MemTotal     uint64  `json:"mem_total_bytes"`
	MemAvailable uint64  `json:"mem_available_bytes"`
	MemUsed      uint64  `json:"mem_used_bytes"`
	MemPercent   float64 `json:"mem_percent"`
	MemEMA       float64 `json:"mem_ema"`
	DiskTotal    uint64  `json:"disk_total_bytes"`
	DiskFree     uint64  `json:"disk_free_bytes"`
	DiskPercent  float64 `json:"disk_percent"`
}

// SchedulerInfo is filled by the manager.
type SchedulerInfo struct {
	Running         int      `json:"running"`
	Queued          int      `json:"queued"`
	MaxConcurrent   int      `json:"max_concurrent"`
	Mode            string   `json:"mode"`
	Paused          bool     `json:"paused"`
	PausedReason    string   `json:"paused_reason,omitempty"`
	ActiveRunIDs    []string `json:"active_run_ids,omitempty"`
	QueueRunIDs     []string `json:"queue_run_ids,omitempty"`
	CoolingProfiles []int64  `json:"cooling_profiles,omitempty"`
}

// Snapshot is the /api/system/metrics response body.
type Snapshot struct {
	Timestamp   int64          `json:"timestamp"`
	Host        HostSample     `json:"host"`
	History     []HostSample   `json:"history"`
	Runner      *RunnerView    `json:"runner,omitempty"`
	RunnerError string         `json:"runner_error,omitempty"`
	Scheduler   SchedulerInfo  `json:"scheduler"`
	Sandbox     *SandboxHealth `json:"sandbox,omitempty"`
}

// RunnerView is a trimmed copy of the runner metrics for the API.
type RunnerView struct {
	OK                bool                          `json:"ok"`
	Docker            bool                          `json:"docker"`
	Version           string                        `json:"version,omitempty"`
	HostCPUCores      int                           `json:"host_cpu_cores,omitempty"`
	HostMemTotalBytes uint64                        `json:"host_mem_total_bytes,omitempty"`
	WorkerMemoryMB    int64                         `json:"worker_memory_mb,omitempty"`
	ManagedContainers int                           `json:"managed_containers"`
	RunningWorkers    int                           `json:"running_workers"`
	RunningProxies    int                           `json:"running_proxies"`
	TotalCPUPercent   float64                       `json:"total_cpu_percent"`
	TotalMemBytes     uint64                        `json:"total_mem_bytes"`
	Containers        []prodsandbox.ContainerMetric `json:"containers"`
	UpdatedAt         int64                         `json:"updated_at"`
}

// SandboxHealth mirrors GET /v1/health.
type SandboxHealth struct {
	RunIsolation  string `json:"run_isolation,omitempty"`
	LeaseProtocol int    `json:"lease_protocol,omitempty"`
	OK            bool   `json:"ok"`
	Docker        bool   `json:"docker"`
	Workers       int    `json:"workers"`
	Version       string `json:"version,omitempty"`
}

// Monitor samples host metrics and caches runner telemetry.
type Monitor struct {
	mu       sync.RWMutex
	history  []HostSample
	maxHist  int
	interval time.Duration
	ema      float64
	memEMA   float64
	prevCPU  cpuTimes
	diskPath string // filesystem to measure for Disk* (default "/")

	runnerClient *prodsandbox.Client
	runner       *RunnerView
	runnerErr    string
	runnerAt     time.Time
	sandbox      *SandboxHealth
	schedFn      func() SchedulerInfo
	coolingFn    func() []int64

	stopOnce sync.Once
	stopCh   chan struct{}
}

type cpuTimes struct {
	total uint64
	idle  uint64
	ok    bool
}

// New builds a Monitor. runnerClient may be nil.
func New(interval time.Duration, runnerClient *prodsandbox.Client) *Monitor {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &Monitor{maxHist: 120, interval: interval, runnerClient: runnerClient, stopCh: make(chan struct{})}
}

// SetDiskPath sets the filesystem path whose usage is reported as Disk*.
// On the compose stack the host data dir is a bind mount, so measuring it
// reflects the real data disk rather than the container overlay.
func (m *Monitor) SetDiskPath(p string) {
	m.mu.Lock()
	m.diskPath = p
	m.mu.Unlock()
}

// SetSchedulerFn wires the manager's scheduler snapshot.
func (m *Monitor) SetSchedulerFn(fn func() SchedulerInfo) {
	m.mu.Lock()
	m.schedFn = fn
	m.mu.Unlock()
}

// SetCoolingFn wires the llm pool cooling profiles list.
func (m *Monitor) SetCoolingFn(fn func() []int64) {
	m.mu.Lock()
	m.coolingFn = fn
	m.mu.Unlock()
}

// Start runs the sampling loops until Stop or ctx cancellation.
func (m *Monitor) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(m.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.stopCh:
				return
			case <-t.C:
				m.sampleHost()
			}
		}
	}()
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		m.pollRunner(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.stopCh:
				return
			case <-t.C:
				m.pollRunner(ctx)
			}
		}
	}()
}

// Stop ends the loops.
func (m *Monitor) Stop() { m.stopOnce.Do(func() { close(m.stopCh) }) }

// SampleOnce takes one host sample immediately (tests).
func (m *Monitor) SampleOnce() { m.sampleHost() }

// PollRunnerOnce refreshes runner metrics immediately (tests).
func (m *Monitor) PollRunnerOnce(ctx context.Context) { m.pollRunner(ctx) }

func (m *Monitor) sampleHost() {
	m.mu.RLock()
	dp := m.diskPath
	m.mu.RUnlock()
	s := readHost(dp)
	m.mu.Lock()
	if s.CPUPercent >= 0 {
		if m.ema == 0 {
			m.ema = s.CPUPercent
		} else {
			m.ema = 0.2*s.CPUPercent + 0.8*m.ema
		}
		s.CPUEMA = m.ema
	}
	if s.MemPercent >= 0 {
		if m.memEMA == 0 {
			m.memEMA = s.MemPercent
		} else {
			m.memEMA = 0.2*s.MemPercent + 0.8*m.memEMA
		}
		s.MemEMA = m.memEMA
	}
	m.history = append(m.history, s)
	if len(m.history) > m.maxHist {
		m.history = m.history[len(m.history)-m.maxHist:]
	}
	m.mu.Unlock()
}

func (m *Monitor) pollRunner(ctx context.Context) {
	m.mu.Lock()
	c := m.runnerClient
	m.mu.Unlock()
	if c == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if rv, err := c.Metrics(pctx); err == nil {
		view := &RunnerView{
			OK: rv.OK, Docker: rv.Docker, Version: rv.Version, HostCPUCores: rv.HostCPUCores,
			HostMemTotalBytes: rv.HostMemTotalBytes, WorkerMemoryMB: rv.WorkerMemoryMB,
			ManagedContainers: rv.ManagedContainers, RunningWorkers: rv.RunningWorkers,
			RunningProxies: rv.RunningProxies, TotalCPUPercent: rv.TotalCPUPercent,
			TotalMemBytes: rv.TotalMemBytes, Containers: rv.Containers, UpdatedAt: time.Now().Unix(),
		}
		if view.Containers == nil {
			view.Containers = []prodsandbox.ContainerMetric{}
		}
		m.mu.Lock()
		m.runner = view
		m.runnerErr = ""
		m.runnerAt = time.Now()
		m.mu.Unlock()
	} else {
		m.mu.Lock()
		m.runnerErr = err.Error()
		m.mu.Unlock()
	}
	if h, err := c.Health(pctx); err == nil {
		m.mu.Lock()
		m.sandbox = &SandboxHealth{RunIsolation: h.RunIsolation, LeaseProtocol: h.LeaseProtocol, OK: h.OK, Docker: h.Docker, Workers: h.Workers, Version: h.Version}
		m.mu.Unlock()
	}
}

// Snapshot returns the latest host sample, history and runner/scheduler views.
func (m *Monitor) Snapshot() Snapshot {
	m.mu.RLock()
	var cur HostSample
	if n := len(m.history); n > 0 {
		cur = m.history[n-1]
	}
	hist := append([]HostSample(nil), m.history...)
	rv := m.runner
	rerr := m.runnerErr
	sb := m.sandbox
	schedFn := m.schedFn
	coolFn := m.coolingFn
	dp := m.diskPath
	m.mu.RUnlock()
	if len(hist) == 0 {
		cur = readHost(dp)
	}
	out := Snapshot{Timestamp: time.Now().Unix(), Host: cur, History: hist, Runner: rv, RunnerError: rerr, Sandbox: sb}
	if rv != nil && time.Since(m.runnerAt) > 60*time.Second {
		out.RunnerError = "runner metrics stale"
	}
	if schedFn != nil {
		out.Scheduler = schedFn()
	}
	if coolFn != nil {
		out.Scheduler.CoolingProfiles = coolFn()
	}
	return out
}

// OverrideHostSample injects a synthetic host sample (tests / deterministic
// scheduler simulations).
func (m *Monitor) OverrideHostSample(cpu, mem, disk float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history = append(m.history, HostSample{
		TS: time.Now().Unix(), CPUPercent: cpu, CPUEMA: cpu,
		MemPercent: mem, MemEMA: mem, DiskPercent: disk,
	})
	if len(m.history) > m.maxHist {
		m.history = m.history[len(m.history)-m.maxHist:]
	}
	m.ema = cpu
	m.memEMA = mem
}

// HostPressure returns the latest CPU and memory percentages (EMA-smoothed).
func (m *Monitor) HostPressure() (cpuPct, memPct float64) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cpuPct = m.ema
	if n := len(m.history); n > 0 {
		if cpuPct == 0 {
			cpuPct = m.history[n-1].CPUPercent
		}
	}
	if m.memEMA > 0 {
		memPct = m.memEMA
	} else if n := len(m.history); n > 0 {
		memPct = m.history[n-1].MemPercent
	}
	return cpuPct, memPct
}

// HostDiskPercent returns the latest root-filesystem usage percentage.
func (m *Monitor) HostDiskPercent() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if n := len(m.history); n > 0 {
		return m.history[n-1].DiskPercent
	}
	return 0
}

// --- /proc readers ---

// readHost uses a package-level previous CPU sample (the monitor keeps its own
// EMA but the delta reading lives in one place with a dedicated mutex).
var (
	prevMu    sync.Mutex
	prevTimes cpuTimes
)

func readHost(diskPath string) HostSample { return readHostWithPrev(diskPath) }

func readHostWithPrev(diskPath string) HostSample {
	if diskPath == "" {
		diskPath = "/"
	}
	s := HostSample{TS: time.Now().Unix(), CPUPercent: -1, MemPercent: -1, CPUCount: cpuCount()}
	if ct, ok := readCPUTimes(); ok {
		prevMu.Lock()
		prev := prevTimes
		prevTimes = ct
		prevMu.Unlock()
		if prev.ok && ct.total > prev.total && ct.idle >= prev.idle {
			dt := float64(ct.total - prev.total)
			di := float64(ct.idle - prev.idle)
			pct := (1 - di/dt) * 100
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			s.CPUPercent = pct
		}
	}
	if l1, l5, l15, ok := readLoadAvg(); ok {
		s.Load1, s.Load5, s.Load15 = l1, l5, l15
	}
	if total, avail, ok := readMemInfo(); ok {
		s.MemTotal = total
		s.MemAvailable = avail
		if total > 0 {
			s.MemUsed = total - avail
			s.MemPercent = float64(s.MemUsed) / float64(total) * 100
		}
	}
	if dt, df, ok := readDisk(diskPath); ok {
		s.DiskTotal = dt
		s.DiskFree = df
		if dt > 0 {
			s.DiskPercent = float64(dt-df) / float64(dt) * 100
		}
	}
	return s
}

func cpuCount() int {
	// /proc/cpuinfo "processor" lines.
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return 1
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "processor") {
			n++
		}
	}
	if n == 0 {
		return 1
	}
	return n
}

func readCPUTimes() (cpuTimes, bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuTimes{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)[1:]
		var vals []uint64
		for _, fld := range fields {
			v, err := strconv.ParseUint(fld, 10, 64)
			if err != nil {
				return cpuTimes{}, false
			}
			vals = append(vals, v)
		}
		if len(vals) < 4 {
			return cpuTimes{}, false
		}
		var total uint64
		for _, v := range vals {
			total += v
		}
		idle := vals[3]
		if len(vals) > 4 {
			idle += vals[4] // iowait counts as idle
		}
		return cpuTimes{total: total, idle: idle, ok: true}, true
	}
	return cpuTimes{}, false
}

func readLoadAvg() (float64, float64, float64, bool) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0, false
	}
	fields := strings.Fields(string(b))
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	a, _ := strconv.ParseFloat(fields[0], 64)
	c, _ := strconv.ParseFloat(fields[1], 64)
	d, _ := strconv.ParseFloat(fields[2], 64)
	return a, c, d, true
}

func readMemInfo() (total, avail uint64, ok bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "MemTotal:"):
			total = parseKB(line) * 1024
		case strings.HasPrefix(line, "MemAvailable:"):
			avail = parseKB(line) * 1024
		}
	}
	return total, avail, total > 0
}

func parseKB(line string) uint64 {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0
	}
	v, _ := strconv.ParseUint(fields[1], 10, 64)
	return v
}

func readDisk(path string) (total, free uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	return st.Blocks * uint64(st.Bsize), st.Bavail * uint64(st.Bsize), true
}

// FormatBytes renders a byte count for logs.
func FormatBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
