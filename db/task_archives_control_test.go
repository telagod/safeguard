package db

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/notify"
)

func TestTaskArchivePreservesRevisionsAndRejectsLateProof(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	store := d.Exploration(task.ExplorationID)
	goal, err := store.AddGoal(map[string]any{"text": "initial"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	factID := mustNode(t, store, KindFact, "proof")
	fact, err := store.GetNode(factID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CommitGoalProof(t.Context(), goal, 0, fact, nil, "original proof"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateGoalPayload(goal, "revision", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CommitGoalProof(t.Context(), goal, 1, fact, nil, "current proof"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET verification_source='report', verification_claim='fixture',
		verification_evidence_version=2,verification_revision=4,
		verification_history='[{"source":"report","claim":"fixture","evidence_version":2}]' WHERE id=$1`, fid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE tasks SET initialization_pending=true WHERE id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE exploration_edges SET proof_revoked_at=now() WHERE dst_id=$1 AND rel='proves'`, goal); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); !errors.Is(err, ErrTaskArchiveState) {
		t.Fatalf("late proof change ignored: %v", err)
	}
	snapshot, err = d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE tasks SET initialization_pending=false WHERE id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); !errors.Is(err, ErrTaskArchiveState) {
		t.Fatalf("changed initialization ignored: %v", err)
	}
	if _, err := d.Exec(`UPDATE tasks SET initialization_pending=true WHERE id=$1`, task.ID); err != nil {
		t.Fatal(err)
	}
	before, err := d.TaskWorkRevision(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err = d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	archiveHistoryRestore(t, d, job, snapshot)
	var ok bool
	if err := d.QueryRow(`SELECT t.paused AND NOT t.queued AND t.initialization_pending AND t.work_revision>$4
	AND n.goal_revision=1 AND n.goal_history#>>'{0,proofs,0,proof_reason}'='original proof'
	AND e.proof_reason='current proof' AND e.proof_goal_revision=1 AND e.proof_revoked_at IS NOT NULL
	AND f.verification_revision=4 AND f.verification_evidence_version=2 AND f.verification_source='report'
	AND f.verification_history#>>'{0,claim}'='fixture'
	FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id
	JOIN exploration_edges e ON e.dst_id=n.id JOIN findings f ON f.task_id=t.id
	WHERE t.id=$1 AND n.id=$2 AND f.id=$3`, task.ID, goal, fid, before).Scan(&ok); err != nil || !ok {
		t.Fatal("lost revision or revived proof", err)
	}
}

func TestTaskArchiveScopeRevocationAndLegacyCoverage(t *testing.T) {
	for _, version := range []int{3, TaskArchiveFormatVersion} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			d, task, _ := archiveHistoryTask(t)
			var collection, scope int64
			if err := d.QueryRow(`INSERT INTO asset_collections(name,nkey) VALUES('fixture',$1) RETURNING id`, fmt.Sprintf("archive-%d", task.ID)).Scan(&collection); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM asset_collections WHERE id=$1`, collection) })
			if err := d.QueryRow(`INSERT INTO task_scope(task_id,kind,collection_id,source,approved_by_operator)
				VALUES($1,'collection',$2,'manual',true) RETURNING id`, task.ID, collection).Scan(&scope); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Exec(`INSERT INTO task_scope_egress(task_id,kind,value,collection_id) VALUES($1,'domain','synthetic.invalid',$2)`, task.ID, collection); err != nil {
				t.Fatal(err)
			}
			job := archiveHistoryClaim(t, d, task.ID)
			snapshot, err := d.SnapshotTaskArchive(task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
				t.Fatal(err)
			}
			if version == 3 {
				// Legacy compaction removed the grant, leaving only the
				// frozen addresses (neither live nor safe to reactivate).
				if _, err := d.Exec(`DELETE FROM task_scope WHERE id=$1`, scope); err != nil {
					t.Fatal(err)
				}
			} else if removed, err := d.Assets().DeleteTaskScope(task.ID, scope); err != nil || !removed {
				t.Fatal("scope was not available for revocation", err)
			}
			snapshot.FormatVersion = version
			warnings := archiveHistoryRestore(t, d, job, snapshot)
			if !strings.Contains(strings.Join(warnings, " "), "scope") {
				t.Fatal("missing scope warning")
			}
			if frozen, err := d.CollectionEgressForTask(task.ID, collection); err != nil || len(frozen) > 0 {
				t.Fatal("old frozen addresses survived revocation", err)
			}
			var total, granted int
			if err := d.QueryRow(`SELECT count(*),count(*) FILTER(WHERE approved_by_operator) FROM task_scope WHERE task_id=$1`, task.ID).Scan(&total, &granted); err != nil || granted != 0 ||
				(version == 3 && total != 1) || (version == TaskArchiveFormatVersion && total != 0) {
				t.Fatalf("scope total=%d granted=%d err=%v", total, granted, err)
			}
		})
	}
}

func TestTaskArchiveHoldsOutstandingNotifications(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, fmt.Sprintf(`{"task_ids":[%d]}`, task.ID))
	event := func() int64 {
		return addTestEvent(t, d, notify.EventFindingCreated, fid, notify.Snapshot{TaskID: task.ID, Severity: "low"})
	}
	for range 4 {
		event()
	}
	if _, _, err := d.FanOutPendingEvents(t.Context(), 1000); err != nil {
		t.Fatal(err)
	}
	claim, err := d.ClaimRealtimeDeliveries(t.Context(), ch.ID, 3, time.Minute)
	if err != nil || len(claim) != 3 {
		t.Fatalf("claim count=%d, err=%v", len(claim), err)
	}
	if err := d.WithNotificationAudience(t.Context(), claim[:1], func(*NotificationChannel) int { return 1 }); err != nil {
		t.Fatal(err)
	}
	if err := d.FailUnsentNotifications(t.Context(), claim[1:2], "original failure"); err != nil {
		t.Fatal(err)
	}
	unassigned := event()
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	archiveHistoryRestore(t, d, job, snapshot)
	if _, _, err := d.FanOutPendingEvents(t.Context(), 1000); err != nil {
		t.Fatal(err)
	}
	if err := d.WithNotificationAudience(t.Context(), claim[2:], func(*NotificationChannel) int { t.Fatal("archived recipient reached"); return 1 }); !errors.Is(err, ErrNotificationClaimChanged) {
		t.Fatal("accepted stale receipt", err)
	}
	var ok bool
	if err := d.QueryRow(`SELECT
	count(*) FILTER (WHERE state='sent' AND NOT held)=1 AND
	count(*) FILTER (WHERE state='failed' AND held AND last_error='original failure')=1 AND
	count(*) FILTER (WHERE state='skipped' AND held)=2 AND
	NOT EXISTS (SELECT 1 FROM notification_deliveries WHERE event_id=$2) AND
	(SELECT fanned_out FROM notification_events WHERE id=$2)
	FROM notification_deliveries WHERE channel_id=$1`, ch.ID, unassigned).Scan(&ok); err != nil || !ok {
		t.Fatal("delivery history lost or replayed", err)
	}
}

func TestTaskArchiveConfirmCommitAfterLostAcknowledgement(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	id := archiveHistoryClaim(t, d, task.ID)
	lost := errors.New("synthetic acknowledgement loss")
	if err := d.confirmArchiveCommit(lost, id, task.ID, Archiving, "package", "digest"); err != lost {
		t.Fatalf("rollback not recognized: %v", err)
	}
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(id, snapshot, "package", "digest", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.confirmArchiveCommit(lost, id, task.ID, Archiving, "package", "digest"); err != nil {
		t.Fatalf("committed archive not recognized: %v", err)
	}
	if err := d.confirmArchiveCommit(lost, id, task.ID, Archiving, "package", "different"); !errors.Is(err, ErrTaskArchiveCommitUnknown) {
		t.Fatalf("digest conflict was treated as safe: %v", err)
	}
	archiveHistoryRestore(t, d, id, snapshot)
	if err := d.confirmArchiveCommit(lost, id, task.ID, Restoring, "", ""); err != nil {
		t.Fatalf("committed restore not recognized: %v", err)
	}
	if err := d.confirmArchiveCommit(lost, id, task.ID+1, Restoring, "", ""); !errors.Is(err, ErrTaskArchiveCommitUnknown) {
		t.Fatalf("different task accepted: %v", err)
	}
}

func TestTaskArchiveRejectsIncompleteLegacyAndDetachedVerification(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.FormatVersion = 3
	snapshot.DataCounts["findings"]++
	if err := ValidateArchiveFindingHistory(snapshot); !errors.Is(err, ErrTaskArchiveFormatMismatch) {
		t.Fatal("legacy finding count mismatch accepted", err)
	}
	snapshot.DataCounts["exploration_edges"]++
	if err := ValidateTaskArchiveControl(snapshot); !errors.Is(err, ErrTaskArchiveFormatMismatch) {
		t.Fatal("legacy graph count mismatch accepted", err)
	}
	if _, err := d.Exec(`UPDATE findings SET verification_history='[{"source":"report","snapshots":["orphan"]}]' WHERE id=$1`, fid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SnapshotTaskArchive(task.ID); err == nil || !strings.Contains(err.Error(), "verification history") {
		t.Fatal("detached verification evidence was accepted", err)
	}
}

func TestTaskArchiveAssetOwnership(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	other, err := d.CreateTask("other archive owner", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(other.ID)
		_ = d.DeleteTask(other.ID)
	})
	asset := func(name string, owner int64) int64 {
		t.Helper()
		id, err := d.Assets().UpsertRootDomain(UpsertRootDomainReq{
			Domain: fmt.Sprintf("%s-%d.invalid", name, task.ID), TaskID: owner,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id) })
		if _, err := d.Exec(`DELETE FROM asset_drift_events WHERE asset_id=$1`, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	global := asset("global", 0)
	owned := asset("owned", task.ID)
	shared := asset("shared", task.ID)
	if _, err := d.Exec(`UPDATE findings SET asset_ids=jsonb_build_array($2::bigint) WHERE id=$1`, fid, global); err != nil {
		t.Fatal(err)
	}
	otherFinding, err := d.Exploration(other.ExplorationID).RecordFinding(t.Context(), RecordFindingInput{
		TaskID: other.ID, ExplorationID: other.ExplorationID, Summary: "other fixture", Severity: "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET asset_ids=jsonb_build_array($2::bigint) WHERE id=$1`, otherFinding.FindingID, owned); err != nil {
		t.Fatal(err)
	}
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE assets SET task_ids=array_append(task_ids,$2) WHERE id=$1`, shared, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); !errors.Is(err, ErrTaskArchiveState) {
		t.Fatalf("changed ownership was ignored: %v", err)
	}
	snapshot, err = d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM assets WHERE id IN ($1,$2,$3)`, global, owned, shared).Scan(&count); err != nil || count != 3 {
		t.Fatalf("removed an externally used asset: count=%d err=%v", count, err)
	}
	if _, err := d.Exec(`DELETE FROM assets WHERE id=$1`, shared); err != nil {
		t.Fatal(err)
	}
	archiveHistoryRestore(t, d, job, snapshot)
	var ok bool
	if err := d.QueryRow(`SELECT
		(SELECT cardinality(task_ids)=0 FROM assets WHERE id=$1)
		AND (SELECT task_ids=ARRAY[$4::bigint] FROM assets WHERE id=$2)
		AND (SELECT task_ids=ARRAY[$4::bigint] FROM assets WHERE id=$3)
		AND NOT EXISTS (SELECT 1 FROM task_asset_links WHERE asset_id=$1 OR (asset_id=$3 AND task_id<>$4))`,
		global, owned, shared, task.ID).Scan(&ok); err != nil || !ok {
		t.Fatal("archive replayed another task's membership or promoted a citation into ownership", err)
	}
}

func TestTaskArchiveDeleteRetainsDeliveryHolds(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	ch := newTestChannel(t, d, notify.KindDingTalk, NotifyModeRealtime, fmt.Sprintf(`{"task_ids":[%d]}`, task.ID))
	add := func() int64 {
		return addTestEvent(t, d, notify.EventFindingCreated, fid, notify.Snapshot{TaskID: task.ID, Severity: "low"})
	}
	original := add()
	if _, _, err := d.FanOutPendingEvents(t.Context(), 1000); err != nil {
		t.Fatal(err)
	}
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	late := add()
	if _, err := d.QueueTaskArchiveDelete(job); err != nil {
		t.Fatal(err)
	}
	if claim, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claim == nil || claim.State != Deleting {
		t.Fatal("delete claim", err)
	}
	if err := d.DeleteTaskArchiveStub(job); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.FanOutPendingEvents(t.Context(), 1000); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := d.QueryRow(`SELECT
		EXISTS(SELECT 1 FROM notification_deliveries WHERE channel_id=$1 AND event_id=$2 AND held AND state='skipped')
		AND (SELECT fanned_out FROM notification_events WHERE id=$3)
		AND NOT EXISTS(SELECT 1 FROM notification_deliveries WHERE event_id=$3)`,
		ch.ID, original, late).Scan(&ok); err != nil || !ok {
		t.Fatal("archive deletion lost the original receipt or reassigned an old event", err)
	}
}

func TestTaskArchiveRejectsReassignedGraphAndSession(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for table, record := range map[string]string{
		"exploration_edges":      fmt.Sprintf(`[{"exploration_id":%d,"src_id":-1,"dst_id":-2}]`, task.ExplorationID),
		"side_question_requests": `[{"session_key":"other"}]`,
		"task_llm_profiles":      fmt.Sprintf(`[{"task_id":%d}]`, task.ID+1),
		"llm_records":            fmt.Sprintf(`[{"task_id":"%d"}]`, task.ID+1),
	} {
		before, n := snapshot.Tables[table], snapshot.DataCounts[table]
		snapshot.Tables[table], snapshot.DataCounts[table] = []byte(record), 1
		if err := ValidateTaskArchiveControl(snapshot); !errors.Is(err, ErrTaskArchiveFormatMismatch) {
			t.Fatalf("inconsistent %s accepted: %v", table, err)
		}
		snapshot.Tables[table], snapshot.DataCounts[table] = before, n
	}
}

func TestTaskArchiveAccountingRejectsConcurrentChanges(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	owner := fmt.Sprint(task.ID)
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM tool_usage WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM llm_records WHERE task_id=$1`, owner)
	})
	for _, label := range []string{"first", "second"} {
		if err := d.InsertLLMRecord(&LLMRecord{
			TaskID: owner, Model: "synthetic", SessionID: label, Status: "ok", RawResponse: label,
		}); err != nil {
			t.Fatal(err)
		}
	}
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchiveWithLLMRecords(task.ID, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE llm_records SET raw_response='changed' WHERE task_id=$1 AND session_id='first'`, owner); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); !errors.Is(err, ErrTaskArchiveState) || !strings.Contains(err.Error(), "llm_records") {
		t.Fatalf("same-count LLM edit went unnoticed: %v", err)
	}
	snapshot, err = d.SnapshotTaskArchiveWithLLMRecords(task.ID, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := verifyTaskArchiveControl(tx, snapshot); err != nil {
		t.Fatal(err)
	}
	// A different connection commits after the locked read. There is no
	// owner FK on the usage ledger, so it does not wait for that lock.
	if _, err := d.Exec(`INSERT INTO tool_usage(task_id,tool_key) VALUES($1,'late')`, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := deleteArchiveAccounting(tx, snapshot); !errors.Is(err, ErrTaskArchiveState) || !strings.Contains(err.Error(), "tool_usage") {
		t.Fatalf("late append was not detected: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := d.QueryRow(`SELECT (SELECT count(*) FROM tool_usage WHERE task_id=$1 AND tool_key='late')=1
		AND (SELECT count(*) FROM llm_records WHERE task_id=$2)=2
		AND EXISTS(SELECT 1 FROM llm_records WHERE task_id=$2 AND raw_response='changed')`, task.ID, owner).Scan(&ok); err != nil || !ok {
		t.Fatal("rollback lost an edit or concurrent append", err)
	}
}
