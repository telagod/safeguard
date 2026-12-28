package usage

import (
	"context"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/store"
)

type memSink struct {
	mu   sync.Mutex
	rows []*store.LLMUsage
}

func (m *memSink) InsertLLMUsage(_ context.Context, u *store.LLMUsage) error {
	m.mu.Lock()
	m.rows = append(m.rows, u)
	m.mu.Unlock()
	return nil
}

type fakeProv struct {
	reply string
	err   error
}

func (f *fakeProv) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if f.err != nil {
			yield(llm.StreamEvent{}, f.err)
			return
		}
		msg := llm.NewTextMessage(llm.RoleAssistant, f.reply)
		yield(llm.StreamEvent{Kind: llm.EventUsage, Usage: &llm.Usage{InputTokens: 11, OutputTokens: 7, CacheReadTokens: 3}}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
	}
}

func waitRows(t *testing.T, s *memSink, n int) []*store.LLMUsage {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		rows := append([]*store.LLMUsage(nil), s.rows...)
		s.mu.Unlock()
		if len(rows) >= n {
			return rows
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d usage rows, got fewer", n)
	return nil
}

func TestRecorderCapturesTokensPurposeRunRound(t *testing.T) {
	sink := &memSink{}
	rec := NewRecorder(&fakeProv{reply: "hi"}, sink, 4, "deepseek", "deepseek-chat", "openai")
	tagged := NewRunTagger(rec, "run-1", func() int { return 3 })
	ctx := llm.WithPurpose(context.Background(), "main")
	for _, err := range tagged.Stream(ctx, llm.Request{Model: "deepseek-chat"}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	rows := waitRows(t, sink, 1)
	u := rows[0]
	if u.RunID != "run-1" || u.Round != 3 || u.Purpose != "main" || u.ProfileID != 4 || u.ProfileName != "deepseek" || u.Model != "deepseek-chat" || u.Format != "openai" {
		t.Fatalf("attribution wrong: %+v", u)
	}
	if u.InputTokens != 11 || u.OutputTokens != 7 || u.CacheReadTokens != 3 || u.Status != "ok" {
		t.Fatalf("token accounting wrong: %+v", u)
	}
	if u.LatencyMS < 0 {
		t.Fatalf("latency negative: %+v", u)
	}
}

func TestRecorderRecordsErrors(t *testing.T) {
	sink := &memSink{}
	rec := NewRecorder(&fakeProv{err: &llm.Error{StatusCode: 429, Message: "HTTP 429: rate"}}, sink, 1, "a", "m", "openai")
	for _, err := range rec.Stream(context.Background(), llm.Request{}) {
		if err == nil {
			t.Fatal("expected error")
		}
	}
	rec.Flush(context.Background())
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(sink.rows))
	}
	u := sink.rows[0]
	if u.Status != "error" || u.ErrorClass != "http_429" {
		t.Fatalf("error classification wrong: %+v", u)
	}
}
