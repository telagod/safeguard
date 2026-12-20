package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

func lessonFixtureTask(t *testing.T, d *DB) int64 {
	t.Helper()
	row, err := d.CreateTaskWithOptions("lesson review", "fixture", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupExec(t, d, `DELETE FROM findings WHERE task_id=$1`, row.ID)
		cleanupErr(t, "fixture task", d.DeleteTask(row.ID))
	})
	return row.ID
}

func TestLessonProvenanceCaseSensitiveAndLegacyKeys(t *testing.T) {
	d := notifyTestDB(t)
	ctx := t.Context()
	id := lessonFixtureTask(t, d)
	cue := fmt.Sprintf("case-%d", id)
	defer d.Exec("DELETE FROM rsi_lessons WHERE cue=$1", cue)
	upper := "Confirmed " + cue + ": Example"
	lower := "Confirmed " + cue + ": example"
	prior := legacyLessonDedupeKey("positive", 0, 0, cue, upper)
	if prior != legacyLessonDedupeKey("positive", 0, 0, cue, lower) {
		t.Fatal("missing legacy folded-key collision")
	}
	var old int64
	if err := d.QueryRow(`INSERT INTO rsi_lessons(dedupe_key,kind,cue,action,status) VALUES($1,'positive',$2,$3,'adopted') RETURNING id`, prior, cue, upper).Scan(&old); err != nil {
		t.Fatal(err)
	}
	insert := func(summary string) int64 {
		t.Helper()
		var fid int64
		if err := d.QueryRow(`INSERT INTO findings(task_id,vulnclass,summary,severity,status) VALUES($1,$2,$3,'high','confirmed') RETURNING id`, id, cue, summary).Scan(&fid); err != nil {
			t.Fatal(err)
		}
		return fid
	}
	first, second := insert("Example"), insert("example")
	insert("example")
	// Simulate an existing pre-upgrade source that had collided with the
	// older folded key. Retain its history but never count it twice.
	if _, err := d.Exec(`INSERT INTO rsi_lesson_evidence(lesson_id,source_kind,source_id) VALUES($1,'finding',$2)`, old, second); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if n, err := d.ExtractLessonsForTask(ctx, id); err != nil || n != 2 {
			t.Fatalf("want two different actions, got %d %v", n, err)
		}
	}
	var newID int64
	var historical, active int
	if err := d.QueryRow(`SELECT count(*),count(*) FILTER (WHERE withdrawn_at IS NULL),max(lesson_id) FILTER (WHERE withdrawn_at IS NULL) FROM rsi_lesson_evidence WHERE source_kind='finding' AND source_id=$1`, second).Scan(&historical, &active, &newID); err != nil || historical != 2 || active != 1 || newID == old {
		t.Fatal("old binding was lost or reused", historical, active, newID, err)
	}
	verify := func(one, two int) {
		t.Helper()
		rows, err := d.currentTaskLessons(ctx, id, 50, []int64{old, newID}, 4)
		if err != nil {
			t.Fatal(err)
		}
		found := map[int64]int{}
		for _, r := range rows {
			if r.ID == old && (r.Action != upper || r.Status != "adopted") || r.ID == newID && r.Action != lower {
				t.Fatal("changed legacy action or disposition")
			}
			found[r.ID] = r.Support
		}
		if found[old] != one || found[newID] != two {
			t.Fatalf("want %d,%d valid supports, got %v", one, two, found)
		}
	}
	verify(1, 2)
	if _, err := d.Exec(`UPDATE rsi_lesson_evidence SET withdrawn_at=now() WHERE source_kind='finding' AND source_id=$1`, first); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExtractLessonsForTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	verify(0, 2)
	if _, err := d.Exec(`UPDATE rsi_lessons SET action=$1 WHERE id=$2`, upper, newID); err != nil {
		t.Fatal(err)
	}
	verify(0, 0)
	if _, err := d.ExtractLessonsForTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	verify(0, 0)
	if lessonDedupeKey("positive", 0, 0, "a|b", "c") == lessonDedupeKey("positive", 0, 0, "a", "b|c") {
		t.Fatal("ambiguous field boundary")
	}
}

type lessonQueryCount struct {
	sqlExecQuerier
	statements, pages, maxPage int
}

func (q *lessonQueryCount) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	q.statements++
	return q.sqlExecQuerier.QueryRowContext(ctx, query, args...)
}
func (q *lessonQueryCount) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.statements++
	if strings.Contains(query, "SELECT f.id, f.vulnclass") {
		q.pages++
		q.maxPage = max(q.maxPage, len(args[1].([]int64)))
	}
	return q.sqlExecQuerier.QueryContext(ctx, query, args...)
}
func (q *lessonQueryCount) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	q.statements++
	return q.sqlExecQuerier.ExecContext(ctx, query, args...)
}

func TestLessonIncrementalExtractionCostAndPages(t *testing.T) {
	d := notifyTestDB(t)
	task := lessonFixtureTask(t, d)
	ctx := t.Context()
	cue := fmt.Sprintf("cost-%d", task)
	defer d.Exec("DELETE FROM rsi_lessons WHERE cue=$1", cue)
	insert := func(n int) {
		t.Helper()
		if _, err := d.Exec(`INSERT INTO findings(task_id,vulnclass,summary,severity,status) SELECT $1,$2,'same','high','confirmed' FROM generate_series(1,$3)`, task, cue, n); err != nil {
			t.Fatal(err)
		}
	}
	insert(1)
	var id int64
	if err := d.QueryRow("SELECT id FROM findings WHERE task_id=$1", task).Scan(&id); err != nil {
		t.Fatal(err)
	}
	measure := func(ids []int64, want int) lessonQueryCount {
		t.Helper()
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		count := lessonQueryCount{sqlExecQuerier: tx}
		if n, err := extractLessonsForTaskQ(ctx, &count, task, ids); err != nil || n != want {
			t.Fatalf("extracted %d, want %d: %v", n, want, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if got := measure([]int64{}, 0); got.statements != 0 {
		t.Fatal("empty updates triggered extraction")
	}
	one := measure([]int64{id}, 1)
	insert(lessonExtractionBatch)
	many := measure([]int64{id}, 1)
	if one.statements != many.statements || one.maxPage != 1 || many.maxPage != 1 {
		t.Fatal("incremental review expanded with history")
	}
	full := measure(nil, 1)
	if full.pages != 2 || full.maxPage != lessonExtractionBatch || full.statements <= many.statements {
		t.Fatal("full review failed to respect page size")
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM rsi_lesson_evidence e JOIN rsi_lessons l ON e.lesson_id=l.id WHERE l.cue=$1 AND e.withdrawn_at IS NULL`, cue).Scan(&count); err != nil || count != lessonExtractionBatch+1 {
		t.Fatal("missing or repeated source at page boundary", count, err)
	}
	t.Logf("SQL calls inside extractor: 1/1=%d, 1/%d=%d, full %d/%d=%d, max page=%d", one.statements, count, many.statements, count, count, full.statements, full.maxPage)
}

func TestLessonIncrementalChangesSharedSourcesAndDeletion(t *testing.T) {
	d := notifyTestDB(t)
	ctx := t.Context()
	first, second := lessonFixtureTask(t, d), lessonFixtureTask(t, d)
	cue := fmt.Sprintf("shared-case-%d", first)
	defer d.Exec("DELETE FROM rsi_lessons WHERE cue=$1", cue)
	add := func(task int64, summary string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO findings(task_id,vulnclass,summary,severity,status) VALUES($1,$2,$3,'high','confirmed') RETURNING id`, task, cue, summary).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := add(first, "shared"), add(second, "shared")
	for _, task := range []int64{first, second} {
		if _, err := d.ExtractLessonsForTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	// This source has not yet gone through a full review. Neither changing
	// other records nor encountering a missing ID should create its evidence.
	unrelated := add(first, "other")
	check := func(positive, negative, other int) {
		t.Helper()
		rows, err := d.TaskLessons(ctx, first, 50)
		if err != nil {
			t.Fatal(err)
		}
		var p, n, u int
		for _, row := range rows {
			if row.Cue != cue {
				continue
			}
			if strings.Contains(row.Action, "other") {
				u += row.Support
			} else if row.Kind == "positive" {
				p += row.Support
			} else if row.Kind == "negative" {
				n += row.Support
			}
		}
		if p != positive || n != negative || u != other {
			t.Fatalf("supports %d/%d/%d want %d/%d/%d", p, n, u, positive, negative, other)
		}
	}
	check(2, 0, 0)
	if _, err := d.SetFindingStatusesWithNotify(ctx, []int64{b, 0, a, b}, FindingFalsePositive); err != nil {
		t.Fatal(err)
	}
	check(0, 2, 0)
	if _, _, _, err := d.SetFindingStatusWithNotify(ctx, a, FindingConfirmed); err != nil {
		t.Fatal(err)
	}
	check(1, 1, 0)
	if count, err := d.DeleteFinding(b); err != nil || count != 1 {
		t.Fatal("delete", count, err)
	}
	check(1, 0, 0)
	if _, err := d.SetFindingStatusesWithNotify(ctx, []int64{b, a}, FindingConfirmed); err != nil {
		t.Fatal(err)
	}
	check(1, 0, 0)
	var n int
	if err := d.QueryRow("SELECT count(*) FROM rsi_lesson_evidence WHERE source_kind='finding' AND source_id=$1", unrelated).Scan(&n); err != nil || n != 0 {
		t.Fatal("unrelated source synchronized", n, err)
	}
	if _, err := d.ExtractLessonsForTask(ctx, first); err != nil {
		t.Fatal(err)
	}
	check(1, 0, 1)
	if err := d.QueryRow("SELECT count(*) FROM rsi_lesson_evidence WHERE source_kind='finding' AND source_id=$1", b).Scan(&n); err != nil || n != 2 {
		t.Fatal("expected retained and inactive history for deleted source", n, err)
	}
}
