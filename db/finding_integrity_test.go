package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/telagod/safeguard/verifier"
)

func testAssessment(t *testing.T) (*DB, *ExplorationStore, int64, int64) {
	t.Helper()
	d := notifyTestDB(t)
	task, err := d.CreateTask("assessment integrity", "review A", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM conversations WHERE id IN (SELECT conversation_id FROM finding_retests WHERE finding_id IN
            (SELECT id FROM findings WHERE task_id=$1))`, task.ID)
		_, _ = d.DeleteFindingsByTask(task.ID)
		_ = d.DeleteTask(task.ID)
	})
	es := d.Exploration(task.ExplorationID)
	goal, err := es.AddGoal(map[string]any{"text": "review A"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	return d, es, task.ID, goal
}

func assessmentFinding(t *testing.T, d *DB, es *ExplorationStore, taskID int64) *RecordedFinding {
	t.Helper()
	rec, err := es.RecordFinding(t.Context(), RecordFindingInput{TaskID: taskID, Name: "synthetic", Summary: "synthetic", VulnClass: "misconfiguration", Severity: "low", Worker: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestAssessmentRevisionHistoryAndLateProof(t *testing.T) {
	d, es, _, goal := testAssessment(t)
	ctx := t.Context()
	factID, err := es.AddNode(KindFact, map[string]any{"summary": "record A"}, 0, "confirmed", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	fact, err := es.GetNode(factID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if all, unmet, err := es.CommitGoalProof(ctx, goal, 0, fact, nil, "verified A"); err != nil || all != 1 || unmet != 0 {
			t.Fatal(all, unmet, err)
		}
	}
	if err := es.UpdateGoalPayload(goal, " review A ", ""); err != nil {
		t.Fatal(err)
	}
	if err := es.UpdateGoalPayload(goal, "review B", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := es.CommitGoalProof(ctx, goal, 0, fact, nil, "late A"); !errors.Is(err, ErrGoalProofConflict) {
		t.Fatalf("late proof: %v", err)
	}
	var archived bool
	if err := d.QueryRow(`SELECT state='open' AND goal_revision=1 AND jsonb_array_length(goal_history)=1
       AND goal_history #>> '{0,state}'='met' AND goal_history #>> '{0,payload,text}'='review A'
       AND goal_history #>> '{0,proofs,0,proof_reason}'='verified A'
       AND jsonb_array_length(goal_history #> '{0,proofs}')=1
       AND NOT EXISTS(SELECT 1 FROM exploration_edges WHERE dst_id=$1 AND rel='proves')
       FROM exploration_nodes WHERE id=$1`, goal).Scan(&archived); err != nil || !archived {
		t.Fatal(archived, err)
	}
	if _, err := d.Exec(`INSERT INTO exploration_nodes(exploration_id,kind,state)
         SELECT $1,'goal','met' FROM generate_series(1,1001)`, es.ID()); err != nil {
		t.Fatal(err)
	}
	if total, open, err := es.CompletionGoalCounts(ctx); err != nil || total != 1002 || open != 1 {
		t.Fatalf("all goals: %d unmet: %d err: %v", total, open, err)
	}
}

func TestAssessmentProofSecondWriteRollback(t *testing.T) {
	d, es, _, goal := testAssessment(t)
	factID, err := es.AddNode(KindFact, map[string]any{"summary": "sample"}, 0, "confirmed", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	fact, err := es.GetNode(factID)
	if err != nil {
		t.Fatal(err)
	}
	// A zero-row second write must roll back the newly inserted edge.
	name := fmt.Sprintf("skip_test_goal_%d", goal)
	if _, err := d.Exec(fmt.Sprintf(`CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$;
        CREATE TRIGGER %[1]s BEFORE UPDATE ON exploration_nodes FOR EACH ROW WHEN (NEW.id=%[2]d) EXECUTE FUNCTION %[1]s()`, name, goal)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := d.Exec("DROP FUNCTION " + name + "() CASCADE"); err != nil {
			t.Error(err)
		}
	})
	if _, _, err := es.CommitGoalProof(t.Context(), goal, 0, fact, nil, "sample"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("zero row: %v", err)
	}
	var clean bool
	if err := d.QueryRow(`SELECT state='open' AND NOT EXISTS(SELECT 1 FROM exploration_edges WHERE dst_id=$1 AND rel='proves') FROM exploration_nodes WHERE id=$1`, goal).Scan(&clean); err != nil || !clean {
		t.Fatal(clean, err)
	}
}

func TestAssessmentAutomaticWithdrawalAndProjectionRepair(t *testing.T) {
	d, es, taskID, goal := testAssessment(t)
	a, b := assessmentFinding(t, d, es, taskID), assessmentFinding(t, d, es, taskID)
	for _, rec := range []*RecordedFinding{a, b} {
		if err := es.Link(rec.NodeID, RelProves, goal); err != nil {
			t.Fatal(err)
		}
	}
	if err := es.SetNodeState(goal, "met"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetStatus(taskID, "done"); err != nil {
		t.Fatal(err)
	}
	reject := verifier.Outcome{VerifierKey: "gate1", GateStage: 1, Verdict: verifier.VerdictRejected, Summary: "synthetic decision"}
	for i, rec := range []*RecordedFinding{a, b} {
		if _, err := d.RecordVerificationOutcome(rec.FindingID, taskID, reject, ""); err != nil {
			t.Fatal(err)
		}
		if count, err := es.GoalReviewCount(t.Context()); err != nil || count != i {
			t.Fatalf("withdraw %d: %d %v", i, count, err)
		}
		n, err := es.GetNode(rec.NodeID)
		if err != nil || !strings.Contains(string(n.Payload), FindingFalsePositive) {
			t.Fatal(n, err)
		}
	}
	var terminal bool
	if err := d.QueryRow(`SELECT status='done' AND completed_at IS NOT NULL FROM tasks WHERE id=$1`, taskID).Scan(&terminal); err != nil || !terminal {
		t.Fatal(terminal, err)
	}
	if _, err := d.Exec(`UPDATE exploration_nodes SET payload=payload-'status' WHERE id=$1`, a.NodeID); err != nil {
		t.Fatal(err)
	}
	if err := es.SetNodeState(goal, "met"); err != nil {
		t.Fatal(err)
	}
	if _, _, notified, err := d.SetFindingStatusWithNotify(t.Context(), a.FindingID, FindingFalsePositive); err != nil || notified {
		t.Fatal(notified, err)
	}
	n, err := es.GetNode(a.NodeID)
	if err != nil || !strings.Contains(string(n.Payload), FindingFalsePositive) {
		t.Fatal(n, err)
	}
	if count, err := es.GoalReviewCount(t.Context()); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestAssessmentVersionGuardAndRetestIndependence(t *testing.T) {
	d, es, taskID, goal := testAssessment(t)
	ctx := t.Context()
	rec := assessmentFinding(t, d, es, taskID)
	get := func() *DBFinding {
		f, err := d.GetFinding(rec.FindingID)
		if err != nil || f == nil {
			t.Fatal(err)
		}
		return f
	}
	bind := func(id string) *FindingTraffic {
		snap := TrafficEvidenceSnapshot{SourceTrafficID: id, URL: "https://sample.example.test/", Method: "GET", Status: 200, ReqHash: strings.Repeat("a", 64), RespHash: strings.Repeat("b", 64)}
		snap.ID = TrafficSnapshotID(snap)
		err := d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
			return AddFindingTrafficTx(tx, rec.FindingID, []PreparedTrafficEvidence{{Snapshot: snap, Ref: TrafficRef{TrafficID: id, Role: "proof"}}})
		})
		if err != nil {
			t.Fatal(err)
		}
		list, err := d.GetFindingTraffic(ctx, rec.FindingID)
		if err != nil || len(list.Bindings) != 1 {
			t.Fatal(err)
		}
		return list
	}
	traffic := bind("test-a")
	initial := get()
	applied, err := d.SaveAssessedReport(ctx, initial, "checked A", &traffic.Version, VerificationVerified, 3, "")
	if err != nil || !applied {
		t.Fatal(applied, err)
	}
	if applied, err := d.SaveAssessedReport(ctx, initial, "late A", nil, VerificationUnverified, 0, ""); !errors.Is(err, ErrEvidenceConflict) || applied {
		t.Fatal(applied, err)
	}
	current := get()
	if current.Report != "checked A" || current.VerificationSource != "report" || current.VerificationClaim != "quotes_matched" || current.VerificationEvidenceVersion == nil || *current.VerificationEvidenceVersion != traffic.Version {
		t.Fatal("report version and verification were not saved together")
	}
	if err := es.Link(rec.NodeID, RelProves, goal); err != nil {
		t.Fatal(err)
	}
	if err := es.SetNodeState(goal, "met"); err != nil {
		t.Fatal(err)
	}
	if err := d.EditFindingTraffic(ctx, rec.FindingID, traffic.Bindings[0].ID, traffic.Version, nil, nil, true, nil); err != nil {
		t.Fatal(err)
	}
	if applied, err := d.SaveAssessedReport(ctx, current, "late delete", nil, VerificationVerified, 3, ""); !errors.Is(err, ErrEvidenceConflict) || applied {
		t.Fatal(applied, err)
	}
	stale := get()
	if stale.VerificationStatus != VerificationNotAssessed || stale.VerificationClaim != "evidence_changed" || stale.Report != "checked A" {
		t.Fatal("withdrawal did not expire the quote check")
	}
	if n, err := es.GoalReviewCount(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	traffic = bind("test-b")
	if get().VerificationStatus == VerificationVerified {
		t.Fatal("a new binding revived an old assessment")
	}
	runRetest(t, d, rec.FindingID, "fixed", "independent review", "completed")
	reviewed := get()
	if applied, err := d.SaveAssessedReport(ctx, reviewed, "independent", &traffic.Version, VerificationVerified, 3, ""); err != nil || applied {
		t.Fatal(applied, err)
	}
	if err := d.EditFindingTraffic(ctx, rec.FindingID, traffic.Bindings[0].ID, traffic.Version, nil, nil, true, nil); err != nil {
		t.Fatal(err)
	}
	final := get()
	if final.VerificationSource != "retest" || final.VerificationClaim != "fixed" || final.VerificationEvidenceVersion != nil || final.Status != FindingFixed || final.VerificationStatus != VerificationVerified {
		t.Fatal("independent fixed retest was overwritten")
	}
	var kept bool
	if err := d.QueryRow(`SELECT verification_history #>> '{0,claim}'='quotes_matched'
        AND jsonb_array_length(verification_history #> '{0,snapshots}')=1
        AND verification_history #>> '{1,claim}'='evidence_changed'
        AND verification_history #>> '{2,claim}'='fixed'
        AND verification_history #>> '{3,applied}'='false'
        FROM findings WHERE id=$1`, rec.FindingID).Scan(&kept); err != nil || !kept {
		t.Fatal(kept, err)
	}
}
