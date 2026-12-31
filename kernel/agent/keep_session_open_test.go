package agent

import (
	"context"
	"iter"
	"path/filepath"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

// TestAgentCloseWithKeepSessionOpenPreservesWriter simulates the Bot session pool
// scenario: after an Agent closes, the pooled Session must still append to disk.
func TestAgentCloseWithKeepSessionOpenPreservesWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	sess, err := session.Create("s1", dir, path)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Agent with no real model provider needed: Close() before Prompt only syncs session.
	ag, err := New(Options{Session: sess, KeepSessionOpen: true, Provider: stubProvider{}, Model: "stub"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := ag.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Subsequent turn reuses the same pooled handle: must persist to disk.
	if _, err := sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "second turn"), 1); err != nil {
		t.Fatalf("AppendUserMessage after Close: %v", err)
	}
	if err := sess.Sync(); err != nil {
		t.Fatalf("Sync after Close: %v", err)
	}
	reopened, err := session.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer reopened.Close()
	found := false
	for _, ev := range reopened.Events() {
		if ev.Type == session.EventUserMessage {
			found = true
		}
	}
	if !found {
		t.Fatal("user message appended after agent.Close was NOT persisted to disk")
	}
}

type stubProvider struct{}

func (stubProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {}
}
