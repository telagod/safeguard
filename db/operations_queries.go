package db

import (
	"fmt"
	"strings"
)

// ResolveIDs resolves a simple asset filter to ids for batch operations.
// Supported fields: company_id, task_id, type, query (domain/ip/url/app_name).
func (s *AssetStore) ResolveIDs(filter map[string]any, capN int) ([]int64, error) {
	if capN <= 0 || capN > 20000 {
		capN = 10000
	}
	conds := []string{"1=1"}
	var args []any
	if v, ok := filterInt64(filter["company_id"]); ok && v > 0 {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf("company_id = $%d", len(args)))
	}
	if v, ok := filterInt64(filter["task_id"]); ok && v > 0 {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf("$%d = ANY(task_ids)", len(args)))
	}
	if v, ok := filter["type"].(string); ok && strings.TrimSpace(v) != "" {
		args = append(args, strings.TrimSpace(v))
		conds = append(conds, fmt.Sprintf("type = $%d", len(args)))
	}
	if v, ok := filter["query"].(string); ok && strings.TrimSpace(v) != "" {
		args = append(args, "%"+escapeLike(strings.TrimSpace(v))+"%")
		ph := fmt.Sprintf("$%d", len(args))
		conds = append(conds, fmt.Sprintf(`(COALESCE(domain,'') ILIKE %s ESCAPE '\' OR COALESCE(ip,'') ILIKE %s ESCAPE '\' OR COALESCE(url,'') ILIKE %s ESCAPE '\' OR COALESCE(app_name,'') ILIKE %s ESCAPE '\')`, ph, ph, ph, ph))
	}
	args = append(args, capN)
	rows, err := s.db.Query(`SELECT id FROM assets WHERE `+strings.Join(conds, " AND ")+` ORDER BY id DESC LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func filterInt64(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case int64:
		return t, true
	case int:
		return int64(t), true
	case string:
		var n int64
		if _, err := fmt.Sscan(strings.TrimSpace(t), &n); err == nil {
			return n, true
		}
	}
	return 0, false
}

// AssetTriageState is the small triage projection used by batch previews/undo.
type AssetTriageState struct {
	Category string `json:"triage_category"`
	Score    int    `json:"triage_score"`
	Reason   string `json:"triage_reason"`
	Status   string `json:"triage_status"`
}

func (d *DB) GetAssetTriage(id int64) (*AssetTriageState, error) {
	var s AssetTriageState
	err := d.QueryRow(`SELECT COALESCE(triage_category,''), COALESCE(triage_score,0), COALESCE(triage_reason,''), COALESCE(triage_status,'unprocessed')
FROM assets WHERE id=$1`, id).Scan(&s.Category, &s.Score, &s.Reason, &s.Status)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// FindingActiveRetest reports whether a finding has a pending/running retest.
func (d *DB) FindingActiveRetest(id int64) (bool, error) {
	var ok bool
	err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM finding_retests WHERE finding_id=$1 AND status IN ('pending','running'))`, id).Scan(&ok)
	return ok, err
}

// FindingDeleted reports whether a finding is currently in Trash.
func (d *DB) FindingDeleted(id int64) (bool, error) {
	var deleted bool
	err := d.QueryRow(`SELECT deleted_at IS NOT NULL FROM findings WHERE id=$1`, id).Scan(&deleted)
	return deleted, err
}
