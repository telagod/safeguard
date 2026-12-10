package db

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// TokenUsageUnnamedProfile is the sentinel query parameter for llm_usage rows
// recorded without a profile_name (e.g. env/inline fallback calls).
const TokenUsageUnnamedProfile = "__unnamed__"

// TokenUsageSummary captures aggregate token spend, cache efficiency, call
// volume, errors, latency, and optional priced EUR cost for a scope.
type TokenUsageSummary struct {
	TotalTokens      int64    `json:"total_tokens"`
	InputTokens      int64    `json:"input_tokens"`
	UncachedInput    int64    `json:"uncached_input"`
	OutputTokens     int64    `json:"output_tokens"`
	CacheReadTokens  int64    `json:"cache_read_tokens"`
	CacheWriteTokens int64    `json:"cache_write_tokens"`
	CacheHitRate     float64  `json:"cache_hit_rate"`
	Calls            int64    `json:"calls"`
	ErrorCalls       int64    `json:"error_calls"`
	Tasks            int64    `json:"tasks"`
	AvgLatencyMs     int64    `json:"avg_latency_ms"`
	CostEur          *float64 `json:"cost_eur,omitempty"`
}

// TokenUsageBucket is one hourly or daily bucket of non-overlapping token
// segments (uncached_input + cache_read_tokens + cache_write_tokens + output_tokens).
type TokenUsageBucket struct {
	Ts               string `json:"ts"`
	UncachedInput    int64  `json:"uncached_input"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
	Calls            int64  `json:"calls"`
	ErrorCalls       int64  `json:"error_calls"`
}

// TokenUsageDimension summarizes llm_usage grouped along one axis (profile, model, or worker).
type TokenUsageDimension struct {
	Key              string   `json:"key"`
	Calls            int64    `json:"calls"`
	ErrorCalls       int64    `json:"error_calls"`
	Tasks            int64    `json:"tasks"`
	InputTokens      int64    `json:"input_tokens"`
	UncachedInput    int64    `json:"uncached_input"`
	OutputTokens     int64    `json:"output_tokens"`
	CacheReadTokens  int64    `json:"cache_read_tokens"`
	CacheWriteTokens int64    `json:"cache_write_tokens"`
	TotalTokens      int64    `json:"total_tokens"`
	CacheHitRate     float64  `json:"cache_hit_rate"`
	AvgLatencyMs     int64    `json:"avg_latency_ms"`
	CostEur          *float64 `json:"cost_eur,omitempty"`
}

// TokenUsageOverview powers the dashboard's llm_usage-only token panel.
// All slice fields are guaranteed non-nil so JSON serialization emits `[]`.
type TokenUsageOverview struct {
	Range       string                `json:"range"`
	Granularity string                `json:"granularity"`
	Profile     string                `json:"profile"`
	AllTime     TokenUsageSummary     `json:"all_time"`
	Summary     TokenUsageSummary     `json:"summary"`
	Series      []TokenUsageBucket    `json:"series"`
	Profiles    []TokenUsageDimension `json:"profiles"`
	ByModel     []TokenUsageDimension `json:"by_model"`
	ByWorker    []TokenUsageDimension `json:"by_worker"`
}

type tokenUsagePrices struct {
	in, outp, cr, cw float64
}

type usageAgg struct {
	calls      int64
	errorCalls int64
	tasks      int64
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
	latencySum int64
	latencyCnt int64
}

type rawSeriesBucket struct {
	ts         string
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
	calls      int64
	errorCalls int64
}

// EmptyTokenUsageOverview returns a zero-initialized overview with non-nil slices.
func EmptyTokenUsageOverview(rangeKey, profile string) *TokenUsageOverview {
	normRange, gran, _, _ := NormalizeTokenUsageRange(rangeKey)
	return &TokenUsageOverview{
		Range:       normRange,
		Granularity: gran,
		Profile:     strings.TrimSpace(profile),
		Series:      []TokenUsageBucket{},
		Profiles:    []TokenUsageDimension{},
		ByModel:     []TokenUsageDimension{},
		ByWorker:    []TokenUsageDimension{},
	}
}

// NormalizeTokenUsageRange canonicalizes a dashboard range parameter into its
// normalized key, time-series granularity ("hour" or "day"), optional UTC start
// bound, and gap-fill span in days.
func NormalizeTokenUsageRange(raw string) (rangeKey string, granularity string, since *time.Time, gapFillDays int) {
	return normalizeTokenUsageRangeAt(raw, time.Now().UTC())
}

func normalizeTokenUsageRangeAt(raw string, now time.Time) (rangeKey string, granularity string, since *time.Time, gapFillDays int) {
	nowUTC := now.UTC()
	todayUTC := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)

	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "24h":
		endHour := nowUTC.Truncate(time.Hour)
		startHour := endHour.Add(-23 * time.Hour)
		return "24h", "hour", &startHour, 0
	case "7d":
		startDay := todayUTC.AddDate(0, 0, -6)
		return "7d", "day", &startDay, 7
	case "90d":
		startDay := todayUTC.AddDate(0, 0, -89)
		return "90d", "day", &startDay, 0
	case "365d":
		startDay := todayUTC.AddDate(0, 0, -364)
		return "365d", "day", &startDay, 0
	case "all":
		return "all", "day", nil, 0
	default:
		startDay := todayUTC.AddDate(0, 0, -29)
		return "30d", "day", &startDay, 30
	}
}

func parseTokenProfileFilter(raw string) (filter bool, match string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false, ""
	}
	if trimmed == TokenUsageUnnamedProfile {
		return true, ""
	}
	return true, trimmed
}

func calcUncachedInput(input, cacheRead, cacheWrite int64) int64 {
	return max(input-cacheRead-cacheWrite, 0)
}

func calcCacheHitRate(cacheRead, input int64) float64 {
	if input <= 0 || cacheRead <= 0 {
		return 0
	}
	pct := float64(cacheRead) / float64(input) * 100
	if pct > 100 {
		pct = 100
	}
	return math.Round(pct*10) / 10
}

func calcAvgLatency(sum, cnt int64) int64 {
	if cnt <= 0 || sum <= 0 {
		return 0
	}
	return (sum + cnt/2) / cnt
}

func (p tokenUsagePrices) hasPrices() bool {
	return p.in > 0 || p.outp > 0 || p.cr > 0 || p.cw > 0
}

func calcTokenCostEur(priceMap map[string]tokenUsagePrices, profileName string, input, output, cacheRead, cacheWrite int64) *float64 {
	pr, ok := priceMap[profileName]
	if !ok || !pr.hasPrices() {
		return nil
	}
	fresh := calcUncachedInput(input, cacheRead, cacheWrite)
	cost := float64(fresh)/1e6*pr.in +
		float64(output)/1e6*pr.outp +
		float64(cacheRead)/1e6*pr.cr +
		float64(cacheWrite)/1e6*pr.cw
	c := cost
	return &c
}

func (a usageAgg) toSummary(cost *float64) TokenUsageSummary {
	return TokenUsageSummary{
		TotalTokens:      a.input + a.output,
		InputTokens:      a.input,
		UncachedInput:    calcUncachedInput(a.input, a.cacheRead, a.cacheWrite),
		OutputTokens:     a.output,
		CacheReadTokens:  a.cacheRead,
		CacheWriteTokens: a.cacheWrite,
		CacheHitRate:     calcCacheHitRate(a.cacheRead, a.input),
		Calls:            a.calls,
		ErrorCalls:       a.errorCalls,
		Tasks:            a.tasks,
		AvgLatencyMs:     calcAvgLatency(a.latencySum, a.latencyCnt),
		CostEur:          cost,
	}
}

func (a usageAgg) toDimension(key string, cost *float64) TokenUsageDimension {
	return TokenUsageDimension{
		Key:              key,
		Calls:            a.calls,
		ErrorCalls:       a.errorCalls,
		Tasks:            a.tasks,
		InputTokens:      a.input,
		UncachedInput:    calcUncachedInput(a.input, a.cacheRead, a.cacheWrite),
		OutputTokens:     a.output,
		CacheReadTokens:  a.cacheRead,
		CacheWriteTokens: a.cacheWrite,
		TotalTokens:      a.input + a.output,
		CacheHitRate:     calcCacheHitRate(a.cacheRead, a.input),
		AvgLatencyMs:     calcAvgLatency(a.latencySum, a.latencyCnt),
		CostEur:          cost,
	}
}

func (b rawSeriesBucket) toBucket() TokenUsageBucket {
	return TokenUsageBucket{
		Ts:               b.ts,
		UncachedInput:    calcUncachedInput(b.input, b.cacheRead, b.cacheWrite),
		CacheReadTokens:  b.cacheRead,
		CacheWriteTokens: b.cacheWrite,
		OutputTokens:     b.output,
		TotalTokens:      b.input + b.output,
		Calls:            b.calls,
		ErrorCalls:       b.errorCalls,
	}
}

func fillHourlyTokenBuckets(existing map[string]rawSeriesBucket, endHour time.Time, hours int) []TokenUsageBucket {
	if hours <= 0 {
		hours = 24
	}
	end := endHour.UTC().Truncate(time.Hour)
	out := make([]TokenUsageBucket, 0, hours)
	for i := hours - 1; i >= 0; i-- {
		slot := end.Add(-time.Duration(i) * time.Hour).Format("2006-01-02T15:00:00Z")
		if raw, ok := existing[slot]; ok {
			out = append(out, raw.toBucket())
		} else {
			out = append(out, TokenUsageBucket{Ts: slot})
		}
	}
	return out
}

func fillDailyTokenBuckets(existing map[string]rawSeriesBucket, endDay time.Time, days int) []TokenUsageBucket {
	if days <= 0 {
		keys := make([]string, 0, len(existing))
		for k := range existing {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]TokenUsageBucket, 0, len(keys))
		for _, k := range keys {
			out = append(out, existing[k].toBucket())
		}
		return out
	}
	end := time.Date(endDay.UTC().Year(), endDay.UTC().Month(), endDay.UTC().Day(), 0, 0, 0, 0, time.UTC)
	out := make([]TokenUsageBucket, 0, days)
	for i := days - 1; i >= 0; i-- {
		day := end.AddDate(0, 0, -i).Format("2006-01-02")
		if raw, ok := existing[day]; ok {
			out = append(out, raw.toBucket())
		} else {
			out = append(out, TokenUsageBucket{Ts: day})
		}
	}
	return out
}

func (d *DB) loadTokenUsagePrices() (map[string]tokenUsagePrices, error) {
	rows, err := d.Query(`SELECT name, COALESCE(price_input_per_m,0), COALESCE(price_output_per_m,0), COALESCE(price_cache_read_per_m,0), COALESCE(price_cache_write_per_m,0) FROM llm_profiles`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byName := map[string]tokenUsagePrices{}
	seen := map[string]bool{}
	for rows.Next() {
		var name string
		var pr tokenUsagePrices
		if err := rows.Scan(&name, &pr.in, &pr.outp, &pr.cr, &pr.cw); err != nil {
			return nil, err
		}
		if !seen[name] {
			byName[name] = pr
			seen[name] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return byName, nil
}

func (d *DB) queryProfileTotals(since *time.Time) (map[string]usageAgg, usageAgg, error) {
	var (
		rows *sql.Rows
		err  error
	)
	const queryPrefix = `
WITH scoped AS (
	SELECT COALESCE(profile_name, '') AS pname,
	       task_id, input_tokens, output_tokens, cache_read, cache_write, latency_ms, status
	FROM llm_usage`
	const querySuffix = `
)
SELECT COALESCE(pname, ''), GROUPING(pname) AS is_total,
       COUNT(*)::bigint,
       COUNT(*) FILTER (WHERE status = 'error')::bigint,
       COUNT(DISTINCT NULLIF(task_id, ''))::bigint,
       COALESCE(SUM(input_tokens), 0)::bigint,
       COALESCE(SUM(output_tokens), 0)::bigint,
       COALESCE(SUM(cache_read), 0)::bigint,
       COALESCE(SUM(cache_write), 0)::bigint,
       COALESCE(SUM(CASE WHEN latency_ms > 0 THEN latency_ms ELSE 0 END), 0)::bigint,
       COUNT(*) FILTER (WHERE latency_ms > 0)::bigint
FROM scoped
GROUP BY GROUPING SETS ((pname), ())`

	if since != nil {
		rows, err = d.Query(queryPrefix+` WHERE ts >= $1`+querySuffix, *since)
	} else {
		rows, err = d.Query(queryPrefix + querySuffix)
	}
	if err != nil {
		return nil, usageAgg{}, err
	}
	defer rows.Close()

	byProfile := map[string]usageAgg{}
	var grand usageAgg
	for rows.Next() {
		var name string
		var isTotal int
		var agg usageAgg
		if err := rows.Scan(
			&name, &isTotal, &agg.calls, &agg.errorCalls, &agg.tasks,
			&agg.input, &agg.output, &agg.cacheRead, &agg.cacheWrite,
			&agg.latencySum, &agg.latencyCnt,
		); err != nil {
			return nil, usageAgg{}, err
		}
		if isTotal == 1 {
			grand = agg
		} else {
			byProfile[name] = agg
		}
	}
	if err := rows.Err(); err != nil {
		return nil, usageAgg{}, err
	}
	return byProfile, grand, nil
}

func buildProfileDimensions(byProfile map[string]usageAgg, priceMap map[string]tokenUsagePrices) ([]TokenUsageDimension, *float64) {
	dims := make([]TokenUsageDimension, 0, len(byProfile))
	var totalCost float64
	hasCost := false
	for name, agg := range byProfile {
		cost := calcTokenCostEur(priceMap, name, agg.input, agg.output, agg.cacheRead, agg.cacheWrite)
		if cost != nil {
			totalCost += *cost
			hasCost = true
		}
		dims = append(dims, agg.toDimension(name, cost))
	}
	sort.Slice(dims, func(i, j int) bool {
		if dims[i].TotalTokens != dims[j].TotalTokens {
			return dims[i].TotalTokens > dims[j].TotalTokens
		}
		return dims[i].Key < dims[j].Key
	})
	var totalCostPtr *float64
	if hasCost {
		c := totalCost
		totalCostPtr = &c
	}
	return dims, totalCostPtr
}

func buildUsageWhere(since *time.Time, filterProfile bool, profileMatch string) (string, []any) {
	clauses := []string{}
	args := []any{}
	if since != nil {
		args = append(args, *since)
		clauses = append(clauses, fmt.Sprintf("ts >= $%d", len(args)))
	}
	if filterProfile {
		args = append(args, profileMatch)
		clauses = append(clauses, fmt.Sprintf("COALESCE(profile_name, '') = $%d", len(args)))
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func (d *DB) queryTokenDimension(colExpr, fallback string, whereSQL string, args []any, singleProfileCost *struct {
	priceMap    map[string]tokenUsagePrices
	profileName string
}) ([]TokenUsageDimension, error) {
	q := fmt.Sprintf(`
SELECT COALESCE(NULLIF(%s, ''), $%d) AS dim_key,
       COUNT(*)::bigint,
       COUNT(*) FILTER (WHERE status = 'error')::bigint,
       COUNT(DISTINCT NULLIF(task_id, ''))::bigint,
       COALESCE(SUM(input_tokens), 0)::bigint,
       COALESCE(SUM(output_tokens), 0)::bigint,
       COALESCE(SUM(cache_read), 0)::bigint,
       COALESCE(SUM(cache_write), 0)::bigint,
       COALESCE(SUM(CASE WHEN latency_ms > 0 THEN latency_ms ELSE 0 END), 0)::bigint,
       COUNT(*) FILTER (WHERE latency_ms > 0)::bigint
FROM llm_usage%s
GROUP BY 1
ORDER BY (COALESCE(SUM(input_tokens), 0) + COALESCE(SUM(output_tokens), 0)) DESC, 1 ASC`,
		colExpr, len(args)+1, whereSQL)

	qArgs := append(append([]any{}, args...), fallback)
	rows, err := d.Query(q, qArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []TokenUsageDimension{}
	for rows.Next() {
		var key string
		var agg usageAgg
		if err := rows.Scan(
			&key, &agg.calls, &agg.errorCalls, &agg.tasks,
			&agg.input, &agg.output, &agg.cacheRead, &agg.cacheWrite,
			&agg.latencySum, &agg.latencyCnt,
		); err != nil {
			return nil, err
		}
		var cost *float64
		if singleProfileCost != nil {
			cost = calcTokenCostEur(singleProfileCost.priceMap, singleProfileCost.profileName, agg.input, agg.output, agg.cacheRead, agg.cacheWrite)
		}
		out = append(out, agg.toDimension(key, cost))
	}
	return out, rows.Err()
}

// TokenUsageOverview returns a complete, window-scoped summary, hourly/daily
// series, and profile/model/worker breakdowns from the llm_usage metering ledger
// merged with archived cold task aggregates where applicable.
func (d *DB) TokenUsageOverview(rangeKey, profile string) (*TokenUsageOverview, error) {
	return d.tokenUsageOverviewAt(rangeKey, profile, time.Now().UTC())
}

func (d *DB) tokenUsageOverviewAt(rangeKey, profile string, now time.Time) (*TokenUsageOverview, error) {
	if d == nil || d.DB == nil {
		return EmptyTokenUsageOverview(rangeKey, profile), nil
	}

	normRange, granularity, since, gapFillDays := normalizeTokenUsageRangeAt(rangeKey, now)
	filterProfile, profileMatch := parseTokenProfileFilter(profile)
	trimmedProfile := strings.TrimSpace(profile)

	priceMap, err := d.loadTokenUsagePrices()
	if err != nil {
		return nil, err
	}
	archived, err := d.archivedTaskAggregates()
	if err != nil {
		return nil, err
	}

	// Query A: All-time totals across live rows + archived TokenProfiles.
	allByProfile, allGrand, err := d.queryProfileTotals(nil)
	if err != nil {
		return nil, err
	}
	for _, aggregate := range archived {
		for _, cold := range aggregate.TokenProfiles {
			cur := allByProfile[cold.ProfileName]
			cur.calls += int64(cold.Calls)
			cur.tasks += int64(cold.Tasks)
			cur.input += int64(cold.InputTokens)
			cur.output += int64(cold.OutputTokens)
			cur.cacheRead += int64(cold.CacheReadTokens)
			cur.cacheWrite += int64(cold.CacheWriteTokens)
			allByProfile[cold.ProfileName] = cur

			allGrand.calls += int64(cold.Calls)
			allGrand.tasks += int64(cold.Tasks)
			allGrand.input += int64(cold.InputTokens)
			allGrand.output += int64(cold.OutputTokens)
			allGrand.cacheRead += int64(cold.CacheReadTokens)
			allGrand.cacheWrite += int64(cold.CacheWriteTokens)
		}
	}
	allDims, allCost := buildProfileDimensions(allByProfile, priceMap)
	allTimeSummary := allGrand.toSummary(allCost)

	// Query B: Window-scoped profile totals & summary.
	var (
		rangeByProfile map[string]usageAgg
		rangeGrand     usageAgg
		profileDims    []TokenUsageDimension
		rangeCost      *float64
	)
	if normRange == "all" {
		rangeByProfile = allByProfile
		rangeGrand = allGrand
		profileDims = allDims
		rangeCost = allCost
	} else {
		rangeByProfile, rangeGrand, err = d.queryProfileTotals(since)
		if err != nil {
			return nil, err
		}
		if granularity == "day" && since != nil {
			cutoff := since.Format("2006-01-02")
			for _, aggregate := range archived {
				for _, cold := range aggregate.TokenDaily {
					if cold.Date < cutoff {
						continue
					}
					cur := rangeByProfile[cold.ProfileName]
					cur.input += int64(cold.InputTokens)
					cur.output += int64(cold.OutputTokens)
					cur.cacheRead += int64(cold.CacheReadTokens)
					rangeByProfile[cold.ProfileName] = cur

					rangeGrand.input += int64(cold.InputTokens)
					rangeGrand.output += int64(cold.OutputTokens)
					rangeGrand.cacheRead += int64(cold.CacheReadTokens)
				}
			}
		}
		profileDims, rangeCost = buildProfileDimensions(rangeByProfile, priceMap)
	}

	var summary TokenUsageSummary
	if !filterProfile {
		summary = rangeGrand.toSummary(rangeCost)
	} else if matched, ok := rangeByProfile[profileMatch]; ok {
		cost := calcTokenCostEur(priceMap, profileMatch, matched.input, matched.output, matched.cacheRead, matched.cacheWrite)
		summary = matched.toSummary(cost)
	}

	// Query C: Time series (hourly for 24h, daily otherwise).
	whereSQL, whereArgs := buildUsageWhere(since, filterProfile, profileMatch)
	seriesMap := map[string]rawSeriesBucket{}
	var bucketExpr string
	if granularity == "hour" {
		bucketExpr = `to_char(date_trunc('hour', ts AT TIME ZONE 'UTC'), 'YYYY-MM-DD"T"HH24:00:00"Z"')`
	} else {
		bucketExpr = `to_char(ts AT TIME ZONE 'UTC', 'YYYY-MM-DD')`
	}
	seriesSQL := fmt.Sprintf(`
SELECT %s AS bucket,
       COALESCE(SUM(input_tokens), 0)::bigint,
       COALESCE(SUM(output_tokens), 0)::bigint,
       COALESCE(SUM(cache_read), 0)::bigint,
       COALESCE(SUM(cache_write), 0)::bigint,
       COUNT(*)::bigint,
       COUNT(*) FILTER (WHERE status = 'error')::bigint
FROM llm_usage%s
GROUP BY 1
ORDER BY 1`, bucketExpr, whereSQL)

	rows, err := d.Query(seriesSQL, whereArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b rawSeriesBucket
		if err := rows.Scan(&b.ts, &b.input, &b.output, &b.cacheRead, &b.cacheWrite, &b.calls, &b.errorCalls); err != nil {
			return nil, err
		}
		seriesMap[b.ts] = b
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var series []TokenUsageBucket
	if granularity == "hour" {
		series = fillHourlyTokenBuckets(seriesMap, now, 24)
	} else {
		cutoff := ""
		if since != nil {
			cutoff = since.Format("2006-01-02")
		}
		for _, aggregate := range archived {
			for _, cold := range aggregate.TokenDaily {
				if cutoff != "" && cold.Date < cutoff {
					continue
				}
				if filterProfile && cold.ProfileName != profileMatch {
					continue
				}
				cur := seriesMap[cold.Date]
				cur.ts = cold.Date
				cur.input += int64(cold.InputTokens)
				cur.output += int64(cold.OutputTokens)
				cur.cacheRead += int64(cold.CacheReadTokens)
				seriesMap[cold.Date] = cur
			}
		}
		series = fillDailyTokenBuckets(seriesMap, now, gapFillDays)
	}

	// Query D & E: Model and worker breakdowns scoped to (since, profile).
	var singleCost *struct {
		priceMap    map[string]tokenUsagePrices
		profileName string
	}
	if filterProfile {
		singleCost = &struct {
			priceMap    map[string]tokenUsagePrices
			profileName string
		}{priceMap: priceMap, profileName: profileMatch}
	}

	byModel, err := d.queryTokenDimension("model", "(unknown)", whereSQL, whereArgs, singleCost)
	if err != nil {
		return nil, err
	}
	byWorker, err := d.queryTokenDimension("worker", "other", whereSQL, whereArgs, singleCost)
	if err != nil {
		return nil, err
	}

	return &TokenUsageOverview{
		Range:       normRange,
		Granularity: granularity,
		Profile:     trimmedProfile,
		AllTime:     allTimeSummary,
		Summary:     summary,
		Series:      series,
		Profiles:    profileDims,
		ByModel:     byModel,
		ByWorker:    byWorker,
	}, nil
}
