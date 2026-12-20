package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// GoalRevisions captures the edited goals at the start of a judgment round.
// Unedited and pre-migration goals both have revision zero.
func (s *ExplorationStore) GoalRevisions() (map[int64]int64, error) {
	revisions := map[int64]int64{}
	rows, err := s.db.Query(`SELECT id, goal_revision FROM exploration_nodes
        WHERE exploration_id=$1 AND kind='goal' AND goal_revision>0`, s.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, version int64
		if err := rows.Scan(&id, &version); err != nil {
			return nil, err
		}
		revisions[id] = version
	}
	return revisions, rows.Err()
}

// CompletionGoalCounts includes every goal, including abandoned ones which
// are settled for scheduling purposes but cannot be described as met.
func (s *ExplorationStore) CompletionGoalCounts(ctx context.Context) (total, unmet int, err error) {
	err = s.db.QueryRowContext(ctx, completionGoalCountsSQL, s.expID).Scan(&total, &unmet)
	return
}

const completionGoalCountsSQL = `SELECT count(*),count(*) FILTER (WHERE state<>'met')
    FROM exploration_nodes WHERE exploration_id=$1 AND kind='goal'`

var ErrGoalProofConflict = errors.New("goal or supporting evidence changed during review")

// CommitGoalProof persists a checked observation and its justification together.
// Live checks may do I/O, so compare all mutable inputs again under row locks.
func (s *ExplorationStore) CommitGoalProof(ctx context.Context, goalID, revision int64, evidence *Node, check *FindingProofCheck, reason string) (total, unmet int, err error) {
	if evidence == nil || (evidence.Kind != KindFact && evidence.Kind != KindFinding) {
		return 0, 0, ErrGoalProofConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	// Same lock order as triage: standalone row, evidence node, goal node.
	var evidenceVersion *int64
	var matched any
	if evidence.Kind == KindFinding {
		if check == nil || !check.Proven || len(check.MatchedTrafficIDs) == 0 {
			return 0, 0, ErrGoalProofConflict
		}
		var status string
		err = tx.QueryRowContext(ctx, `SELECT status FROM findings
            WHERE id=$1 AND node_id=$2 AND evidence_version=$3 AND asset_ids=$4::jsonb FOR UPDATE`,
			check.FindingID, evidence.ID, check.EvidenceVersion, string(check.assetSnapshot)).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) || FindingStatusInvalidatesGoal(status) {
			return 0, 0, ErrGoalProofConflict
		}
		if err != nil {
			return 0, 0, err
		}
		evidenceVersion = &check.EvidenceVersion
		trafficJSON, err := json.Marshal(check.MatchedTrafficIDs)
		if err != nil {
			return 0, 0, err
		}
		matched = string(trafficJSON)
	}
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM exploration_nodes WHERE id=$1 AND exploration_id=$2 AND
        kind=$3 AND state='confirmed' AND payload=$4::jsonb FOR UPDATE`,
		evidence.ID, s.expID, evidence.Kind, string(evidence.Payload)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrGoalProofConflict
	}
	if err != nil {
		return 0, 0, err
	}
	err = tx.QueryRowContext(ctx, `SELECT id FROM exploration_nodes WHERE id=$1 AND exploration_id=$2
        AND kind='goal' AND state IN ('open','met') AND COALESCE(goal_revision,0)=$3 FOR UPDATE`,
		goalID, s.expID, revision).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrGoalProofConflict
	}
	if err != nil {
		return 0, 0, err
	}
	// Replaying a proof cannot give a goal extra support. Preserve the first
	// justification unless this edge was explicitly withdrawn.
	err = tx.QueryRowContext(ctx, `INSERT INTO exploration_edges AS e
        (exploration_id,src_id,rel,dst_id,proof_goal_revision,proof_evidence_version,proof_reason,proof_traffic_ids)
        VALUES($1,$2,'proves',$3,$4,$5,$6,$7::jsonb)
        ON CONFLICT (exploration_id,src_id,rel,dst_id) DO UPDATE SET
        proof_goal_revision=EXCLUDED.proof_goal_revision,proof_traffic_ids=EXCLUDED.proof_traffic_ids,
        proof_evidence_version=EXCLUDED.proof_evidence_version,
        proof_reason=CASE WHEN e.proof_revoked_at IS NULL AND COALESCE(e.proof_reason,'')<>''
            THEN e.proof_reason ELSE EXCLUDED.proof_reason END, proof_revoked_at=NULL
        RETURNING dst_id`, s.expID, evidence.ID, goalID, revision, evidenceVersion, utf8Clean(strings.TrimSpace(reason)), matched).Scan(&id)
	if err != nil {
		return 0, 0, err
	}
	err = tx.QueryRowContext(ctx, `UPDATE exploration_nodes SET state='met',blocked_reason=NULL,
        content_version=content_version+1 WHERE id=$1 AND kind='goal' AND exploration_id=$2
        AND COALESCE(goal_revision,0)=$3 RETURNING id`, goalID, s.expID, revision).Scan(&id)
	if err != nil {
		return 0, 0, err
	}
	if err = tx.QueryRowContext(ctx, completionGoalCountsSQL, s.expID).Scan(&total, &unmet); err != nil {
		return 0, 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, err
	}
	return total, unmet, nil
}

// GoalReviewCount is an informational flag. Withdrawing evidence from a
// completed task must not resume it or overwrite its original finish time.
func (s *ExplorationStore) GoalReviewCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM exploration_nodes WHERE exploration_id=$1
        AND kind='goal' AND state='open' AND blocked_reason='proof_withdrawn'`, s.expID).Scan(&n)
	return n, err
}
