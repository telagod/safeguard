// Package llm provides vendor-neutral message, tool and streaming types plus
// OpenAI-compatible and Anthropic Messages streaming providers.
package llm

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"strings"
	"time"
)

// Role identifies the author of a message on the wire.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// BlockKind identifies a content block inside an assistant or user message.
type BlockKind string

const (
	BlockText       BlockKind = "text"
	BlockThinking   BlockKind = "thinking"
	BlockToolCall   BlockKind = "tool_call"
	BlockToolResult BlockKind = "tool_result"
)

// Block is one content block of a message.
//
// For BlockToolCall: ID, Name and ArgumentsJSON are set (ArgumentsJSON is a
// JSON object string). For BlockToolResult: ToolCallID, Content and IsError
// are set. ThinkingSignature preserves provider-signed thinking blocks so
// Anthropic extended thinking can be replayed verbatim on later steps.
type Block struct {
	Type              BlockKind `json:"type"`
	Text              string    `json:"text,omitempty"`
	ID                string    `json:"id,omitempty"`
	Name              string    `json:"name,omitempty"`
	ArgumentsJSON     string    `json:"arguments_json,omitempty"`
	ToolCallID        string    `json:"tool_call_id,omitempty"`
	Content           string    `json:"content,omitempty"`
	IsError           bool      `json:"is_error,omitempty"`
	ThinkingSignature string    `json:"thinking_signature,omitempty"`
}

// TextBlock is a convenience constructor for a text block.
func TextBlock(s string) Block { return Block{Type: BlockText, Text: s} }

// ToolCallBlock builds a tool call block.
func ToolCallBlock(id, name, argsJSON string) Block {
	if strings.TrimSpace(argsJSON) == "" {
		argsJSON = "{}"
	}
	return Block{Type: BlockToolCall, ID: id, Name: name, ArgumentsJSON: argsJSON}
}

// Message is a single turn in conversation history.
type Message struct {
	Role    Role    `json:"role"`
	Content []Block `json:"content"`
}

// NewTextMessage constructs a user or assistant text message.
func NewTextMessage(role Role, text string) Message {
	return Message{Role: role, Content: []Block{TextBlock(text)}}
}

// Text returns the concatenated text blocks of the message.
func (m Message) Text() string {
	var sb strings.Builder
	for _, b := range m.Content {
		if b.Type == BlockText {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// ToolCalls returns all tool call blocks in order.
func (m Message) ToolCalls() []Block {
	var out []Block
	for _, b := range m.Content {
		if b.Type == BlockToolCall {
			out = append(out, b)
		}
	}
	return out
}

// ToolDef is a tool schema sent on the wire.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Usage reports token consumption for one model call.
type Usage struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64 `json:"cache_write_tokens,omitempty"`
}

// StopReason is the normalized terminal reason reported by the model.
type StopReason string

const (
	StopEndTurn   StopReason = "end_turn"   // no more tool calls / natural end
	StopToolUse   StopReason = "tool_use"   // model requested tool calls
	StopMaxTokens StopReason = "max_tokens" // hit output token limit
	StopOther     StopReason = "other"
)

// Request is one model invocation. Messages never contains system messages:
// System carries the frozen system prompt string separately, keeping the
// system header cache-stable across steps.
type Request struct {
	Model           string    `json:"model"`
	System          string    `json:"system"`
	Messages        []Message `json:"messages"`
	Tools           []ToolDef `json:"tools,omitempty"`
	MaxTokens       int       `json:"max_tokens,omitempty"`
	ReasoningEffort string    `json:"reasoning_effort,omitempty"`
	Temperature     *float64  `json:"temperature,omitempty"`
	// ThinkingType controls an explicit thinking switch: "" = not sent,
	// "disabled" = send disabled, "enabled" = send enabled with a budget.
	ThinkingType string `json:"thinking_type,omitempty"`
	// ThinkingBudget is the Anthropic thinking budget_tokens when enabled
	// (0 = derive from MaxTokens).
	ThinkingBudget int `json:"thinking_budget,omitempty"`
	// MaxTokensField selects the OpenAI field that carries the output cap:
	// "" or "max_tokens" (default) vs "max_completion_tokens".
	MaxTokensField string `json:"max_tokens_field,omitempty"`
	// PromptCacheKey overrides gateway prompt_cache_key when non-empty.
	PromptCacheKey string `json:"-"`
}

// StreamEventKind classifies streamed model events.
type StreamEventKind string

const (
	EventTextDelta     StreamEventKind = "text_delta"
	EventThinkingDelta StreamEventKind = "thinking_delta"
	EventToolCallStart StreamEventKind = "tool_call_start"
	EventToolCallDelta StreamEventKind = "tool_call_delta"
	EventUsage         StreamEventKind = "usage"
	EventStop          StreamEventKind = "stop"
)

// StreamEvent is one streamed delta. A provider emits:
//   - zero or more TextDelta / ThinkingDelta
//   - for each tool call: one ToolCallStart (ID, Name) then ToolCallDelta
//     events carrying ArgumentsJSON fragments in order
//   - optional Usage (also merged into Stop) and a final Stop event carrying
//     the accumulated full assistant Message and StopReason.
type StreamEvent struct {
	Kind       StreamEventKind
	Text       string
	Index      int
	ID         string
	Name       string
	Usage      *Usage
	StopReason StopReason
	Message    Message // populated on EventStop
}

// Provider streams a single model response. Callers own retry/compaction.
type Provider interface {
	Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error]
}

// Error describes a failed LLM HTTP or transport call.
type Error struct {
	// Type preserves the provider error subtype (e.g. Anthropic
	// "overloaded_error", "invalid_request_error", "authentication_error";
	// OpenAI error "type"/"code" when available) so callers can distinguish
	// transient from permanent failures without parsing Message.
	Type            string
	StatusCode      int
	Message         string
	Body            string
	Retryable       bool
	ContextExceeded bool
	// RetryAfter is the server-requested cooldown from Retry-After header (0 = none).
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "llm request failed"
}

func (e *Error) Unwrap() error { return e.Err }

// IsContextExceeded reports whether the error is a prompt/context length
// rejection that can be recovered by compacting context and retrying.
func IsContextExceeded(err error) bool {
	var le *Error
	if errors.As(err, &le) {
		if le.ContextExceeded {
			return true
		}
		// Stream error events may surface the provider subtype without a
		// pre-set ContextExceeded flag; recognize the canonical Anthropic/OpenAI
		// subtypes so compaction still triggers.
		switch le.Type {
		case "request_too_large", "context_length_exceeded":
			return true
		}
	}
	return false
}

// HTTPClient returns a non-nil http.Client for the given timeout override.
func HTTPClient(custom *http.Client) *http.Client {
	if custom != nil {
		return custom
	}
	return &http.Client{}
}
