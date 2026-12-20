package db

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestTaskArchiveUsageOwnershipRoundTrip(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	other, err := d.CreateTask("other usage owner", "synthetic fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(other.ID) })

	// Identify expected rows by their generated primary keys, independently
	// of the owner predicates used by the archive code.
	type ledger struct {
		name, insert      string
		owned, retained   []int64
		before, untouched json.RawMessage
	}
	ledgers := []*ledger{
		{name: "llm_usage", insert: `INSERT INTO llm_usage(task_id,exploration_id,profile_name,ts,model,worker,
			latency_ms,input_tokens,output_tokens,cache_read,cache_write,status)
			VALUES($1,$2,$3,'2026-01-01T00:00:00Z','fixture','worker',1,3,2,1,0,'ok') RETURNING id`},
		{name: "skill_usage", insert: `INSERT INTO skill_usage(task_id,exploration_id,skill,found) VALUES($1,$2,$3,$4) RETURNING id`},
		{name: "tool_usage", insert: `INSERT INTO tool_usage(task_id,exploration_id,tool_key) VALUES($1,$2,$3) RETURNING id`},
	}
	read := func(table string, ids []int64) json.RawMessage {
		t.Helper()
		raw, _, err := (&archiveRowBudget{left: 1 << 20}).read(d,
			`SELECT * FROM `+table+` WHERE id=ANY($1::bigint[]) ORDER BY id`, ids)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, l := range ledgers {
		t.Cleanup(func() {
			_, _ = d.Exec(`DELETE FROM `+l.name+` WHERE id=ANY($1::bigint[])`, append(l.owned, l.retained...))
		})
		for _, row := range []struct {
			taskID, expID any
			label         string
			found         bool
		}{
			{task.ID, task.ExplorationID, "owned", true},
			{task.ID, nil, "owned", true},
			{task.ID, 0, "owned", false},
			{nil, task.ExplorationID, "owned", true},
			{0, task.ExplorationID, "owned", false},
			{"", task.ExplorationID, "owned", true}, // text task IDs only
			{other.ID, other.ExplorationID, "other", true},
			{other.ID, task.ExplorationID, "conflict", true},
			{task.ID, other.ExplorationID, "conflict", false},
			{nil, nil, "unassigned", true},
			{0, 0, "unassigned", true},
		} {
			if l.name != "llm_usage" && row.taskID == "" {
				continue
			}
			args := []any{row.taskID, row.expID, row.label}
			if l.name == "llm_usage" && row.taskID != nil {
				args[0] = fmt.Sprint(row.taskID)
			}
			if l.name == "skill_usage" {
				args = append(args, row.found)
			}
			var id int64
			if err := d.QueryRow(l.insert, args...).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if row.label == "owned" {
				l.owned = append(l.owned, id)
			} else {
				l.retained = append(l.retained, id)
			}
		}
		l.before = read(l.name, l.owned)
		l.untouched = read(l.name, l.retained)
	}

	peer, err := d.SnapshotTaskArchive(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	job := archiveHistoryClaim(t, d, task.ID)
	snapshot, err := d.SnapshotTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range ledgers {
		if !bytes.Equal(peer.Tables[l.name], read(l.name, l.retained[:1])) {
			t.Errorf("%s wrong rows for peer", l.name)
		}
		if !bytes.Equal(snapshot.Tables[l.name], l.before) || snapshot.DataCounts[l.name] != int64(len(l.owned)) {
			t.Errorf("%s did not include exactly the owned and legacy rows", l.name)
		}
	}
	assertArchiveUsageRollups(t, snapshot)
	if err := d.CompleteTaskArchive(job, snapshot, "fixture", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	for _, l := range ledgers {
		if string(read(l.name, l.owned)) != "[]" || !bytes.Equal(read(l.name, l.retained), l.untouched) {
			t.Fatalf("%s incorrect cleanup", l.name)
		}
	}
	archiveHistoryRestore(t, d, job, snapshot)
	for _, l := range ledgers {
		if !bytes.Equal(read(l.name, l.owned), l.before) || !bytes.Equal(read(l.name, l.retained), l.untouched) {
			t.Errorf("%s incorrect restore", l.name)
		}
	}
}

func assertArchiveUsageRollups(t *testing.T, snapshot *TaskArchiveSnapshot) {
	t.Helper()
	tokens := snapshot.AggregateStats["tokens"].(map[string]int64)
	if tokens["calls"] != 6 || tokens["input_tokens"] != 18 || tokens["output_tokens"] != 12 || tokens["cache_read_tokens"] != 6 {
		t.Errorf("token totals: %v", tokens)
	}
	raw, err := json.Marshal(snapshot.AggregateStats)
	if err != nil {
		t.Fatal(err)
	}
	var stats taskArchiveAggregate
	if err := json.Unmarshal(raw, &stats); err != nil {
		t.Fatal(err)
	}
	if len(stats.TokenProfiles) != 1 || stats.TokenProfiles[0].ProfileName != "owned" || stats.TokenProfiles[0].Calls != 6 ||
		len(stats.TokenDaily) != 1 || stats.TokenDaily[0].ProfileName != "owned" || stats.TokenDaily[0].InputTokens != 18 {
		t.Errorf("unexpected profile or daily totals: %+v, %+v", stats.TokenProfiles, stats.TokenDaily)
	}
	if len(stats.Skills) != 1 || stats.Skills["owned"] != 3 ||
		len(stats.SkillStats) != 1 || stats.SkillStats[0].Skill != "owned" || stats.SkillStats[0].Calls != 3 ||
		len(stats.MissingSkillStats) != 1 || stats.MissingSkillStats[0].Skill != "owned" || stats.MissingSkillStats[0].Calls != 2 ||
		len(stats.Tools) != 1 || stats.Tools["owned"] != 5 {
		t.Errorf("unexpected skill or tool counts: %+v", stats)
	}
}

func TestTaskArchiveUsageRestoreRejectsMismatchAndCollision(t *testing.T) {
	d, task, _ := archiveHistoryTask(t)
	owner := fmt.Sprint(task.ID)
	other, err := d.CreateTask("other usage owner", "synthetic fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM tool_usage WHERE task_id IN ($1,$2)`, task.ID, other.ID)
		_, _ = d.Exec(`DELETE FROM llm_usage WHERE task_id=$1`, owner)
		_ = d.DeleteTask(other.ID)
	})
	if err := d.InsertLLMUsage(&LLMUsage{TaskID: owner, Model: "fixture", Worker: "worker", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := d.InsertToolUsage(&ToolUsage{TaskID: task.ID, ExplorationID: task.ExplorationID, ToolKey: "owned"}); err != nil {
		t.Fatal(err)
	}
	var otherID int64
	if err := d.QueryRow(`INSERT INTO tool_usage(task_id,tool_key) VALUES($1,'other') RETURNING id`, other.ID).Scan(&otherID); err != nil {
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
	if _, err := d.QueueTaskArchiveRestore(job); err != nil {
		t.Fatal(err)
	}
	if claim, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claim == nil || claim.ID != job {
		t.Fatalf("claim restore: %v", err)
	}
	raw := snapshot.Tables["tool_usage"]
	// Go accepts case-insensitive field names, PostgreSQL only exact names.
	snapshot.Tables["tool_usage"] = bytes.Replace(raw, []byte(`"task_id":`+owner),
		[]byte(fmt.Sprintf(`"task_id":%d,"TASK_ID":%d`, other.ID, task.ID)), 1)
	if _, err := d.RestoreTaskArchive(job, snapshot, 0); !errors.Is(err, ErrTaskArchiveFormatMismatch) || !strings.Contains(err.Error(), "tool_usage") {
		t.Fatalf("inconsistent owner accepted: %v", err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 {
		t.Fatal("invalid tool fixture", err)
	}
	rows[0]["id"] = json.RawMessage(fmt.Sprint(otherID))
	snapshot.Tables["tool_usage"], err = json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RestoreTaskArchive(job, snapshot, 0); err == nil || !strings.Contains(err.Error(), "tool_usage") {
		t.Fatalf("ledger ID collision failed to abort restore: %v", err)
	}
	var intact bool
	if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM tool_usage WHERE id=$1 AND task_id=$2 AND tool_key='other')
		AND NOT EXISTS(SELECT 1 FROM tool_usage WHERE task_id=$3)
		AND NOT EXISTS(SELECT 1 FROM llm_usage WHERE task_id=$4)`, otherID, other.ID, task.ID, owner).Scan(&intact); err != nil || !intact {
		t.Fatal("failed restore changed existing entries or left partial inserts", err)
	}
}
