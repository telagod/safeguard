package db

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func archiveHistoryTask(t *testing.T) (*DB, *Task, int64) {
	t.Helper()
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := d.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTask("archive history", "synthetic fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM action_reports WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM capability_handles WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM task_archives WHERE task_id=$1`, task.ID)
		_, _ = d.DeleteFindingsByTask(task.ID)
		_ = d.DeleteTask(task.ID)
	})
	f, err := d.Exploration(task.ExplorationID).RecordFinding(t.Context(), RecordFindingInput{
		TaskID: task.ID, ExplorationID: task.ExplorationID, Summary: "sample", Severity: "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	return d, task, f.FindingID
}

func archiveHistoryClaim(t *testing.T, d *DB, taskID int64) int64 {
	t.Helper()
	job, err := d.QueueTaskArchive(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if claim, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claim == nil || claim.ID != job.ID {
		t.Fatalf("claim archive: %v", err)
	}
	return job.ID
}

func archiveHistoryRestore(t *testing.T, d *DB, jobID int64, snapshot *TaskArchiveSnapshot) []string {
	t.Helper()
	if _, err := d.QueueTaskArchiveRestore(jobID); err != nil {
		t.Fatal(err)
	}
	if claim, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claim == nil || claim.ID != jobID {
		t.Fatalf("claim restore: %v", err)
	}
	warnings, err := d.RestoreTaskArchive(jobID, snapshot, 0)
	if err != nil {
		t.Fatal(err)
	}
	return warnings
}

func TestTaskArchiveFindingHistoryRoundTrip(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	var convID, controlID int64
	if err := d.QueryRow(`INSERT INTO conversations(agent_key,finding_id,title) VALUES('fixture',$1,'global title') RETURNING id`, fid).Scan(&convID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM conversations WHERE id=$1`, convID) })
	if _, err := d.Exec(`INSERT INTO finding_retests(finding_id,conversation_id,status,verdict,notes,snapshot,evidence,finished_at) VALUES
 ($1,$2,'completed','reproduced','one','{"revision":1}','first',now()),
 ($1,NULL,'failed','inconclusive','two','{"revision":2}','second',now())`, fid, convID); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO capability_handles(task_id,source_finding_id,kind,label) VALUES($1,$2,'other','global label')`,
		`INSERT INTO verification_runs(task_id,finding_id,verifier_key,verdict,reason,metadata) VALUES($1,$2,'fixture','confirmed','synthetic','{"demo":true}')`,
		`INSERT INTO action_reports(task_id,finding_id,title,body_md,status,revision,history) VALUES($1,$2,'linked','body <&>','final',2,'[{"body":"v1"}]')`,
	} {
		if _, err := d.Exec(statement, task.ID, fid); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.QueryRow(`INSERT INTO action_reports(task_id,title) VALUES($1,'control') RETURNING id`, task.ID).Scan(&controlID); err != nil {
		t.Fatal(err)
	}
	assetID, err := d.Assets().UpsertRootDomain(UpsertRootDomainReq{Domain: fmt.Sprintf("archive-retained-%d.example", task.ID), TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID) })
	jobID := archiveHistoryClaim(t, d, task.ID)
	snap, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for table, count := range map[string]int64{
		"findings": 1, "finding_retests": 2, "verification_runs": 1, "action_reports": 1,
		"conversation_links": 1, "capability_handle_links": 1,
	} {
		if snap.DataCounts[table] != count {
			t.Fatalf("%s count %d", table, snap.DataCounts[table])
		}
	}
	raw, err := json.Marshal(snap)
	if err != nil || bytes.Contains(raw, []byte("global title")) || bytes.Contains(raw, []byte("global label")) || bytes.Contains(raw, []byte("secret_plain")) {
		t.Fatalf("unexpected global data in archive, err=%v", err)
	}
	var manifest TaskArchiveSnapshot
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(jobID, &manifest, "fixture.tar.zst", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := d.QueryRow(`SELECT
 NOT EXISTS(SELECT 1 FROM findings WHERE id=$1)
 AND EXISTS(SELECT 1 FROM action_reports WHERE id=$2 AND finding_id IS NULL)
 AND EXISTS(SELECT 1 FROM asset_drift_events WHERE asset_id=$3)
 AND EXISTS(SELECT 1 FROM capability_handles WHERE task_id=$4 AND source_finding_id IS NULL)
 AND EXISTS(SELECT 1 FROM conversations WHERE id=$5 AND finding_id IS NULL)`, fid, controlID, assetID, task.ID, convID).Scan(&ok); err != nil || !ok {
		t.Fatalf("incorrect hot data after archive: %v", err)
	}
	if warnings := archiveHistoryRestore(t, d, jobID, &manifest); len(warnings) > 0 {
		t.Fatal(warnings)
	}
	restored, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range archiveFindingQueries {
		// Full rows include ids, relationships, bodies, revisions and timestamps.
		if !bytes.Equal(snap.Tables[q.name], restored.Tables[q.name]) {
			t.Errorf("changed %s after round trip", q.name)
		}
	}
	var reports int
	if err := d.QueryRow(`SELECT count(*) FROM action_reports WHERE task_id=$1`, task.ID).Scan(&reports); err != nil || reports != 2 {
		t.Fatalf("reports=%d, err=%v", reports, err)
	}
}

func TestTaskArchiveFindingHistoryRejectsDriftAndUnknownDependencies(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	if _, err := d.Exec(`INSERT INTO finding_retests(finding_id,snapshot) VALUES($1,'{}')`, fid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SnapshotTaskArchive(task.ID); err == nil || !strings.Contains(err.Error(), "active") {
		t.Fatalf("active retest: %v", err)
	}
	if _, err := d.Exec(`UPDATE finding_retests SET status='stopped' WHERE finding_id=$1`, fid); err != nil {
		t.Fatal(err)
	}
	jobID := archiveHistoryClaim(t, d, task.ID)
	snap, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE finding_retests SET notes='edited after export' WHERE finding_id=$1`, fid); err != nil {
		t.Fatal(err)
	}
	checkRejected := func() {
		t.Helper()
		if err := d.CompleteTaskArchive(jobID, snap, "fixture.tar.zst", "fixture", 1, 1); !errors.Is(err, ErrTaskArchiveState) {
			t.Fatalf("expected snapshot drift: %v", err)
		}
	}
	checkRejected()
	snap, err = d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO action_reports(task_id,finding_id,title) VALUES($1,$2,'late report')`, task.ID, fid); err != nil {
		t.Fatal(err)
	}
	checkRejected()
	var live int
	if err := d.QueryRow(`SELECT count(*) FROM action_reports WHERE finding_id=$1`, fid).Scan(&live); err != nil || live != 1 {
		t.Fatalf("lost report after rejected archive: %v", err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE archive_unregistered_history(finding_id bigint REFERENCES findings(id) ON DELETE CASCADE)`); err != nil {
		t.Fatal(err)
	}
	if err := checkArchiveFindingDependencies(tx); err == nil || !strings.Contains(err.Error(), "archive_unregistered_history") {
		t.Fatalf("unknown dependency: %v", err)
	}
}

func TestTaskArchiveFindingHistoryLegacyWarning(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	jobID := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(jobID, snapshot, "fixture.tar.zst", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	delete(snapshot.Tables, "verification_runs")
	if err := ValidateArchiveFindingHistory(snapshot); !errors.Is(err, ErrTaskArchiveFormatMismatch) {
		t.Fatalf("incomplete current package: %v", err)
	}
	snapshot.FormatVersion = 3
	if warnings := archiveHistoryRestore(t, d, jobID, snapshot); !strings.Contains(strings.Join(warnings, " "), "did not include") {
		t.Fatalf("legacy history warning missing: %v", warnings)
	}
}

func TestTaskArchiveFindingHistoryRespectsDeletedAndReassignedObjects(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	var convID, handleID, newFindingID int64
	if err := d.QueryRow(`INSERT INTO conversations(agent_key,finding_id) VALUES('fixture',$1) RETURNING id`, fid).Scan(&convID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM conversations WHERE id=$1`, convID) })
	if _, err := d.Exec(`INSERT INTO finding_retests(finding_id,conversation_id,status,snapshot) VALUES($1,$2,'completed','{}')`, fid, convID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO capability_handles(task_id,source_finding_id,kind) VALUES($1,$2,'other') RETURNING id`, task.ID, fid).Scan(&handleID); err != nil {
		t.Fatal(err)
	}
	jobID := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(jobID, snapshot, "fixture.tar.zst", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM conversations WHERE id=$1`, convID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO findings(summary) VALUES('independent record') RETURNING id`).Scan(&newFindingID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteFinding(newFindingID) })
	if _, err := d.Exec(`UPDATE capability_handles SET source_finding_id=$1 WHERE id=$2`, newFindingID, handleID); err != nil {
		t.Fatal(err)
	}
	warnings := strings.Join(archiveHistoryRestore(t, d, jobID, snapshot), " ")
	if !strings.Contains(warnings, "conversation") || !strings.Contains(warnings, "capability") {
		t.Fatalf("missing warnings: %s", warnings)
	}
	var preserved bool
	if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM finding_retests WHERE finding_id=$1 AND conversation_id IS NULL)
 AND EXISTS(SELECT 1 FROM capability_handles WHERE id=$2 AND source_finding_id=$3)
 AND NOT EXISTS(SELECT 1 FROM conversations WHERE id=$4)`, fid, handleID, newFindingID, convID).Scan(&preserved); err != nil || !preserved {
		t.Fatal("overwrote a global object or lost the retest", err)
	}
}

func TestTaskArchiveFindingHistoryConflictingOwnership(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	other, err := d.CreateTask("other archive task", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(other.ID) })
	if _, err := d.Exec(`INSERT INTO action_reports(task_id,finding_id,title) VALUES($1,$2,'conflicting')`, other.ID, fid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SnapshotTaskArchive(task.ID); err == nil || !strings.Contains(err.Error(), "conflicting task ownership") {
		t.Fatalf("cross-task report accepted: %v", err)
	}
	if _, err := d.Exec(`UPDATE action_reports SET task_id=$1,poe_snapshot_ids='["missing"]' WHERE finding_id=$2`, task.ID, fid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SnapshotTaskArchive(task.ID); err == nil || !strings.Contains(err.Error(), "without a finding binding") {
		t.Fatalf("unbound evidence accepted: %v", err)
	}
}
