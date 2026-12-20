package db

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func seedBoundLesson(t *testing.T, d *DB, taskID int64) int64 {
	t.Helper()
	var fid, lid int64
	if err := d.QueryRow(`INSERT INTO findings(task_id,vulnclass,summary,severity,status)
 VALUES($1,'fixture',$2,'high','confirmed') RETURNING id`, taskID, fmt.Sprintf("fixture-%d", taskID)).Scan(&fid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupExec(t, d, `DELETE FROM findings WHERE id=$1`, fid) })
	if _, err := d.ExtractLessonsForTask(t.Context(), taskID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT lesson_id FROM rsi_lesson_evidence WHERE source_kind='finding' AND source_id=$1 AND withdrawn_at IS NULL`, fid).Scan(&lid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupExec(t, d, `DELETE FROM rsi_lessons WHERE id=$1`, lid) })
	return lid
}

func TestLessonProvenanceGenericSourceWithPendingOrRevokedCompany(t *testing.T) {
	d := notifyTestDB(t)
	company, _, err := d.Companies().UpsertCompany(fmt.Sprintf("lesson-pending-%d", time.Now().UnixNano()), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupCompany(d, company) })
	makeTask := func() int64 {
		t.Helper()
		row, err := d.CreateTaskWithOptions("generic fixture", "test", TaskCreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cleanupErr(t, "fixture", d.DeleteTask(row.ID)) })
		return row.ID
	}
	src, dst := makeTask(), makeTask()
	lid := seedBoundLesson(t, d, src)
	check := func(want bool) {
		t.Helper()
		_, ids, err := d.TaskLessonBlock(t.Context(), dst, []int64{lid})
		if err != nil || (len(ids) == 1 && ids[0] == lid) != want {
			t.Fatalf("generic support selected=%v want %t, err=%v", ids, want, err)
		}
	}
	check(true)
	if _, err := d.Exec(`INSERT INTO task_scope(task_id,kind,company_id,source,approved_by_operator)
 VALUES($1,'company',$2,'manual',false)`, src, company); err != nil {
		t.Fatal(err)
	}
	check(false)
	for _, approved := range []bool{true, false} {
		if _, err := d.Exec(`UPDATE task_scope SET approved_by_operator=$2 WHERE task_id=$1 AND kind='company'`, src, approved); err != nil {
			t.Fatal(err)
		}
		check(false)
		if _, err := d.ExtractLessonsForTask(t.Context(), src); err != nil {
			t.Fatal(err)
		}
		check(false)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM rsi_lesson_evidence WHERE lesson_id=$1`, lid).Scan(&n); err != nil || n != 1 {
		t.Fatal("history was lost or duplicated", n, err)
	}
}

func TestLessonProvenanceManualWithdrawalSurvivesOppositeDisposition(t *testing.T) {
	d := notifyTestDB(t)
	for _, tc := range []struct{ initial, opposite, kind string }{
		{"confirmed", "false_positive", "positive"},
		{"false_positive", "confirmed", "negative"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			task, err := d.CreateTaskWithOptions("withdrawal fixture", "test", TaskCreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer d.DeleteTask(task.ID)
			cue := fmt.Sprintf("withdrawal-%d", task.ID)
			defer d.Exec("DELETE FROM rsi_lessons WHERE cue=$1", cue)
			defer d.Exec("DELETE FROM findings WHERE task_id=$1", task.ID)
			var fid int64
			err = d.QueryRow(`INSERT INTO findings(task_id,vulnclass,summary,severity,status)
 VALUES($1,$2,'fixture','sample',$3) RETURNING id`, task.ID, cue, tc.initial).Scan(&fid)
			if err != nil {
				t.Fatal(err)
			}
			extract := func(status string, want int) {
				t.Helper()
				if _, err := d.Exec("UPDATE findings SET status=$2 WHERE id=$1", fid, status); err != nil {
					t.Fatal(err)
				}
				if n, err := d.ExtractLessonsForTask(t.Context(), task.ID); err != nil || n != want {
					t.Fatalf("status %s wrote %d, want %d, err=%v", status, n, want, err)
				}
			}
			extract(tc.initial, 1)
			var lid int64
			if err := d.QueryRow(`UPDATE rsi_lesson_evidence SET withdrawn_at=now()
 WHERE source_kind='finding' AND source_id=$1 AND withdrawn_at IS NULL RETURNING lesson_id`, fid).Scan(&lid); err != nil {
				t.Fatal(err)
			}
			extract(tc.initial, 0)
			for range 2 {
				extract(tc.opposite, 1)
				extract(tc.initial, 0)
				_, ids, err := d.TaskLessonBlock(t.Context(), task.ID, []int64{lid})
				if err != nil || len(ids) != 0 {
					t.Fatalf("withdrawn support selected again: %v %v", ids, err)
				}
			}
			var unchanged bool
			if err := d.QueryRow(`SELECT count(*)=1 AND bool_and(withdrawn_at IS NOT NULL AND disposition_withdrawal IS NULL)
 FROM rsi_lesson_evidence WHERE lesson_id=$1`, lid).Scan(&unchanged); err != nil || !unchanged {
				t.Fatal("manual withdrawal rewritten", err)
			}
		})
	}
}

func TestLessonProvenanceVersionAndScope(t *testing.T) {
	d := notifyTestDB(t)
	company, _, err := d.Companies().UpsertCompany(fmt.Sprintf("lesson-fixture-%d", time.Now().UnixNano()), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupCompany(d, company) })
	makeTask := func(scoped bool) int64 {
		opts := TaskCreateOptions{}
		if scoped {
			opts.CompanyIDs = []int64{company}
		}
		task, err := d.CreateTaskWithOptions("synthetic", "test", opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cleanupErr(t, "fixture", d.DeleteTask(task.ID)) })
		return task.ID
	}
	src, dst, bare := makeTask(true), makeTask(true), makeTask(false)
	lid := seedBoundLesson(t, d, src)
	var fid int64
	if err := d.QueryRow("SELECT source_id FROM rsi_lesson_evidence WHERE lesson_id=$1", lid).Scan(&fid); err != nil {
		t.Fatal(err)
	}
	assertSelected := func(taskID int64, want bool) {
		t.Helper()
		rows, err := d.TaskLessons(t.Context(), taskID, 50)
		if err != nil {
			t.Fatal(err)
		}
		got := false
		for _, row := range rows {
			if row.ID == lid {
				got = true
			}
		}
		if got != want {
			t.Fatalf("source visibility=%t want %t", got, want)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := d.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	assertSelected(dst, true)
	assertSelected(bare, false)
	exec("UPDATE task_scope SET approved_by_operator=false WHERE task_id=$1", src)
	assertSelected(dst, false)
	exec("UPDATE task_scope SET approved_by_operator=true WHERE task_id=$1", src)
	assertSelected(dst, true)
	exec("UPDATE rsi_lesson_evidence SET source_digest=NULL WHERE lesson_id=$1", lid)
	assertSelected(dst, false)
	extract := func() {
		if _, err := d.ExtractLessonsForTask(t.Context(), src); err != nil {
			t.Fatal(err)
		}
	}
	extract()
	assertSelected(dst, true)
	exec("UPDATE findings SET evidence_version=evidence_version+1 WHERE id=$1", fid)
	assertSelected(dst, false)
	extract()
	extract()
	assertSelected(dst, true)
	var total, live int
	if err := d.QueryRow(`SELECT count(*),count(*) FILTER (WHERE withdrawn_at IS NULL)
 FROM rsi_lesson_evidence WHERE lesson_id=$1`, lid).Scan(&total, &live); err != nil || total != 3 || live != 1 {
		t.Fatalf("history rows=%d live=%d err=%v", total, live, err)
	}
	exec("UPDATE findings SET status='pending' WHERE id=$1", fid)
	assertSelected(dst, false)
	exec("UPDATE findings SET status='confirmed' WHERE id=$1", fid)
	exec("UPDATE tasks SET archived_at=now() WHERE id=$1", src)
	assertSelected(dst, false)
	exec("UPDATE tasks SET archived_at=NULL WHERE id=$1", src)
	exec("UPDATE rsi_lesson_evidence SET detail='superseded' WHERE lesson_id=$1", lid)
	assertSelected(dst, false)
	extract()
	assertSelected(dst, true)
	exec("DELETE FROM task_scope WHERE task_id=$1", src)
	exec("UPDATE rsi_lessons SET company_id=NULL WHERE id=$1", lid)
	assertSelected(bare, false)
	extract()
	rows, err := d.TaskLessons(t.Context(), bare, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Action == fmt.Sprintf("Confirmed fixture: fixture-%d", src) {
			t.Fatal("scope loss made a lesson generic on re-extraction")
		}
	}
	exec("DELETE FROM findings WHERE id=$1", fid)
	assertSelected(dst, false)
}

func TestLessonProvenanceReplacedRetestAndBoundedDetails(t *testing.T) {
	d := notifyTestDB(t)
	task, err := d.CreateTaskWithOptions("synthetic retest", "test", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	cue := fmt.Sprintf("fixture-%d", task.ID)
	defer d.Exec("DELETE FROM rsi_lessons WHERE cue=$1", cue)
	defer d.Exec("DELETE FROM findings WHERE task_id=$1", task.ID)
	if _, err = d.Exec(`INSERT INTO findings(task_id,vulnclass,summary,severity,status)
 SELECT $1,$2,'sample','sample','confirmed' FROM generate_series(1,10)`, task.ID, cue); err != nil {
		t.Fatal(err)
	}
	var fid int64
	if err = d.QueryRow("SELECT min(id) FROM findings WHERE task_id=$1", task.ID).Scan(&fid); err != nil {
		t.Fatal(err)
	}
	insertLessonRetestStatus(t, d, fid, "completed", "reproduced")
	if _, err = d.ExtractLessonsForTask(t.Context(), task.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := d.currentTaskLessons(t.Context(), task.ID, 50, nil, 4)
	if err != nil {
		t.Fatal(err)
	}
	var prior, shared int64
	for _, r := range rows {
		if r.Cue != cue {
			continue
		}
		if strings.HasPrefix(r.Action, "Reproduced ") {
			prior = r.ID
		}
		if strings.HasPrefix(r.Action, "Confirmed ") {
			shared = r.ID
			if r.Support != 10 || len(r.Evidence) != 4 {
				t.Fatalf("support %d details %d", r.Support, len(r.Evidence))
			}
		}
	}
	if prior == 0 || shared == 0 {
		t.Fatal("expected valid supports")
	}
	insertLessonRetestStatus(t, d, fid, "completed", "fixed")
	rows, err = d.TaskLessons(t.Context(), task.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.ID == prior {
			t.Fatal("prior completed retest still visible")
		}
		if r.ID == shared {
			found = true
			if r.Support != 9 || len(r.Evidence) != 9 {
				t.Fatalf("preview support %d details %d", r.Support, len(r.Evidence))
			}
		}
	}
	if !found {
		t.Fatal("unaffected supports were withdrawn")
	}
}
