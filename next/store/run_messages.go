package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// RunMessage is one message in the Bot <-> Task Agent bidirectional channel.
type RunMessage struct {
	ID          int64          `json:"id"`
	RunID       string         `json:"run_id"`
	Direction   string         `json:"direction"` // bot_to_run | run_to_bot
	Kind        string         `json:"kind"`      // instruction | progress | finding | question | final | reply
	Body        string         `json:"body"`
	Meta        map[string]any `json:"meta,omitempty"`
	BotID       string         `json:"bot_id,omitempty"`
	Status      string         `json:"status"` // pending (undelivered to worker) | delivered | processed_by_bot
	CreatedAt   time.Time      `json:"created_at"`
	DeliveredAt *time.Time     `json:"delivered_at,omitempty"`
}

func (s *Store) migrateRunMessages(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS v2_run_messages (
            id BIGSERIAL PRIMARY KEY,
            run_id TEXT NOT NULL,
            direction TEXT NOT NULL,
            kind TEXT NOT NULL DEFAULT 'instruction',
            body TEXT NOT NULL DEFAULT '',
            meta JSONB NOT NULL DEFAULT '{}'::jsonb,
            bot_id TEXT NOT NULL DEFAULT '',
            status TEXT NOT NULL DEFAULT 'pending',
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            delivered_at TIMESTAMPTZ
        )`,
		`CREATE INDEX IF NOT EXISTS idx_v2_run_messages_run ON v2_run_messages (run_id, id ASC)`,
		`CREATE INDEX IF NOT EXISTS idx_v2_run_messages_unread ON v2_run_messages (direction, status, run_id)`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) InsertRunMessage(ctx context.Context, m *RunMessage) (*RunMessage, error) {
	if m.Meta == nil {
		m.Meta = map[string]any{}
	}
	if m.Status == "" {
		if m.Direction == "bot_to_run" {
			m.Status = "pending"
		} else {
			m.Status = "unread"
		}
	}
	b, _ := json.Marshal(m.Meta)
	err := s.pool.QueryRow(ctx, `INSERT INTO v2_run_messages (run_id, direction, kind, body, meta, bot_id, status)
VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id, created_at`, m.RunID, m.Direction, m.Kind, m.Body, b, m.BotID, m.Status).Scan(&m.ID, &m.CreatedAt)
	return m, err
}

func (s *Store) ListRunMessages(ctx context.Context, runID string, limit int) ([]*RunMessage, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, direction, kind, body, meta, bot_id, status, created_at, delivered_at FROM v2_run_messages WHERE run_id=$1 ORDER BY id ASC LIMIT $2`, runID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRunMessages(rows)
}

// ListUnreadRunToBot returns run_to_bot messages not yet delivered to the owning Bot, then marks them delivered.
func (s *Store) TakeUnreadRunToBot(ctx context.Context, runID string, limit int) ([]*RunMessage, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `UPDATE v2_run_messages SET status='delivered' WHERE id IN (
    SELECT id FROM v2_run_messages WHERE run_id=$1 AND direction='run_to_bot' AND status='unread' ORDER BY id ASC LIMIT $2
) RETURNING id, run_id, direction, kind, body, meta, bot_id, status, created_at, delivered_at`, runID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRunMessages(rows)
}

// MarkBotMessagesDeliveredToWorker marks bot_to_run pending messages delivered after injection.
func (s *Store) MarkBotMessagesDeliveredToWorker(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_run_messages SET status='delivered', delivered_at=now() WHERE id = ANY($1)`, ids)
	return err
}

func (s *Store) ListPendingBotToRun(ctx context.Context, runID string, limit int) ([]*RunMessage, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, direction, kind, body, meta, bot_id, status, created_at, delivered_at FROM v2_run_messages WHERE run_id=$1 AND direction='bot_to_run' AND status='pending' ORDER BY id ASC LIMIT $2`, runID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRunMessages(rows)
}

func scanRunMessages(rows interface {
	Next() bool
	Scan(...any) error
	Close()
	Err() error
}) ([]*RunMessage, error) {
	var out []*RunMessage
	for rows.Next() {
		var m RunMessage
		var b []byte
		if err := rows.Scan(&m.ID, &m.RunID, &m.Direction, &m.Kind, &m.Body, &b, &m.BotID, &m.Status, &m.CreatedAt, &m.DeliveredAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(b, &m.Meta)
		m.Body = strings.TrimSpace(m.Body)
		out = append(out, &m)
	}
	return out, rows.Err()
}

// ListPendingBotToRunMulti fetches pending bot->run messages for all given active runIDs
// in ONE query (eliminating N per-run SELECT polls every 2s).
func (s *Store) ListPendingBotToRunMulti(ctx context.Context, runIDs []string, perRunLimit int) (map[string][]*RunMessage, error) {
	out := map[string][]*RunMessage{}
	if len(runIDs) == 0 {
		return out, nil
	}
	if perRunLimit <= 0 {
		perRunLimit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, direction, kind, body, meta, bot_id, status, created_at, delivered_at FROM (
		SELECT *, row_number() OVER (PARTITION BY run_id ORDER BY id ASC) AS rn
		FROM v2_run_messages WHERE run_id = ANY($1) AND direction='bot_to_run' AND status='pending'
	) sub WHERE rn <= $2 ORDER BY run_id, id ASC`, runIDs, perRunLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all, err := scanRunMessages(rows)
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		out[m.RunID] = append(out[m.RunID], m)
	}
	return out, nil
}

// ClaimPendingBotToRunMulti atomically claims pending bot_to_run rows for the
// given active runs (pending -> injecting) using SKIP LOCKED so the immediate
// push after SendRunMessage and the 2s delivery loop never inject the same
// instruction twice. Callers must either MarkBotMessagesDeliveredToWorker
// (pushed) or RequeueBotMessages (channel full / run gone).
func (s *Store) ClaimPendingBotToRunMulti(ctx context.Context, runIDs []string, perRunLimit int) (map[string][]*RunMessage, error) {
	out := map[string][]*RunMessage{}
	if len(runIDs) == 0 {
		return out, nil
	}
	if perRunLimit <= 0 {
		perRunLimit = 20
	}
	rows, err := s.pool.Query(ctx, `WITH picked AS (
		SELECT id, run_id, row_number() OVER (PARTITION BY run_id ORDER BY id ASC) AS rn
		FROM v2_run_messages WHERE run_id = ANY($1) AND direction='bot_to_run' AND status='pending'
		FOR UPDATE SKIP LOCKED
	)
	UPDATE v2_run_messages m SET status='injecting'
	FROM picked WHERE m.id = picked.id AND picked.rn <= $2
	RETURNING m.id, m.run_id, m.direction, m.kind, m.body, m.meta, m.bot_id, m.status, m.created_at, m.delivered_at`, runIDs, perRunLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all, err := scanRunMessages(rows)
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		out[m.RunID] = append(out[m.RunID], m)
	}
	return out, nil
}

// RequeueBotMessages returns claimed-but-not-injected rows back to pending.
func (s *Store) RequeueBotMessages(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_run_messages SET status='pending' WHERE id = ANY($1) AND status='injecting'`, ids)
	return err
}

// ReclaimStaleInjectingBotMessages returns rows stuck in 'injecting' (e.g.
// process crash between claim and ack) to pending.
func (s *Store) ReclaimStaleInjectingBotMessages(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE v2_run_messages SET status='pending' WHERE direction='bot_to_run' AND status='injecting' AND created_at < now() - $1::interval`, fmt.Sprintf("%d seconds", int(olderThan.Seconds())))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ListRecentRunMessages returns the most recent N messages (ordered oldest->newest
// within the returned window), used by Bot read_run_messages on long-running runs.
func (s *Store) ListRecentRunMessages(ctx context.Context, runID string, limit int) ([]*RunMessage, error) {
	if limit <= 0 || limit > 500 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, direction, kind, body, meta, bot_id, status, created_at, delivered_at FROM (
		SELECT * FROM v2_run_messages WHERE run_id=$1 ORDER BY id DESC LIMIT $2
	) sub ORDER BY id ASC`, runID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRunMessages(rows)
}
