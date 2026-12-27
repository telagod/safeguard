package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// AggregateObservationResult reports what a same-source merge changed on the
// canonical finding row.
type AggregateObservationResult struct {
	FindingID       int64           `json:"finding_id"`
	NodeID          int64           `json:"finding_node_id"`
	OccurrenceCount int             `json:"occurrence_count"`
	Sources         []FindingSource `json:"sources"`
	EvidenceChanged bool            `json:"evidence_changed"`
	Reopened        bool            `json:"reopened"`
}

// AggregateFindingObservation merges a repeated observation into the canonical
// finding that already owns the same result_key (same secret, same target
// fingerprint, same access/data resource). It never creates a second row.
func (d *DB) AggregateFindingObservation(ctx context.Context, findingID int64, in RecordFindingInput) (*AggregateObservationResult, error) {
	if d == nil || d.DB == nil {
		return nil, errors.New("database unavailable")
	}
	var out *AggregateObservationResult
	err := d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		var e error
		out, e = AggregateFindingObservationTx(ctx, tx, findingID, in)
		return e
	})
	if err == nil {
		d.InvalidateLootFunnelCache()
	}
	return out, err
}

// AggregateFindingObservation merges into the canonical finding through the
// exploration store used by agent tools.
func (s *ExplorationStore) AggregateFindingObservation(ctx context.Context, findingID int64, in RecordFindingInput) (*AggregateObservationResult, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("exploration store is unavailable")
	}
	in.ExplorationID = s.expID
	return s.db.AggregateFindingObservation(ctx, findingID, in)
}

// AggregateFindingObservationTx is the transactional core. The caller must hold
// the evidence transaction lock (WithEvidenceTx).
func AggregateFindingObservationTx(ctx context.Context, tx *sql.Tx, findingID int64, in RecordFindingInput) (*AggregateObservationResult, error) {
	if findingID <= 0 {
		return nil, ErrFindingNotFound
	}
	var (
		nodeID       sql.NullInt64
		taskID       sql.NullInt64
		curSeverity  string
		curSummary   string
		curEvidence  string
		curStatus    string
		curAssetsRaw string
		curMetaRaw   string
		curSources   string
		curOcc       int
		resultKey    string
	)
	// Lock the owning task before the finding row, matching RecordFindingTx's
	// lock order so concurrent inserts and merges cannot deadlock.
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(task_id,0) FROM findings WHERE id=$1 AND deleted_at IS NULL`, findingID).Scan(&taskID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFindingNotFound
		}
		return nil, err
	}
	if err := LockTaskEvidenceTx(tx, taskID.Int64); err != nil {
		return nil, err
	}
	err := tx.QueryRowContext(ctx, `SELECT node_id, task_id, COALESCE(severity,''), COALESCE(summary,''),
       COALESCE(evidence,''), COALESCE(status,'pending'), COALESCE(asset_ids,'[]'::jsonb)::text,
       COALESCE(result_meta,'{}'::jsonb)::text, COALESCE(sources,'[]'::jsonb)::text,
       COALESCE(occurrence_count,1), COALESCE(result_key,'')
FROM findings WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, findingID).Scan(
		&nodeID, &taskID, &curSeverity, &curSummary, &curEvidence, &curStatus, &curAssetsRaw,
		&curMetaRaw, &curSources, &curOcc, &resultKey,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrFindingNotFound
	}
	if err != nil {
		return nil, err
	}

	var assets []int64
	_ = json.Unmarshal([]byte(curAssetsRaw), &assets)
	assetSet := make(map[int64]bool, len(assets)+len(in.AssetIDs))
	for _, a := range assets {
		assetSet[a] = true
	}
	for _, a := range in.AssetIDs {
		if a > 0 && !assetSet[a] {
			assetSet[a] = true
			assets = append(assets, a)
		}
	}
	var sources []FindingSource
	_ = json.Unmarshal([]byte(curSources), &sources)
	if len(sources) == 0 {
		// Seed the canonical finding as the first source when it predates the
		// sources column (or was created before the first duplicate arrived).
		var createdAt time.Time
		var origName, origSummary, origSev, origEvidence, origMeta string
		if err := tx.QueryRowContext(ctx, `SELECT created_at, COALESCE(name,''), COALESCE(summary,''), COALESCE(severity,''), COALESCE(evidence,''), COALESCE(result_meta,'{}'::jsonb)::text
FROM findings WHERE id=$1`, findingID).Scan(&createdAt, &origName, &origSummary, &origSev, &origEvidence, &origMeta); err != nil {
			return nil, err
		}
		var origMetaMap map[string]any
		_ = json.Unmarshal([]byte(origMeta), &origMetaMap)
		origSource := buildFindingSource(RecordFindingInput{
			TaskID: taskID.Int64, Name: origName, Summary: origSummary, Severity: origSev, Evidence: origEvidence, ResultMeta: origMetaMap,
		}, createdAt.UTC().Format(time.RFC3339))
		origSource.FirstSeenAt = createdAt.UTC().Format(time.RFC3339)
		origSource.LastSeenAt = createdAt.UTC().Format(time.RFC3339)
		sources = append(sources, origSource)
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	src := buildFindingSource(in, nowStr)
	merged := false
	for i := range sources {
		if sources[i].Key == src.Key && src.Key != "" {
			sources[i].SeenCount++
			sources[i].LastSeenAt = nowStr
			if sources[i].Title == "" {
				sources[i].Title = src.Title
			}
			if sources[i].Summary == "" {
				sources[i].Summary = src.Summary
			}
			if sources[i].Severity == "" {
				sources[i].Severity = src.Severity
			}
			if sources[i].EvidenceHash == "" {
				sources[i].EvidenceHash = src.EvidenceHash
			}
			merged = true
			break
		}
	}
	if !merged {
		src.SeenCount = 1
		src.FirstSeenAt = nowStr
		src.LastSeenAt = nowStr
		if len(sources) >= 100 {
			copy(sources, sources[len(sources)-99:])
			sources = sources[:99]
		}
		sources = append(sources, src)
	}

	newEvidence := strings.TrimSpace(in.Evidence)
	evidenceChanged := false
	nextEvidence := curEvidence
	if newEvidence != "" && !strings.Contains(curEvidence, newEvidence) {
		block := fmt.Sprintf("[Observation %s · task %d · %s]\n%s", nowStr, in.TaskID, firstNonEmptyLootStr(src.Key, "same-source"), newEvidence)
		if len([]rune(block)) > 2400 {
			block = string([]rune(block)[:2400]) + "…"
		}
		if strings.TrimSpace(curEvidence) == "" {
			nextEvidence = block
		} else {
			nextEvidence = strings.TrimRight(curEvidence, "\n") + "\n\n" + block
		}
		evidenceChanged = true
	}
	nextSummary := curSummary
	if strings.TrimSpace(curSummary) == "" && strings.TrimSpace(in.Summary) != "" {
		nextSummary = strings.TrimSpace(in.Summary)
	}
	nextSeverity := curSeverity
	if sevRank(in.Severity) > sevRank(curSeverity) {
		nextSeverity = strings.ToLower(strings.TrimSpace(in.Severity))
	}
	// Merge missing result_meta keys (keep canonical classification stable).
	meta := map[string]any{}
	if strings.TrimSpace(curMetaRaw) != "" {
		_ = json.Unmarshal([]byte(curMetaRaw), &meta)
	}
	for k, v := range in.ResultMeta {
		if _, exists := meta[k]; !exists && v != nil {
			meta[k] = v
		}
	}
	meta["last_observation"] = map[string]any{
		"at":         nowStr,
		"task_id":    in.TaskID,
		"title":      in.Name,
		"summary":    in.Summary,
		"severity":   strings.ToLower(strings.TrimSpace(in.Severity)),
		"source_key": src.Key,
	}
	metaBytes, _ := json.Marshal(meta)
	assetsBytes, _ := json.Marshal(assets)
	sourcesBytes, _ := json.Marshal(sources)

	// A finding that was fixed/resolved and is observed again is reopened so the
	// new observation is not hidden in a closed row.
	reopened := false
	nextStatus := curStatus
	switch strings.ToLower(strings.TrimSpace(curStatus)) {
	case FindingFixed, FindingResolved:
		nextStatus = FindingPending
		reopened = true
	}

	if _, err := tx.ExecContext(ctx, `UPDATE findings SET
    severity=$2, summary=$3, evidence=$4, asset_ids=$5::jsonb, result_meta=$6::jsonb,
    sources=$7::jsonb, occurrence_count=$8, last_seen_at=$9,
    first_seen_at=COALESCE(first_seen_at, created_at), status=$10
WHERE id=$1`,
		findingID, nextSeverity, nextSummary, nextEvidence, string(assetsBytes), string(metaBytes),
		string(sourcesBytes), curOcc+1, now, nextStatus); err != nil {
		return nil, err
	}
	if reopened {
		if _, _, _, _, err := SetFindingStatusTx(ctx, tx, findingID, nextStatus); err != nil {
			return nil, err
		}
		if err := syncLessonsForFindingTx(ctx, tx, findingID); err != nil {
			return nil, err
		}
	}
	if evidenceChanged {
		if err := bumpEvidenceVersionTx(tx, findingID); err != nil {
			return nil, err
		}
	}
	if nodeID.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE exploration_nodes SET payload = jsonb_set(
    jsonb_set(jsonb_set(payload, '{severity}', to_jsonb($2::text)), '{summary}', to_jsonb($3::text)),
    '{evidence,poc}', to_jsonb($4::text)) WHERE id=$1`, nodeID.Int64, nextSeverity, nextSummary, nextEvidence); err != nil {
			return nil, err
		}
		for _, asset := range in.AssetIDs {
			if asset > 0 {
				if _, err := tx.ExecContext(ctx, `INSERT INTO exploration_anchors(node_id,asset_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, nodeID.Int64, asset); err != nil {
					return nil, err
				}
			}
		}
	}
	return &AggregateObservationResult{
		FindingID:       findingID,
		NodeID:          nodeID.Int64,
		OccurrenceCount: curOcc + 1,
		Sources:         sources,
		EvidenceChanged: evidenceChanged,
		Reopened:        reopened,
	}, nil
}

// FindingSource gained Summary so a merged observation's wording stays readable.
func buildFindingSource(in RecordFindingInput, at string) FindingSource {
	key := ""
	if t, ok := in.ResultMeta["target"].(string); ok && strings.TrimSpace(t) != "" {
		key = normalizeAggregateSource(t)
	}
	if key == "" {
		key = normalizeAggregateSource(firstURLInText(in.Summary + "\n" + in.Evidence))
	}
	if key == "" {
		key = fmt.Sprintf("task:%d", in.TaskID)
	}
	hashIn := strings.TrimSpace(in.Name) + "\n" + strings.TrimSpace(in.Summary) + "\n" + strings.TrimSpace(in.Evidence)
	sum := sha256.Sum256([]byte(hashIn))
	url := normalizeAggregateSource(firstURLInText(in.Summary + "\n" + in.Evidence))
	return FindingSource{
		Key:          key,
		TaskID:       in.TaskID,
		URL:          url,
		Title:        truncateStr(strings.TrimSpace(in.Name), 160),
		Summary:      truncateStr(strings.TrimSpace(in.Summary), 320),
		Severity:     strings.ToLower(strings.TrimSpace(in.Severity)),
		EvidenceHash: hex.EncodeToString(sum[:8]),
		SeenCount:    1,
		LastSeenAt:   at,
	}
}

func normalizeAggregateSource(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if utf8.RuneCountInString(raw) > 512 {
		raw = string([]rune(raw)[:512])
	}
	raw = strings.TrimRight(raw, "/.,;")
	return strings.ToLower(raw)
}

func firstURLInText(text string) string {
	for _, raw := range urlInTextRe.FindAllString(text, 1) {
		return strings.TrimRight(raw, ".,;:!?)")
	}
	return ""
}

func sevRank(sev string) int {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return 4
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func stringMetaAny(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	if v, ok := meta[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func metaFloat(meta map[string]any, key string) (float64, bool) {
	if meta == nil {
		return 0, false
	}
	switch n := meta[key].(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f, true
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}
