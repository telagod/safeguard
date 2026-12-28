package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/models"
)

// --- Model configs (models.Store implementation) ---

func (s *Store) InsertModel(ctx context.Context, m *models.Config, encKey string) error {
	err := s.pool.QueryRow(ctx, `INSERT INTO v2_model_configs (name, format, base_url, model, api_key_enc, is_default, created_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, m.Name, m.Format, m.BaseURL, m.Model, encKey, m.IsDefault, m.CreatedAt).Scan(&m.ID)
	return err
}

func scanModel(row pgx.Row) (*models.Config, error) {
	var m models.Config
	var enc string
	err := row.Scan(&m.ID, &m.Name, &m.Format, &m.BaseURL, &m.Model, &enc, &m.IsDefault, &m.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, models.ErrNotFound
		}
		return nil, err
	}
	m.SetEncKey(enc)
	return &m, nil
}

const modelCols = `id, name, format, base_url, model, api_key_enc, is_default, created_at`

func (s *Store) ListModels(ctx context.Context) ([]*models.Config, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+modelCols+` FROM v2_model_configs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*models.Config
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetModel(ctx context.Context, id int64) (*models.Config, error) {
	return scanModel(s.pool.QueryRow(ctx, `SELECT `+modelCols+` FROM v2_model_configs WHERE id=$1`, id))
}

func (s *Store) GetDefaultModel(ctx context.Context) (*models.Config, error) {
	return scanModel(s.pool.QueryRow(ctx, `SELECT `+modelCols+` FROM v2_model_configs WHERE is_default=true ORDER BY id DESC LIMIT 1`))
}

func (s *Store) DeleteModel(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM v2_model_configs WHERE id=$1`, id)
	return err
}

func (s *Store) ClearDefaultModels(ctx context.Context, exceptID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_model_configs SET is_default=false WHERE id<>$1`, exceptID)
	return err
}

func (s *Store) SetDefaultModel(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_model_configs SET is_default=true WHERE id=$1`, id)
	return err
}

// --- Runs ---

func scanRun(row interface{ Scan(...any) error }) (*Run, error) {
	var r Run
	var domJSON, cidJSON []byte
	err := row.Scan(&r.ID, &r.RunSeq, &r.Target, &r.Objective, &domJSON, &cidJSON,
		&r.AllowPublicEgress, &r.PolicyRevision, &r.Status, &r.ModelConfigID,
		&r.MaxRounds, &r.MaxDurationSec, &r.MaxTokens,
		&r.Rounds, &r.Restarts, &r.TokensUsed, &r.Summary, &r.StopReason, &r.Error,
		&r.CreatedAt, &r.StartedAt, &r.EndedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(domJSON, &r.ScopeDomains)
	_ = json.Unmarshal(cidJSON, &r.ScopeCIDRs)
	return &r, nil
}

const runCols = `id, run_seq, target, objective, scope_domains, scope_cidrs, allow_public_egress, policy_revision,
    status, model_config_id, max_rounds, max_duration_sec, max_tokens, rounds, restarts, tokens_used, summary, stop_reason, error, created_at, started_at, ended_at`

// InsertRun inserts a new run row. run_seq is assigned by BIGSERIAL and read back.
func (s *Store) InsertRun(ctx context.Context, r *Run) error {
	dom, _ := json.Marshal(r.ScopeDomains)
	cid, _ := json.Marshal(r.ScopeCIDRs)
	if r.PolicyRevision <= 0 {
		r.PolicyRevision = 1
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	return s.pool.QueryRow(ctx, `INSERT INTO v2_runs
        (id, target, objective, scope_domains, scope_cidrs, allow_public_egress, policy_revision, status, model_config_id, max_rounds, max_duration_sec, max_tokens, created_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING run_seq`,
		r.ID, r.Target, r.Objective, dom, cid, r.AllowPublicEgress, r.PolicyRevision, r.Status, r.ModelConfigID, r.MaxRounds, r.MaxDurationSec, r.MaxTokens, r.CreatedAt).Scan(&r.RunSeq)
}

func (s *Store) GetRun(ctx context.Context, id string) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM v2_runs WHERE id=$1`, id))
}

func (s *Store) ListRuns(ctx context.Context, limit int) ([]*Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+runCols+` FROM v2_runs ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkRunning sets status running and started_at.
func (s *Store) MarkRunning(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET status=$1, started_at=now(), error='' WHERE id=$2`, RunStatusRunning, id)
	return err
}

// UpdateRunRounds updates round/restart counters without touching tokens_used.
func (s *Store) UpdateRunRounds(ctx context.Context, id string, rounds, restarts int) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET rounds=$2, restarts=$3 WHERE id=$1`, id, rounds, restarts)
	return err
}

// UpdateRunProgress updates round/restart/token counters periodically.
func (s *Store) UpdateRunProgress(ctx context.Context, id string, rounds, restarts int, tokens int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET rounds=$2, restarts=$3, tokens_used=$4 WHERE id=$1`, id, rounds, restarts, tokens)
	return err
}

// FinishRun sets terminal status and summary.
func (s *Store) FinishRun(ctx context.Context, id, status, stopReason, summary, errMsg string, rounds, restarts int, tokens int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET status=$2, stop_reason=$3, summary=$4, error=$5, rounds=$6, restarts=$7, tokens_used=$8, ended_at=now() WHERE id=$1`,
		id, status, stopReason, summary, errMsg, rounds, restarts, tokens)
	return err
}

// AddRunScope atomically appends new scope entries and bumps policy_revision.
func (s *Store) AddRunScope(ctx context.Context, id string, domains, cidrs []string, allowPublic bool) (*Run, error) {
	// Use simple retry loop for optimistic concurrency.
	for attempt := 0; attempt < 5; attempt++ {
		r, err := s.GetRun(ctx, id)
		if err != nil {
			return nil, err
		}
		mergedDoms := append([]string(nil), r.ScopeDomains...)
		for _, d := range domains {
			found := false
			for _, x := range mergedDoms {
				if x == d {
					found = true
					break
				}
			}
			if !found {
				mergedDoms = append(mergedDoms, d)
			}
		}
		mergedCIDRs := append([]string(nil), r.ScopeCIDRs...)
		for _, c := range cidrs {
			found := false
			for _, x := range mergedCIDRs {
				if x == c {
					found = true
					break
				}
			}
			if !found {
				mergedCIDRs = append(mergedCIDRs, c)
			}
		}
		domJSON, _ := json.Marshal(mergedDoms)
		cidJSON, _ := json.Marshal(mergedCIDRs)
		tag, err := s.pool.Exec(ctx, `UPDATE v2_runs SET scope_domains=$2, scope_cidrs=$3, allow_public_egress=$4, policy_revision=policy_revision+1
            WHERE id=$1 AND policy_revision=$5`, id, domJSON, cidJSON, r.AllowPublicEgress || allowPublic, r.PolicyRevision)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 1 {
			return s.GetRun(ctx, id)
		}
	}
	return nil, errors.New("concurrent scope update conflict, retry")
}

// RecoverInterruptedRuns marks any v2_runs still 'running' after a server restart
// as 'interrupted' (a single active process owns in-memory runs). Returns count.
func (s *Store) RecoverInterruptedRuns(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE v2_runs SET status=$1, stop_reason='server_restarted', ended_at=now() WHERE status=$2`,
		RunStatusInterrupted, RunStatusRunning)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- Loot ---

// UpsertLoot merges by (run_id, dedup_key): verified status wins over non-verified;
// occurrences accumulate on repeats.
func (s *Store) UpsertLoot(ctx context.Context, l *Loot) error {
	qual := l.Qualification
	if qual == "" {
		if l.Verdict == string(orch.VerdictVerified) {
			qual = "qualified"
		} else if l.Verdict == string(orch.VerdictSealed) {
			qual = "sealed"
		}
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_loot
        (run_id, dedup_key, kind, target, vuln_class, plain, fix, evidence, verdict, qualification, spend_usd, spend_known, reason, occurrences, updated_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,GREATEST(1,$14),now())
        ON CONFLICT (run_id, dedup_key) DO UPDATE SET
            kind = CASE WHEN EXCLUDED.kind <> '' THEN EXCLUDED.kind ELSE v2_loot.kind END,
            target = CASE WHEN EXCLUDED.target <> '' THEN EXCLUDED.target ELSE v2_loot.target END,
            vuln_class = CASE WHEN EXCLUDED.vuln_class <> '' THEN EXCLUDED.vuln_class ELSE v2_loot.vuln_class END,
            plain = CASE WHEN EXCLUDED.plain <> '' THEN EXCLUDED.plain ELSE v2_loot.plain END,
            fix = CASE WHEN EXCLUDED.fix <> '' THEN EXCLUDED.fix ELSE v2_loot.fix END,
            evidence = CASE WHEN EXCLUDED.evidence <> '' THEN EXCLUDED.evidence ELSE v2_loot.evidence END,
            verdict = CASE WHEN v2_loot.verdict = 'verified' THEN 'verified' ELSE EXCLUDED.verdict END,
            qualification = CASE WHEN v2_loot.verdict = 'verified' THEN 'qualified' ELSE EXCLUDED.qualification END,
            spend_usd = GREATEST(v2_loot.spend_usd, EXCLUDED.spend_usd),
            spend_known = v2_loot.spend_known OR EXCLUDED.spend_known,
            reason = CASE WHEN EXCLUDED.reason <> '' THEN EXCLUDED.reason ELSE v2_loot.reason END,
            occurrences = v2_loot.occurrences + 1,
            updated_at = now()`,
		l.RunID, l.DedupKey, l.Kind, l.Target, l.VulnClass, l.Plain, l.Fix, l.Evidence, l.Verdict, qual, l.SpendUSD, l.SpendKnown, l.Reason, maxInt(1, l.Occurrences))
	return err
}

func (s *Store) ListLoot(ctx context.Context, runID string) ([]*Loot, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, dedup_key, kind, target, vuln_class, plain, fix, evidence, verdict, qualification, spend_usd, spend_known, reason, occurrences, updated_at
        FROM v2_loot WHERE run_id=$1 ORDER BY (verdict='verified') DESC, id ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Loot
	for rows.Next() {
		var l Loot
		if err := rows.Scan(&l.ID, &l.RunID, &l.DedupKey, &l.Kind, &l.Target, &l.VulnClass, &l.Plain, &l.Fix, &l.Evidence, &l.Verdict, &l.Qualification, &l.SpendUSD, &l.SpendKnown, &l.Reason, &l.Occurrences, &l.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &l)
	}
	return out, rows.Err()
}

// --- Events ---

// AppendEvent inserts an event and returns its monotonically increasing seq.
func (s *Store) AppendEvent(ctx context.Context, e *Event) error {
	data := e.Data
	if data == nil {
		data = map[string]any{}
	}
	b, _ := json.Marshal(data)
	return s.pool.QueryRow(ctx, `INSERT INTO v2_events (run_id, kind, text, data) VALUES ($1,$2,$3,$4) RETURNING seq, created_at`,
		e.RunID, e.Kind, e.Text, b).Scan(&e.Seq, &e.CreatedAt)
}

// ListEventsSince returns up to limit events for runID with seq > afterSeq in ascending order.
func (s *Store) ListEventsSince(ctx context.Context, runID string, afterSeq int64, limit int) ([]*Event, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `SELECT run_id, seq, created_at, kind, text, data FROM v2_events WHERE run_id=$1 AND seq > $2 ORDER BY seq ASC LIMIT $3`,
		runID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Event
	for rows.Next() {
		var e Event
		var b []byte
		if err := rows.Scan(&e.RunID, &e.Seq, &e.CreatedAt, &e.Kind, &e.Text, &b); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(b, &e.Data)
		out = append(out, &e)
	}
	return out, rows.Err()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
