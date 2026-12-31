package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"strings"

	openai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/param"
)

// openaiProvider speaks the OpenAI Chat Completions API through the official
// openai-go SDK. It implements this package's Provider contract (Request /
// StreamEvent / Error) and preserves the DeepSeek/OpenAI-compatible quirks the
// rest of the codebase relies on (reasoning_content replay, prompt_cache_hit
// aliases, tool-call accumulation, usage after finish_reason).
type openaiProvider struct {
	client  openai.Client
	cfg     ProviderConfig
	headers map[string]string
}

func newOpenAIProvider(cfg ProviderConfig) (Provider, error) {
	hc := wrapIdleClient(wrapDoneClient(cfg.HTTPClient))
	opts := []option.RequestOption{
		option.WithBaseURL(cfg.BaseURL),
		option.WithAPIKey(cfg.APIKey),
		option.WithMaxRetries(0), // caller / retry wrapper owns retry policy
		option.WithHTTPClient(hc),
	}
	for k, v := range cfg.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	return &openaiProvider{client: openai.NewClient(opts...), cfg: cfg, headers: cfg.Headers}, nil
}

func (p *openaiProvider) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		if req.Model == "" {
			req.Model = p.cfg.Model
		}
		idleCtx, idle := newIdleWatch(ctx, p.cfg.IdleTimeout)
		defer idle.stop()
		ctx = idleCtx
		params, reasoningIdx, err := p.buildParams(req)
		if err != nil {
			yield(StreamEvent{}, &Error{Message: "encode request: " + err.Error(), Err: err})
			return
		}
		var opts []option.RequestOption
		if len(reasoningIdx) > 0 {
			for _, idx := range reasoningIdx {
				opts = append(opts, option.WithJSONSet(fmt.Sprintf("messages.%d.reasoning_content", idx), reasoningByIndex(req, idx)))
			}
		}
		ctx, watch := withDoneWatch(ctx)
		stream := p.client.Chat.Completions.NewStreaming(ctx, params, opts...)
		defer stream.Close()

		var acc openaiAccumulator
		for stream.Next() {
			chunk := stream.Current()
			// Usage chunk (may arrive after the finish_reason chunk).
			if chunk.JSON.Usage.Valid() {
				u := usageFromOpenAIChunk(chunk)
				acc.usage = u
				if !yield(StreamEvent{Kind: EventUsage, Usage: &u}, nil) {
					return
				}
			}
			for _, choice := range chunk.Choices {
				delta := choice.Delta
				if delta.Content != "" {
					acc.addText(delta.Content)
					if !yield(StreamEvent{Kind: EventTextDelta, Text: delta.Content}, nil) {
						return
					}
				}
				if rc := deltaReasoningContent(delta); rc != "" {
					acc.addThinking(rc)
					if !yield(StreamEvent{Kind: EventThinkingDelta, Text: rc}, nil) {
						return
					}
				}
				for _, tc := range delta.ToolCalls {
					idx := int(tc.Index)
					if tc.ID != "" || tc.Function.Name != "" {
						acc.startTool(idx, tc.ID, tc.Function.Name)
						if !yield(StreamEvent{Kind: EventToolCallStart, Index: idx, ID: tc.ID, Name: tc.Function.Name}, nil) {
							return
						}
					}
					if tc.Function.Arguments != "" {
						acc.addToolArgs(idx, tc.Function.Arguments)
						if !yield(StreamEvent{Kind: EventToolCallDelta, Index: idx, Text: tc.Function.Arguments}, nil) {
							return
						}
					}
				}
				if choice.FinishReason != "" {
					acc.setFinish(choice.FinishReason)
				}
			}
		}
		if err := stream.Err(); err != nil {
			if idle.timedOut() {
				yield(StreamEvent{}, &Error{Message: fmt.Sprintf("stream idle timeout after %s", p.cfg.IdleTimeout), Retryable: true})
				return
			}
			yield(StreamEvent{}, mapOpenAIError(err))
			return
		}
		if acc.finish == "" && !watch.done {
			// The stream ended without any finish_reason and without [DONE]:
			// a truncated stream must not be reported as a clean completion.
			yield(StreamEvent{}, &Error{Message: "openai: stream ended without finish_reason (truncated)", Retryable: true})
			return
		}
		finish := acc.finish
		if finish == "" {
			if len(acc.tools) > 0 {
				finish = "tool_calls"
			} else {
				finish = "stop"
			}
		}
		u := acc.usage
		msg := acc.message()
		yield(StreamEvent{
			Kind:       EventStop,
			StopReason: normalizeOpenAIStop(finish),
			Usage:      &u,
			Message:    msg,
		}, nil)
	}
}

func (p *openaiProvider) buildParams(req Request) (openai.ChatCompletionNewParams, []int, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = p.cfg.MaxTokens
	}
	// Per owner policy: when max_tokens is left unset (0), OMIT the field entirely
	// from OpenAI-compatible requests instead of injecting an 8192 cap that truncates
	// long PoC/script outputs and forces extra continuation turns.
	temp := req.Temperature
	if temp == nil {
		temp = p.cfg.Temperature
	}
	reasoning := req.ReasoningEffort
	if reasoning == "" {
		reasoning = p.cfg.ReasoningEffort
	}
	maxTokensField := req.MaxTokensField
	if maxTokensField == "" {
		maxTokensField = p.cfg.MaxTokensField
	}

	msgs := make([]openai.ChatCompletionMessageParamUnion, 0, len(req.Messages)+1)
	if strings.TrimSpace(req.System) != "" {
		msgs = append(msgs, openai.SystemMessage(req.System))
	}
	reasoningIdx := []int{}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleTool:
			for _, b := range m.Content {
				if b.Type != BlockToolResult {
					continue
				}
				content := b.Content
				if content == "" {
					content = "(no output)"
				}
				msgs = append(msgs, openai.ToolMessage(content, b.ToolCallID))
			}
		case RoleSystem:
			if t := m.Text(); t != "" {
				msgs = append(msgs, openai.SystemMessage(t))
			}
		case RoleAssistant:
			var text, reasoningText strings.Builder
			var toolCalls []openai.ChatCompletionMessageToolCallParam
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					text.WriteString(b.Text)
				case BlockThinking:
					reasoningText.WriteString(b.Text)
				case BlockToolCall:
					toolCalls = append(toolCalls, openai.ChatCompletionMessageToolCallParam{
						ID: b.ID,
						Function: openai.ChatCompletionMessageToolCallFunctionParam{
							Name:      b.Name,
							Arguments: nonEmptyJSON(b.ArgumentsJSON),
						},
					})
				}
			}
			// DeepSeek requires a string (not null) content on tool-call turns.
			content := text.String()
			if len(toolCalls) > 0 {
				msgs = append(msgs, openai.ChatCompletionMessageParamUnion{
					OfAssistant: &openai.ChatCompletionAssistantMessageParam{
						Content:   openai.ChatCompletionAssistantMessageParamContentUnion{OfString: param.NewOpt(content)},
						ToolCalls: toolCalls,
					},
				})
				if reasoningText.Len() > 0 {
					reasoningIdx = append(reasoningIdx, len(msgs)-1)
				}
			} else {
				msgs = append(msgs, openai.AssistantMessage(content))
				if reasoningText.Len() > 0 {
					reasoningIdx = append(reasoningIdx, len(msgs)-1)
				}
			}
		default: // user
			msgs = append(msgs, openai.UserMessage(m.Text()))
		}
	}

	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel(req.Model),
		Messages: msgs,
		StreamOptions: openai.ChatCompletionStreamOptionsParam{
			IncludeUsage: param.NewOpt(true),
		},
	}
	if maxTokens > 0 {
		if maxTokensField == "max_completion_tokens" {
			params.MaxCompletionTokens = param.NewOpt(int64(maxTokens))
		} else {
			params.MaxTokens = param.NewOpt(int64(maxTokens))
		}
	}
	pck := req.PromptCacheKey
	if pck == "" {
		pck = p.cfg.PromptCacheKey
	}
	if pck != "" {
		params.PromptCacheKey = param.NewOpt(pck)
	}
	if p.cfg.SessionHeaderKey != "" && p.cfg.SessionHeaderValue != "" {
		// Static per-run value, never time-varying per request.
	}
	if temp != nil {
		params.Temperature = param.NewOpt(*temp)
	}
	if reasoning != "" {
		params.ReasoningEffort = openai.ReasoningEffort(reasoning)
	}
	for _, t := range req.Tools {
		ps := t.Parameters
		if ps == nil {
			ps = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		params.Tools = append(params.Tools, openai.ChatCompletionToolParam{
			Function: openai.FunctionDefinitionParam{
				Name:        t.Name,
				Description: param.NewOpt(t.Description),
				Parameters:  openai.FunctionParameters(ps),
			},
		})
	}
	return params, reasoningIdx, nil
}

// reasoningByIndex returns the concatenated thinking text of the message that
// maps to index idx (counting the optional leading system message).
func reasoningByIndex(req Request, idx int) string {
	off := 0
	if strings.TrimSpace(req.System) != "" {
		off = 1
	}
	var sb strings.Builder
	for i, m := range req.Messages {
		if i+off == idx {
			for _, b := range m.Content {
				if b.Type == BlockThinking {
					sb.WriteString(b.Text)
				}
			}
		}
	}
	return sb.String()
}

func deltaReasoningContent(d openai.ChatCompletionChunkChoiceDelta) string {
	if v, ok := d.JSON.ExtraFields["reasoning_content"]; ok {
		var s string
		if json.Unmarshal([]byte(v.Raw()), &s) == nil {
			return s
		}
	}
	return ""
}

func usageFromOpenAIChunk(chunk openai.ChatCompletionChunk) Usage {
	u := Usage{
		InputTokens:      chunk.Usage.PromptTokens,
		OutputTokens:     chunk.Usage.CompletionTokens,
		CacheReadTokens:  chunk.Usage.PromptTokensDetails.CachedTokens,
		CacheWriteTokens: 0,
	}
	// DeepSeek-compatible cache alias: prompt_cache_hit_tokens / prompt_cache_miss_tokens.
	if v, ok := chunk.Usage.JSON.ExtraFields["prompt_cache_hit_tokens"]; ok {
		var n int64
		if json.Unmarshal([]byte(v.Raw()), &n) == nil && n > 0 {
			u.CacheReadTokens = n
		}
	}
	return u
}

type openaiAccumulator struct {
	text     strings.Builder
	thinking strings.Builder
	tools    map[int]*openaiToolCall
	order    []int
	finish   string
	usage    Usage
}

type openaiToolCall struct {
	id   string
	name string
	args strings.Builder
}

func (a *openaiAccumulator) addText(s string)     { a.text.WriteString(s) }
func (a *openaiAccumulator) addThinking(s string) { a.thinking.WriteString(s) }
func (a *openaiAccumulator) setFinish(r string)   { a.finish = r }

func (a *openaiAccumulator) startTool(idx int, id, name string) {
	if a.tools == nil {
		a.tools = map[int]*openaiToolCall{}
	}
	tc, ok := a.tools[idx]
	if !ok {
		tc = &openaiToolCall{}
		a.tools[idx] = tc
		a.order = append(a.order, idx)
	}
	if id != "" {
		tc.id = id
	}
	if name != "" {
		tc.name = name
	}
}

func (a *openaiAccumulator) addToolArgs(idx int, s string) {
	if a.tools == nil {
		a.tools = map[int]*openaiToolCall{}
	}
	tc, ok := a.tools[idx]
	if !ok {
		tc = &openaiToolCall{}
		a.tools[idx] = tc
		a.order = append(a.order, idx)
	}
	tc.args.WriteString(s)
}

func (a *openaiAccumulator) message() Message {
	out := Message{Role: RoleAssistant}
	if a.thinking.Len() > 0 {
		out.Content = append(out.Content, Block{Type: BlockThinking, Text: a.thinking.String()})
	}
	if a.text.Len() > 0 {
		out.Content = append(out.Content, TextBlock(a.text.String()))
	}
	for _, idx := range a.order {
		tc := a.tools[idx]
		out.Content = append(out.Content, ToolCallBlock(tc.id, tc.name, tc.args.String()))
	}
	return out
}

// mapOpenAIError converts openai-go SDK errors (including the mid-stream SSE
// error payload) into this package's structured Error.
func mapOpenAIError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Message: err.Error(), Err: err, Retryable: false}
	}
	var oe *openai.Error
	if errors.As(err, &oe) {
		status := oe.StatusCode
		raw := []byte(oe.RawJSON())
		if len(raw) == 0 {
			raw = []byte(oe.Error())
		}
		e := parseHTTPError(status, raw, headerFromOpenAIError(oe, "Retry-After"))
		if oe.Type != "" {
			e.Type = oe.Type
		}
		return e
	}
	return &Error{Message: err.Error(), Err: err, Retryable: isRetryableTransport(err)}
}

var _ = http.MethodPost

func headerFromOpenAIError(oe *openai.Error, key string) string {
	if oe == nil || oe.Response == nil || oe.Response.Header == nil {
		return ""
	}
	return oe.Response.Header.Get(key)
}
