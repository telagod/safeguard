package db

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLessonBoundedPreviewAndFullWithdrawalHistory(t *testing.T) {
	d, err := Open(scratchDSN(t, fmt.Sprintf("lessonlimits_%x", time.Now().UnixNano())))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTaskWithOptions("fixture", "history", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const supports = lessonPreviewDetails*3 + 5
	if _, err = d.Exec(`INSERT INTO findings(task_id,vulnclass,summary,severity,status)
 SELECT $1,'synthetic','sample','sample','confirmed' FROM generate_series(1,$2::int)`, task.ID, supports); err != nil {
		t.Fatal(err)
	}
	if _, err = d.ExtractLessonsForTask(t.Context(), task.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := d.TaskLessons(t.Context(), task.ID, 1000)
	if err != nil || len(rows) != 1 {
		t.Fatal(len(rows), err)
	}
	if rows[0].Support != supports || len(rows[0].Evidence) != lessonPreviewDetails || rows[0].EvidenceOmitted != supports-lessonPreviewDetails {
		t.Fatalf("support=%d preview=%d omitted=%d", rows[0].Support, len(rows[0].Evidence), rows[0].EvidenceOmitted)
	}
	const count = lessonActionBatch*2 + 15
	if _, err = d.Exec(`WITH inserted AS (
 INSERT INTO rsi_lessons(dedupe_key,kind,cue,action,status)
 SELECT 'item-'||g,'positive','sample',repeat('test-',g%19)||g,'retired'
 FROM generate_series(1,$2::int) g RETURNING id)
 INSERT INTO rsi_lesson_usage(lesson_id,task_id,mode) SELECT id,$1,'inject' FROM inserted`, task.ID, count); err != nil {
		t.Fatal(err)
	}
	if err := d.LogLessonUsage(t.Context(), task.ID, []int64{rows[0].ID}, "shadow"); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	batches, prior := 0, lessonActionMax*4
	err = d.VisitInjectedLessonActions(t.Context(), task.ID, func(actions []string) error {
		batches++
		if len(actions) > lessonActionBatch || len(actions) == 0 {
			t.Fatal("bad batch", len(actions))
		}
		for _, a := range actions {
			if a == rows[0].Action || len(a) > prior || seen[a] {
				t.Fatal("invalid ordering or action")
			}
			prior = len(a)
			seen[a] = true
		}
		return nil
	})
	if err != nil || len(seen) != count || batches != 3 {
		t.Fatal("incomplete history", len(seen), batches, err)
	}
	if _, err := d.Exec("UPDATE rsi_lessons SET action=$1 WHERE dedupe_key='item-1'", strings.Repeat("x", 4*lessonActionMax+1)); err != nil {
		t.Fatal(err)
	}
	if err := d.VisitInjectedLessonActions(t.Context(), task.ID, func([]string) error { t.Fatal("accepted corrupt history"); return nil }); err == nil {
		t.Fatal("silent truncation")
	}
}
