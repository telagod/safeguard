package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// writeSSEEvent writes one SSE frame. Anthropic's real stream carries an
// "event:" line with the payload's top-level type, and the official SDK
// dispatches on it (data-only lines are ignored); emit it when present.
func writeSSEEvent(w http.ResponseWriter, e string) {
	var probe struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(e), &probe) == nil && probe.Type != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", probe.Type)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", e)
}

func sseServer(t *testing.T, events ...string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			writeSSEEvent(w, e)
		}
	}))
}

func collectAll(t *testing.T, p Provider, req Request) ([]StreamEvent, error) {
	t.Helper()
	var evs []StreamEvent
	for ev, err := range p.Stream(context.Background(), req) {
		if err != nil {
			return evs, err
		}
		evs = append(evs, ev)
	}
	return evs, nil
}

// --- Finding: Anthropic mid-stream error classification ---

func TestAnthropicMidStreamErrorClassification(t *testing.T) {
	cases := []struct {
		errType   string
		wantRetry bool
		wantCtxEx bool
		detail    string
	}{
		{"overloaded_error", true, false, "Overloaded"},
		{"api_error", true, false, "Internal error"},
		{"rate_limit_error", true, false, "rate limit"},
		{"invalid_request_error", false, false, "bad request"},
		{"authentication_error", false, false, "invalid api key"},
		{"permission_error", false, false, "not permitted"},
		{"request_too_large", false, true, "request too large"},
	}
	for _, tc := range cases {
		t.Run(tc.errType, func(t *testing.T) {
			srv := sseServer(t,
				`{"type":"message_start","message":{"usage":{"input_tokens":1,"output_tokens":0}}}`,
				fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":%q}}`, tc.errType, tc.detail),
			)
			defer srv.Close()
			p, err := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
			var le *Error
			if !errors.As(err, &le) {
				t.Fatalf("expected *Error, got %v", err)
			}
			if le.Retryable != tc.wantRetry {
				t.Fatalf("Retryable=%v want %v", le.Retryable, tc.wantRetry)
			}
			if le.ContextExceeded != tc.wantCtxEx {
				t.Fatalf("ContextExceeded=%v want %v", le.ContextExceeded, tc.wantCtxEx)
			}
			if le.Type != tc.errType {
				t.Fatalf("Type=%q want %q", le.Type, tc.errType)
			}
			if !strings.Contains(le.Message, tc.errType) || !strings.Contains(le.Message, tc.detail) {
				t.Fatalf("message %q should preserve subtype and detail", le.Message)
			}
		})
	}
}

func TestAnthropicInvalidRequestErrorNotRetried(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSEEvent(w, `{"type":"message_start","message":{"usage":{"input_tokens":1,"output_tokens":0}}}`)
		writeSSEEvent(w, `{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`)
	}))
	defer srv.Close()
	raw, _ := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"})
	p := WithRetry(raw, RetryConfig{MaxRetries: 4, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	_, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatal("expected error")
	}
	if n := atomic.LoadInt32(&attempts); n != 1 {
		t.Fatalf("non-retryable invalid_request_error was retried %d times", n)
	}
}

// --- Finding: usage accounting ---

func TestAnthropicUsageIncludesCacheTokens(t *testing.T) {
	srv := sseServer(t,
		`{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":0,"cache_read_input_tokens":100,"cache_creation_input_tokens":40}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	)
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"})
	evs, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	var u *Usage
	for _, ev := range evs {
		if ev.Kind == EventStop && ev.Usage != nil {
			u = ev.Usage
		}
	}
	if u == nil {
		t.Fatal("no usage in EventStop")
	}
	// Total prompt tokens = input_tokens(10) + cache_read(100) + cache_write(40).
	if u.InputTokens != 150 || u.CacheReadTokens != 100 || u.CacheWriteTokens != 40 || u.OutputTokens != 5 {
		t.Fatalf("usage = %+v, want Input=150 CacheRead=100 CacheWrite=40 Output=5", *u)
	}
}

func TestOpenAIDeepSeekCacheAlias(t *testing.T) {
	srv := sseServer(t,
		`{"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":3,"prompt_cache_hit_tokens":12,"prompt_cache_miss_tokens":8}}`,
		`[DONE]`,
	)
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	evs, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	var u *Usage
	for _, ev := range evs {
		if ev.Kind == EventStop && ev.Usage != nil {
			u = ev.Usage
		}
	}
	if u == nil || u.CacheReadTokens != 12 || u.InputTokens != 20 {
		t.Fatalf("usage = %+v, want CacheRead=12 Input=20", u)
	}
}

// --- Finding: clean EOF without stop marker ---

func TestOpenAIEOFWithoutStopMarkerErrors(t *testing.T) {
	srv := sseServer(t,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"bash","arguments":"{\"comm"}}]}}]}`,
	)
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	evs, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatalf("expected error for truncated stream, got events=%+v", evs)
	}
	var le *Error
	if !errors.As(err, &le) || !le.Retryable {
		t.Fatalf("expected retryable *Error, got %v", err)
	}
	for _, ev := range evs {
		if ev.Kind == EventStop {
			t.Fatalf("must not synthesize EventStop on truncated stream")
		}
	}
}

func TestAnthropicEOFWithoutStopMarkerErrors(t *testing.T) {
	srv := sseServer(t,
		`{"type":"message_start","message":{"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
	)
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"})
	evs, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatalf("expected error for truncated anthropic stream, events=%+v", evs)
	}
	var le *Error
	if !errors.As(err, &le) || !le.Retryable {
		t.Fatalf("expected retryable *Error, got %v", err)
	}
}

func TestOpenAIFinishReasonThenEOFIsComplete(t *testing.T) {
	// Server sends finish_reason then closes EOF without [DONE]: valid completion.
	srv := sseServer(t,
		`{"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`,
	)
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	msg, reason, err := collect(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil || reason != StopEndTurn || msg.Text() != "done" {
		t.Fatalf("reason=%q text=%q err=%v", reason, msg.Text(), err)
	}
}

func TestOpenAIDoneWithoutFinishReasonIsComplete(t *testing.T) {
	srv := sseServer(t,
		`{"choices":[{"index":0,"delta":{"content":"done"}}]}`,
		`[DONE]`,
	)
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	msg, reason, err := collect(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil || reason != StopEndTurn || msg.Text() != "done" {
		t.Fatalf("reason=%q text=%q err=%v", reason, msg.Text(), err)
	}
}

func TestOpenAIDoneAfterTruncatedToolCallJSONIsCompletePerProtocol(t *testing.T) {
	// Per the stream-completion rule, [DONE] is an explicit terminal marker even
	// without finish_reason; the truncated-tool-call safety comes from the
	// max_tokens strip path, not from rejecting [DONE].
	srv := sseServer(t,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"bash","arguments":"{\"comm"}}]}}]}`,
		`[DONE]`,
	)
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	msg, reason, err := collect(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil || reason != StopToolUse {
		t.Fatalf("reason=%q err=%v", reason, err)
	}
	if len(msg.ToolCalls()) != 1 || msg.ToolCalls()[0].Name != "bash" {
		t.Fatalf("tool calls = %+v", msg.ToolCalls())
	}
}

// --- Finding: retry mid-stream ---

// scriptedProvider emits a fixed sequence per attempt.
type scriptedProvider struct {
	attempts   int32
	perAttempt func(n int) []struct {
		ev  StreamEvent
		err error
	}
}

func (s *scriptedProvider) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		n := int(atomic.AddInt32(&s.attempts, 1))
		for _, item := range s.perAttempt(n) {
			if item.err != nil {
				yield(StreamEvent{}, item.err)
				return
			}
			if !yield(item.ev, nil) {
				return
			}
		}
	}
}

func TestRetryUsageOnlyEventDoesNotSuppressRetry(t *testing.T) {
	type item = struct {
		ev  StreamEvent
		err error
	}
	u := &Usage{InputTokens: 5}
	prov := &scriptedProvider{perAttempt: func(n int) []item {
		if n == 1 {
			return []item{
				{ev: StreamEvent{Kind: EventUsage, Usage: u}},
				{err: &Error{Message: "connection reset", Retryable: true}},
			}
		}
		return []item{
			{ev: StreamEvent{Kind: EventTextDelta, Text: "ok"}},
			{ev: StreamEvent{Kind: EventStop, StopReason: StopEndTurn, Message: NewTextMessage(RoleAssistant, "ok")}},
		}
	}}
	p := WithRetry(prov, RetryConfig{MaxRetries: 2, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	msg, reason, err := collect(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil || reason != StopEndTurn || msg.Text() != "ok" {
		t.Fatalf("reason=%q text=%q err=%v", reason, msg.Text(), err)
	}
	if got := atomic.LoadInt32(&prov.attempts); got != 2 {
		t.Fatalf("expected retry after usage-only event, attempts=%d", got)
	}
}

func TestRetryDoesNotRetryAfterTextDeltaEmitted(t *testing.T) {
	type item = struct {
		ev  StreamEvent
		err error
	}
	prov := &scriptedProvider{perAttempt: func(n int) []item {
		return []item{
			{ev: StreamEvent{Kind: EventTextDelta, Text: "partial"}},
			{err: &Error{Message: "connection reset", Retryable: true}},
		}
	}}
	p := WithRetry(prov, RetryConfig{MaxRetries: 3, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	_, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatal("expected surfaced mid-stream error")
	}
	if got := atomic.LoadInt32(&prov.attempts); got != 1 {
		t.Fatalf("mid-stream content error must not retry; attempts=%d", got)
	}
}

func TestRetryToolCallStartCountsAsEmitted(t *testing.T) {
	type item = struct {
		ev  StreamEvent
		err error
	}
	prov := &scriptedProvider{perAttempt: func(n int) []item {
		return []item{
			{ev: StreamEvent{Kind: EventToolCallStart, Index: 0, ID: "c1", Name: "bash"}},
			{err: &Error{Message: "reset", Retryable: true}},
		}
	}}
	p := WithRetry(prov, RetryConfig{MaxRetries: 3, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	_, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&prov.attempts); got != 1 {
		t.Fatalf("tool call start is meaningful content; attempts=%d", got)
	}
}

// --- Finding: Anthropic invalid JSON tool arguments ---

func TestAnthropicInvalidToolArgumentsFallBackToEmptyObject(t *testing.T) {
	srv, body, mu := captureBody(t, defaultAnthropicSSE()...)
	p, err := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{
		Messages: []Message{
			NewTextMessage(RoleUser, "hi"),
			{Role: RoleAssistant, Content: []Block{ToolCallBlock("c1", "bash", `{"command":"rm -`)}},
		},
	}
	if _, err := collectAll(t, p, req); err != nil {
		t.Fatalf("invalid tool args must not fail the call: %v", err)
	}
	mu.Lock()
	var parsed struct {
		Messages []struct {
			Content []struct {
				Type  string         `json:"type"`
				Input map[string]any `json:"input"`
			} `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(*body, &parsed)
	mu.Unlock()
	found := false
	for _, m := range parsed.Messages {
		for _, c := range m.Content {
			if c.Type == "tool_use" {
				found = true
				if len(c.Input) != 0 {
					t.Fatalf("invalid tool args must fall back to {}: %v", c.Input)
				}
			}
		}
	}
	if !found {
		t.Fatalf("tool_use block missing in wire body")
	}
}

func TestAnthropicSchemaStripsRootCombinators(t *testing.T) {
	srv, body, mu := captureBody(t, defaultAnthropicSSE()...)
	p, err := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{
		"type":       "object",
		"properties": map[string]any{"a": map[string]any{"type": "string"}},
		"required":   []string{"a"},
		"oneOf":      []any{map[string]any{"required": []string{"a"}}},
		"anyOf":      []any{map[string]any{"required": []string{"a"}}},
		"allOf":      []any{map[string]any{"type": "object"}},
	}
	req := Request{Tools: []ToolDef{{Name: "t", Parameters: schema}}}
	if _, err := collectAll(t, p, req); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	var parsed struct {
		Tools []struct {
			InputSchema map[string]any `json:"input_schema"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(*body, &parsed)
	mu.Unlock()
	if len(parsed.Tools) != 1 {
		t.Fatalf("tools=%d", len(parsed.Tools))
	}
	is := parsed.Tools[0].InputSchema
	for _, k := range []string{"oneOf", "anyOf", "allOf"} {
		if _, ok := is[k]; ok {
			t.Fatalf("root %s should be stripped: %v", k, is)
		}
	}
	if is["type"] != "object" {
		t.Fatalf("type lost: %v", is)
	}
	if _, ok := is["properties"]; !ok {
		t.Fatalf("properties lost: %v", is)
	}
	// Original schema must not be mutated.
	if _, ok := schema["oneOf"]; !ok {
		t.Fatal("input schema was mutated")
	}
}

// --- Deadlock safety: concurrent stream consumption with timeout ---

func TestStreamRespectsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	p, _ := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, err := range p.Stream(ctx, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}}) {
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream hung after context timeout")
	}
}
