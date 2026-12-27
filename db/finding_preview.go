package db

import (
	"context"
	"time"
)

// FindingPreview is the limited projection used by the workbench.
type FindingPreview struct {
	ID              int64
	TaskID          *int64
	Name            string
	VulnClass       string
	Severity        string
	Summary         string
	CreatedAt       time.Time
	TaskDescription string
}

// RecentFindingPreviews uses FindingFilter's ownership rule in a single
// snapshot. Live assets determine ownership. Only a finding without live
// assets can inherit its task's scope. Resolve membership in SQL so that a
// refresh never needs to collect every asset ID belonging to the company.
func (d *DB) RecentFindingPreviews(ctx context.Context, companyID int64) ([]FindingPreview, error) {
	const projection = `
SELECT f.id, f.task_id, left(COALESCE(f.name,''),160), left(f.vulnclass,100),
       left(f.severity,24), left(f.summary,300), f.created_at, left(COALESCE(t.description,''),120)
FROM findings f LEFT JOIN tasks t ON f.task_id = t.id`
	const noise = `COALESCE(f.status,'pending') NOT IN ('false_positive','ignored','duplicate','fixed','resolved','sealed')
  AND COALESCE(f.verification_status,'') <> 'false_positive'
  AND COALESCE(f.funnel_verdict,'') <> 'rejected'
  AND COALESCE(f.qualification,'unverified') <> 'sealed'`
	var where string
	var args []any
	if companyID != 0 {
		args = append(args, companyID)
		where = `
WHERE f.deleted_at IS NULL AND ` + noise + ` AND EXISTS (SELECT 1 FROM companies c WHERE c.id = $1)
  AND (EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(f.asset_ids) ref(id)
      JOIN assets a ON a.id = ref.id::bigint WHERE a.company_id = $1
  ) OR (NOT EXISTS (
      SELECT 1 FROM jsonb_array_elements_text(f.asset_ids) ref(id)
      JOIN assets a ON a.id = ref.id::bigint
  ) AND EXISTS (
      SELECT 1 FROM task_scope ts
      WHERE ts.task_id = f.task_id AND ts.kind = 'company' AND ts.company_id = $1
  )))`
	} else {
		where = ` WHERE f.deleted_at IS NULL AND ` + noise
	}
	order := FindingFilter{Sort: "time"}.orderBy()
	rows, err := d.QueryContext(ctx, projection+where+" ORDER BY "+order+" LIMIT 8", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]FindingPreview, 0, 8)
	for rows.Next() {
		var f FindingPreview
		if err := rows.Scan(&f.ID, &f.TaskID, &f.Name, &f.VulnClass, &f.Severity, &f.Summary, &f.CreatedAt, &f.TaskDescription); err != nil {
			return nil, err
		}
		items = append(items, f)
	}
	return items, rows.Err()
}
