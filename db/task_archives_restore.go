package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"
	"time"
)

// CompleteTaskArchive performs the hot-store compaction only after the external
// package has been fully written and checksummed. The task/exploration rows remain
// as minimal ID stubs; all heavyweight task-owned rows move into the package.
func (d *DB) CompleteTaskArchive(
	archiveID int64,
	snapshot *TaskArchiveSnapshot,
	archivePath, sha256 string,
	originalSize, compressedSize int64,
) error {
	if snapshot == nil || snapshot.FormatVersion != TaskArchiveFormatVersion {
		return ErrTaskArchiveFormatMismatch
	}
	countsRaw, err := json.Marshal(snapshot.DataCounts)
	if err != nil {
		return err
	}
	statsRaw, err := json.Marshal(snapshot.AggregateStats)
	if err != nil {
		return err
	}
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	var taskID, expID int64
	var state string
	if err := tx.QueryRow(`SELECT archive.task_id,task.exploration_id,archive.state
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id
WHERE archive.id=$1 FOR UPDATE OF archive,task`, archiveID).Scan(&taskID, &expID, &state); err != nil {
		return err
	}
	if state != Archiving || taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
		return fmt.Errorf("%w: archive snapshot identity/state mismatch", ErrTaskArchiveState)
	}
	var dependent int64
	err = tx.QueryRow(`SELECT child.id FROM task_relations relation
JOIN tasks child ON child.id=relation.task_id AND child.deleted_at IS NULL
WHERE relation.source_task_id=$1 LIMIT 1`, taskID).Scan(&dependent)
	if err == nil {
		return fmt.Errorf("%w: task %d", ErrTaskArchiveDependent, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// Prevent task/asset ownership from changing while exclusivity is rechecked.
	if _, err := tx.Exec(`LOCK TABLE assets, exploration_anchors IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := verifyTaskArchiveControl(tx, snapshot); err != nil {
		return err
	}
	if err := verifyArchiveFindingHistory(tx, snapshot); err != nil {
		return err
	}
	if err := deleteArchiveAccounting(tx, snapshot); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM side_question_sessions WHERE task_id=$1`, taskID); err != nil {
		return err
	}
	if err := holdArchivedNotifications(tx, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM findings WHERE task_id=$1`, taskID); err != nil {
		return err
	}
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`DELETE FROM task_relations WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_asset_links WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_llm_profiles WHERE task_id=$1`, []any{taskID}},
		// Keep task_scope alongside task_scope_egress and live policy leases.
		// An archived copy cannot safely replay approvals after revocation.
		{`DELETE FROM planner_progress WHERE exploration_id=$1`, []any{expID}},
		{`DELETE FROM task_constraints WHERE exploration_id=$1`, []any{expID}},
		{`DELETE FROM activity WHERE exploration_id=$1`, []any{expID}},
		{`DELETE FROM exploration_nodes WHERE exploration_id=$1`, []any{expID}},
	} {
		if _, err := tx.Exec(statement.query, statement.args...); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE assets SET task_ids=array_remove(task_ids,$1) WHERE $1=ANY(task_ids)`, taskID); err != nil {
		return err
	}
	if len(snapshot.ExclusiveAssetIDs) > 0 {
		// Serialize FK insertions with the subsequent live-dependency check.
		if _, err := tx.Exec(`SELECT id FROM assets WHERE id=ANY($1::bigint[]) ORDER BY id FOR UPDATE`, snapshot.ExclusiveAssetIDs); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM assets asset
WHERE asset.id=ANY($2::bigint[]) AND asset.company_id IS NULL
AND NOT EXISTS (SELECT 1 FROM asset_collection_members m WHERE m.asset_id=asset.id)
AND NOT EXISTS (SELECT 1 FROM asset_drift_events e WHERE e.asset_id=asset.id)
AND NOT EXISTS (SELECT 1 FROM exploration_leads l WHERE l.asset_id=asset.id)
AND NOT EXISTS (SELECT 1 FROM coverage_frontier c WHERE c.asset_id=asset.id)
AND NOT EXISTS (SELECT 1 FROM task_asset_links l WHERE l.asset_id=asset.id)
AND cardinality(asset.task_ids)=0
AND NOT EXISTS (SELECT 1 FROM findings f WHERE f.asset_ids @> jsonb_build_array(asset.id) OR f.asset_ids ? asset.id::text)
AND NOT EXISTS (SELECT 1 FROM action_reports r WHERE r.asset_ids @> jsonb_build_array(asset.id) OR r.asset_ids ? asset.id::text)
AND NOT EXISTS (SELECT 1 FROM exploration_nodes n WHERE n.payload->'asset_ids' @> jsonb_build_array(asset.id)
                OR (n.payload->'asset_ids') ? asset.id::text)
AND NOT EXISTS (
 SELECT 1 FROM exploration_anchors anchor JOIN exploration_nodes node ON node.id=anchor.node_id
 JOIN tasks task ON task.exploration_id=node.exploration_id
 WHERE anchor.asset_id=asset.id AND task.id<>$1 AND task.deleted_at IS NULL
)`, taskID, snapshot.ExclusiveAssetIDs); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE explorations SET description='',goal='',status='open' WHERE id=$1`, expID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE tasks SET
 name='',category_id=NULL,description='',goal='',paused=true,queued=false,queued_at=NULL,queue_mode='',
 llm_profile_id=NULL,active_llm_profile_id=NULL,llm_chain_revision=llm_chain_revision+1,
 company_id=NULL,parent_ref=NULL,timeout_seconds=0,coverage_enabled=true,pinned_at=NULL,
 first_run_at=NULL,deadline_at=NULL,archived_at=now(),deleted_at=now()
WHERE id=$1`, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE task_archives SET
	 state=$2,phase='ready',progress=100,error='',archive_path=$3,sha256=$4,
	 original_size=$5,compressed_size=$6,data_counts=$7,aggregate_stats=$8,
	 format_version=$9,archived_at=now(),warnings='[]',source_task_ids=$10
WHERE id=$1`, archiveID, ArchiveReady, archivePath, sha256, originalSize, compressedSize,
		string(countsRaw), string(statsRaw), snapshot.FormatVersion, append([]int64{}, snapshot.SourceTaskIDs...)); err != nil {
		return err
	}
	return d.confirmArchiveCommit(tx.Commit(), archiveID, taskID, Archiving, archivePath, sha256)
}

func deleteArchiveAccounting(tx *sql.Tx, snapshot *TaskArchiveSnapshot) error {
	taskID, expID := snapshot.TaskID, snapshot.ExplorationID
	// These tables have no owner FK. The rows from the second read are
	// locked, but an independent writer could still append between that
	// read and DELETE. Roll the entire transaction back on any extra row.
	taskText := strconv.FormatInt(taskID, 10)
	for _, stmt := range []struct {
		name, predicate string
		args            []any
	}{
		{"intercept_pending", `task_id=$1`, []any{taskText}},
		{"llm_records", `task_id=$1 AND octet_length(task_id)<=512`, []any{taskText}},
		{"llm_usage", archiveLLMUsageOwner, []any{taskText, expID}},
		{"skill_usage", archiveUsageOwner, []any{taskID, expID}},
		{"tool_usage", archiveUsageOwner, []any{taskID, expID}},
	} {
		res, err := tx.Exec(`DELETE FROM `+stmt.name+` WHERE `+stmt.predicate, stmt.args...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != snapshot.DataCounts[stmt.name] {
			return fmt.Errorf("%w: %s changed before cleanup, retry archive", ErrTaskArchiveState, stmt.name)
		}
	}
	return nil
}

// RestoreTaskArchive restores PostgreSQL rows from a verified manifest. It is
// idempotent for accounting/traffic retry scenarios and returns non-fatal
// warnings for global objects that intentionally are not recreated.
func (d *DB) RestoreTaskArchive(archiveID int64, snapshot *TaskArchiveSnapshot, remainingTimeoutSeconds int64) ([]string, error) {
	return d.RestoreTaskArchiveWithEvidence(context.Background(), archiveID, snapshot, remainingTimeoutSeconds, nil, nil)
}

// RestoreTaskArchiveWithLLMRecords restores a v2 package whose heavyweight LLM
// record history is stored as a sequence of JSON objects outside manifest.json.
func (d *DB) RestoreTaskArchiveWithLLMRecords(
	archiveID int64,
	snapshot *TaskArchiveSnapshot,
	remainingTimeoutSeconds int64,
	llmRecords io.Reader,
) ([]string, error) {
	if llmRecords == nil {
		return nil, errors.New("nil streamed LLM record reader")
	}
	return d.RestoreTaskArchiveWithEvidence(context.Background(), archiveID, snapshot, remainingTimeoutSeconds, llmRecords, nil)
}

// RestoreTaskArchiveWithEvidence pins installed bodies against GC on the same
// connection that commits the restored metadata. install runs only for nonempty
// evidence and must perform filesystem work only. Database-only callers that
// already own the bodies can omit it.
func (d *DB) RestoreTaskArchiveWithEvidence(
	ctx context.Context,
	archiveID int64,
	snapshot *TaskArchiveSnapshot,
	remainingTimeoutSeconds int64,
	llmRecords io.Reader,
	install func([]TrafficEvidenceSnapshot) error,
) ([]string, error) {
	if snapshot == nil || !IsTaskArchiveFormatSupported(snapshot.FormatVersion) {
		return nil, ErrTaskArchiveFormatMismatch
	}
	if err := ValidateArchiveFindingHistory(snapshot); err != nil {
		return nil, err
	}
	if err := ValidateTaskArchiveControl(snapshot); err != nil {
		return nil, err
	}
	streamedLLMRecords := snapshot.StreamedTables["llm_records"]
	if (len(snapshot.StreamedTables) > 0 && snapshot.FormatVersion < 2) ||
		len(snapshot.StreamedTables) > 1 ||
		(len(snapshot.StreamedTables) == 1 && streamedLLMRecords != TaskArchiveLLMRecordsPath) {
		return nil, fmt.Errorf("%w: unsupported streamed table metadata", ErrTaskArchiveFormatMismatch)
	}
	if streamedLLMRecords != "" && llmRecords == nil {
		return nil, fmt.Errorf("%w: streamed LLM records are missing", ErrTaskArchiveFormatMismatch)
	}
	snapshots, err := ArchiveEvidenceSnapshots(snapshot)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Keep the transaction alive during synchronous filesystem work even if
	// shutdown cancels ctx. An asynchronous rollback could release the lock
	// while the installer still owns temporary files.
	tx, err := d.beginDispatchTx(context.WithoutCancel(ctx))
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	// Take the evidence lock before schema and task locks. A waiting reader
	// or collector cannot starve this restore of a second pool connection.
	if len(snapshots) != 0 {
		if err := lockEvidenceTx(ctx, tx); err != nil {
			return nil, err
		}
		if install != nil {
			if err := install(snapshots); err != nil {
				return nil, fmt.Errorf("install archived evidence: %w", err)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return nil, err
	}
	var taskID, expID int64
	var state string
	if err := tx.QueryRow(`SELECT archive.task_id,task.exploration_id,archive.state
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id
WHERE archive.id=$1 AND task.archived_at IS NOT NULL AND task.deleted_at IS NOT NULL
AND archive.archived_at IS NOT NULL FOR UPDATE OF archive,task`, archiveID).Scan(&taskID, &expID, &state); err != nil {
		return nil, err
	}
	if state != Restoring || taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
		return nil, fmt.Errorf("%w: restore snapshot identity/state mismatch", ErrTaskArchiveState)
	}
	// Legacy packages could leave a runnable outbox while cold. A restore
	// is never an instruction to replay an earlier notification.
	if err := holdArchivedNotifications(tx, taskID); err != nil {
		return nil, err
	}
	warnings := []string{}
	assetMap, assetWarnings, err := restoreArchiveAssets(tx, taskID, snapshot.Tables["assets"])
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, assetWarnings...)

	// The task row exists as an archived stub. Restore its global references only
	// when the current instance still owns them; never recreate categories/profiles.
	taskRows, err := decodeArchiveRows(snapshot.Tables["tasks"])
	if err != nil || len(taskRows) != 1 {
		return nil, fmt.Errorf("restore task row: expected one row: %w", err)
	}
	taskRow := taskRows[0]
	categoryID, _ := jsonInt64(taskRow["category_id"])
	if categoryID > 0 && !rowExists(tx, "task_categories", categoryID) {
		taskRow["category_id"] = nil
		warnings = append(warnings, fmt.Sprintf("task category %d has been deleted; restored as uncategorized", categoryID))
	}
	companyID, _ := jsonInt64(taskRow["company_id"])
	if companyID > 0 && !rowExists(tx, "companies", companyID) {
		taskRow["company_id"] = nil
		warnings = append(warnings, fmt.Sprintf("task company %d has been deleted; company association skipped", companyID))
	}
	for _, key := range []string{"llm_profile_id", "active_llm_profile_id"} {
		profileID, _ := jsonInt64(taskRow[key])
		if profileID > 0 && !rowExists(tx, "llm_profiles", profileID) {
			taskRow[key] = nil
			warnings = append(warnings, fmt.Sprintf("LLM profile %d has been deleted; removed from the task configuration", profileID))
		}
	}
	if err := restoreExplorationStub(tx, snapshot.Tables["explorations"], expID); err != nil {
		return nil, err
	}
	if err := restoreTaskStub(tx, taskRow, taskID, remainingTimeoutSeconds); err != nil {
		return nil, err
	}

	remappedTables, err := remapArchiveAssetReferences(snapshot.Tables, assetMap)
	if err != nil {
		return nil, err
	}
	remappedTables["findings"], err = normalizeArchivedFindingVersions(remappedTables["findings"])
	if err != nil {
		return nil, err
	}
	// Insert graph rows in foreign-key order. The archived stub has no graph rows,
	// so an ID conflict signals external corruption and must stop the restore.
	for _, table := range []string{"exploration_nodes", "exploration_edges", "attack_path_edges", "exploration_anchors", "task_constraints", "activity"} {
		if err := insertArchiveRows(tx, table, remappedTables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	// Archives can predate migration 0016. Repair the graph and its digests
	// before any restored node becomes visible to readers.
	if _, err := tx.Exec(`SELECT repair_legacy_fact_captures($1)`, expID); err != nil {
		return nil, fmt.Errorf("restore fact provenance: %w", err)
	}
	if warning, err := restoreTaskRelations(tx, taskID, remappedTables["task_relations"]); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	for _, table := range []string{"side_question_sessions", "side_question_requests"} {
		if err := insertArchiveRows(tx, table, remappedTables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	if warning, err := restoreTaskScopes(tx, snapshot, remappedTables["task_scope"]); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if warning, err := restoreTaskLLMProfiles(tx, taskID, remappedTables["task_llm_profiles"]); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	for _, table := range []string{"task_asset_links", "findings"} {
		if err := insertArchiveRows(tx, table, remappedTables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	if err := restoreFindingTrafficTx(tx, snapshot, snapshots); err != nil {
		return nil, fmt.Errorf("restore finding traffic: %w", err)
	}
	historyWarnings, err := restoreArchiveFindingHistory(tx, snapshot, remappedTables)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, historyWarnings...)
	if streamedLLMRecords != "" {
		count, err := insertArchiveJSONSequenceRows(tx, "llm_records", taskID, llmRecords)
		if err != nil {
			return nil, fmt.Errorf("restore llm_records: %w", err)
		}
		if expected := snapshot.DataCounts["llm_records"]; count != expected {
			return nil, fmt.Errorf("restore llm_records: row count %d does not match manifest %d", count, expected)
		}
	} else if want := snapshot.DataCounts["llm_records"]; want > 0 {
		res, err := tx.Exec(`INSERT INTO llm_records
SELECT * FROM json_populate_recordset(NULL::llm_records,$1::json) WHERE task_id=$2`,
			string(remappedTables["llm_records"]), strconv.FormatInt(taskID, 10))
		if err != nil {
			return nil, fmt.Errorf("restore llm_records: %w", err)
		}
		if err := verifyArchiveInsertCount(res, "llm_records", want); err != nil {
			return nil, err
		}
	}
	if err := restoreArchiveUsage(tx, snapshot); err != nil {
		return nil, err
	}
	if err := restoreInterceptRows(tx, remappedTables["intercept_pending"]); err != nil {
		return nil, err
	}
	warningsRaw, _ := json.Marshal(warnings)
	if _, err := tx.Exec(`UPDATE task_archives SET warnings=$2,phase='database_restored',progress=85,error='' WHERE id=$1`, archiveID, string(warningsRaw)); err != nil {
		return nil, err
	}
	return warnings, d.confirmArchiveCommit(tx.Commit(), archiveID, taskID, Restoring, "", "")
}

func restoreExplorationStub(tx *sql.Tx, raw json.RawMessage, expID int64) error {
	_, err := tx.Exec(`UPDATE explorations current SET
 description=archived.description,goal=archived.goal,status=archived.status,
 created_at=archived.created_at,updated_at=archived.updated_at
FROM json_populate_record(NULL::explorations,$2::json) archived
WHERE current.id=$1 AND archived.id=$1`, expID, string(firstArchiveRow(raw)))
	return err
}

func restoreTaskStub(tx *sql.Tx, row map[string]any, taskID, remaining int64) error {
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE tasks current SET
 name=archived.name,category_id=archived.category_id,description=archived.description,goal=archived.goal,
 status=archived.status,paused=(archived.paused OR archived.status NOT IN ('done','failed','timeout')),
 queued=false,queued_at=NULL,queue_mode='',
 initialization_pending=CASE WHEN current.initialization_pending OR archived.initialization_pending THEN true
                             ELSE COALESCE(current.initialization_pending,archived.initialization_pending) END,
 llm_profile_id=archived.llm_profile_id,active_llm_profile_id=archived.active_llm_profile_id,
 llm_chain_revision=GREATEST(current.llm_chain_revision,archived.llm_chain_revision)+1,
 company_id=archived.company_id,parent_ref=archived.parent_ref,
 timeout_seconds=archived.timeout_seconds,plan_heartbeat_seconds=archived.plan_heartbeat_seconds,
 coverage_enabled=archived.coverage_enabled,pinned_at=archived.pinned_at,first_run_at=archived.first_run_at,
 engagement_mode=COALESCE(NULLIF(archived.engagement_mode,''), 'hunt'),
 seed_finding_ids=COALESCE(archived.seed_finding_ids, '[]'::jsonb),
 deadline_at=CASE WHEN archived.paused AND $3>0 THEN now()+make_interval(secs=>$3::double precision)
                  ELSE archived.deadline_at END,
 deleted_at=NULL,archived_at=NULL,completed_at=archived.completed_at,
 created_at=archived.created_at,updated_at=archived.updated_at
FROM json_populate_record(NULL::tasks,$2::json) archived
WHERE current.id=$1 AND archived.id=$1`, taskID, string(raw), remaining)
	return err
}

func firstArchiveRow(raw json.RawMessage) json.RawMessage {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return json.RawMessage("{}")
	}
	return rows[0]
}

func decodeArchiveRows(raw json.RawMessage) ([]map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var rows []map[string]any
	if err := decoder.Decode(&rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func rowExists(tx *sql.Tx, table string, id int64) bool {
	if table != "task_categories" && table != "llm_profiles" && table != "companies" && table != "asset_collections" && table != "tasks" && table != "assets" {
		return false
	}
	var exists bool
	_ = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM `+table+` WHERE id=$1)`, id).Scan(&exists)
	return exists
}

// archiveDefaults are the columns that did not exist when older archives were
// written. json_populate_recordset inserts NULL for an absent key, bypassing the
// SQL default, and a NOT NULL column then rejects the whole restore.
var archiveDefaults = map[string]map[string]string{
	"tasks":                  {"pause_cause": `""`},
	"tool_usage":             {"is_error": "false"},
	"side_question_sessions": {"memory": `{}`},
	"side_question_requests": {"context_info": `{}`},
	"findings": {
		"poe_level":            `0`,
		"verification_status":  `"unverified"`,
		"verification_note":    `""`,
		"counterevidence":      `""`,
		"confidence_rationale": `""`,
		"report_state":         `"none"`,
		"finding_category":     `""`,
		"intel_meta":           `{}`,
		"funnel_stage":         `0`,
		"funnel_verdict":       `"unverified"`,
		"funnel_reason":        `""`,
		"verifier_key":         `""`,
		"value_tier":           `""`,
		"result_kind":          `""`,
		"result_key":           `""`,
		"result_meta":          `{}`,
		"result_note":          `""`,
		"result_tags":          `[]`,
		"result_marked_by":     `""`,
		"qualification":        `"unverified"`,
		"qualification_reason": `""`,
		"qualification_detail": `{}`,
		"occurrence_count":     `1`,
		"sources":              `[]`,
	},
}

// fillArchiveDefaults restores the default of a column an older archive
// predates, so a restore keeps working across schema additions.
func fillArchiveDefaults(table string, raw json.RawMessage) (json.RawMessage, error) {
	defaults, ok := archiveDefaults[table]
	if !ok || len(raw) == 0 {
		return raw, nil
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		for field, def := range defaults {
			if len(row[field]) == 0 || string(row[field]) == "null" {
				row[field] = json.RawMessage(def)
			}
		}
	}
	return json.Marshal(rows)
}

// Recheck the owner as decoded by PostgreSQL. JSON field matching can differ
// from the Go control check. Reject the whole restore on any filtered row.
func verifyArchiveInsertCount(res sql.Result, table string, want int64) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != want {
		return fmt.Errorf("%w: inconsistent %s owner or count", ErrTaskArchiveFormatMismatch, table)
	}
	return nil
}

func restoreArchiveUsage(tx *sql.Tx, snapshot *TaskArchiveSnapshot) error {
	for _, table := range []struct {
		name, predicate string
		task            any
	}{
		{"llm_usage", archiveLLMUsageOwner, strconv.FormatInt(snapshot.TaskID, 10)},
		{"skill_usage", archiveUsageOwner, snapshot.TaskID},
		{"tool_usage", archiveUsageOwner, snapshot.TaskID},
	} {
		want := snapshot.DataCounts[table.name]
		if want == 0 {
			continue
		}
		raw, err := fillArchiveDefaults(table.name, snapshot.Tables[table.name])
		if err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO `+table.name+` SELECT * FROM json_populate_recordset(NULL::`+table.name+`,$3::json)
WHERE `+table.predicate, table.task, snapshot.ExplorationID, string(raw))
		if err != nil {
			return fmt.Errorf("restore %s: %w", table.name, err)
		}
		if err := verifyArchiveInsertCount(res, table.name, want); err != nil {
			return err
		}
	}
	return nil
}

func insertArchiveRows(tx *sql.Tx, table string, raw json.RawMessage) error {
	raw, err := fillArchiveDefaults(table, raw)
	if err != nil {
		return err
	}
	allowed := map[string]bool{
		"exploration_nodes": true, "exploration_edges": true, "attack_path_edges": true, "exploration_anchors": true,
		"task_constraints": true, "activity": true, "task_asset_links": true, "findings": true,
		"finding_retests": true, "verification_runs": true, "action_reports": true,
		"side_question_sessions": true, "side_question_requests": true,
	}
	if !allowed[table] {
		return fmt.Errorf("archive restore table %q is not allowed", table)
	}
	if rawRowCount(raw) == 0 {
		return nil
	}
	_, err = tx.Exec(`INSERT INTO `+table+` SELECT * FROM json_populate_recordset(NULL::`+table+`,$1::json)`, string(raw))
	return err
}

func insertArchiveJSONSequenceRows(tx *sql.Tx, table string, taskID int64, reader io.Reader) (int64, error) {
	if table != "llm_records" {
		return 0, fmt.Errorf("archive streamed restore table %q is not allowed", table)
	}
	statement, err := tx.Prepare(`INSERT INTO llm_records
SELECT * FROM json_populate_record(NULL::llm_records,$1::json) WHERE task_id=$2`)
	if err != nil {
		return 0, err
	}
	defer statement.Close()
	decoder := json.NewDecoder(reader)
	owner := strconv.FormatInt(taskID, 10)
	var count int64
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return 0, err
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return 0, errors.New("streamed archive row must be a JSON object")
		}
		var row struct {
			TaskID string `json:"task_id"`
		}
		if json.Unmarshal(trimmed, &row) != nil || row.TaskID != owner {
			return 0, fmt.Errorf("%w: streamed record belongs to another task", ErrTaskArchiveFormatMismatch)
		}
		res, err := statement.Exec(string(trimmed), owner)
		if err != nil {
			return 0, err
		}
		if err := verifyArchiveInsertCount(res, "llm_records", 1); err != nil {
			return 0, err
		}
		count++
	}
	return count, nil
}

func restoreArchiveAssets(tx *sql.Tx, taskID int64, raw json.RawMessage) (map[int64]int64, []string, error) {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, nil, err
	}
	mapping := make(map[int64]int64, len(rows))
	warnings := []string{}
	for _, row := range rows {
		oldID, ok := jsonInt64(row["id"])
		if !ok || oldID <= 0 {
			return nil, nil, errors.New("archived asset has invalid id")
		}
		if companyID, ok := jsonInt64(row["company_id"]); ok && companyID > 0 && !rowExists(tx, "companies", companyID) {
			row["company_id"] = nil
			row["company_source"] = "explicit"
			warnings = append(warnings, fmt.Sprintf("asset %d's company %d has been deleted; restored as unaffiliated", oldID, companyID))
		}
		// Archives taken before normalizeURL stripped userinfo can hold
		// http://user:pass@host URLs. Normalise like the live upserts so the
		// restore neither stores the credential nor misses the clean row.
		if typeName, _ := row["type"].(string); typeName == "service" || typeName == "endpoint" {
			if rawURL, ok := row["url"].(string); ok {
				row["url"] = normalizeURL(rawURL)
			}
		}
		// An anchor, finding or report can cite a global asset without
		// assigning it to the task. Only restore the original task's own
		// membership. Other tasks' historical assignments may be revoked.
		owned := false
		if values, ok := row["task_ids"].([]any); ok {
			for _, value := range values {
				if owner, ok := jsonInt64(value); ok && owner == taskID {
					owned = true
					break
				}
			}
		}
		if existing, found, err := findArchiveAssetNaturalID(tx, row); err != nil {
			return nil, nil, err
		} else if found {
			mapping[oldID] = existing
			if owned {
				if _, err := tx.Exec(`UPDATE assets SET task_ids=array_append(task_ids,$1)
					WHERE id=$2 AND NOT $1=ANY(task_ids)`, taskID, existing); err != nil {
					return nil, nil, err
				}
			}
			continue
		}
		candidate := oldID
		if rowExists(tx, "assets", oldID) {
			if err := tx.QueryRow(`SELECT nextval(pg_get_serial_sequence('assets','id'))`).Scan(&candidate); err != nil {
				return nil, nil, err
			}
			row["id"] = candidate
			warnings = append(warnings, fmt.Sprintf("asset ID %d is already taken; restored as %d", oldID, candidate))
		}
		row["task_ids"] = []int64{}
		if owned {
			row["task_ids"] = []int64{taskID}
		}
		if companyID, ok := jsonInt64(row["company_id"]); ok && companyID > 0 {
			row["company_id"] = nil
			row["company_source"] = "explicit"
			warnings = append(warnings, fmt.Sprintf("asset %d was removed while archived, its previous company was not reassigned", oldID))
		}
		assetRaw, _ := json.Marshal(row)
		res, err := tx.Exec(`INSERT INTO assets SELECT * FROM json_populate_record(NULL::assets,$1::json) ON CONFLICT DO NOTHING`, string(assetRaw))
		if err != nil {
			return nil, nil, err
		}
		inserted, _ := res.RowsAffected()
		if inserted == 0 {
			existing, found, findErr := findArchiveAssetNaturalID(tx, row)
			if findErr != nil || !found {
				return nil, nil, errors.Join(findErr, fmt.Errorf("could not restore asset %d", oldID))
			}
			candidate = existing
			if owned {
				if _, err := tx.Exec(`UPDATE assets SET task_ids=array_append(task_ids,$1)
					WHERE id=$2 AND NOT $1=ANY(task_ids)`, taskID, existing); err != nil {
					return nil, nil, err
				}
			}
		}
		mapping[oldID] = candidate
	}
	return mapping, warnings, nil
}

func findArchiveAssetNaturalID(tx *sql.Tx, row map[string]any) (int64, bool, error) {
	typeName, _ := row["type"].(string)
	stringValue := func(key string) string {
		value, _ := row[key].(string)
		return value
	}
	var query string
	var args []any
	switch typeName {
	case "root_domain":
		query, args = `SELECT id FROM assets WHERE type='root_domain' AND domain=$1`, []any{stringValue("domain")}
	case "ip":
		query, args = `SELECT id FROM assets WHERE type='ip' AND ip=$1`, []any{stringValue("ip")}
	case "subdomain":
		query, args = `SELECT id FROM assets WHERE type='subdomain' AND domain=$1 AND COALESCE(record_type,'')=$2`, []any{stringValue("domain"), stringValue("record_type")}
	case "app":
		if bundle := stringValue("bundle_id"); bundle != "" {
			query, args = `SELECT id FROM assets WHERE type='app' AND bundle_id=$1`, []any{bundle}
		} else {
			query, args = `SELECT id FROM assets WHERE type='app' AND bundle_id IS NULL AND app_name=$1`, []any{stringValue("app_name")}
		}
	case "service":
		if stringValue("service_type") == "http" {
			query, args = `SELECT id FROM assets WHERE type='service' AND service_type='http' AND url=$1`, []any{stringValue("url")}
		} else {
			port, _ := jsonInt64(row["port"])
			query, args = `SELECT id FROM assets WHERE type='service' AND service_type='other' AND COALESCE(domain,'')=$1 AND COALESCE(ip,'')=$2 AND port=$3 AND service_name=$4`, []any{stringValue("domain"), stringValue("ip"), port, stringValue("service_name")}
		}
	case "endpoint":
		query, args = `SELECT id FROM assets WHERE type='endpoint' AND url=$1 AND method=$2`, []any{stringValue("url"), stringValue("method")}
	default:
		return 0, false, fmt.Errorf("unsupported archived asset type %q", typeName)
	}
	var id int64
	err := tx.QueryRow(query+" FOR UPDATE", args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

func remapArchiveAssetReferences(tables map[string]json.RawMessage, mapping map[int64]int64) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(tables))
	maps.Copy(out, tables)
	for _, table := range []string{"exploration_anchors", "task_asset_links"} {
		rows, err := decodeArchiveRows(tables[table])
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if old, ok := jsonInt64(row["asset_id"]); ok {
				if replacement, exists := mapping[old]; exists {
					row["asset_id"] = replacement
				}
			}
		}
		out[table], _ = json.Marshal(rows)
	}
	for _, table := range []string{"exploration_nodes", "findings", "action_reports"} {
		rows, err := decodeArchiveRows(tables[table])
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			key := "asset_ids"
			container := row
			if table == "exploration_nodes" {
				payload, ok := row["payload"].(map[string]any)
				if !ok {
					continue
				}
				container = payload
			}
			if values, ok := container[key].([]any); ok {
				for i, value := range values {
					if old, ok := jsonInt64(value); ok {
						if replacement, exists := mapping[old]; exists {
							values[i] = replacement
						}
					}
				}
				container[key] = values
			}
		}
		out[table], _ = json.Marshal(rows)
	}
	return out, nil
}

func restoreTaskRelations(tx *sql.Tx, taskID int64, raw json.RawMessage) ([]string, error) {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	for _, row := range rows {
		sourceID, ok := jsonInt64(row["source_task_id"])
		if !ok || !liveTaskExists(tx, sourceID) {
			warnings = append(warnings, fmt.Sprintf("source task %d is unavailable; inheritance skipped", sourceID))
			continue
		}
		created, _ := row["created_at"].(string)
		if _, err := tx.Exec(`INSERT INTO task_relations(task_id,source_task_id,created_at) VALUES($1,$2,COALESCE($3::timestamptz,now())) ON CONFLICT DO NOTHING`, taskID, sourceID, nilIfEmptyString(created)); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

func restoreTaskScopes(tx *sql.Tx, snapshot *TaskArchiveSnapshot, raw json.RawMessage) ([]string, error) {
	if snapshot.FormatVersion >= TaskArchiveHistoryVersion {
		// V4 retains the original rows. A missing row means its grant was
		// revoked or its owner was removed. Never reinsert it from a package.
		var changed bool
		err := tx.QueryRow(`SELECT COALESCE(jsonb_agg(to_jsonb(s) ORDER BY s.id),'[]'::jsonb)<>$2::jsonb
			FROM task_scope s WHERE s.task_id=$1`, snapshot.TaskID, string(raw)).Scan(&changed)
		if err != nil {
			return nil, err
		}
		if changed {
			return []string{"task scope changed while archived, current scope retained without replaying old approvals"}, nil
		}
		return nil, nil
	}
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	// Legacy compaction could leave frozen addresses without their grants.
	// A future approval snapshots the then-current inventory, so old orphaned
	// entries must not survive to widen that later approval.
	res, err := tx.Exec(`DELETE FROM task_scope_egress e WHERE task_id=$1 AND NOT EXISTS(
		SELECT 1 FROM task_scope s WHERE s.task_id=e.task_id AND s.approved_by_operator AND NOT s.expanded
		AND ((s.kind='company' AND s.company_id=e.company_id)
		  OR (s.kind='collection' AND s.collection_id=e.collection_id)))`, snapshot.TaskID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n > 0 {
		warnings = append(warnings, fmt.Sprintf("%d legacy frozen scope entries lost their approval and were retired", n))
	}
	// Retain the original row for the audit. A live stripped grant and an
	// ordinary agent proposal can have identical expanded/approval flags.
	type legacyScope struct {
		ID       int64          `json:"scope_id"`
		Original map[string]any `json:"original"`
		Review   bool           `json:"review"`
		Expanded bool           `json:"expanded"`
	}
	kept := make([]legacyScope, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		owner, _ := jsonInt64(row["task_id"])
		id, ok := jsonInt64(row["id"])
		if owner != snapshot.TaskID || !ok || id <= 0 || seen[id] {
			return nil, fmt.Errorf("%w: invalid or duplicate scope identity", ErrTaskArchiveFormatMismatch)
		}
		seen[id] = true
		if companyID, ok := jsonInt64(row["company_id"]); ok && companyID > 0 && !rowExists(tx, "companies", companyID) {
			warnings = append(warnings, fmt.Sprintf("company %d has been deleted; associated scope skipped", companyID))
			continue
		}
		if collectionID, ok := jsonInt64(row["collection_id"]); ok && collectionID > 0 && !rowExists(tx, "asset_collections", collectionID) {
			warnings = append(warnings, fmt.Sprintf("collection %d has been deleted; associated scope skipped", collectionID))
			continue
		}
		// Before 0023 the manual source was the only marker. An explicit
		// false always wins, including for withdrawn manual approvals.
		approved, recorded := row["approved_by_operator"]
		manual := row["source"] == "manual"
		kept = append(kept, legacyScope{
			ID: id, Original: row, Review: approved == true || !recorded && manual,
			Expanded: approved == true || manual || row["expanded"] == true,
		})
	}
	if len(kept) == 0 {
		return warnings, nil
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	// A live scope or an existing decision supersedes the package. Register
	// only rows inserted by this statement. No frozen member is reconstructed.
	res, err = tx.Exec(`WITH old_scope AS (
 SELECT * FROM jsonb_to_recordset($1::jsonb)
 AS s(scope_id bigint, original jsonb, review boolean, expanded boolean)
), inserted AS (
 INSERT INTO task_scope SELECT live.* FROM old_scope s
 CROSS JOIN LATERAL jsonb_populate_record(NULL::task_scope, s.original ||
   jsonb_build_object('approved_by_operator',false,'expanded',s.expanded)) live
 WHERE NOT EXISTS (SELECT 1 FROM sandbox_scope_reviews r WHERE r.task_id=live.task_id AND r.scope_id=live.id)
 ON CONFLICT DO NOTHING RETURNING id,task_id,kind
)
INSERT INTO sandbox_scope_reviews(task_id,scope_id,hint,original)
 SELECT i.task_id,i.id,'legacy_archive',s.original
 FROM inserted i JOIN old_scope s ON s.scope_id=i.id
 WHERE s.review AND i.kind IN ('root_domain','subdomain','ip','cidr','company','collection')`, string(encoded))
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n != 0 {
		warnings = append(warnings, fmt.Sprintf("%d legacy scope approvals require operator review before reuse", n))
	}
	return warnings, nil
}

func restoreTaskLLMProfiles(tx *sql.Tx, taskID int64, raw json.RawMessage) ([]string, error) {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	position := 0
	for _, row := range rows {
		if owner, ok := jsonInt64(row["task_id"]); !ok || owner != taskID {
			return nil, fmt.Errorf("%w: profile chain belongs to another task", ErrTaskArchiveFormatMismatch)
		}
		profileID, ok := jsonInt64(row["profile_id"])
		if !ok || !rowExists(tx, "llm_profiles", profileID) {
			warnings = append(warnings, fmt.Sprintf("LLM profile %d has been deleted; chain entry skipped", profileID))
			continue
		}
		status, _ := row["status"].(string)
		lastError, _ := row["last_error"].(string)
		exhaustedAt, _ := row["exhausted_at"].(string)
		createdAt, _ := row["created_at"].(string)
		updatedAt, _ := row["updated_at"].(string)
		if _, err := tx.Exec(`INSERT INTO task_llm_profiles(task_id,profile_id,position,status,last_error,exhausted_at,created_at,updated_at)
	VALUES($1,$2,$3,$4,NULLIF($5,''),$6::timestamptz,COALESCE($7::timestamptz,now()),COALESCE($8::timestamptz,now()))`, taskID, profileID, position, status, lastError,
			nilIfEmptyString(exhaustedAt), nilIfEmptyString(createdAt), nilIfEmptyString(updatedAt)); err != nil {
			return nil, err
		}
		position++
	}
	return warnings, nil
}

func restoreInterceptRows(tx *sql.Tx, raw json.RawMessage) error {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return err
	}
	for _, row := range rows {
		// Archives predating approval snapshots lack this NOT NULL column.
		if source, _ := row["decision_source"].(string); source == "" {
			source = "unknown"
			if row["rule_id"] != nil {
				source = "rule"
			} else if reason, _ := row["reason"].(string); isModelReason(reason) {
				source = "model"
			}
			row["decision_source"] = source
		}
		// Archives predating decided_by lack this NOT NULL column too.
		if row["decided_by"] == nil {
			row["decided_by"] = ""
		}
		if status, _ := row["status"].(string); status == "pending" {
			row["status"] = "timeout"
			row["decided_by"] = "system"
			row["reason"] = "approval timed out while the task was archived"
			row["decided_at"] = time.Now().UTC()
			if audit, ok := row["audit"].(map[string]any); ok {
				audit["effective_action"] = "deny"
				audit["decision_reason"] = "approval timed out while the task was archived"
				audit["execution_status"] = "not_executed"
			}
		} else if audit, ok := row["audit"].(map[string]any); ok && audit["execution_status"] == "awaiting_result" {
			// An archived run cannot resume its former result callback.
			audit["execution_status"] = "unknown"
		}
	}
	if len(rows) == 0 {
		return nil
	}
	encoded, _ := json.Marshal(rows)
	_, err = tx.Exec(`INSERT INTO intercept_pending SELECT * FROM json_populate_recordset(NULL::intercept_pending,$1::json)`, string(encoded))
	return err
}

func liveTaskExists(tx *sql.Tx, id int64) bool {
	var exists bool
	_ = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM tasks WHERE id=$1 AND deleted_at IS NULL)`, id).Scan(&exists)
	return exists
}

func nilIfEmptyString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

// CompleteTaskArchiveRestore removes compact metadata after every external
// component has been verified and the package has been consumed.
func (d *DB) CompleteTaskArchiveRestore(archiveID int64) error {
	res, err := d.execDispatch(`DELETE FROM task_archives archive USING tasks task
WHERE archive.id=$1 AND archive.task_id=task.id AND task.deleted_at IS NULL AND task.archived_at IS NULL
AND archive.archived_at IS NOT NULL AND archive.state='restoring'`, archiveID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrTaskArchiveState
	}
	return nil
}

// DeleteTaskArchiveStub permanently removes the cold task after its package has
// been staged for deletion. Dependency protection is rechecked transactionally.
func (d *DB) DeleteTaskArchiveStub(archiveID int64) error {
	tx, err := d.beginDispatchTx(context.Background())
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	var taskID, expID int64
	var state string
	if err := tx.QueryRow(`SELECT archive.task_id,task.exploration_id,archive.state
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id
WHERE archive.id=$1 FOR UPDATE OF archive,task`, archiveID).Scan(&taskID, &expID, &state); err != nil {
		return err
	}
	if state != Deleting {
		return ErrTaskArchiveState
	}
	var dependent int64
	err = tx.QueryRow(`SELECT task_id FROM task_archives WHERE id<>$1 AND $2=ANY(source_task_ids) LIMIT 1`, archiveID, taskID).Scan(&dependent)
	if err == nil {
		return fmt.Errorf("%w: task %d", ErrTaskArchiveDeleteBlocked, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// As in DeleteTaskCascadePrepared: pins stay as revoked history.
	if err := revokeTaskPins(tx, taskID); err != nil {
		return err
	}
	if err := settleTaskTargetRequests(tx, taskID); err != nil {
		return err
	}
	if err := holdArchivedNotifications(tx, taskID); err != nil {
		return err
	}
	result, err := tx.Exec(`DELETE FROM tasks WHERE id=$1 AND archived_at IS NOT NULL AND deleted_at IS NOT NULL`, taskID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrTaskArchiveState
	}
	if _, err := tx.Exec(`DELETE FROM explorations WHERE id=$1`, expID); err != nil {
		return err
	}
	return tx.Commit()
}

// ArchivedAggregateStats returns compact summaries used by global dashboards so
// cold data does not disappear from historical totals.
func (d *DB) ArchivedAggregateStats() ([]json.RawMessage, error) {
	rows, err := d.Query(`SELECT archive.aggregate_stats
FROM task_archives archive
JOIN tasks task ON task.id=archive.task_id
WHERE task.archived_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var raw json.RawMessage
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}
