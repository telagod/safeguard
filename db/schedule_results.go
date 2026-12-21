package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ScheduledLaunch pairs the caller's read of the job with a receipt. It is
// internal to task creation and is never populated from the HTTP request.
type ScheduledLaunch struct {
	Job *ScheduledJob
	Run *ScheduledJobRun
}

const runColumns = `id,job_id,task_id,status,new_findings,resolved_findings,persisting_findings,
 drift_events,finding_diff,error_text,started_at,finished_at,comparison_status,no_longer_observed,scheduled_for,claimed_at,skipped_intervals`

func scanScheduledRun(row interface{ Scan(...any) error }) (*ScheduledJobRun, error) {
	var r ScheduledJobRun
	var payload []byte
	if err := row.Scan(&r.ID, &r.JobID, &r.TaskID, &r.Status, &r.NewFindings, &r.ResolvedFindings,
		&r.PersistingFindings, &r.DriftEvents, &payload, &r.ErrorText, &r.StartedAt, &r.FinishedAt,
		&r.ComparisonStatus, &r.NoLongerObserved, &r.ScheduledFor, &r.ClaimedAt, &r.SkippedIntervals); err != nil {
		return nil, err
	}
	switch r.ComparisonStatus {
	case "compared", "baseline":
		var diff FindingDiff
		if err := json.Unmarshal(payload, &diff); err != nil {
			return nil, err
		}
		r.FindingDiff = &diff
	case "incomparable":
		r.Status = "incomparable"
		fallthrough
	default:
		// Legacy launch-time aggregates included unrelated drift and spurious
		// resolutions. Keep the raw snapshot for audit only.
		r.NewFindings, r.ResolvedFindings, r.PersistingFindings, r.NoLongerObserved, r.DriftEvents = 0, 0, 0, 0, 0
	}
	return &r, nil
}

// Equality is evaluated on canonical JSONB rather than row IDs or human
// labels. Include frozen grants, operator changes and the compared definition.
func scheduleScope(tx *sql.Tx, taskID, jobID int64) ([]byte, error) {
	var raw []byte
	err := tx.QueryRow(`SELECT jsonb_build_object(
 'job',(SELECT jsonb_build_array(company_id,collection_id,agent_key,goal_template,verify_funnel) FROM scheduled_jobs WHERE id=$2),
 'task',jsonb_build_array(t.goal,t.company_id,t.target_gate,t.task_mode,t.engagement_mode,t.coverage_profile,t.coverage_enabled,t.coverage_risk_classes),
 'scope',(SELECT jsonb_agg(jsonb_build_array(kind,company_id,collection_id,domain,net,value,approved_by_operator)
 ORDER BY kind,company_id,collection_id,domain,net,value,approved_by_operator)
 FROM task_scope WHERE task_id=t.id AND (approved_by_operator OR source='manual')),
 'frozen',(SELECT jsonb_agg(jsonb_build_array(kind,value,company_id,collection_id) ORDER BY kind,value)
 FROM task_scope_egress WHERE task_id=t.id),
 'rules',(SELECT jsonb_agg(jsonb_build_array(action,kind,pattern) ORDER BY action,kind,pattern)
 FROM task_intercept_rules WHERE task_id=t.id AND enabled),
 'global',(SELECT jsonb_agg(jsonb_build_array(kind,pattern) ORDER BY kind,pattern)
 FROM asset_intercept_rules WHERE enabled),
 'public',(SELECT value FROM settings WHERE key='worker_public_egress_no_approval'))
 FROM tasks t WHERE t.id=$1 AND t.deleted_at IS NULL`, taskID, jobID).Scan(&raw)
	return raw, err
}

// This insert and the task itself share one transaction. Serialize with edits,
// manual launches and claims. Even a stale claim must not create a second task.
func lockScheduledLaunch(tx *sql.Tx, j *ScheduledJob) error {
	if j == nil || j.ID <= 0 || ResolveIntervalMinutes(j.CronExpr, j.IntervalMinutes) == 0 {
		return ErrScheduleConflict
	}
	var ready bool
	err := tx.QueryRow(`SELECT updated_at=$2 AND last_status NOT IN ('invalid_interval','scope_lost','unsupported_policy')
		AND company_id IS NOT DISTINCT FROM $4::bigint AND collection_id IS NOT DISTINCT FROM $5::bigint
		AND goal_template=$6 AND agent_key=$7 AND verify_funnel=$8 AND interval_minutes=$9
		AND ((NOT $3 AND last_status<>'claimed') OR
		     ($3 AND enabled AND last_status='claimed' AND eligible_after>clock_timestamp()))
		FROM scheduled_jobs WHERE id=$1 FOR UPDATE`, j.ID, j.UpdatedAt, j.automaticClaim, j.CompanyID, j.CollectionID, j.GoalTemplate, j.AgentKey, j.VerifyFunnel, j.IntervalMinutes).Scan(&ready)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !ready {
		return ErrScheduleConflict
	}
	return err
}

func recordScheduledLaunch(tx *sql.Tx, j *ScheduledJob, taskID int64) (*ScheduledJobRun, error) {
	if err := lockScheduledLaunch(tx, j); err != nil {
		return nil, err
	}
	scope, err := scheduleScope(tx, taskID, j.ID)
	if err != nil {
		return nil, err
	}
	query := `INSERT INTO scheduled_job_runs(job_id,task_id,status,comparison_status,comparison_scope)
 VALUES($1,$2,'launched','pending',$3::jsonb)
 ON CONFLICT(job_id) WHERE comparison_status='pending' DO NOTHING RETURNING ` + runColumns
	if j.automaticClaim {
		query = `UPDATE scheduled_job_runs SET task_id=$2,status='launched',comparison_status='pending',
			comparison_scope=$3::jsonb,started_at=clock_timestamp()
			WHERE job_id=$1 AND comparison_status='reserved' RETURNING ` + runColumns
	}
	run, err := scanScheduledRun(tx.QueryRow(query, j.ID, taskID, string(scope)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleConflict
	}
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`UPDATE scheduled_jobs SET last_status='launched', last_run_at=now() WHERE id=$1`, j.ID)
	return run, err
}

func (d *DB) RecordScheduledLaunchError(j *ScheduledJob, cause error) (*ScheduledJobRun, error) {
	if j == nil || cause == nil {
		return nil, ErrScheduleConflict
	}
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := lockScheduledLaunch(tx, j); err != nil {
		return nil, err
	}
	query := `INSERT INTO scheduled_job_runs(job_id,status,comparison_status,error_text,finished_at)
		SELECT $1,'error','error',$2,clock_timestamp() WHERE NOT EXISTS
		 (SELECT 1 FROM scheduled_job_runs WHERE job_id=$1 AND comparison_status IN ('reserved','pending')) RETURNING ` + runColumns
	if j.automaticClaim {
		query = `UPDATE scheduled_job_runs SET status='error',comparison_status='error',
			error_text=$2,finished_at=clock_timestamp() WHERE job_id=$1 AND comparison_status='reserved'
			RETURNING ` + runColumns
	}
	r, err := scanScheduledRun(tx.QueryRow(query, j.ID, cause.Error()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleConflict
	}
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(`UPDATE scheduled_jobs SET last_status='error',last_run_at=clock_timestamp() WHERE id=$1`, j.ID); err != nil {
		return nil, err
	}
	return r, tx.Commit()
}

func loadScheduleFindings(tx *sql.Tx, id int64) ([]DiffFindingItem, error) {
	rows, err := tx.Query(`SELECT id,vulnclass,COALESCE(NULLIF(name,''),summary),severity,asset_ids,status
 FROM findings WHERE task_id=$1 AND status NOT IN ('false_positive','duplicate','ignored')
 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []DiffFindingItem{}
	for rows.Next() {
		var it DiffFindingItem
		var ids []byte
		if err := rows.Scan(&it.ID, &it.VulnClass, &it.Name, &it.Severity, &ids, &it.Status); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(ids, &it.AssetIDs); err != nil {
			return nil, fmt.Errorf("invalid asset identities for finding %d: %w", it.ID, err)
		}
		if it.AssetIDs == nil {
			return nil, fmt.Errorf("missing asset identities for finding %d", it.ID)
		}
		slices.Sort(it.AssetIDs)
		it.AssetIDs = slices.Compact(it.AssetIDs)
		items = append(items, it)
	}
	return items, rows.Err()
}

func findingDelta(prevTaskID *int64, curTaskID int64, prev, cur []DiffFindingItem) FindingDiff {
	diff := FindingDiff{PrevTaskID: prevTaskID, CurTaskID: curTaskID, New: []DiffFindingItem{}, Persisting: []DiffFindingItem{}, Resolved: []DiffFindingItem{}, NoLongerObserved: []DiffFindingItem{}}
	type key struct{ class, name, assets string }
	identity := func(f DiffFindingItem) key {
		return key{strings.ToLower(strings.TrimSpace(f.VulnClass)), strings.ToLower(strings.TrimSpace(f.Name)), fmt.Sprint(f.AssetIDs)}
	}
	fixed := func(f DiffFindingItem) bool { return f.Status == "fixed" || f.Status == "resolved" }
	// Match one-to-one. Open observations have priority so an ambiguous repair
	// record cannot erase a still-open observation for the same object.
	available := map[key][]int{}
	used := make([]bool, len(prev))
	for i, f := range prev {
		if !fixed(f) {
			k := identity(f)
			available[k] = append(available[k], i)
		}
	}
	for _, repair := range []bool{false, true} {
		for _, item := range cur {
			if fixed(item) != repair {
				continue
			}
			k := identity(item)
			indices := available[k]
			if len(indices) == 0 {
				if !repair {
					diff.New = append(diff.New, item)
				}
				continue
			}
			used[indices[0]] = true
			available[k] = indices[1:]
			if repair {
				diff.Resolved = append(diff.Resolved, item)
			} else {
				diff.Persisting = append(diff.Persisting, item)
			}
		}
	}
	for i, f := range prev {
		if !used[i] && !fixed(f) {
			diff.NoLongerObserved = append(diff.NoLongerObserved, f)
		}
	}
	return diff
}

// ComputeFindingDiff is a read-only comparison of two current, finished tasks.
// Job history uses immutable observations instead.
func (d *DB) ComputeFindingDiff(prevTaskID *int64, curTaskID int64) (FindingDiff, error) {
	tx, err := d.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return FindingDiff{}, err
	}
	defer tx.Rollback()
	load := func(id int64) ([]byte, []DiffFindingItem, error) {
		var ok bool
		if err := tx.QueryRow(`SELECT status='done' AND end_reason='' AND completed_at IS NOT NULL AND NOT paused AND NOT queued FROM tasks WHERE id=$1 AND deleted_at IS NULL`, id).Scan(&ok); err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, errors.New("task is not successfully completed")
		}
		scope, err := scheduleScope(tx, id, 0)
		if err != nil {
			return nil, nil, err
		}
		items, err := loadScheduleFindings(tx, id)
		return scope, items, err
	}
	scope, cur, err := load(curTaskID)
	if err != nil {
		return FindingDiff{}, err
	}
	var prev []DiffFindingItem
	if prevTaskID != nil {
		old, items, err := load(*prevTaskID)
		if err != nil {
			return FindingDiff{}, err
		}
		if !bytes.Equal(old, scope) {
			return FindingDiff{}, errors.New("task scopes are incomparable")
		}
		prev = items
	}
	return findingDelta(prevTaskID, curTaskID, prev, cur), nil
}

// SettleScheduledRuns only updates report rows. It never creates, resumes or
// retries a task. A sweep is bounded and an individual bad row cannot prevent
// other jobs from settling.
func (d *DB) SettleScheduledRuns(jobID int64) error {
	// Exclude parked tasks before the bound so they cannot fill every batch.
	// A superseded receipt is ready even if the later task is still paused.
	// Rotate attempts, including malformed rows which must remain pending.
	// This statement takes only receipt locks and releases them before the
	// individual job transactions. It never changes outcomes or next_run_at.
	rows, err := d.Query(`WITH candidates AS (
 SELECT r.id FROM scheduled_job_runs r LEFT JOIN tasks t ON t.id=r.task_id
 WHERE ($1::bigint=0 OR r.job_id=$1) AND r.comparison_status='pending' AND
 (r.superseded_status IS NOT NULL OR t.id IS NULL OR t.deleted_at IS NOT NULL OR t.status IN ('done','failed','timeout')
 OR (t.status='running' AND NOT t.paused AND NOT t.queued AND r.status='launched')
 OR (t.status IN ('created','running') AND NOT t.paused AND NOT t.queued AND r.status='launched'
     AND EXISTS (SELECT 1 FROM planner_progress p WHERE p.exploration_id=t.exploration_id AND p.state='needs_attention')))
 ORDER BY COALESCE(r.comparison_checked_at,r.started_at),r.id LIMIT 100 FOR UPDATE OF r SKIP LOCKED
 )
 UPDATE scheduled_job_runs r SET comparison_checked_at=clock_timestamp() FROM candidates c
 WHERE r.id=c.id RETURNING r.job_id,r.id`, jobID)
	if err != nil {
		return err
	}
	type candidate struct{ job, run int64 }
	var ids []candidate
	for rows.Next() {
		var id candidate
		if err := rows.Scan(&id.job, &id.run); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if err := d.settleScheduledRun(id.job, id.run); err != nil {
			errs = append(errs, fmt.Errorf("schedule %d run %d: %w", id.job, id.run, err))
		}
	}
	return errors.Join(errs...)
}

func (d *DB) settleScheduledRun(jobID, runID int64) error {
	tx, err := d.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var taskID int64
	var status, reason, superseded, plannerState string
	var scope []byte
	var paused, queued bool
	var completed sql.NullTime
	// Pin the selected receipt, even if another reader settled it and a new
	// receipt for the same job was inserted between the scan and this lock.
	err = tx.QueryRow(`SELECT COALESCE(t.id,0),COALESCE(t.status,'missing'),COALESCE(t.end_reason,''),
     r.comparison_scope,COALESCE(t.paused,false),COALESCE(t.queued,false),COALESCE(r.superseded_status,''),
     CASE WHEN r.superseded_status IS NOT NULL THEN r.superseded_completed_at ELSE t.completed_at END,
     COALESCE((SELECT p.state FROM planner_progress p WHERE p.exploration_id=t.exploration_id),'')
 FROM scheduled_jobs j JOIN scheduled_job_runs r ON j.id=r.job_id
 LEFT JOIN tasks t ON r.task_id=t.id AND t.deleted_at IS NULL
 WHERE j.id=$1 AND r.id=$2 AND r.comparison_status='pending' FOR UPDATE OF j,r SKIP LOCKED`, jobID, runID).
		Scan(&taskID, &status, &reason, &scope, &paused, &queued, &superseded, &completed, &plannerState)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	finish := func(state, comparison, note string, observations []DiffFindingItem, diff *FindingDiff) error {
		var payload any
		if observations != nil {
			raw, err := json.Marshal(observations)
			if err != nil {
				return err
			}
			payload = string(raw)
		}
		if diff == nil {
			diff = &FindingDiff{}
		}
		b, err := json.Marshal(diff)
		if err != nil {
			return err
		}
		result, err := tx.Exec(`UPDATE scheduled_job_runs SET status=$2,comparison_status=$3,error_text=$4,observations=$5::jsonb,
  finding_diff=$6::jsonb,new_findings=$7,resolved_findings=$8,persisting_findings=$9,no_longer_observed=$10,
  finished_at=CASE WHEN $3='pending' THEN NULL ELSE COALESCE($11::timestamptz,now()) END
  WHERE id=$1 AND comparison_status='pending'`, runID, state, comparison, note, payload, string(b), len(diff.New), len(diff.Resolved), len(diff.Persisting), len(diff.NoLongerObserved), completed)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return ErrScheduleConflict
		}
		_, err = tx.Exec(`UPDATE scheduled_jobs SET last_status=$2 WHERE id=$1 AND last_status NOT IN ('scope_lost','invalid_interval','unsupported_policy')`, jobID, state)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	switch superseded {
	case "failed", "timeout":
		return finish("error", "error", "task "+superseded, nil, nil)
	case "done":
		// The original observations were never frozen. A later run's current
		// rows cannot stand in for them, even if the scope still matches.
		return finish("incomparable", "incomparable", "completed task changed runs before comparison", nil, nil)
	case "":
	default:
		return errors.New("invalid original task status")
	}
	switch status {
	case "running":
		if paused || queued {
			return nil
		}
		// The planner circuit breaker parks a task until the operator
		// intervenes. A sweep stuck there must not block every later run of
		// the schedule forever: settle the receipt as incomparable so the
		// next interval can launch a fresh sweep.
		if plannerState == "needs_attention" {
			return finish("incomparable", "incomparable", "task needs attention", nil, nil)
		}
		return finish("running", "pending", "", nil, nil)
	case "created":
		if paused || queued || plannerState != "needs_attention" {
			return nil
		}
		return finish("incomparable", "incomparable", "task needs attention", nil, nil)
	case "missing", "failed", "timeout":
		return finish("error", "error", "task "+status, nil, nil)
	case "done":
		if paused || queued || !completed.Valid || reason != "" {
			return finish("incomparable", "incomparable", "task completion incomplete", nil, nil)
		}
	default:
		return nil
	}
	live, err := scheduleScope(tx, taskID, jobID)
	if err != nil {
		return err
	}
	if !bytes.Equal(live, scope) {
		return finish("incomparable", "incomparable", "scope changed during run", nil, nil)
	}
	current, err := loadScheduleFindings(tx, taskID)
	if err != nil {
		// Storage and decoding failures are not task outcomes. Keep the
		// receipt pending and its overlap guard intact until data is readable.
		return fmt.Errorf("cannot read completed observations: %w", err)
	}
	var prevID int64
	var prior, priorScope []byte
	err = tx.QueryRow(`SELECT r.task_id,r.observations,r.comparison_scope FROM scheduled_job_runs r
 JOIN tasks t ON t.id=r.task_id AND t.status='done' AND t.deleted_at IS NULL AND t.completed_at IS NOT NULL
   AND t.completed_at<=r.finished_at AND NOT t.paused AND NOT t.queued AND t.end_reason=''
 WHERE r.job_id=$1 AND r.id<$2 AND r.observations IS NOT NULL AND r.finished_at IS NOT NULL
 ORDER BY r.id DESC LIMIT 1`, jobID, runID).Scan(&prevID, &prior, &priorScope)
	if errors.Is(err, sql.ErrNoRows) {
		diff := findingDelta(nil, taskID, nil, nil)
		return finish("completed", "baseline", "", current, &diff)
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(priorScope, scope) {
		return finish("incomparable", "incomparable", "different comparison scope", current, nil)
	}
	var prev []DiffFindingItem
	if err := json.Unmarshal(prior, &prev); err != nil {
		return fmt.Errorf("cannot read baseline observations: %w", err)
	}
	if prev == nil {
		return errors.New("missing baseline observations")
	}
	diff := findingDelta(&prevID, taskID, prev, current)
	return finish("completed", "compared", "", current, &diff)
}

func (d *DB) ListScheduledJobRuns(jobID int64, limit int) ([]*ScheduledJobRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if err := d.SettleScheduledRuns(jobID); err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+runColumns+` FROM scheduled_job_runs WHERE job_id=$1 ORDER BY id DESC LIMIT $2`, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScheduledJobRun{}
	for rows.Next() {
		r, err := scanScheduledRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
