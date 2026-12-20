package db

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestTaskArchiveRecordRestoreOwnership(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			d, task, _ := archiveHistoryTask(t)
			owner := fmt.Sprint(task.ID)
			other := "unrelated-" + owner
			t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_records WHERE task_id IN ($1,$2)`, owner, other) })
			for _, row := range []LLMRecord{
				{TaskID: owner, Model: "fixture", Status: "ok", RawResponse: "first"},
				{TaskID: owner, Model: "fixture", Status: "ok", RawResponse: "second"},
				{TaskID: other, Model: "fixture", Status: "ok", RawResponse: "original"},
			} {
				if err := d.InsertLLMRecord(&row); err != nil {
					t.Fatal(err)
				}
			}
			var otherID int64
			if err := d.QueryRow(`SELECT id FROM llm_records WHERE task_id=$1`, other).Scan(&otherID); err != nil {
				t.Fatal(err)
			}
			job := archiveHistoryClaim(t, d, task.ID)
			snapshot, err := d.SnapshotTaskArchive(task.ID)
			if err != nil {
				t.Fatal(err)
			}
			var rows []json.RawMessage
			if err := json.Unmarshal(snapshot.Tables["llm_records"], &rows); err != nil || len(rows) != 2 {
				t.Fatal("invalid record fixture", err)
			}
			if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
				t.Fatal(err)
			}
			if _, err := d.QueueTaskArchiveRestore(job); err != nil {
				t.Fatal(err)
			}
			if claim, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claim == nil || claim.ID != job {
				t.Fatalf("claim restore: %v", err)
			}
			snapshot.FormatVersion = version
			restore := func(second json.RawMessage) error {
				if version == 1 {
					raw, err := json.Marshal([]json.RawMessage{rows[0], second})
					if err != nil {
						t.Fatal(err)
					}
					snapshot.Tables["llm_records"] = raw
					_, err = d.RestoreTaskArchive(job, snapshot, 0)
					return err
				}
				snapshot.Tables["llm_records"] = json.RawMessage("[]")
				snapshot.StreamedTables["llm_records"] = TaskArchiveLLMRecordsPath
				stream := bytes.Join([][]byte{rows[0], second}, []byte("\n"))
				_, err := d.RestoreTaskArchiveWithLLMRecords(job, snapshot, 0, bytes.NewReader(stream))
				return err
			}
			check := func(want int) {
				t.Helper()
				var ok bool
				if err := d.QueryRow(`SELECT (SELECT count(*) FROM llm_records WHERE task_id=$1 AND session_id='' AND raw_response IN ('first','second'))=$2
					AND (SELECT count(*) FROM llm_records WHERE task_id=$3)=1
					AND EXISTS(SELECT 1 FROM llm_records WHERE id=$4 AND task_id=$3 AND raw_response='original')`, owner, want, other, otherID).
					Scan(&ok); err != nil || !ok {
					t.Fatal("partial restore or unrelated record changed", err)
				}
			}
			// Keep the first record valid to exercise rollback of earlier inserts.
			mixed := bytes.Replace(rows[1], []byte(`"task_id":"`+owner+`"`),
				[]byte(fmt.Sprintf(`"task_id":"%s","TASK_ID":"%s"`, other, owner)), 1)
			if err := restore(mixed); !errors.Is(err, ErrTaskArchiveFormatMismatch) || !strings.Contains(err.Error(), "llm_records") {
				t.Fatalf("ambiguous owner: %v", err)
			}
			check(0)
			var changed map[string]json.RawMessage
			if err := json.Unmarshal(rows[1], &changed); err != nil {
				t.Fatal(err)
			}
			changed["id"] = json.RawMessage(fmt.Sprint(otherID))
			conflict, err := json.Marshal(changed)
			if err != nil {
				t.Fatal(err)
			}
			if err := restore(conflict); err == nil || !strings.Contains(err.Error(), "llm_records") {
				t.Fatalf("record ID conflict: %v", err)
			}
			check(0)
			if err := restore(rows[1]); err != nil {
				t.Fatal(err)
			}
			check(2)
		})
	}
}
