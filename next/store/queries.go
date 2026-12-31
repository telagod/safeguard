package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/models"
)

// --- Model configs (models.Store implementation) ---

func (s *Store) InsertModel(ctx context.Context, m *models.Config, encKey, encHeaders string) error {
	retry, _ := json.Marshal(m.Retry)
	if m.RetryJSON != "" {
		retry = []byte(m.RetryJSON)
	}
	err := s.pool.QueryRow(ctx, `INSERT INTO v2_model_configs
        (name, format, base_url, model, api_key_enc, is_default, created_at,
         proxy, custom_headers_enc, session_header_mode, session_header_key, session_recovery_mode,
         prompt_cache_key_mode, user_agent, rate_per_second, rate_per_minute, context_window_k,
         max_tokens, max_tokens_field, streaming, temperature, thinking_type, reasoning_effort,
         price_input_per_m, price_output_per_m, price_cache_read_per_m, price_cache_write_per_m,
         priority, pool_exclude, enabled, retry_json)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31)
        RETURNING id`,
		m.Name, m.Format, m.BaseURL, m.Model, encKey, m.IsDefault, m.CreatedAt,
		m.Proxy, encHeaders, m.SessionHeaderMode, m.SessionHeaderKey, m.SessionRecovery,
		m.PromptCacheKey, m.UserAgent, m.RatePerSecond, m.RatePerMinute, m.ContextWindowK,
		m.MaxTokens, m.MaxTokensField, m.Streaming, m.Temperature, m.ThinkingType, m.ReasoningEffort,
		m.PriceInputPerM, m.PriceOutputPerM, m.PriceCacheReadPerM, m.PriceCacheWritePerM,
		m.Priority, m.PoolExclude, m.Enabled, retry).Scan(&m.ID)
	return err
}

func (s *Store) UpdateModel(ctx context.Context, m *models.Config, encKey, encHeaders string) error {
	retry, _ := json.Marshal(m.Retry)
	if m.RetryJSON != "" {
		retry = []byte(m.RetryJSON)
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_model_configs SET
        name=$2, format=$3, base_url=$4, model=$5, api_key_enc=$6,
        proxy=$7, custom_headers_enc=$8, session_header_mode=$9, session_header_key=$10,
        session_recovery_mode=$11, prompt_cache_key_mode=$12, user_agent=$13,
        rate_per_second=$14, rate_per_minute=$15, context_window_k=$16,
        max_tokens=$17, max_tokens_field=$18, streaming=$19, temperature=$20,
        thinking_type=$21, reasoning_effort=$22,
        price_input_per_m=$23, price_output_per_m=$24, price_cache_read_per_m=$25, price_cache_write_per_m=$26,
        priority=$27, pool_exclude=$28, enabled=$29, retry_json=$30
        WHERE id=$1`,
		m.ID, m.Name, m.Format, m.BaseURL, m.Model, encKey,
		m.Proxy, encHeaders, m.SessionHeaderMode, m.SessionHeaderKey,
		m.SessionRecovery, m.PromptCacheKey, m.UserAgent,
		m.RatePerSecond, m.RatePerMinute, m.ContextWindowK,
		m.MaxTokens, m.MaxTokensField, m.Streaming, m.Temperature,
		m.ThinkingType, m.ReasoningEffort,
		m.PriceInputPerM, m.PriceOutputPerM, m.PriceCacheReadPerM, m.PriceCacheWritePerM,
		m.Priority, m.PoolExclude, m.Enabled, retry)
	return err
}

func scanModel(row pgx.Row) (*models.Config, error) {
	var m models.Config
	var enc, encH string
	var retry []byte
	err := row.Scan(&m.ID, &m.Name, &m.Format, &m.BaseURL, &m.Model, &enc, &m.IsDefault, &m.CreatedAt,
		&m.Proxy, &encH, &m.SessionHeaderMode, &m.SessionHeaderKey, &m.SessionRecovery,
		&m.PromptCacheKey, &m.UserAgent, &m.RatePerSecond, &m.RatePerMinute, &m.ContextWindowK,
		&m.MaxTokens, &m.MaxTokensField, &m.Streaming, &m.Temperature, &m.ThinkingType, &m.ReasoningEffort,
		&m.PriceInputPerM, &m.PriceOutputPerM, &m.PriceCacheReadPerM, &m.PriceCacheWritePerM,
		&m.Priority, &m.PoolExclude, &m.Enabled, &retry)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, models.ErrNotFound
		}
		return nil, err
	}
	m.SetEncKey(enc)
	m.CustomHeadersEnc = encH
	m.CustomHeadersSet = encH != ""
	if len(retry) > 0 && string(retry) != "{}" {
		_ = json.Unmarshal(retry, &m.Retry)
		m.RetryJSON = string(retry)
	}
	return &m, nil
}

const modelCols = `id, name, format, base_url, model, api_key_enc, is_default, created_at,
    proxy, custom_headers_enc, session_header_mode, session_header_key, session_recovery_mode,
    prompt_cache_key_mode, user_agent, rate_per_second, rate_per_minute, context_window_k,
    max_tokens, max_tokens_field, streaming, temperature, thinking_type, reasoning_effort,
    price_input_per_m, price_output_per_m, price_cache_read_per_m, price_cache_write_per_m,
    priority, pool_exclude, enabled, retry_json`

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

// UnpinImplicitActiveRuns clears model_config_id on running/queued runs that did
// not have an explicit profile_ids chain (profile_ids = '[]' or '[0]') and were
// pinned to oldDefaultID (the previous platform default resolved at Create time).
// Those runs follow the active default dynamically via chainProvider.Stream.
func (s *Store) UnpinImplicitActiveRuns(ctx context.Context, oldDefaultID, newDefaultID int64) (int64, error) {
	if oldDefaultID <= 0 || oldDefaultID == newDefaultID {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx, `UPDATE v2_runs SET model_config_id=0
		WHERE status IN ('running','queued') AND model_config_id=$1
		  AND (profile_ids IS NULL OR profile_ids::text IN ('[]', '[0]'))`, oldDefaultID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- Runs ---

func scanRun(row interface{ Scan(...any) error }) (*Run, error) {
	var r Run
	var domJSON, cidJSON, denyJSON, profJSON []byte
	err := row.Scan(&r.ID, &r.RunSeq, &r.Target, &r.Objective, &domJSON, &cidJSON,
		&r.AllowPublicEgress, &denyJSON, &r.PolicyRevision, &r.Status, &r.ModelConfigID,
		&profJSON, &r.Rotate, &r.EnableIntel,
		&r.MaxRounds, &r.MaxDurationSec,
		&r.Rounds, &r.Restarts, &r.TokensUsed, &r.Summary, &r.StopReason, &r.Error,
		&r.CreatedAt, &r.StartedAt, &r.EndedAt,
		&r.Origin, &r.ItemID, &r.DispatchKey, &r.BotID, &r.OriginChatID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(domJSON, &r.ScopeDomains)
	_ = json.Unmarshal(cidJSON, &r.ScopeCIDRs)
	_ = json.Unmarshal(denyJSON, &r.DenyRules)
	_ = json.Unmarshal(profJSON, &r.ProfileIDs)
	return &r, nil
}

const runCols = `id, run_seq, target, objective, scope_domains, scope_cidrs, allow_public_egress, deny_rules, policy_revision,
    status, model_config_id, profile_ids, rotate, enable_intel, max_rounds, max_duration_sec, rounds, restarts, tokens_used, summary, stop_reason, error, created_at, started_at, ended_at,
    origin, item_id, dispatch_key, bot_id, origin_chat_id`

// InsertRun inserts a new run row. run_seq is assigned by BIGSERIAL and read back.
func (s *Store) InsertRun(ctx context.Context, r *Run) error {
	dom, _ := json.Marshal(r.ScopeDomains)
	cid, _ := json.Marshal(r.ScopeCIDRs)
	deny, _ := json.Marshal(r.DenyRules)
	profs, _ := json.Marshal(r.ProfileIDs)
	if profs == nil || string(profs) == "null" {
		profs = []byte("[]")
	}
	if r.PolicyRevision <= 0 {
		r.PolicyRevision = 1
	}
	if r.Status == "" {
		r.Status = RunStatusQueued
	}
	if r.Origin == "" {
		r.Origin = "operator"
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	err := s.pool.QueryRow(ctx, `INSERT INTO v2_runs
        (id, target, objective, scope_domains, scope_cidrs, allow_public_egress, deny_rules, policy_revision,
         status, model_config_id, profile_ids, rotate, enable_intel, max_rounds, max_duration_sec, created_at,
         origin, item_id, dispatch_key, bot_id, origin_chat_id)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21) RETURNING run_seq`,
		r.ID, r.Target, r.Objective, dom, cid, r.AllowPublicEgress, deny, r.PolicyRevision,
		r.Status, r.ModelConfigID, profs, r.Rotate, r.EnableIntel, r.MaxRounds, r.MaxDurationSec, r.CreatedAt,
		r.Origin, r.ItemID, r.DispatchKey, r.BotID, r.OriginChatID).Scan(&r.RunSeq)
	if err != nil && r.DispatchKey != "" && strings.Contains(err.Error(), "v2_runs_dispatch_key_uniq") {
		existing, gerr := s.GetRunByDispatchKey(ctx, r.DispatchKey)
		if gerr == nil {
			*r = *existing
			return nil
		}
	}
	return err
}

// GetRunByDispatchKey finds an existing run created with the given idempotency key.
func (s *Store) GetRunByDispatchKey(ctx context.Context, key string) (*Run, error) {
	if key == "" {
		return nil, ErrNotFound
	}
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM v2_runs WHERE dispatch_key=$1`, key))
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

// ListRunsByStatus returns all runs with the given status in FIFO order.
// ListRunsByBot lists runs owned by a specific bot (no global 100-run truncation).
func (s *Store) ListRunsByBot(ctx context.Context, botID string, limit int) ([]*Run, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT `+runCols+` FROM v2_runs WHERE bot_id=$1 ORDER BY created_at DESC LIMIT $2`, botID, limit)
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

func (s *Store) ListRunsByStatus(ctx context.Context, status string, limit int) ([]*Run, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT `+runCols+` FROM v2_runs WHERE status=$1 ORDER BY created_at ASC LIMIT $2`, status, limit)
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

// MarkRunning sets status running and started_at (only from queued/running).
func (s *Store) MarkRunning(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET status=$1, started_at=COALESCE(started_at, now()), error='' WHERE id=$2 AND status IN ($3,$1)`,
		RunStatusRunning, id, RunStatusQueued)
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

// UpdateRunDuration extends a run's max_duration_sec and returns the new row.
func (s *Store) UpdateRunDuration(ctx context.Context, id string, maxDurationSec int) (*Run, error) {
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET max_duration_sec=$2 WHERE id=$1`, id, maxDurationSec)
	if err != nil {
		return nil, err
	}
	return s.GetRun(ctx, id)
}

// UpdateRunProfiles sets the per-run model profile chain.
func (s *Store) UpdateRunProfiles(ctx context.Context, id string, ids []int64, rotate bool) (*Run, error) {
	if ids == nil {
		ids = []int64{}
	}
	b, _ := json.Marshal(ids)
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET profile_ids=$2, rotate=$3 WHERE id=$1`, id, b, rotate)
	if err != nil {
		return nil, err
	}
	return s.GetRun(ctx, id)
}

// FinishRun sets terminal status and summary.
func (s *Store) FinishRun(ctx context.Context, id, status, stopReason, summary, errMsg string, rounds, restarts int, tokens int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_runs SET status=$2, stop_reason=$3, summary=$4, error=$5, rounds=$6, restarts=$7, tokens_used=$8, ended_at=now() WHERE id=$1`,
		id, status, stopReason, summary, errMsg, rounds, restarts, tokens)
	return err
}

// QueryRunsFinishedBefore returns IDs of finished runs older than N days.
func (s *Store) QueryRunsFinishedBefore(ctx context.Context, days int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM v2_runs
        WHERE status IN ('done','stopped','error') AND ended_at IS NOT NULL
          AND ended_at < now() - make_interval(days => $1)`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DeleteRun removes a run row (cascades loot/events/egress).
func (s *Store) DeleteRun(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM v2_runs WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AddRunScope atomically appends new scope entries and bumps policy_revision.
func (s *Store) AddRunScope(ctx context.Context, id string, domains, cidrs []string, allowPublic bool) (*Run, error) {
	return s.updateRunPolicy(ctx, id, func(r *Run) {
		for _, d := range domains {
			if !containsString(r.ScopeDomains, d) {
				r.ScopeDomains = append(r.ScopeDomains, d)
			}
		}
		for _, c := range cidrs {
			if !containsString(r.ScopeCIDRs, c) {
				r.ScopeCIDRs = append(r.ScopeCIDRs, c)
			}
		}
		r.AllowPublicEgress = r.AllowPublicEgress || allowPublic
	})
}

// UpdateRunDenyRules replaces the run's deny rules and bumps policy_revision.
func (s *Store) UpdateRunDenyRules(ctx context.Context, id string, rules []EgressRule) (*Run, error) {
	return s.updateRunPolicy(ctx, id, func(r *Run) {
		r.DenyRules = append([]EgressRule(nil), rules...)
	})
}

// UpdateRunPolicyAtomic applies fn to the run row with optimistic concurrency
// and bumps policy_revision (used for scope/deny changes while running).
func (s *Store) updateRunPolicy(ctx context.Context, id string, fn func(r *Run)) (*Run, error) {
	for attempt := 0; attempt < 5; attempt++ {
		r, err := s.GetRun(ctx, id)
		if err != nil {
			return nil, err
		}
		fn(r)
		dom, _ := json.Marshal(r.ScopeDomains)
		cid, _ := json.Marshal(r.ScopeCIDRs)
		deny, _ := json.Marshal(r.DenyRules)
		if r.ScopeDomains == nil {
			dom = []byte("[]")
		}
		if r.ScopeCIDRs == nil {
			cid = []byte("[]")
		}
		if r.DenyRules == nil {
			deny = []byte("[]")
		}
		tag, err := s.pool.Exec(ctx, `UPDATE v2_runs SET scope_domains=$2, scope_cidrs=$3, allow_public_egress=$4, deny_rules=$5, policy_revision=policy_revision+1
            WHERE id=$1 AND policy_revision=$6`, id, dom, cid, r.AllowPublicEgress, deny, r.PolicyRevision)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 1 {
			return s.GetRun(ctx, id)
		}
	}
	return nil, errors.New("concurrent policy update conflict, retry")
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// RecoverInterruptedRuns requeues runs that were 'running' when the server restarted
// (or were marked interrupted by server_restarted previously and not user-stopped),
// so restarts never kill autonomous work. Rounds and tokens_used are preserved.
func (s *Store) RecoverInterruptedRuns(ctx context.Context) (int64, error) {
	// Requeue runs interrupted by server restarts or transient backend/model errors (bounded by restarts<20
	// so permanently broken tasks never loop forever). Never requeue user-stopped or clean done runs.
	tag, err := s.pool.Exec(ctx, `UPDATE v2_runs SET status=$1, stop_reason='', ended_at=NULL, error='', restarts=restarts+1
WHERE status=$2
   OR (status=$3 AND stop_reason='server_restarted')
   OR (status='error' AND restarts < 20 AND (stop_reason LIKE 'backend_init_error%' OR stop_reason LIKE 'error:%' OR error LIKE '%backend_init_error%' OR error LIKE '%sandbox%'))`,
		RunStatusQueued, RunStatusRunning, RunStatusInterrupted)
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
	if l.SeveritySource == "" {
		l.SeveritySource = "auto"
	}
	if l.Severity == "" {
		l.Severity = "medium"
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_loot
        (run_id, dedup_key, kind, target, vuln_class, title, category, severity, severity_source, plain, fix, evidence, verdict, qualification, spend_usd, spend_known, reason, occurrences, updated_at, poc_content, baseline_content, secret_enc)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,GREATEST(1,$18),now(),$19,$20,$21)
        ON CONFLICT (run_id, dedup_key) DO UPDATE SET
            kind = CASE WHEN EXCLUDED.kind <> '' THEN EXCLUDED.kind ELSE v2_loot.kind END,
            target = CASE WHEN EXCLUDED.target <> '' THEN EXCLUDED.target ELSE v2_loot.target END,
            vuln_class = CASE WHEN EXCLUDED.vuln_class <> '' THEN EXCLUDED.vuln_class ELSE v2_loot.vuln_class END,
            title = CASE WHEN EXCLUDED.title <> '' THEN EXCLUDED.title ELSE v2_loot.title END,
            category = CASE WHEN EXCLUDED.category <> '' AND v2_loot.severity_source <> 'manual' THEN EXCLUDED.category WHEN EXCLUDED.category <> '' AND v2_loot.category = '' THEN EXCLUDED.category ELSE v2_loot.category END,
            severity = CASE WHEN v2_loot.severity_source = 'manual' THEN v2_loot.severity ELSE EXCLUDED.severity END,
            severity_source = CASE WHEN v2_loot.severity_source = 'manual' THEN 'manual' ELSE EXCLUDED.severity_source END,
            plain = CASE WHEN EXCLUDED.plain <> '' THEN EXCLUDED.plain ELSE v2_loot.plain END,
            fix = CASE WHEN EXCLUDED.fix <> '' THEN EXCLUDED.fix ELSE v2_loot.fix END,
            evidence = CASE WHEN EXCLUDED.evidence <> '' THEN EXCLUDED.evidence ELSE v2_loot.evidence END,
            verdict = CASE WHEN v2_loot.verdict = 'verified' THEN 'verified' ELSE EXCLUDED.verdict END,
            qualification = CASE WHEN v2_loot.verdict = 'verified' THEN 'qualified' ELSE EXCLUDED.qualification END,
            spend_usd = GREATEST(v2_loot.spend_usd, EXCLUDED.spend_usd),
            spend_known = v2_loot.spend_known OR EXCLUDED.spend_known,
            reason = CASE WHEN EXCLUDED.reason <> '' THEN EXCLUDED.reason ELSE v2_loot.reason END,
            occurrences = v2_loot.occurrences + 1,
            updated_at = now(),
            poc_content = CASE WHEN EXCLUDED.poc_content <> '' THEN EXCLUDED.poc_content ELSE v2_loot.poc_content END,
            baseline_content = CASE WHEN EXCLUDED.baseline_content <> '' THEN EXCLUDED.baseline_content ELSE v2_loot.baseline_content END,
            secret_enc = CASE WHEN EXCLUDED.secret_enc <> '' THEN EXCLUDED.secret_enc ELSE v2_loot.secret_enc END`,
		l.RunID, l.DedupKey, l.Kind, l.Target, l.VulnClass, l.Title, l.Category, l.Severity, l.SeveritySource, l.Plain, l.Fix, l.Evidence, l.Verdict, qual, l.SpendUSD, l.SpendKnown, l.Reason, maxInt(1, l.Occurrences), l.PoCContent, l.BaselineContent, l.SecretEnc)
	return err
}

const lootCols = `id, run_id, dedup_key, kind, target, vuln_class, title, category, severity, severity_source, plain, fix, evidence, verdict, qualification, spend_usd, spend_known, reason, occurrences, updated_at, disposition, note, tags, poc_content, baseline_content, secret_enc`

func scanLoot(row interface{ Scan(...any) error }) (*Loot, error) {
	var l Loot
	var tags []byte
	if err := row.Scan(&l.ID, &l.RunID, &l.DedupKey, &l.Kind, &l.Target, &l.VulnClass, &l.Title, &l.Category, &l.Severity, &l.SeveritySource, &l.Plain, &l.Fix, &l.Evidence, &l.Verdict, &l.Qualification, &l.SpendUSD, &l.SpendKnown, &l.Reason, &l.Occurrences, &l.UpdatedAt, &l.Disposition, &l.Note, &tags, &l.PoCContent, &l.BaselineContent, &l.SecretEnc); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(tags, &l.Tags)
	if lootDecryptFn != nil && l.SecretEnc != "" {
		l.Secret = lootDecryptFn(l.SecretEnc)
	}
	l.SecretEnc = ""
	if l.Severity == "" {
		l.Severity = "medium"
	}
	return &l, nil
}

func (s *Store) ListLoot(ctx context.Context, runID string) ([]*Loot, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+lootCols+` FROM v2_loot WHERE run_id=$1 ORDER BY (verdict='verified') DESC, CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END, id ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Loot
	for rows.Next() {
		l, err := scanLoot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LootFilter filters global loot queries (/api/loot).
type LootFilter struct {
	Verdict     string // comma-separated allowed
	Severity    string // comma-separated allowed
	Category    string
	Disposition string
	Q           string
	Limit       int
}

// ListAllLoot returns loot across all runs (severity-ordered then newest), filtered.
func (s *Store) ListAllLoot(ctx context.Context, verdict, disposition, q string, limit int) ([]*Loot, error) {
	return s.QueryLoot(ctx, LootFilter{Verdict: verdict, Disposition: disposition, Q: q, Limit: limit})
}

// QueryLoot runs a filtered, severity-prioritized query over v2_loot.
func (s *Store) QueryLoot(ctx context.Context, f LootFilter) ([]*Loot, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	csvMatch := `($1='' OR verdict = ANY(string_to_array($1, ',')))`
	_ = csvMatch
	rows, err := s.pool.Query(ctx, `SELECT `+lootCols+` FROM v2_loot
        WHERE ($1='' OR verdict = ANY(string_to_array($1, ',')))
          AND ($2='' OR disposition=$2)
          AND ($3='' OR plain ILIKE '%'||$3||'%' OR target ILIKE '%'||$3||'%' OR vuln_class ILIKE '%'||$3||'%' OR title ILIKE '%'||$3||'%')
          AND ($4='' OR severity = ANY(string_to_array($4, ',')))
          AND ($5='' OR category=$5)
        ORDER BY (verdict='verified') DESC,
                 CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,
                 updated_at DESC, id DESC
        LIMIT $6`, f.Verdict, f.Disposition, f.Q, f.Severity, f.Category, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Loot
	for rows.Next() {
		l, err := scanLoot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LootSeverityCounts returns counts of verified loot by severity (for dashboard / findings header).
func (s *Store) LootSeverityCounts(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{"critical": 0, "high": 0, "medium": 0, "low": 0, "info": 0}
	rows, err := s.pool.Query(ctx, `SELECT COALESCE(NULLIF(severity,''),'medium'), count(*) FROM v2_loot WHERE verdict='verified' GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

func (s *Store) GetLoot(ctx context.Context, id int64) (*Loot, error) {
	return scanLoot(s.pool.QueryRow(ctx, `SELECT `+lootCols+` FROM v2_loot WHERE id=$1`, id))
}

var validDispositions = map[string]bool{
	"": true, "open": true, "confirmed": true, "reported": true, "accepted": true,
	"rejected": true, "fixed": true, "ignored": true, "duplicate": true, "sealed": true,
}

// UpdateLootDisposition updates the triage fields of one loot row.
func (s *Store) UpdateLootDisposition(ctx context.Context, id int64, disposition, note string, tags []string) (*Loot, error) {
	if !validDispositions[disposition] {
		return nil, errors.New("invalid disposition")
	}
	if tags == nil {
		tags = []string{}
	}
	b, _ := json.Marshal(tags)
	_, err := s.pool.Exec(ctx, `UPDATE v2_loot SET disposition=$2, note=$3, tags=$4 WHERE id=$1`, id, disposition, note, b)
	if err != nil {
		return nil, err
	}
	return s.GetLoot(ctx, id)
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
// When afterSeq <= 0, returns the NEWEST limit events (not the oldest) so opening a
// long-running task never floods the browser with ancient history.
func (s *Store) ListEventsSince(ctx context.Context, runID string, afterSeq int64, limit int) ([]*Event, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	q := `SELECT run_id, seq, created_at, kind, text, data FROM v2_events WHERE run_id=$1 AND seq > $2 ORDER BY seq ASC LIMIT $3`
	if afterSeq <= 0 {
		q = `SELECT run_id, seq, created_at, kind, text, data FROM (SELECT run_id, seq, created_at, kind, text, data FROM v2_events WHERE run_id=$1 ORDER BY seq DESC LIMIT $3) sub ORDER BY seq ASC`
	}
	rows, err := s.pool.Query(ctx, q, runID, afterSeq, limit)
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

// AppendRunObjective appends a steering note to a run's objective.
func (s *Store) AppendRunObjective(ctx context.Context, id, text string) (*Run, error) {
	r, err := s.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	sep := "\n\n"
	if r.Objective == "" {
		sep = ""
	}
	obj := r.Objective + sep + "[追加调度指令] " + text
	_, err = s.pool.Exec(ctx, `UPDATE v2_runs SET objective=$2 WHERE id=$1`, id, obj)
	if err != nil {
		return nil, err
	}
	r.Objective = obj
	return r, nil
}

// UpdateLootClassification manually overrides a finding's severity/category (marks severity_source='manual').
func (s *Store) UpdateLootClassification(ctx context.Context, id int64, category, severity, title string) (*Loot, error) {
	cur, err := s.GetLoot(ctx, id)
	if err != nil {
		return nil, err
	}
	if category == "" {
		category = cur.Category
	}
	if severity == "" {
		severity = cur.Severity
	}
	if title == "" {
		title = cur.Title
	}
	_, err = s.pool.Exec(ctx, `UPDATE v2_loot SET category=$2, severity=$3, severity_source='manual', title=$4 WHERE id=$1`, id, category, severity, title)
	if err != nil {
		return nil, err
	}
	return s.GetLoot(ctx, id)
}

// ClassifyUncategorizedLoot updates rows missing category/severity using fn, skipping manual overrides.
func (s *Store) ClassifyUncategorizedLoot(ctx context.Context, limit int, fn func(*Loot) (category, severity, title string)) (int, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+lootCols+` FROM v2_loot WHERE (severity='' OR category='') AND severity_source <> 'manual' ORDER BY id ASC LIMIT $1`, limit)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var items []*Loot
	for rows.Next() {
		l, err := scanLoot(rows)
		if err != nil {
			return 0, err
		}
		items = append(items, l)
	}
	rows.Close()
	updated := 0
	for _, l := range items {
		cat, sev, title := fn(l)
		if _, err := s.pool.Exec(ctx, `UPDATE v2_loot SET category=$2, severity=$3, title=$4 WHERE id=$1 AND severity_source <> 'manual'`, l.ID, cat, sev, title); err == nil {
			updated++
		}
	}
	return updated, nil
}

// ReclassifyLootAuto updates auto-managed rows' category/severity without touching manual overrides.
func (s *Store) ReclassifyLootAuto(ctx context.Context, id int64, category, severity, title string) (*Loot, error) {
	if category != "" || severity != "" {
		_, err := s.pool.Exec(ctx, `UPDATE v2_loot SET
            category = CASE WHEN $2 <> '' THEN $2 ELSE category END,
            severity = CASE WHEN $3 <> '' THEN $3 ELSE severity END,
            title = CASE WHEN title = '' AND $4 <> '' THEN $4 ELSE title END
            WHERE id=$1 AND severity_source <> 'manual'`, id, category, severity, title)
		if err != nil {
			return nil, err
		}
	}
	return s.GetLoot(ctx, id)
}

// ListEventsByKindsSince returns recent events matching given kinds (in ascending seq order, last `limit` rows).
func (s *Store) ListEventsByKindsSince(ctx context.Context, runID string, afterSeq int64, kinds []string, limit int) ([]*Event, error) {
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	if len(kinds) == 0 {
		return []*Event{}, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT run_id, seq, created_at, kind, text, data FROM (
    SELECT run_id, seq, created_at, kind, text, data FROM v2_events
    WHERE run_id=$1 AND seq > $2 AND kind = ANY($3) ORDER BY seq DESC LIMIT $4
) sub ORDER BY seq ASC`, runID, afterSeq, kinds, limit)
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
	return out, nil
}

// lootDecryptFn decrypts SecretEnc into Loot.Secret on all scanLoot reads.
var lootDecryptFn func(string) string

// SetLootDecryptor registers the platform SecretBox decryptor so API queries return plaintext secrets.
func (s *Store) SetLootDecryptor(fn func(string) string) { lootDecryptFn = fn }
