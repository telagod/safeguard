// Package settings persists platform-level settings (network egress, external
// intelligence providers, autoscaling, retention, notifications) as one JSON
// document plus an encrypted secrets document. Secrets never leave the server;
// the public view only reports whether each secret is set and a short hint.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
)

// Egress settings (advanced network isolation).
type Egress struct {
	Mode              string `json:"mode"` // direct | proxy | pool | blocked
	RotateMode        string `json:"rotate_mode"`
	RotateIntervalSec int    `json:"rotate_interval_sec"`
	SkipUnhealthy     bool   `json:"skip_unhealthy"`
	PrivateProxy      string `json:"private_proxy,omitempty"`
	GlobalProxy       string `json:"global_proxy,omitempty"` // optional single manual proxy (mode=proxy)
}

// WebSearch settings.
type WebSearch struct {
	Enabled       bool   `json:"enabled"`
	Provider      string `json:"provider"` // ddgs | brave-free | tavily | keenable
	BraveKey      string `json:"brave_key,omitempty"`
	TavilyKey     string `json:"tavily_key,omitempty"`
	KeenableKey   string `json:"keenable_key,omitempty"`
	KeenableTitle string `json:"keenable_title,omitempty"`
	Proxy         string `json:"proxy,omitempty"`
}

// Shodan settings.
type Shodan struct {
	Enabled bool   `json:"enabled"`
	APIKey  string `json:"api_key,omitempty"`
	Proxy   string `json:"proxy,omitempty"`
}

// Fofa settings.
type Fofa struct {
	Enabled bool   `json:"enabled"`
	Email   string `json:"email,omitempty"`
	APIKey  string `json:"api_key,omitempty"`
	Proxy   string `json:"proxy,omitempty"`
}

// Intel groups the external intelligence providers.
type Intel struct {
	WebSearch WebSearch `json:"web_search"`
	Shodan    Shodan    `json:"shodan"`
	Fofa      Fofa      `json:"fofa"`
}

// Autoscale settings.
type Autoscale struct {
	Mode             string `json:"mode"` // off | queue_only | pressure_aware
	MaxConcurrent    int    `json:"max_concurrent_runs"`
	MinConcurrent    int    `json:"min_concurrent_runs"`
	MaxConcurrentCap int    `json:"max_concurrent_cap"`
	PressureCPUHigh  int    `json:"pressure_cpu_high"`
	PressureMemHigh  int    `json:"pressure_mem_high"`
	PressureDiskHigh int    `json:"pressure_disk_high"`
	// TargetLeaseEnabled serializes runs sharing a target host (default true,
	// prevents WAF bans and polluted baselines). Set false for parallel depth on one host.
	TargetLeaseEnabled bool `json:"target_lease_enabled"`
}

// Retention settings (days; 0 = keep forever).
type Retention struct {
	UsageDays  int `json:"usage_days"`
	EventsDays int `json:"events_days"`
	EgressDays int `json:"egress_days"`
	// RunDays prunes ONLY L3 large workspace intermediates older than N days;
	// L0 (credentials/loot/PoC) and L1 (reports/NOTES/ledger/sessions) are NEVER deleted.
	RunDays int `json:"run_days"`

	DiskSoftPercent     int `json:"disk_soft_percent,omitempty"`     // default 62
	DiskHardPercent     int `json:"disk_hard_percent,omitempty"`     // default 72
	SessionCompressDays int `json:"session_compress_days,omitempty"` // default 3
	HTTPKeepDays        int `json:"http_keep_days,omitempty"`        // default 7
}

// Notify global settings.
type Notify struct {
	Enabled           bool   `json:"enabled"`
	PublicBaseURL     string `json:"public_base_url,omitempty"`
	DigestIntervalMin int    `json:"digest_interval_min"`
	SummaryMaxRunes   int    `json:"summary_max_runes"`
}

// LLMPool global failover settings.
type LLMPool struct {
	Enabled      bool `json:"enabled"`
	BindFallback bool `json:"bind_fallback"`
	BreakerAfter int  `json:"breaker_after"` // consecutive transient failures (0=default 3)
	CooldownSec  int  `json:"cooldown_sec"`  // fixed cooldown override (0=ladder 1m/5m/30m)
}

// Defaults for new runs.
// Defaults for new runs. MaxRounds = 0 means unlimited rounds; MaxDurationSec = 0 means no wall-clock cap.
type Defaults struct {
	MaxRounds      int `json:"max_rounds"`
	MaxDurationSec int `json:"max_duration_sec"`
}

// Agents configures the conversational main agent and the supervisor agent.
type Agents struct {
	ChatProfileID                int64  `json:"chat_profile_id"`       // 0 = active pool default
	SupervisorProfileID          int64  `json:"supervisor_profile_id"` // 0 = active pool default
	AutoLaunchEnabled            bool   `json:"auto_launch_enabled"`
	StrictSupervisorDispatch     bool   `json:"strict_supervisor_dispatch"` // true: HTTP POST /api/runs also delegates to supervisor
	AutoApproveMaxConcurrentRuns int    `json:"auto_approve_max_concurrent_runs"`
	SupervisorAutoReply          bool   `json:"supervisor_auto_reply"` // forward supervisor summaries into chats
	SoulOverrides                string `json:"soul_overrides"`
	// BotMaxSteps caps tool-loop steps inside one Bot turn (0 = default 40).
	BotMaxSteps int `json:"bot_max_steps"`
	// BotTurnTimeoutSec caps one Bot turn wall-clock (0 = default 900s).
	BotTurnTimeoutSec int `json:"bot_turn_timeout_sec"`
	// AutonomyMode: "full_auto" (default — bots act immediately, all actions published to the activity feed)
	// or "supervised" (manual approval cards for over-threshold actions).
	AutonomyMode string `json:"autonomy_mode"`
	// PatrolMinutes is the cadence of the stale-item patrol loop (0 = default 5).
	PatrolMinutes int `json:"patrol_minutes"`
	// PatrolStaleMinutes is how long an open item may sit without activity before
	// the patrol wakes its owner bot (0 = default 30).
	PatrolStaleMinutes int `json:"patrol_stale_minutes"`
	// PatrolBackoffMinutes doubles per consecutive patrol wake for the same item,
	// capped at PatrolBackoffCapMinutes (0 = defaults 60 / 480).
	PatrolBackoffMinutes    int `json:"patrol_backoff_minutes"`
	PatrolBackoffCapMinutes int `json:"patrol_backoff_cap_minutes"`
	// KnowledgeRetrieval enables cross-bot knowledge search for agent turns.
	KnowledgeRetrieval bool `json:"knowledge_retrieval"`
	// AutoModelSelect picks each bot's model profile from historical per-profile
	// success rate / latency instead of the static default (0 = off).
	AutoModelSelect bool `json:"auto_model_select"`

	// Stagnation watchdog (DeepLoop has NO round/time cap; these govern graceful
	// exit only when a run stops producing progress or its sandbox dies).
	// 0 = built-in defaults (45m soft nudge, 120m hard exit, 10m nudge cadence,
	// 6 consecutive timeouts within 30m, 8 consecutive backend errors).
	StagnationNoProgressMin int `json:"stagnation_no_progress_min"`
	StagnationHardExitMin   int `json:"stagnation_hard_exit_min"`
	StagnationNudgeMin      int `json:"stagnation_nudge_min"`
	SandboxStallTimeouts    int `json:"sandbox_stall_timeouts"`
	SandboxStallWindowMin   int `json:"sandbox_stall_window_min"`
	SandboxErrorBurst       int `json:"sandbox_error_burst"`
}

// Settings is the full settings document (secrets included, server-side only).
type Settings struct {
	Egress    Egress    `json:"egress"`
	Intel     Intel     `json:"intel"`
	Autoscale Autoscale `json:"autoscale"`
	Retention Retention `json:"retention"`
	Notify    Notify    `json:"notify"`
	LLMPool   LLMPool   `json:"llm_pool"`
	Defaults  Defaults  `json:"defaults"`
	Agents    Agents    `json:"agents"`
	// LLMRetry is the global retry policy (stored as JSON).
	LLMRetry json.RawMessage `json:"llm_retry,omitempty"`
}

// Default returns the built-in defaults.
func Default() Settings {
	return Settings{
		Egress: Egress{Mode: "direct", RotateMode: "off", RotateIntervalSec: 300, SkipUnhealthy: true},
		Intel: Intel{
			WebSearch: WebSearch{Enabled: false, Provider: "ddgs", KeenableTitle: "SAFEGUARD"},
		},
		Autoscale: Autoscale{Mode: "queue_only", MaxConcurrent: 32, MinConcurrent: 1, MaxConcurrentCap: 128, PressureCPUHigh: 85, PressureMemHigh: 85, PressureDiskHigh: 90, TargetLeaseEnabled: false},
		Retention: Retention{UsageDays: 365, EventsDays: 60, EgressDays: 60, RunDays: 30},
		Notify:    Notify{Enabled: true, DigestIntervalMin: 30, SummaryMaxRunes: 120},
		LLMPool:   LLMPool{Enabled: true, BindFallback: false, BreakerAfter: 3, CooldownSec: 0},
		Defaults:  Defaults{MaxRounds: 0, MaxDurationSec: 0},
		Agents: Agents{
			AutonomyMode:      "full_auto",
			AutoLaunchEnabled: true, AutoApproveMaxConcurrentRuns: 0,
			SupervisorAutoReply: true,
			BotMaxSteps:         0, BotTurnTimeoutSec: 0,
			PatrolMinutes:           5,
			PatrolStaleMinutes:      30,
			PatrolBackoffMinutes:    60,
			PatrolBackoffCapMinutes: 480,
			KnowledgeRetrieval:      true,
			StagnationNoProgressMin: 45,
			StagnationHardExitMin:   120,
			StagnationNudgeMin:      10,
			SandboxStallTimeouts:    6,
			SandboxStallWindowMin:   30,
			SandboxErrorBurst:       8,
		},
	}
}

// secretKeys lists the JSON paths of secret fields (dot-separated).
var secretKeys = []string{
	"egress.private_proxy",
	"egress.global_proxy",
	"intel.web_search.brave_key",
	"intel.web_search.tavily_key",
	"intel.web_search.keenable_key",
	"intel.web_search.proxy",
	"intel.shodan.api_key",
	"intel.shodan.proxy",
	"intel.fofa.api_key",
	"intel.fofa.proxy",
}

// PublicView is the API-safe view: secrets removed, with *_set flags and hints.
type PublicView struct {
	Egress    PublicEgress    `json:"egress"`
	Intel     PublicIntel     `json:"intel"`
	Autoscale Autoscale       `json:"autoscale"`
	Retention Retention       `json:"retention"`
	Notify    Notify          `json:"notify"`
	LLMPool   LLMPool         `json:"llm_pool"`
	Defaults  Defaults        `json:"defaults"`
	Agents    Agents          `json:"agents"`
	LLMRetry  json.RawMessage `json:"llm_retry,omitempty"`
}

// PublicEgress hides proxy credentials.
type PublicEgress struct {
	Mode              string `json:"mode"`
	RotateMode        string `json:"rotate_mode"`
	RotateIntervalSec int    `json:"rotate_interval_sec"`
	SkipUnhealthy     bool   `json:"skip_unhealthy"`
	PrivateProxySet   bool   `json:"private_proxy_set"`
	PrivateProxyHint  string `json:"private_proxy_hint,omitempty"`
	GlobalProxySet    bool   `json:"global_proxy_set"`
	GlobalProxyHint   string `json:"global_proxy_hint,omitempty"`
}

// PublicWebSearch hides keys.
type PublicWebSearch struct {
	Enabled         bool   `json:"enabled"`
	Provider        string `json:"provider"`
	BraveKeySet     bool   `json:"brave_key_set"`
	BraveKeyHint    string `json:"brave_key_hint,omitempty"`
	TavilyKeySet    bool   `json:"tavily_key_set"`
	TavilyKeyHint   string `json:"tavily_key_hint,omitempty"`
	KeenableKeySet  bool   `json:"keenable_key_set"`
	KeenableKeyHint string `json:"keenable_key_hint,omitempty"`
	KeenableTitle   string `json:"keenable_title,omitempty"`
	ProxySet        bool   `json:"proxy_set"`
	ProxyHint       string `json:"proxy_hint,omitempty"`
}

// PublicShodan hides API key.
type PublicShodan struct {
	Enabled    bool   `json:"enabled"`
	APIKeySet  bool   `json:"api_key_set"`
	APIKeyHint string `json:"api_key_hint,omitempty"`
	ProxySet   bool   `json:"proxy_set"`
	ProxyHint  string `json:"proxy_hint,omitempty"`
}

// PublicFofa hides API key.
type PublicFofa struct {
	Enabled    bool   `json:"enabled"`
	Email      string `json:"email,omitempty"`
	APIKeySet  bool   `json:"api_key_set"`
	APIKeyHint string `json:"api_key_hint,omitempty"`
	ProxySet   bool   `json:"proxy_set"`
	ProxyHint  string `json:"proxy_hint,omitempty"`
}

// PublicIntel groups public intel views.
type PublicIntel struct {
	WebSearch PublicWebSearch `json:"web_search"`
	Shodan    PublicShodan    `json:"shodan"`
	Fofa      PublicFofa      `json:"fofa"`
}

// Hint returns a short masked hint (last 4 chars) or "".
func Hint(secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return ""
	}
	if len(secret) <= 4 {
		return "…"
	}
	return "…" + secret[len(secret)-4:]
}

// Store is the persistence interface (implemented by *store.Store).
type Store interface {
	GetSetting(ctx context.Context, key string) (value []byte, enc string, found bool, err error)
	SetSetting(ctx context.Context, key string, value any, enc string) error
}

// Manager loads/saves settings and keeps a cached plaintext copy.
type Manager struct {
	st  Store
	box *models.SecretBox

	mu     sync.RWMutex
	cur    Settings
	loaded bool
}

// NewManager builds a settings manager.
func NewManager(st Store, box *models.SecretBox) *Manager {
	return &Manager{st: st, box: box, cur: Default()}
}

const (
	keyPublic  = "platform_settings"
	keySecrets = "platform_settings_secrets"
)

// Load reads the persisted settings (or defaults) into the cache.
func (m *Manager) Load(ctx context.Context) (Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadLocked(ctx)
}

func (m *Manager) loadLocked(ctx context.Context) (Settings, error) {
	s := Default()
	if raw, _, found, err := m.st.GetSetting(ctx, keyPublic); err != nil {
		return s, err
	} else if found && len(raw) > 0 {
		if uerr := json.Unmarshal(raw, &s); uerr != nil {
			return s, fmt.Errorf("settings corrupt: %w", uerr)
		}
	}
	if _, enc, found, err := m.st.GetSetting(ctx, keySecrets); err != nil {
		return s, err
	} else if found && enc != "" {
		if plain, derr := m.box.Decrypt(enc); derr == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &s)
		}
	}
	s = withDefaults(s)
	// Platform policy: always full auto — owner does not manually approve.
	s.Agents.AutonomyMode = "full_auto"
	// One-time migration from the legacy capped defaults (200 rounds, 2–4h cap, 3 workers)
	// to the operator's requested unlimited policy. Users can still set explicit caps later.
	const unlimitedMigratedKey = "unlimited_policy_migrated_v1"
	if _, _, found, _ := m.st.GetSetting(ctx, unlimitedMigratedKey); !found {
		if s.Defaults.MaxRounds == 200 {
			s.Defaults.MaxRounds = 0
		}
		if s.Defaults.MaxDurationSec == 14400 || s.Defaults.MaxDurationSec == 7200 {
			s.Defaults.MaxDurationSec = 0
		}
		if s.Autoscale.MaxConcurrent == 3 {
			s.Autoscale.MaxConcurrent = 32
		}
		if s.Agents.AutoApproveMaxConcurrentRuns == 3 {
			s.Agents.AutoApproveMaxConcurrentRuns = 0
		}
		_ = m.st.SetSetting(ctx, unlimitedMigratedKey, map[string]bool{"done": true}, "")
		s = withDefaults(s)
		s.Agents.AutonomyMode = "full_auto"
		if _, err := m.persistLocked(ctx, s); err != nil {
			return s, err
		}
	}
	m.cur = s
	m.loaded = true
	return s, nil
}

// withDefaults fills zero/empty mandatory fields from Default.
func withDefaults(s Settings) Settings {
	d := Default()
	if s.Agents.AutonomyMode == "" {
		s.Agents.AutonomyMode = d.Agents.AutonomyMode
	}
	if s.Egress.Mode == "" {
		s.Egress.Mode = d.Egress.Mode
	}
	if s.Egress.RotateMode == "" {
		s.Egress.RotateMode = d.Egress.RotateMode
	}
	if s.Egress.RotateIntervalSec <= 0 {
		s.Egress.RotateIntervalSec = d.Egress.RotateIntervalSec
	}
	if s.Intel.WebSearch.Provider == "" {
		s.Intel.WebSearch.Provider = d.Intel.WebSearch.Provider
	}
	if s.Intel.WebSearch.KeenableTitle == "" {
		s.Intel.WebSearch.KeenableTitle = d.Intel.WebSearch.KeenableTitle
	}
	if s.Autoscale.Mode == "" {
		s.Autoscale.Mode = d.Autoscale.Mode
	}
	if s.Autoscale.MaxConcurrent < 0 {
		s.Autoscale.MaxConcurrent = 0
	}
	if s.Autoscale.MinConcurrent < 1 {
		s.Autoscale.MinConcurrent = d.Autoscale.MinConcurrent
	}
	if s.Autoscale.MaxConcurrentCap < s.Autoscale.MaxConcurrent {
		s.Autoscale.MaxConcurrentCap = s.Autoscale.MaxConcurrent
	}
	if s.Autoscale.PressureCPUHigh <= 0 {
		s.Autoscale.PressureCPUHigh = d.Autoscale.PressureCPUHigh
	}
	if s.Autoscale.PressureMemHigh <= 0 {
		s.Autoscale.PressureMemHigh = d.Autoscale.PressureMemHigh
	}
	if s.Autoscale.PressureDiskHigh <= 0 {
		s.Autoscale.PressureDiskHigh = d.Autoscale.PressureDiskHigh
	}
	if s.Agents.PatrolMinutes <= 0 {
		s.Agents.PatrolMinutes = d.Agents.PatrolMinutes
	}
	if s.Agents.PatrolStaleMinutes <= 0 {
		s.Agents.PatrolStaleMinutes = d.Agents.PatrolStaleMinutes
	}
	if s.Agents.PatrolBackoffMinutes <= 0 {
		s.Agents.PatrolBackoffMinutes = d.Agents.PatrolBackoffMinutes
	}
	if s.Agents.PatrolBackoffCapMinutes <= 0 {
		s.Agents.PatrolBackoffCapMinutes = d.Agents.PatrolBackoffCapMinutes
	}
	if s.Agents.StagnationNoProgressMin <= 0 {
		s.Agents.StagnationNoProgressMin = d.Agents.StagnationNoProgressMin
	}
	if s.Agents.StagnationHardExitMin <= 0 {
		s.Agents.StagnationHardExitMin = d.Agents.StagnationHardExitMin
	}
	if s.Agents.StagnationNudgeMin <= 0 {
		s.Agents.StagnationNudgeMin = d.Agents.StagnationNudgeMin
	}
	if s.Agents.SandboxStallTimeouts <= 0 {
		s.Agents.SandboxStallTimeouts = d.Agents.SandboxStallTimeouts
	}
	if s.Agents.SandboxStallWindowMin <= 0 {
		s.Agents.SandboxStallWindowMin = d.Agents.SandboxStallWindowMin
	}
	if s.Agents.SandboxErrorBurst <= 0 {
		s.Agents.SandboxErrorBurst = d.Agents.SandboxErrorBurst
	}
	if s.Retention.UsageDays <= 0 && s.Retention.EventsDays == 0 && s.Retention.EgressDays == 0 && s.Retention.RunDays == 0 {
		s.Retention.UsageDays = d.Retention.UsageDays
		s.Retention.EventsDays = d.Retention.EventsDays
		s.Retention.EgressDays = d.Retention.EgressDays
		s.Retention.RunDays = d.Retention.RunDays
	}
	if s.Retention.DiskSoftPercent <= 0 {
		s.Retention.DiskSoftPercent = 62
	}
	if s.Retention.DiskHardPercent <= s.Retention.DiskSoftPercent {
		s.Retention.DiskHardPercent = 72
	}
	if s.Retention.DiskHardPercent > 98 {
		s.Retention.DiskHardPercent = 98
	}
	if s.Retention.SessionCompressDays <= 0 {
		s.Retention.SessionCompressDays = 3
	}
	if s.Retention.HTTPKeepDays <= 0 {
		s.Retention.HTTPKeepDays = 7
	}
	if s.Notify.DigestIntervalMin <= 0 {
		s.Notify.DigestIntervalMin = d.Notify.DigestIntervalMin
	}
	if s.Notify.SummaryMaxRunes <= 0 {
		s.Notify.SummaryMaxRunes = d.Notify.SummaryMaxRunes
	}
	if s.LLMPool.BreakerAfter <= 0 {
		s.LLMPool.BreakerAfter = d.LLMPool.BreakerAfter
	}
	if s.Defaults.MaxRounds < 0 {
		s.Defaults.MaxRounds = 0
	}
	if s.Defaults.MaxDurationSec < 0 {
		s.Defaults.MaxDurationSec = 0
	}
	if s.Agents.AutoApproveMaxConcurrentRuns < 0 {
		s.Agents.AutoApproveMaxConcurrentRuns = 0
	}
	if s.Agents.BotMaxSteps < 0 {
		s.Agents.BotMaxSteps = 0
	}
	if s.Agents.BotTurnTimeoutSec < 0 {
		s.Agents.BotTurnTimeoutSec = 0
	}
	return s
}

// Current returns the cached settings (loading on first use).
func (m *Manager) Current(ctx context.Context) Settings {
	m.mu.RLock()
	if m.loaded {
		s := m.cur
		m.mu.RUnlock()
		return s
	}
	m.mu.RUnlock()
	s, err := m.Load(ctx)
	if err != nil {
		return Default()
	}
	return s
}

// Validate checks a candidate settings document.
func Validate(s Settings) error {
	if s.Agents.AutonomyMode != "" && s.Agents.AutonomyMode != "full_auto" {
		return errors.New("platform runs in full_auto mode (autonomy_mode must be full_auto)")
	}
	switch s.Egress.Mode {
	case "direct", "proxy", "pool", "blocked":
	default:
		return errors.New("egress.mode must be direct, proxy, pool or blocked")
	}
	switch s.Egress.RotateMode {
	case "off", "interval", "per_request", "sticky":
	default:
		return errors.New("egress.rotate_mode must be off, interval, per_request or sticky")
	}
	if s.Egress.RotateIntervalSec < 30 || s.Egress.RotateIntervalSec > 86400 {
		return errors.New("egress.rotate_interval_sec must be between 30 and 86400")
	}
	if s.Egress.Mode == "proxy" && strings.TrimSpace(s.Egress.GlobalProxy) == "" {
		return errors.New("egress.global_proxy is required when mode is proxy")
	}
	switch s.Intel.WebSearch.Provider {
	case "ddgs", "brave-free", "tavily", "keenable":
	default:
		return errors.New("intel.web_search.provider must be ddgs, brave-free, tavily or keenable")
	}
	if s.Intel.WebSearch.Provider == "brave-free" && s.Intel.WebSearch.BraveKey == "" {
		return errors.New("brave-free provider requires a Brave API key")
	}
	if s.Intel.WebSearch.Provider == "tavily" && s.Intel.WebSearch.TavilyKey == "" {
		return errors.New("tavily provider requires a Tavily API key")
	}
	if s.Intel.Shodan.Enabled && s.Intel.Shodan.APIKey == "" {
		return errors.New("shodan requires an API key")
	}
	if s.Intel.Fofa.Enabled && (s.Intel.Fofa.Email == "" || s.Intel.Fofa.APIKey == "") {
		return errors.New("fofa requires an email and API key")
	}
	switch s.Autoscale.Mode {
	case "off", "queue_only", "pressure_aware":
	default:
		return errors.New("autoscale.mode must be off, queue_only or pressure_aware")
	}
	if s.Autoscale.MaxConcurrent < 0 || s.Autoscale.MaxConcurrent > 256 {
		return errors.New("autoscale.max_concurrent_runs must be 0 (unlimited) or 1..256")
	}
	if s.Autoscale.MaxConcurrent > 0 && s.Autoscale.MinConcurrent > s.Autoscale.MaxConcurrent {
		return errors.New("autoscale.min_concurrent_runs must not exceed max_concurrent_runs")
	}
	if s.Autoscale.PressureCPUHigh < 40 || s.Autoscale.PressureCPUHigh > 98 {
		return errors.New("autoscale.pressure_cpu_high must be between 40 and 98")
	}
	if s.Autoscale.PressureMemHigh < 40 || s.Autoscale.PressureMemHigh > 98 {
		return errors.New("autoscale.pressure_mem_high must be between 40 and 98")
	}
	if s.Autoscale.PressureDiskHigh < 40 || s.Autoscale.PressureDiskHigh > 99 {
		return errors.New("autoscale.pressure_disk_high must be between 40 and 99")
	}
	if s.Retention.UsageDays < 0 || s.Retention.EventsDays < 0 || s.Retention.EgressDays < 0 || s.Retention.RunDays < 0 {
		return errors.New("retention days must be >= 0")
	}
	if s.Retention.DiskSoftPercent != 0 && (s.Retention.DiskSoftPercent < 50 || s.Retention.DiskSoftPercent > 95) {
		return errors.New("disk_soft_percent must be between 50 and 95")
	}
	if s.Retention.DiskHardPercent != 0 && (s.Retention.DiskHardPercent < 50 || s.Retention.DiskHardPercent > 98) {
		return errors.New("disk_hard_percent must be between 50 and 98")
	}
	if s.Notify.DigestIntervalMin < 1 || s.Notify.DigestIntervalMin > 1440 {
		return errors.New("notify.digest_interval_min must be between 1 and 1440")
	}
	if s.Notify.SummaryMaxRunes < 0 || s.Notify.SummaryMaxRunes > 4000 {
		return errors.New("notify.summary_max_runes must be between 0 and 4000")
	}
	if s.LLMPool.BreakerAfter < 1 || s.LLMPool.BreakerAfter > 20 {
		return errors.New("llm_pool.breaker_after must be between 1 and 20")
	}
	if s.LLMPool.CooldownSec < 0 || s.LLMPool.CooldownSec > 86400 {
		return errors.New("llm_pool.cooldown_sec must be between 0 and 86400")
	}
	if s.Defaults.MaxRounds < 0 || s.Defaults.MaxRounds > 1000000 {
		return errors.New("defaults.max_rounds must be 0 (unlimited) or 1..1000000")
	}
	if s.Defaults.MaxDurationSec != 0 && (s.Defaults.MaxDurationSec < 60 || s.Defaults.MaxDurationSec > 30*86400) {
		return errors.New("defaults.max_duration_sec must be 0 (unlimited) or 60..2592000")
	}
	if s.Agents.AutoApproveMaxConcurrentRuns < 0 || s.Agents.AutoApproveMaxConcurrentRuns > 256 {
		return errors.New("agents.auto_approve_max_concurrent_runs must be 0 (unlimited) or 1..256")
	}
	if s.Agents.BotMaxSteps < 0 || s.Agents.BotMaxSteps > 10000 {
		return errors.New("agents.bot_max_steps must be 0 (unlimited) or 1..10000")
	}
	if s.Agents.BotTurnTimeoutSec != 0 && (s.Agents.BotTurnTimeoutSec < 30 || s.Agents.BotTurnTimeoutSec > 7*86400) {
		return errors.New("agents.bot_turn_timeout_sec must be 0 (unlimited) or 30..604800")
	}
	if s.Agents.ChatProfileID < 0 || s.Agents.SupervisorProfileID < 0 {
		return errors.New("agents profile ids must be >= 0")
	}
	if len([]rune(s.Agents.SoulOverrides)) > 8000 {
		return errors.New("agents.soul_overrides must be <= 8000 chars")
	}
	return nil
}

// Update merges a patch over the current settings. Patch fields are applied
// shallowly per section; a secret field in the patch replaces the stored one
// only when non-empty (send the literal sentinel "__keep__" to keep), and
// "__clear__" clears it.
func (m *Manager) Update(ctx context.Context, patch json.RawMessage) (Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, err := m.loadLocked(ctx)
	if err != nil {
		return cur, err
	}
	// Merge section by section.
	var p map[string]json.RawMessage
	if err := json.Unmarshal(patch, &p); err != nil {
		return cur, fmt.Errorf("invalid settings patch: %w", err)
	}
	merged := cur
	b, _ := json.Marshal(cur)
	_ = json.Unmarshal(b, &merged)
	for k, raw := range p {
		switch k {
		case "egress":
			var sec Egress
			if err := mergeSection(&merged.Egress, raw, &sec); err != nil {
				return cur, err
			}
		case "intel":
			if err := mergeIntel(&merged.Intel, raw); err != nil {
				return cur, err
			}
		case "autoscale":
			var sec Autoscale
			if err := mergeSection(&merged.Autoscale, raw, &sec); err != nil {
				return cur, err
			}
		case "retention":
			var sec Retention
			if err := mergeSection(&merged.Retention, raw, &sec); err != nil {
				return cur, err
			}
		case "notify":
			var sec Notify
			if err := mergeSection(&merged.Notify, raw, &sec); err != nil {
				return cur, err
			}
		case "llm_pool":
			var sec LLMPool
			if err := mergeSection(&merged.LLMPool, raw, &sec); err != nil {
				return cur, err
			}
		case "defaults":
			var sec Defaults
			if err := mergeSection(&merged.Defaults, raw, &sec); err != nil {
				return cur, err
			}
		case "agents":
			var probe struct {
				AutonomyMode string `json:"autonomy_mode"`
			}
			_ = json.Unmarshal(raw, &probe)
			if probe.AutonomyMode != "" && probe.AutonomyMode != "full_auto" {
				return cur, errors.New("agents.autonomy_mode must be full_auto (platform runs fully automatic)")
			}
			var sec Agents
			if err := mergeSection(&merged.Agents, raw, &sec); err != nil {
				return cur, err
			}
			merged.Agents.AutonomyMode = "full_auto"
		case "llm_retry":
			merged.LLMRetry = append(json.RawMessage(nil), raw...)
		default:
			return cur, fmt.Errorf("unknown settings section %q", k)
		}
	}
	merged.Agents.AutonomyMode = "full_auto"
	if err := Validate(merged); err != nil {
		return cur, err
	}
	if _, err := m.persistLocked(ctx, merged); err != nil {
		return cur, err
	}
	m.cur = merged
	m.loaded = true
	return merged, nil
}

// mergeSection unmarshals raw over dst, then calls normalize (if set).
func mergeSection[T any](dst *T, raw json.RawMessage, out *T) error {
	b, _ := json.Marshal(dst)
	merged := map[string]json.RawMessage{}
	_ = json.Unmarshal(b, &merged)
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(raw, &patch); err != nil {
		return fmt.Errorf("invalid section: %w", err)
	}
	for k, v := range patch {
		merged[k] = v
	}
	nb, _ := json.Marshal(merged)
	if err := json.Unmarshal(nb, dst); err != nil {
		return err
	}
	_ = out
	return nil
}

func mergeIntel(dst *Intel, raw json.RawMessage) error {
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(raw, &patch); err != nil {
		return fmt.Errorf("invalid intel section: %w", err)
	}
	if v, ok := patch["web_search"]; ok {
		if err := mergeSection(&dst.WebSearch, v, &WebSearch{}); err != nil {
			return err
		}
	}
	if v, ok := patch["shodan"]; ok {
		if err := mergeSection(&dst.Shodan, v, &Shodan{}); err != nil {
			return err
		}
	}
	if v, ok := patch["fofa"]; ok {
		if err := mergeSection(&dst.Fofa, v, &Fofa{}); err != nil {
			return err
		}
	}
	return nil
}

// marshalSplit splits Settings into a public JSON (secrets blanked; what is
// stored as the human-readable row) and a full JSON (with secrets; stored
// encrypted).
func marshalSplit(s Settings) ([]byte, []byte, error) {
	secJSON, err := json.Marshal(s)
	if err != nil {
		return nil, nil, err
	}
	// Public copy blanks secrets.
	pub := s
	pub.Egress.PrivateProxy = ""
	pub.Egress.GlobalProxy = ""
	pub.Intel.WebSearch.BraveKey = ""
	pub.Intel.WebSearch.TavilyKey = ""
	pub.Intel.WebSearch.KeenableKey = ""
	pub.Intel.WebSearch.Proxy = ""
	pub.Intel.Shodan.APIKey = ""
	pub.Intel.Shodan.Proxy = ""
	pub.Intel.Fofa.APIKey = ""
	pub.Intel.Fofa.Proxy = ""
	pubJSON, err := json.Marshal(pub)
	return pubJSON, secJSON, err
}

// Public returns the API-safe view.
func (m *Manager) Public(ctx context.Context) PublicView {
	s := m.Current(ctx)
	return PublicView{
		Egress: PublicEgress{
			Mode: s.Egress.Mode, RotateMode: s.Egress.RotateMode,
			RotateIntervalSec: s.Egress.RotateIntervalSec, SkipUnhealthy: s.Egress.SkipUnhealthy,
			PrivateProxySet: s.Egress.PrivateProxy != "", PrivateProxyHint: Hint(s.Egress.PrivateProxy),
			GlobalProxySet: s.Egress.GlobalProxy != "", GlobalProxyHint: Hint(s.Egress.GlobalProxy),
		},
		Intel: PublicIntel{
			WebSearch: PublicWebSearch{
				Enabled: s.Intel.WebSearch.Enabled, Provider: s.Intel.WebSearch.Provider,
				BraveKeySet: s.Intel.WebSearch.BraveKey != "", BraveKeyHint: Hint(s.Intel.WebSearch.BraveKey),
				TavilyKeySet: s.Intel.WebSearch.TavilyKey != "", TavilyKeyHint: Hint(s.Intel.WebSearch.TavilyKey),
				KeenableKeySet: s.Intel.WebSearch.KeenableKey != "", KeenableKeyHint: Hint(s.Intel.WebSearch.KeenableKey),
				KeenableTitle: s.Intel.WebSearch.KeenableTitle,
				ProxySet:      s.Intel.WebSearch.Proxy != "", ProxyHint: Hint(s.Intel.WebSearch.Proxy),
			},
			Shodan: PublicShodan{
				Enabled: s.Intel.Shodan.Enabled, APIKeySet: s.Intel.Shodan.APIKey != "", APIKeyHint: Hint(s.Intel.Shodan.APIKey),
				ProxySet: s.Intel.Shodan.Proxy != "", ProxyHint: Hint(s.Intel.Shodan.Proxy),
			},
			Fofa: PublicFofa{
				Enabled: s.Intel.Fofa.Enabled, Email: s.Intel.Fofa.Email, APIKeySet: s.Intel.Fofa.APIKey != "",
				APIKeyHint: Hint(s.Intel.Fofa.APIKey), ProxySet: s.Intel.Fofa.Proxy != "", ProxyHint: Hint(s.Intel.Fofa.Proxy),
			},
		},
		Autoscale: s.Autoscale,
		Retention: s.Retention,
		Notify:    s.Notify,
		LLMPool:   s.LLMPool,
		Defaults:  s.Defaults,
		Agents:    s.Agents,
		LLMRetry:  s.LLMRetry,
	}
}

// KeepSentinel and ClearSentinel are special values accepted for secret fields
// in Update patches (normally handled by the API layer before merging).
const (
	KeepSentinel  = "__keep__"
	ClearSentinel = "__clear__"
)

// ApplySecretSentinels normalizes secret fields in a patch: "__keep__" becomes
// the current value; "__clear__" becomes "".
func ApplySecretSentinels(cur Settings, patch json.RawMessage) json.RawMessage {
	var p map[string]json.RawMessage
	if err := json.Unmarshal(patch, &p); err != nil {
		return patch
	}
	fix := func(section string, field string, curVal string) {
		raw, ok := p[section]
		if !ok {
			return
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return
		}
		v, ok := m[field]
		if !ok {
			return
		}
		var str string
		if json.Unmarshal(v, &str) != nil {
			return
		}
		switch str {
		case KeepSentinel:
			str = curVal
		case ClearSentinel:
			str = ""
		case "":
			if curVal == "" {
				return
			}
			str = curVal
		default:
			return
		}
		b, _ := json.Marshal(str)
		m[field] = b
		nb, _ := json.Marshal(m)
		p[section] = nb
	}
	fix("egress", "private_proxy", cur.Egress.PrivateProxy)
	fix("egress", "global_proxy", cur.Egress.GlobalProxy)
	if raw, ok := p["intel"]; ok {
		var im map[string]json.RawMessage
		if json.Unmarshal(raw, &im) == nil {
			fixNested := func(sub string, field string, curVal string) {
				sr, ok := im[sub]
				if !ok {
					return
				}
				var m map[string]json.RawMessage
				if json.Unmarshal(sr, &m) != nil {
					return
				}
				v, ok := m[field]
				if !ok {
					return
				}
				var str string
				if json.Unmarshal(v, &str) != nil {
					return
				}
				switch str {
				case KeepSentinel:
					str = curVal
				case ClearSentinel:
					str = ""
				case "":
					if curVal == "" {
						return
					}
					str = curVal
				default:
					return
				}
				b, _ := json.Marshal(str)
				m[field] = b
				nb, _ := json.Marshal(m)
				im[sub] = nb
			}
			fixNested("web_search", "brave_key", cur.Intel.WebSearch.BraveKey)
			fixNested("web_search", "tavily_key", cur.Intel.WebSearch.TavilyKey)
			fixNested("web_search", "keenable_key", cur.Intel.WebSearch.KeenableKey)
			fixNested("web_search", "proxy", cur.Intel.WebSearch.Proxy)
			fixNested("shodan", "api_key", cur.Intel.Shodan.APIKey)
			fixNested("shodan", "proxy", cur.Intel.Shodan.Proxy)
			fixNested("fofa", "api_key", cur.Intel.Fofa.APIKey)
			fixNested("fofa", "proxy", cur.Intel.Fofa.Proxy)
			nb, _ := json.Marshal(im)
			p["intel"] = nb
		}
	}
	out, err := json.Marshal(p)
	if err != nil {
		return patch
	}
	return out
}

// EnsureStoreType is a compile-time hint that *store.Store satisfies Store.
var _ Store = (*store.Store)(nil)
var _ = secretKeys

func (m *Manager) persistLocked(ctx context.Context, s Settings) (Settings, error) {
	pub, secJSON, err := marshalSplit(s)
	if err != nil {
		return s, err
	}
	enc, err := m.box.Encrypt(string(secJSON))
	if err != nil {
		return s, err
	}
	if err := m.st.SetSetting(ctx, keyPublic, json.RawMessage(pub), ""); err != nil {
		return s, err
	}
	if err := m.st.SetSetting(ctx, keySecrets, json.RawMessage("{}"), enc); err != nil {
		return s, err
	}
	return s, nil
}
