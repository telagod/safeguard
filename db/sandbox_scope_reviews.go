package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrScopeReviewChanged = errors.New("scope review missing or changed")
	ErrScopeReviewEmpty   = errors.New("no unchanged frozen members remain, reject the historic grant and review a new grant separately")
	ErrScopeReviewInvalid = errors.New("scope review requires an authenticated reviewer, decision and reason")
)

func IsPendingScopeReview(err error) bool {
	var state interface{ SQLState() string }
	return errors.As(err, &state) && state.SQLState() == "SG047"
}

// The frozen list is an upper bound, never a source of new inventory.
// The caller cannot provide SQL fragments, member IDs or extra addresses.
func frozenScopeSQL(kind string, review bool) string {
	var base, key string
	switch kind {
	case "company":
		base, key = snapshotCompanyEgressSQL, "company_id"
	case "collection":
		base, key = snapshotCollectionEgressSQL, "collection_id"
	default:
		panic("invalid frozen scope kind")
	}
	from := `task_scope_egress original JOIN task_scope owner
	  ON owner.task_id=original.task_id AND owner.approved_by_operator AND NOT owner.expanded
	  AND owner.` + key + `=original.` + key + ` JOIN tasks source ON source.id=owner.task_id AND source.deleted_at IS NULL
	  WHERE owner.task_id=$3`
	if review {
		from = `sandbox_scope_reviews r CROSS JOIN LATERAL jsonb_to_recordset(r.frozen)
		  AS original(kind text,value text,company_id bigint,collection_id bigint,created_at timestamptz)
		  WHERE r.task_id=$1 AND r.revision=$3 AND r.decision='approve'`
	}
	return base + ` AND EXISTS (SELECT 1 FROM ` + from + `
	  AND original.` + key + `=e.` + key + ` AND original.kind=e.kind AND original.value=e.value
	  AND e.member_since<=original.created_at) ON CONFLICT DO NOTHING`
}

// A child can only inherit a frozen member its live source still grants.
// Lock the original rows until the membership snapshot is committed.
func inheritFrozenScope(tx *sql.Tx, task, source int64, kind string, ids []int64) error {
	if source <= 0 || len(ids) == 0 {
		return ErrScopeReviewInvalid
	}
	if _, err := tx.Exec(`SELECT id FROM task_scope WHERE task_id=$1 AND kind=$2 AND approved_by_operator AND NOT expanded FOR SHARE`, source, kind); err != nil {
		return err
	}
	_, err := tx.Exec(frozenScopeSQL(kind, false), task, ids, source)
	return err
}

type SandboxScopeReview struct {
	Revision string          `json:"review_revision"`
	Hint     string          `json:"review_hint"`
	Original json.RawMessage `json:"original"`
	Frozen   json.RawMessage `json:"frozen"`
}

// ScopeReview returns the immutable record seen by the operator. Submit
// always checks the task and scope in addition to the revision.
func (d *DB) ScopeReview(ctx context.Context, task, scope int64) (SandboxScopeReview, error) {
	var out SandboxScopeReview
	err := d.QueryRowContext(ctx, `SELECT r.revision::text,r.hint,r.original,r.frozen
	 FROM sandbox_scope_reviews r JOIN tasks t ON t.id=r.task_id AND t.deleted_at IS NULL
	 JOIN task_scope s ON s.task_id=t.id AND s.id=r.scope_id
	 WHERE r.task_id=$1 AND r.scope_id=$2 AND r.decision IS NULL`, task, scope).
		Scan(&out.Revision, &out.Hint, &out.Original, &out.Frozen)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrScopeReviewChanged
	}
	return out, err
}

// RegrantScope creates a fresh explicit decision for exactly one rejected
// row. Original evidence and the rejection remain unchanged. In contrast to
// a historical review, an explicit new group grant uses today's inventory.
func (d *DB) RegrantScope(ctx context.Context, task, revision int64, kind, value, reason string, actor ApprovalActor) (TaskScope, error) {
	var ts TaskScope
	value, reason = strings.TrimSpace(value), strings.TrimSpace(reason)
	if task <= 0 || revision <= 0 || value == "" || reason == "" || len(reason) > 2000 || strings.TrimSpace(actor.Subject) == "" {
		return ts, ErrScopeReviewInvalid
	}
	if kind == "ip" && !strings.Contains(value, "/") {
		value = ipToHostCIDR(value)
	}
	fields := make(map[string]any)
	actor.apply(fields)
	audit, err := json.Marshal(fields)
	if err != nil {
		return ts, err
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return ts, err
	}
	defer tx.Rollback()
	var company, collection int64
	err = tx.QueryRowContext(ctx, `SELECT s.id,COALESCE(s.company_id,0),COALESCE(s.collection_id,0),
	    COALESCE(s.domain,''),COALESCE(s.net::text,'')
	  FROM sandbox_scope_reviews r JOIN task_scope s ON s.id=r.scope_id AND s.task_id=r.task_id
	  JOIN tasks t ON t.id=s.task_id AND t.deleted_at IS NULL
	  WHERE r.task_id=$1 AND r.revision=$2 AND r.decision='reject' AND r.regranted_at IS NULL
	    AND NOT s.approved_by_operator AND s.expanded AND s.kind=$3 AND
	    CASE s.kind WHEN 'company' THEN s.company_id::text WHEN 'collection' THEN s.collection_id::text
	      WHEN 'ip' THEN s.net::text WHEN 'cidr' THEN s.net::text ELSE s.domain END=$4
	  FOR UPDATE OF t,s,r`, task, revision, kind, value).Scan(&ts.ID, &company, &collection, &ts.Domain, &ts.Net)
	if errors.Is(err, sql.ErrNoRows) {
		return ts, ErrScopeReviewChanged
	}
	if err != nil {
		return ts, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sandbox_scope_reviews SET regranted_at=clock_timestamp(),
	 regranted_by=$2::jsonb,regrant_reason=$3 WHERE revision=$1`, revision, string(audit), reason); err != nil {
		return ts, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task_scope SET approved_by_operator=true,expanded=false,source='manual',reason=$2 WHERE id=$1`, ts.ID, reason); err != nil {
		return ts, err
	}
	switch kind {
	case "company":
		ts.CompanyID = &company
		err = snapshotCompanyEgress(tx, task, []int64{company})
	case "collection":
		ts.CollectionID = &collection
		err = snapshotCollectionEgress(tx, task, []int64{collection})
	}
	if err != nil {
		return ts, err
	}
	ts.Kind, ts.TaskID, ts.ApprovedByOperator, ts.Source, ts.Reason = kind, task, true, "manual", reason
	return ts, tx.Commit()
}

func (d *DB) DecideScopeReview(ctx context.Context, task, scope, revision int64, decision, reason string, actor ApprovalActor) error {
	reason = strings.TrimSpace(reason)
	if task <= 0 || scope <= 0 || revision <= 0 || (decision != "approve" && decision != "reject") ||
		strings.TrimSpace(actor.Subject) == "" || reason == "" || len(reason) > 2000 {
		return ErrScopeReviewInvalid
	}
	fields := make(map[string]any)
	actor.apply(fields)
	audit, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var kind string
	var company, collection int64
	err = tx.QueryRowContext(ctx, `SELECT s.kind,COALESCE(s.company_id,0),COALESCE(s.collection_id,0)
	FROM tasks t JOIN task_scope s ON s.task_id=t.id
	WHERE t.id=$1 AND t.deleted_at IS NULL AND s.id=$2 AND NOT s.approved_by_operator AND s.expanded
	FOR UPDATE OF t,s`, task, scope).Scan(&kind, &company, &collection)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrScopeReviewChanged
	}
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE sandbox_scope_reviews SET decision=$4,decided_at=clock_timestamp(),
	 reviewer=$5::jsonb,reason=$6,granted='[]'
	 WHERE task_id=$1 AND scope_id=$2 AND revision=$3 AND decision IS NULL`,
		task, scope, revision, decision, string(audit), reason)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrScopeReviewChanged
	}
	if decision == "approve" {
		if kind == "company" || kind == "collection" {
			owner := company
			if kind == "collection" {
				owner = collection
			}
			if owner <= 0 {
				return ErrScopeReviewEmpty
			}
			// One SQL statement computes both the immutable audit of
			// addresses actually granted and the narrowed live snapshot.
			row := tx.QueryRowContext(ctx, `WITH inserted AS (`+frozenScopeSQL(kind, true)+`
			  RETURNING kind,value), actual AS (
			  SELECT jsonb_agg(to_jsonb(i) ORDER BY kind,value) AS addresses FROM inserted i)
			  UPDATE sandbox_scope_reviews r SET granted=actual.addresses FROM actual
			  WHERE r.revision=$3 AND actual.addresses IS NOT NULL RETURNING r.revision`,
				task, []int64{owner}, revision)
			var verified int64
			if err := row.Scan(&verified); errors.Is(err, sql.ErrNoRows) {
				return ErrScopeReviewEmpty
			} else if err != nil {
				return fmt.Errorf("review frozen scope: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task_scope SET approved_by_operator=true,expanded=false,source='manual'
		   WHERE task_id=$1 AND id=$2`, task, scope); err != nil {
			return err
		}
	}
	return tx.Commit()
}
