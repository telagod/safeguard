package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

type ScheduledJob struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	Enabled         bool       `json:"enabled"`
	CronExpr        string     `json:"cron_expr,omitempty"`
	IntervalMinutes int        `json:"interval_minutes"`
	CollectionID    *int64     `json:"collection_id,omitempty"`
	CompanyID       *int64     `json:"company_id,omitempty"`
	AgentKey        string     `json:"agent_key"`
	GoalTemplate    string     `json:"goal_template"`
	VerifyFunnel    bool       `json:"verify_funnel"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	NextRunAt       *time.Time `json:"next_run_at,omitempty"`
	LastStatus      string     `json:"last_status"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type DiffFindingItem struct {
	ID        int64  `json:"id,omitempty"`
	VulnClass string `json:"vulnclass"`
	Name      string `json:"name"`
	Severity  string `json:"severity"`
}

type FindingDiff struct {
	PrevTaskID *int64            `json:"prev_task_id,omitempty"`
	CurTaskID  int64             `json:"cur_task_id"`
	New        []DiffFindingItem `json:"new"`
	Resolved   []DiffFindingItem `json:"resolved"`
	Persisting []DiffFindingItem `json:"persisting"`
}

type ScheduledJobRun struct {
	ID                 int64        `json:"id"`
	JobID              int64        `json:"job_id"`
	TaskID             *int64       `json:"task_id,omitempty"`
	Status             string       `json:"status"`
	NewFindings        int          `json:"new_findings"`
	ResolvedFindings   int          `json:"resolved_findings"`
	PersistingFindings int          `json:"persisting_findings"`
	DriftEvents        int          `json:"drift_events"`
	FindingDiff        *FindingDiff `json:"finding_diff,omitempty"`
	ErrorText          string       `json:"error_text,omitempty"`
	StartedAt          time.Time    `json:"started_at"`
	FinishedAt         *time.Time   `json:"finished_at,omitempty"`
}

// ResolveIntervalMinutes converts simple cron shorthands or explicit interval_minutes into >= 1 minute.
func ResolveIntervalMinutes(cronExpr string, intervalMinutes int) int {
	if intervalMinutes > 0 {
		return intervalMinutes
	}
	expr := strings.Fields(strings.TrimSpace(cronExpr))
	if len(expr) == 5 {
		if strings.HasPrefix(expr[0], "*/") {
			if m, err := strconv.Atoi(strings.TrimPrefix(expr[0], "*/")); err == nil && m > 0 {
				return m
			}
		}
		if expr[0] == "0" && expr[1] == "*" {
			return 60
		}
		if expr[0] == "0" && strings.HasPrefix(expr[1], "*/") {
			if h, err := strconv.Atoi(strings.TrimPrefix(expr[1], "*/")); err == nil && h > 0 {
				return h * 60
			}
		}
	}
	return 1440
}

const schedJobCols = `id, name, enabled, cron_expr, interval_minutes, collection_id, company_id, agent_key, goal_template, verify_funnel, last_run_at, next_run_at, last_status, created_at, updated_at`

func scanScheduledJob(sc interface{ Scan(...any) error }) (*ScheduledJob, error) {
	var j ScheduledJob
	var colID, compID sql.NullInt64
	var lastAt, nextAt sql.NullTime
	if err := sc.Scan(
		&j.ID, &j.Name, &j.Enabled, &j.CronExpr, &j.IntervalMinutes, &colID, &compID,
		&j.AgentKey, &j.GoalTemplate, &j.VerifyFunnel, &lastAt, &nextAt, &j.LastStatus,
		&j.CreatedAt, &j.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if colID.Valid {
		v := colID.Int64
		j.CollectionID = &v
	}
	if compID.Valid {
		v := compID.Int64
		j.CompanyID = &v
	}
	if lastAt.Valid {
		t := lastAt.Time
		j.LastRunAt = &t
	}
	if nextAt.Valid {
		t := nextAt.Time
		j.NextRunAt = &t
	}
	return &j, nil
}

func (d *DB) CreateScheduledJob(j *ScheduledJob) (*ScheduledJob, error) {
	if j == nil || strings.TrimSpace(j.Name) == "" || strings.TrimSpace(j.GoalTemplate) == "" {
		return nil, errors.New("name and goal_template are required")
	}
	interval := ResolveIntervalMinutes(j.CronExpr, j.IntervalMinutes)
	agentKey := strings.TrimSpace(j.AgentKey)
	if agentKey == "" {
		agentKey = "auto"
	}
	nextRun := time.Now().UTC().Add(time.Duration(interval) * time.Minute)
	if j.NextRunAt != nil {
		nextRun = *j.NextRunAt
	}
	row := d.QueryRow(`
INSERT INTO scheduled_jobs(name, enabled, cron_expr, interval_minutes, collection_id, company_id, agent_key, goal_template, verify_funnel, next_run_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING `+schedJobCols,
		strings.TrimSpace(j.Name), j.Enabled, strings.TrimSpace(j.CronExpr), interval,
		j.CollectionID, j.CompanyID, agentKey, j.GoalTemplate, j.VerifyFunnel, nextRun,
	)
	return scanScheduledJob(row)
}

func (d *DB) ListScheduledJobs() ([]*ScheduledJob, error) {
	rows, err := d.Query(`SELECT ` + schedJobCols + ` FROM scheduled_jobs ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScheduledJob{}
	for rows.Next() {
		j, err := scanScheduledJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (d *DB) GetScheduledJob(id int64) (*ScheduledJob, error) {
	j, err := scanScheduledJob(d.QueryRow(`SELECT `+schedJobCols+` FROM scheduled_jobs WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

func (d *DB) UpdateScheduledJob(j *ScheduledJob) (*ScheduledJob, error) {
	if j == nil || j.ID <= 0 {
		return nil, errors.New("invalid schedule id")
	}
	interval := ResolveIntervalMinutes(j.CronExpr, j.IntervalMinutes)
	agentKey := strings.TrimSpace(j.AgentKey)
	if agentKey == "" {
		agentKey = "auto"
	}
	row := d.QueryRow(`
UPDATE scheduled_jobs SET
    name=$2, enabled=$3, cron_expr=$4, interval_minutes=$5,
    collection_id=$6, company_id=$7, agent_key=$8, goal_template=$9, verify_funnel=$10
WHERE id=$1 RETURNING `+schedJobCols,
		j.ID, strings.TrimSpace(j.Name), j.Enabled, strings.TrimSpace(j.CronExpr), interval,
		j.CollectionID, j.CompanyID, agentKey, j.GoalTemplate, j.VerifyFunnel,
	)
	res, err := scanScheduledJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return res, err
}

func (d *DB) DeleteScheduledJob(id int64) error {
	_, err := d.Exec(`DELETE FROM scheduled_jobs WHERE id=$1`, id)
	return err
}

// ClaimDueScheduledJobs atomically claims enabled jobs whose next_run_at <= now() and advances next_run_at.
func (d *DB) ClaimDueScheduledJobs(limit int) ([]*ScheduledJob, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
WITH due AS (
    SELECT id FROM scheduled_jobs
    WHERE enabled = true AND COALESCE(next_run_at, now()) <= now()
    ORDER BY COALESCE(next_run_at, now()) ASC
    FOR UPDATE SKIP LOCKED
    LIMIT $1
)
UPDATE scheduled_jobs s
SET last_run_at = now(),
    next_run_at = now() + make_interval(mins => GREATEST(s.interval_minutes, 1)),
    last_status = 'running'
FROM due
WHERE s.id = due.id
RETURNING s.id, s.name, s.enabled, s.cron_expr, s.interval_minutes, s.collection_id, s.company_id,
          s.agent_key, s.goal_template, s.verify_funnel, s.last_run_at, s.next_run_at, s.last_status,
          s.created_at, s.updated_at`, limit)
	if err != nil {
		return nil, err
	}
	var out []*ScheduledJob
	for rows.Next() {
		j, err := scanScheduledJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (d *DB) ComputeFindingDiff(prevTaskID *int64, curTaskID int64) (FindingDiff, error) {
	diff := FindingDiff{
		PrevTaskID: prevTaskID,
		CurTaskID:  curTaskID,
		New:        []DiffFindingItem{},
		Resolved:   []DiffFindingItem{},
		Persisting: []DiffFindingItem{},
	}
	load := func(tid int64) (map[string]DiffFindingItem, error) {
		m := map[string]DiffFindingItem{}
		rows, err := d.Query(`SELECT id, vulnclass, COALESCE(NULLIF(name,''), summary), severity FROM findings WHERE task_id=$1`, tid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var it DiffFindingItem
			if err := rows.Scan(&it.ID, &it.VulnClass, &it.Name, &it.Severity); err != nil {
				return nil, err
			}
			key := strings.ToLower(strings.TrimSpace(it.VulnClass)) + "|" + strings.ToLower(strings.TrimSpace(it.Name))
			m[key] = it
		}
		return m, rows.Err()
	}

	cur, err := load(curTaskID)
	if err != nil {
		return diff, err
	}
	var prev map[string]DiffFindingItem
	if prevTaskID != nil && *prevTaskID > 0 {
		prev, err = load(*prevTaskID)
		if err != nil {
			return diff, err
		}
	} else {
		prev = map[string]DiffFindingItem{}
	}
	for k, item := range cur {
		if _, ok := prev[k]; ok {
			diff.Persisting = append(diff.Persisting, item)
		} else {
			diff.New = append(diff.New, item)
		}
	}
	for k, item := range prev {
		if _, ok := cur[k]; !ok {
			diff.Resolved = append(diff.Resolved, item)
		}
	}
	return diff, nil
}

func (d *DB) PreviousScheduledTaskID(jobID int64) (*int64, error) {
	var tid sql.NullInt64
	err := d.QueryRow(`SELECT task_id FROM scheduled_job_runs WHERE job_id=$1 AND task_id IS NOT NULL ORDER BY id DESC LIMIT 1`, jobID).Scan(&tid)
	if errors.Is(err, sql.ErrNoRows) || !tid.Valid {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := tid.Int64
	return &v, nil
}

func (d *DB) RecordScheduledJobRun(r *ScheduledJobRun) (*ScheduledJobRun, error) {
	diffJSON := "{}"
	if r.FindingDiff != nil {
		if b, err := json.Marshal(r.FindingDiff); err == nil {
			diffJSON = string(b)
		}
	}
	var fin *time.Time
	if r.Status != "running" {
		now := time.Now().UTC()
		fin = &now
	}
	var out ScheduledJobRun
	var tid sql.NullInt64
	var rawDiff []byte
	var finAt sql.NullTime
	err := d.QueryRow(`
INSERT INTO scheduled_job_runs(job_id, task_id, status, new_findings, resolved_findings, persisting_findings, drift_events, finding_diff, error_text, finished_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10)
RETURNING id, job_id, task_id, status, new_findings, resolved_findings, persisting_findings, drift_events, finding_diff, error_text, started_at, finished_at`,
		r.JobID, r.TaskID, r.Status, r.NewFindings, r.ResolvedFindings, r.PersistingFindings, r.DriftEvents, diffJSON, r.ErrorText, fin,
	).Scan(
		&out.ID, &out.JobID, &tid, &out.Status, &out.NewFindings, &out.ResolvedFindings,
		&out.PersistingFindings, &out.DriftEvents, &rawDiff, &out.ErrorText, &out.StartedAt, &finAt,
	)
	if err != nil {
		return nil, err
	}
	if tid.Valid {
		v := tid.Int64
		out.TaskID = &v
	}
	if finAt.Valid {
		t := finAt.Time
		out.FinishedAt = &t
	}
	if len(rawDiff) > 0 {
		var fd FindingDiff
		if json.Unmarshal(rawDiff, &fd) == nil {
			out.FindingDiff = &fd
		}
	}
	_, _ = d.Exec(`UPDATE scheduled_jobs SET last_status=$2, last_run_at=now() WHERE id=$1`, r.JobID, r.Status)
	return &out, nil
}

func (d *DB) ListScheduledJobRuns(jobID int64, limit int) ([]*ScheduledJobRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Query(`
SELECT id, job_id, task_id, status, new_findings, resolved_findings, persisting_findings, drift_events, finding_diff, error_text, started_at, finished_at
FROM scheduled_job_runs WHERE job_id=$1 ORDER BY id DESC LIMIT $2`, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScheduledJobRun{}
	for rows.Next() {
		var r ScheduledJobRun
		var tid sql.NullInt64
		var rawDiff []byte
		var finAt sql.NullTime
		if err := rows.Scan(&r.ID, &r.JobID, &tid, &r.Status, &r.NewFindings, &r.ResolvedFindings, &r.PersistingFindings, &r.DriftEvents, &rawDiff, &r.ErrorText, &r.StartedAt, &finAt); err != nil {
			return nil, err
		}
		if tid.Valid {
			v := tid.Int64
			r.TaskID = &v
		}
		if finAt.Valid {
			t := finAt.Time
			r.FinishedAt = &t
		}
		if len(rawDiff) > 0 {
			var fd FindingDiff
			if json.Unmarshal(rawDiff, &fd) == nil {
				r.FindingDiff = &fd
			}
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}
