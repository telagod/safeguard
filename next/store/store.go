// Package store is the persistence layer for the next-generation system.
// It connects to PostgreSQL via pgx/v5 and ONLY creates/reads/writes four v2_
// tables (v2_runs, v2_loot, v2_events, v2_model_configs). It never touches any
// pre-existing table.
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
	RunStatusRunning     = "running"
	RunStatusDone        = "done"
	RunStatusStopped     = "stopped"
	RunStatusInterrupted = "interrupted"
	RunStatusError       = "error"
)

// Run is one autonomous engagement stored in v2_runs.
type Run struct {
	ID                string   `json:"id"`      // UUID-like string; also used as runner TaskID
	RunSeq            int64    `json:"run_seq"` // monotonic sequence -> runner RunDir = "i<RunSeq>"
	Target            string   `json:"target"`
	Objective         string   `json:"objective,omitempty"`
	ScopeDomains      []string `json:"scope_domains,omitempty"`
	ScopeCIDRs        []string `json:"scope_cidrs,omitempty"`
	AllowPublicEgress bool     `json:"allow_public_egress"`

	PolicyRevision int64  `json:"policy_revision"` // >=1, bumped on explicit user scope additions
	Status         string `json:"status"`
	ModelConfigID  int64  `json:"model_config_id,omitempty"`

	MaxRounds      int   `json:"max_rounds"`
	MaxDurationSec int   `json:"max_duration_sec"`
	MaxTokens      int64 `json:"max_tokens"`

	Rounds     int    `json:"rounds"`
	Restarts   int    `json:"restarts"`
	TokensUsed int64  `json:"tokens_used"`
	Summary    string `json:"summary"`
	StopReason string `json:"stop_reason,omitempty"`
	Error      string `json:"error,omitempty"`

	CreatedAt time.Time  `json:"created_at"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// Loot is one merged finding/credential record (verified loot OR excluded lead).
type Loot struct {
	ID            int64     `json:"id"`
	RunID         string    `json:"run_id"`
	DedupKey      string    `json:"dedup_key"`
	Kind          string    `json:"kind"` // credential | vuln
	Target        string    `json:"target"`
	VulnClass     string    `json:"vuln_class,omitempty"`
	Plain         string    `json:"plain"`
	Fix           string    `json:"fix,omitempty"`
	Evidence      string    `json:"evidence,omitempty"`
	Verdict       string    `json:"verdict"`       // verified | sealed | rejected | unverified | out_of_scope | low_value
	Qualification string    `json:"qualification"` // qualified | sealed | ""
	SpendUSD      float64   `json:"spend_usd"`
	SpendKnown    bool      `json:"spend_known"`
	Reason        string    `json:"reason,omitempty"`
	Occurrences   int       `json:"occurrences"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Event is a stream record stored in v2_events for SSE replay & live tail.
type Event struct {
	RunID     string         `json:"run_id"`
	Seq       int64          `json:"seq"`
	CreatedAt time.Time      `json:"created_at"`
	Kind      string         `json:"kind"` // log | command | output | status | loot | note | error
	Text      string         `json:"text"`
	Data      map[string]any `json:"data,omitempty"`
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

// Migrate creates the four v2_ tables idempotently. It NEVER alters or drops
// any existing table.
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
		`CREATE TABLE IF NOT EXISTS v2_runs (
            id TEXT PRIMARY KEY,
            run_seq BIGSERIAL NOT NULL UNIQUE,
            target TEXT NOT NULL,
            objective TEXT NOT NULL DEFAULT '',
            scope_domains JSONB NOT NULL DEFAULT '[]'::jsonb,
            scope_cidrs JSONB NOT NULL DEFAULT '[]'::jsonb,
            allow_public_egress BOOLEAN NOT NULL DEFAULT FALSE,
            policy_revision BIGINT NOT NULL DEFAULT 1,
            status TEXT NOT NULL DEFAULT 'running',
            model_config_id BIGINT NOT NULL DEFAULT 0,
            max_rounds INT NOT NULL DEFAULT 80,
            max_duration_sec INT NOT NULL DEFAULT 7200,
            max_tokens BIGINT NOT NULL DEFAULT 0,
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
		`CREATE INDEX IF NOT EXISTS v2_runs_created_idx ON v2_runs(created_at DESC)`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("v2 store migrate: %w", err)
		}
	}
	return nil
}
