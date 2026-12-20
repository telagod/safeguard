package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/telagod/safeguard/sidequestion"
)

func TestTaskArchiveSideCheckpointOwnership(t *testing.T) {
	parent := sidequestion.Parent{TaskID: 43, ExplorationID: 105}
	other := sidequestion.Parent{TaskID: 105, ExplorationID: 43}
	key := parent.Key()
	s := &TaskArchiveSnapshot{
		FormatVersion: 3, TaskID: parent.TaskID, ExplorationID: parent.ExplorationID,
		Tables: map[string]json.RawMessage{
			"tasks":        json.RawMessage(`[{"id":43,"exploration_id":105}]`),
			"explorations": json.RawMessage(`[{"id":105}]`),
		},
		DataCounts: map[string]int64{"tasks": 1, "explorations": 1, "side_question_sessions": 1, "side_question_requests": 1},
	}
	for _, tc := range []struct {
		session, request string
		saved            sidequestion.Parent
		valid            bool
	}{
		{key, key, parent, true},
		{key, key, other, false},
		{other.Key(), other.Key(), parent, false},
		{key, other.Key(), parent, false},
		{key, key, sidequestion.Parent{ConversationID: 43}, false},
	} {
		saved, err := json.Marshal(tc.saved)
		if err != nil {
			t.Fatal(err)
		}
		s.Tables["side_question_sessions"] = json.RawMessage(fmt.Sprintf(
			`[{"task_id":43,"exploration_id":105,"session_key":%q,"snapshot":{"parent":%s}}]`, tc.session, saved))
		s.Tables["side_question_requests"] = json.RawMessage(fmt.Sprintf(`[{"session_key":%q}]`, tc.request))
		err = ValidateTaskArchiveControl(s)
		if (tc.valid && err != nil) || (!tc.valid && !errors.Is(err, ErrTaskArchiveFormatMismatch)) {
			t.Errorf("incorrect validation for %+v: %v", tc, err)
		}
	}
}

func TestSideCheckpointRejectsCrossTaskParent(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	other, err := d.CreateTask("another side parent", "synthetic fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(other.ID) })
	ctx := t.Context()
	a := sidequestion.Snapshot{Parent: sidequestion.Parent{TaskID: task.ID, ExplorationID: task.ExplorationID}, RunID: 1, Version: 1}
	b := sidequestion.Snapshot{Parent: sidequestion.Parent{TaskID: other.ID, ExplorationID: other.ExplorationID}, RunID: 2, Version: 1}
	for _, s := range []sidequestion.Snapshot{a, b} {
		if err := d.SaveSideSnapshot(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	key := a.Parent.Key()
	e, created, err := d.StartSideRequest(ctx, a, "first", "question")
	if err != nil || !created {
		t.Fatal("create fixture request", err)
	}
	e.Status, e.Sequence = "completed", 1
	if ok, err := d.UpdateSideRequest(ctx, *e); err != nil || !ok {
		t.Fatal("finish fixture request", err)
	}
	if _, err := d.Exec(`UPDATE side_question_sessions SET snapshot=(SELECT snapshot FROM side_question_sessions WHERE session_key=$2)
		WHERE session_key=$1`, key, b.Parent.Key()); err != nil {
		t.Fatal(err)
	}
	if got, err := d.SideSnapshot(ctx, key); got != nil || !errors.Is(err, ErrSideParentMismatch) {
		t.Fatalf("returned a different task's snapshot: %v", err)
	}
	if got, err := d.SideSnapshotMeta(ctx, key); got != nil || !errors.Is(err, ErrSideParentMismatch) {
		t.Fatalf("returned a different task's metadata: %v", err)
	}
	if _, ok, err := d.StartSideRequest(ctx, a, "second", "question"); ok || !errors.Is(err, ErrSideParentMismatch) {
		t.Fatalf("started request on an inconsistent checkpoint: %v", err)
	}
	if err := d.ClearSideHistory(ctx, key); !errors.Is(err, ErrSideParentMismatch) {
		t.Fatalf("cleared a mismatched session: %v", err)
	}
	if row, err := d.SideRequest(ctx, e.ID); err != nil || row == nil || row.Status != "completed" {
		t.Fatal("history lost", err)
	}
	if _, err := d.SnapshotTaskArchive(task.ID); !errors.Is(err, ErrTaskArchiveFormatMismatch) {
		t.Fatalf("archived another task's checkpoint: %v", err)
	}
	// A key pointing at different owner columns must not let a newer
	// checkpoint overwrite the other task's row.
	if _, err := d.Exec(`UPDATE side_question_sessions SET task_id=$2,exploration_id=$3 WHERE session_key=$1`,
		key, other.ID, other.ExplorationID); err != nil {
		t.Fatal(err)
	}
	a.Version++
	if err := d.SaveSideSnapshot(ctx, a); !errors.Is(err, ErrSideParentMismatch) {
		t.Fatalf("accepted different owner columns: %v", err)
	}
	var unchanged bool
	if err := d.QueryRow(`SELECT a.snapshot=b.snapshot AND a.version=1 FROM side_question_sessions a,side_question_sessions b
		WHERE a.session_key=$1 AND b.session_key=$2`, key, b.Parent.Key()).Scan(&unchanged); err != nil || !unchanged {
		t.Fatal("existing checkpoint changed", err)
	}
}
