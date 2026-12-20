package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// AgentTrigger is one P3 trigger attached to a custom agent. Six trigger
// conditions can be on at once: interval / on_finding / on_goal_met /
// on_task_timeout / on_tool_call / on_task_create. ToolNames scopes the tool-call
// trigger to a non-empty set of tool keys (empty is rejected at the API layer for
// on_tool_call).
type AgentTrigger struct {
	SubscriptionRevision int64      `json:"subscription_revision"`
	ActiveSince          time.Time  `json:"active_since"`
	ID                   int64      `json:"id"`
	AgentKey             string     `json:"agent_key"`
	Enabled              bool       `json:"enabled"`
	IntervalSec          int        `json:"interval_sec"`
	OnFinding            bool       `json:"on_finding"`
	OnGoalMet            bool       `json:"on_goal_met"`
	OnTaskTimeout        bool       `json:"on_task_timeout"`
	OnToolCall           bool       `json:"on_tool_call"`
	OnTaskCreate         bool       `json:"on_task_create"`
	OnAssetDrift         bool       `json:"on_asset_drift"`
	IntervalMessage      string     `json:"interval_message"` // independent user message per trigger condition
	FindingMessage       string     `json:"finding_message"`
	GoalMessage          string     `json:"goal_message"`
	TaskTimeoutMessage   string     `json:"task_timeout_message"`
	ToolCallMessage      string     `json:"tool_call_message"`
	TaskCreateMessage    string     `json:"task_create_message"`
	AssetDriftMessage    string     `json:"asset_drift_message"`
	ToolNames            []string   `json:"tool_names"` // selected tool key list (stored as JSON text in the DB)
	LastFire             *time.Time `json:"last_fire,omitempty"`
}

const triggerCols = `id, agent_key, enabled, interval_sec, on_finding, on_goal_met, on_task_timeout, on_tool_call, on_task_create, on_asset_drift, interval_message, finding_message, goal_message, task_timeout_message, tool_call_message, task_create_message, asset_drift_message, tool_names, last_fire, subscription_revision, active_since`

// marshalToolNames encodes the tool-key list as JSON text for the tool_names column.
// A nil/empty list stores "" (not "null"/"[]") so the column default stays clean.
func marshalToolNames(names []string) string {
	if len(names) == 0 {
		return ""
	}
	b, err := json.Marshal(names)
	if err != nil {
		return ""
	}
	return string(b)
}

func scanTrigger(sc interface{ Scan(...any) error }) (*AgentTrigger, error) {
	var t AgentTrigger
	var lf sql.NullTime
	var toolNames string
	if err := sc.Scan(&t.ID, &t.AgentKey, &t.Enabled, &t.IntervalSec, &t.OnFinding, &t.OnGoalMet, &t.OnTaskTimeout, &t.OnToolCall, &t.OnTaskCreate, &t.OnAssetDrift,
		&t.IntervalMessage, &t.FindingMessage, &t.GoalMessage, &t.TaskTimeoutMessage, &t.ToolCallMessage, &t.TaskCreateMessage, &t.AssetDriftMessage, &toolNames, &lf, &t.SubscriptionRevision, &t.ActiveSince); err != nil {
		return nil, err
	}
	t.ToolNames = []string{}
	if toolNames != "" {
		if err := json.Unmarshal([]byte(toolNames), &t.ToolNames); err != nil {
			return nil, err
		}
	}
	if lf.Valid {
		t.LastFire = &lf.Time
	}
	return &t, nil
}

// CreateTrigger inserts a trigger for agentKey and returns it.
func (d *DB) CreateTrigger(t *AgentTrigger) (*AgentTrigger, error) {
	row := d.QueryRow(`
INSERT INTO agent_triggers(agent_key, enabled, interval_sec, on_finding, on_goal_met, on_task_timeout, on_tool_call, on_task_create, on_asset_drift, interval_message, finding_message, goal_message, task_timeout_message, tool_call_message, task_create_message, asset_drift_message, tool_names)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING `+triggerCols,
		t.AgentKey, t.Enabled, t.IntervalSec, t.OnFinding, t.OnGoalMet, t.OnTaskTimeout, t.OnToolCall, t.OnTaskCreate, t.OnAssetDrift,
		t.IntervalMessage, t.FindingMessage, t.GoalMessage, t.TaskTimeoutMessage, t.ToolCallMessage, t.TaskCreateMessage, t.AssetDriftMessage, marshalToolNames(t.ToolNames))
	return scanTrigger(row)
}

var ErrTriggerChanged = errors.New("trigger changed or no longer exists")

// UpdateTrigger requires the revision actually reviewed by the editor.
func (d *DB) UpdateTrigger(t *AgentTrigger) error {
	if t == nil || t.SubscriptionRevision < 1 {
		return ErrTriggerChanged
	}
	var updated int64
	err := d.QueryRow(`UPDATE agent_triggers SET subscription_revision=subscription_revision+1,active_since=clock_timestamp(),enabled=$2, interval_sec=$3, on_finding=$4, on_goal_met=$5, on_task_timeout=$6, on_tool_call=$7, on_task_create=$8, on_asset_drift=$9, interval_message=$10, finding_message=$11, goal_message=$12, task_timeout_message=$13, tool_call_message=$14, task_create_message=$15, asset_drift_message=$16, tool_names=$17 WHERE id=$1 AND subscription_revision=$18 RETURNING id`,
		t.ID, t.Enabled, t.IntervalSec, t.OnFinding, t.OnGoalMet, t.OnTaskTimeout, t.OnToolCall, t.OnTaskCreate, t.OnAssetDrift,
		t.IntervalMessage, t.FindingMessage, t.GoalMessage, t.TaskTimeoutMessage, t.ToolCallMessage, t.TaskCreateMessage, t.AssetDriftMessage, marshalToolNames(t.ToolNames), t.SubscriptionRevision).Scan(&updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTriggerChanged
	}
	return err
}

func (d *DB) DeleteReviewedTrigger(id, version int64) error {
	var deleted int64
	err := d.QueryRow(`DELETE FROM agent_triggers WHERE id=$1 AND subscription_revision=$2 RETURNING id`, id, version).Scan(&deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTriggerChanged
	}
	return err
}

// DeleteTrigger removes a trigger.
func (d *DB) DeleteTrigger(id int64) error {
	_, err := d.Exec(`DELETE FROM agent_triggers WHERE id=$1`, id)
	return err
}

// ListTriggersFor returns an agent's triggers.
func (d *DB) ListTriggersFor(agentKey string) ([]*AgentTrigger, error) {
	return d.queryTriggers(`SELECT `+triggerCols+` FROM agent_triggers WHERE agent_key=$1 ORDER BY id`, agentKey)
}

// ListEnabledTriggers returns all enabled triggers (for the scheduler).
func (d *DB) ListEnabledTriggers() ([]*AgentTrigger, error) {
	return d.queryTriggers(`SELECT ` + triggerCols + ` FROM agent_triggers WHERE enabled ORDER BY id`)
}

func (d *DB) queryTriggers(q string, args ...any) ([]*AgentTrigger, error) {
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AgentTrigger{}
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TouchTriggerFire records an interval trigger's fire time (now).
func (d *DB) TouchTriggerFire(id int64) error {
	_, err := d.Exec(`UPDATE agent_triggers SET last_fire=now() WHERE id=$1`, id)
	return err
}

// DeleteTriggersForAgent removes all triggers of an agent (custom agent delete).
func (d *DB) DeleteTriggersForAgent(agentKey string) error {
	_, err := d.Exec(`DELETE FROM agent_triggers WHERE agent_key=$1`, agentKey)
	return err
}

// ---------- scheduler_state (kv watermarks) ----------

func (d *DB) GetSchedState(key string) (string, error) {
	var v string
	err := d.QueryRow(`SELECT value FROM scheduler_state WHERE key=$1`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func (d *DB) SetSchedState(key, value string) error {
	_, err := d.Exec(`INSERT INTO scheduler_state(key,value) VALUES ($1,$2)
ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, key, value)
	return err
}

// ---------- event queries (cross-exploration, for the scheduler) ----------

// TaskEvent is a finding/goal event carrying the owning task's info, used to
// compose the trigger message context.
type TaskEvent struct {
	OccurredAt time.Time `json:"-"`
	NodeID     int64     `json:"node_id"`
	TaskID     int64     `json:"task_id"`
	TaskDesc   string    `json:"task_description"`
	TaskGoal   string    `json:"task_goal"`
	Summary    string    `json:"summary"`     // finding summary / goal text
	VulnClass  string    `json:"vulnclass"`   // finding only
	Severity   string    `json:"severity"`    // finding only
	Tool       string    `json:"tool"`        // tool-call only: tool name
	ToolInput  string    `json:"tool_input"`  // tool-call only: input args (JSON text)
	ToolOutput string    `json:"tool_output"` // tool-call only: returned content
	ToolIsErr  bool      `json:"tool_is_err"` // tool-call only: whether the tool returned an error
}

// NewFindingsSince returns findings with node id > lastID across all live tasks,
// ordered by id (monotonic watermark → no double-fire).
func (d *DB) NewFindingsSince(lastID int64) ([]TaskEvent, error) {
	rows, err := d.Query(`
SELECT n.id, t.id, t.description, t.goal, n.payload,n.created_at
FROM exploration_nodes n JOIN tasks t ON t.exploration_id = n.exploration_id
WHERE n.kind='finding' AND n.id > $1 AND t.deleted_at IS NULL
ORDER BY n.id`, lastID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		var payload []byte
		if err := rows.Scan(&e.NodeID, &e.TaskID, &e.TaskDesc, &e.TaskGoal, &payload, &e.OccurredAt); err != nil {
			return nil, err
		}
		var p struct{ Summary, Vulnclass, Severity string }
		_ = json.Unmarshal(payload, &p)
		e.Summary, e.VulnClass, e.Severity = p.Summary, p.Vulnclass, p.Severity
		out = append(out, e)
	}
	return out, rows.Err()
}

// TimedOutTasks returns all live tasks in status='timeout', ordered by id. Tasks
// time out in deadline order, not id order, so the scheduler filters out the
// ones it already fired for via its persisted fired-set, not an id watermark.
func (d *DB) TimedOutTasks() ([]TaskEvent, error) {
	return d.TimeoutMembership(nil)
}

// TimeoutMembership returns the complete live ID set so a revival can be
// observed. Only a newly visible member needs its description and goal.
func (d *DB) TimeoutMembership(seen []int64) ([]TaskEvent, error) {
	rows, err := d.Query(`
 SELECT t.id,CASE WHEN f.id IS NULL THEN t.description ELSE '' END,
 CASE WHEN f.id IS NULL THEN t.goal ELSE '' END, COALESCE(t.completed_at,t.updated_at)
 FROM tasks t LEFT JOIN (SELECT DISTINCT unnest($1::bigint[]) AS id) f ON f.id=t.id
 WHERE t.status='timeout' AND t.deleted_at IS NULL ORDER BY t.id`, seen)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		if err := rows.Scan(&e.NodeID, &e.TaskDesc, &e.TaskGoal, &e.OccurredAt); err != nil {
			return nil, err
		}
		e.TaskID = e.NodeID // task id doubles as NodeID for the fired-set
		e.Summary = e.TaskGoal
		out = append(out, e)
	}
	return out, rows.Err()
}

// NewTasksSince returns tasks created with id > lastID (excluding deleted),
// ordered by id (monotonic watermark → no double-fire across restarts). Triggered
// agent runs are conversations, not tasks, so this never fires on its own output.
func (d *DB) NewTasksSince(lastID int64) ([]TaskEvent, error) {
	rows, err := d.Query(`
SELECT id, description, goal,created_at FROM tasks
WHERE deleted_at IS NULL AND id > $1
ORDER BY id`, lastID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		if err := rows.Scan(&e.NodeID, &e.TaskDesc, &e.TaskGoal, &e.OccurredAt); err != nil {
			return nil, err
		}
		e.TaskID = e.NodeID // task id doubles as NodeID for the watermark
		e.Summary = e.TaskGoal
		out = append(out, e)
	}
	return out, rows.Err()
}

// NewToolCallsSince returns completed tool calls (a tool_result row) with activity
// id > lastID across all live tasks, ordered by id (monotonic watermark → no
// double-fire). It is driven by tool_result rows (the tool finished, so both input
// and output are available) and joins back to the paired tool_use row for the input.
// Only task-execution activity is scanned — triggered agent runs are conversations
// (conversation_activities), so a tool-call trigger never fires on its own output.
func (d *DB) NewToolCallsSince(lastID int64) ([]TaskEvent, error) {
	rows, err := d.Query(`
SELECT r.id, t.id, t.description, t.goal, r.tool, COALESCE(u.detail,''), COALESCE(r.detail,''), r.is_error,r.created_at
FROM activity r
JOIN tasks t ON t.exploration_id = r.exploration_id
LEFT JOIN activity u ON u.exploration_id = r.exploration_id AND u.tool_use_id = r.tool_use_id AND u.kind='tool_use'
WHERE r.kind='tool_result' AND r.id > $1 AND r.tool <> '' AND t.deleted_at IS NULL
ORDER BY r.id`, lastID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		if err := rows.Scan(&e.NodeID, &e.TaskID, &e.TaskDesc, &e.TaskGoal, &e.Tool, &e.ToolInput, &e.ToolOutput, &e.ToolIsErr, &e.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MetGoals returns all met goals across live tasks (the scheduler filters out the
// ones it already fired for via the persisted fired-set).
func (d *DB) MetGoals() ([]TaskEvent, error) {
	return d.UnseenMetGoals(nil)
}

// UnseenMetGoals filters with the same IDs used for the optimistic cursor
// update. Do not pull every historical goal and task body into each poll.
func (d *DB) UnseenMetGoals(seen []int64) ([]TaskEvent, error) {
	rows, err := d.Query(`
SELECT n.id, t.id, t.description, t.goal, n.payload,n.updated_at
FROM exploration_nodes n JOIN tasks t ON t.exploration_id = n.exploration_id
WHERE n.kind='goal' AND n.state='met' AND t.deleted_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM unnest($1::bigint[]) seen(id) WHERE seen.id=n.id)
ORDER BY n.id`, seen)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskEvent{}
	for rows.Next() {
		var e TaskEvent
		var payload []byte
		if err := rows.Scan(&e.NodeID, &e.TaskID, &e.TaskDesc, &e.TaskGoal, &payload, &e.OccurredAt); err != nil {
			return nil, err
		}
		var p struct{ Text, Summary string }
		_ = json.Unmarshal(payload, &p)
		if p.Text != "" {
			e.Summary = p.Text
		} else {
			e.Summary = p.Summary
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
