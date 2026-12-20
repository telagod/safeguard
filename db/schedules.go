package db

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

type ScheduledJob struct {
	automaticClaim  bool
	EligibleAfter   *time.Time `json:"eligible_after,omitempty"`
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
	ID        int64   `json:"id,omitempty"`
	VulnClass string  `json:"vulnclass"`
	Name      string  `json:"name"`
	Severity  string  `json:"severity"`
	AssetIDs  []int64 `json:"asset_ids,omitempty"`
	Status    string  `json:"status,omitempty"`
}

type FindingDiff struct {
	PrevTaskID       *int64            `json:"prev_task_id,omitempty"`
	CurTaskID        int64             `json:"cur_task_id"`
	New              []DiffFindingItem `json:"new"`
	Resolved         []DiffFindingItem `json:"resolved"`
	NoLongerObserved []DiffFindingItem `json:"no_longer_observed"`
	Persisting       []DiffFindingItem `json:"persisting"`
}

type ScheduledJobRun struct {
	ScheduledFor       *time.Time   `json:"scheduled_for,omitempty"`
	ClaimedAt          *time.Time   `json:"claimed_at,omitempty"`
	SkippedIntervals   int64        `json:"skipped_intervals"`
	ID                 int64        `json:"id"`
	JobID              int64        `json:"job_id"`
	TaskID             *int64       `json:"task_id,omitempty"`
	Status             string       `json:"status"`
	NewFindings        int          `json:"new_findings"`
	ResolvedFindings   int          `json:"resolved_findings"`
	NoLongerObserved   int          `json:"no_longer_observed"`
	ComparisonStatus   string       `json:"comparison_status"`
	PersistingFindings int          `json:"persisting_findings"`
	DriftEvents        int          `json:"drift_events"`
	FindingDiff        *FindingDiff `json:"finding_diff,omitempty"`
	ErrorText          string       `json:"error_text,omitempty"`
	StartedAt          time.Time    `json:"started_at"`
	FinishedAt         *time.Time   `json:"finished_at,omitempty"`
}

const MaxScheduleIntervalMinutes = 365 * 24 * 60

var (
	ErrInvalidScheduleInterval = errors.New("schedule requires interval_minutes between 1 and 525600 or a supported fixed interval shorthand, calendar cron and time zones are unsupported")
	ErrScheduleConflict        = errors.New("schedule changed or has a pending run")
)

// ResolveIntervalMinutes returns zero for invalid or ambiguous input. CronExpr
// is a legacy spelling of a fixed interval, never a calendar instruction.
func ResolveIntervalMinutes(cronExpr string, intervalMinutes int) int {
	if intervalMinutes < 0 || intervalMinutes > MaxScheduleIntervalMinutes {
		return 0
	}
	expr := strings.Fields(cronExpr)
	if len(expr) == 0 {
		return intervalMinutes
	}
	if len(expr) != 5 || expr[2] != "*" || expr[3] != "*" || expr[4] != "*" {
		return 0
	}
	step := func(s string, base int) int {
		v, ok := strings.CutPrefix(s, "*/")
		n, err := strconv.Atoi(v)
		if !ok || err != nil || n < 1 || n >= base || base%n != 0 || strconv.Itoa(n) != v {
			return 0
		}
		return n
	}
	var m int
	switch {
	case expr[0] == "0" && expr[1] == "*":
		m = 60
	case expr[1] == "*":
		m = step(expr[0], 60)
	case expr[0] == "0":
		m = 60 * step(expr[1], 24)
	}
	if intervalMinutes > 0 && intervalMinutes != m {
		return 0
	}
	return m
}

const schedJobCols = `id, name, enabled, cron_expr, interval_minutes, collection_id, company_id, agent_key, goal_template, verify_funnel, last_run_at, next_run_at, last_status, created_at, updated_at, eligible_after`

func scanScheduledJob(sc interface{ Scan(...any) error }) (*ScheduledJob, error) {
	var j ScheduledJob
	var colID, compID sql.NullInt64
	var lastAt, nextAt sql.NullTime
	if err := sc.Scan(
		&j.ID, &j.Name, &j.Enabled, &j.CronExpr, &j.IntervalMinutes, &colID, &compID,
		&j.AgentKey, &j.GoalTemplate, &j.VerifyFunnel, &lastAt, &nextAt, &j.LastStatus,
		&j.CreatedAt, &j.UpdatedAt, &j.EligibleAfter,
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
	if interval == 0 {
		return nil, ErrInvalidScheduleInterval
	}
	agentKey := strings.TrimSpace(j.AgentKey)
	if agentKey == "" {
		agentKey = "auto"
	}

	row := d.QueryRow(`
INSERT INTO scheduled_jobs(name, enabled, cron_expr, interval_minutes, collection_id, company_id, agent_key, goal_template, verify_funnel, next_run_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,COALESCE($10::timestamptz,now()+make_interval(mins=>$4))) RETURNING `+schedJobCols,
		strings.TrimSpace(j.Name), j.Enabled, strings.TrimSpace(j.CronExpr), interval,
		j.CollectionID, j.CompanyID, agentKey, j.GoalTemplate, j.VerifyFunnel, j.NextRunAt,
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
	if j == nil || j.ID <= 0 || strings.TrimSpace(j.Name) == "" || strings.TrimSpace(j.GoalTemplate) == "" {
		return nil, errors.New("invalid schedule id, name or goal template")
	}
	interval := ResolveIntervalMinutes(j.CronExpr, j.IntervalMinutes)
	if interval == 0 {
		return nil, ErrInvalidScheduleInterval
	}
	agentKey := strings.TrimSpace(j.AgentKey)
	if agentKey == "" {
		agentKey = "auto"
	}
	row := d.QueryRow(`
UPDATE scheduled_jobs SET
    name=$2, enabled=$3, cron_expr=$4, interval_minutes=$5,
    collection_id=$6, company_id=$7, agent_key=$8, goal_template=$9, verify_funnel=$10,
    next_run_at=CASE WHEN interval_minutes<>$5 OR (NOT enabled AND $3) OR next_run_at IS NULL THEN now()+make_interval(mins=>$5) ELSE next_run_at END,
    eligible_after=CASE WHEN interval_minutes<>$5 OR (NOT enabled AND $3) THEN NULL ELSE eligible_after END,
    last_status=CASE WHEN last_status IN ('invalid_interval','claimed','unsupported_policy') OR (last_status='scope_lost' AND ($6::bigint IS NOT NULL OR $7::bigint IS NOT NULL)) THEN 'idle' ELSE last_status END
WHERE id=$1 AND updated_at=$11 AND NOT(last_status='scope_lost' AND $3 AND $6::bigint IS NULL AND $7::bigint IS NULL) RETURNING `+schedJobCols,
		j.ID, strings.TrimSpace(j.Name), j.Enabled, strings.TrimSpace(j.CronExpr), interval,
		j.CollectionID, j.CompanyID, agentKey, j.GoalTemplate, j.VerifyFunnel, j.UpdatedAt,
	)
	res, err := scanScheduledJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleConflict
	}
	return res, err
}

func (d *DB) DeleteScheduledJob(id int64) error {
	job, err := d.GetScheduledJob(id)
	if err != nil || job == nil {
		return err
	}
	return d.DeleteReviewedScheduledJob(job)
}

// DeleteReviewedScheduledJob serializes with launch and settlement. The FK
// cascade must never discard an unsettled receipt, even if the job is disabled.
func (d *DB) DeleteReviewedScheduledJob(job *ScheduledJob) error {
	if job == nil || job.ID <= 0 || job.UpdatedAt.IsZero() {
		return ErrScheduleConflict
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRow(`SELECT id FROM scheduled_jobs WHERE id=$1 AND updated_at=$2 FOR UPDATE`, job.ID, job.UpdatedAt).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrScheduleConflict
	}
	if err != nil {
		return err
	}
	err = tx.QueryRow(`DELETE FROM scheduled_jobs WHERE id=$1 AND NOT EXISTS (
 SELECT 1 FROM scheduled_job_runs WHERE job_id=$1 AND comparison_status IN ('reserved','pending')) RETURNING id`, id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrScheduleConflict
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ClaimDueScheduledJobs atomically claims enabled jobs whose next_run_at <= now() and advances next_run_at.
func (d *DB) ClaimDueScheduledJobs(limit int) ([]*ScheduledJob, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
WITH due AS (
    SELECT id,COALESCE(next_run_at,now()) AS anchor,
           floor(extract(epoch FROM now()-COALESCE(next_run_at,now()))/(interval_minutes*60))::bigint AS skipped
    FROM scheduled_jobs
    WHERE enabled AND (next_run_at IS NULL OR next_run_at<=now())
      AND (eligible_after IS NULL OR eligible_after<=now())
      AND interval_minutes BETWEEN 1 AND 525600 AND last_status NOT IN ('claimed','invalid_interval','scope_lost','unsupported_policy')
      AND btrim(agent_key) IN ('','auto') AND verify_funnel
      AND NOT EXISTS (SELECT 1 FROM scheduled_job_runs r WHERE r.job_id=scheduled_jobs.id AND r.comparison_status IN ('reserved','pending'))
    ORDER BY next_run_at ASC NULLS FIRST, id
    FOR UPDATE SKIP LOCKED LIMIT $1
), changed AS (
    UPDATE scheduled_jobs s SET
        next_run_at=due.anchor+make_interval(secs=>(due.skipped+1)*s.interval_minutes*60),
        eligible_after=now()+make_interval(mins=>s.interval_minutes),
        last_status='claimed'
    FROM due WHERE s.id=due.id RETURNING s.*
), reserved AS (
    INSERT INTO scheduled_job_runs(job_id,status,comparison_status,scheduled_for,claimed_at,skipped_intervals)
    SELECT c.id,'claimed','reserved',c.next_run_at-make_interval(mins=>c.interval_minutes),now(),due.skipped
    FROM changed c JOIN due ON c.id=due.id
    RETURNING job_id
)
SELECT `+schedJobCols+` FROM changed WHERE id IN (SELECT job_id FROM reserved) ORDER BY next_run_at,id`, limit)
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
		j.automaticClaim = true
		out = append(out, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

const interruptScheduledClaims = `UPDATE scheduled_jobs SET last_status='interrupted'
 WHERE last_status='claimed' AND ($1 OR eligible_after<=now() OR eligible_after IS NULL)`

// ExpireScheduledClaims closes expired local work without replaying the slot.
// Only cold-start recovery may interrupt claims that have not yet expired.
func (d *DB) ExpireScheduledClaims(ctx context.Context) error {
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, interruptScheduledClaims, false); err != nil {
		return err
	}
	return tx.Commit()
}
