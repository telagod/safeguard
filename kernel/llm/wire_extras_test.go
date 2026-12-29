package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// captureBody starts an SSE server that records the JSON request body and then
// replies with a minimal valid streaming completion so Stream finishes.
func captureBody(t *testing.T, events ...string) (*httptest.Server, *[]byte, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = raw
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			writeSSEEvent(w, e)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &body, &mu
}

func defaultOpenAISSE() []string {
	return []string{
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`,
		`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
	}
}

func defaultAnthropicSSE() []string {
	return []string{
		`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"c","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	}
}

func TestOpenAIRequestMaxCompletionTokensField(t *testing.T) {
	srv, body, mu := captureBody(t, defaultOpenAISSE()...)
	req := Request{Model: "m", Messages: []Message{NewTextMessage(RoleUser, "hi")}, MaxTokens: 123, MaxTokensField: "max_completion_tokens"}
	p, err := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collectAll(t, p, req); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	var m map[string]any
	_ = json.Unmarshal(*body, &m)
	mu.Unlock()
	if _, ok := m["max_tokens"]; ok {
		t.Fatalf("max_tokens should be omitted when using max_completion_tokens: %v", m)
	}
	if int(m["max_completion_tokens"].(float64)) != 123 {
		t.Fatalf("max_completion_tokens missing")
	}

	// Default stays max_tokens.
	req.MaxTokensField = ""
	if _, err := collectAll(t, p, req); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	m = map[string]any{}
	_ = json.Unmarshal(*body, &m)
	mu.Unlock()
	if int(m["max_tokens"].(float64)) != 123 {
		t.Fatalf("default max_tokens missing: %v", m)
	}
	if _, ok := m["max_completion_tokens"]; ok {
		t.Fatalf("max_completion_tokens should be omitted by default")
	}
}

func TestAnthropicThinkingAndEffort(t *testing.T) {
	srv, body, mu := captureBody(t, defaultAnthropicSSE()...)
	req := Request{Model: "c", Messages: []Message{NewTextMessage(RoleUser, "hi")}, MaxTokens: 4096, ThinkingType: "enabled", ReasoningEffort: "high"}
	p, err := NewProvider(ProviderConfig{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "c", ReasoningEffort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collectAll(t, p, req); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	var m map[string]any
	_ = json.Unmarshal(*body, &m)
	mu.Unlock()
	th, ok := m["thinking"].(map[string]any)
	if !ok || th["type"] != "enabled" {
		t.Fatalf("thinking not sent: %v", m)
	}
	if int(th["budget_tokens"].(float64)) != 3072 {
		t.Fatalf("unexpected thinking budget: %v", th)
	}
	oc, ok := m["output_config"].(map[string]any)
	if !ok || oc["effort"] != "high" {
		t.Fatalf("output_config effort not sent: %v", m)
	}

	req.ThinkingType = "disabled"
	if _, err := collectAll(t, p, req); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	m = map[string]any{}
	_ = json.Unmarshal(*body, &m)
	mu.Unlock()
	if m["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("thinking disabled not sent: %v", m)
	}

	// Empty fields are omitted.
	req2 := Request{Model: "c", Messages: []Message{NewTextMessage(RoleUser, "hi")}, MaxTokens: 100}
	if _, err := collectAll(t, p, req2); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	m = map[string]any{}
	_ = json.Unmarshal(*body, &m)
	mu.Unlock()
	if _, ok := m["thinking"]; ok {
		t.Fatalf("thinking should be omitted when empty: %v", m)
	}
}

func TestOpenAIResponsesReasoningEffort(t *testing.T) {
	srv, body, mu := captureBody(t,
		`{"type":"response.output_text.delta","delta":"ok","output_index":0,"sequence_number":1}`,
		`{"type":"response.completed","sequence_number":2,"response":{"id":"resp_1","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`,
	)
	p, err := NewProvider(ProviderConfig{Format: FormatOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m", ReasoningEffort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collectAll(t, p, Request{Model: "m", Messages: []Message{NewTextMessage(RoleUser, "hi")}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	var m map[string]any
	_ = json.Unmarshal(*body, &m)
	mu.Unlock()
	rc, ok := m["reasoning"].(map[string]any)
	if !ok || rc["effort"] != "high" {
		t.Fatalf("reasoning effort not sent: %v", m)
	}
}

func TestPurposeTag(t *testing.T) {
	ctx := WithPurpose(t.Context(), "compaction")
	if got := PurposeFrom(ctx); got != "compaction" {
		t.Fatalf("PurposeFrom=%q", got)
	}
	if PurposeFrom(nil) != "" {
		t.Fatal("nil ctx must return empty")
	}
}

var _ = context.Background
