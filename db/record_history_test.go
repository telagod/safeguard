package db

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestRecordHistoryExactShortAndLongLabels(t *testing.T) {
	d, err := Open(scratchDSN(t, fmt.Sprintf("recordlabels_%x", time.Now().UnixNano())))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	const body = "原样保留 · plain content\nline 2"
	prefix := strings.Repeat("x", 512)
	keys := []string{"17", "170", prefix, prefix + "z", strings.Repeat("样", 171), strings.Repeat("z", 8500)}
	for _, key := range keys {
		for i := range 3 {
			if err := d.InsertLLMRecord(&LLMRecord{TaskID: key, Model: "fixture", SessionID: "local", Status: "ok", LatencyMs: i, RequestBody: body, ResponseBody: body, RawRequest: body, RawResponse: body}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, key := range keys {
		rows, count, err := d.ListLLMRecords("fixture", "oca", key, 1, 1)
		if err != nil || len(rows) != 1 || count != 3 {
			t.Fatal(len(key), count, len(rows), err)
		}
		r := rows[0]
		if r.TaskID != key || r.LatencyMs != 1 || r.RequestBody != "" || r.RawResponse != "" {
			t.Fatal("history page included payload, wrong order or task")
		}
		detail, err := d.GetLLMRecord(r.ID)
		if err != nil || detail.TaskID != key || detail.RequestBody != body || detail.ResponseBody != body || detail.RawRequest != body || detail.RawResponse != body {
			t.Fatal("plain content changed", err)
		}
		if rows, count, err = d.ListLLMRecords("", "", key, 5, 50); err != nil || len(rows) > 0 || count != 3 {
			t.Fatal("empty page", count, err)
		}
		if deleted, err := d.DeleteLLMRecords(key); err != nil || deleted != 3 {
			t.Fatal("inexact delete", deleted, err)
		}
	}
	for _, r := range [][2]int{{0, 201}, {math.MaxInt, 2}} {
		if _, _, err := d.ListLLMRecords("", "", "", r[0], r[1]); err == nil {
			t.Fatal("unbounded history page", r)
		}
	}
}

func TestSchedulerSetFiltersKeepNewBodiesAndRevivalMembership(t *testing.T) {
	d, err := Open(scratchDSN(t, fmt.Sprintf("membership_%x", time.Now().UnixNano())))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var tasks, goals []int64
	for _, label := range []string{"first", "second"} {
		task, err := d.CreateTaskWithOptions(label, label, TaskCreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task.ID)
		var goal int64
		if err := d.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,payload,state)
   VALUES($1,'goal',jsonb_build_object('text',$2::text),'met') RETURNING id`, task.ExplorationID, label).Scan(&goal); err != nil {
			t.Fatal(err)
		}
		goals = append(goals, goal)
		if _, err := d.Exec(`UPDATE tasks SET status='timeout' WHERE id=$1`, task.ID); err != nil {
			t.Fatal(err)
		}
	}
	met, err := d.UnseenMetGoals([]int64{goals[0], goals[0]})
	if err != nil || len(met) != 1 || met[0].NodeID != goals[1] || met[0].TaskGoal != "second" || met[0].Summary != "second" {
		t.Fatal("new goal lost", met, err)
	}
	if all, err := d.MetGoals(); err != nil || len(all) != 2 {
		t.Fatal("full history changed", err)
	}
	if none, err := d.UnseenMetGoals(goals); err != nil || len(none) != 0 {
		t.Fatal("no-op poll fetched content", err)
	}
	members, err := d.TimeoutMembership([]int64{tasks[0], tasks[0]})
	if err != nil || len(members) != 2 || members[0].TaskID != tasks[0] || members[0].TaskGoal != "" || members[0].TaskDesc != "" || members[1].TaskGoal != "second" {
		t.Fatal("incorrect timeout projection", members, err)
	}
	if all, err := d.TimedOutTasks(); err != nil || len(all) != 2 || all[0].TaskGoal != "first" {
		t.Fatal("missing full history", all, err)
	}
	if _, err := d.Exec(`UPDATE tasks SET status='running' WHERE id=$1`, tasks[0]); err != nil {
		t.Fatal(err)
	}
	if live, err := d.TimeoutMembership(tasks); err != nil || len(live) != 1 || live[0].TaskID != tasks[1] {
		t.Fatal("revived ID retained", live, err)
	}
}
