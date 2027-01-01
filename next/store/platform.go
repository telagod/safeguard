package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// --- Settings KV ---

// GetSetting returns the stored JSON value and encrypted blob for key. found is
// false when the key does not exist.
func (s *Store) GetSetting(ctx context.Context, key string) (value []byte, enc string, found bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT value, value_enc FROM v2_settings WHERE key=$1`, key).Scan(&value, &enc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	return value, enc, true, nil
}

// GetSettingsValues batch-reads non-encrypted v2_settings values by key in one
// round-trip (used by /api/runs to avoid one SELECT per run for briefs).
func (s *Store) GetSettingsValues(ctx context.Context, keys []string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT key, value FROM v2_settings WHERE key = ANY($1)`, keys)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return out, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetSetting upserts a JSON value (enc may be empty).
func (s *Store) SetSetting(ctx context.Context, key string, value any, enc string) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO v2_settings (key, value, value_enc, updated_at) VALUES ($1,$2,$3,now())
        ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, value_enc=EXCLUDED.value_enc, updated_at=now()`, key, b, enc)
	return err
}

// --- LLM usage ---

// InsertLLMUsage records one model call.
func (s *Store) InsertLLMUsage(ctx context.Context, u *LLMUsage) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_llm_usage
        (run_id, round, purpose, profile_id, profile_name, model, format, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, latency_ms, status, error_class, created_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,now())`,
		u.RunID, u.Round, u.Purpose, u.ProfileID, u.ProfileName, u.Model, u.Format,
		u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.LatencyMS, u.Status, u.ErrorClass)
	return err
}

// UsageSummary is one aggregated bucket (by day, profile or model).
type UsageSummary struct {
	Day              string  `json:"day,omitempty"`
	ProfileID        int64   `json:"profile_id,omitempty"`
	ProfileName      string  `json:"profile_name,omitempty"`
	Model            string  `json:"model,omitempty"`
	Format           string  `json:"format,omitempty"`
	Calls            int64   `json:"calls"`
	Errors           int64   `json:"errors"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CostEUR          float64 `json:"cost_eur"`
	AvgLatencyMS     float64 `json:"avg_latency_ms"`
}

// UsageTotals aggregates all usage in a window.
type UsageTotals struct {
	Days             int     `json:"days"`
	Calls            int64   `json:"calls"`
	Errors           int64   `json:"errors"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CostEUR          float64 `json:"cost_eur"`
	AvgLatencyMS     float64 `json:"avg_latency_ms"`
}

// AgentTokensToday returns input+output tokens consumed today (UTC) by the
// chat/supervisor agents (tagged run_id = agent:chat | agent:supervisor).
func (s *Store) AgentTokensToday(ctx context.Context) (int64, error) {
	var sum int64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(SUM(input_tokens + output_tokens), 0)
        FROM v2_llm_usage WHERE run_id IN ('agent:chat','agent:supervisor') AND created_at >= date_trunc('day', now() AT TIME ZONE 'UTC')`).Scan(&sum)
	return sum, err
}

// UsageTotalsSince returns totals for the last days.
func (s *Store) UsageTotalsSince(ctx context.Context, days int) (UsageTotals, error) {
	t := UsageTotals{Days: days}
	err := s.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status<>'ok'),
        COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0),
        COALESCE(sum(cache_read_tokens),0), COALESCE(sum(cache_write_tokens),0),
        COALESCE(avg(latency_ms),0)
        FROM v2_llm_usage WHERE created_at >= now() - make_interval(days => $1)`, days).
		Scan(&t.Calls, &t.Errors, &t.InputTokens, &t.OutputTokens, &t.CacheReadTokens, &t.CacheWriteTokens, &t.AvgLatencyMS)
	if err != nil {
		return t, err
	}
	cost, cerr := s.UsageCostSince(ctx, days)
	if cerr == nil {
		t.CostEUR = cost
	}
	return t, nil
}

// UsageCostSince computes estimated cost (EUR) using profile prices at query
// time (profiles may have been edited or deleted since the call).
func (s *Store) UsageCostSince(ctx context.Context, days int) (float64, error) {
	var cost float64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(sum(
            u.input_tokens::float8/1e6 * COALESCE(m.price_input_per_m,0) +
            u.output_tokens::float8/1e6 * COALESCE(m.price_output_per_m,0) +
            u.cache_read_tokens::float8/1e6 * COALESCE(m.price_cache_read_per_m,0) +
            u.cache_write_tokens::float8/1e6 * COALESCE(m.price_cache_write_per_m,0)), 0)
        FROM v2_llm_usage u LEFT JOIN v2_model_configs m ON m.id = u.profile_id
        WHERE u.created_at >= now() - make_interval(days => $1)`, days).Scan(&cost)
	return cost, err
}

// UsageByDay returns per-day usage in a window.
func (s *Store) UsageByDay(ctx context.Context, days int) ([]UsageSummary, error) {
	rows, err := s.pool.Query(ctx, `SELECT to_char(date_trunc('day', u.created_at), 'YYYY-MM-DD') AS d,
        count(*), count(*) FILTER (WHERE u.status<>'ok'),
        COALESCE(sum(u.input_tokens),0), COALESCE(sum(u.output_tokens),0),
        COALESCE(sum(u.cache_read_tokens),0), COALESCE(sum(u.cache_write_tokens),0),
        COALESCE(sum(u.input_tokens::float8/1e6 * COALESCE(m.price_input_per_m,0) +
            u.output_tokens::float8/1e6 * COALESCE(m.price_output_per_m,0) +
            u.cache_read_tokens::float8/1e6 * COALESCE(m.price_cache_read_per_m,0) +
            u.cache_write_tokens::float8/1e6 * COALESCE(m.price_cache_write_per_m,0)),0),
        COALESCE(avg(u.latency_ms),0)
        FROM v2_llm_usage u LEFT JOIN v2_model_configs m ON m.id=u.profile_id
        WHERE u.created_at >= now() - make_interval(days => $1)
        GROUP BY 1 ORDER BY 1 ASC`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageSummary
	for rows.Next() {
		var x UsageSummary
		if err := rows.Scan(&x.Day, &x.Calls, &x.Errors, &x.InputTokens, &x.OutputTokens, &x.CacheReadTokens, &x.CacheWriteTokens, &x.CostEUR, &x.AvgLatencyMS); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// UsageByProfile aggregates usage per profile in a window.
func (s *Store) UsageByProfile(ctx context.Context, days int) ([]UsageSummary, error) {
	rows, err := s.pool.Query(ctx, `SELECT u.profile_id, COALESCE(m.name,'') , COALESCE(m.model,''), COALESCE(m.format,''),
        count(*), count(*) FILTER (WHERE u.status<>'ok'),
        COALESCE(sum(u.input_tokens),0), COALESCE(sum(u.output_tokens),0),
        COALESCE(sum(u.cache_read_tokens),0), COALESCE(sum(u.cache_write_tokens),0),
        COALESCE(sum(u.input_tokens::float8/1e6 * COALESCE(m.price_input_per_m,0) +
            u.output_tokens::float8/1e6 * COALESCE(m.price_output_per_m,0) +
            u.cache_read_tokens::float8/1e6 * COALESCE(m.price_cache_read_per_m,0) +
            u.cache_write_tokens::float8/1e6 * COALESCE(m.price_cache_write_per_m,0)),0),
        COALESCE(avg(u.latency_ms),0)
        FROM v2_llm_usage u LEFT JOIN v2_model_configs m ON m.id=u.profile_id
        WHERE u.created_at >= now() - make_interval(days => $1)
        GROUP BY 1,2,3,4 ORDER BY (COALESCE(sum(u.input_tokens),0)+COALESCE(sum(u.output_tokens),0)) DESC`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageSummary
	for rows.Next() {
		var x UsageSummary
		if err := rows.Scan(&x.ProfileID, &x.ProfileName, &x.Model, &x.Format, &x.Calls, &x.Errors, &x.InputTokens, &x.OutputTokens, &x.CacheReadTokens, &x.CacheWriteTokens, &x.CostEUR, &x.AvgLatencyMS); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// UsageByRun aggregates usage per run (latest 100 runs in the window).
func (s *Store) UsageByRun(ctx context.Context, days int) ([]UsageSummary, error) {
	rows, err := s.pool.Query(ctx, `SELECT u.run_id, count(*), count(*) FILTER (WHERE u.status<>'ok'),
        COALESCE(sum(u.input_tokens),0), COALESCE(sum(u.output_tokens),0),
        COALESCE(sum(u.cache_read_tokens),0), COALESCE(sum(u.cache_write_tokens),0),
        COALESCE(sum(u.input_tokens::float8/1e6 * COALESCE(m.price_input_per_m,0) +
            u.output_tokens::float8/1e6 * COALESCE(m.price_output_per_m,0) +
            u.cache_read_tokens::float8/1e6 * COALESCE(m.price_cache_read_per_m,0) +
            u.cache_write_tokens::float8/1e6 * COALESCE(m.price_cache_write_per_m,0)),0),
        COALESCE(avg(u.latency_ms),0)
        FROM v2_llm_usage u LEFT JOIN v2_model_configs m ON m.id=u.profile_id
        WHERE u.created_at >= now() - make_interval(days => $1) AND u.run_id <> ''
        GROUP BY 1 ORDER BY (COALESCE(sum(u.input_tokens),0)+COALESCE(sum(u.output_tokens),0)) DESC LIMIT 100`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageSummary
	for rows.Next() {
		var x UsageSummary
		if err := rows.Scan(&x.ProfileName, &x.Calls, &x.Errors, &x.InputTokens, &x.OutputTokens, &x.CacheReadTokens, &x.CacheWriteTokens, &x.CostEUR, &x.AvgLatencyMS); err != nil {
			return nil, err
		}
		// ProfileName field carries the run id for this grouping.
		out = append(out, x)
	}
	return out, rows.Err()
}

// ListRecentUsageSince returns the latest calls within the last `days` days.
func (s *Store) ListRecentUsageSince(ctx context.Context, days, limit int) ([]LLMUsage, error) {
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	if days < 1 {
		days = 30
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, round, purpose, profile_id, profile_name, model, format,
        input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, latency_ms, status, error_class, created_at
        FROM v2_llm_usage WHERE created_at >= now() - make_interval(days => $1) ORDER BY id DESC LIMIT $2`, days, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LLMUsage
	for rows.Next() {
		var u LLMUsage
		if err := rows.Scan(&u.ID, &u.RunID, &u.Round, &u.Purpose, &u.ProfileID, &u.ProfileName, &u.Model, &u.Format,
			&u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.CacheWriteTokens, &u.LatencyMS, &u.Status, &u.ErrorClass, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ListRecentUsage returns the latest calls.
func (s *Store) ListRecentUsage(ctx context.Context, limit int) ([]LLMUsage, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, round, purpose, profile_id, profile_name, model, format,
        input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, latency_ms, status, error_class, created_at
        FROM v2_llm_usage ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LLMUsage
	for rows.Next() {
		var u LLMUsage
		if err := rows.Scan(&u.ID, &u.RunID, &u.Round, &u.Purpose, &u.ProfileID, &u.ProfileName, &u.Model, &u.Format,
			&u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.CacheWriteTokens, &u.LatencyMS, &u.Status, &u.ErrorClass, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UsageByRunDetail returns one run's totals plus recent calls.
func (s *Store) UsageByRunDetail(ctx context.Context, runID string, limit int) (UsageTotals, []LLMUsage, error) {
	var t UsageTotals
	if err := s.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status<>'ok'),
        COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0),
        COALESCE(sum(cache_read_tokens),0), COALESCE(sum(cache_write_tokens),0), COALESCE(avg(latency_ms),0)
        FROM v2_llm_usage WHERE run_id=$1`, runID).Scan(&t.Calls, &t.Errors, &t.InputTokens, &t.OutputTokens, &t.CacheReadTokens, &t.CacheWriteTokens, &t.AvgLatencyMS); err != nil {
		return t, nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, round, purpose, profile_id, profile_name, model, format,
        input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, latency_ms, status, error_class, created_at
        FROM v2_llm_usage WHERE run_id=$1 ORDER BY id DESC LIMIT $2`, runID, limit)
	if err != nil {
		return t, nil, err
	}
	defer rows.Close()
	var out []LLMUsage
	for rows.Next() {
		var u LLMUsage
		if err := rows.Scan(&u.ID, &u.RunID, &u.Round, &u.Purpose, &u.ProfileID, &u.ProfileName, &u.Model, &u.Format,
			&u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.CacheWriteTokens, &u.LatencyMS, &u.Status, &u.ErrorClass, &u.CreatedAt); err != nil {
			return t, nil, err
		}
		out = append(out, u)
	}
	return t, out, rows.Err()
}

// --- LLM health (breaker persistence) ---

// LoadLLMHealth returns non-expired breaker states.
func (s *Store) LoadLLMHealth(ctx context.Context) ([]LLMHealth, error) {
	rows, err := s.pool.Query(ctx, `SELECT profile_id, fails, trips, open_until, last_error, last_at FROM v2_llm_health WHERE open_until IS NULL OR open_until > now()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LLMHealth
	for rows.Next() {
		var h LLMHealth
		var open *time.Time
		var last *time.Time
		if err := rows.Scan(&h.ProfileID, &h.Fails, &h.Trips, &open, &h.LastError, &last); err != nil {
			return nil, err
		}
		if open != nil {
			h.OpenUntil = *open
		}
		if last != nil {
			h.LastAt = *last
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SaveLLMHealth upserts one breaker state.
func (s *Store) SaveLLMHealth(ctx context.Context, h LLMHealth) error {
	var open *time.Time
	if !h.OpenUntil.IsZero() {
		o := h.OpenUntil
		open = &o
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_llm_health (profile_id, fails, trips, open_until, last_error, last_at)
        VALUES ($1,$2,$3,$4,$5,$6)
        ON CONFLICT (profile_id) DO UPDATE SET fails=EXCLUDED.fails, trips=EXCLUDED.trips, open_until=EXCLUDED.open_until, last_error=EXCLUDED.last_error, last_at=EXCLUDED.last_at`,
		h.ProfileID, h.Fails, h.Trips, open, h.LastError, h.LastAt)
	return err
}

// DeleteLLMHealth clears one profile's breaker state.
func (s *Store) DeleteLLMHealth(ctx context.Context, profileID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM v2_llm_health WHERE profile_id=$1`, profileID)
	return err
}

// --- Egress events ---

// InsertEgressEvent stores one parsed egress log row (deduplicated).
func (s *Store) InsertEgressEvent(ctx context.Context, e *EgressEvent) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO v2_egress_events
        (run_id, ts, host, port, resolved_ip, protocol, decision, bytes, upstream_id, error_code, attempts, status_code)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
        ON CONFLICT (run_id, ts, host, port, decision, resolved_ip) DO NOTHING`,
		e.RunID, e.TS, e.Host, e.Port, e.ResolvedIP, e.Protocol, e.Decision, e.Bytes, e.UpstreamID, e.ErrorCode, e.Attempts, e.StatusCode)
	return tag.RowsAffected() > 0, err
}

// InsertEgressEventsBatch inserts many egress rows in a single multi-row INSERT
// with ON CONFLICT DO NOTHING, returning which inputs were newly inserted.
func (s *Store) InsertEgressEventsBatch(ctx context.Context, rows []*EgressEvent) ([]bool, error) {
	out := make([]bool, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	// Build VALUES ($1..$12), ... — max 500 rows per query keeps params well under 65535.
	// Simpler & reliable: use unnest with parallel arrays and RETURNING.
	var (
		runIDs, tss, hosts, ips, protos, decisions, upIDs, errCodes []string
		ports, bytesArr, attempts, statusCodes                      []int64
	)
	for _, e := range rows {
		runIDs = append(runIDs, e.RunID)
		tss = append(tss, e.TS)
		hosts = append(hosts, e.Host)
		ports = append(ports, int64(e.Port))
		ips = append(ips, e.ResolvedIP)
		protos = append(protos, e.Protocol)
		decisions = append(decisions, e.Decision)
		bytesArr = append(bytesArr, e.Bytes)
		upIDs = append(upIDs, e.UpstreamID)
		errCodes = append(errCodes, e.ErrorCode)
		attempts = append(attempts, int64(e.Attempts))
		statusCodes = append(statusCodes, int64(e.StatusCode))
	}
	qrows, err := s.pool.Query(ctx, `INSERT INTO v2_egress_events
        (run_id, ts, host, port, resolved_ip, protocol, decision, bytes, upstream_id, error_code, attempts, status_code)
        SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::bigint[], $5::text[], $6::text[], $7::text[], $8::bigint[], $9::text[], $10::text[], $11::bigint[], $12::bigint[])
        ON CONFLICT (run_id, ts, host, port, decision, resolved_ip) DO NOTHING
        RETURNING run_id || '|' || ts || '|' || host || '|' || port || '|' || decision || '|' || resolved_ip`, runIDs, tss, hosts, ports, ips, protos, decisions, bytesArr, upIDs, errCodes, attempts, statusCodes)
	if err != nil {
		return nil, err
	}
	defer qrows.Close()
	seen := map[string]bool{}
	for qrows.Next() {
		var key string
		if qrows.Scan(&key) == nil {
			seen[key] = true
		}
	}
	for i, e := range rows {
		key := fmt.Sprintf("%s|%s|%s|%d|%s|%s", e.RunID, e.TS, e.Host, e.Port, e.Decision, e.ResolvedIP)
		if seen[key] {
			out[i] = true
			delete(seen, key) // duplicate identical row in same batch: count once
		}
	}
	return out, qrows.Err()
}

// ListEgressEvents returns egress rows for a run with id > afterID.
func (s *Store) ListEgressEvents(ctx context.Context, runID string, afterID int64, limit int) ([]EgressEvent, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, ts, host, port, resolved_ip, protocol, decision, bytes, upstream_id, error_code, attempts, status_code, created_at
        FROM v2_egress_events WHERE run_id=$1 AND id > $2 ORDER BY id ASC LIMIT $3`, runID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EgressEvent
	for rows.Next() {
		var e EgressEvent
		if err := rows.Scan(&e.ID, &e.RunID, &e.TS, &e.Host, &e.Port, &e.ResolvedIP, &e.Protocol, &e.Decision, &e.Bytes, &e.UpstreamID, &e.ErrorCode, &e.Attempts, &e.StatusCode, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListAllEgressEvents searches egress rows across runs.
func (s *Store) ListAllEgressEvents(ctx context.Context, runID, host, decision string, limit int) ([]EgressEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, ts, host, port, resolved_ip, protocol, decision, bytes, upstream_id, error_code, attempts, status_code, created_at
        FROM v2_egress_events
        WHERE ($1='' OR run_id=$1) AND ($2='' OR host ILIKE '%'||$2||'%') AND ($3='' OR decision=$3)
        ORDER BY id DESC LIMIT $4`, runID, host, decision, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EgressEvent
	for rows.Next() {
		var e EgressEvent
		if err := rows.Scan(&e.ID, &e.RunID, &e.TS, &e.Host, &e.Port, &e.ResolvedIP, &e.Protocol, &e.Decision, &e.Bytes, &e.UpstreamID, &e.ErrorCode, &e.Attempts, &e.StatusCode, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteAllEgressEvents removes all stored egress rows and returns the count.
func (s *Store) DeleteAllEgressEvents(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM v2_egress_events`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- Proxy pool ---

// InsertProxyEntry inserts a pool node.
func (s *Store) InsertProxyEntry(ctx context.Context, e *ProxyEntry) error {
	return s.pool.QueryRow(ctx, `INSERT INTO v2_proxy_pool (label, address_enc, address_hint, enabled, created_at, updated_at)
        VALUES ($1,$2,$3,$4,now(),now()) RETURNING id`, e.Label, e.AddressEnc, e.AddressHint, e.Enabled).Scan(&e.ID)
}

// ListProxyEntries returns all pool nodes.
func (s *Store) ListProxyEntries(ctx context.Context) ([]*ProxyEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, label, address_enc, address_hint, enabled, last_check_at, last_check_ok, last_check_error, latency_ms, egress_ip, created_at, updated_at
        FROM v2_proxy_pool ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ProxyEntry
	for rows.Next() {
		var e ProxyEntry
		if err := rows.Scan(&e.ID, &e.Label, &e.AddressEnc, &e.AddressHint, &e.Enabled, &e.LastCheckAt, &e.LastCheckOK, &e.LastCheckError, &e.LatencyMS, &e.EgressIP, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

// GetProxyEntry returns one pool node.
func (s *Store) GetProxyEntry(ctx context.Context, id int64) (*ProxyEntry, error) {
	var e ProxyEntry
	err := s.pool.QueryRow(ctx, `SELECT id, label, address_enc, address_hint, enabled, last_check_at, last_check_ok, last_check_error, latency_ms, egress_ip, created_at, updated_at
        FROM v2_proxy_pool WHERE id=$1`, id).Scan(&e.ID, &e.Label, &e.AddressEnc, &e.AddressHint, &e.Enabled, &e.LastCheckAt, &e.LastCheckOK, &e.LastCheckError, &e.LatencyMS, &e.EgressIP, &e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

// UpdateProxyEntry updates label/address/enabled.
func (s *Store) UpdateProxyEntry(ctx context.Context, e *ProxyEntry) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_proxy_pool SET label=$2, address_enc=$3, address_hint=$4, enabled=$5, updated_at=now() WHERE id=$1`,
		e.ID, e.Label, e.AddressEnc, e.AddressHint, e.Enabled)
	return err
}

// UpdateProxyEntryCheck stores the latest health check result.
func (s *Store) UpdateProxyEntryCheck(ctx context.Context, id int64, ok bool, errMsg string, latencyMS int64, egressIP string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_proxy_pool SET last_check_at=now(), last_check_ok=$2, last_check_error=$3, latency_ms=$4, egress_ip=$5, updated_at=now() WHERE id=$1`,
		id, ok, errMsg, latencyMS, egressIP)
	return err
}

// DeleteProxyEntry removes one pool node.
func (s *Store) DeleteProxyEntry(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM v2_proxy_pool WHERE id=$1`, id)
	return err
}

// --- Notify channels / deliveries ---

// InsertNotifyChannel inserts a channel and fills ID/Revision.
func (s *Store) InsertNotifyChannel(ctx context.Context, ch *NotifyChannel) error {
	fj := ch.FilterJSON
	if len(fj) == 0 {
		fj = []byte("{}")
	}
	return s.pool.QueryRow(ctx, `INSERT INTO v2_notify_channels (name, kind, config_enc, mode, enabled, rate_per_min, filter_json, revision, created_at, updated_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,md5(random()::text || clock_timestamp()::text),now(),now()) RETURNING id, revision`,
		ch.Name, ch.Kind, ch.ConfigEnc, ch.Mode, ch.Enabled, ch.RatePerMin, fj).Scan(&ch.ID, &ch.Revision)
}

// ListNotifyChannels returns all channels.
func (s *Store) ListNotifyChannels(ctx context.Context) ([]*NotifyChannel, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, kind, config_enc, mode, enabled, rate_per_min, filter_json, revision, created_at, updated_at
        FROM v2_notify_channels ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*NotifyChannel
	for rows.Next() {
		var c NotifyChannel
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.ConfigEnc, &c.Mode, &c.Enabled, &c.RatePerMin, &c.FilterJSON, &c.Revision, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// GetNotifyChannel returns one channel.
func (s *Store) GetNotifyChannel(ctx context.Context, id int64) (*NotifyChannel, error) {
	var c NotifyChannel
	err := s.pool.QueryRow(ctx, `SELECT id, name, kind, config_enc, mode, enabled, rate_per_min, filter_json, revision, created_at, updated_at
        FROM v2_notify_channels WHERE id=$1`, id).Scan(&c.ID, &c.Name, &c.Kind, &c.ConfigEnc, &c.Mode, &c.Enabled, &c.RatePerMin, &c.FilterJSON, &c.Revision, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

// UpdateNotifyChannel updates a channel and bumps revision.
func (s *Store) UpdateNotifyChannel(ctx context.Context, ch *NotifyChannel) error {
	fj := ch.FilterJSON
	if len(fj) == 0 {
		fj = []byte("{}")
	}
	err := s.pool.QueryRow(ctx, `UPDATE v2_notify_channels SET name=$2, kind=$3, config_enc=$4, mode=$5, enabled=$6, rate_per_min=$7, filter_json=$8, revision=md5(random()::text || clock_timestamp()::text), updated_at=now()
        WHERE id=$1 RETURNING revision`, ch.ID, ch.Name, ch.Kind, ch.ConfigEnc, ch.Mode, ch.Enabled, ch.RatePerMin, fj).Scan(&ch.Revision)
	return err
}

// DeleteNotifyChannel removes a channel (its deliveries cascade).
func (s *Store) DeleteNotifyChannel(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM v2_notify_channels WHERE id=$1`, id)
	return err
}

// InsertNotifyDelivery records one delivery attempt.
func (s *Store) InsertNotifyDelivery(ctx context.Context, d *NotifyDelivery) error {
	return s.pool.QueryRow(ctx, `INSERT INTO v2_notify_deliveries (channel_id, run_id, kind, title, summary, status, attempts, last_error, sent_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		d.ChannelID, d.RunID, d.Kind, d.Title, d.Summary, d.Status, d.Attempts, d.LastError, d.SentAt).Scan(&d.ID)
}

// ListNotifyDeliveries returns recent delivery records.
func (s *Store) ListNotifyDeliveries(ctx context.Context, channelID int64, limit int) ([]NotifyDelivery, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT d.id, d.channel_id, COALESCE(c.name,''), d.run_id, d.kind, d.title, d.summary, d.status, d.attempts, d.last_error, d.created_at, d.sent_at
        FROM v2_notify_deliveries d LEFT JOIN v2_notify_channels c ON c.id = d.channel_id
        WHERE ($1 = 0 OR d.channel_id = $1) ORDER BY d.id DESC LIMIT $2`, channelID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotifyDelivery
	for rows.Next() {
		var d NotifyDelivery
		if err := rows.Scan(&d.ID, &d.ChannelID, &d.ChannelName, &d.RunID, &d.Kind, &d.Title, &d.Summary, &d.Status, &d.Attempts, &d.LastError, &d.CreatedAt, &d.SentAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// NotifyStats are the summary counters for the notification page.
type NotifyStats struct {
	Channels   int64 `json:"channels"`
	ChannelsOn int64 `json:"channels_on"`
	SentToday  int64 `json:"sent_today"`
	Pending    int64 `json:"pending"`
	Failed     int64 `json:"failed"`
}

// NotifyStatsNow computes notification counters.
func (s *Store) NotifyStatsNow(ctx context.Context) (NotifyStats, error) {
	var st NotifyStats
	err := s.pool.QueryRow(ctx, `SELECT
        (SELECT count(*) FROM v2_notify_channels),
        (SELECT count(*) FROM v2_notify_channels WHERE enabled),
        (SELECT count(*) FROM v2_notify_deliveries WHERE status='sent' AND created_at >= date_trunc('day', now())),
        (SELECT count(*) FROM v2_notify_deliveries WHERE status='pending'),
        (SELECT count(*) FROM v2_notify_deliveries WHERE status='failed')`).Scan(&st.Channels, &st.ChannelsOn, &st.SentToday, &st.Pending, &st.Failed)
	return st, err
}

// --- Sessions ---

// InsertSession stores a login session.
func (s *Store) InsertSession(ctx context.Context, sess *Session) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_sessions (jti, created_at, expires_at, user_agent, ip) VALUES ($1,now(),$2,$3,$4)`,
		sess.JTI, sess.ExpiresAt, sess.UserAgent, sess.IP)
	return err
}

// GetSession returns one session by jti.
func (s *Store) GetSession(ctx context.Context, jti string) (*Session, error) {
	var x Session
	err := s.pool.QueryRow(ctx, `SELECT jti, created_at, expires_at, revoked_at, user_agent, ip FROM v2_sessions WHERE jti=$1`, jti).
		Scan(&x.JTI, &x.CreatedAt, &x.ExpiresAt, &x.RevokedAt, &x.UserAgent, &x.IP)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &x, err
}

// RevokeSession marks one session revoked.
func (s *Store) RevokeSession(ctx context.Context, jti string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_sessions SET revoked_at=now() WHERE jti=$1 AND revoked_at IS NULL`, jti)
	return err
}

// RevokeAllSessions revokes every active session (password change).
func (s *Store) RevokeAllSessions(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_sessions SET revoked_at=now() WHERE revoked_at IS NULL`)
	return err
}

// CountActiveSessions counts non-revoked non-expired sessions.
func (s *Store) CountActiveSessions(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM v2_sessions WHERE revoked_at IS NULL AND expires_at > now()`).Scan(&n)
	return n, err
}

// --- Audit log ---

// InsertAudit appends one audit record.
func (s *Store) InsertAudit(ctx context.Context, actor, action, target, detail string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_audit_log (actor, action, target, detail) VALUES ($1,$2,$3,$4)`, actor, action, target, detail)
	return err
}

// ListAudit returns the latest audit records.
func (s *Store) ListAudit(ctx context.Context, limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `SELECT id, ts, actor, action, target, detail FROM v2_audit_log ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditLog
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.TS, &a.Actor, &a.Action, &a.Target, &a.Detail); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CountRunsByStatus returns the number of runs in each status.
func (s *Store) CountRunsByStatus(ctx context.Context) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM v2_runs GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var st string
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// RunStats summarizes all runs in v2_runs without pagination limits, so the
// dashboard KPI cards reflect global totals rather than the latest 200 runs.
type RunStats struct {
	Total        int64            `json:"total"`
	ByStatus     map[string]int64 `json:"by_status"`
	TokensUsed   int64            `json:"tokens_used"`
	VerifiedLoot int64            `json:"verified_loot"`
}

// RunStats returns global run status counts, token usage, and verified findings.
func (s *Store) RunStats(ctx context.Context) (*RunStats, error) {
	byStatus, err := s.CountRunsByStatus(ctx)
	if err != nil {
		return nil, err
	}
	out := &RunStats{ByStatus: byStatus}
	for _, n := range byStatus {
		out.Total += n
	}
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(sum(tokens_used), 0) FROM v2_runs`).Scan(&out.TokensUsed); err != nil {
		return nil, err
	}
	out.VerifiedLoot, err = s.CountVerifiedLoot(ctx, "")
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CountLootVerified counts verified loot across all runs (optionally per run).
func (s *Store) CountVerifiedLoot(ctx context.Context, runID string) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM v2_loot WHERE verdict='verified' AND ($1='' OR run_id=$1)`, runID).Scan(&n)
	return n, err
}

// CountVerifiedLootByRun returns the verified-loot count per run id in a single
// grouped query. Callers listing many runs must use this instead of calling
// CountVerifiedLoot/ListLoot per run (N+1 round-trips per polled request).
func (s *Store) CountVerifiedLootByRun(ctx context.Context, runIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(runIDs))
	if len(runIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT run_id, count(*) FROM v2_loot
        WHERE verdict='verified' AND run_id = ANY($1) GROUP BY run_id`, runIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// Exec runs a raw SQL statement on the pool (used by retention jobs).
func (s *Store) Exec(ctx context.Context, sql string, args ...any) (int64, error) {
	tag, err := s.pool.Exec(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// IsUniqueViolation reports whether err is a PostgreSQL unique violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// BuildRunFilter is a small helper for keyword filtering (unused placeholder kept
// for future search endpoints).
func BuildRunFilter(q string) string { return strings.TrimSpace(q) }
