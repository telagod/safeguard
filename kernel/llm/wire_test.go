package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func collect(t *testing.T, p Provider, req Request) (Message, StopReason, error) {
	t.Helper()
	var (
		last    Message
		reason  StopReason
		gotStop bool
	)
	for ev, err := range p.Stream(context.Background(), req) {
		if err != nil {
			return Message{}, "", err
		}
		if ev.Kind == EventStop {
			last = ev.Message
			reason = ev.StopReason
			gotStop = true
		}
	}
	if !gotStop {
		return Message{}, "", fmt.Errorf("no EventStop emitted")
	}
	return last, reason, nil
}

func TestOpenAIStreamingToolCallAndToolRoundTrip(t *testing.T) {
	var captured []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("missing auth header: %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		captured = append(captured, body)
		w.Header().Set("Content-Type", "text/event-stream")
		if len(captured) == 1 {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking...\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"bash\",\"arguments\":\"{\\\"comm\"}}]}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"and\\\":\\\"ls\\\"}\"}}]}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		// Second call: assert system + user + assistant tool call + tool result present.
		msgs := body["messages"].([]any)
		roles := []string{}
		for _, m := range msgs {
			roles = append(roles, m.(map[string]any)["role"].(string))
		}
		if strings.Join(roles, ",") != "system,user,assistant,tool" {
			t.Errorf("unexpected roles: %v", roles)
		}
		toolMsg := msgs[3].(map[string]any)
		if toolMsg["tool_call_id"] != "call_1" || toolMsg["content"] != "ok" {
			t.Errorf("unexpected tool message: %v", toolMsg)
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	p, err := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL + "/v1/chat/completions", APIKey: "sk-test", Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{
		System:   "You are a helpful software engineer assistant.",
		Messages: []Message{NewTextMessage(RoleUser, "run ls")},
		Tools:    []ToolDef{{Name: "bash", Description: "bash", Parameters: map[string]any{"type": "object"}}},
	}
	msg, reason, err := collect(t, p, req)
	if err != nil {
		t.Fatal(err)
	}
	if reason != StopToolUse {
		t.Fatalf("stop reason = %q, want tool_use", reason)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].Name != "bash" || calls[0].ID != "call_1" || calls[0].ArgumentsJSON != `{"command":"ls"}` {
		t.Fatalf("bad tool calls: %+v", calls)
	}
	if msg.Content[0].Type != BlockThinking || msg.Content[0].Text != "thinking..." {
		t.Fatalf("thinking block missing: %+v", msg.Content)
	}

	// Second turn with tool result.
	req.Messages = append(req.Messages, msg, Message{Role: RoleTool, Content: []Block{{Type: BlockToolResult, ToolCallID: "call_1", Content: "ok"}}})
	msg2, reason2, err := collect(t, p, req)
	if err != nil || reason2 != StopEndTurn || msg2.Text() != "done" {
		t.Fatalf("second turn: reason=%q text=%q err=%v", reason2, msg2.Text(), err)
	}
}

func TestAnthropicStreamingToolUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "key" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("anthropic headers missing")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		// The Anthropic API accepts system as a string or a block array; the
		// official SDK sends the block-array form (enables cache_control).
		sysText := ""
		switch s := body["system"].(type) {
		case string:
			sysText = s
		case []any:
			for _, b := range s {
				if m, ok := b.(map[string]any); ok {
					if txt, ok := m["text"].(string); ok {
						sysText += txt
					}
				}
			}
		}
		if sysText != "sys" {
			t.Errorf("system not mapped: %v", body["system"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":12,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01","name":"bash"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"pwd\"}"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":20}}`,
			`{"type":"message_stop"}`,
		}
		for _, e := range events {
			writeSSEEvent(w, e)
		}
	}))
	defer srv.Close()

	p, err := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL + "/v1/messages", APIKey: "key", Model: "claude-test"})
	if err != nil {
		t.Fatal(err)
	}
	msg, reason, err := collect(t, p, Request{System: "sys", Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil || reason != StopToolUse {
		t.Fatalf("reason=%q err=%v", reason, err)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ID != "toolu_01" || calls[0].ArgumentsJSON != `{"command":"pwd"}` {
		t.Fatalf("bad anthropic calls: %+v", calls)
	}
}

func TestRetryProviderRetries429Not4xxOrContextExceeded(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			http.Error(w, `{"error":{"message":"rate limit"}}`, 429)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	raw, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	p := WithRetry(raw, RetryConfig{MaxRetries: 3, BaseBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond})
	msg, _, err := collect(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil || msg.Text() != "ok" || attempts != 2 {
		t.Fatalf("attempts=%d text=%q err=%v", attempts, msg.Text(), err)
	}
}

func TestOpenAIUsageChunkAfterFinishReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":33,\"completion_tokens\":7}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	for ev, err := range p.Stream(context.Background(), Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}}) {
		if err != nil {
			t.Fatal(err)
		}
		if ev.Kind == EventStop {
			if ev.Usage == nil || ev.Usage.InputTokens != 33 || ev.Usage.OutputTokens != 7 {
				t.Fatalf("usage after finish_reason was dropped: %+v", ev.Usage)
			}
			return
		}
	}
	t.Fatal("no EventStop")
}

func TestAnthropicMultipleThinkingBlocksPreserveSignatures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		evs := []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"first thought"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_A"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"second thought"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"signature_delta","signature":"sig_B"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_x","name":"bash"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`{"type":"message_stop"}`,
		}
		for _, e := range evs {
			writeSSEEvent(w, e)
		}
	}))
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"})
	msg, _, err := collect(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	var ths []Block
	for _, b := range msg.Content {
		if b.Type == BlockThinking {
			ths = append(ths, b)
		}
	}
	if len(ths) != 2 || ths[0].Text != "first thought" || ths[0].ThinkingSignature != "sig_A" || ths[1].ThinkingSignature != "sig_B" {
		t.Fatalf("thinking blocks wrong: %+v", ths)
	}
}
