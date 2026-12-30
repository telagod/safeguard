package manager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/orch"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/next/audit"
	"github.com/telagod/safeguard/next/compliance"
	"github.com/telagod/safeguard/next/egressctl"
	"github.com/telagod/safeguard/next/findings"
	"github.com/telagod/safeguard/next/intel"
	"github.com/telagod/safeguard/next/cve"
	briefpkg "github.com/telagod/safeguard/next/brief"
	"github.com/telagod/safeguard/next/llmcfg"
	"github.com/telagod/safeguard/next/llmpool"
	"github.com/telagod/safeguard/next/metrics"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/notify"
	"github.com/telagod/safeguard/next/platformtools"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/next/usage"
	"github.com/telagod/safeguard/next/workspace"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// Config configures the Manager.
type Config struct {
	DataDir       string // host data directory for run artifacts (sessions, journal, report.md)
	WorkspaceRoot string // host path shared with runner's SAFEGUARD_WORKSPACE_ROOT (e.g. /app/data-next/tasks)
	AuditRoot     string // host path shared with runner's audit root
	SkillsDir     string // optional host path to skills/ library to expose read-only in sandbox

	RunnerURL   string
	RunnerToken string
	// RunIsolation: default required (strict protocol-3 leases). Set "shared" or "" only for dev.
	RunIsolation string

	MaxConcurrent int // default 3 simultaneous runs (overridden by settings.autoscale when Settings set)

	// Settings, Guard and Health may be injected; nil builds defaults from store/models.
	Settings *settings.Manager
	Guard    *netguard.Guard
	Health   *llmpool.Registry
	Intel    *intel.Service
	Notify   *notify.Service
	Monitor  *metrics.Monitor
	Egress   *egressctl.Controller
	Audit    *audit.Tailer

	// InjectBackend, when non-nil, overrides runner backend creation (used by tests).
	InjectBackend func(run *store.Run, dynPolicy func(ctx context.Context) (int64, []string, []string, bool, []prodsandbox.EgressDenyRule, error)) (*orch.Backend, error)
	// InjectLLM, when non-nil, overrides LLM provider construction (tests).
	InjectLLM func(cfg *models.Config) (llm.Provider, string, error)
	// DisableScheduler keeps runs queued until StartScheduler is called (tests).
	DisableScheduler bool
}

type activeRun struct {
	cancel context.CancelFunc
	doneCh chan struct{}
	orch   atomic.Pointer[orch.Orch]
	mu     sync.Mutex
	round  atomic.Int64
}

// Manager orchestrates multiple concurrent runs against strict runners.
type Manager struct {
	cfg     Config
	store   *store.Store
	models  *models.Manager
	prodCli *prodsandbox.Client

	settings  *settings.Manager
	guard     *netguard.Guard
	health    *llmpool.Registry
	intel     *intel.Service
	cveEng    *cve.Engine
	notify    *notify.Service
	monitor   *metrics.Monitor
	egress    *egressctl.Controller
	audit     *audit.Tailer
	usageSink usage.Sink
	depthMu    sync.Mutex
	depthLive  map[string]*runDepthLive
	briefMu    sync.Mutex
	briefRef   *briefpkg.Refiner

	mu     sync.Mutex
	active map[string]*activeRun
	// subscribers per runID -> map of sub channels
	subs map[string]map[chan *store.Event]struct{}

	paused       bool
	pausedReason string

	lifecycleMu  sync.RWMutex
	lifecycleFns []func(LifecycleEvent)

	schedSignal chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc
	closeOnce   sync.Once
}

// New creates a Manager and builds the protocol-3 runner client if RunnerURL is set.
func New(cfg Config, st *store.Store, mm *models.Manager) (*Manager, error) {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 3
	}
	if cfg.RunIsolation == "" && cfg.RunnerURL != "" {
		cfg.RunIsolation = prodsandbox.ModeRequired
	}
	if cfg.DataDir != "" {
		if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg:         cfg,
		store:       st,
		models:      mm,
		active:      map[string]*activeRun{},
		subs:        map[string]map[chan *store.Event]struct{}{},
		schedSignal: make(chan struct{}, 1),
		ctx:         ctx,
		cancel:      cancel,
	}
	if cfg.Settings != nil {
		m.settings = cfg.Settings
	} else {
		m.settings = settings.NewManager(st, mm.Box())
	}
	if cfg.Guard != nil {
		m.guard = cfg.Guard
	} else {
		m.guard = netguard.New()
	}
	if cfg.Health != nil {
		m.health = cfg.Health
	} else {
		m.health = llmpool.NewRegistry(
			func(id int64, st llmpool.State) {
				_ = st2save(m).SaveLLMHealth(context.Background(), store.LLMHealth{ProfileID: id, Fails: st.Fails, Trips: st.Trips, OpenUntil: st.OpenUntil, LastError: st.LastError, LastAt: st.LastAt})
			},
			func(id int64) {
				_ = st2save(m).DeleteLLMHealth(context.Background(), id)
			},
		)
		if rows, err := st.LoadLLMHealth(context.Background()); err == nil {
			llmpool.RestoreFromStore(m.health, rows)
		}
	}
	if cfg.Intel != nil {
		m.intel = cfg.Intel
	} else {
		m.intel = intel.New(m.guard, func() settings.Settings { return m.settings.Current(context.Background()) })
	}
	m.cveEng = cve.NewEngine(m.guard, st)
	go m.cveEng.PreloadAsync()
	if cfg.Notify != nil {
		m.notify = cfg.Notify
	} else {
		m.notify = notify.New(st, mm.Box(),
			func() bool { return m.settings.Current(context.Background()).Notify.Enabled },
			func() string { return m.settings.Current(context.Background()).Notify.PublicBaseURL })
	}
	if cfg.Monitor != nil {
		m.monitor = cfg.Monitor
	} else {
		m.monitor = metrics.New(5*time.Second, nil)
	}
	if cfg.Egress != nil {
		m.egress = cfg.Egress
	} else {
		m.egress = egressctl.New(st, mm.Box(), m.guard, func() settings.Settings { return m.settings.Current(context.Background()) },
			func() egressctl.Runner {
				if m.prodCli == nil {
					return nil
				}
				return m.prodCli
			})
	}
	if cfg.Audit != nil {
		m.audit = cfg.Audit
	} else {
		m.audit = audit.New(cfg.AuditRoot, st, func(e *store.EgressEvent) {
			m.emitEvent(e.RunID, &store.Event{Kind: "egress", Text: fmt.Sprintf("%s %s:%d %s", e.Decision, e.Host, e.Port, e.ErrorCode),
				Data: map[string]any{"host": e.Host, "port": e.Port, "decision": e.Decision, "status_code": e.StatusCode, "error_code": e.ErrorCode}})
		})
	}
	m.usageSink = st
	if cfg.RunnerURL != "" && cfg.InjectBackend == nil {
		// PolicyClient callback: checks run still marked running in store (and lease not revoked).
		prodCli, err := prodsandbox.NewPolicyClient(prodsandbox.PanelConfig{
			RunnerURL:    cfg.RunnerURL,
			RunnerToken:  cfg.RunnerToken,
			RunIsolation: cfg.RunIsolation,
		}, func(ctx context.Context, id string, rev int64) error {
			r, err := st.GetRun(context.Background(), id)
			if err != nil {
				return err
			}
			if r.Status != store.RunStatusRunning {
				return fmt.Errorf("run %s is no longer active (status=%s)", id, r.Status)
			}
			if rev > r.PolicyRevision {
				return fmt.Errorf("revision %d exceeds current policy revision %d", rev, r.PolicyRevision)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		m.prodCli = prodCli
		m.monitor = metrics.New(5*time.Second, prodCli)
	}
	// Shared monitor wiring for both constructor branches.
	m.monitor.SetSchedulerFn(m.SchedulerInfo)
	m.monitor.SetCoolingFn(m.coolingProfiles)
	if m.cfg.DataDir != "" {
		m.monitor.SetDiskPath(m.cfg.DataDir)
	}
	m.applyPoolPolicy()
	if !cfg.DisableScheduler {
		go m.schedulerLoop()
	}
	return m, nil
}

func st2save(m *Manager) *store.Store { return m.store }

// Close stops the scheduler, monitor and tailers.
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.cancel()
		m.audit.StopAll()
		m.monitor.Stop()
	})
}

// LifecycleEvent notifies the supervisor (or other observers) about run state changes.
type LifecycleEvent struct {
	Kind     string    `json:"kind"` // run_started | run_finished | run_loot
	RunID    string    `json:"run_id"`
	Target   string    `json:"target,omitempty"`
	Status   string    `json:"status,omitempty"`
	Summary  string    `json:"summary,omitempty"`
	VulnType string    `json:"vuln_type,omitempty"`
	Severity string    `json:"severity,omitempty"`
	At       time.Time `json:"at"`
}

// SetOnLifecycle registers a callback invoked (non-blockingly is the caller's
// responsibility inside the callback) on run lifecycle changes.
func (m *Manager) AddOnLifecycle(fn func(LifecycleEvent)) {
	if fn == nil {
		return
	}
	m.lifecycleMu.Lock()
	m.lifecycleFns = append(m.lifecycleFns, fn)
	m.lifecycleMu.Unlock()
}

func (m *Manager) emitLifecycle(ev LifecycleEvent) {
	m.lifecycleMu.RLock()
	fns := append([]func(LifecycleEvent){}, m.lifecycleFns...)
	m.lifecycleMu.RUnlock()
	for _, fn := range fns {
		go func(f func(LifecycleEvent), e LifecycleEvent) {
			defer func() { _ = recover() }()
			f(e)
		}(fn, ev)
	}
}

// Store exposes the persistence layer for agent tools.
func (m *Manager) Store() *store.Store { return m.store }

// Models exposes the model profile manager.
func (m *Manager) Models() *models.Manager { return m.models }

// UsageSink returns the LLM usage sink for chat/supervisor recording.
func (m *Manager) UsageSink() usage.Sink { return m.usageSink }

// Settings returns the settings manager.
func (m *Manager) Settings() *settings.Manager { return m.settings }

// Guard returns the SSRF guard.
func (m *Manager) Guard() *netguard.Guard { return m.guard }

// Health returns the LLM pool breaker registry.
func (m *Manager) Health() *llmpool.Registry { return m.health }

// Intel returns the intelligence service.
func (m *Manager) Intel() *intel.Service { return m.intel }

// CVE returns the CVE intelligence engine (OSV + GHSA + CISA KEV + EPSS + Exploit-DB + Nuclei).
func (m *Manager) CVE() *cve.Engine { return m.cveEng }

// Notify returns the notification service.
func (m *Manager) Notify() *notify.Service { return m.notify }

// Monitor returns the metrics monitor.
func (m *Manager) Monitor() *metrics.Monitor { return m.monitor }

// Egress returns the egress proxy controller.
func (m *Manager) Egress() *egressctl.Controller { return m.egress }

// Auditor returns the egress audit tailer.
func (m *Manager) Auditor() *audit.Tailer { return m.audit }

// RunnerClient exposes the protocol-3 runner client (nil when not configured).
func (m *Manager) RunnerClient() *prodsandbox.Client { return m.prodCli }

// Start starts the monitor, egress pusher and audit retention loops.
func (m *Manager) Start(ctx context.Context) {
	m.monitor.Start(ctx)
	m.egress.StartPusher(ctx)
	go m.retentionLoop(ctx)
	_, _ = m.settings.Load(ctx)
	m.applyPoolPolicy()
	_, _ = m.egress.Push(ctx)
}

// ApplySettingsChanged re-applies settable side effects after settings update.
func (m *Manager) ApplySettingsChanged(ctx context.Context) {
	m.applyPoolPolicy()
	_, _ = m.egress.Push(ctx)
	m.signalScheduler()
}

func (m *Manager) applyPoolPolicy() {
	s := m.settings.Current(context.Background())
	m.health.SetPolicy(s.LLMPool.BreakerAfter, time.Duration(s.LLMPool.CooldownSec)*time.Second)
}

func (m *Manager) retentionLoop(ctx context.Context) {
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.runRetention(ctx)
		}
	}
}

func (m *Manager) runRetention(ctx context.Context) {
	s := m.settings.Current(ctx)
	if s.Retention.UsageDays > 0 {
		_, _ = m.store.Exec(ctx, `DELETE FROM v2_llm_usage WHERE created_at < now() - make_interval(days => $1)`, s.Retention.UsageDays)
	}
	if s.Retention.EventsDays > 0 {
		_, _ = m.store.Exec(ctx, `DELETE FROM v2_events WHERE created_at < now() - make_interval(days => $1)`, s.Retention.EventsDays)
		_, _ = m.store.Exec(ctx, `DELETE FROM v2_activities WHERE created_at < now() - make_interval(days => $1)`, s.Retention.EventsDays)
	}
	if s.Retention.EgressDays > 0 {
		_, _ = m.store.Exec(ctx, `DELETE FROM v2_egress_events WHERE created_at < now() - make_interval(days => $1)`, s.Retention.EgressDays)
	}
	if s.Retention.RunDays > 0 {
		m.pruneFinishedRuns(ctx, s.Retention.RunDays)
	}
}

// pruneFinishedRuns deletes finished run rows and their host directories older
// than the retention window (sessions, journal, task workspace, egress audit).
func (m *Manager) pruneFinishedRuns(ctx context.Context, days int) {
	rows, err := m.store.QueryRunsFinishedBefore(ctx, days)
	if err != nil {
		return
	}
	for _, id := range rows {
		m.mu.Lock()
		_, live := m.active[id]
		m.mu.Unlock()
		if live {
			continue
		}
		if err := m.store.DeleteRun(ctx, id); err != nil {
			continue
		}
		m.cleanupRunDirs(id)
	}
}

// cleanupRunDirs removes every host-side directory created for a run.
func (m *Manager) cleanupRunDirs(id string) {
	if m.cfg.DataDir != "" {
		_ = os.RemoveAll(filepath.Join(m.cfg.DataDir, "runs", id))
	}
	if m.cfg.WorkspaceRoot != "" {
		_ = os.RemoveAll(filepath.Join(m.cfg.WorkspaceRoot, id))
	}
	if m.cfg.AuditRoot != "" {
		_ = os.RemoveAll(filepath.Join(m.cfg.AuditRoot, id))
	}
}

// RunnerHealth checks the sandbox runner /v1/health endpoint (for /api/health).
func (m *Manager) RunnerHealth(ctx context.Context) (prodsandbox.HealthResponse, error) {
	if m.prodCli == nil {
		return prodsandbox.HealthResponse{}, errors.New("runner not configured")
	}
	return m.prodCli.Health(ctx)
}

// CreateInput is the POST /api/runs payload.
type CreateInput struct {
	Target            string             `json:"target"`
	Objective         string             `json:"objective,omitempty"`
	ScopeDomains      []string           `json:"scope_domains,omitempty"`
	ScopeCIDRs        []string           `json:"scope_cidrs,omitempty"`
	AllowPublicEgress *bool              `json:"allow_public_egress,omitempty"`
	ModelConfigID     int64              `json:"model_config_id,omitempty"`
	ProfileIDs        []int64            `json:"profile_ids,omitempty"`
	Rotate            bool               `json:"rotate,omitempty"`
	EnableIntel       bool               `json:"enable_intel,omitempty"`
	DenyRules         []store.EgressRule `json:"deny_rules,omitempty"`
	MaxRounds         int                `json:"max_rounds,omitempty"`
	MaxDurationSec    int                `json:"max_duration_sec,omitempty"`
	Origin            string             `json:"origin,omitempty"`
	BotID             string             `json:"bot_id,omitempty"`
	ItemID            string             `json:"item_id,omitempty"`
	OriginChatID      string             `json:"origin_chat_id,omitempty"`
	DispatchKey       string             `json:"-"`
}

// Create validates inputs, persists a queued v2_runs row, and asks the
// scheduler to start it when a slot is free.
func (m *Manager) Create(ctx context.Context, in CreateInput) (*store.Run, error) {
	target := strings.TrimSpace(in.Target)
	if target == "" {
		return nil, errors.New("target is required")
	}
	if ok, why := compliance.IsForbiddenTarget(target); ok {
		return nil, fmt.Errorf("forbidden target (platform compliance policy): %s", why)
	}
	for _, d := range in.ScopeDomains {
		if ok, why := compliance.IsForbiddenHost(d); ok {
			return nil, fmt.Errorf("forbidden scope domain %q: %s", d, why)
		}
	}
	if ok, why := compliance.CheckURLsInText(in.Objective); ok {
		return nil, fmt.Errorf("forbidden target URL in objective: %s", why)
	}
	// Validate model config exists early so the user gets immediate feedback.
	mc, err := m.models.Resolve(ctx, in.ModelConfigID)
	if err != nil {
		return nil, fmt.Errorf("model not configured: %w", err)
	}
	// Validate explicit profile chain ids.
	for _, id := range in.ProfileIDs {
		if _, perr := m.models.Resolve(ctx, id); perr != nil {
			return nil, fmt.Errorf("model profile %d not found", id)
		}
	}
	st := m.settings.Current(ctx)
	if in.MaxRounds < 0 {
		in.MaxRounds = 0
	}
	if in.MaxDurationSec < 0 {
		in.MaxDurationSec = 0
	}
	// Explicit values win; 0 means unlimited (defaults are 0 = unlimited). Only fall back to
	// non-zero settings when defaults themselves are configured as caps.
	if in.MaxRounds == 0 && st.Defaults.MaxRounds > 0 {
		in.MaxRounds = st.Defaults.MaxRounds
	}
	if in.MaxDurationSec == 0 && st.Defaults.MaxDurationSec > 0 {
		in.MaxDurationSec = st.Defaults.MaxDurationSec
	}
	// Bot-launched runs never accept self-imposed small caps: owner wants unlimited deep agents
	// (only operator in UI or explicit max_rounds>=1000 from operator can cap).
	if in.Origin != "operator" {
		if in.MaxRounds > 0 && in.MaxRounds < 1000 {
			in.MaxRounds = 0
		}
		if in.MaxDurationSec > 0 && in.MaxDurationSec < 86400 {
			in.MaxDurationSec = 0
		}
	}
	// Default to open public internet egress so Bots/workers can autonomously choose and pursue targets.
	// Baseline private/loopback/link-local/cloud-metadata IP protections in sandbox remain always enforced.
	allowPub := true
	if in.AllowPublicEgress != nil {
		allowPub = *in.AllowPublicEgress
	}
	doms := cleanStrings(in.ScopeDomains)
	if len(doms) == 0 {
		doms = deriveDomains(target)
	}
	cidrs := cleanStrings(in.ScopeCIDRs)
	var deny []store.EgressRule
	for _, d := range in.DenyRules {
		if k := strings.ToLower(strings.TrimSpace(d.Kind)); k != "" {
			deny = append(deny, store.EgressRule{Kind: k, Pattern: strings.TrimSpace(d.Pattern)})
		}
		deny = mergeComplianceDenyRules(deny)
	}
	id := newRunID()
	r := &store.Run{
		ID:                id,
		Target:            target,
		Objective:         strings.TrimSpace(in.Objective),
		ScopeDomains:      doms,
		ScopeCIDRs:        cidrs,
		AllowPublicEgress: allowPub,
		DenyRules:         deny,
		PolicyRevision:    1,
		Status:            store.RunStatusQueued,
		ModelConfigID:     mc.ID,
		ProfileIDs:        in.ProfileIDs,
		Rotate:            in.Rotate,
		EnableIntel:       in.EnableIntel,
		MaxRounds:         in.MaxRounds,
		MaxDurationSec:    in.MaxDurationSec,
		Origin:            in.Origin,
		BotID:             in.BotID,
		ItemID:            in.ItemID,
		OriginChatID:      in.OriginChatID,
		DispatchKey:       in.DispatchKey,
	}
	if r.Origin == "" {
		r.Origin = "operator"
	}
	if in.DispatchKey != "" {
		if existing, gerr := m.store.GetRunByDispatchKey(ctx, in.DispatchKey); gerr == nil {
			return existing, nil
		}
	}
	// Hard dedup: never create a duplicate run for the same normalized target when one is already queued or running.
	// Bots often race and create twins then call stop_run on each other; return the existing active run instead.
	targetKey := strings.ToLower(strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(r.Target, "https://"), "http://"), "/"))
	for _, stq := range []string{store.RunStatusQueued, store.RunStatusRunning} {
		if activeRuns, lerr := m.store.ListRunsByStatus(ctx, stq, 100); lerr == nil {
			for _, ar := range activeRuns {
				if ar.ID == r.ID {
					continue
				}
				arKey := strings.ToLower(strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(ar.Target, "https://"), "http://"), "/"))
				if arKey != "" && arKey == targetKey && len(targetKey) > 0 {
					fmt.Fprintf(os.Stderr, "[safeguard-next] dedup: reuse existing %s run %s instead of creating new run for %s\n", stq, ar.ID, r.Target)
					return ar, nil
				}
			}
		}
	}
	if err := m.store.InsertRun(ctx, r); err != nil {
		return nil, err
	}
	if r.ItemID != "" {
		_, _ = m.store.UpdateItem(ctx, r.ItemID, store.ItemStatusInProgress, nil, "", []string{"run:" + r.ID}, r.Origin)
	}
	m.signalScheduler()
	return r, nil
}

func (m *Manager) signalScheduler() {
	select {
	case m.schedSignal <- struct{}{}:
	default:
	}
}

// effectiveMaxConcurrent returns the current concurrency cap (0 = unlimited).
func (m *Manager) effectiveMaxConcurrent() int {
	if m.settings != nil {
		s := m.settings.Current(context.Background())
		if s.Autoscale.MaxConcurrent >= 0 {
			return s.Autoscale.MaxConcurrent
		}
	}
	return 32
}

// schedulerLoop admits queued runs while slots are free and pressure allows.
func (m *Manager) schedulerLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
		case <-m.schedSignal:
		}
		m.scheduleOnce()
	}
}

// ScheduleOnceNow runs one admission pass synchronously (used by tests and admin tools).
func (m *Manager) ScheduleOnceNow() { m.scheduleOnce() }

func (m *Manager) scheduleOnce() {
	ctx := context.Background()
	s := m.settings.Current(ctx)
	m.mu.Lock()
	running := len(m.active)
	m.mu.Unlock()
	maxC := m.effectiveMaxConcurrent()
	paused := false
	reason := ""
	// Pressure-aware mode: hold new admissions while the host is under pressure (always on when unlimitedConcurrent
	// unless Mode == "off").
	if s.Autoscale.Mode == "pressure_aware" {
		cpu, mem := m.monitor.HostPressure()
		disk := m.monitor.HostDiskPercent()
		if cpu >= float64(s.Autoscale.PressureCPUHigh) || mem >= float64(s.Autoscale.PressureMemHigh) || disk >= float64(s.Autoscale.PressureDiskHigh) {
			paused = true
			reason = fmt.Sprintf("主机压力过高（CPU %.0f%% / 内存 %.0f%% / 磁盘 %.0f%%）", cpu, mem, disk)
		}
	}
	// LLM pool backpressure: if pooling is on and every enabled profile is cooling down, wait.
	if !paused && s.LLMPool.Enabled && m.poolAllCooling(ctx) {
		paused = true
		reason = "全部模型渠道处于冷却中"
	}
	unlimitedConcurrent := maxC <= 0
	if !paused && !unlimitedConcurrent && running >= maxC {
		reason = fmt.Sprintf("并发已满（%d/%d）", running, maxC)
	}
	m.mu.Lock()
	m.paused = paused || (!unlimitedConcurrent && running >= maxC)
	m.pausedReason = reason
	m.mu.Unlock()
	if paused {
		return
	}
	// Admission loop with target-host lease and per-Bot concurrency quota.
	// Target lease prevents two bots from hitting the same host concurrently
	// (avoiding WAF bans and polluting each other's verification baselines).
	m.mu.Lock()
	lockedHosts := map[string]bool{}
	for _, ar := range m.active {
		_ = ar
	}
	m.mu.Unlock()
	targetLease := s.Autoscale.TargetLeaseEnabled
	if targetLease {
		activeRuns, _ := m.store.ListRunsByStatus(ctx, store.RunStatusRunning, 100)
		for _, ar := range activeRuns {
			for _, h := range store.RunTargetKeys(ar) {
				lockedHosts[h] = true
			}
		}
	}
	// Preload bot active (running-only) counts ONCE per pass so queued candidates
	// never count themselves and we avoid per-candidate DB round trips.
	botActiveCount := map[string]int{}
	if rows, err := m.store.Pool().Query(ctx, `SELECT bot_id, count(*) FROM v2_runs WHERE status='running' AND bot_id<>'' GROUP BY bot_id`); err == nil {
		for rows.Next() {
			var bid string
			var n int
			if rows.Scan(&bid, &n) == nil {
				botActiveCount[bid] = n
			}
		}
		rows.Close()
	}
	botMaxRuns := map[string]int{}
	botKnown := map[string]bool{}
	for unlimitedConcurrent || running < maxC {
		queued, err := m.store.ListRunsByStatus(ctx, store.RunStatusQueued, 100)
		if err != nil || len(queued) == 0 {
			return
		}
		var chosen *store.Run
		for _, cand := range queued {
			// Per-bot concurrent cap (only when bot_id is assigned and exists).
			if cand.BotID != "" {
				if !botKnown[cand.BotID] {
					botKnown[cand.BotID] = true
					if b, berr := m.store.GetBot(ctx, cand.BotID); berr == nil {
						botMaxRuns[cand.BotID] = b.MaxConcurrentRuns
					}
					// botActiveCount preloaded above (running only)
				}
				if mx := botMaxRuns[cand.BotID]; mx > 0 && botActiveCount[cand.BotID] >= mx {
					continue
				}
			}
			// Target host lease: skip candidates sharing a host with a running or already-picked run.
			if targetLease {
				conflict := false
				for _, h := range store.RunTargetKeys(cand) {
					if lockedHosts[h] {
						conflict = true
						break
					}
				}
				if conflict {
					continue
				}
			}
			chosen = cand
			break
		}
		if chosen == nil {
			return
		}
		r := chosen
		if targetLease {
			for _, h := range store.RunTargetKeys(r) {
				lockedHosts[h] = true
			}
		}
		if r.BotID != "" {
			botActiveCount[r.BotID]++
		}
		_ = m.store.MarkRunning(ctx, r.ID)
		m.mu.Lock()
		_, already := m.active[r.ID]
		var runCtx context.Context
		if !already {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithCancel(context.Background())
			ar := &activeRun{cancel: cancel, doneCh: make(chan struct{})}
			m.active[r.ID] = ar
		}
		m.mu.Unlock()
		if already {
			return
		}
		running++
		go m.execute(runCtx, r.ID)
	}
}

func (m *Manager) poolAllCooling(ctx context.Context) bool {
	all, err := m.models.ListFull(ctx)
	if err != nil {
		return false
	}
	ids := make([]int64, 0, len(all))
	for _, c := range all {
		if c.Enabled && !c.PoolExclude {
			ids = append(ids, c.ID)
		}
	}
	return m.health.AllOpen(ids)
}

func (m *Manager) coolingProfiles() []int64 {
	var out []int64
	for id, st := range m.health.Snapshot() {
		if st.Open() {
			out = append(out, id)
		}
	}
	return out
}

// SchedulerInfo returns the current scheduler state for the metrics page.
func (m *Manager) SchedulerInfo() metrics.SchedulerInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := metrics.SchedulerInfo{MaxConcurrent: m.effectiveMaxConcurrent(), Mode: m.settings.Current(context.Background()).Autoscale.Mode, Paused: m.paused, PausedReason: m.pausedReason}
	for id := range m.active {
		out.ActiveRunIDs = append(out.ActiveRunIDs, id)
	}
	out.Running = len(m.active)
	if queued, err := m.store.ListRunsByStatus(context.Background(), store.RunStatusQueued, 100); err == nil {
		out.Queued = len(queued)
		for _, q := range queued {
			out.QueueRunIDs = append(out.QueueRunIDs, q.ID)
		}
	}
	return out
}

// SchedulerState returns paused flag, pause reason, max concurrent and running count.
func (m *Manager) SchedulerState(ctx context.Context) (paused bool, reason string, maxConcurrent int, running int) {
	m.mu.Lock()
	paused = m.paused
	reason = m.pausedReason
	running = len(m.active)
	m.mu.Unlock()
	maxConcurrent = m.effectiveMaxConcurrent()
	if s := m.settings.Current(ctx); s.Autoscale.Mode == "pressure_aware" && !paused {
		cpu, mem := m.monitor.HostPressure()
		disk := m.monitor.HostDiskPercent()
		if cpu >= float64(s.Autoscale.PressureCPUHigh) || mem >= float64(s.Autoscale.PressureMemHigh) || disk >= float64(s.Autoscale.PressureDiskHigh) {
			paused = true
			reason = "主机压力保护中（CPU/内存/磁盘接近阈值）"
		}
	}
	if !paused {
		reason = ""
	}
	return
}

// Stop cancels an active run or removes a queued one.
func (m *Manager) Stop(ctx context.Context, id string) error {
	r, err := m.store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if r.Status == store.RunStatusQueued {
		err := m.store.FinishRun(ctx, id, store.RunStatusStopped, "cancelled", "", "任务取消（排队中停止）", r.Rounds, r.Restarts, r.TokensUsed)
		m.notifyRunFinished(id)
		return err
	}
	m.mu.Lock()
	ar, ok := m.active[id]
	m.mu.Unlock()
	if ok {
		ar.cancel()
		_ = m.store.UpdateRunProgress(ctx, id, r.Rounds, r.Restarts, r.TokensUsed)
		return nil
	}
	if r.Status == store.RunStatusRunning {
		return m.store.FinishRun(ctx, id, store.RunStatusStopped, "stopped_by_user", r.Summary, "任务已停止（服务重启后清理）", r.Rounds, r.Restarts, r.TokensUsed)
	}
	return nil
}

// Extend extends a run's wall-clock budget by seconds (running runs get their
// deadline timer pushed out immediately).
func (m *Manager) Extend(ctx context.Context, id string, seconds int) (*store.Run, error) {
	if seconds <= 0 || seconds > 24*3600 {
		return nil, errors.New("seconds must be between 1 and 86400")
	}
	r, err := m.store.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	updated, err := m.store.UpdateRunDuration(ctx, id, r.MaxDurationSec+seconds)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	ar := m.active[id]
	m.mu.Unlock()
	if ar != nil {
		if o := ar.orch.Load(); o != nil {
			_, _ = o.ExtendDuration(time.Duration(seconds) * time.Second)
		}
	}
	m.emitEvent(id, &store.Event{Kind: "status", Text: fmt.Sprintf("运行时长上限延长 %d 秒", seconds)})
	return updated, nil
}

// SteerRun injects a non-destructive instruction into a running (or queued) run's next model step.
func (m *Manager) SteerRun(ctx context.Context, id, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("steer text is required")
	}
	r, err := m.store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	ar := m.active[id]
	m.mu.Unlock()
	if ar != nil {
		if o := ar.orch.Load(); o != nil && o.Steer(text) {
			m.publishNote(id, "已收到调度指令（下一步生效）："+text)
			return nil
		}
	}
	if r.Status == store.RunStatusQueued || r.Status == store.RunStatusRunning {
		// Queued before Orch exists, or transient window before orch.Store: append to objective.
		updated, uerr := m.store.AppendRunObjective(ctx, id, text)
		if uerr != nil {
			return uerr
		}
		_ = updated
		m.publishNote(id, "已将调度指令附加到任务目标："+text)
		return nil
	}
	return fmt.Errorf("run %s is already in terminal state %s and cannot be steered", id, r.Status)
}

func (m *Manager) notifyRunFinished(id string) {
	r, err := m.store.GetRun(context.Background(), id)
	if err != nil {
		return
	}
	m.emitLifecycle(LifecycleEvent{Kind: "run_finished", RunID: r.ID, Target: r.Target, Status: r.Status, Summary: r.Summary, At: time.Now().UTC()})
}

// UpdateProfiles replaces the run's fallback profile chain.
func (m *Manager) UpdateProfiles(ctx context.Context, id string, ids []int64, rotate bool) (*store.Run, error) {
	for _, pid := range ids {
		if _, err := m.models.Resolve(ctx, pid); err != nil {
			return nil, fmt.Errorf("model profile %d not found", pid)
		}
	}
	return m.store.UpdateRunProfiles(ctx, id, ids, rotate)
}

// AddScope appends operator-supplied domains/CIDRs to a run and bumps its
// policy_revision so subsequent commands carry an expanded network allowlist.
func (m *Manager) AddScope(ctx context.Context, id string, domains, cidrs []string, allowPublic bool) (*store.Run, error) {
	var cleanDom []string
	for _, d := range domains {
		if ok, _ := compliance.IsForbiddenHost(d); ok {
			continue
		}
		cleanDom = append(cleanDom, d)
	}
	updated, err := m.store.AddRunScope(ctx, id, cleanStrings(cleanDom), cleanStrings(cidrs), allowPublic)
	if err != nil {
		return nil, err
	}
	m.applyPolicyToRun(updated)
	m.publishNote(id, fmt.Sprintf("已追加授权范围（当前域名 %s，CIDR %s）", strings.Join(updated.ScopeDomains, ","), strings.Join(updated.ScopeCIDRs, ",")))
	return updated, nil
}

// UpdateDenyRules replaces the run's network deny rules.
func (m *Manager) UpdateDenyRules(ctx context.Context, id string, rules []store.EgressRule) (*store.Run, error) {
	clean := make([]store.EgressRule, 0, len(rules))
	for _, r := range rules {
		k := strings.ToLower(strings.TrimSpace(r.Kind))
		p := strings.TrimSpace(r.Pattern)
		if k == "" || p == "" {
			continue
		}
		switch k {
		case "domain":
			k = "domain_suffix"
		case "ip":
			k = "exact_ip"
		case "domain_suffix", "exact_domain", "fuzzy_domain", "cidr", "exact_ip", "fuzzy_ip":
		default:
			return nil, fmt.Errorf("invalid deny rule kind %q", r.Kind)
		}
		clean = append(clean, store.EgressRule{Kind: k, Pattern: p})
	}
	clean = mergeComplianceDenyRules(clean)
	if _, err := prodsandbox.ValidateDenyRules(toProdDeny(clean)); err != nil {
		return nil, err
	}
	updated, err := m.store.UpdateRunDenyRules(ctx, id, clean)
	if err != nil {
		return nil, err
	}
	m.applyPolicyToRun(updated)
	m.publishNote(id, fmt.Sprintf("已更新网络拒绝规则（%d 条）", len(clean)))
	return updated, nil
}

func toProdDeny(in []store.EgressRule) []prodsandbox.EgressDenyRule {
	out := make([]prodsandbox.EgressDenyRule, 0, len(in))
	for _, r := range in {
		out = append(out, prodsandbox.EgressDenyRule{Kind: r.Kind, Pattern: r.Pattern})
	}
	return out
}

func (m *Manager) applyPolicyToRun(updated *store.Run) {
	m.mu.Lock()
	ar := m.active[updated.ID]
	m.mu.Unlock()
	if ar == nil {
		return
	}
	if o := ar.orch.Load(); o != nil {
		o.UpdatePolicy(updated.ScopeDomains, updated.ScopeCIDRs, updated.AllowPublicEgress, toProdDeny(updated.DenyRules))
	}
}

// execute runs one admitted run to completion.
func (m *Manager) execute(runCtx context.Context, runID string) {
	m.mu.Lock()
	ar := m.active[runID]
	m.mu.Unlock()
	if ar == nil {
		return
	}
	ctx := runCtx
	defer func() {
		ar.cancel()
		m.mu.Lock()
		delete(m.active, runID)
		m.mu.Unlock()
		close(ar.doneCh)
		m.signalScheduler()
	}()

	r, err := m.store.GetRun(context.Background(), runID)
	if err != nil {
		return
	}
	leaf := fmt.Sprintf("i%d", r.RunSeq)
	// Prepare host workspace directories for strict runner.
	if m.cfg.WorkspaceRoot != "" && m.cfg.AuditRoot != "" {
		if err := workspace.PrepareTaskRun(m.cfg.WorkspaceRoot, m.cfg.AuditRoot, r.ID, leaf); err != nil {
			m.failRun(r, "workspace_prepare_failed: "+err.Error())
			return
		}
		leafDir := filepath.Join(m.cfg.WorkspaceRoot, r.ID, leaf)
		if _, err := workspace.EnsureSkills(leafDir, m.cfg.SkillsDir); err != nil {
			m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "技能库挂载警告：" + err.Error()})
		}
	}
	// Start egress audit tailer for this run.
	m.audit.Start(ctx, r.ID)

	// Publish initial status.
	m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "任务已启动（沙箱严格隔离 + 0 审批模式）", Data: map[string]any{"status": "running"}})
	m.emitLifecycle(LifecycleEvent{Kind: "run_started", RunID: r.ID, Target: r.Target, Status: store.RunStatusRunning, At: time.Now().UTC()})

	// Resolve primary model config (for name / logging).
	mc, err := m.models.Resolve(context.Background(), r.ModelConfigID)
	if err != nil {
		m.failRun(r, "model_resolve_failed: "+err.Error())
		return
	}

	// Build the provider. Tests may inject one; production builds the failover chain.
	var provider llm.Provider
	modelName := mc.Model
	modelMaxTokens := mc.MaxTokens
	if m.cfg.InjectLLM != nil {
		provider, modelName, err = m.cfg.InjectLLM(mc)
	} else {
		st := m.settings.Current(context.Background())
		rp := m.retryPolicy()
		provider = llmcfg.BuildForRun(m.guard, llmcfg.ResolverAdapter{M: m.models}, m.usageSink, m.health,
			st.LLMPool.Enabled, st.LLMPool.BindFallback, llmcfg.GlobalRulesFromPolicy(rp), r.ModelConfigID, r.ProfileIDs)
	}
	if err != nil {
		m.failRun(r, "llm_init_failed: "+err.Error())
		return
	}
	provider = usage.NewRunTagger(provider, r.ID, func() int { return int(ar.round.Load()) })

	// Scope + revision dynamic policy: scope stays FROZEN for fingerprint stability
	// unless the user explicitly adds scope or deny rules (policy_revision changes).
	dynPolicy := func(c context.Context) (int64, []string, []string, bool, []prodsandbox.EgressDenyRule, error) {
		fresh, err := m.store.GetRun(c, r.ID)
		if err != nil {
			return 0, nil, nil, false, nil, err
		}
		if fresh.Status != store.RunStatusRunning {
			return 0, nil, nil, false, nil, context.Canceled
		}
		rev := fresh.PolicyRevision
		if rev <= 0 {
			rev = 1
		}
		return rev, fresh.ScopeDomains, fresh.ScopeCIDRs, fresh.AllowPublicEgress, toProdDeny(mergeComplianceDenyRules(fresh.DenyRules)), nil
	}

	var backend *orch.Backend
	if m.cfg.InjectBackend != nil {
		backend, err = m.cfg.InjectBackend(r, dynPolicy)
	} else {
		backend, err = orch.NewBackend(orch.BackendConfig{
			TaskID:            r.ID,
			RunDir:            leaf,
			RootDir:           "/workspace/" + leaf,
			ProdClient:        m.prodCli,
			PolicyRevision:    r.PolicyRevision,
			ScopeDomains:      r.ScopeDomains,
			ScopeCIDRs:        r.ScopeCIDRs,
			AllowPublicEgress: r.AllowPublicEgress,
			DenyRules:         toProdDeny(mergeComplianceDenyRules(r.DenyRules)),
			DynamicPolicy:     dynPolicy,
			MaxTimeoutMS:      300_000,
		})
	}
	if err != nil {
		m.failRun(r, "backend_init_failed: "+err.Error())
		return
	}

	// WorkDir for session JSONL and journal on the host side (inside DataDir, never the workspace task dir).
	workDir := filepath.Join(m.cfg.DataDir, "runs", r.ID)
	_ = os.MkdirAll(workDir, 0o755)

	brief := orch.Brief{
		Target:            r.Target,
		Prompt:            briefSanitizeWorkerPrompt(r.Objective),
		ScopeDomains:      r.ScopeDomains,
		ScopeCIDRs:        r.ScopeCIDRs,
		AllowPublicEgress: &r.AllowPublicEgress,
		DenyRules:         toOrchDeny(mergeComplianceDenyRules(r.DenyRules)),
	}

	// Always-on platform bridge: HTTP recording + asset ledger + traffic search inside sandbox.
	bridgeWorkHost := filepath.Join(m.cfg.WorkspaceRoot, r.ID, leaf, "work")
	if m.cfg.WorkspaceRoot != "" {
		_ = os.MkdirAll(bridgeWorkHost, 0o777)
		_ = os.Chmod(bridgeWorkHost, 0o777)
		_ = m.startPlatformBridge(ctx, r, bridgeWorkHost)
	}

	// External-intelligence broker (file bridge inside the sandbox work dir).
	// Always available; individual providers check settings.Intel enabled flags at call time.
	intelCfg := m.startIntelBroker(ctx, r)
	cveCfg := m.startCVEBroker(ctx, r)

	// Track progress for periodic DB flush.
	var curRounds, curRestarts int
	// Hot-handoff threshold: ~75% of the model's context window (floor 90k).
	// An explicit profile chain answers alone; otherwise the failover pool may
	// pick the smallest member, so size for the minimum window in the pool.
	windowTokens := mc.ContextWindowTokens()
	if len(r.ProfileIDs) == 0 {
		if all, lerr := m.models.ListFull(ctx); lerr == nil {
			for _, c := range all {
				if !c.Enabled || c.PoolExclude {
					continue
				}
				if w := c.ContextWindowTokens(); w > 0 && w < windowTokens {
					windowTokens = w
				}
			}
		}
	}
	contextBudget := windowTokens * 3 / 4
	if contextBudget < 90_000 {
		contextBudget = 90_000
	}
	maxRounds := r.MaxRounds
	if maxRounds <= 0 {
		maxRounds = -1 // unlimited rounds
	}
	maxDur := time.Duration(r.MaxDurationSec) * time.Second
	if r.MaxDurationSec <= 0 {
		maxDur = -1 // unlimited duration
	}
	polTail := findings.LoadPolicy(context.Background(), m.store).PromptBlock()
	orchCfg := orch.Config{
		ExtraHelpers:    map[string]string{"orch-platform": orchPlatformHelper},
		ExtraPromptTail: polTail + "\n\n" + platformPromptTail + "\n\n" + workerAutonomyPromptTail + "\n\n" + compliance.PromptBlock(),
		WorkDir:         workDir,
		Provider:        provider,
		Model:           modelName,
		Backend:         backend,
		MaxRounds:       maxRounds,
		MaxDuration:     maxDur,
		// Worker agents (fork scouts): unlimited concurrency & unlimited scout rounds by default.
		MaxHypothesisAttempts: -1, // unlimited attempts per hypothesis (only refuted by evidence)
		DeepLoop:              true,
		DeepExpansionRounds:   8,
		ForkMaxConcurrent:     0,
		ForkMaxRounds:         0,
		ForkTimeout:           0,
		ContextTokenBudget:    contextBudget,
		ModelMaxTokens:        modelMaxTokens,
		ReasoningEffort:       mc.ReasoningEffort,
		Temperature:           mc.Temperature,
		ThinkingType:          mc.ThinkingType,
		MaxTokensField:        mc.MaxTokensField,
		OnEvent: func(ev orch.Event) {
			dl := m.depthLiveFor(r.ID)
			dl.onEvent(ev)
			switch ev.Kind {
			case "round_start":
				ar.round.Store(int64(ev.Round))
				curRounds = ev.Round
				m.emitEvent(r.ID, &store.Event{Kind: "status", Text: fmt.Sprintf("第 %d 轮开始", ev.Round), Data: map[string]any{"round": ev.Round}})
				_ = m.store.UpdateRunRounds(context.Background(), r.ID, curRounds, curRestarts)
			case "restart":
				curRestarts++
				m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "上下文已自动整理恢复：" + ev.Message})
			case "claim":
				m.emitEvent(r.ID, &store.Event{Kind: "loot", Text: "🎉 宿主已确认战果：" + ev.Message})
			case "hypothesis", "hypothesis_new", "hypothesis_done", "hypothesis_closed", "fork_start", "fork_end", "deep_cycle":
				txt := ev.Message
				if len([]rune(txt)) > 1200 {
					txt = string([]rune(txt)[:1200]) + "…"
				}
				data := ev.Data
				if data == nil {
					data = map[string]any{}
				}
				data["round"] = ev.Round
				m.emitEvent(r.ID, &store.Event{Kind: ev.Kind, Text: txt, Data: data})
			case "verify":
				// Persist only verifier verdicts (not model-connection retry chatter)
				vs, _ := ev.Data["verdict_status"].(string)
				if vs != "" {
					txt := ev.Message
					if len([]rune(txt)) > 800 {
						txt = string([]rune(txt)[:800]) + "…"
					}
					m.emitEvent(r.ID, &store.Event{Kind: "verify", Text: txt, Data: ev.Data})
				}
			case "status":
				// Persist deep-expansion status messages (not noisy per-step status)
				if strings.Contains(ev.Message, "深度") {
					m.emitEvent(r.ID, &store.Event{Kind: "status", Text: ev.Message, Data: map[string]any{"round": ev.Round, "is_deep": true}})
				}
			}
		},
		OnVerdict: func(v orch.Verdict) {
			kind := "vuln"
			if strings.HasPrefix(v.Key, "cred:") {
				kind = "credential"
			}
			qual := ""
			if v.Status == orch.VerdictVerified {
				qual = "qualified"
			} else if v.Status == orch.VerdictSealed {
				qual = "sealed"
			}
			pol := findings.LoadPolicy(context.Background(), m.store)
			cat, sev := pol.Classify(kind, v.VulnClass, "", v.Plain, v.Severity)
			title := shortFindingTitle(v.Plain, v.VulnClass)
			_ = m.store.UpsertLoot(context.Background(), &store.Loot{
				RunID:          r.ID,
				DedupKey:       v.Key,
				Kind:           kind,
				Target:         v.Target,
				VulnClass:      v.VulnClass,
				Title:          title,
				Category:       cat,
				Severity:       sev,
				SeveritySource: "auto",
				Plain:          v.Plain,
				Fix:            v.Fix,
				Evidence:       v.PoCEvidence,
				Verdict:        string(v.Status),
				Qualification:  qual,
				SpendUSD:       v.SpendUSD,
				SpendKnown:     v.SpendKnown,
				Reason:         v.Reason,
				Occurrences:    v.Occurrences,
			})
			if v.Status == orch.VerdictVerified {
				platformtools.New(m.store).RecordLootAsset(context.Background(), &store.Loot{RunID: r.ID, Target: v.Target, Plain: v.Plain, VulnClass: v.VulnClass, Category: cat})
				m.emitEvent(r.ID, &store.Event{Kind: "loot", Text: "确认战果：" + v.Plain, Data: map[string]any{"verdict": v.Status, "target": v.Target, "plain": v.Plain, "severity": sev, "category": cat}})
				m.emitLifecycle(LifecycleEvent{Kind: "run_loot", RunID: r.ID, Target: v.Target, VulnType: firstNonEmpty(v.VulnClass, kind), Severity: sev, Summary: v.Plain, At: time.Now().UTC()})
				m.notify.Emit(context.Background(), notify.Event{Kind: "loot_verified", RunID: r.ID, Title: "新确认战果：" + firstNonEmpty(v.VulnClass, kind), Summary: v.Plain})
			}
		},
		OnToolActivity: func(agentLabel string, call llm.Block, res kernelTool.Result) {
			cmdStr := extractCommandFromArgs(call)
			header := fmt.Sprintf("[%s] $ %s", agentLabel, cmdStr)
			outTxt := res.Content
			if len([]rune(outTxt)) > 6000 {
				outTxt = string([]rune(outTxt)[:6000]) + "\n…（输出过长已截断）"
			}
			m.emitEvent(r.ID, &store.Event{
				Kind: "command",
				Text: header + "\n" + outTxt,
				Data: map[string]any{"agent": agentLabel, "tool": call.Name, "command": cmdStr, "is_error": res.IsError},
			})
		},
	}

	if intelCfg != nil {
		intelCfg(&orchCfg)
	}
	if cveCfg != nil {
		cveCfg(&orchCfg)
	}

	// Reload latest row in case user edited scope before slot acquired.
	if latest, lerr := m.store.GetRun(context.Background(), r.ID); lerr == nil {
		r = latest
	}

	o, err := orch.New(orchCfg, brief)
	if err != nil {
		m.failRun(r, "orch_init_failed: "+err.Error())
		return
	}
	ar.orch.Store(o)

	rep, runErr := o.Run(ctx)

	finalStatus := store.RunStatusDone
	errMsg := ""
	stopReason := rep.StopReason
	switch {
	case runErr != nil:
		finalStatus = store.RunStatusError
		errMsg = runErr.Error()
	case stopReason == "cancelled":
		finalStatus = store.RunStatusStopped
		errMsg = "用户手动停止"
	case stopReason == "timeout":
		finalStatus = store.RunStatusStopped
		errMsg = "运行超时（达到 MaxDuration 上限）"
	case stopReason == "max_rounds":
		finalStatus = store.RunStatusStopped
		errMsg = "达到最大轮数上限"
	case strings.HasPrefix(stopReason, "error:") || strings.HasPrefix(stopReason, "backend_init_error:"):
		finalStatus = store.RunStatusError
		errMsg = stopReason
	}
	summary := rep.SummaryLine
	if ferr := m.store.FinishRun(context.Background(), r.ID, finalStatus, stopReason, summary, errMsg, rep.Rounds, rep.Restarts, rep.TokensUsed); ferr != nil {
		m.emitEvent(r.ID, &store.Event{Kind: "error", Text: "终态写库失败：" + ferr.Error(), Data: map[string]any{"status": finalStatus, "stop_reason": stopReason}})
	}
	m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "任务结束：" + summary, Data: map[string]any{"status": finalStatus, "summary": summary, "stop_reason": stopReason}})
	m.notify.Emit(context.Background(), notify.Event{Kind: "run_done", RunID: r.ID, Title: "任务结束：" + r.Target, Summary: summary})
	m.emitLifecycle(LifecycleEvent{Kind: "run_finished", RunID: r.ID, Target: r.Target, Status: finalStatus, Summary: summary, At: time.Now().UTC()})
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func toOrchDeny(in []store.EgressRule) []orch.DenyRule {
	out := make([]orch.DenyRule, 0, len(in))
	for _, r := range in {
		out = append(out, orch.DenyRule{Kind: r.Kind, Pattern: r.Pattern})
	}
	return out
}

func (m *Manager) failRun(r *store.Run, msg string) {
	_ = m.store.FinishRun(context.Background(), r.ID, store.RunStatusError, "error", "", msg, 0, 0, 0)
	m.emitEvent(r.ID, &store.Event{Kind: "error", Text: "任务启动失败：" + msg})
	m.emitLifecycle(LifecycleEvent{Kind: "run_finished", RunID: r.ID, Target: r.Target, Status: store.RunStatusError, Summary: msg, At: time.Now().UTC()})
}

// DeleteRun removes a finished run (row + work directory). Refuses active runs.
func (m *Manager) DeleteRun(ctx context.Context, id string) error {
	r, err := m.store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	_, live := m.active[id]
	m.mu.Unlock()
	if live {
		return errors.New("run is still active; stop it first")
	}
	if r.Status == store.RunStatusQueued || r.Status == store.RunStatusRunning {
		return errors.New("run is still active; stop it first")
	}
	if err := m.store.DeleteRun(ctx, id); err != nil {
		return err
	}
	m.cleanupRunDirs(id)
	return nil
}

// Recover requeues orphaned 'running' (and previously server_restarted) rows so work resumes after restart.
func (m *Manager) Recover(ctx context.Context) error {
	n, err := m.store.RecoverInterruptedRuns(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		fmt.Fprintf(os.Stderr, "[safeguard-next] requeued %d interrupted running tasks for resume after restart\n", n)
	}
	return nil
}

// PoolStatus describes the global failover chain and each profile's health.
type PoolMember struct {
	ProfileID    int64  `json:"profile_id"`
	Name         string `json:"name"`
	Model        string `json:"model"`
	Format       string `json:"format"`
	Priority     int    `json:"priority"`
	Active       bool   `json:"active"`
	Excluded     bool   `json:"excluded"`
	Enabled      bool   `json:"enabled"`
	State        string `json:"state"` // ok | degraded | tripped
	Fails        int    `json:"fails"`
	Trips        int    `json:"trips"`
	CooldownSecs int    `json:"cooldown_secs"`
	LastError    string `json:"last_error,omitempty"`
	LastAt       string `json:"last_at,omitempty"`
}

// PoolStatusResult is the /api/llm/pool body.
type PoolStatusResult struct {
	Enabled      bool         `json:"enabled"`
	BindFallback bool         `json:"bind_fallback"`
	BreakerAfter int          `json:"breaker_after"`
	CooldownSec  int          `json:"cooldown_sec"`
	Chain        []PoolMember `json:"chain"`
}

// PoolStatus builds the current pool view.
func (m *Manager) PoolStatus(ctx context.Context) (PoolStatusResult, error) {
	s := m.settings.Current(ctx)
	cfg := m.settings.Current(ctx)
	out := PoolStatusResult{Enabled: s.LLMPool.Enabled, BindFallback: s.LLMPool.BindFallback, BreakerAfter: cfg.LLMPool.BreakerAfter, CooldownSec: cfg.LLMPool.CooldownSec}
	all, err := m.models.ListFull(ctx)
	if err != nil {
		return out, err
	}
	// Sort: active first, then priority DESC, then id ASC.
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			a, b := all[i], all[j]
			if (b.IsDefault && !a.IsDefault) ||
				(b.IsDefault == a.IsDefault && (b.Priority > a.Priority || (b.Priority == a.Priority && b.ID < a.ID))) {
				all[i], all[j] = b, a
			}
		}
	}
	for _, c := range all {
		st := m.health.Get(c.ID)
		pm := PoolMember{ProfileID: c.ID, Name: c.Name, Model: c.Model, Format: c.Format, Priority: c.Priority,
			Active: c.IsDefault, Excluded: c.PoolExclude, Enabled: c.Enabled, Fails: st.Fails, Trips: st.Trips,
			CooldownSecs: st.CooldownSecs(), LastError: st.LastError}
		switch {
		case st.Open():
			pm.State = "tripped"
		case st.Fails > 0:
			pm.State = "degraded"
		default:
			pm.State = "ok"
		}
		if !st.LastAt.IsZero() {
			pm.LastAt = st.LastAt.UTC().Format(time.RFC3339)
		}
		out.Chain = append(out.Chain, pm)
	}
	return out, nil
}

// ResetPool clears breaker state for one profile (or all when id == 0).
func (m *Manager) ResetPool(id int64) {
	m.health.Reset(id)
	if id == 0 {
		for pid := range m.health.Snapshot() {
			_ = m.store.DeleteLLMHealth(context.Background(), pid)
		}
	} else {
		_ = m.store.DeleteLLMHealth(context.Background(), id)
	}
	m.signalScheduler()
}

// retryPolicy returns the stored global retry policy (defaults when unset).
func (m *Manager) retryPolicy() models.RetryPolicy {
	s := m.settings.Current(context.Background())
	var p models.RetryPolicy
	if len(s.LLMRetry) > 0 {
		_ = json.Unmarshal(s.LLMRetry, &p)
	}
	return p
}

// RetryPolicy returns the current global retry policy.
func (m *Manager) RetryPolicy() models.RetryPolicy { return m.retryPolicy() }

// SaveRetryPolicy validates and stores the global retry policy.
func (m *Manager) SaveRetryPolicy(ctx context.Context, p models.RetryPolicy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	b, _ := json.Marshal(p)
	_, err := m.settings.Update(ctx, json.RawMessage(`{"llm_retry":`+string(b)+`}`))
	if err == nil {
		m.applyPoolPolicy()
	}
	return err
}

// --- intel helper + broker ---

func (m *Manager) startIntelBroker(ctx context.Context, r *store.Run) func(*orch.Config) {
	return func(cfg *orch.Config) {
		if cfg.ExtraHelpers == nil {
			cfg.ExtraHelpers = map[string]string{}
		}
		cfg.ExtraHelpers["orch-intel"] = orchIntelHelper
		cfg.ExtraPromptTail = strings.TrimSpace(cfg.ExtraPromptTail + "\n\n" + intelPromptTail)
		if m.cfg.WorkspaceRoot == "" {
			return
		}
		leaf := fmt.Sprintf("i%d", r.RunSeq)
		// Host path of the sandbox work directory (mounted identically into the runner).
		hostWork := filepath.Join(m.cfg.WorkspaceRoot, r.ID, leaf, "work")
		intelDir := filepath.Join(hostWork, ".intel")
		for _, d := range []string{intelDir, filepath.Join(intelDir, "req"), filepath.Join(intelDir, "res")} {
			_ = os.MkdirAll(d, 0o1777)
			_ = os.Chmod(d, 0o1777)
		}
		go m.runIntelBroker(ctx, hostWork)
	}
}

const intelPromptTail = `External intelligence helper (only if the host enabled it for this run):
- ./.orch-bin/orch-intel web_search "<query>"        — web search results (JSON)
- ./.orch-bin/orch-intel shodan search "<query>"     — Shodan host search
- ./.orch-bin/orch-intel shodan host <ip>            — Shodan host details
- ./.orch-bin/orch-intel fofa '<query>'              — FOFA asset search
The helper is a plain Python script run via bash; it sends the query to the host (which holds the API keys) and prints JSON results. Use it for passive OSINT on the target; it does not consume the sandbox network scope.`

func (m *Manager) runIntelBroker(ctx context.Context, workDir string) {
	intelRoot := filepath.Join(workDir, ".intel")
	reqDir := filepath.Join(intelRoot, "req")
	resDir := filepath.Join(intelRoot, "res")
	for _, d := range []string{intelRoot, reqDir, resDir} {
		_ = os.MkdirAll(d, 0o1777)
		_ = os.Chmod(d, 0o1777)
	}
	t := time.NewTicker(400 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		entries, err := os.ReadDir(reqDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			reqPath := filepath.Join(reqDir, e.Name())
			raw, rerr := os.ReadFile(reqPath)
			if rerr != nil {
				continue
			}
			_ = os.Remove(reqPath) // claim
			var req struct {
				ID  string `json:"id"`
				Cmd string `json:"cmd"`
			}
			_ = json.Unmarshal(raw, &req)
			id := strings.TrimSuffix(e.Name(), ".json")
			if !isSafeBridgeID(id) {
				continue
			}
			resp := map[string]any{"id": id, "ok": false}
			cctx, cancel := context.WithTimeout(ctx, 35*time.Second)
			out, xerr := m.intel.Execute(cctx, req.Cmd)
			cancel()
			if xerr != nil {
				resp["error"] = xerr.Error()
			} else {
				resp["ok"] = true
				resp["output"] = out
			}
			b, _ := json.Marshal(resp)
			_ = os.MkdirAll(resDir, 0o1777)
			tmp := filepath.Join(resDir, id+".json.tmp")
			if os.WriteFile(tmp, b, 0o666) == nil {
				_ = os.Chmod(tmp, 0o666)
				_ = os.Rename(tmp, filepath.Join(resDir, id+".json"))
			}
		}
	}
}

const orchIntelHelper = `#!/usr/bin/env python3
"""orch-intel: ask the host for external intelligence (web search / Shodan / FOFA).

Usage:
  orch-intel web_search "<query>"
  orch-intel shodan search "<query>"
  orch-intel shodan host <ip>
  orch-intel shodan info
  orch-intel fofa '<query>'

The script writes a request file under .intel/req/, waits for the host to place
the JSON answer under .intel/res/ (up to 36 seconds, inside the 45s bash timeout) and prints it.
"""
import json, os, sys, time, uuid

# .orch-bin lives under the sandbox work root (work/.orch-bin/orch-intel)
_script_dir = os.path.dirname(os.path.abspath(__file__))
if os.path.basename(_script_dir) == '.orch-bin':
    BASE = os.path.join(os.path.dirname(_script_dir), '.intel')
else:
    BASE = os.path.join(os.getcwd(), '.intel')
REQ = os.path.join(BASE, 'req')
RES = os.path.join(BASE, 'res')

def main():
    args = sys.argv[1:]
    if not args or args[0] in ('-h', '--help'):
        print(__doc__)
        return 0
    cmd = ' '.join(args).strip()
    os.makedirs(REQ, exist_ok=True)
    rid = uuid.uuid4().hex
    req_path = os.path.join(REQ, rid + '.json')
    tmp = req_path + '.tmp'
    with open(tmp, 'w', encoding='utf-8') as f:
        json.dump({'id': rid, 'cmd': cmd}, f)
    os.rename(tmp, req_path)
    res_path = os.path.join(RES, rid + '.json')
    deadline = time.time() + 36
    while time.time() < deadline:
        if os.path.exists(res_path):
            try:
                data = json.load(open(res_path, encoding='utf-8'))
            finally:
                try:
                    os.remove(res_path)
                except OSError:
                    pass
            if data.get('ok'):
                print(data.get('output', ''))
                return 0
            print('ERROR: ' + str(data.get('error', 'unknown error')))
            return 1
        time.sleep(0.25)
    print('ERROR: host did not answer the intel request within 36s')
    return 2

if __name__ == '__main__':
    sys.exit(main())
`

func newRunID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "r" + time.Now().Format("060102150405") + strings.ToLower(hex.EncodeToString(b[:]))
}

func deriveDomains(target string) []string {
	s := strings.TrimSpace(target)
	for _, pre := range []string{"https://", "http://"} {
		if idx := strings.Index(s, pre); idx >= 0 {
			rest := s[idx+len(pre):]
			end := len(rest)
			for j, ch := range rest {
				if ch == '/' || ch == ' ' || ch == ',' || ch == '\n' {
					end = j
					break
				}
			}
			h := rest[:end]
			if colon := strings.LastIndexByte(h, ':'); colon > 0 {
				h = h[:colon]
			}
			if strings.Contains(h, ".") {
				return []string{strings.ToLower(h)}
			}
		}
	}
	var out []string
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool {
		return !(r == '.' || r == '-' || r == '*' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) {
		tok = strings.TrimPrefix(tok, "*.")
		if strings.Contains(tok, ".") {
			hasLetter := false
			ok := true
			for _, ch := range tok {
				if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
					hasLetter = true
				} else if ch == '.' || ch == '-' || (ch >= '0' && ch <= '9') {
					continue
				} else {
					ok = false
				}
			}
			if ok && hasLetter {
				out = append(out, strings.ToLower(tok))
			}
		}
	}
	return out
}

func extractCommandFromArgs(call llm.Block) string {
	if call.Name != "bash" {
		return call.Name + " " + clipStr(call.ArgumentsJSON, 200)
	}
	var a struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(call.ArgumentsJSON), &a); err == nil && a.Command != "" {
		return clipStr(strings.TrimSpace(a.Command), 2000)
	}
	return clipStr(call.ArgumentsJSON, 300)
}

func cleanStrings(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func clipStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func shortFindingTitle(plain, vulnClass string) string {
	p := strings.TrimSpace(plain)
	// Take first sentence/clause up to 48 runes.
	for _, sep := range []string{"。", "；", "\n", ". "} {
		if idx := strings.Index(p, sep); idx > 0 {
			p = p[:idx]
			break
		}
	}
	r := []rune(p)
	if len(r) > 48 {
		p = string(r[:48]) + "…"
	}
	if p == "" {
		return vulnClass
	}
	return p
}

// SkillsDir returns the configured skills library directory.
func (m *Manager) SkillsDir() string { return m.cfg.SkillsDir }

// DataDir returns the host data directory root.
func (m *Manager) DataDir() string { return m.cfg.DataDir }

const workerAutonomyPromptTail = `## 自主目标决策纪律（worker autonomy）
- 如果任务目标或主题是宽泛的方向（例如某个技术栈、某类资产主题、某个行业面），你不是只能被动等待一个精确域名：你有权、也有责任自己通过公开检索（orch-intel web_search / Shodan、GitHub/公开代码托管、Shodan 测绘、证书透明度日志 crt.sh 等）去发现、枚举并确定具体的目标域名、IP、Bucket、APK 包名或代码仓库。
- 你所在的沙箱默认已允许访问公网（AllowPublicEgress=true），network scope 只是默认白名单而非「禁止探索其它公网目标」的限制；内网/回环/云元数据地址由平台硬性保护无需尝试。
- CVE 驱动优先于公开泄露捡垃圾：主线必须围绕「指纹测绘精确产品+版本（httpx -tech-detect / banner / 接口响应头 / JS 静态资源指纹）→ 用 ./.orch-bin/orch-cve search 精确匹配受影响 CVE → 用 orch-cve poc 拉取公开 PoC 并审计改造验证 → 基于已得立足点链式深挖」。严禁把几十轮预算耗在盲搜 GitHub Gist / HuggingFace 公开泄露 Key 上（产出极低且蜜罐多），泄露搜索仅作极少量的顺带补充。
- 持续开拓与换路：一条路径已确认死路或被明确证伪时，总结排除原因并立即切换到其它假设或目标面，不要对同一个公开站点反复翻页/重复请求空转；发现已验证的真实可利用战果及时 CLAIM，发现新资产随时用 orch-platform record_assets 入库。
- 不要因为「没有主人指定具体域名」就停下来不干活。`

// mergeComplianceDenyRules merges non-disableable platform exclusion rules into run deny rules.
func mergeComplianceDenyRules(userRules []store.EgressRule) []store.EgressRule {
	seen := map[store.EgressRule]bool{}
	out := make([]store.EgressRule, 0, len(userRules)+300)
	for _, r := range userRules {
		k := strings.ToLower(strings.TrimSpace(r.Kind))
		switch k {
		case "domain":
			k = "domain_suffix"
		case "ip":
			k = "exact_ip"
		}
		cr := store.EgressRule{Kind: k, Pattern: strings.TrimSpace(r.Pattern)}
		if cr.Pattern != "" && !seen[cr] {
			seen[cr] = true
			out = append(out, cr)
		}
	}
	for _, cr := range compliance.DenyRules() {
		r := store.EgressRule{Kind: cr.Kind, Pattern: cr.Pattern}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

func briefSanitizeWorkerPrompt(obj string) string {
	return briefpkg.SanitizeForWorker(obj)
}
