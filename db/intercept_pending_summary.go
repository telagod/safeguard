package db

import (
	"context"
	"time"
)

// InterceptPreview contains only the metadata needed to locate a request.
// Reading the workbench must not fetch tool inputs, targets or review data.
type InterceptPreview struct {
	ID             int64     `json:"id"`
	ConversationID *int64    `json:"conversation_id,omitempty"`
	TaskID         *string   `json:"task_id,omitempty"`
	AgentName      string    `json:"agent_name"`
	ToolName       string    `json:"tool_name"`
	Status         string    `json:"status"`
	DecisionSource string    `json:"decision_source"`
	CreatedAt      time.Time `json:"created_at"`
	TimeoutEnabled *bool     `json:"timeout_enabled,omitempty"`
	ExpiresAt      string    `json:"expires_at,omitempty"`
	TimeoutAction  string    `json:"timeout_action,omitempty"`
}

// PendingInterceptOverview reads no tool arguments for the navigation badge.
// The workbench may request the three newest rows as well. The count and
// preview share one database snapshot even when a decision races a refresh.
func (d *DB) PendingInterceptOverview(ctx context.Context, preview bool) (int64, []InterceptPreview, error) {
	const count = `SELECT count(*) FROM intercept_pending WHERE status='pending'`
	var total int64
	if !preview {
		err := d.QueryRowContext(ctx, count).Scan(&total)
		return total, nil, err
	}
	rows, err := d.QueryContext(ctx, `SELECT ip.id, ip.conversation_id, left(ip.task_id, 128),
 left(ip.agent_name, 80), left(ip.tool_name, 80), ip.status, left(ip.decision_source, 16), ip.created_at,
 CASE ip.audit->>'timeout_enabled' WHEN 'true' THEN true WHEN 'false' THEN false END,
 COALESCE(left(ip.audit->>'expires_at', 40), ''),
 CASE ip.audit->>'timeout_action' WHEN 'allow' THEN 'allow' WHEN 'deny' THEN 'deny' ELSE '' END,
 (`+count+`)
 FROM intercept_pending ip WHERE ip.status='pending' ORDER BY ip.created_at DESC, ip.id DESC LIMIT 3`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	pending := make([]InterceptPreview, 0, 3)
	for rows.Next() {
		var p InterceptPreview
		if err := rows.Scan(&p.ID, &p.ConversationID, &p.TaskID, &p.AgentName, &p.ToolName, &p.Status, &p.DecisionSource,
			&p.CreatedAt, &p.TimeoutEnabled, &p.ExpiresAt, &p.TimeoutAction, &total); err != nil {
			return 0, nil, err
		}
		pending = append(pending, p)
	}
	return total, pending, rows.Err()
}

// InterceptPendingSummary is the small snapshot needed by task and session badges.
// It deliberately excludes request bodies, audit context and settled history.
type InterceptPendingSummary struct {
	Total  int64                   `json:"total"`
	Agents []InterceptPendingAgent `json:"agents"`
}

type InterceptPendingAgent struct {
	AgentName string `json:"agent_name"`
	Count     int64  `json:"count"`
}

func (d *DB) TaskInterceptPendingSummary(ctx context.Context, taskID string) (InterceptPendingSummary, error) {
	result := InterceptPendingSummary{Agents: []InterceptPendingAgent{}}
	rows, err := d.QueryContext(ctx, `
SELECT agent_name, COUNT(*)
FROM intercept_pending
WHERE task_id=$1 AND status='pending'
GROUP BY agent_name
ORDER BY agent_name`, taskID)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var agent InterceptPendingAgent
		if err := rows.Scan(&agent.AgentName, &agent.Count); err != nil {
			return result, err
		}
		result.Total += agent.Count
		result.Agents = append(result.Agents, agent)
	}
	return result, rows.Err()
}
