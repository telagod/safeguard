package store

import (
	"context"
	"strings"
	"time"
)

// SharedHypothesis is a cross-run hypothesis/dead-end record keyed by
// (target_key, signature) so parallel and future runs on the same target host
// avoid re-proposing directions already refuted or currently under test.
type SharedHypothesis struct {
	TargetKey   string    `json:"target_key"`
	Signature   string    `json:"signature"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	Status      string    `json:"status"` // open|active|refuted|exhausted|verified
	OutcomeNote string    `json:"outcome_note"`
	RunCount    int       `json:"run_count"`
	LastRunID   string    `json:"last_run_id"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (s *Store) migrateHypothesisRegistry(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS v2_hypothesis_registry (
			target_key TEXT NOT NULL,
			signature TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			status TEXT NOT NULL,
			outcome_note TEXT NOT NULL DEFAULT '',
			source_runs TEXT[] NOT NULL DEFAULT '{}',
			updated_at timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (target_key, signature)
		)`,
		`CREATE INDEX IF NOT EXISTS v2_hyp_registry_target_status_idx ON v2_hypothesis_registry(target_key, status, updated_at DESC)`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// UpsertSharedHypotheses records a batch of observations for one target_key.
// An incoming terminal status (refuted/exhausted/verified) never regresses back
// to open/active from an older snapshot of a different run.
func (s *Store) UpsertSharedHypotheses(ctx context.Context, targetKey, runID string, rows []SharedHypothesis) error {
	if targetKey == "" || len(rows) == 0 {
		return nil
	}
	// Deduplicate within batch by signature.
	seen := map[string]SharedHypothesis{}
	for _, r := range rows {
		if r.Signature == "" || r.Title == "" {
			continue
		}
		seen[r.Signature] = r
	}
	for _, r := range seen {
		_, err := s.pool.Exec(ctx, `
			INSERT INTO v2_hypothesis_registry (target_key, signature, kind, title, status, outcome_note, source_runs, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6, ARRAY[$7]::text[], now())
			ON CONFLICT (target_key, signature) DO UPDATE SET
				kind = CASE WHEN EXCLUDED.kind<>'' THEN EXCLUDED.kind ELSE v2_hypothesis_registry.kind END,
				title = EXCLUDED.title,
				status = CASE
					WHEN v2_hypothesis_registry.status IN ('refuted','exhausted','verified') AND EXCLUDED.status IN ('open','active')
						THEN v2_hypothesis_registry.status
					ELSE EXCLUDED.status END,
				outcome_note = CASE WHEN EXCLUDED.outcome_note<>'' THEN EXCLUDED.outcome_note ELSE v2_hypothesis_registry.outcome_note END,
				source_runs = CASE WHEN EXCLUDED.source_runs[1] = ANY(v2_hypothesis_registry.source_runs)
					THEN v2_hypothesis_registry.source_runs
					ELSE array_append(v2_hypothesis_registry.source_runs, EXCLUDED.source_runs[1]) END,
				updated_at = now()`,
			targetKey, r.Signature, r.Kind, r.Title, r.Status, r.OutcomeNote, runID)
		if err != nil {
			return err
		}
	}
	return nil
}

// ListSharedHypothesesForTargets returns recent registry entries for a set of
// target_keys (canonical host:port or host), ordered refuted/exhausted first.
func (s *Store) ListSharedHypothesesForTargets(ctx context.Context, targetKeys []string, limit int) ([]SharedHypothesis, error) {
	if len(targetKeys) == 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 80
	}
	rows, err := s.pool.Query(ctx, `
		SELECT target_key, signature, kind, title, status, outcome_note,
		       cardinality(source_runs) AS run_count, coalesce(source_runs[cardinality(source_runs)],''), updated_at
		FROM v2_hypothesis_registry
		WHERE target_key = ANY($1::text[])
		  AND updated_at > now() - interval '7 days'
		ORDER BY CASE status WHEN 'refuted' THEN 1 WHEN 'exhausted' THEN 2 WHEN 'active' THEN 3 WHEN 'verified' THEN 4 ELSE 5 END,
		         updated_at DESC
		LIMIT $2`, targetKeys, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SharedHypothesis{}
	for rows.Next() {
		var h SharedHypothesis
		if err := rows.Scan(&h.TargetKey, &h.Signature, &h.Kind, &h.Title, &h.Status, &h.OutcomeNote, &h.RunCount, &h.LastRunID, &h.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// RegistryTargetKeys extracts the canonical host:port target key from a raw run target string.
func RegistryTargetKeys(raw string) []string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return nil
	}
	s := raw
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	// Strip scheme and path/query.
	rest := strings.SplitN(s, "://", 2)[1]
	rest = strings.SplitN(rest, "/", 2)[0]
	rest = strings.SplitN(rest, "?", 2)[0]
	if rest == "" {
		return nil
	}
	if i := strings.LastIndex(rest, ":"); i > 0 {
		host, port := rest[:i], rest[i+1:]
		if (port == "443" && strings.HasPrefix(s, "https://")) || (port == "80" && strings.HasPrefix(s, "http://")) {
			return []string{host}
		}
		return []string{rest, host}
	}
	return []string{rest}
}
