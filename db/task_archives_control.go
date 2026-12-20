package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/telagod/safeguard/sidequestion"
)

// Reject malformed or incomplete task data before installing files. Old
// snapshots need not have newer tables, but must preserve their own counts.
func ValidateTaskArchiveControl(snapshot *TaskArchiveSnapshot) error {
	if snapshot == nil || snapshot.TaskID <= 0 || snapshot.ExplorationID <= 0 {
		return ErrTaskArchiveFormatMismatch
	}
	var tasks []struct {
		ID            int64 `json:"id"`
		ExplorationID int64 `json:"exploration_id"`
	}
	var roots []struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal(snapshot.Tables["tasks"], &tasks) != nil || len(tasks) != 1 ||
		tasks[0].ID != snapshot.TaskID || tasks[0].ExplorationID != snapshot.ExplorationID ||
		json.Unmarshal(snapshot.Tables["explorations"], &roots) != nil || len(roots) != 1 ||
		roots[0].ID != snapshot.ExplorationID {
		return fmt.Errorf("%w: task or exploration identity mismatch", ErrTaskArchiveFormatMismatch)
	}
	nodes := make(map[int64]bool)
	sessions := make(map[string]bool)
	owner := strconv.FormatInt(snapshot.TaskID, 10)
	for _, q := range archiveTaskQueries(snapshot.TaskID, snapshot.ExplorationID) {
		raw, present := snapshot.Tables[q.name]
		count, counted := snapshot.DataCounts[q.name]
		if !present && !counted && snapshot.FormatVersion < TaskArchiveHistoryVersion {
			continue
		}
		if !present || !counted || count < 0 || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
			return fmt.Errorf("%w: missing or malformed %s data", ErrTaskArchiveFormatMismatch, q.name)
		}
		if q.name == "llm_records" && snapshot.StreamedTables[q.name] != "" {
			count = 0
		}
		if q.name == "side_question_sessions" || q.name == "side_question_requests" {
			if !validArchiveSideRows(snapshot, q.name, nodes, sessions) {
				return fmt.Errorf("%w: inconsistent %s owner or reference", ErrTaskArchiveFormatMismatch, q.name)
			}
			continue
		}
		// Decode the owner columns only. A citation to another task's
		// node or session must never become an association on restore.
		var rows []struct {
			ID            json.RawMessage `json:"id"`
			TaskID        json.RawMessage `json:"task_id"`
			ExplorationID int64           `json:"exploration_id"`
			SourceID      int64           `json:"src_id"`
			TargetID      int64           `json:"dst_id"`
			NodeID        int64           `json:"node_id"`
			SourceNodeID  int64           `json:"source_node_id"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil || int64(len(rows)) != count {
			return fmt.Errorf("%w: %s malformed or count mismatch", ErrTaskArchiveFormatMismatch, q.name)
		}
		for _, row := range rows {
			task := string(row.TaskID)
			owned := task == owner || task == `"`+owner+`"`
			matches := row.ExplorationID == snapshot.ExplorationID
			valid := true
			switch q.name {
			case "exploration_nodes":
				var id int64
				valid = matches && json.Unmarshal(row.ID, &id) == nil && id > 0 && !nodes[id]
				nodes[id] = true
			case "exploration_edges":
				valid = matches && nodes[row.SourceID] && nodes[row.TargetID]
			case "exploration_anchors":
				valid = nodes[row.NodeID]
			case "activity", "task_constraints":
				valid = matches
			case "task_asset_links":
				valid = owned && (row.SourceNodeID == 0 || nodes[row.SourceNodeID])
			case "task_scope", "task_relations", "task_llm_profiles", "llm_records", "intercept_pending":
				valid = owned
			case "skill_usage", "tool_usage", "llm_usage":
				missing := task == "" || task == "null" || task == `""` || task == "0" || task == `"0"`
				valid = (owned || missing) && (matches || row.ExplorationID == 0) && (owned || matches)
			}
			if !valid {
				return fmt.Errorf("%w: inconsistent %s owner or reference", ErrTaskArchiveFormatMismatch, q.name)
			}
		}
	}
	return nil
}

// PostgreSQL uses exact column names. The key used to fetch a checkpoint,
// the row's foreign keys and the parent used to start a request must agree.
func validArchiveSideRows(snapshot *TaskArchiveSnapshot, table string, nodes map[int64]bool, sessions map[string]bool) bool {
	var rows []map[string]json.RawMessage
	if json.Unmarshal(snapshot.Tables[table], &rows) != nil || int64(len(rows)) != snapshot.DataCounts[table] {
		return false
	}
	for _, row := range rows {
		var key string
		if json.Unmarshal(row["session_key"], &key) != nil || key == "" {
			return false
		}
		if table == "side_question_requests" {
			if !sessions[key] {
				return false
			}
			continue
		}
		p := sidequestion.Parent{TaskID: snapshot.TaskID}
		task := string(row["task_id"])
		owner := strconv.FormatInt(snapshot.TaskID, 10)
		var checkpoint struct {
			Parent sidequestion.Parent `json:"parent"`
		}
		if (task != owner && task != `"`+owner+`"`) ||
			(row["conversation_id"] != nil && string(row["conversation_id"]) != "null") ||
			json.Unmarshal(row["exploration_id"], &p.ExplorationID) != nil || p.ExplorationID != snapshot.ExplorationID ||
			(row["intent_id"] != nil && json.Unmarshal(row["intent_id"], &p.IntentID) != nil) ||
			(p.IntentID != 0 && !nodes[p.IntentID]) || key != p.Key() || sessions[key] ||
			json.Unmarshal(row["snapshot"], &checkpoint) != nil || checkpoint.Parent != p {
			return false
		}
		sessions[key] = true
	}
	return true
}

// The control rows can change between snapshot and compaction, e.g. while
// uploading a large package. Lock the exploration before its graph to block
// new foreign-key references. Compare the actual rows, including the goal
// history and proof revisions, even when their row counts are unchanged.
func verifyTaskArchiveControl(tx *sql.Tx, snapshot *TaskArchiveSnapshot) error {
	if err := ValidateTaskArchiveControl(snapshot); err != nil {
		return err
	}
	var eligible bool
	if err := tx.QueryRow(`SELECT deleted_at IS NULL AND NOT queued AND (paused OR status IN ('done','failed','timeout'))
		FROM tasks WHERE id=$1`, snapshot.TaskID).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return fmt.Errorf("%w: task is no longer eligible for compaction", ErrTaskArchiveState)
	}
	for _, q := range archiveTaskQueries(snapshot.TaskID, snapshot.ExplorationID) {
		if q.name == "llm_records" && snapshot.StreamedTables[q.name] != "" {
			// Reuse the exact ordered row encoder. Hash one row at a time
			// so the second read never buffers the full request history.
			digest := sha256.New()
			n, err := streamArchiveRows(tx, digest, q.query+" FOR UPDATE", q.args...)
			if err != nil {
				return fmt.Errorf("lock archived model records: %w", err)
			}
			if n != snapshot.DataCounts[q.name] || !bytes.Equal(digest.Sum(nil), snapshot.streamDigest) {
				return fmt.Errorf("%w: llm_records changed during packaging, retry archive", ErrTaskArchiveState)
			}
			continue
		}
		if err := matchArchiveRows(tx, snapshot.Tables[q.name], snapshot.DataCounts[q.name], q.query+" FOR UPDATE", q.args...); err != nil {
			return fmt.Errorf("lock archived %s: %w", q.name, err)
		}
	}
	// Nodes are locked above. Refuse a cross-task FK whose cascade or
	// SET NULL would silently affect a record outside the archive.
	var foreign bool
	if err := tx.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM exploration_nodes n WHERE n.exploration_id=$2 AND (
			EXISTS (SELECT 1 FROM findings f WHERE f.node_id=n.id AND f.task_id IS DISTINCT FROM $1) OR
			EXISTS (SELECT 1 FROM task_asset_links l WHERE l.source_node_id=n.id AND l.task_id<>$1) OR
			EXISTS (SELECT 1 FROM activity a WHERE a.node_id=n.id AND a.exploration_id<>$2) OR
			EXISTS (SELECT 1 FROM side_question_sessions s WHERE s.intent_id=n.id AND s.task_id IS DISTINCT FROM $1) OR
			EXISTS (SELECT 1 FROM exploration_edges e WHERE (e.src_id=n.id OR e.dst_id=n.id) AND e.exploration_id<>$2)
		))`, snapshot.TaskID, snapshot.ExplorationID).Scan(&foreign); err != nil {
		return err
	}
	if foreign {
		return fmt.Errorf("%w: another task references the archived graph", ErrTaskArchiveState)
	}
	return nil
}

// ErrTaskArchiveCommitUnknown keeps the file journal and the verified package
// until the database can distinguish a lost acknowledgement from a rollback.
var ErrTaskArchiveCommitUnknown = errors.New("archive database commit is unconfirmed, retain package and staging journal for recovery")

func (d *DB) confirmArchiveCommit(commitErr error, archiveID, taskID int64, operation, path, checksum string) error {
	if commitErr == nil {
		return nil
	}
	// A plain read could see the previous tuple while COMMIT is still in
	// flight. Wait for the task and archive locks before making any decision.
	var state, phase, stored, sha string
	var hot, cold bool
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := d.QueryRowContext(ctx, `SELECT a.state,a.phase,a.archive_path,a.sha256,
		t.deleted_at IS NULL AND t.archived_at IS NULL,
		t.deleted_at IS NOT NULL AND t.archived_at IS NOT NULL
		FROM task_archives a JOIN tasks t ON t.id=a.task_id
		WHERE a.id=$1 AND t.id=$2 FOR UPDATE OF a,t`, archiveID, taskID).Scan(&state, &phase, &stored, &sha, &hot, &cold)
	if err == nil {
		switch operation {
		case Archiving:
			if state == ArchiveReady && cold && stored == path && sha == checksum {
				return nil
			}
			if state == Archiving && hot {
				return commitErr
			}
		case Restoring:
			if state == Restoring && hot && phase == "database_restored" {
				return nil
			}
			if state == Restoring && cold {
				return commitErr
			}
		}
	}
	return errors.Join(ErrTaskArchiveCommitUnknown, commitErr, err)
}
