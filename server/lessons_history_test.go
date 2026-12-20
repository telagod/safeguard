package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

func TestLessonReplayKeepsOperatorAndLocalHistory(t *testing.T) {
	const action = "Confirmed fixture: example outcome"
	rendered, _ := db.RenderLessons([]db.Lesson{{ID: 91, Kind: "positive", Cue: "fixture", Action: action, Support: 1, Evidence: []string{"finding:10 (old reference)"}}}, 1800)
	prior := agent.FrameTaskLessons(rendered)
	neutralized := strings.ReplaceAll(prior, "SAFEGUARD_DATA", "safeguard-data-marker-removed")
	argument, _ := json.Marshal(map[string]any{"field": prior, "number": int64(9007199254740993)})
	req := llm.CompletionRequest{
		System: []string{"policy", prior, "keep-before " + prior + " keep-after", "base\n" + rendered + "following policy"},
		Messages: []llm.Message{
			{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "operator " + action}}},
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: llm.BlockText, Text: "assistant " + action + " kept"},
				{Type: llm.BlockThinking, Thinking: prior + "tail"},
				{Type: llm.BlockToolUse, Input: argument},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: llm.BlockToolResult, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: neutralized + "tool tail"}}},
			}},
		}}
	before, _ := json.Marshal(req)
	h := taskLLMStreamHooks{lessonHistory: func(_ context.Context, visit func([]string) error) error { return visit([]string{action}) }}
	out, err := h.currentRequest(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(req)
	if !bytes.Equal(after, before) {
		t.Fatal("cached or operator material was modified")
	}
	if strings.Join(out.System, "|") != "policy|keep-before  keep-after|base\nfollowing policy" {
		t.Fatalf("unexpected retained system sections: %d", len(out.System))
	}
	if out.Messages[0].Content[0].Text != "operator "+action {
		t.Fatal("changed operator text")
	}
	if got := out.Messages[1].Content; got[0].Text != "assistant  kept" || got[1].Thinking != "tail" || !bytes.Contains(got[2].Input, []byte("9007199254740993")) || !json.Valid(got[2].Input) {
		t.Fatal("unexpected history rewrite")
	}
	if got := out.Messages[2].Content[0].Content[0].Text; got != "tool tail" {
		t.Fatal("nested stale reference retained")
	}
	encoded, _ := json.Marshal(out)
	if bytes.Count(encoded, []byte(action)) != 1 || bytes.Contains(encoded, []byte("old reference")) || bytes.Contains(encoded, []byte("field=lessons")) {
		t.Fatal("prior data reused")
	}
}

func TestLessonCompactionFiltersAttributedEchoesWithoutChangingUserInput(t *testing.T) {
	const action = "Confirmed fixture: historical example"
	const summary = "- #5 [fact/confirmed] before " + action + " after (origin=worker)"
	req := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(summary)}}
	ordinary := &taskLLMRuntime{}
	compression := *ordinary
	compression.generatedUserText = true
	read := func(_ context.Context, visit func([]string) error) error { return visit([]string{action}) }
	regular := ordinary.streamHooks()
	regular.lessonHistory = read
	out, err := regular.currentRequest(t.Context(), req)
	if err != nil || out.Messages[0].Text() != summary {
		t.Fatal("changed operator text", err)
	}
	h := compression.streamHooks()
	h.lessonHistory = read
	out, err = h.currentRequest(t.Context(), req)
	if err != nil || out.Messages[0].Text() != strings.Replace(summary, action, "", 1) || req.Messages[0].Text() != summary {
		t.Fatal("generated echo retained or historical text mutated", err)
	}
	h.lessonHistory = func(context.Context, func([]string) error) error { return nil }
	out, err = h.currentRequest(t.Context(), req)
	if err != nil || out.Messages[0].Text() != summary {
		t.Fatal("removed text without a usage record", err)
	}
	h.lessonHistory = func(context.Context, func([]string) error) error { return errors.New("offline") }
	if _, err := h.currentRequest(t.Context(), req); !errors.Is(err, errLessonHistory) {
		t.Fatal("compactor accepted unavailable history", err)
	}
}

type lessonRetryProvider struct {
	calls []llm.CompletionRequest
}

func (p *lessonRetryProvider) Complete(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls = append(p.calls, req)
	if len(p.calls) == 1 {
		return llm.Message{}, "", llm.Usage{}, errors.New("transient")
	}
	return llm.Message{}, "", llm.Usage{}, nil
}
func (p *lessonRetryProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		_, _, _, err := p.Complete(ctx, req)
		yield(llm.StreamEvent{}, err)
	}
}
func TestLessonReplayOnPhysicalRetryAndReadFailure(t *testing.T) {
	for _, stream := range []bool{true, false} {
		provider := &lessonRetryProvider{}
		h := taskLLMStreamHooks{
			current: func(context.Context) (taskLLMSelection, error) {
				return taskLLMSelection{provider: provider, retry: agent.RetryConfig{StreamAttempts: 1, StreamInterval: time.Millisecond}}, nil
			},
			readLessons: func(context.Context) string {
				if len(provider.calls) == 0 {
					return agent.FrameTaskLessons("first authorized")
				}
				return ""
			},
			lessonHistory: func(_ context.Context, visit func([]string) error) error { return visit([]string{"older action"}) },
		}
		req := llm.CompletionRequest{System: []string{"policy", agent.FrameTaskLessons("obsolete")}, Messages: []llm.Message{
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "earlier older action"}}},
		}}
		call := func() error {
			if stream {
				_, err := collectTaskLLMStream(streamTaskLLM(t.Context(), "8", req, h))
				return err
			}
			_, _, _, err := completeTaskLLM(t.Context(), "8", req, h)
			return err
		}
		if err := call(); err != nil {
			t.Fatal(err)
		}
		if len(provider.calls) != 2 {
			t.Fatalf("physical attempts=%d", len(provider.calls))
		}
		for i, request := range provider.calls {
			raw, _ := json.Marshal(request)
			if bytes.Contains(raw, []byte("obsolete")) || bytes.Contains(raw, []byte("older action")) || bytes.Contains(raw, []byte("first authorized")) != (i == 0) {
				t.Fatalf("unexpected history on attempt %d", i)
			}
		}
		h.lessonHistory = func(context.Context, func([]string) error) error { return errors.New("unavailable") }
		if err := call(); !errors.Is(err, errLessonHistory) || len(provider.calls) != 2 {
			t.Fatalf("dispatched after failed history lookup: %v", err)
		}
	}
}

type changedLessonDuringAudit struct {
	recorded bool
}

func (s *changedLessonDuringAudit) TaskLessonBlock(_ context.Context, _ int64, ids []int64) (string, []int64, error) {
	if s.recorded {
		if !slices.Equal(ids, []int64{11}) {
			return "", nil, errors.New("recheck was not restricted")
		}
		return "newer version", ids, nil
	}
	return "first version", []int64{11}, nil
}
func (s *changedLessonDuringAudit) LogLessonUsage(context.Context, int64, []int64, string) error {
	s.recorded = true
	return nil
}
func TestLessonVersionChangedDuringUsageWrite(t *testing.T) {
	t.Setenv("SAFEGUARD_RSI_LESSONS", "inject")
	s := &changedLessonDuringAudit{}
	if got := prepareLessonBlock(t.Context(), s, 42); got != "" || !s.recorded {
		t.Fatal("stale selection released after audit write")
	}
}

func TestLessonHistoryUnchangedKeepsBuffers(t *testing.T) {
	req := llm.CompletionRequest{System: []string{"policy"}}
	for range 100 {
		req.Messages = append(req.Messages, llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.BlockText, Text: "ordinary text"},
			{Type: llm.BlockToolUse, Input: json.RawMessage(`{"x":"synthetic"}`)},
		}})
	}
	out, err := filterLessonHistory(t.Context(), req, nil, false)
	if err != nil || &out.Messages[0] != &req.Messages[0] || &out.System[0] != &req.System[0] {
		t.Fatal("unchanged request copied or failed")
	}
}

func TestLessonWithdrawalBatchesAreAtomicForCaller(t *testing.T) {
	req := llm.CompletionRequest{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "old revision / old / next"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "old revision / old / next"}}},
	}}
	reader := func(ctx context.Context, visit func([]string) error) error {
		if err := visit([]string{"old revision"}); err != nil {
			return err
		}
		return visit([]string{"next", "old"})
	}
	out, err := filterLessonHistory(t.Context(), req, reader, false)
	if err != nil || out.Messages[0].Content[0].Text != "old revision / old / next" || out.Messages[1].Content[0].Text != " /  / " {
		t.Fatal("bad multi-page withdrawal", err)
	}
	failed := func(ctx context.Context, visit func([]string) error) error {
		if err := visit([]string{"old revision"}); err != nil {
			return err
		}
		return errors.New("history read interrupted")
	}
	out, err = filterLessonHistory(t.Context(), req, failed, false)
	if !errors.Is(err, errLessonHistory) || len(out.Messages) != 0 || req.Messages[1].Content[0].Text != "old revision / old / next" {
		t.Fatal("partly filtered output was usable or caller mutated", err)
	}
}
