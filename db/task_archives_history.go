package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Order is significant. During compaction the task is already locked. Locking
// each finding before reading children blocks new FK references until commit.
// Global conversations and handles stay live. Save only their link identities.
var archiveFindingQueries = []struct{ name, query string }{
	{"findings", `SELECT r.* FROM findings r WHERE r.task_id=$1 ORDER BY r.id`},
	{"finding_traffic_bindings", `SELECT r.* FROM finding_traffic_bindings r JOIN findings f ON f.id=r.finding_id
 WHERE f.task_id=$1 ORDER BY r.finding_id,r.position,r.id`},
	{"finding_retests", `SELECT r.* FROM finding_retests r JOIN findings f ON f.id=r.finding_id
 WHERE f.task_id=$1 ORDER BY r.id`},
	{"verification_runs", `SELECT r.* FROM verification_runs r JOIN findings f ON f.id=r.finding_id
 WHERE f.task_id=$1 ORDER BY r.id`},
	{"action_reports", `SELECT r.* FROM action_reports r JOIN findings f ON f.id=r.finding_id
 WHERE f.task_id=$1 ORDER BY r.id`},
	{"briefing_cards", `SELECT r.* FROM briefing_cards r JOIN findings f ON f.id=r.finding_id
 WHERE f.task_id=$1 ORDER BY r.id`},
	{"conversation_links", `SELECT r.id,r.finding_id,r.created_at FROM conversations r
 WHERE r.finding_id IN (SELECT id FROM findings WHERE task_id=$1)
 OR r.id IN (SELECT t.conversation_id FROM finding_retests t JOIN findings f ON f.id=t.finding_id
             WHERE f.task_id=$1 AND t.conversation_id IS NOT NULL) ORDER BY r.id`},
	{"capability_handle_links", `SELECT r.id,r.source_finding_id AS finding_id,r.task_id,r.created_at
 FROM capability_handles r JOIN findings f ON f.id=r.source_finding_id WHERE f.task_id=$1 ORDER BY r.id`},
	{"traffic_evidence_snapshots", `SELECT r.* FROM traffic_evidence_snapshots r WHERE EXISTS(
 SELECT 1 FROM finding_traffic_bindings b JOIN findings f ON f.id=b.finding_id
 WHERE b.snapshot_id=r.id AND f.task_id=$1) ORDER BY r.id`},
}

func snapshotFindingHistory(tx *sql.Tx, taskID int64, tables map[string]json.RawMessage, counts map[string]int64, budget *archiveRowBudget) error {
	if err := checkArchiveFindingDependencies(tx); err != nil {
		return err
	}
	for _, q := range archiveFindingQueries {
		raw, n, err := budget.read(tx, q.query, taskID)
		if err != nil {
			return fmt.Errorf("snapshot %s: %w", q.name, err)
		}
		tables[q.name], counts[q.name] = raw, n
	}
	return nil
}

// Unregistered ON DELETE actions can silently destroy data even when the
// registered rows round-trip. Fail closed on new direct or nested dependencies.
func checkArchiveFindingDependencies(tx *sql.Tx) error {
	var table, column string
	err := tx.QueryRow(`SELECT c.conrelid::regclass::text,a.attname FROM pg_constraint c
 JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=c.conkey[1]
 WHERE c.contype='f' AND c.confdeltype IN ('c','n','d')
 AND c.confrelid IN ('findings'::regclass,'finding_retests'::regclass,'verification_runs'::regclass,
                     'action_reports'::regclass,'finding_traffic_bindings'::regclass)
 AND NOT (c.confrelid='findings'::regclass AND cardinality(c.conkey)=1 AND (
    (c.confdeltype='c' AND a.attname='finding_id' AND c.conrelid IN
     ('finding_retests'::regclass,'verification_runs'::regclass,'action_reports'::regclass,'finding_traffic_bindings'::regclass,'briefing_cards'::regclass))
 OR (c.confdeltype='n' AND a.attname='finding_id' AND c.conrelid='conversations'::regclass)
 OR (c.confdeltype='n' AND a.attname='source_finding_id' AND c.conrelid='capability_handles'::regclass)
 )) LIMIT 1`).Scan(&table, &column)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("unsupported archive dependency %s.%s", table, column)
}

// Compare ordered row contents as well as counts. A report can be edited, a
// conversation reassigned or a new retest finished while the package uploads.
func verifyArchiveFindingHistory(tx *sql.Tx, snapshot *TaskArchiveSnapshot) error {
	if err := ValidateArchiveFindingHistory(snapshot); err != nil {
		return err
	}
	if err := checkArchiveFindingDependencies(tx); err != nil {
		return err
	}
	for _, q := range archiveFindingQueries {
		if err := matchArchiveRows(tx, snapshot.Tables[q.name], snapshot.DataCounts[q.name], q.query+" FOR UPDATE OF r", snapshot.TaskID); err != nil {
			return fmt.Errorf("lock %s: %w", q.name, err)
		}
	}
	return nil
}

type archiveHistoryReference struct {
	ID                  int64    `json:"id"`
	TaskID              *int64   `json:"task_id"`
	FindingID           int64    `json:"finding_id"`
	ConversationID      int64    `json:"conversation_id"`
	CreatedAt           string   `json:"created_at"`
	Status              string   `json:"status"`
	Role                string   `json:"role"`
	SnapshotID          string   `json:"snapshot_id"`
	EvidenceSnapshotID  string   `json:"evidence_snapshot_id"`
	POESnapshotIDs      []string `json:"poe_snapshot_ids"`
	VerificationHistory []struct {
		Snapshots []string `json:"snapshots"`
	} `json:"verification_history"`
}

// ValidateArchiveFindingHistory checks ownership and required dependencies
// before staging any deletion or external restore. Only task-bound evidence
// is durable under the evidence store's retention policy.
func ValidateArchiveFindingHistory(snapshot *TaskArchiveSnapshot) error {
	if snapshot == nil || !IsTaskArchiveFormatSupported(snapshot.FormatVersion) || snapshot.TaskID <= 0 {
		return ErrTaskArchiveFormatMismatch
	}
	refs := make(map[string][]archiveHistoryReference)
	evidence := make(map[string]bool)
	findings := make(map[int64]bool)
	conversations := make(map[int64]int64)
	for _, q := range archiveFindingQueries {
		raw, present := snapshot.Tables[q.name]
		n, ok := snapshot.DataCounts[q.name]
		if q.name == "briefing_cards" && !present && !ok {
			// Briefing cards were added after archive format 4; older v4
			// archives predate the table and restore with no cards.
			continue
		}
		if snapshot.FormatVersion < TaskArchiveHistoryVersion {
			// Historical packages may omit later tables. Validate every
			// advertised row and apply the same ownership rules throughout.
			if !present && n == 0 {
				continue
			}
			if n > 0 && q.name != "findings" && (snapshot.FormatVersion < 3 ||
				(q.name != "traffic_evidence_snapshots" && q.name != "finding_traffic_bindings")) {
				return fmt.Errorf("%w: unexpected legacy %s", ErrTaskArchiveFormatMismatch, q.name)
			}
		}
		if !ok || n < 0 || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
			return fmt.Errorf("%w: missing %s or count", ErrTaskArchiveFormatMismatch, q.name)
		}
		if q.name == "traffic_evidence_snapshots" {
			if !json.Valid(raw) {
				return fmt.Errorf("%w: invalid %s", ErrTaskArchiveFormatMismatch, q.name)
			}
			items, err := ArchiveEvidenceSnapshots(snapshot)
			if err != nil {
				return fmt.Errorf("decode archived evidence: %w", err)
			}
			if int64(len(items)) != n {
				return fmt.Errorf("%w: invalid %s count", ErrTaskArchiveFormatMismatch, q.name)
			}
			for _, item := range items {
				if item.ID != TrafficSnapshotID(item) || evidence[item.ID] {
					return errors.New("invalid or duplicate archived evidence snapshot")
				}
				evidence[item.ID] = true
			}
			continue
		}
		var rows []archiveHistoryReference
		if err := json.Unmarshal(raw, &rows); err != nil || int64(len(rows)) != n {
			return fmt.Errorf("%w: invalid %s or count", ErrTaskArchiveFormatMismatch, q.name)
		}
		seen := make(map[int64]bool)
		for _, r := range rows {
			if r.ID <= 0 || r.CreatedAt == "" || seen[r.ID] || (r.TaskID != nil && *r.TaskID != snapshot.TaskID) {
				return fmt.Errorf("%s row %d has invalid identity or conflicting task ownership", q.name, r.ID)
			}
			seen[r.ID] = true
			if q.name == "findings" {
				if r.TaskID == nil {
					return errors.New("archived finding missing task id")
				}
				findings[r.ID] = true
				continue
			}
			if q.name == "conversation_links" {
				conversations[r.ID] = r.FindingID
				if r.FindingID == 0 {
					continue // A retest conversation need not be directly linked.
				}
			}
			if !findings[r.FindingID] {
				return fmt.Errorf("%s row %d references a finding outside the archived task", q.name, r.ID)
			}
		}
		refs[q.name] = rows
	}
	bound := make(map[string]bool)
	byFinding := make(map[int64]map[string]bool)
	for _, b := range refs["finding_traffic_bindings"] {
		if !evidence[b.SnapshotID] || !ValidTrafficRole(b.Role) {
			return fmt.Errorf("finding_traffic_bindings row %d has missing evidence or an invalid role", b.ID)
		}
		bound[b.SnapshotID] = true
		if byFinding[b.FindingID] == nil {
			byFinding[b.FindingID] = map[string]bool{}
		}
		byFinding[b.FindingID][b.SnapshotID] = true
	}
	if len(bound) != len(evidence) {
		return errors.New("archive contains evidence without a task binding")
	}
	for _, r := range refs["finding_retests"] {
		if r.Status == "pending" || r.Status == "running" {
			return fmt.Errorf("finding_retests row %d is active, retry archive after completion", r.ID)
		}
		if fid, exists := conversations[r.ConversationID]; r.ConversationID != 0 && (!exists || (fid != 0 && fid != r.FindingID)) {
			return fmt.Errorf("finding_retests row %d has an inconsistent conversation link", r.ID)
		}
	}
	for _, r := range refs["findings"] {
		for _, decision := range r.VerificationHistory {
			for _, id := range decision.Snapshots {
				if !byFinding[r.ID][id] {
					return fmt.Errorf("finding %d verification history references evidence without a finding binding", r.ID)
				}
			}
		}
	}
	for _, r := range refs["verification_runs"] {
		if r.EvidenceSnapshotID != "" && !byFinding[r.FindingID][r.EvidenceSnapshotID] {
			return fmt.Errorf("verification_runs row %d references evidence without a finding binding", r.ID)
		}
	}
	for _, r := range refs["action_reports"] {
		for _, id := range r.POESnapshotIDs {
			if !byFinding[r.FindingID][id] {
				return fmt.Errorf("action_reports row %d references evidence without a finding binding", r.ID)
			}
		}
	}
	return nil
}

// Respect changes to global records while the task was cold. Deleted or
// reassigned objects stay that way, with a persistent warning on the task.
func restoreArchiveFindingHistory(tx *sql.Tx, snapshot *TaskArchiveSnapshot, tables map[string]json.RawMessage) ([]string, error) {
	if snapshot.FormatVersion < TaskArchiveHistoryVersion {
		if rawRowCount(tables["findings"]) > 0 {
			return []string{fmt.Sprintf("archive v%d did not include finding retests, verification runs, action reports or conversation and capability links; restore missing history from an independent backup", snapshot.FormatVersion)}, nil
		}
		return nil, nil
	}
	var warnings []string
	links := string(tables["conversation_links"])
	if _, err := tx.Exec(`UPDATE conversations c SET finding_id=l.finding_id
 FROM json_to_recordset($1::json) AS l(id bigint,finding_id bigint,created_at timestamptz)
 WHERE c.id=l.id AND c.created_at=l.created_at AND c.finding_id IS NULL AND l.finding_id IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM finding_retests t WHERE t.conversation_id=c.id)`, links); err != nil {
		return nil, fmt.Errorf("restore conversation links: %w", err)
	}
	rows, err := tx.Query(`SELECT c.id FROM conversations c
 JOIN json_to_recordset($1::json) AS l(id bigint,finding_id bigint,created_at timestamptz)
 ON c.id=l.id AND c.created_at=l.created_at AND c.finding_id IS NOT DISTINCT FROM l.finding_id
 WHERE NOT EXISTS(SELECT 1 FROM finding_retests t WHERE t.conversation_id=c.id)
 FOR UPDATE OF c`, links)
	if err != nil {
		return nil, err
	}
	available := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		available[id] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if lost := snapshot.DataCounts["conversation_links"] - int64(len(available)); lost > 0 {
		warnings = append(warnings, fmt.Sprintf("%d deleted or reassigned conversation links were skipped", lost))
	}
	result, err := tx.Exec(`UPDATE capability_handles h SET source_finding_id=l.finding_id
 FROM json_to_recordset($1::json) AS l(id bigint,finding_id bigint,task_id bigint,created_at timestamptz)
 WHERE h.id=l.id AND h.created_at=l.created_at AND h.source_finding_id IS NULL
 AND h.task_id IS NOT DISTINCT FROM l.task_id`, string(tables["capability_handle_links"]))
	if err != nil {
		return nil, fmt.Errorf("restore capability handle links: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if lost := snapshot.DataCounts["capability_handle_links"] - n; lost > 0 {
		warnings = append(warnings, fmt.Sprintf("%d deleted or reassigned capability handle links were skipped", lost))
	}
	// A conversation may have been deleted while its retest was cold. Retain
	// the historical retest just as ON DELETE SET NULL would in the hot store.
	retests, err := decodeArchiveRows(tables["finding_retests"])
	if err != nil {
		return nil, err
	}
	for _, r := range retests {
		if id, ok := jsonInt64(r["conversation_id"]); ok && !available[id] {
			r["conversation_id"] = nil
		}
	}
	tables["finding_retests"], err = json.Marshal(retests)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"finding_retests", "verification_runs", "action_reports", "briefing_cards"} {
		if err := insertArchiveRows(tx, name, tables[name]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", name, err)
		}
	}
	return warnings, nil
}
