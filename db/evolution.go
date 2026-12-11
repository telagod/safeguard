package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type CapabilityGap struct {
	ID                      int64     `json:"id"`
	TaskID                  *int64    `json:"task_id,omitempty"`
	AgentKey                string    `json:"agent_key"`
	Category                string    `json:"category"` // tool | verifier | skill | target_access
	Title                   string    `json:"title"`
	Detail                  string    `json:"detail"`
	SuggestedToolOrVerifier string    `json:"suggested_tool_or_verifier"`
	Occurrences             int       `json:"occurrences"`
	Status                  string    `json:"status"` // open | planned | resolved | ignored
	LastSeenAt              time.Time `json:"last_seen_at"`
	CreatedAt               time.Time `json:"created_at"`
}

type FunnelRejectionSummary struct {
	VerifierKey string `json:"verifier_key"`
	Verdict     string `json:"verdict"`
	Reason      string `json:"reason"`
	Count       int    `json:"count"`
}

type EvolutionRadar struct {
	CapabilityGaps   []*CapabilityGap         `json:"capability_gaps"`
	SkillGaps        []SkillGap               `json:"skill_gaps"`
	FunnelRejections []FunnelRejectionSummary `json:"funnel_rejections"`
}

func (d *DB) ReportCapabilityGap(g *CapabilityGap) (*CapabilityGap, error) {
	if g == nil || strings.TrimSpace(g.Title) == "" {
		return nil, errors.New("title is required")
	}
	cat := strings.ToLower(strings.TrimSpace(g.Category))
	if cat == "" {
		cat = "tool"
	}
	var out CapabilityGap
	var tid sql.NullInt64
	err := d.QueryRow(`
INSERT INTO capability_gaps(task_id, agent_key, category, title, detail, suggested_tool_or_verifier)
VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (LOWER(title), category) DO UPDATE SET
    occurrences = capability_gaps.occurrences + 1,
    last_seen_at = now(),
    task_id = COALESCE(EXCLUDED.task_id, capability_gaps.task_id),
    agent_key = CASE WHEN EXCLUDED.agent_key <> '' THEN EXCLUDED.agent_key ELSE capability_gaps.agent_key END,
    detail = CASE WHEN EXCLUDED.detail <> '' THEN EXCLUDED.detail ELSE capability_gaps.detail END,
    suggested_tool_or_verifier = CASE WHEN EXCLUDED.suggested_tool_or_verifier <> '' THEN EXCLUDED.suggested_tool_or_verifier ELSE capability_gaps.suggested_tool_or_verifier END
RETURNING id, task_id, agent_key, category, title, detail, suggested_tool_or_verifier, occurrences, status, last_seen_at, created_at`,
		g.TaskID, strings.TrimSpace(g.AgentKey), cat, strings.TrimSpace(g.Title),
		strings.TrimSpace(g.Detail), strings.TrimSpace(g.SuggestedToolOrVerifier),
	).Scan(&out.ID, &tid, &out.AgentKey, &out.Category, &out.Title, &out.Detail, &out.SuggestedToolOrVerifier, &out.Occurrences, &out.Status, &out.LastSeenAt, &out.CreatedAt)
	if err != nil {
		return nil, err
	}
	if tid.Valid {
		v := tid.Int64
		out.TaskID = &v
	}
	return &out, nil
}

func (d *DB) ListCapabilityGaps(status string, limit int) ([]*CapabilityGap, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT id, task_id, agent_key, category, title, detail, suggested_tool_or_verifier, occurrences, status, last_seen_at, created_at FROM capability_gaps`
	var args []any
	if st := strings.ToLower(strings.TrimSpace(status)); st != "" {
		args = append(args, st)
		q += ` WHERE status=$1`
	}
	args = append(args, limit)
	q += fmt.Sprintf(` ORDER BY occurrences DESC, last_seen_at DESC LIMIT $%d`, len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CapabilityGap{}
	for rows.Next() {
		var g CapabilityGap
		var tid sql.NullInt64
		if err := rows.Scan(&g.ID, &tid, &g.AgentKey, &g.Category, &g.Title, &g.Detail, &g.SuggestedToolOrVerifier, &g.Occurrences, &g.Status, &g.LastSeenAt, &g.CreatedAt); err != nil {
			return nil, err
		}
		if tid.Valid {
			v := tid.Int64
			g.TaskID = &v
		}
		out = append(out, &g)
	}
	return out, rows.Err()
}

func (d *DB) UpdateCapabilityGapStatus(id int64, status string) (*CapabilityGap, error) {
	st := strings.ToLower(strings.TrimSpace(status))
	switch st {
	case "open", "planned", "resolved", "ignored":
	default:
		return nil, fmt.Errorf("invalid status %q", status)
	}
	var g CapabilityGap
	var tid sql.NullInt64
	err := d.QueryRow(`
UPDATE capability_gaps SET status=$2 WHERE id=$1
RETURNING id, task_id, agent_key, category, title, detail, suggested_tool_or_verifier, occurrences, status, last_seen_at, created_at`, id, st).
		Scan(&g.ID, &tid, &g.AgentKey, &g.Category, &g.Title, &g.Detail, &g.SuggestedToolOrVerifier, &g.Occurrences, &g.Status, &g.LastSeenAt, &g.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if tid.Valid {
		v := tid.Int64
		g.TaskID = &v
	}
	return &g, nil
}

func (d *DB) BuildEvolutionRadar(ctx context.Context, limit int) (*EvolutionRadar, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	gaps, err := d.ListCapabilityGaps("", limit)
	if err != nil {
		return nil, err
	}
	skillGaps, err := d.SkillGaps(ctx, limit)
	if err != nil {
		skillGaps = []SkillGap{}
	}
	rows, err := d.QueryContext(ctx, `
SELECT verifier_key, verdict, COALESCE(reason,''), COUNT(*) AS cnt
FROM verification_runs
WHERE verdict IN ('rejected','inconclusive','error')
GROUP BY 1, 2, 3
ORDER BY cnt DESC
LIMIT $1`, limit)
	var rejections []FunnelRejectionSummary
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var r FunnelRejectionSummary
			if rows.Scan(&r.VerifierKey, &r.Verdict, &r.Reason, &r.Count) == nil {
				rejections = append(rejections, r)
			}
		}
	}
	if rejections == nil {
		rejections = []FunnelRejectionSummary{}
	}
	return &EvolutionRadar{
		CapabilityGaps:   gaps,
		SkillGaps:        skillGaps,
		FunnelRejections: rejections,
	}, nil
}

// ---- Multi-agent delegation spans ----

type DelegationSpan struct {
	ID            int64      `json:"id"`
	SpanID        string     `json:"span_id"`
	ParentSpanID  string     `json:"parent_span_id,omitempty"`
	TaskID        *int64     `json:"task_id,omitempty"`
	CallerAgent   string     `json:"caller_agent"`
	CalleeAgent   string     `json:"callee_agent"`
	Objective     string     `json:"objective"`
	Status        string     `json:"status"` // running | completed | failed
	ResultSummary string     `json:"result_summary"`
	DurationMS    int        `json:"duration_ms"`
	CreatedAt     time.Time  `json:"created_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}

func (d *DB) StartDelegationSpan(s *DelegationSpan) error {
	_, err := d.Exec(`
INSERT INTO agent_delegation_spans(span_id, parent_span_id, task_id, caller_agent, callee_agent, objective, status)
VALUES ($1,$2,$3,$4,$5,$6,'running')`,
		s.SpanID, s.ParentSpanID, s.TaskID, s.CallerAgent, s.CalleeAgent, s.Objective,
	)
	return err
}

func (d *DB) FinishDelegationSpan(spanID, status, resultSummary string, durationMS int) error {
	_, err := d.Exec(`
UPDATE agent_delegation_spans
SET status=$2, result_summary=$3, duration_ms=$4, finished_at=now()
WHERE span_id=$1`,
		spanID, status, resultSummary, durationMS,
	)
	return err
}

func (d *DB) ListTaskDelegations(taskID int64, limit int) ([]*DelegationSpan, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Query(`
SELECT id, span_id, parent_span_id, task_id, caller_agent, callee_agent, objective, status, result_summary, duration_ms, created_at, finished_at
FROM agent_delegation_spans WHERE task_id=$1 ORDER BY id DESC LIMIT $2`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*DelegationSpan{}
	for rows.Next() {
		var sp DelegationSpan
		var tid sql.NullInt64
		var fin sql.NullTime
		if err := rows.Scan(&sp.ID, &sp.SpanID, &sp.ParentSpanID, &tid, &sp.CallerAgent, &sp.CalleeAgent, &sp.Objective, &sp.Status, &sp.ResultSummary, &sp.DurationMS, &sp.CreatedAt, &fin); err != nil {
			return nil, err
		}
		if tid.Valid {
			v := tid.Int64
			sp.TaskID = &v
		}
		if fin.Valid {
			t := fin.Time
			sp.FinishedAt = &t
		}
		out = append(out, &sp)
	}
	return out, rows.Err()
}
