package agent

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/db"
)

func sampleCompactionInputs() (*coldGraph, block, map[int64]*db.Node) {
	n1 := &db.Node{ID: 10, Kind: db.KindIntent, State: "done", Payload: json.RawMessage(`{"summary":"Scan /api/login"}`)}
	n2 := &db.Node{ID: 11, Kind: db.KindFact, State: "confirmed", Payload: json.RawMessage(`{"summary":"Login returns 401"}`)}
	g := newColdGraph(
		[]cgNode{
			{ID: 10, Kind: db.KindIntent, State: "done"},
			{ID: 11, Kind: db.KindFact, State: "confirmed"},
		},
		[]cgEdge{
			{From: 10, Rel: db.RelYields, To: 11},
		},
	)
	b := block{Members: []int64{10, 11}}
	return g, b, map[int64]*db.Node{10: n1, 11: n2}
}

// Regression for #550: compaction must not hardcode thinking={"type":"disabled"},
// which Claude Sonnet 5.5 rejects with HTTP 400 invalid_request_error.
func TestCompactorCompressDoesNotSendThinkingDisabled(t *testing.T) {
	var (
		mu     sync.Mutex
		bodies []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
		if th, ok := m["thinking"].(map[string]any); ok && th["type"] == "disabled" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"To turn thinking off on this model, send \"thinking\": {\"type\": \"between_tools\"} instead of {\"type\": \"disabled\"}. The model does not think before responding."}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"Consolidated summary (#10,#11)."}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:  llm.FormatAnthropic,
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "claude-sonnet-5-5",
	})
	if err != nil {
		t.Fatal(err)
	}

	c := NewCompactor(prov, "claude-sonnet-5-5")
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil {
		t.Fatalf("compress failed: %v", err)
	}
	if got != "Consolidated summary (#10,#11)." {
		t.Fatalf("unexpected compressed body: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("expected 1 request, got %d", len(bodies))
	}
	if _, hasThinking := bodies[0]["thinking"]; hasThinking {
		t.Fatalf("compaction request must not send rejected thinking parameter when profile has none: %+v", bodies[0]["thinking"])
	}
}

// Regression for #550: if a profile itself sets ThinkingType="disabled" and the
// provider returns the Anthropic 400 requesting thinking.type="between_tools",
// compaction retries once with "between_tools" and succeeds.
func TestCompactorCompressRetriesWithBetweenToolsOnAnthropic400(t *testing.T) {
	var (
		mu            sync.Mutex
		thinkingTypes []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		tt := ""
		if th, ok := m["thinking"].(map[string]any); ok {
			tt, _ = th["type"].(string)
		}
		mu.Lock()
		thinkingTypes = append(thinkingTypes, tt)
		mu.Unlock()
		if tt == "disabled" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"To turn thinking off on this model, send \"thinking\": {\"type\": \"between_tools\"} instead of {\"type\": \"disabled\"}."}}`))
			return
		}
		if tt != "between_tools" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"unexpected thinking mode"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_2","type":"message","role":"assistant","content":[{"type":"text","text":"Summary via between_tools (#10,#11)."}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:       llm.FormatAnthropic,
		BaseURL:      srv.URL,
		APIKey:       "test-key",
		Model:        "claude-sonnet-5-5",
		ThinkingType: "disabled",
	})
	if err != nil {
		t.Fatal(err)
	}

	c := NewCompactor(prov, "claude-sonnet-5-5")
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil {
		t.Fatalf("compress failed on between_tools fallback: %v", err)
	}
	if got != "Summary via between_tools (#10,#11)." {
		t.Fatalf("unexpected compressed body: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(thinkingTypes) != 2 || thinkingTypes[0] != "disabled" || thinkingTypes[1] != "between_tools" {
		t.Fatalf("expected thinking sequence [disabled between_tools], got %v", thinkingTypes)
	}
}

func TestCompactorCompressRejectsTruncatedStopReason(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_3","type":"message","role":"assistant","content":[{"type":"text","text":"Partial digest cut off mid-"}],"stop_reason":"max_tokens","usage":{"input_tokens":10,"output_tokens":1500}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:  llm.FormatAnthropic,
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "claude-opus-4-8",
	})
	if err != nil {
		t.Fatal(err)
	}

	c := NewCompactor(prov, "claude-opus-4-8")
	g, b, nodes := sampleCompactionInputs()
	if _, err := c.compress(context.Background(), g, b, nodes); err == nil {
		t.Fatal("expected error when compaction reply stops with max_tokens, got nil")
	}
	if calls != 2 {
		t.Fatalf("truncated summary retry calls = %d, want 2 (initial 1500 + escalation 8192)", calls)
	}
}

type streamingCompactionProvider struct {
	streamCalls   int
	completeCalls int
}

func (p *streamingCompactionProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		p.streamCalls++
		for _, ev := range []llm.StreamEvent{
			{Type: llm.SEThinkingDelta, Text: "thinking"},
			{Type: llm.SETextDelta, Text: "Streamed digest (#10,#11)."},
			{Type: llm.SEMessageDelta, StopReason: "end_turn"},
			{Type: llm.SEMessageStop},
		} {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func (p *streamingCompactionProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.completeCalls++
	return llm.Message{}, "", llm.Usage{}, context.DeadlineExceeded
}

func TestCompactorUsesStreamingWhenProfileStreams(t *testing.T) {
	prov := &streamingCompactionProvider{}
	c := NewCompactor(prov, "model")
	c.SetStreaming(func() bool { return true })
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil || got != "Streamed digest (#10,#11)." {
		t.Fatalf("compress streamed = %q, %v", got, err)
	}
	if prov.streamCalls != 1 || prov.completeCalls != 0 {
		t.Fatalf("calls stream=%d complete=%d, want 1/0", prov.streamCalls, prov.completeCalls)
	}
}

func TestCompactorCompressRetriesPartialTruncationWithLargerCap(t *testing.T) {
	var (
		mu        sync.Mutex
		maxTokens []int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mt := int(m["max_tokens"].(float64))
		mu.Lock()
		maxTokens = append(maxTokens, mt)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if mt <= 1500 {
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"Partial cut off"}],"stop_reason":"max_tokens","usage":{"input_tokens":10,"output_tokens":1500}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"msg_2","type":"message","role":"assistant","content":[{"type":"text","text":"Complete digest (#10,#11)."}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":40}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:  llm.FormatAnthropic,
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "claude-opus-4-8",
	})
	if err != nil {
		t.Fatal(err)
	}
	c := NewCompactor(prov, "claude-opus-4-8")
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil || got != "Complete digest (#10,#11)." {
		t.Fatalf("compress = %q, %v", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(maxTokens) != 2 || maxTokens[0] != 1500 || maxTokens[1] != 8192 {
		t.Fatalf("max_tokens sequence = %v, want [1500 8192]", maxTokens)
	}
}

func TestCompactorCompressEscalatesEmptyReasoningMaxTokens(t *testing.T) {
	var (
		mu        sync.Mutex
		maxTokens []int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mt := int(m["max_output_tokens"].(float64))
		mu.Lock()
		maxTokens = append(maxTokens, mt)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if mt <= 1500 {
			_, _ = w.Write([]byte(`{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"reasoning","summary":[]}],"usage":{"input_tokens":10,"output_tokens":1500}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"resp_2","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Consolidated summary (#10,#11)."}]}],"usage":{"input_tokens":10,"output_tokens":20}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:          llm.FormatOpenAIResponses,
		BaseURL:         srv.URL,
		APIKey:          "test-key",
		Model:           "qwen4",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}

	c := NewCompactor(prov, "qwen4")
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil {
		t.Fatalf("compress failed on empty max_tokens escalation: %v", err)
	}
	if got != "Consolidated summary (#10,#11)." {
		t.Fatalf("unexpected compressed body: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(maxTokens) != 2 || maxTokens[0] != 1500 || maxTokens[1] != 8192 {
		t.Fatalf("expected max_output_tokens [1500 8192], got %v", maxTokens)
	}
}
