package db

import "context"

// TaskPreviewMetrics is the subset of live task metrics needed by the
// dashboard. Planning state and reason are used only to derive a review flag.
type TaskPreviewMetrics struct {
	LastActivity          int64
	Goals                 GoalCounts
	RunningIntents        int
	InitializationPending bool
	Planning              PlanningProgress
}

// TaskPreviewMetricsByID reads only tasks already selected by the manager.
// Keep the indexed latest-activity lookup and the narrow node counts separate:
// summing token usage would scan every result of every task on each refresh.
func (d *DB) TaskPreviewMetricsByID(ctx context.Context, ids []int64) (map[int64]TaskPreviewMetrics, error) {
	out := make(map[int64]TaskPreviewMetrics, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := d.QueryContext(ctx, `
SELECT t.id,
       COALESCE((SELECT EXTRACT(EPOCH FROM a.created_at)::bigint
                 FROM activity a WHERE a.exploration_id=t.exploration_id
                 ORDER BY a.created_at DESC LIMIT 1), 0),
       goals.total, goals.met,
       (SELECT COUNT(*) FROM exploration_nodes
        WHERE exploration_id=t.exploration_id AND kind='intent' AND state='running'),
       COALESCE(t.initialization_pending, false),
       COALESCE(p.state, ''), COALESCE(p.reason, '')
FROM tasks t
CROSS JOIN LATERAL (
    SELECT COUNT(*) AS total, COUNT(*) FILTER (WHERE state='met') AS met
    FROM exploration_nodes WHERE exploration_id=t.exploration_id AND kind='goal'
) goals
LEFT JOIN planner_progress p ON p.exploration_id=t.exploration_id
WHERE t.id=ANY($1::bigint[]) AND t.deleted_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var m TaskPreviewMetrics
		if err := rows.Scan(&id, &m.LastActivity, &m.Goals.Total, &m.Goals.Met, &m.RunningIntents,
			&m.InitializationPending, &m.Planning.State, &m.Planning.Reason); err != nil {
			return nil, err
		}
		out[id] = m
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
