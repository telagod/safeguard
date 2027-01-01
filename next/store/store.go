// Package store is the persistence layer for the next-generation system.
// It connects to PostgreSQL via pgx/v5 and ONLY creates/reads/writes v2_ tables.
// It never touches any pre-existing table.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("record not found")

// RunStatus values stored in v2_runs.status.
const (
	RunStatusQueued      = "queued"
	RunStatusRunning     = "running"
	RunStatusDone        = "done"
	RunStatusStopped     = "stopped"
	RunStatusInterrupted = "interrupted"
	RunStatusError       = "error"
)

// EgressRule is a stored per-run network deny rule.
type EgressRule struct {
	Kind    string `json:"kind"` // domain | cidr | ip
	Pattern string `json:"pattern"`
}

// Run is one autonomous engagement stored in v2_runs.
type Run struct {
	ID                string       `json:"id"`      // UUID-like string; also used as runner TaskID
	RunSeq            int64        `json:"run_seq"` // monotonic sequence -> runner RunDir = "i<RunSeq>"
	Target            string       `json:"target"`
	Objective         string       `json:"objective,omitempty"`
	ScopeDomains      []string     `json:"scope_domains,omitempty"`
	ScopeCIDRs        []string     `json:"scope_cidrs,omitempty"`
	AllowPublicEgress bool         `json:"allow_public_egress"`
	DenyRules         []EgressRule `json:"deny_rules,omitempty"`

	PolicyRevision int64   `json:"policy_revision"` // >=1, bumped on explicit user scope additions
	Status         string  `json:"status"`
	ModelConfigID  int64   `json:"model_config_id,omitempty"`
	ProfileIDs     []int64 `json:"profile_ids,omitempty"` // optional per-run fallback chain
	Rotate         bool    `json:"rotate,omitempty"`
	EnableIntel    bool    `json:"enable_intel,omitempty"`
	Origin         string  `json:"origin,omitempty"`         // operator | supervisor
	ItemID         string  `json:"item_id,omitempty"`        // owning v2_items.id when created for a goal item
	BotID          string  `json:"bot_id,omitempty"`         // bot that owns/created this run
	OriginChatID   string  `json:"origin_chat_id,omitempty"` // originating chat/group this run belongs to
	DispatchKey    string  `json:"-"`                        // idempotency key (unique when non-empty)

	MaxRounds      int `json:"max_rounds"`
	MaxDurationSec int `json:"max_duration_sec"`

	Rounds     int    `json:"rounds"`
	Restarts   int    `json:"restarts"`
	TokensUsed int64  `json:"tokens_used"`
	Summary    string `json:"summary"`
	StopReason string `json:"stop_reason,omitempty"`
	Error      string `json:"error,omitempty"`

	CreatedAt time.Time  `json:"created_at"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`

	// Display-only enrichment populated by API layer (not DB columns).
	Brief      *BriefCardData `json:"brief,omitempty"`
	Title      string         `json:"title,omitempty"`
	ItemNumber int64          `json:"item_number,omitempty"`
	ItemTitle  string         `json:"item_title,omitempty"`
}

// BriefCardData is a structured, human-readable task briefing (mirrors brief.Card JSON).
type BriefCardData struct {
	Headline    string   `json:"headline"`
	Summary     string   `json:"summary,omitempty"`
	TargetHint  string   `json:"target_hint,omitempty"`
	Goals       []string `json:"goals"`
	KnownFacts  []string `json:"known_facts"`
	Constraints []string `json:"constraints"`
	Skills      []string `json:"skills"`
	Raw         string   `json:"raw"`
}

// Loot is one merged finding/credential record (verified loot OR excluded lead).
type Loot struct {
	ID             int64     `json:"id"`
	RunID          string    `json:"run_id"`
	DedupKey       string    `json:"dedup_key"`
	Kind           string    `json:"kind"` // credential | vuln
	Target         string    `json:"target"`
	VulnClass      string    `json:"vuln_class,omitempty"`
	Title          string    `json:"title,omitempty"`
	Category       string    `json:"category,omitempty"`
	Severity       string    `json:"severity"`
	SeveritySource string    `json:"severity_source"` // auto | manual
	Plain          string    `json:"plain"`
	Fix            string    `json:"fix,omitempty"`
	Evidence       string    `json:"evidence,omitempty"`
	Verdict        string    `json:"verdict"`       // verified | sealed | rejected | unverified | out_of_scope | low_value
	Qualification  string    `json:"qualification"` // qualified | sealed | ""
	SpendUSD       float64   `json:"spend_usd"`
	SpendKnown     bool      `json:"spend_known"`
	Reason         string    `json:"reason,omitempty"`
	Occurrences    int       `json:"occurrences"`
	UpdatedAt      time.Time `json:"updated_at"`

	Disposition string   `json:"disposition,omitempty"` // open | confirmed | reported | accepted | rejected | fixed | ignored | duplicate | sealed
	Note        string   `json:"note,omitempty"`
	Tags        []string `json:"tags,omitempty"`

	// L0 plaintext fields (archived in DB permanently, never masked).
	Secret          string `json:"secret,omitempty"`
	PoCContent      string `json:"poc_content,omitempty"`
	BaselineContent string `json:"baseline_content,omitempty"`

	SecretEnc string `json:"-"`
}

// Event is a stream record stored in v2_events for SSE replay & live tail.
type Event struct {
	RunID     string         `json:"run_id"`
	Seq       int64          `json:"seq"`
	CreatedAt time.Time      `json:"created_at"`
	Kind      string         `json:"kind"` // log | command | output | status | loot | note | error | egress
	Text      string         `json:"text"`
	Data      map[string]any `json:"data,omitempty"`
}

// Setting is one row of the v2_settings key/value store.
type Setting struct {
	Key      string
	Value    []byte // JSON value
	ValueEnc string // encrypted secret (optional)
	Updated  time.Time
}

// LLMUsage is one recorded model call.
type LLMUsage struct {
	ID               int64     `json:"id"`
	RunID            string    `json:"run_id,omitempty"`
	Round            int       `json:"round,omitempty"`
	Purpose          string    `json:"purpose,omitempty"`
	ProfileID        int64     `json:"profile_id,omitempty"`
	ProfileName      string    `json:"profile_name,omitempty"`
	Model            string    `json:"model,omitempty"`
	Format           string    `json:"format,omitempty"`
	InputTokens      int64     `json:"input_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	CacheReadTokens  int64     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64     `json:"cache_write_tokens,omitempty"`
	LatencyMS        int64     `json:"latency_ms"`
	Status           string    `json:"status"` // ok | error
	ErrorClass       string    `json:"error_class,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// LLMHealth is the persisted circuit-breaker state for one profile.
type LLMHealth struct {
	ProfileID int64     `json:"profile_id"`
	Fails     int       `json:"fails"`
	Trips     int       `json:"trips"`
	OpenUntil time.Time `json:"open_until"`
	LastError string    `json:"last_error,omitempty"`
	LastAt    time.Time `json:"last_at"`
}

// EgressEvent is one parsed egress.jsonl row from the runner audit volume.
type EgressEvent struct {
	ID         int64     `json:"id"`
	RunID      string    `json:"run_id"`
	TS         string    `json:"ts"`
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	ResolvedIP string    `json:"resolved_ip,omitempty"`
	Protocol   string    `json:"protocol,omitempty"`
	Decision   string    `json:"decision"`
	Bytes      int64     `json:"bytes"`
	UpstreamID string    `json:"upstream_id,omitempty"`
	ErrorCode  string    `json:"error_code,omitempty"`
	Attempts   int       `json:"attempts,omitempty"`
	StatusCode int       `json:"status_code,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// ProxyEntry is one node in the upstream egress proxy pool.
type ProxyEntry struct {
	ID             int64      `json:"id"`
	Label          string     `json:"label"`
	AddressEnc     string     `json:"-"` // never serialized
	AddressHint    string     `json:"address_hint"`
	Enabled        bool       `json:"enabled"`
	LastCheckAt    *time.Time `json:"last_check_at,omitempty"`
	LastCheckOK    *bool      `json:"last_check_ok,omitempty"`
	LastCheckError string     `json:"last_check_error,omitempty"`
	LatencyMS      int64      `json:"latency_ms,omitempty"`
	EgressIP       string     `json:"egress_ip,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// NotifyChannel is one notification channel configuration.
type NotifyChannel struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	ConfigEnc  string    `json:"-"`
	Mode       string    `json:"mode"` // realtime | digest
	Enabled    bool      `json:"enabled"`
	RatePerMin int       `json:"rate_per_min"`
	FilterJSON []byte    `json:"-"`
	Revision   string    `json:"revision"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// NotifyDelivery is one recorded push attempt.
type NotifyDelivery struct {
	ID          int64      `json:"id"`
	ChannelID   int64      `json:"channel_id"`
	ChannelName string     `json:"channel_name,omitempty"`
	RunID       string     `json:"run_id,omitempty"`
	Kind        string     `json:"kind,omitempty"`
	Title       string     `json:"title,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	Status      string     `json:"status"` // pending | sent | failed | held
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	SentAt      *time.Time `json:"sent_at,omitempty"`
}

// Session is one admin login session (JWT jti).
type Session struct {
	JTI       string     `json:"jti"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	UserAgent string     `json:"user_agent,omitempty"`
	IP        string     `json:"ip,omitempty"`
}

// AuditLog is one sensitive action record.
type AuditLog struct {
	ID     int64     `json:"id"`
	TS     time.Time `json:"ts"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Target string    `json:"target,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// Store wraps a pgx pool. Table names are hardcoded constants below (never
// interpolated from user input).
type Store struct {
	pool *pgxpool.Pool
}

// NewPool opens a pgx pool from a DATABASE_URL / DSN.
func NewPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	if dsn == "" {
		return nil, errors.New("postgres DSN is required")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 12
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// New wraps an existing pool (also useful for tests).
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Close closes the connection pool.
func (s *Store) Close() { s.pool.Close() }

// Migrate creates the v2_ tables idempotently. It never alters or drops any
// table outside the v2_ namespace; column additions use IF NOT EXISTS.
func (s *Store) Migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS v2_model_configs (
            id BIGSERIAL PRIMARY KEY,
            name TEXT NOT NULL,
            format TEXT NOT NULL,
            base_url TEXT NOT NULL,
            model TEXT NOT NULL,
            api_key_enc TEXT NOT NULL DEFAULT '',
            is_default BOOLEAN NOT NULL DEFAULT FALSE,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		// Extended model profile columns (all default so old rows stay valid).
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS proxy TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS custom_headers_enc TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS session_header_mode TEXT NOT NULL DEFAULT 'off'`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS session_header_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS session_recovery_mode TEXT NOT NULL DEFAULT 'off'`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS prompt_cache_key_mode TEXT NOT NULL DEFAULT 'off'`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS user_agent TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS rate_per_second INT NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS rate_per_minute INT NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS context_window_k INT NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS max_tokens INT NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS max_tokens_field TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS streaming BOOLEAN NOT NULL DEFAULT TRUE`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS temperature DOUBLE PRECISION`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS thinking_type TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS reasoning_effort TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS price_input_per_m DOUBLE PRECISION NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS price_output_per_m DOUBLE PRECISION NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS price_cache_read_per_m DOUBLE PRECISION NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS price_cache_write_per_m DOUBLE PRECISION NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS priority INT NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS pool_exclude BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS enabled BOOLEAN NOT NULL DEFAULT TRUE`,
		`ALTER TABLE v2_model_configs ADD COLUMN IF NOT EXISTS retry_json JSONB NOT NULL DEFAULT '{}'::jsonb`,
		`CREATE TABLE IF NOT EXISTS v2_runs (
            id TEXT PRIMARY KEY,
            run_seq BIGSERIAL NOT NULL UNIQUE,
            target TEXT NOT NULL,
            objective TEXT NOT NULL DEFAULT '',
            scope_domains JSONB NOT NULL DEFAULT '[]'::jsonb,
            scope_cidrs JSONB NOT NULL DEFAULT '[]'::jsonb,
            allow_public_egress BOOLEAN NOT NULL DEFAULT FALSE,
            policy_revision BIGINT NOT NULL DEFAULT 1,
            status TEXT NOT NULL DEFAULT 'queued',
            model_config_id BIGINT NOT NULL DEFAULT 0,
            max_rounds INT NOT NULL DEFAULT 200,
            max_duration_sec INT NOT NULL DEFAULT 14400,
            rounds INT NOT NULL DEFAULT 0,
            restarts INT NOT NULL DEFAULT 0,
            tokens_used BIGINT NOT NULL DEFAULT 0,
            summary TEXT NOT NULL DEFAULT '',
            stop_reason TEXT NOT NULL DEFAULT '',
            error TEXT NOT NULL DEFAULT '',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            started_at TIMESTAMPTZ,
            ended_at TIMESTAMPTZ
        )`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS deny_rules JSONB NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS profile_ids JSONB NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS rotate BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS enable_intel BOOLEAN NOT NULL DEFAULT FALSE`,
		`CREATE TABLE IF NOT EXISTS v2_loot (
            id BIGSERIAL PRIMARY KEY,
            run_id TEXT NOT NULL REFERENCES v2_runs(id) ON DELETE CASCADE,
            dedup_key TEXT NOT NULL,
            kind TEXT NOT NULL DEFAULT 'vuln',
            target TEXT NOT NULL DEFAULT '',
            vuln_class TEXT NOT NULL DEFAULT '',
            plain TEXT NOT NULL DEFAULT '',
            fix TEXT NOT NULL DEFAULT '',
            evidence TEXT NOT NULL DEFAULT '',
            verdict TEXT NOT NULL DEFAULT 'unverified',
            qualification TEXT NOT NULL DEFAULT '',
            spend_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
            spend_known BOOLEAN NOT NULL DEFAULT FALSE,
            reason TEXT NOT NULL DEFAULT '',
            occurrences INT NOT NULL DEFAULT 1,
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            UNIQUE (run_id, dedup_key)
        )`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS disposition TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS note TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS tags JSONB NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS severity TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS severity_source TEXT NOT NULL DEFAULT 'auto'`,
		`CREATE INDEX IF NOT EXISTS v2_loot_severity_idx ON v2_loot(severity)`,
		`CREATE INDEX IF NOT EXISTS v2_loot_category_idx ON v2_loot(category)`,
		`CREATE INDEX IF NOT EXISTS v2_loot_updated_idx ON v2_loot(updated_at DESC)`,
		`CREATE SEQUENCE IF NOT EXISTS v2_events_seq_global START 1`,
		`CREATE TABLE IF NOT EXISTS v2_events (
            run_id TEXT NOT NULL REFERENCES v2_runs(id) ON DELETE CASCADE,
            seq BIGINT NOT NULL DEFAULT nextval('v2_events_seq_global'),
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            kind TEXT NOT NULL,
            text TEXT NOT NULL DEFAULT '',
            data JSONB NOT NULL DEFAULT '{}'::jsonb,
            PRIMARY KEY (run_id, seq)
        )`,
		`CREATE INDEX IF NOT EXISTS v2_events_run_idx ON v2_events(run_id, seq)`,
		`CREATE INDEX IF NOT EXISTS v2_events_created_idx ON v2_events(created_at)`,
		`CREATE INDEX IF NOT EXISTS v2_runs_created_idx ON v2_runs(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS v2_runs_status_idx ON v2_runs(status)`,
		`CREATE INDEX IF NOT EXISTS v2_runs_active_status_idx ON v2_runs(status, created_at) WHERE status IN ('queued','running','interrupted')`,

		// Platform settings (KV + encrypted secrets).
		`CREATE TABLE IF NOT EXISTS v2_settings (
            key TEXT PRIMARY KEY,
            value JSONB NOT NULL DEFAULT '{}'::jsonb,
            value_enc TEXT NOT NULL DEFAULT '',
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		// LLM usage ledger.
		`CREATE TABLE IF NOT EXISTS v2_llm_usage (
            id BIGSERIAL PRIMARY KEY,
            run_id TEXT NOT NULL DEFAULT '',
            round INT NOT NULL DEFAULT 0,
            purpose TEXT NOT NULL DEFAULT '',
            profile_id BIGINT NOT NULL DEFAULT 0,
            profile_name TEXT NOT NULL DEFAULT '',
            model TEXT NOT NULL DEFAULT '',
            format TEXT NOT NULL DEFAULT '',
            input_tokens BIGINT NOT NULL DEFAULT 0,
            output_tokens BIGINT NOT NULL DEFAULT 0,
            cache_read_tokens BIGINT NOT NULL DEFAULT 0,
            cache_write_tokens BIGINT NOT NULL DEFAULT 0,
            latency_ms BIGINT NOT NULL DEFAULT 0,
            status TEXT NOT NULL DEFAULT 'ok',
            error_class TEXT NOT NULL DEFAULT '',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS v2_llm_usage_created_idx ON v2_llm_usage(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS v2_llm_usage_run_idx ON v2_llm_usage(run_id)`,
		`CREATE INDEX IF NOT EXISTS v2_llm_usage_profile_idx ON v2_llm_usage(profile_id)`,
		// Pool breaker state (persists cooldowns across restarts).
		`CREATE TABLE IF NOT EXISTS v2_llm_health (
            profile_id BIGINT PRIMARY KEY,
            fails INT NOT NULL DEFAULT 0,
            trips INT NOT NULL DEFAULT 0,
            open_until TIMESTAMPTZ,
            last_error TEXT NOT NULL DEFAULT '',
            last_at TIMESTAMPTZ
        )`,
		// Egress audit events parsed from runner audit logs.
		`CREATE TABLE IF NOT EXISTS v2_egress_events (
            id BIGSERIAL PRIMARY KEY,
            run_id TEXT NOT NULL REFERENCES v2_runs(id) ON DELETE CASCADE,
            ts TEXT NOT NULL DEFAULT '',
            host TEXT NOT NULL DEFAULT '',
            port INT NOT NULL DEFAULT 0,
            resolved_ip TEXT NOT NULL DEFAULT '',
            protocol TEXT NOT NULL DEFAULT '',
            decision TEXT NOT NULL DEFAULT '',
            bytes BIGINT NOT NULL DEFAULT 0,
            upstream_id TEXT NOT NULL DEFAULT '',
            error_code TEXT NOT NULL DEFAULT '',
            attempts INT NOT NULL DEFAULT 0,
            status_code INT NOT NULL DEFAULT 0,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS v2_egress_run_idx ON v2_egress_events(run_id, id)`,
		`CREATE INDEX IF NOT EXISTS v2_egress_created_idx ON v2_egress_events(created_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS v2_egress_uniq ON v2_egress_events(run_id, ts, host, port, decision, resolved_ip)`,
		// Upstream proxy pool.
		`CREATE TABLE IF NOT EXISTS v2_proxy_pool (
            id BIGSERIAL PRIMARY KEY,
            label TEXT NOT NULL DEFAULT '',
            address_enc TEXT NOT NULL DEFAULT '',
            address_hint TEXT NOT NULL DEFAULT '',
            enabled BOOLEAN NOT NULL DEFAULT TRUE,
            last_check_at TIMESTAMPTZ,
            last_check_ok BOOLEAN,
            last_check_error TEXT NOT NULL DEFAULT '',
            latency_ms BIGINT NOT NULL DEFAULT 0,
            egress_ip TEXT NOT NULL DEFAULT '',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		// Notification channels & deliveries.
		`CREATE TABLE IF NOT EXISTS v2_notify_channels (
            id BIGSERIAL PRIMARY KEY,
            name TEXT NOT NULL DEFAULT '',
            kind TEXT NOT NULL DEFAULT '',
            config_enc TEXT NOT NULL DEFAULT '',
            mode TEXT NOT NULL DEFAULT 'realtime',
            enabled BOOLEAN NOT NULL DEFAULT TRUE,
            rate_per_min INT NOT NULL DEFAULT 0,
            filter_json JSONB NOT NULL DEFAULT '{}'::jsonb,
            revision TEXT NOT NULL DEFAULT '',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE TABLE IF NOT EXISTS v2_notify_deliveries (
            id BIGSERIAL PRIMARY KEY,
            channel_id BIGINT NOT NULL REFERENCES v2_notify_channels(id) ON DELETE CASCADE,
            run_id TEXT NOT NULL DEFAULT '',
            kind TEXT NOT NULL DEFAULT '',
            title TEXT NOT NULL DEFAULT '',
            summary TEXT NOT NULL DEFAULT '',
            status TEXT NOT NULL DEFAULT 'pending',
            attempts INT NOT NULL DEFAULT 0,
            last_error TEXT NOT NULL DEFAULT '',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            sent_at TIMESTAMPTZ
        )`,
		`CREATE INDEX IF NOT EXISTS v2_notify_deliveries_created_idx ON v2_notify_deliveries(created_at DESC)`,
		// Admin sessions (JWT jti) and audit log.
		`CREATE TABLE IF NOT EXISTS v2_sessions (
            jti TEXT PRIMARY KEY,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            expires_at TIMESTAMPTZ NOT NULL,
            revoked_at TIMESTAMPTZ,
            user_agent TEXT NOT NULL DEFAULT '',
            ip TEXT NOT NULL DEFAULT ''
        )`,
		`CREATE TABLE IF NOT EXISTS v2_audit_log (
            id BIGSERIAL PRIMARY KEY,
            ts TIMESTAMPTZ NOT NULL DEFAULT now(),
            actor TEXT NOT NULL DEFAULT '',
            action TEXT NOT NULL DEFAULT '',
            target TEXT NOT NULL DEFAULT '',
            detail TEXT NOT NULL DEFAULT ''
        )`,
		`CREATE INDEX IF NOT EXISTS v2_audit_log_ts_idx ON v2_audit_log(ts DESC)`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS origin TEXT NOT NULL DEFAULT 'operator'`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS item_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS dispatch_key TEXT NOT NULL DEFAULT ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS v2_runs_dispatch_key_uniq ON v2_runs(dispatch_key) WHERE dispatch_key <> ''`,
		`CREATE TABLE IF NOT EXISTS v2_chats (
            id TEXT PRIMARY KEY,
            kind TEXT NOT NULL DEFAULT 'chat',
            title TEXT NOT NULL DEFAULT '',
            parent_id TEXT NOT NULL DEFAULT '',
            closed_at TIMESTAMPTZ,
            last_activity_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS v2_chats_last_idx ON v2_chats(last_activity_at DESC)`,
		`CREATE TABLE IF NOT EXISTS v2_chat_messages (
            id BIGSERIAL PRIMARY KEY,
            chat_id TEXT NOT NULL REFERENCES v2_chats(id) ON DELETE CASCADE,
            turn_id TEXT NOT NULL DEFAULT '',
            role TEXT NOT NULL DEFAULT 'assistant',
            author TEXT NOT NULL DEFAULT 'chat',
            text TEXT NOT NULL DEFAULT '',
            tool_calls JSONB NOT NULL DEFAULT '[]'::jsonb,
            refs JSONB NOT NULL DEFAULT '[]'::jsonb,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS v2_chat_messages_chat_idx ON v2_chat_messages(chat_id, id)`,
		`CREATE TABLE IF NOT EXISTS v2_items (
            id TEXT PRIMARY KEY,
            number BIGSERIAL NOT NULL UNIQUE,
            chat_id TEXT NOT NULL DEFAULT '',
            title TEXT NOT NULL DEFAULT '',
            done_means TEXT NOT NULL DEFAULT '',
            status TEXT NOT NULL DEFAULT 'planned',
            kind TEXT NOT NULL DEFAULT 'goal',
            question JSONB NOT NULL DEFAULT '{}'::jsonb,
            links JSONB NOT NULL DEFAULT '[]'::jsonb,
            origin TEXT NOT NULL DEFAULT 'operator',
            note TEXT NOT NULL DEFAULT '',
            version INT NOT NULL DEFAULT 1,
            last_activity_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            closed_at TIMESTAMPTZ
        )`,
		`CREATE INDEX IF NOT EXISTS v2_items_status_idx ON v2_items(status, last_activity_at DESC)`,
		`CREATE TABLE IF NOT EXISTS v2_item_events (
            id BIGSERIAL PRIMARY KEY,
            item_id TEXT NOT NULL REFERENCES v2_items(id) ON DELETE CASCADE,
            kind TEXT NOT NULL DEFAULT '',
            actor TEXT NOT NULL DEFAULT '',
            body TEXT NOT NULL DEFAULT '',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS v2_item_events_item_idx ON v2_item_events(item_id, id)`,
		`CREATE TABLE IF NOT EXISTS v2_agent_memory (
            id BIGSERIAL PRIMARY KEY,
            agent TEXT NOT NULL DEFAULT 'supervisor',
            fact TEXT NOT NULL DEFAULT '',
            source TEXT NOT NULL DEFAULT '',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS v2_agent_memory_agent_idx ON v2_agent_memory(agent, id DESC)`,
		`CREATE TABLE IF NOT EXISTS v2_wakeups (
            id BIGSERIAL PRIMARY KEY,
            agent TEXT NOT NULL DEFAULT 'supervisor',
            kind TEXT NOT NULL DEFAULT '',
            dedupe_key TEXT NOT NULL DEFAULT '',
            payload JSONB NOT NULL DEFAULT '{}'::jsonb,
            status TEXT NOT NULL DEFAULT 'pending',
            run_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            claimed_at TIMESTAMPTZ,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            done_at TIMESTAMPTZ
        )`,
		`CREATE INDEX IF NOT EXISTS v2_wakeups_pending_idx ON v2_wakeups(status, run_at, id)`,
		`CREATE TABLE IF NOT EXISTS v2_bots (
            id TEXT PRIMARY KEY,
            name TEXT NOT NULL UNIQUE,
            title TEXT NOT NULL DEFAULT '',
            role_template TEXT NOT NULL DEFAULT 'custom',
            soul TEXT NOT NULL DEFAULT '',
            model_profile_id BIGINT NOT NULL DEFAULT 0,
            is_chief BOOLEAN NOT NULL DEFAULT false,
            enabled BOOLEAN NOT NULL DEFAULT true,
            autonomy TEXT NOT NULL DEFAULT 'bounded',
            max_concurrent_runs INT NOT NULL DEFAULT 2,
            public_launch_requires_approval BOOLEAN NOT NULL DEFAULT true,
            state TEXT NOT NULL DEFAULT 'idle',
            last_summary TEXT NOT NULL DEFAULT '',
            last_error TEXT NOT NULL DEFAULT '',
            turns_total INT NOT NULL DEFAULT 0,
            home_chat_id TEXT NOT NULL DEFAULT '',
            created_by TEXT NOT NULL DEFAULT 'operator',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE UNIQUE INDEX IF NOT EXISTS v2_bots_chief_uniq ON v2_bots(is_chief) WHERE is_chief`,
		`CREATE TABLE IF NOT EXISTS v2_bot_messages (
            id BIGSERIAL PRIMARY KEY,
            from_bot TEXT NOT NULL DEFAULT '',
            to_bot TEXT NOT NULL DEFAULT '',
            kind TEXT NOT NULL DEFAULT 'handoff',
            item_id TEXT NOT NULL DEFAULT '',
            body TEXT NOT NULL DEFAULT '',
            refs JSONB NOT NULL DEFAULT '[]'::jsonb,
            hops INT NOT NULL DEFAULT 0,
            requires_action BOOLEAN NOT NULL DEFAULT false,
            status TEXT NOT NULL DEFAULT 'pending',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            done_at TIMESTAMPTZ
        )`,
		`CREATE INDEX IF NOT EXISTS v2_bot_messages_to_idx ON v2_bot_messages(to_bot, id DESC)`,
		`ALTER TABLE v2_chats ADD COLUMN IF NOT EXISTS bot_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_chat_messages ADD COLUMN IF NOT EXISTS bot_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_items ADD COLUMN IF NOT EXISTS bot_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_items ADD COLUMN IF NOT EXISTS origin_bot TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_items ADD COLUMN IF NOT EXISTS handoff_count INT NOT NULL DEFAULT 0`,
		`ALTER TABLE v2_runs ADD COLUMN IF NOT EXISTS bot_id TEXT NOT NULL DEFAULT ''`,
		// Keep existing deployments' column defaults in sync with the new
		// generous defaults (CREATE TABLE IF NOT EXISTS does not alter them).
		`ALTER TABLE v2_runs ALTER COLUMN max_rounds SET DEFAULT 200`,
		`ALTER TABLE v2_runs ALTER COLUMN max_duration_sec SET DEFAULT 14400`,
		`CREATE INDEX IF NOT EXISTS v2_runs_bot_status_idx ON v2_runs(bot_id, status)`,
		`CREATE INDEX IF NOT EXISTS v2_runs_bot_created_idx ON v2_runs(bot_id, created_at DESC)`,
		`UPDATE v2_wakeups SET status='done', done_at=now(), dedupe_key='' WHERE dedupe_key <> '' AND id NOT IN (SELECT max(id) FROM v2_wakeups WHERE dedupe_key <> '' GROUP BY agent, dedupe_key)`,
		`DO $mig$ BEGIN CREATE UNIQUE INDEX v2_wakeups_dedupe_uniq ON v2_wakeups(agent, dedupe_key) WHERE dedupe_key <> ''; EXCEPTION WHEN duplicate_table THEN NULL; END $mig$`,
		`ALTER TABLE v2_wakeups ADD COLUMN IF NOT EXISTS attempts INT NOT NULL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS v2_activities (
			id TEXT PRIMARY KEY,
			bot_id TEXT NOT NULL DEFAULT '',
			bot_name TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			summary TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '{}',
			run_id TEXT NOT NULL DEFAULT '',
			item_id TEXT NOT NULL DEFAULT '',
			created_at timestamptz NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX IF NOT EXISTS v2_activities_created_idx ON v2_activities(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS v2_activities_bot_idx ON v2_activities(bot_id, created_at DESC)`,
		// Token-budget gates were removed (we do not cap LLM spend, only host
		// resources); drop the obsolete columns.
		`ALTER TABLE v2_bots DROP COLUMN IF EXISTS daily_token_budget`,
		`ALTER TABLE v2_bots DROP COLUMN IF EXISTS launch_token_cap`,
		`ALTER TABLE v2_runs DROP COLUMN IF EXISTS max_tokens`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("v2 store migrate: %w", err)
		}
	}
	if err := s.migrateAssetsAndTraffic(ctx); err != nil {
		return fmt.Errorf("v2 assets/traffic migrate: %w", err)
	}
	if err := s.migrateRunMessages(ctx); err != nil {
		return fmt.Errorf("v2 run messages migrate: %w", err)
	}
	if err := s.migrateCredentialVault(ctx); err != nil {
		return fmt.Errorf("v2 credential vault migrate: %w", err)
	}
	if err := s.migrateDepthUnlimited(ctx); err != nil {
		return err
	}
	if err := s.migrateGroupChats(ctx); err != nil {
		return fmt.Errorf("v2 group chats migrate: %w", err)
	}
	if err := s.migrateHypothesisRegistry(ctx); err != nil {
		return fmt.Errorf("v2 hypothesis registry migrate: %w", err)
	}
	if err := MigrateLootAdvancedQueryIndexes(ctx, s); err != nil {
		return fmt.Errorf("v2 loot query indexes migrate: %w", err)
	}
	return nil
}

// Pool exposes the underlying pgxpool for read-only test assertions and diagnostics.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

func (s *Store) migrateDepthUnlimited(ctx context.Context) error {
	// Unlock Bot per-run concurrency caps that were strangling parallel deep work
	// (official role templates had recon=2, vuln=2, intel=1).
	if _, err := s.pool.Exec(ctx, `UPDATE v2_bots SET max_concurrent_runs = 0 WHERE role_template IN ('recon','vuln','intel') AND max_concurrent_runs IN (1,2)`); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_bots SET
        soul = replace(replace(soul,
            '严禁记录明文密码/密钥。', '关键凭据允许记录明文到平台凭据库（只有平台自身模型渠道的 Key 不写进记忆）。'),
            '验证时对 private_key 等敏感密钥原文严格脱敏、绝不写入报告正文；避免高频刷接口。', '验证与汇报时对 owner 要求查看的凭据原文展示完整明文（打码只针对平台自身模型渠道 Key）；避免无意义高频刷接口，但对已验证的真实凭据要积极挖掘其权限面。')
        WHERE soul LIKE '%严禁记录明文密码/密钥%' OR soul LIKE '%严格脱敏、绝不写入报告正文%'`)
	if err != nil {
		return err
	}
	// Legacy Bot-created runs carried hard max_rounds=40..500 caps which caused
	// premature max_rounds terminations. Unlock them (0 = unlimited) while keeping
	// explicit short-lived sandbox verification runs (<=40 rounds) untouched.
	_, err = s.pool.Exec(ctx, `UPDATE v2_runs SET max_rounds=0 WHERE origin <> 'verification' AND max_rounds BETWEEN 1 AND 999`)
	return err
}
