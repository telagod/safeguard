package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

var ErrBriefingScope = errors.New("invalid or inconsistent briefing scope")

type BriefingScopeStats struct {
	Total     int `json:"total"`
	Excluded  int `json:"excluded"`
	Truncated int `json:"truncated"`
}

// Preserve the existing size limit for automatic full-scope briefings.
// Explicit selections are validated in full and never silently shortened.
const briefingFindingLimit = 300

func (d *DB) scopedBriefingFindings(in *BriefingInputs, taskID, companyID int64, ids []int64) ([]*DBFinding, error) {
	if taskID < 0 || companyID < 0 || (taskID != 0 && companyID != 0) || (ids != nil && len(ids) == 0) {
		return nil, ErrBriefingScope
	}
	if len(ids) > 0 {
		ids = slices.Clone(ids)
		slices.Sort(ids)
		if ids[0] <= 0 {
			return nil, ErrBriefingScope
		}
		ids = slices.Compact(ids)
		raw, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		in.ScopeKey = fmt.Sprintf("selection:%d:%d:%x", taskID, companyID, sha256.Sum256(raw))
		if len(ids) == 1 {
			in.SelectedFindingID = &ids[0]
		}
	}
	tx, err := d.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if taskID > 0 {
		if err := tx.QueryRow(`SELECT COALESCE(NULLIF(btrim(name),''),description,''),COALESCE(goal,'')
 FROM tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&in.TaskTitle, &in.TaskGoal); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrBriefingScope
			}
			return nil, err
		}
	} else if companyID > 0 {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM companies WHERE id=$1)`, companyID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrBriefingScope
		}
	}
	// Apply the requested IDs and scope in the same query. A company report
	// cannot include material from a mixed-company finding. Only fall back to
	// the task's company scope when no linked asset still exists.
	// Keep the latest active observation per task, kind and stable result key.
	// Rank inside the selection, before the size limit. Unkeyed or orphaned
	// findings have no shared source identity and remain separate.
	rows, err := tx.Query(`WITH scoped AS (
 SELECT f.id, f.task_id, f.result_kind, NULLIF(btrim(f.result_key),'') AS result_key,
        f.severity, f.created_at,
        (lower(trim(f.status)) IN ('false_positive','ignored','fixed','resolved','duplicate','sealed')
         OR f.report_state='duplicate' OR f.verification_status='false_positive'
         OR lower(f.funnel_verdict)='rejected' OR lower(COALESCE(f.qualification,''))='sealed') AS excluded
 FROM findings f LEFT JOIN tasks t ON t.id=f.task_id
 WHERE ($1::bigint=0 OR f.task_id=$1) AND t.deleted_at IS NULL AND f.deleted_at IS NULL
 AND ($2::bigint=0 OR (
     (t.company_id IS NULL OR t.company_id=$2)
     AND NOT EXISTS(SELECT 1 FROM jsonb_array_elements_text(f.asset_ids) a(id)
      JOIN assets x ON x.id=a.id::bigint WHERE x.company_id IS DISTINCT FROM $2)
     AND (EXISTS(SELECT 1 FROM jsonb_array_elements_text(f.asset_ids) a(id)
      JOIN assets x ON x.id=a.id::bigint WHERE x.company_id=$2)
      OR EXISTS(SELECT 1 FROM task_scope s WHERE s.task_id=f.task_id AND s.kind='company' AND s.company_id=$2))
 ))
 AND ($3::bigint[] IS NULL OR f.id=ANY($3))
)
SELECT f.id, f.excluded OR row_number() OVER (
 PARTITION BY f.task_id, f.result_kind, f.result_key,
              CASE WHEN f.task_id IS NULL OR f.result_key IS NULL THEN f.id END
 ORDER BY f.excluded, f.created_at DESC, f.id DESC
) > 1 FROM scoped f ORDER BY `+(FindingFilter{Sort: "severity"}).orderBy(), taskID, companyID, ids)
	if err != nil {
		return nil, err
	}
	stats := &BriefingScopeStats{}
	var selected []int64
	for rows.Next() {
		var id int64
		var excluded bool
		if err := rows.Scan(&id, &excluded); err != nil {
			rows.Close()
			return nil, err
		}
		stats.Total++
		switch {
		case excluded:
			stats.Excluded++
		case len(ids) == 0 && len(selected) >= briefingFindingLimit:
			stats.Truncated++
		default:
			selected = append(selected, id)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if len(ids) > 0 && stats.Total != len(ids) {
		return nil, ErrBriefingScope
	}
	in.ScopeStats = stats
	if len(selected) == 0 {
		return nil, tx.Commit()
	}
	rows, err = tx.Query(`SELECT `+findingSelectCols+` FROM findings f LEFT JOIN tasks t ON t.id=f.task_id
 WHERE f.id=ANY($1::bigint[]) ORDER BY f.id`, selected)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	findings, err := scanFindings(rows)
	if err != nil {
		return nil, err
	}
	if len(findings) != len(selected) {
		return nil, ErrBriefingScope
	}
	return findings, tx.Commit()
}
