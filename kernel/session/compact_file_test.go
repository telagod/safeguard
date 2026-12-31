package session

import (
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"time"
)

func TestSessionLoadLinearOnLargeLog(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/big.jsonl"
	s, err := Create("bench", "", p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8000; i++ {
		_, _ = s.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "message body padding line content "+strings.Repeat("x", 200)), 0)
	}
	s.Sync()
	s.Close()

	start := time.Now()
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	s2.Close()
	// Previously O(N^2) splitLines made 8000 lines (~20MB) take tens of seconds.
	// Linear split must finish well under 3s even on slow CI.
	if elapsed > 3*time.Second {
		t.Fatalf("Open took too long (%v); O(N^2) regression suspected", elapsed)
	}
}

func TestCompactLogFilePreservesSurfaceAndAlternation(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/bot.jsonl"
	s, err := Create("bot", "", p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		_, err = s.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "user turn query number "+strconv.Itoa(i)+" details"), i+1)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "assistant answer number "+strconv.Itoa(i)), nil, i+1, 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	ok, freed, err := CompactLogFile(p, 10)
	if err != nil || !ok || freed <= 0 {
		t.Fatalf("expected compaction, got ok=%v freed=%d err=%v", ok, freed, err)
	}
	s2, err := Open(p)
	if err != nil {
		t.Fatalf("reopen compacted log: %v", err)
	}
	defer s2.Close()
	msgs := s2.DeriveMessages()
	if len(msgs) < 11 {
		t.Fatalf("expected summary + trailing messages, got %d", len(msgs))
	}
	if !strings.Contains(msgs[0].Text(), "早期对话历史已压缩为摘要") {
		t.Fatalf("first message should be compaction summary, got %q", msgs[0].Text()[:40])
	}

	foundLast := false
	for _, m := range msgs {
		if strings.Contains(m.Text(), "number 59") {
			foundLast = true
		}
	}
	if !foundLast {
		t.Fatal("recent tail messages lost after compaction")
	}
}
