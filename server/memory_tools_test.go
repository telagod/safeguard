package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
)

func TestMemoryToolsRecordAndSearch(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	scopeCtx := intercept.WithTargetScope(context.Background(), intercept.TargetScope{TaskID: task.ID})

	recArgs, _ := json.Marshal(map[string]any{
		"title": "memtool-test", "content": "SSRF metadata technique for cloud roles",
		"category": "technique", "confidence": "observed",
	})
	res, err := g.s.toolMemoryRecord().Call(scopeCtx, recArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("memory_record failed: err=%v out=%s", err, res.Flatten())
	}
	if !strings.Contains(res.Flatten(), "memtool-test") {
		t.Fatalf("memory_record output missing title: %s", res.Flatten())
	}
	searchArgs, _ := json.Marshal(map[string]any{"query": "metadata", "limit": 5})
	res, err = g.s.toolMemorySearch().Call(scopeCtx, searchArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("memory_search failed: err=%v out=%s", err, res.Flatten())
	}
	if !strings.Contains(res.Flatten(), "memtool-test") {
		t.Fatalf("memory_search did not return the recorded memory: %s", res.Flatten())
	}
	// Clean up the global memory row (task has no company, so it is generic).
	_, _ = g.m.pg.Exec(`DELETE FROM task_memories WHERE title='memtool-test'`)
}
