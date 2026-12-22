package db

import (
	"testing"
	"time"
)

func TestToolUsageLedger(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	const (
		toolA = "zz_test_tool_usage_a"
		toolB = "zz_test_tool_usage_b"
	)
	cleanup := func() {
		_, _ = d.Exec(`DELETE FROM tool_usage WHERE tool_key IN ($1,$2)`, toolA, toolB)
	}
	cleanup()
	defer cleanup()

	rows := []*ToolUsage{
		{ToolKey: toolA, AgentKey: "worker", TaskID: 991, ExplorationID: 5, IntentID: 7},
		{ToolKey: toolA, AgentKey: "planner", TaskID: 992, ExplorationID: 6},
		{ToolKey: toolA, AgentKey: "chatbot", SessionID: "conv-1"},
		{ToolKey: toolB, AgentKey: "worker", TaskID: 991, IsError: true, ErrorKind: "validation"},
	}
	for _, row := range rows {
		if err := d.InsertToolUsage(row); err != nil {
			t.Fatalf("insert %s: %v", row.ToolKey, err)
		}
	}

	counts, err := d.ToolUsageCounts()
	if err != nil {
		t.Fatal(err)
	}
	if got := counts[toolA]; got != 3 {
		t.Errorf("%s calls: want 3, got %d", toolA, got)
	}
	if got := counts[toolB]; got != 1 {
		t.Errorf("%s calls: want 1, got %d", toolB, got)
	}

	stats, err := d.ToolUsageStats(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]ToolUsageStat{}
	for _, st := range stats {
		if st.ToolKey == toolA || st.ToolKey == toolB {
			byKey[st.ToolKey+"/"+st.AgentKey] = st
		}
	}
	if st := byKey[toolA+"/worker"]; st.Calls != 1 || st.Errors != 0 {
		t.Errorf("%s/worker stats = %+v, want 1 call 0 errors", toolA, st)
	}
	if st := byKey[toolB+"/worker"]; st.Calls != 1 || st.Errors != 1 {
		t.Errorf("%s/worker stats = %+v, want 1 call 1 error", toolB, st)
	}

	kinds, err := d.ToolUsageErrorKinds(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	foundKind := false
	for _, k := range kinds {
		if k.ToolKey == toolB && k.ErrorKind == "validation" && k.Calls == 1 {
			foundKind = true
		}
	}
	if !foundKind {
		t.Errorf("error kind aggregate missing: %+v", kinds)
	}

	// A row older than the window is excluded.
	if _, err := d.Exec(`UPDATE tool_usage SET ts = now() - interval '40 days' WHERE tool_key=$1 AND agent_key='planner'`, toolA); err != nil {
		t.Fatal(err)
	}
	recent, err := d.ToolUsageStats(time.Now().AddDate(0, 0, -30))
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range recent {
		if st.ToolKey == toolA && st.AgentKey == "planner" {
			t.Errorf("old row included in 30-day window: %+v", st)
		}
	}
}
