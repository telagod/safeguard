package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// The same transaction lock protects claims, recovery, resume and cancellation.
// A cancellation can wait for the current worker without holding its row lock.
// Heartbeat and token-fenced settlement must remain possible during that wait.
const tryIntentControlSQL = `pg_try_advisory_xact_lock(hashtextextended('intent-control:' || id::text, 0))`

// IntentControlSnapshot carries the generation observed by the controller.
// Claim identity is local to the store and is never part of a JSON response.
type IntentControlSnapshot struct {
	Node
	version int64
	claim   sql.NullString
}

func (s *ExplorationStore) IntentForControl(ctx context.Context, id int64) (*IntentControlSnapshot, error) {
	var n IntentControlSnapshot
	err := s.db.QueryRowContext(ctx, `SELECT id,kind,state,CASE WHEN kind='intent' THEN payload END,content_version,unclaim_token
		FROM exploration_nodes WHERE id=$1 AND exploration_id=$2`, id, s.expID).
		Scan(&n.ID, &n.Kind, &n.State, &n.Payload, &n.version, &n.claim)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (s *ExplorationStore) ResumeIntent(ctx context.Context, intent *IntentControlSnapshot) error {
	if intent == nil || intent.Kind != KindIntent || intent.State != "paused" || intent.claim.Valid {
		return ErrIntentStateConflict
	}
	res, err := s.db.ExecContext(ctx, `UPDATE exploration_nodes
		SET state='open', completed_at=NULL, blocked_reason=NULL, content_version=content_version+1
		WHERE id=$1 AND exploration_id=$2 AND kind='intent' AND state='paused'
		  AND content_version=$3 AND unclaim_token IS NULL AND `+tryIntentControlSQL, intent.ID, s.expID, intent.version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrIntentStateConflict
	}
	return nil
}

// CancelIntentControlled reserves the observed claim before requesting a stop.
// A lost acknowledgement, a replacement claim or a concurrent state change
// leaves the graph untouched. Successful worker settlement remains recoverable
// even if a later cleanup operation fails.
func (s *ExplorationStore) CancelIntentControlled(ctx context.Context, intent *IntentControlSnapshot, reason string, hard bool, stop func() error) (IntentCleanup, error) {
	var out IntentCleanup
	if intent == nil || intent.Kind != KindIntent {
		return out, ErrIntentStateConflict
	}
	id, state, version := intent.ID, intent.State, intent.version
	if state == "running" {
		if stop == nil || !intent.claim.Valid || intent.claim.String == "" {
			return out, fmt.Errorf("%w: a live worker must confirm its stop", ErrIntentStateConflict)
		}
	} else if intent.claim.Valid || (!hard && state != "paused" && state != "open") {
		return out, ErrIntentStateConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var acquired bool
	err = tx.QueryRowContext(ctx, `SELECT `+tryIntentControlSQL+`
		FROM exploration_nodes WHERE id=$1 AND exploration_id=$2 AND kind='intent'`, id, s.expID).Scan(&acquired)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if !acquired {
		return out, ErrIntentStateConflict
	}
	if state == "running" {
		var matches bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM exploration_nodes
			WHERE id=$1 AND exploration_id=$2 AND kind='intent' AND state='running'
			  AND content_version=$3 AND unclaim_token=$4)`, id, s.expID, version, intent.claim.String).Scan(&matches); err != nil {
			return out, err
		}
		if !matches {
			return out, ErrIntentStateConflict
		}
		if err := stop(); err != nil {
			return out, err
		}
		// SettleIntentClaim must have parked this exact generation.
		state = "paused"
		version++
	}
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM exploration_nodes
		WHERE id=$1 AND exploration_id=$2 AND kind='intent' AND state=$3
		  AND content_version=$4 AND unclaim_token IS NULL FOR UPDATE`, id, s.expID, state, version).Scan(new(int)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, ErrIntentStateConflict
		}
		return out, err
	}
	if hard {
		out, err = s.cancelIntentTx(tx, id)
	} else {
		err = s.softDeleteIntentTx(tx, id, reason)
	}
	if err != nil {
		return IntentCleanup{}, err
	}
	return out, tx.Commit()
}

// lockIntentCleanup checks every exclusive descendant before the first delete.
// A concurrently acquired child must be stopped separately. Incoming links may
// have changed while the deletion set was being computed, so also recheck its
// ownership under the node locks.
func (s *ExplorationStore) lockIntentCleanup(tx *sql.Tx, root int64, ids []int64) error {
	rows, err := tx.Query(`SELECT kind='intent' AND (state='running' OR unclaim_token IS NOT NULL OR NOT `+tryIntentControlSQL+`)
		FROM exploration_nodes WHERE exploration_id=$1 AND id=ANY($2::bigint[])
		ORDER BY id FOR UPDATE`, s.expID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var busy bool
		if err := rows.Scan(&busy); err != nil {
			return err
		}
		if busy {
			return fmt.Errorf("%w: an intent in the deletion set is active", ErrIntentStateConflict)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(ids) {
		return ErrIntentStateConflict
	}
	var shared bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM exploration_edges
		WHERE exploration_id=$1 AND dst_id=ANY($2::bigint[]) AND dst_id<>$3 AND NOT (src_id=ANY($2::bigint[])))`,
		s.expID, ids, root).Scan(&shared); err != nil {
		return err
	}
	if shared {
		return fmt.Errorf("%w: descendant ownership changed", ErrIntentStateConflict)
	}
	return nil
}
