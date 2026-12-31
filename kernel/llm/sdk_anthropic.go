package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/packages/param"
)

// anthropicProvider speaks the Anthropic Messages API through the official
// anthropic-sdk-go SDK. It maps this package's Request/Message model onto the
// SDK's block unions and reassembles the streamed assistant Message (text,
// thinking/signature, tool_use), preserving Anthropic error types for retry and
// context-limit classification.
type anthropicProvider struct {
	client anthropic.Client
	cfg    ProviderConfig
}

func newAnthropicProvider(cfg ProviderConfig) (Provider, error) {
	opts := []option.RequestOption{
		option.WithBaseURL(cfg.BaseURL),
		option.WithAPIKey(cfg.APIKey),
		option.WithMaxRetries(0), // caller / retry wrapper owns retry policy
	}
	opts = append(opts, option.WithHTTPClient(wrapIdleClient(cfg.HTTPClient)))
	for k, v := range cfg.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	return &anthropicProvider{client: anthropic.NewClient(opts...), cfg: cfg}, nil
}

func (p *anthropicProvider) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		if req.Model == "" {
			req.Model = p.cfg.Model
		}
		idleCtx, idle := newIdleWatch(ctx, p.cfg.IdleTimeout)
		defer idle.stop()
		ctx = idleCtx
		params, err := p.buildParams(req)
		if err != nil {
			yield(StreamEvent{}, &Error{Message: "encode request: " + err.Error(), Err: err})
			return
		}
		stream := p.client.Messages.NewStreaming(ctx, params)
		defer stream.Close()

		var acc anthropicAccumulator
		for stream.Next() {
			ev := stream.Current()
			switch ev.Type {
			case "message_start":
				ms := ev.AsMessageStart()
				acc.onStart(usageFromAnthropicInts(ms.Message.Usage), string(ms.Message.StopReason))
			case "content_block_start":
				cb := ev.AsContentBlockStart()
				switch cb.ContentBlock.Type {
				case "tool_use":
					acc.startTool(int(cb.Index), cb.ContentBlock.ID, cb.ContentBlock.Name)
					if !yield(StreamEvent{Kind: EventToolCallStart, Index: int(cb.Index), ID: cb.ContentBlock.ID, Name: cb.ContentBlock.Name}, nil) {
						return
					}
				case "thinking":
					acc.startThinking(int(cb.Index))
				case "redacted_thinking":
					// not represented in this package's Block model beyond thinking
					acc.startThinking(int(cb.Index))
					acc.addThinking(int(cb.Index), cb.ContentBlock.Data)
					if cb.ContentBlock.Data != "" {
						if !yield(StreamEvent{Kind: EventThinkingDelta, Text: cb.ContentBlock.Data}, nil) {
							return
						}
					}
				}
			case "content_block_delta":
				cb := ev.AsContentBlockDelta()
				switch cb.Delta.Type {
				case "text_delta":
					acc.addText(cb.Delta.Text)
					if cb.Delta.Text != "" {
						if !yield(StreamEvent{Kind: EventTextDelta, Text: cb.Delta.Text}, nil) {
							return
						}
					}
				case "thinking_delta":
					acc.addThinking(int(cb.Index), cb.Delta.Thinking)
					if cb.Delta.Thinking != "" {
						if !yield(StreamEvent{Kind: EventThinkingDelta, Text: cb.Delta.Thinking}, nil) {
							return
						}
					}
				case "signature_delta":
					acc.setThinkingSignature(int(cb.Index), cb.Delta.Signature)
				case "input_json_delta":
					acc.addToolArgs(int(cb.Index), cb.Delta.PartialJSON)
					if cb.Delta.PartialJSON != "" {
						if !yield(StreamEvent{Kind: EventToolCallDelta, Index: int(cb.Index), Text: cb.Delta.PartialJSON}, nil) {
							return
						}
					}
				}
			case "content_block_stop":
				acc.endBlock(int(ev.Index))
			case "message_delta":
				md := ev.AsMessageDelta()
				acc.setStop(string(md.Delta.StopReason))
				acc.setUsage(usageFromAnthropicDelta(md.Usage))
				u := acc.usage
				if !yield(StreamEvent{Kind: EventUsage, Usage: &u}, nil) {
					return
				}
			case "message_stop":
				acc.markStop()
			}
		}
		if err := stream.Err(); err != nil {
			if idle.timedOut() {
				yield(StreamEvent{}, &Error{Message: fmt.Sprintf("stream idle timeout after %s", p.cfg.IdleTimeout), Retryable: true})
				return
			}
			yield(StreamEvent{}, mapAnthropicError(err))
			return
		}
		if !acc.sawStop {
			yield(StreamEvent{}, &Error{Message: "anthropic: stream ended without message_stop (truncated)", Retryable: true})
			return
		}
		u := acc.usage
		yield(StreamEvent{
			Kind:       EventStop,
			StopReason: normalizeAnthropicStop(acc.stop),
			Usage:      &u,
			Message:    acc.message(),
		}, nil)
	}
}

func (p *anthropicProvider) buildParams(req Request) (anthropic.MessageNewParams, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = p.cfg.MaxTokens
	}
	if maxTokens == 0 {
		// Anthropic Messages API requires max_tokens to be present (unlike OpenAI).
		// Use 16384 only when user left it unset to avoid truncating long tool outputs.
		maxTokens = 64000
	}
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(req.Model),
		MaxTokens: int64(maxTokens),
	}
	sys := req.System
	if strings.TrimSpace(sys) != "" {
		params.System = []anthropic.TextBlockParam{{Text: sys, CacheControl: anthropic.NewCacheControlEphemeralParam()}}
	}
	msgs, err := toAnthropicMessages(req.Messages)
	if err != nil {
		return params, err
	}
	params.Messages = msgs
	for _, t := range req.Tools {
		ps := t.Parameters
		if ps == nil {
			ps = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		sanitized := sanitizeAnthropicSchema(ps)
		schema := anthropic.ToolInputSchemaParam{Properties: sanitized["properties"]}
		if req2, ok := sanitized["required"]; ok {
			if arr, ok := req2.([]any); ok {
				for _, v := range arr {
					if s, ok := v.(string); ok {
						schema.Required = append(schema.Required, s)
					}
				}
			}
		}
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{
			OfTool: &anthropic.ToolParam{
				Name:        t.Name,
				Description: param.NewOpt(t.Description),
				InputSchema: schema,
			},
		})
	}
	thinking := req.ThinkingType
	if thinking == "" {
		thinking = p.cfg.ThinkingType
	}
	budget := req.ThinkingBudget
	if budget == 0 {
		budget = p.cfg.ThinkingBudget
	}
	switch thinking {
	case "enabled":
		if budget <= 0 {
			budget = maxTokens - maxTokens/4
			if budget < 1024 {
				budget = 1024
			}
			if int64(budget) >= int64(maxTokens) {
				budget = maxTokens - 1
			}
		}
		params.Thinking = anthropic.ThinkingConfigParamUnion{
			OfEnabled: &anthropic.ThinkingConfigEnabledParam{BudgetTokens: int64(budget)},
		}
	case "disabled":
		params.Thinking = anthropic.ThinkingConfigParamUnion{
			OfDisabled: &anthropic.ThinkingConfigDisabledParam{},
		}
	}
	if temp := req.Temperature; temp != nil {
		params.Temperature = param.NewOpt(*temp)
	}
	effort := req.ReasoningEffort
	if effort == "" {
		effort = p.cfg.ReasoningEffort
	}
	// Prompt-cache breakpoints (Anthropic allows max 4): tools tail + final message tail.
	if len(params.Tools) > 0 {
		if cc := params.Tools[len(params.Tools)-1].GetCacheControl(); cc != nil {
			*cc = anthropic.NewCacheControlEphemeralParam()
		}
	}
	if len(params.Messages) > 0 {
		blocks := params.Messages[len(params.Messages)-1].Content
		if len(blocks) > 0 {
			if cc := blocks[len(blocks)-1].GetCacheControl(); cc != nil {
				*cc = anthropic.NewCacheControlEphemeralParam()
			}
		}
	}
	if effort != "" {
		params.OutputConfig = anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffort(effort)}
	}
	return params, nil
}

func toAnthropicMessages(msgs []Message) ([]anthropic.MessageParam, error) {
	out := make([]anthropic.MessageParam, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case RoleSystem:
			if t := m.Text(); t != "" {
				out = append(out, anthropic.NewUserMessage(anthropic.NewTextBlock(t)))
			}
		case RoleTool:
			var blocks []anthropic.ContentBlockParamUnion
			for _, b := range m.Content {
				if b.Type != BlockToolResult {
					continue
				}
				content := b.Content
				if content == "" {
					content = "(no output)"
				}
				blocks = append(blocks, anthropic.NewToolResultBlock(b.ToolCallID, content, b.IsError))
			}
			if len(blocks) > 0 {
				out = append(out, anthropic.NewUserMessage(blocks...))
			}
		case RoleAssistant:
			var blocks []anthropic.ContentBlockParamUnion
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					blocks = append(blocks, anthropic.NewTextBlock(b.Text))
				case BlockThinking:
					blocks = append(blocks, anthropic.NewThinkingBlock(b.ThinkingSignature, b.Text))
				case BlockToolCall:
					input := parseToolArguments(b.ArgumentsJSON)
					blocks = append(blocks, anthropic.NewToolUseBlock(b.ID, input, b.Name))
				case BlockToolResult:
					blocks = append(blocks, anthropic.NewToolResultBlock(b.ToolCallID, b.Content, b.IsError))
				}
			}
			out = append(out, anthropic.NewAssistantMessage(blocks...))
		default:
			var blocks []anthropic.ContentBlockParamUnion
			for _, b := range m.Content {
				if b.Type == BlockText {
					blocks = append(blocks, anthropic.NewTextBlock(b.Text))
				}
			}
			if len(blocks) == 0 {
				blocks = append(blocks, anthropic.NewTextBlock(m.Text()))
			}
			out = append(out, anthropic.NewUserMessage(blocks...))
		}
	}
	return out, nil
}

// parseToolArguments validates that a tool call's arguments form a JSON object
// (Anthropic requires an object for tool_use.input).
func parseToolArguments(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return map[string]any{}
	}
	if _, ok := v.(map[string]any); !ok {
		return map[string]any{}
	}
	return v
}

type anthropicAccumulator struct {
	text     strings.Builder
	blocks   []indexedBlock
	stop     string
	usage    Usage
	sawStop  bool
	thinking map[int]*thinkingBuf
	tools    map[int]*openaiToolCall
	blockOrd []int
}

type indexedBlock struct {
	idx  int
	kind BlockKind
	text string
	sig  string
	id   string
	name string
	args strings.Builder
}

type thinkingBuf struct {
	text strings.Builder
	sig  string
}

func (a *anthropicAccumulator) ensureMaps() {
	if a.thinking == nil {
		a.thinking = map[int]*thinkingBuf{}
	}
}

func (a *anthropicAccumulator) onStart(u Usage, stop string) {
	a.usage = u
	if stop != "" {
		a.stop = stop
	}
}

func (a *anthropicAccumulator) setUsage(u Usage) { a.setUsageMax(u) }

func (a *anthropicAccumulator) setUsageMax(u Usage) {
	// Anthropic echoes input/cache fields in message_start and message_delta;
	// take max for echoed fields and add output.
	a.usage.OutputTokens += u.OutputTokens
	if u.InputTokens > a.usage.InputTokens {
		a.usage.InputTokens = u.InputTokens
	}
	if u.CacheReadTokens > a.usage.CacheReadTokens {
		a.usage.CacheReadTokens = u.CacheReadTokens
	}
	if u.CacheWriteTokens > a.usage.CacheWriteTokens {
		a.usage.CacheWriteTokens = u.CacheWriteTokens
	}
}

func (a *anthropicAccumulator) setStop(s string) {
	if s != "" {
		a.stop = s
	}
}

func (a *anthropicAccumulator) markStop() { a.sawStop = true }

func (a *anthropicAccumulator) addText(s string) { a.text.WriteString(s) }

func (a *anthropicAccumulator) startThinking(idx int) {
	if a.thinking == nil {
		a.thinking = map[int]*thinkingBuf{}
	}
	if _, ok := a.thinking[idx]; !ok {
		a.thinking[idx] = &thinkingBuf{}
		a.blockOrd = append(a.blockOrd, idx)
	}
}

func (a *anthropicAccumulator) addThinking(idx int, s string) {
	if a.thinking == nil {
		a.thinking = map[int]*thinkingBuf{}
	}
	tb, ok := a.thinking[idx]
	if !ok {
		tb = &thinkingBuf{}
		a.thinking[idx] = tb
		a.blockOrd = append(a.blockOrd, idx)
	}
	tb.text.WriteString(s)
}

func (a *anthropicAccumulator) setThinkingSignature(idx int, sig string) {
	if a.thinking == nil {
		a.thinking = map[int]*thinkingBuf{}
	}
	tb, ok := a.thinking[idx]
	if !ok {
		tb = &thinkingBuf{}
		a.thinking[idx] = tb
		a.blockOrd = append(a.blockOrd, idx)
	}
	tb.sig = sig
}

func (a *anthropicAccumulator) startTool(idx int, id, name string) {
	if a.tools == nil {
		a.tools = map[int]*openaiToolCall{}
	}
	tc, ok := a.tools[idx]
	if !ok {
		tc = &openaiToolCall{}
		a.tools[idx] = tc
		a.blockOrd = append(a.blockOrd, idx)
	}
	tc.id = id
	tc.name = name
}

func (a *anthropicAccumulator) addToolArgs(idx int, s string) {
	if a.tools == nil {
		a.tools = map[int]*openaiToolCall{}
	}
	tc, ok := a.tools[idx]
	if !ok {
		tc = &openaiToolCall{}
		a.tools[idx] = tc
		a.blockOrd = append(a.blockOrd, idx)
	}
	tc.args.WriteString(s)
}

func (a *anthropicAccumulator) endBlock(int) {}

func (a *anthropicAccumulator) message() Message {
	out := Message{Role: RoleAssistant}
	if a.text.Len() > 0 {
		out.Content = append(out.Content, TextBlock(a.text.String()))
	}
	seen := map[int]bool{}
	for _, idx := range a.blockOrd {
		if seen[idx] {
			continue
		}
		seen[idx] = true
		if tb, ok := a.thinking[idx]; ok && (tb.text.Len() > 0 || tb.sig != "") {
			out.Content = append(out.Content, Block{
				Type: BlockThinking, Text: tb.text.String(), ThinkingSignature: tb.sig,
			})
		}
		if tc, ok := a.tools[idx]; ok {
			out.Content = append(out.Content, ToolCallBlock(tc.id, tc.name, tc.args.String()))
		}
	}
	return out
}

func usageFromAnthropicInts(u anthropic.Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadInputTokens,
		CacheWriteTokens: u.CacheCreationInputTokens,
	}
}

func usageFromAnthropicDelta(u anthropic.MessageDeltaUsage) Usage {
	return Usage{
		InputTokens:      u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadInputTokens,
		CacheWriteTokens: u.CacheCreationInputTokens,
	}
}

func normalizeAnthropicStop(r string) StopReason {
	switch r {
	case "tool_use":
		return StopToolUse
	case "max_tokens":
		return StopMaxTokens
	case "end_turn", "stop_sequence":
		return StopEndTurn
	}
	return StopOther
}

// mapAnthropicError converts anthropic-sdk-go errors (including mid-stream SSE
// error events, where StatusCode is 200) into this package's structured Error
// while preserving the error subtype (overloaded_error, request_too_large...).
func mapAnthropicError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Message: err.Error(), Err: err, Retryable: false}
	}
	var ae *anthropic.Error
	if errors.As(err, &ae) {
		typ := string(ae.Type())
		status := ae.StatusCode
		raw := []byte(ae.RawJSON())
		e := &Error{
			Type:       typ,
			StatusCode: status,
			Body:       string(raw),
		}
		msg := ae.Error()
		if typ != "" && !strings.Contains(msg, typ) {
			msg = typ + ": " + msg
		}
		e.Message = msg
		e.Retryable = anthropicRetryable(typ, status)
		e.ContextExceeded = anthropicContextExceeded(typ, msg)
		return e
	}
	return &Error{Message: err.Error(), Err: err, Retryable: isRetryableTransport(err)}
}

func anthropicRetryable(typ string, status int) bool {
	switch typ {
	case "overloaded_error", "api_error", "rate_limit_error":
		return true
	case "invalid_request_error", "authentication_error", "permission_error", "not_found_error", "request_too_large":
		return false
	}
	return status == 408 || status == 409 || status == 429 || status >= 500
}

func anthropicContextExceeded(typ, msg string) bool {
	if typ == "request_too_large" {
		return true
	}
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "context length") ||
		strings.Contains(lower, "maximum context") ||
		strings.Contains(lower, "prompt is too long") ||
		strings.Contains(lower, "input is too long")
}

var _ = fmt.Sprintf
