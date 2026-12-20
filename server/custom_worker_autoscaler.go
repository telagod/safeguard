package server

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

const (
	settingWorkerScaleMode   = db.DispatchModeKey
	settingWorkerAutoMin     = db.DispatchMinKey
	settingWorkerAutoMax     = db.DispatchMaxKey
	settingWorkerAutoCPUHigh = db.DispatchCPUKey
	settingWorkerAutoMemHigh = db.DispatchMemKey

	workerScaleModeAuto  = "auto"
	workerScaleModeFixed = "fixed"

	defaultWorkerAutoMin     = 1
	defaultWorkerAutoMax     = 8
	defaultWorkerAutoCPUHigh = 80
	defaultWorkerAutoMemHigh = 85

	maxWorkerLimitCap          = 128
	autoscalerScaleUpWait      = 15 * time.Second
	autoscalerBurstScaleUpWait = 8 * time.Second
	autoscalerBackoffDecay     = 60 * time.Second
	workerPoolReconcileTick    = 2 * time.Second
	workerIdlePollInterval     = 3 * time.Second
)

var rateLimitErrorPattern = regexp.MustCompile(`(?i)(?:status\s*429\b|\bhttp\s*429\b|too many requests|rate[_\s-]*limit|ratelimit|\b(?:rpm|tpm)\b|requests?\s+per\s+(?:minute|second)|tokens?\s+per\s+(?:minute|second))`)

// WorkerScaleConfig stores global worker scaling settings persisted in DB settings.
type WorkerScaleConfig struct {
	Mode           string `json:"worker_scale_mode"`
	MinWorkers     int    `json:"worker_auto_min"`
	MaxWorkers     int    `json:"worker_auto_max"`
	CPUHighPercent int    `json:"worker_auto_cpu_high"`
	MemHighPercent int    `json:"worker_auto_mem_high"`
}

func defaultWorkerScaleConfig() WorkerScaleConfig {
	return WorkerScaleConfig{
		Mode:           workerScaleModeAuto,
		MinWorkers:     defaultWorkerAutoMin,
		MaxWorkers:     defaultWorkerAutoMax,
		CPUHighPercent: defaultWorkerAutoCPUHigh,
		MemHighPercent: defaultWorkerAutoMemHigh,
	}
}

func validateWorkerScaleConfig(cfg WorkerScaleConfig) (WorkerScaleConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = workerScaleModeAuto
	}
	if mode != workerScaleModeAuto && mode != workerScaleModeFixed {
		return WorkerScaleConfig{}, fmt.Errorf("worker_scale_mode must be %q or %q", workerScaleModeAuto, workerScaleModeFixed)
	}
	if cfg.MinWorkers < 1 || cfg.MinWorkers > maxWorkerLimitCap {
		return WorkerScaleConfig{}, fmt.Errorf("worker_auto_min must be between 1 and %d", maxWorkerLimitCap)
	}
	if cfg.MaxWorkers < cfg.MinWorkers || cfg.MaxWorkers > maxWorkerLimitCap {
		return WorkerScaleConfig{}, fmt.Errorf("worker_auto_max must be between worker_auto_min (%d) and %d", cfg.MinWorkers, maxWorkerLimitCap)
	}
	if cfg.CPUHighPercent < 40 || cfg.CPUHighPercent > 98 {
		return WorkerScaleConfig{}, fmt.Errorf("worker_auto_cpu_high must be between 40 and 98")
	}
	if cfg.MemHighPercent < 40 || cfg.MemHighPercent > 98 {
		return WorkerScaleConfig{}, fmt.Errorf("worker_auto_mem_high must be between 40 and 98")
	}
	cfg.Mode = mode
	return cfg, nil
}

// A live manager never falls back to the more permissive defaults on error.
func (m *Manager) WorkerScaleConfig() WorkerScaleConfig {
	if m == nil || m.pg == nil {
		return defaultWorkerScaleConfig()
	}
	settings, _ := m.dispatchSettings(context.Background())
	return settings.WorkerScaleConfig
}

func (m *Manager) SetWorkerScaleConfig(cfg WorkerScaleConfig) error {
	norm, err := validateWorkerScaleConfig(cfg)
	if err != nil {
		return err
	}
	return m.updateDispatchSettings(context.Background(), dispatchSettingsPatch{
		WorkerScaleMode: &norm.Mode,
		WorkerAutoMin:   &norm.MinWorkers, WorkerAutoMax: &norm.MaxWorkers,
		WorkerAutoCPUHigh: &norm.CPUHighPercent, WorkerAutoMemHigh: &norm.MemHighPercent,
	})
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	if err == context.Canceled || err == context.DeadlineExceeded {
		return false
	}
	msg := err.Error()
	if agent.IsQuotaExhaustedMessage(msg) {
		return false
	}
	return rateLimitErrorPattern.MatchString(msg)
}

type profileBackoffState struct {
	level           int
	lastRateLimitAt time.Time
	lastRecoveryAt  time.Time
}

type taskScaleState struct {
	desired      int
	lastScaledAt time.Time
}

type autoscalerProfile struct {
	ID            int64
	RatePerSecond float64
	RatePerMinute float64
}

type taskProfileResolution struct {
	profiles       []autoscalerProfile
	rotating       bool
	chainExhausted bool
}

type workerAutoscaler struct {
	s        *Server
	perf     *perfMonitor
	now      func() time.Time
	demandFn func(*Task) (int, bool)

	mu                  sync.RWMutex
	profileBackoff      map[int64]*profileBackoffState
	taskStates          map[string]*taskScaleState
	taskDecisions       map[string]TaskAutoscalerStatus
	lastStatus          AutoscalerStatus
	admissionConfig     WorkerScaleConfig
	dispatchHeld        int
	pressureStopped     bool
	healthySince        time.Time
	lastHealthy         time.Time
	dispatchBlockReason string
}

func newWorkerAutoscaler(s *Server, perf *perfMonitor) *workerAutoscaler {
	return &workerAutoscaler{
		s:              s,
		perf:           perf,
		now:            time.Now,
		profileBackoff: map[int64]*profileBackoffState{},
		taskStates:     map[string]*taskScaleState{},
		taskDecisions:  map[string]TaskAutoscalerStatus{},
		lastStatus: AutoscalerStatus{
			Mode:           workerScaleModeAuto,
			FixedWorkers:   defaultWorkers,
			MinWorkers:     defaultWorkerAutoMin,
			MaxWorkers:     defaultWorkerAutoMax,
			CPUHighPercent: defaultWorkerAutoCPUHigh,
			MemHighPercent: defaultWorkerAutoMemHigh,
			Pressure:       "normal",
			Tasks:          []TaskAutoscalerStatus{},
		},
	}
}

func (a *workerAutoscaler) PressureForHost(h HostMetrics) string {
	cfg := defaultWorkerScaleConfig()
	if a != nil && a.s != nil && a.s.m != nil {
		cfg = a.s.m.WorkerScaleConfig()
		if cfg.MaxWorkers == 0 {
			return "unknown"
		}
	}
	return defaultHostPressure(h, cfg.CPUHighPercent, cfg.MemHighPercent)
}

// NoteLLMCall updates rate-limit backoff state from an LLM provider result.
func (a *workerAutoscaler) NoteLLMCall(profileID int64, err error) {
	if a == nil {
		return
	}
	now := a.now()
	changed := false
	a.mu.Lock()
	if err != nil {
		if isRateLimitError(err) {
			st := a.profileBackoff[profileID]
			if st == nil {
				st = &profileBackoffState{}
				a.profileBackoff[profileID] = st
			}
			if st.level < 2 {
				st.level++
				changed = true
			}
			st.lastRateLimitAt = now
			st.lastRecoveryAt = now
		}
	} else {
		if st := a.profileBackoff[profileID]; st != nil && st.level > 0 {
			if now.Sub(st.lastRateLimitAt) >= autoscalerBackoffDecay && now.Sub(st.lastRecoveryAt) >= autoscalerBackoffDecay {
				st.level--
				st.lastRecoveryAt = now
				changed = true
				if st.level == 0 {
					delete(a.profileBackoff, profileID)
				}
			}
		}
	}
	a.mu.Unlock()
	if changed {
		a.Reconcile()
	}
}

func (a *workerAutoscaler) backoffLevelForLocked(profileID int64, now time.Time) int {
	st := a.profileBackoff[profileID]
	if st == nil || st.level <= 0 {
		return 0
	}
	// Decay stale rate-limit flags even while idle.
	elapsed := now.Sub(st.lastRateLimitAt)
	if elapsed >= 2*autoscalerBackoffDecay {
		delete(a.profileBackoff, profileID)
		return 0
	}
	if elapsed >= autoscalerBackoffDecay && st.level > 1 && now.Sub(st.lastRecoveryAt) >= autoscalerBackoffDecay {
		st.level--
		st.lastRecoveryAt = now
	}
	return st.level
}

func (a *workerAutoscaler) activeBackoffProfileCountLocked(now time.Time) int {
	count := 0
	for id, st := range a.profileBackoff {
		if st == nil || st.level <= 0 {
			delete(a.profileBackoff, id)
			continue
		}
		if now.Sub(st.lastRateLimitAt) >= 2*autoscalerBackoffDecay {
			delete(a.profileBackoff, id)
			continue
		}
		count++
	}
	return count
}

func (a *workerAutoscaler) activeBackoffProfileCount(now time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.activeBackoffProfileCountLocked(now)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func effectiveProfileRPM(p autoscalerProfile) (effRPS float64, effRPM float64, limited bool) {
	if p.RatePerSecond <= 0 && p.RatePerMinute <= 0 {
		return 0, 0, false
	}
	switch {
	case p.RatePerSecond > 0 && p.RatePerMinute > 0:
		effRPM = math.Min(p.RatePerSecond*60.0, p.RatePerMinute)
	case p.RatePerSecond > 0:
		effRPM = p.RatePerSecond * 60.0
	default:
		effRPM = p.RatePerMinute
	}
	return effRPM / 60.0, effRPM, true
}

func (a *workerAutoscaler) computeTaskLLMCap(
	res taskProfileResolution,
	sharingCount map[int64]int,
	cfg WorkerScaleConfig,
	breakerOpen map[int64]bool,
	now time.Time,
) (llmCap int, backoff int, effRPS float64, effRPM float64, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.computeTaskLLMCapLocked(res, sharingCount, cfg, breakerOpen, now)
}

func (a *workerAutoscaler) computeTaskLLMCapLocked(
	res taskProfileResolution,
	sharingCount map[int64]int,
	cfg WorkerScaleConfig,
	breakerOpen map[int64]bool,
	now time.Time,
) (llmCap int, backoff int, effRPS float64, effRPM float64, reason string) {
	if res.chainExhausted {
		return cfg.MinWorkers, 0, 0, 0, "LLM chain exhausted"
	}
	if len(res.profiles) == 0 {
		// No profile rows loaded (e.g. env-only LLM); check backoff under id 0.
		b := a.backoffLevelForLocked(0, now)
		if b >= 2 {
			return cfg.MinWorkers, b, 0, 0, "LLM 429 backoff (level 2)"
		}
		if b == 1 {
			return max(cfg.MinWorkers, cfg.MaxWorkers/2), b, 0, 0, "LLM 429 backoff (level 1)"
		}
		return cfg.MaxWorkers, 0, 0, 0, "LLM rate limit unset (server-governed)"
	}

	usable := make([]autoscalerProfile, 0, len(res.profiles))
	for _, p := range res.profiles {
		if !breakerOpen[p.ID] {
			usable = append(usable, p)
		}
	}
	if len(usable) == 0 {
		return cfg.MinWorkers, 2, 0, 0, "LLM circuit breaker open"
	}

	var capSum float64
	unlimitedCount := 0
	maxBackoff := 0
	for _, p := range usable {
		if b := a.backoffLevelForLocked(p.ID, now); b > maxBackoff {
			maxBackoff = b
		}
		_, pRPM, limited := effectiveProfileRPM(p)
		if !limited {
			unlimitedCount++
			capSum += float64(cfg.MaxWorkers)
			continue
		}
		shares := max(1, sharingCount[p.ID])
		taskRPM := pRPM / float64(shares)
		effRPM += taskRPM
		effRPS += taskRPM / 60.0
		// Little's Law for ~10s avg turn cycle with 20% headroom for planner/judge calls.
		capSum += (taskRPM * 0.80) / 6.0
	}

	llmCap = clampInt(int(math.Floor(capSum)), cfg.MinWorkers, cfg.MaxWorkers)
	effRPS = roundMetric2(effRPS)
	effRPM = roundMetric2(effRPM)

	if unlimitedCount == len(usable) {
		reason = "LLM rate limit unset (server-governed)"
	} else if res.rotating && len(usable) > 1 {
		reason = fmt.Sprintf("LLM rotation %d profiles (%.1f RPM)", len(usable), effRPM)
	} else {
		reason = fmt.Sprintf("LLM rate limit %.1f RPM", effRPM)
	}

	if maxBackoff >= 2 {
		llmCap = cfg.MinWorkers
		reason = fmt.Sprintf("LLM 429 backoff (level %d)", maxBackoff)
	} else if maxBackoff == 1 {
		llmCap = max(cfg.MinWorkers, llmCap/2)
		reason += " · 429 backoff (-50%)"
	}
	return llmCap, maxBackoff, effRPS, effRPM, reason
}

func computeServerCap(host HostMetrics, hasSample bool, activeTasks int, cfg WorkerScaleConfig) (serverCap int, pressure string, reason string) {
	runningTasks := max(1, activeTasks)
	cores := host.CPUCores
	if cores <= 0 {
		cores = hostCPUCores()
	}
	cpuSlots := max(cfg.MinWorkers, (cores*2)/runningTasks)
	memSlots := cfg.MaxWorkers
	if hasSample && host.MemTotalBytes > 0 {
		availMB := host.MemAvailableBytes / (1 << 20)
		if host.CgroupMemLimitBytes > 0 && host.CgroupMemLimitBytes >= host.CgroupMemUsedBytes {
			cgAvailMB := (host.CgroupMemLimitBytes - host.CgroupMemUsedBytes) / (1 << 20)
			if cgAvailMB < availMB {
				availMB = cgAvailMB
			}
		}
		memSlots = max(cfg.MinWorkers, int(availMB/256)/runningTasks)
	}
	base := min(cfg.MaxWorkers, min(cpuSlots, memSlots))

	if !hasSample {
		return base, "normal", "Host telemetry warming up"
	}
	pressure = defaultHostPressure(host, cfg.CPUHighPercent, cfg.MemHighPercent)
	switch pressure {
	case "critical":
		return cfg.MinWorkers, pressure, fmt.Sprintf("Server critical (CPU %.0f%% / Mem %.0f%% / Disk %.0f%%)", host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent), host.DiskPercent)
	case "high":
		return max(cfg.MinWorkers, base/2), pressure, fmt.Sprintf("Server high pressure (CPU %.0f%% / Mem %.0f%%)", host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent))
	case "elevated":
		return max(cfg.MinWorkers, (base*3)/4), pressure, fmt.Sprintf("Server elevated (CPU %.0f%% / Mem %.0f%%)", host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent))
	default:
		return base, pressure, fmt.Sprintf("Server healthy (%d cores, %.1f%% CPU, %.1f%% Mem)", cores, host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent))
	}
}

func hostBudgetAndPressure(host HostMetrics, hasSample bool, activeTasks int, cfg WorkerScaleConfig) (globalBudget int, pressure string, reason string) {
	cores := host.CPUCores
	if cores <= 0 {
		cores = hostCPUCores()
	}
	cpuBudget := cores * 20
	memBudget := cfg.MaxWorkers * max(1, activeTasks)
	if hasSample && host.MemTotalBytes > 0 {
		availMB := host.MemAvailableBytes / (1 << 20)
		if host.CgroupMemLimitBytes > 0 && host.CgroupMemLimitBytes >= host.CgroupMemUsedBytes {
			cgAvailMB := (host.CgroupMemLimitBytes - host.CgroupMemUsedBytes) / (1 << 20)
			if cgAvailMB < availMB {
				availMB = cgAvailMB
			}
		}
		memBudget = int(availMB / 48)
	}
	rawBudget := min(cpuBudget, memBudget)
	if !hasSample {
		return max(0, rawBudget), "normal", "Host telemetry warming up"
	}
	pressure = defaultHostPressure(host, cfg.CPUHighPercent, cfg.MemHighPercent)
	switch pressure {
	case "critical":
		return 0, pressure, fmt.Sprintf("Server critical (CPU %.0f%% / Mem %.0f%% / Disk %.0f%%)", host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent), host.DiskPercent)
	case "high":
		return max(0, rawBudget/2), pressure, fmt.Sprintf("Server high pressure (CPU %.0f%% / Mem %.0f%%)", host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent))
	case "elevated":
		return max(0, (rawBudget*3)/4), pressure, fmt.Sprintf("Server elevated (CPU %.0f%% / Mem %.0f%%)", host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent))
	default:
		return max(0, rawBudget), pressure, fmt.Sprintf("Server healthy (%d cores, %.1f%% CPU, %.1f%% Mem)", cores, host.CPUEMA, max(host.MemEMA, host.CgroupMemPercent))
	}
}

// Read outside the autoscaler lock. A live service always consults the
// complete policy, even before its first sample or after a failed edit.
func (a *workerAutoscaler) dispatchPolicy() dispatchSettings {
	if a.s != nil && a.s.m != nil && a.s.m.pg != nil {
		cfg, _ := a.s.m.dispatchSettings(context.Background())
		return cfg
	}
	// Standalone, in-memory autoscalers have no backing settings store.
	a.mu.RLock()
	cfg := a.admissionConfig
	a.mu.RUnlock()
	if cfg.MaxWorkers == 0 {
		cfg = defaultWorkerScaleConfig()
	}
	return dispatchSettings{WorkerScaleConfig: cfg, Workers: defaultWorkers}
}

func (a *workerAutoscaler) policyCurrent(settings dispatchSettings) bool {
	return settings.MaxWorkers > 0 && (a.s == nil || a.s.m == nil ||
		a.s.m.dispatchReader.generation.Load() == settings.generation)
}

// Admission is independent of resident slots. A critical sample stops new
// claims immediately, including fixed pools. Already admitted work can drain.
// After pressure subsides require a healthy interval before opening the gate.
func (a *workerAutoscaler) dispatchLimitLocked(settings dispatchSettings) int {
	// A server without its settings store can still render telemetry, but
	// standalone simulation defaults must never grant it a live permit.
	if (a.s != nil && (a.s.m == nil || a.s.m.pg == nil)) || !a.policyCurrent(settings) {
		a.dispatchBlockReason = dispatchSettingsUnavailable
		return 0
	}
	host, at, reason := a.perf.admissionHost(a.now())
	a.dispatchBlockReason = reason
	if reason != "" {
		if reason != "telemetry_missing" || !a.lastHealthy.IsZero() {
			a.pressureStopped = true
		}
		a.healthySince = time.Time{}
		return 0
	}
	capacity, pressure, _ := hostBudgetAndPressure(host, true, len(a.taskDecisions), settings.WorkerScaleConfig)
	if pressure == "critical" {
		a.pressureStopped = true
		a.healthySince = time.Time{}
		a.dispatchBlockReason = "host_critical"
		return 0
	}
	if a.pressureStopped {
		a.dispatchBlockReason = "host_recovering"
		if pressure != "normal" {
			a.healthySince = time.Time{}
			return 0
		}
		// Polling the same sample cannot establish a recovery interval.
		if a.healthySince.IsZero() || at.Before(a.lastHealthy) || at.Sub(a.lastHealthy) > 3*perfSampleInterval {
			a.healthySince = at
		}
		a.lastHealthy = at
		if at.Sub(a.healthySince) < autoscalerScaleUpWait {
			return 0
		}
		a.pressureStopped = false
		a.dispatchBlockReason = ""
	}
	a.lastHealthy = at
	if capacity == 0 {
		a.dispatchBlockReason = "host_capacity"
	}
	return capacity
}

// Planner rounds share the emergency pressure stop but are not worker slots.
func (a *workerAutoscaler) planAllowed() bool {
	if a == nil {
		return true
	}
	cfg := a.dispatchPolicy()
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dispatchLimitLocked(cfg) > 0
}

// A long database write can span multiple pressure samples. Recheck the
// existing permit without buying a second slot or interrupting running work.
func (a *workerAutoscaler) permitStillFits() bool {
	if a == nil {
		return true
	}
	cfg := a.dispatchPolicy()
	a.mu.Lock()
	defer a.mu.Unlock()
	limit := a.dispatchLimitLocked(cfg)
	return limit > 0 && a.dispatchHeld <= limit
}

func (a *workerAutoscaler) tryPermit() (func(), bool) {
	if a == nil {
		return func() {}, true
	}
	cfg := a.dispatchPolicy()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dispatchHeld >= a.dispatchLimitLocked(cfg) {
		return nil, false
	}
	a.dispatchHeld++
	return sync.OnceFunc(func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.dispatchHeld--
	}), true
}

func allocateDemandAwareCaps(
	host HostMetrics,
	hasSample bool,
	tasks []*Task,
	demands []int,
	hasDemand []bool,
	llmCaps []int,
	cfg WorkerScaleConfig,
) (serverCaps []int, pressure string, reason string) {
	n := len(tasks)
	serverCaps = make([]int, n)
	if n == 0 {
		_, pressure, reason = hostBudgetAndPressure(host, hasSample, 0, cfg)
		return serverCaps, pressure, reason
	}
	globalBudget, pressure, reason := hostBudgetAndPressure(host, hasSample, n, cfg)
	// A zero execution cap leaves resident slots idle. The pool separately
	// applies MinWorkers to desired slot counts.
	if globalBudget == 0 {
		return serverCaps, pressure, reason
	}
	if globalBudget/n < cfg.MinWorkers {
		// MinWorkers describes resident slots. It cannot create capacity.
		for i := range serverCaps {
			serverCaps[i] = globalBudget / n
			if i < globalBudget%n {
				serverCaps[i]++
			}
		}
		return serverCaps, pressure, reason
	}

	upper := make([]int, n)
	totalFloor := 0
	for i := 0; i < n; i++ {
		serverCaps[i] = cfg.MinWorkers
		totalFloor += cfg.MinWorkers
		u := cfg.MaxWorkers
		if i < len(llmCaps) && llmCaps[i] > 0 {
			u = min(u, llmCaps[i])
		}
		if i < len(hasDemand) && hasDemand[i] {
			if demands[i] <= 0 {
				u = cfg.MinWorkers
			} else {
				u = min(u, max(cfg.MinWorkers, demands[i]))
			}
		}
		if u < cfg.MinWorkers {
			u = cfg.MinWorkers
		}
		upper[i] = u
	}

	rem := globalBudget - totalFloor
	for rem > 0 {
		progressed := false
		for i := 0; i < n && rem > 0; i++ {
			if serverCaps[i] < upper[i] {
				serverCaps[i]++
				rem--
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	return serverCaps, pressure, reason
}

func (a *workerAutoscaler) loadProfileCatalog() (map[int64]autoscalerProfile, *autoscalerProfile, *int64) {
	profiles := map[int64]autoscalerProfile{}
	var activeDef *autoscalerProfile
	var workerBoundID *int64
	if a == nil || a.s == nil || a.s.m == nil || a.s.m.pg == nil {
		return profiles, nil, nil
	}
	pg := a.s.m.pg
	if list, err := pg.ListProfiles(); err == nil {
		for _, p := range list {
			ap := autoscalerProfile{
				ID:            p.ID,
				RatePerSecond: p.RatePerSecond,
				RatePerMinute: p.RatePerMinute,
			}
			profiles[p.ID] = ap
			if p.IsDefault {
				cp := ap
				activeDef = &cp
			}
		}
	}
	if ag, err := pg.GetAgentByKey("worker"); err == nil && ag != nil && ag.LLMProfileID != nil {
		id := *ag.LLMProfileID
		workerBoundID = &id
	}
	return profiles, activeDef, workerBoundID
}

func (a *workerAutoscaler) resolveTaskProfiles(
	t *Task,
	profiles map[int64]autoscalerProfile,
	activeDef *autoscalerProfile,
	workerBoundID *int64,
) taskProfileResolution {
	if workerBoundID != nil {
		if p, ok := profiles[*workerBoundID]; ok {
			return taskProfileResolution{profiles: []autoscalerProfile{p}}
		}
	}
	st := t.llmStateSnapshot()
	if len(st.ProfileIDs) > 0 {
		readyIDs := st.ProfileIDs
		if a.s != nil && a.s.m != nil && a.s.m.pg != nil {
			if tid, err := parseTaskID(t.ID); err == nil {
				if pt, err := a.s.m.pg.GetTask(tid); err == nil && pt != nil {
					if pt.ActiveLLMProfileID == nil {
						return taskProfileResolution{chainExhausted: true}
					}
					if len(pt.ReadyLLMProfileIDs) > 0 {
						readyIDs = pt.ReadyLLMProfileIDs
					}
					st.ActiveID = pt.ActiveLLMProfileID
					st.Rotate = pt.LLMRotate
				}
			}
		}
		if st.ActiveID == nil {
			return taskProfileResolution{chainExhausted: true}
		}
		if st.Rotate {
			var list []autoscalerProfile
			for _, id := range readyIDs {
				if p, ok := profiles[id]; ok {
					list = append(list, p)
				}
			}
			if len(list) > 0 {
				return taskProfileResolution{profiles: list, rotating: len(list) > 1}
			}
		}
		if p, ok := profiles[*st.ActiveID]; ok {
			return taskProfileResolution{profiles: []autoscalerProfile{p}}
		}
	}
	if activeDef != nil {
		return taskProfileResolution{profiles: []autoscalerProfile{*activeDef}}
	}
	return taskProfileResolution{}
}

// Reconcile recalculates desired workers per active task, updates autoscaler status,
// and nudges active task worker pools to converge immediately.
func (a *workerAutoscaler) Reconcile() AutoscalerStatus {
	if a == nil || a.s == nil || a.s.m == nil {
		return AutoscalerStatus{Mode: workerScaleModeAuto, Pressure: "normal", Tasks: []TaskAutoscalerStatus{}}
	}
	now := a.now()
	settings := a.dispatchPolicy()
	cfg, fixedWorkers := settings.WorkerScaleConfig, settings.Workers
	if cfg.MaxWorkers == 0 {
		return a.statusWithSettings(settings)
	}

	host, hasHost := a.perf.LatestHost()
	pressure := "normal"
	if hasHost {
		pressure = defaultHostPressure(host, cfg.CPUHighPercent, cfg.MemHighPercent)
	}

	var tasks []*Task
	for _, t := range a.s.m.List() {
		if t == nil {
			continue
		}
		lc := t.lifecycleSnapshot()
		if lc.Paused || lc.Queued || isTerminalStatus(lc.Status) {
			continue
		}
		tasks = append(tasks, t)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })

	profiles, activeDef, workerBoundID := a.loadProfileCatalog()
	breakerOpen := map[int64]bool{}
	if a.s.llmHealth != nil {
		for id, st := range a.s.llmHealth.Snapshot() {
			if st.Open() {
				breakerOpen[id] = true
			}
		}
	}

	resolutions := make(map[string]taskProfileResolution, len(tasks))
	sharingCount := map[int64]int{}
	activeTaskSet := make(map[string]struct{}, len(tasks))
	demands := make([]int, len(tasks))
	hasDemand := make([]bool, len(tasks))
	activeWorkers := make([]int, len(tasks))
	busyWorkers := make([]int, len(tasks))
	for i, t := range tasks {
		activeTaskSet[t.ID] = struct{}{}
		res := a.resolveTaskProfiles(t, profiles, activeDef, workerBoundID)
		resolutions[t.ID] = res
		seen := map[int64]bool{}
		for _, p := range res.profiles {
			if !seen[p.ID] {
				sharingCount[p.ID]++
				seen[p.ID] = true
			}
		}
		if a.s.engine != nil {
			activeWorkers[i], busyWorkers[i] = a.s.engine.workerPoolCounts(t.ID)
		}
		if a.demandFn != nil {
			if d, ok := a.demandFn(t); ok {
				hasDemand[i] = true
				demands[i] = max(0, d)
			}
		} else if t.Store != nil {
			if readyOpen, rerr := t.Store.CountReadyIntents(); rerr == nil {
				hasDemand[i] = true
				demands[i] = readyOpen + busyWorkers[i]
			}
		}
	}

	nTasks := len(tasks)
	decisions := make([]TaskAutoscalerStatus, 0, nTasks)
	newDecisions := make(map[string]TaskAutoscalerStatus, nTasks)
	var totalActive, totalBusy, totalDesired int

	a.mu.Lock()
	if !a.policyCurrent(settings) {
		a.mu.Unlock()
		return a.statusWithSettings(dispatchSettings{})
	}
	// Prune hysteresis state for tasks that are no longer active.
	for tid := range a.taskStates {
		if _, ok := activeTaskSet[tid]; !ok {
			delete(a.taskStates, tid)
		}
	}

	llmCaps := make([]int, nTasks)
	backoffs := make([]int, nTasks)
	effRPSs := make([]float64, nTasks)
	effRPMs := make([]float64, nTasks)
	llmReasons := make([]string, nTasks)
	for i, t := range tasks {
		llmCaps[i], backoffs[i], effRPSs[i], effRPMs[i], llmReasons[i] =
			a.computeTaskLLMCapLocked(resolutions[t.ID], sharingCount, cfg, breakerOpen, now)
	}

	serverCaps, srvPressure, srvReason := allocateDemandAwareCaps(host, hasHost, tasks, demands, hasDemand, llmCaps, cfg)
	if hasHost {
		pressure = srvPressure
	}

	for i, t := range tasks {
		res := resolutions[t.ID]
		lc := t.lifecycleSnapshot()
		activeW, busyW := activeWorkers[i], busyWorkers[i]
		llmCap, backoff, effRPS, effRPM, llmReason := llmCaps[i], backoffs[i], effRPSs[i], effRPMs[i], llmReasons[i]
		serverCap := cfg.MaxWorkers
		if i < len(serverCaps) {
			serverCap = serverCaps[i]
		}

		var desired int
		var reason string
		if cfg.Mode == workerScaleModeFixed {
			desired = fixedWorkers
			reason = fmt.Sprintf("Fixed concurrency (%d workers)", fixedWorkers)
		} else {
			cappedTarget := min(llmCap, serverCap)
			if hasDemand[i] && demands[i] == 0 {
				cappedTarget = cfg.MinWorkers
			}
			rawTarget := clampInt(cappedTarget, cfg.MinWorkers, cfg.MaxWorkers)
			st := a.taskStates[t.ID]
			if st == nil {
				coldStart := max(cfg.MinWorkers, min(4, cfg.MaxWorkers))
				desired = min(rawTarget, coldStart)
				a.taskStates[t.ID] = &taskScaleState{desired: desired, lastScaledAt: now}
			} else {
				desired = st.desired
				if rawTarget < st.desired {
					desired = rawTarget
					st.desired = desired
					st.lastScaledAt = now
				} else if rawTarget > st.desired {
					wait := autoscalerScaleUpWait
					step := 1
					if hasDemand[i] && demands[i] > st.desired {
						wait = autoscalerBurstScaleUpWait
						step = max(2, min(8, (rawTarget-st.desired)/4))
					}
					if pressure == "normal" && now.Sub(st.lastScaledAt) >= wait {
						desired = min(rawTarget, st.desired+step)
						st.desired = desired
						st.lastScaledAt = now
					}
				}
			}
			if hasDemand[i] && demands[i] == 0 {
				reason = "No open/running intents (idle floor)"
			} else if llmCap <= serverCap {
				reason = llmReason
			} else {
				reason = srvReason
			}
		}

		var budget *taskBudgetStatus
		if a.s.engine != nil {
			budget = a.s.engine.budgetStatus(t.ID)
		}
		item := TaskAutoscalerStatus{
			Budget:           budget,
			TaskID:           t.ID,
			TaskName:         lc.Name,
			DesiredWorkers:   desired,
			ActiveWorkers:    activeW,
			BusyWorkers:      busyW,
			LLMCap:           llmCap,
			ServerCap:        serverCap,
			RateLimitBackoff: backoff,
			EffectiveRPS:     effRPS,
			EffectiveRPM:     effRPM,
			ProfileCount:     len(res.profiles),
			Rotating:         res.rotating,
			Reason:           reason,
		}
		decisions = append(decisions, item)
		newDecisions[t.ID] = item
		totalActive += activeW
		totalBusy += busyW
		totalDesired += desired
	}

	rlCount := a.activeBackoffProfileCountLocked(now)
	status := AutoscalerStatus{
		Mode:                cfg.Mode,
		FixedWorkers:        fixedWorkers,
		MinWorkers:          cfg.MinWorkers,
		MaxWorkers:          cfg.MaxWorkers,
		CPUHighPercent:      cfg.CPUHighPercent,
		MemHighPercent:      cfg.MemHighPercent,
		Pressure:            pressure,
		ActiveTasks:         len(tasks),
		TotalActiveWorkers:  totalActive,
		TotalBusyWorkers:    totalBusy,
		TotalDesiredWorkers: totalDesired,
		RateLimitedProfiles: rlCount,
		Tasks:               decisions,
	}
	a.taskDecisions = newDecisions
	a.admissionConfig = cfg
	status.DispatchLimit = a.dispatchLimitLocked(settings)
	status.DispatchBlockReason = a.dispatchBlockReason
	status.DispatchHeld = a.dispatchHeld
	a.lastStatus = status
	a.mu.Unlock()

	if a.s.engine != nil {
		for _, t := range tasks {
			a.s.engine.nudgeWorkerPool(t.ID)
		}
	}
	return status
}

// TargetForTask returns the latest autoscaler worker target for t, computing one
// synchronously if none has been cached yet.
func (a *workerAutoscaler) TargetForTask(t *Task) int {
	if a == nil || a.s == nil {
		return defaultWorkers
	}
	if a.s.m == nil || a.s.m.pg == nil {
		return 0
	}
	settings := a.dispatchPolicy()
	cfg := settings.WorkerScaleConfig
	if !a.policyCurrent(settings) {
		return 0
	}
	if cfg.Mode == workerScaleModeFixed {
		return settings.Workers
	}
	if t == nil {
		return cfg.MinWorkers
	}
	a.mu.RLock()
	dec, ok := a.taskDecisions[t.ID]
	a.mu.RUnlock()
	if !a.policyCurrent(settings) {
		return 0
	}
	if ok {
		return clampInt(dec.DesiredWorkers, cfg.MinWorkers, cfg.MaxWorkers)
	}
	if a.Reconcile().DispatchBlockReason == dispatchSettingsUnavailable || !a.policyCurrent(settings) {
		return 0
	}
	a.mu.RLock()
	dec, ok = a.taskDecisions[t.ID]
	a.mu.RUnlock()
	if ok {
		return clampInt(dec.DesiredWorkers, cfg.MinWorkers, cfg.MaxWorkers)
	}
	return clampInt(min(4, cfg.MaxWorkers), cfg.MinWorkers, cfg.MaxWorkers)
}

func (a *workerAutoscaler) Status() AutoscalerStatus {
	if a == nil {
		return AutoscalerStatus{Mode: workerScaleModeFixed, Pressure: "normal", Tasks: []TaskAutoscalerStatus{}}
	}
	return a.statusWithSettings(a.dispatchPolicy())
}

func (a *workerAutoscaler) statusWithSettings(settings dispatchSettings) AutoscalerStatus {
	now := a.now()
	rlCount := a.activeBackoffProfileCount(now)
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.lastStatus
	out.Mode, out.FixedWorkers = settings.Mode, settings.Workers
	out.MinWorkers, out.MaxWorkers = settings.MinWorkers, settings.MaxWorkers
	out.CPUHighPercent, out.MemHighPercent = settings.CPUHighPercent, settings.MemHighPercent
	out.DispatchLimit = a.dispatchLimitLocked(settings)
	out.DispatchBlockReason = a.dispatchBlockReason
	out.RateLimitedProfiles = rlCount
	out.DispatchHeld = a.dispatchHeld
	out.Tasks = append(make([]TaskAutoscalerStatus, 0, len(out.Tasks)), out.Tasks...)
	return out
}

// ---- Server wiring helpers ----

func (s *Server) initCustomPerfAndAutoscaler() {
	if s == nil || s.m == nil {
		return
	}
	pm := newPerfMonitor(s.m.dir, s.sandboxMode, s.sandboxClient)
	as := newWorkerAutoscaler(s, pm)
	pm.setHooks(as.Reconcile, as.PressureForHost)
	s.perfMonitor = pm
	s.autoscaler = as
	if s.engine != nil {
		s.engine.SetWorkerTargetResolver(as.TargetForTask)
		s.engine.workerAdmission = as
	}
	pm.Start(s.ctx)
}

func (s *Server) notifyWorkerAutoscaler() {
	if s == nil || s.autoscaler == nil {
		return
	}
	go s.autoscaler.Reconcile()
}

func (s *Server) noteAutoscalerLLMCall(profileID int64, err error) {
	if s == nil || s.autoscaler == nil {
		return
	}
	s.autoscaler.NoteLLMCall(profileID, err)
}

func (s *Server) getSystemMetrics(w http.ResponseWriter, r *http.Request) {
	mode := ""
	if s != nil {
		mode = s.sandboxMode
	}
	if s == nil || s.perfMonitor == nil {
		writeJSON(w, 200, SystemMetricsSnapshot{
			TimestampUnix:         time.Now().Unix(),
			SampleIntervalSeconds: int(perfSampleInterval.Seconds()),
			Runner:                RunnerPerfStatus{SandboxMode: mode, Containers: []sandbox.ContainerMetric{}},
			Autoscaler:            AutoscalerStatus{Mode: workerScaleModeFixed, Pressure: "normal", Tasks: []TaskAutoscalerStatus{}},
			History:               []PerfHistoryPoint{},
		})
		return
	}
	snap := s.perfMonitor.Snapshot(r.Context())
	if s.autoscaler != nil {
		snap.Autoscaler = s.autoscaler.Status()
		if s.engine != nil {
			var activeTotal, busyTotal int
			for i := range snap.Autoscaler.Tasks {
				a, b := s.engine.workerPoolCounts(snap.Autoscaler.Tasks[i].TaskID)
				snap.Autoscaler.Tasks[i].ActiveWorkers = a
				snap.Autoscaler.Tasks[i].BusyWorkers = b
				activeTotal += a
				busyTotal += b
			}
			snap.Autoscaler.TotalActiveWorkers = activeTotal
			snap.Autoscaler.TotalBusyWorkers = busyTotal
		}
	}
	writeJSON(w, 200, snap)
}

// ---- Dynamic per-task worker pool on Engine ----

type workerSlot struct {
	id         int
	name       string
	busy       atomic.Bool
	retired    atomic.Bool
	retireCh   chan struct{}
	doneCh     chan struct{}
	retireOnce sync.Once
}

func (w *workerSlot) retire() {
	w.retired.Store(true)
	w.retireOnce.Do(func() { close(w.retireCh) })
}

type taskWorkerPoolState struct {
	mu         sync.Mutex
	active     int
	busy       int
	slots      map[int]*workerSlot
	notifyCh   chan struct{}
	workWakeCh chan struct{}
	stepFn     func(context.Context, *Task, string, *agent.Worker) bool
}

func newTaskWorkerPoolState() *taskWorkerPoolState {
	return &taskWorkerPoolState{
		slots:      map[int]*workerSlot{},
		notifyCh:   make(chan struct{}, 1),
		workWakeCh: make(chan struct{}, 1),
	}
}

// WakeWorkers wakes any idle worker slots on taskID immediately (e.g. when a
// planning round emits new intents) instead of waiting for the idle poll timer.
func (e *Engine) WakeWorkers(taskID string) {
	if e == nil {
		return
	}
	v, ok := e.workerMetrics.Load(taskID)
	if !ok {
		return
	}
	st := v.(*taskWorkerPoolState)
	select {
	case st.workWakeCh <- struct{}{}:
	default:
	}
}

// SetWorkerTargetResolver overrides how Engine resolves the concurrent worker count per task.
func (e *Engine) SetWorkerTargetResolver(fn func(t *Task) int) {
	if e != nil {
		e.workerTarget = fn
	}
}

func (e *Engine) desiredWorkersFor(t *Task) int {
	if e != nil && e.workerTarget != nil {
		return e.workerTarget(t)
	}
	if e != nil && e.m != nil && e.m.pg != nil {
		return e.m.Workers()
	}
	return defaultWorkers
}

func (e *Engine) getOrCreateWorkerPoolState(taskID string) *taskWorkerPoolState {
	if v, ok := e.workerMetrics.Load(taskID); ok {
		return v.(*taskWorkerPoolState)
	}
	st := newTaskWorkerPoolState()
	actual, _ := e.workerMetrics.LoadOrStore(taskID, st)
	return actual.(*taskWorkerPoolState)
}

func (e *Engine) nudgeWorkerPool(taskID string) {
	if e == nil {
		return
	}
	v, ok := e.workerMetrics.Load(taskID)
	if !ok {
		return
	}
	st := v.(*taskWorkerPoolState)
	select {
	case st.notifyCh <- struct{}{}:
	default:
	}
	select {
	case st.workWakeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) workerPoolCounts(taskID string) (active int, busy int) {
	if e == nil {
		return 0, 0
	}
	v, ok := e.workerMetrics.Load(taskID)
	if !ok {
		return 0, 0
	}
	st := v.(*taskWorkerPoolState)
	st.mu.Lock()
	defer st.mu.Unlock()
	active = len(st.slots)
	for _, s := range st.slots {
		if s.busy.Load() {
			busy++
		}
	}
	return active, busy
}

func sleepCtxOrRetireOrWake(ctx context.Context, retireCh, wakeCh <-chan struct{}, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() != nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-retireCh:
		return true
	case <-wakeCh:
		return false
	case <-timer.C:
		return false
	}
}

func (e *Engine) workerPoolLoop(ctx context.Context, t *Task) {
	st := e.getOrCreateWorkerPoolState(t.ID)
	var poolWG sync.WaitGroup
	defer func() {
		poolWG.Wait()
		st.mu.Lock()
		clear(st.slots)
		st.active = 0
		st.busy = 0
		st.mu.Unlock()
	}()

	reconcile := func() {
		desired := e.desiredWorkersFor(t)
		if desired < 1 || desired > maxWorkerLimitCap {
			return // A policy outage must not grow or retire a live pool.
		}
		st.mu.Lock()
		defer st.mu.Unlock()

		// Reap finished slots first so their IDs become available cleanly.
		for id, s := range st.slots {
			select {
			case <-s.doneCh:
				delete(st.slots, id)
			default:
			}
		}

		unretired := make([]*workerSlot, 0, len(st.slots))
		for _, s := range st.slots {
			if !s.retired.Load() {
				unretired = append(unretired, s)
			}
		}

		// Scale up: spawn new slots using lowest unused 1-based ID.
		for len(unretired) < desired {
			nextID := 1
			for {
				if _, used := st.slots[nextID]; !used {
					break
				}
				nextID++
			}
			slot := &workerSlot{
				id:       nextID,
				name:     fmt.Sprintf("work#%d", nextID),
				retireCh: make(chan struct{}),
				doneCh:   make(chan struct{}),
			}
			st.slots[nextID] = slot
			unretired = append(unretired, slot)
			poolWG.Add(1)
			go func(sl *workerSlot) {
				defer poolWG.Done()
				e.workerSlotLoop(ctx, t, st, sl)
			}(slot)
		}

		// Graceful scale down: retire idle slots first, then highest-ID busy slots.
		if excess := len(unretired) - desired; excess > 0 {
			sort.Slice(unretired, func(i, j int) bool {
				bi := unretired[i].busy.Load()
				bj := unretired[j].busy.Load()
				if bi != bj {
					return !bi // idle first
				}
				return unretired[i].id > unretired[j].id
			})
			for i := 0; i < excess; i++ {
				unretired[i].retire()
			}
		}
		st.active = len(st.slots)
	}

	reconcile()
	ticker := time.NewTicker(workerPoolReconcileTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-st.notifyCh:
			reconcile()
		case <-ticker.C:
			reconcile()
		}
	}
}

func (e *Engine) workerSlotLoop(ctx context.Context, t *Task, pool *taskWorkerPoolState, slot *workerSlot) {
	defer func() {
		close(slot.doneCh)
		select {
		case pool.notifyCh <- struct{}{}:
		default:
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-slot.retireCh:
			return
		default:
		}
		if slot.retired.Load() {
			return
		}
		if e.IsPaused(t.ID) {
			if sleepCtxOrRetireOrWake(ctx, slot.retireCh, pool.workWakeCh, 1000*time.Millisecond) {
				return
			}
			continue
		}
		if e.IsDeleting(t.ID) {
			return
		}
		if e.isSettling(t.ID) {
			if sleepCtxOrRetireOrWake(ctx, slot.retireCh, pool.workWakeCh, 1000*time.Millisecond) {
				return
			}
			continue
		}
		if e.budgetBlocksClaim(t.ID) {
			if sleepCtxOrRetireOrWake(ctx, slot.retireCh, pool.workWakeCh, 1000*time.Millisecond) {
				return
			}
			continue
		}
		if e.m != nil && isTerminalStatus(e.m.TaskStatus(t.ID)) {
			if sleepCtxOrRetireOrWake(ctx, slot.retireCh, pool.workWakeCh, 1000*time.Millisecond) {
				return
			}
			continue
		}
		_, worker := e.snapshotFor(t)
		if worker == nil {
			if sleepCtxOrRetireOrWake(ctx, slot.retireCh, pool.workWakeCh, 1500*time.Millisecond) {
				return
			}
			continue
		}
		if slot.retired.Load() {
			return
		}
		if !e.beginTaskOperation(t.ID) {
			return
		}
		pool.mu.Lock()
		stepFn := pool.stepFn
		pool.mu.Unlock()
		slot.busy.Store(true)
		claimed := e.runWorkerStep(ctx, t, slot.name, worker, stepFn)
		slot.busy.Store(false)
		e.decInflight(t.ID)
		if slot.retired.Load() {
			return
		}
		if !claimed && sleepCtxOrRetireOrWake(ctx, slot.retireCh, pool.workWakeCh, workerIdlePollInterval) {
			return
		}
	}
}
