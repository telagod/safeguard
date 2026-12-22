package db

import "time"

// ToolUsage is one catalog tool invocation. It stores attribution dimensions only:
// tool arguments and results are deliberately excluded from the ledger. IsError
// records whether the call returned an error result (or failed/panicked), so
// tool-design audits can report error rates without storing content.
type ToolUsage struct {
	ToolKey       string `json:"tool_key"`
	AgentKey      string `json:"agent_key"`
	TaskID        int64  `json:"task_id"`
	ExplorationID int64  `json:"exploration_id"`
	IntentID      int64  `json:"intent_id"`
	SessionID     string `json:"session_id"`
	IsError       bool   `json:"is_error"`
	ErrorKind     string `json:"error_kind,omitempty"`
}

// InsertToolUsage appends one ledger row. Runtime callers treat metering as
// best-effort so a statistics failure never interrupts the tool itself.
func (d *DB) InsertToolUsage(u *ToolUsage) error {
	_, err := d.Exec(`
INSERT INTO tool_usage(tool_key, agent_key, task_id, exploration_id, intent_id, session_id, is_error, error_kind)
VALUES ($1, NULLIF($2,''), $3, $4, $5, NULLIF($6,''), $7, $8)`,
		u.ToolKey, u.AgentKey, nullIfZero(u.TaskID), nullIfZero(u.ExplorationID),
		nullIfZero(u.IntentID), u.SessionID, u.IsError, u.ErrorKind)
	return err
}

// ToolUsageCounts returns invocation totals keyed by catalog tool key. Entries
// without calls are absent; API callers merge the result into the tools catalog.
func (d *DB) ToolUsageCounts() (map[string]int, error) {
	rows, err := d.Query(`
SELECT tool_key, COUNT(*)
FROM tool_usage
GROUP BY tool_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var calls int
		if err := rows.Scan(&key, &calls); err != nil {
			return nil, err
		}
		out[key] = calls
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	archived, err := d.archivedTaskAggregates()
	if err != nil {
		return nil, err
	}
	for _, aggregate := range archived {
		for key, calls := range aggregate.Tools {
			out[key] += calls
		}
	}
	return out, nil
}

// ToolUsageStat is one (tool, agent) aggregate over a time window.
type ToolUsageStat struct {
	ToolKey  string `json:"tool_key"`
	AgentKey string `json:"agent_key"`
	Calls    int    `json:"calls"`
	Errors   int    `json:"errors"`
}

// ToolUsageStats aggregates the live tool_usage ledger since the given time
// (zero time = all rows) by tool and agent. Archived task rows are not included
// (they were moved out of the live ledger); API callers report the live window.
func (d *DB) ToolUsageStats(since time.Time) ([]ToolUsageStat, error) {
	q := `SELECT tool_key, COALESCE(agent_key,''), COUNT(*), COUNT(*) FILTER (WHERE is_error)
FROM tool_usage`
	var args []any
	if !since.IsZero() {
		q += ` WHERE ts >= $1`
		args = append(args, since)
	}
	q += ` GROUP BY tool_key, agent_key ORDER BY COUNT(*) DESC, tool_key, agent_key`
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ToolUsageStat{}
	for rows.Next() {
		var s ToolUsageStat
		if err := rows.Scan(&s.ToolKey, &s.AgentKey, &s.Calls, &s.Errors); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ToolUsageErrorKindStat is one (tool, agent, error_kind) aggregate.
type ToolUsageErrorKindStat struct {
	ToolKey   string `json:"tool_key"`
	AgentKey  string `json:"agent_key"`
	ErrorKind string `json:"error_kind"`
	Calls     int    `json:"calls"`
}

// ToolUsageErrorKinds aggregates classified tool errors since the given time.
func (d *DB) ToolUsageErrorKinds(since time.Time) ([]ToolUsageErrorKindStat, error) {
	q := `SELECT tool_key, COALESCE(agent_key,''), error_kind, COUNT(*)
FROM tool_usage WHERE is_error AND error_kind <> ''`
	var args []any
	if !since.IsZero() {
		q += ` AND ts >= $1`
		args = append(args, since)
	}
	q += ` GROUP BY tool_key, agent_key, error_kind ORDER BY COUNT(*) DESC, tool_key, error_kind`
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ToolUsageErrorKindStat{}
	for rows.Next() {
		var s ToolUsageErrorKindStat
		if err := rows.Scan(&s.ToolKey, &s.AgentKey, &s.ErrorKind, &s.Calls); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ToolUsageTaskStat is one (tool, agent) aggregate for a single task.
type ToolUsageTaskStat struct {
	ToolKey    string         `json:"tool_key"`
	AgentKey   string         `json:"agent_key"`
	Calls      int            `json:"calls"`
	Errors     int            `json:"errors"`
	ErrorKinds map[string]int `json:"error_kinds,omitempty"`
}

// ToolUsageTaskStats aggregates the ledger for one task: per tool/agent calls,
// errors, and classified error kinds. Used by the task-level tool evaluation
// endpoint.
func (d *DB) ToolUsageTaskStats(taskID int64) ([]ToolUsageTaskStat, error) {
	rows, err := d.Query(`
SELECT tool_key, COALESCE(agent_key,''), COALESCE(error_kind,''), COUNT(*), COUNT(*) FILTER (WHERE is_error)
FROM tool_usage
WHERE task_id=$1
GROUP BY 1,2,3
ORDER BY 1,2,3`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type key struct{ tool, agent string }
	byKey := map[key]*ToolUsageTaskStat{}
	var order []key
	for rows.Next() {
		var tool, agent, kind string
		var calls, errs int
		if err := rows.Scan(&tool, &agent, &kind, &calls, &errs); err != nil {
			return nil, err
		}
		k := key{tool, agent}
		st := byKey[k]
		if st == nil {
			st = &ToolUsageTaskStat{ToolKey: tool, AgentKey: agent}
			byKey[k] = st
			order = append(order, k)
		}
		st.Calls += calls
		st.Errors += errs
		if kind != "" && errs > 0 {
			if st.ErrorKinds == nil {
				st.ErrorKinds = map[string]int{}
			}
			st.ErrorKinds[kind] += errs
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ToolUsageTaskStat, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}
