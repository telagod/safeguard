package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
)

// Use the production envelope, including its per-message nonce.
func syntheticLessonHistoryFrame(field, body string) string {
	return strings.Replace(agent.FrameTriggerData(body), " field=trigger_event]]", " field="+field+"]]", 1)
}

func TestLessonGeneratedFieldsPreserveHumanQuotesAndEscapedJSON(t *testing.T) {
	const action = `Confirmed fixture: "two" < & > \ end`
	const other = "second action"
	quoted, _ := json.Marshal(action)
	js := `[{"body":` + string(quoted) + `,"id":9007199254740993}]`
	related := `[{"cold_digests":` + js + `,"goals":` + js + `,"hints":` + js + `,"task":` + js + `}]`
	digest := syntheticLessonHistoryFrame("cold_digests", js)
	sources := syntheticLessonHistoryFrame("related_tasks", related)
	output := syntheticLessonHistoryFrame("worker_output", "before "+other+" after")
	operator := syntheticLessonHistoryFrame("task_credentials", js) + " operator " + action
	// There is no assistant/tool message in this first request. The historical
	// action must be checked even with new lesson selection switched off.
	req := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(operator + digest + sources + output)}}
	calls := 0
	h := taskLLMStreamHooks{lessonHistory: func(_ context.Context, visit func([]string) error) error {
		calls++
		if err := visit([]string{action}); err != nil {
			return err
		}
		return visit([]string{other})
	}}
	got, err := h.currentRequest(t.Context(), req)
	if err != nil || calls != 1 {
		t.Fatal("first user-only message skipped history", err)
	}
	want := operator + strings.Replace(digest, string(quoted), `""`, 1) + strings.Replace(sources, string(quoted), `""`, 1) + strings.Replace(output, other, "", 1)
	if got.Messages[0].Text() != want || req.Messages[0].Text() != operator+digest+sources+output {
		t.Fatal("operator copy or JSON was damaged, or generated history remained")
	}
	for _, field := range []string{"recent_facts", "agent_hints", "finding_list", "planning_continuations", "intent_summaries", "task_brief", "local_findings", "finding_capsule"} {
		text := syntheticLessonHistoryFrame(field, js)
		input := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(text)}}
		out, err := h.currentRequest(t.Context(), input)
		if err != nil || out.Messages[0].Text() != strings.Replace(text, string(quoted), `""`, 1) {
			t.Fatal("generated JSON not filtered", field, err)
		}
	}
	h.lessonHistory = func(context.Context, func([]string) error) error { return errors.New("history offline") }
	if _, err := h.currentRequest(t.Context(), req); !errors.Is(err, errLessonHistory) {
		t.Fatal("user-only generated fields must fail closed on read failure", err)
	}
	pure := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(action)}}
	if out, err := h.currentRequest(t.Context(), pure); err != nil || out.Messages[0].Text() != action {
		t.Fatal("ordinary operator text should not require a lesson lookup", err)
	}
}

func TestLessonGeneratedHistoryCheckedOnEachPhysicalRetry(t *testing.T) {
	const action = "Confirmed fixture: previous outcome"
	for _, stream := range []bool{true, false} {
		provider := &lessonRetryProvider{}
		scanned := 0
		hooks := taskLLMStreamHooks{
			current: func(context.Context) (taskLLMSelection, error) {
				return taskLLMSelection{provider: provider, retry: agent.RetryConfig{StreamAttempts: 1, StreamInterval: time.Millisecond}}, nil
			},
			lessonHistory: func(_ context.Context, visit func([]string) error) error {
				scanned++
				return visit([]string{action})
			},
		}
		prompt := syntheticLessonHistoryFrame("planner_todos", "before "+action+" after") + " goal " + action
		req := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(prompt)}}
		var err error
		if stream {
			_, err = collectTaskLLMStream(streamTaskLLM(t.Context(), "1", req, hooks))
		} else {
			_, _, _, err = completeTaskLLM(t.Context(), "1", req, hooks)
		}
		if err != nil || len(provider.calls) != 2 || scanned != 2 {
			t.Fatal("missing retry check", err)
		}
		for _, request := range provider.calls {
			if request.Messages[0].Text() != strings.Replace(prompt, action, "", 1) {
				t.Fatal("generated history retained or goal removed")
			}
		}
		if req.Messages[0].Text() != prompt {
			t.Fatal("original prompt was modified")
		}
	}
}
