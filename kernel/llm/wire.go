package llm

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ---------------------------------------------------------------------------
// OpenAI Chat Completions wire encoding & SSE accumulation
// ---------------------------------------------------------------------------

type openAIRequest struct {
	Model               string          `json:"model"`
	Messages            []openAIMessage `json:"messages"`
	Tools               []openAITool    `json:"tools,omitempty"`
	MaxTokens           int             `json:"max_tokens,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Stream              bool            `json:"stream"`
	StreamOptions       map[string]any  `json:"stream_options,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
}

type openAIMessage struct {
	Role             string           `json:"role"`
	Content          any              `json:"content"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	ToolCalls        []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string           `json:"tool_call_id,omitempty"`
}

type openAITool struct {
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

type openAIFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type openAIToolCall struct {
	Index    int                `json:"index,omitempty"`
	ID       string             `json:"id,omitempty"`
	Type     string             `json:"type,omitempty"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

func buildOpenAIRequest(req Request) ([]byte, error) {
	msgs := make([]openAIMessage, 0, len(req.Messages)+1)
	if strings.TrimSpace(req.System) != "" {
		msgs = append(msgs, openAIMessage{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleTool:
			for _, b := range m.Content {
				if b.Type == BlockToolResult {
					content := b.Content
					if content == "" {
						content = "(no output)"
					}
					msgs = append(msgs, openAIMessage{
						Role: "tool", ToolCallID: b.ToolCallID, Content: content,
					})
				}
			}
		case RoleAssistant:
			var om openAIMessage
			om.Role = "assistant"
			var text, reasoning strings.Builder
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					text.WriteString(b.Text)
				case BlockThinking:
					reasoning.WriteString(b.Text)
				case BlockToolCall:
					om.ToolCalls = append(om.ToolCalls, openAIToolCall{
						ID: b.ID, Type: "function",
						Function: openAIFunctionCall{Name: b.Name, Arguments: nonEmptyJSON(b.ArgumentsJSON)},
					})
				}
			}
			if text.Len() > 0 {
				om.Content = text.String()
			} else {
				om.Content = "" // DeepSeek requires content string (not null) on tool-call turns
			}
			if len(om.ToolCalls) > 0 && reasoning.Len() > 0 {
				om.ReasoningContent = reasoning.String()
			}
			msgs = append(msgs, om)
		case RoleUser:
			// User messages may carry text blocks (tool results handled above).
			var parts []map[string]any
			var plain strings.Builder
			simple := true
			for _, b := range m.Content {
				if b.Type != BlockText {
					simple = false
					break
				}
			}
			if simple {
				for _, b := range m.Content {
					plain.WriteString(b.Text)
				}
				msgs = append(msgs, openAIMessage{Role: "user", Content: plain.String()})
				continue
			}
			_ = parts
		case RoleSystem:
			msgs = append(msgs, openAIMessage{Role: "system", Content: m.Text()})
		}
	}
	tools := make([]openAITool, 0, len(req.Tools))
	for _, t := range req.Tools {
		params := t.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, openAITool{
			Type: "function",
			Function: openAIFunction{
				Name: t.Name, Description: t.Description, Parameters: params,
			},
		})
	}
	wire := openAIRequest{
		Model: req.Model, Messages: msgs,
		Stream: true, StreamOptions: map[string]any{"include_usage": true},
		ReasoningEffort: req.ReasoningEffort, Temperature: req.Temperature,
	}
	switch req.MaxTokensField {
	case "max_completion_tokens":
		wire.MaxCompletionTokens = req.MaxTokens
	default:
		wire.MaxTokens = req.MaxTokens
	}
	if len(tools) > 0 {
		wire.Tools = tools
	}
	return json.Marshal(wire)
}

func nonEmptyJSON(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

type openAIChunk struct {
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role             string  `json:"role"`
			Content          *string `json:"content"`
			ReasoningContent *string `json:"reasoning_content"`
			Reasoning        *string `json:"reasoning"`
			ToolCalls        []struct {
				Index    *int   `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens          int64 `json:"prompt_tokens"`
		CompletionTokens      int64 `json:"completion_tokens"`
		TotalTokens           int64 `json:"total_tokens"`
		PromptCacheHitTokens  int64 `json:"prompt_cache_hit_tokens"`
		PromptCacheMissTokens int64 `json:"prompt_cache_miss_tokens"`
		PromptTokensDetails   *struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

type toolCallAccum struct {
	id, name string
	args     strings.Builder
}

type streamAccumulator struct {
	format       Format
	text         strings.Builder
	thinkBlocks  map[int]*thinkingAccum
	thinkingOrd  []int
	calls        map[int]*toolCallAccum
	order        []int
	stop         StopReason
	usage        Usage
	startedCall  map[int]bool
	terminalSent bool
	sawExplicit  bool
}

type thinkingAccum struct {
	text, sig string
}

func (s *streamAccumulator) start(f Format) {
	s.format = f
	s.calls = map[int]*toolCallAccum{}
	s.thinkBlocks = map[int]*thinkingAccum{}
	s.thinkingOrd = nil
	s.startedCall = map[int]bool{}
	s.stop = StopEndTurn
}

func (s *streamAccumulator) feed(data []byte) ([]StreamEvent, bool, error) {
	if s.format == FormatOpenAI {
		return s.feedOpenAI(data)
	}
	return s.feedAnthropic(data)
}

func (s *streamAccumulator) feedOpenAI(data []byte) ([]StreamEvent, bool, error) {
	var ch openAIChunk
	if err := json.Unmarshal(data, &ch); err != nil {
		return nil, false, fmt.Errorf("decode openai stream chunk: %w (payload %.200s)", err, data)
	}
	if ch.Usage != nil {
		s.usage.InputTokens = ch.Usage.PromptTokens
		s.usage.OutputTokens = ch.Usage.CompletionTokens
		if ch.Usage.PromptTokensDetails != nil && ch.Usage.PromptTokensDetails.CachedTokens > 0 {
			s.usage.CacheReadTokens = ch.Usage.PromptTokensDetails.CachedTokens
		} else if ch.Usage.PromptCacheHitTokens > 0 {
			// DeepSeek-compatible alias: prompt_cache_hit_tokens / prompt_cache_miss_tokens.
			s.usage.CacheReadTokens = ch.Usage.PromptCacheHitTokens
		}
	}
	var out []StreamEvent
	for _, c := range ch.Choices {
		if (c.Delta.ReasoningContent != nil && *c.Delta.ReasoningContent != "") || (c.Delta.Reasoning != nil && *c.Delta.Reasoning != "") {
			rc := ""
			if c.Delta.ReasoningContent != nil {
				rc = *c.Delta.ReasoningContent
			} else {
				rc = *c.Delta.Reasoning
			}
			tb := s.thinkBlocks[-1]
			if tb == nil {
				tb = &thinkingAccum{}
				s.thinkBlocks[-1] = tb
				s.thinkingOrd = append([]int{-1}, s.thinkingOrd...)
			}
			tb.text += rc
			out = append(out, StreamEvent{Kind: EventThinkingDelta, Text: rc})
		}
		if c.Delta.Content != nil && *c.Delta.Content != "" {
			s.text.WriteString(*c.Delta.Content)
			out = append(out, StreamEvent{Kind: EventTextDelta, Text: *c.Delta.Content})
		}
		for i, tc := range c.Delta.ToolCalls {
			idx := i
			if tc.Index != nil {
				idx = *tc.Index
			}
			acc, ok := s.calls[idx]
			if !ok {
				acc = &toolCallAccum{}
				s.calls[idx] = acc
				s.order = append(s.order, idx)
			}
			if tc.ID != "" {
				acc.id = tc.ID
			}
			if tc.Function.Name != "" {
				acc.name += tc.Function.Name
			}
			if !s.startedCall[idx] && (acc.id != "" || acc.name != "") {
				s.startedCall[idx] = true
				out = append(out, StreamEvent{Kind: EventToolCallStart, Index: idx, ID: acc.id, Name: acc.name})
			}
			if tc.Function.Arguments != "" {
				acc.args.WriteString(tc.Function.Arguments)
				out = append(out, StreamEvent{Kind: EventToolCallDelta, Index: idx, Text: tc.Function.Arguments})
			}
		}
		if c.FinishReason != nil {
			s.stop = normalizeOpenAIStop(*c.FinishReason)
			s.sawExplicit = true
		}
	}
	if ch.Usage != nil {
		u := s.usage
		out = append(out, StreamEvent{Kind: EventUsage, Usage: &u})
	}
	return out, s.sawExplicit, nil
}

func normalizeOpenAIStop(r string) StopReason {
	switch r {
	case "tool_calls":
		return StopToolUse
	case "length":
		return StopMaxTokens
	case "stop":
		return StopEndTurn
	default:
		return StopOther
	}
}

func (s *streamAccumulator) message() Message {
	var blocks []Block
	for _, idx := range s.thinkingOrd {
		if tb := s.thinkBlocks[idx]; tb != nil && (tb.text != "" || tb.sig != "") {
			blocks = append(blocks, Block{Type: BlockThinking, Text: tb.text, ThinkingSignature: tb.sig})
		}
	}
	if s.text.Len() > 0 {
		blocks = append(blocks, TextBlock(s.text.String()))
	}
	sort.Ints(s.order)
	for _, idx := range s.order {
		c := s.calls[idx]
		if c == nil {
			continue
		}
		id := c.id
		if id == "" {
			id = fmt.Sprintf("toolu_go_%d", idx)
		}
		blocks = append(blocks, ToolCallBlock(id, c.name, c.args.String()))
	}
	if len(blocks) == 0 {
		blocks = append(blocks, TextBlock(""))
	}
	return Message{Role: RoleAssistant, Content: blocks}
}

// finalize emits the terminal EventStop once the stream has ended. A stream is
// complete only if it carried an explicit stop marker: an OpenAI finish_reason
// / Anthropic message_delta stop_reason (sawExplicit) OR, for OpenAI, a
// [DONE] sentinel (sawDone). A bare clean EOF with neither marker is a
// truncated stream: it returns a retryable error instead of synthesizing a
// partial completed turn.
func (s *streamAccumulator) finalize(sawDone bool) ([]StreamEvent, error) {
	if s.terminalSent {
		return nil, nil
	}
	s.terminalSent = true
	if !s.complete(sawDone) {
		// Clean EOF (or a bare [DONE]) without any finish_reason / stop_reason
		// / message_stop marker: the upstream stream was cut off. Surface a
		// retryable error instead of synthesizing a partial "completed" turn
		// (e.g. truncated tool-call JSON).
		return nil, &Error{
			Message:   "stream ended before completion (no stop marker)",
			Retryable: true,
		}
	}
	if s.ToolCalls() > 0 && s.stop == StopEndTurn {
		s.stop = StopToolUse
	}
	msg := s.message()
	u := s.usage
	var evs []StreamEvent
	evs = append(evs, StreamEvent{Kind: EventStop, StopReason: s.stop, Message: msg, Usage: &u})
	return evs, nil
}

// ToolCalls returns accumulated tool call count (helper for finalize).
func (s *streamAccumulator) ToolCalls() int { return len(s.order) }

// complete reports whether the stream reached a recognized explicit terminal
// marker. For OpenAI: finish_reason (sawExplicit) or [DONE] (sawDone). For
// Anthropic: message_delta stop_reason or message_stop (sawExplicit).
// Only streams that saw NEITHER finish_reason NOR [DONE] (OpenAI) or neither
// stop_reason NOR message_stop (Anthropic) are considered truncated.
func (s *streamAccumulator) complete(sawDone bool) bool {
	if s.sawExplicit {
		return true
	}
	return s.format == FormatOpenAI && sawDone
}

// ---------------------------------------------------------------------------
// Anthropic Messages wire encoding & SSE accumulation
// ---------------------------------------------------------------------------

type anthropicRequest struct {
	Model        string             `json:"model"`
	MaxTokens    int                `json:"max_tokens"`
	System       string             `json:"system,omitempty"`
	Messages     []anthropicMessage `json:"messages"`
	Tools        []anthropicTool    `json:"tools,omitempty"`
	Stream       bool               `json:"stream"`
	Temperature  *float64           `json:"temperature,omitempty"`
	Thinking     map[string]any     `json:"thinking,omitempty"`
	OutputConfig map[string]any     `json:"output_config,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Input     any    `json:"input,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   any    `json:"content,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

func buildAnthropicRequest(req Request) ([]byte, error) {
	var msgs []anthropicMessage
	// Merge consecutive tool results / user messages as Anthropic requires
	// alternating user/assistant turns with tool_result blocks inside user turns.
	appendTurn := func(role string, blocks []anthropicBlock) {
		if len(blocks) == 0 {
			return
		}
		if len(msgs) > 0 && msgs[len(msgs)-1].Role == role {
			msgs[len(msgs)-1].Content = append(msgs[len(msgs)-1].Content, blocks...)
			return
		}
		msgs = append(msgs, anthropicMessage{Role: role, Content: blocks})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleTool:
			var blocks []anthropicBlock
			for _, b := range m.Content {
				if b.Type == BlockToolResult {
					blocks = append(blocks, anthropicBlock{
						Type: "tool_result", ToolUseID: b.ToolCallID,
						Content: b.Content, IsError: b.IsError,
					})
				}
			}
			appendTurn("user", blocks)
		case RoleUser:
			var blocks []anthropicBlock
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					blocks = append(blocks, anthropicBlock{Type: "text", Text: b.Text})
				case BlockToolResult:
					blocks = append(blocks, anthropicBlock{
						Type: "tool_result", ToolUseID: b.ToolCallID,
						Content: b.Content, IsError: b.IsError,
					})
				}
			}
			appendTurn("user", blocks)
		case RoleAssistant:
			var blocks []anthropicBlock
			for _, b := range m.Content {
				switch b.Type {
				case BlockThinking:
					blocks = append(blocks, anthropicBlock{Type: "thinking", Thinking: b.Text, Signature: b.ThinkingSignature})
				case BlockText:
					blocks = append(blocks, anthropicBlock{Type: "text", Text: b.Text})
				case BlockToolCall:
					raw := nonEmptyJSON(b.ArgumentsJSON)
					var input any
					if err := json.Unmarshal([]byte(raw), &input); err != nil {
						return nil, fmt.Errorf("assistant tool_call %q (%s): invalid JSON arguments: %w", b.Name, b.ID, err)
					}
					if _, ok := input.(map[string]any); !ok {
						return nil, fmt.Errorf("assistant tool_call %q (%s): tool arguments must be a JSON object, got %T", b.Name, b.ID, input)
					}
					blocks = append(blocks, anthropicBlock{Type: "tool_use", ID: b.ID, Name: b.Name, Input: input})
				}
			}
			appendTurn("assistant", blocks)
		}
	}
	var tools []anthropicTool
	for _, t := range req.Tools {
		schema := sanitizeAnthropicSchema(t.Parameters)
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, anthropicTool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	body := anthropicRequest{
		Model: req.Model, MaxTokens: req.MaxTokens, System: req.System,
		Messages: msgs, Tools: tools, Stream: true, Temperature: req.Temperature,
	}
	switch req.ThinkingType {
	case "disabled":
		body.Thinking = map[string]any{"type": "disabled"}
	case "enabled":
		budget := req.ThinkingBudget
		if budget <= 0 {
			budget = req.MaxTokens - 1024
		}
		if budget < 1024 {
			budget = 1024
		}
		body.Thinking = map[string]any{"type": "enabled", "budget_tokens": budget}
	}
	if req.ReasoningEffort != "" {
		body.OutputConfig = map[string]any{"effort": req.ReasoningEffort}
	}
	return json.Marshal(body)
}

func (s *streamAccumulator) feedAnthropic(data []byte) ([]StreamEvent, bool, error) {
	var ev struct {
		Type         string `json:"type"`
		Index        int    `json:"index"`
		ContentBlock struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Text      string `json:"text"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			Signature   string `json:"signature"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
		Message struct {
			Usage *struct {
				InputTokens              int64 `json:"input_tokens"`
				OutputTokens             int64 `json:"output_tokens"`
				CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		Usage *struct {
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
		Error *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, false, fmt.Errorf("decode anthropic stream event: %w (%.200s)", err, data)
	}
	var out []StreamEvent
	switch ev.Type {
	case "message_start":
		if ev.Message.Usage != nil {
			u := ev.Message.Usage
			// Anthropic's input_tokens excludes cache tokens; normalize to the
			// repo-wide convention where InputTokens is total prompt tokens
			// (InputTokens - CacheRead - CacheWrite = fresh input).
			s.usage.CacheReadTokens = u.CacheReadInputTokens
			s.usage.CacheWriteTokens = u.CacheCreationInputTokens
			s.usage.InputTokens = u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
			s.usage.OutputTokens = u.OutputTokens
		}
	case "content_block_start":
		idx := ev.Index
		switch ev.ContentBlock.Type {
		case "tool_use":
			acc := &toolCallAccum{id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
			s.calls[idx] = acc
			s.order = append(s.order, idx)
			s.startedCall[idx] = true
			out = append(out, StreamEvent{Kind: EventToolCallStart, Index: idx, ID: acc.id, Name: acc.name})
		case "thinking":
			if s.thinkBlocks[idx] == nil {
				s.thinkingOrd = append(s.thinkingOrd, idx)
			}
			s.thinkBlocks[idx] = &thinkingAccum{}
		}
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			s.text.WriteString(ev.Delta.Text)
			out = append(out, StreamEvent{Kind: EventTextDelta, Text: ev.Delta.Text})
		case "thinking_delta":
			tb := s.thinkBlocks[ev.Index]
			if tb == nil {
				tb = &thinkingAccum{}
				s.thinkBlocks[ev.Index] = tb
				s.thinkingOrd = append(s.thinkingOrd, ev.Index)
			}
			tb.text += ev.Delta.Thinking
			out = append(out, StreamEvent{Kind: EventThinkingDelta, Text: ev.Delta.Thinking})
		case "signature_delta":
			tb := s.thinkBlocks[ev.Index]
			if tb == nil {
				tb = &thinkingAccum{}
				s.thinkBlocks[ev.Index] = tb
				s.thinkingOrd = append(s.thinkingOrd, ev.Index)
			}
			tb.sig += ev.Delta.Signature
		case "input_json_delta":
			acc := s.calls[ev.Index]
			if acc == nil {
				acc = &toolCallAccum{}
				s.calls[ev.Index] = acc
				s.order = append(s.order, ev.Index)
			}
			acc.args.WriteString(ev.Delta.PartialJSON)
			out = append(out, StreamEvent{Kind: EventToolCallDelta, Index: ev.Index, Text: ev.Delta.PartialJSON})
		}
	case "content_block_stop":
		// Anthropic thinking blocks are indexed per content block; our accumulator
		// concatenates thinking deltas into one thinking block (sufficient unless
		// multiple thinking blocks interleave, which providers do not do).
	case "message_delta":
		if ev.Delta.StopReason != "" {
			switch ev.Delta.StopReason {
			case "tool_use":
				s.stop = StopToolUse
			case "end_turn", "stop_sequence":
				s.stop = StopEndTurn
			case "max_tokens":
				s.stop = StopMaxTokens
			default:
				s.stop = StopOther
			}
			s.sawExplicit = true
		}
		if ev.Usage != nil {
			s.usage.OutputTokens = ev.Usage.OutputTokens
		}
	case "message_stop":
		// message_stop is the explicit terminal marker for the Anthropic SSE
		// protocol. A stream that sends message_stop without a stop_reason is
		// still complete (empty response); stop_reason is normally present from
		// the preceding message_delta.
		s.sawExplicit = true
		u := s.usage
		out = append(out, StreamEvent{Kind: EventUsage, Usage: &u})
		return out, true, nil
	case "error":
		typ, errMsg := "", ""
		if ev.Error != nil {
			typ, errMsg = ev.Error.Type, ev.Error.Message
		}
		return nil, false, anthropicErrorForStream(typ, errMsg)
	}
	return out, false, nil
}

// anthropicErrorForStream classifies an Anthropic mid-stream `error` SSE event.
// overloaded_error / api_error / rate_limit_error are transient and retryable;
// invalid_request_error / authentication_error / permission_error /
// request_too_large are permanent (retrying would just burn retries/backoff).
// The original subtype is preserved in Error.Type and in Message.
func anthropicErrorForStream(typ, detail string) *Error {
	msg := "anthropic stream error"
	if typ != "" {
		msg = typ + ": " + detail
	} else if detail != "" {
		msg = detail
	}
	retryable := false
	switch typ {
	case "overloaded_error", "api_error", "rate_limit_error":
		retryable = true
	case "invalid_request_error", "authentication_error", "permission_error", "request_too_large":
		retryable = false
	default:
		// Unknown subtypes: be conservative, do not retry (avoid deterministic loops).
		retryable = false
	}
	lower := strings.ToLower(msg)
	ctxExceeded := typ == "request_too_large" ||
		strings.Contains(lower, "prompt is too long") ||
		strings.Contains(lower, "context length") ||
		strings.Contains(lower, "maximum context") ||
		strings.Contains(lower, "too many tokens")
	return &Error{
		Type:            typ,
		Message:         msg,
		Retryable:       retryable,
		ContextExceeded: ctxExceeded,
	}
}

// sanitizeAnthropicSchema returns a copy of schema suitable for Anthropic's
// tool input_schema: the root "oneOf"/"anyOf"/"allOf" combinators are stripped
// because Anthropic rejects them with 400, while type/properties/required are
// kept. Nested combinators are allowed. Non-object root types are coerced to a
// permissive object schema.
func sanitizeAnthropicSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		switch k {
		case "oneOf", "anyOf", "allOf":
			continue
		}
		out[k] = v
	}
	if _, hasType := out["type"]; !hasType {
		out["type"] = "object"
	}
	if _, hasProps := out["properties"]; !hasProps {
		out["properties"] = map[string]any{}
	}
	return out
}
