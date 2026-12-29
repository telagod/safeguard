package llm

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"

	openai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/param"
	"github.com/openai/openai-go/responses"
	"github.com/openai/openai-go/shared"
)

// openaiResponsesProvider speaks the OpenAI Responses API (POST /responses)
// through the official openai-go SDK. It maps this package's Request onto the
// Responses input items and converts the streamed response events back to
// StreamEvents.
type openaiResponsesProvider struct {
	client openai.Client
	cfg    ProviderConfig
}

func newOpenAIResponsesProvider(cfg ProviderConfig) (Provider, error) {
	opts := []option.RequestOption{
		option.WithBaseURL(cfg.BaseURL),
		option.WithAPIKey(cfg.APIKey),
		option.WithMaxRetries(0),
	}
	opts = append(opts, option.WithHTTPClient(wrapIdleClient(cfg.HTTPClient)))
	for k, v := range cfg.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	return &openaiResponsesProvider{client: openai.NewClient(opts...), cfg: cfg}, nil
}

func (p *openaiResponsesProvider) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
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
		stream := p.client.Responses.NewStreaming(ctx, params)
		defer stream.Close()

		var acc openaiAccumulator
		var finish string
		for stream.Next() {
			ev := stream.Current()
			switch ev.Type {
			case "response.output_text.delta":
				if ev.Delta.OfString != "" {
					acc.addText(ev.Delta.OfString)
					if !yield(StreamEvent{Kind: EventTextDelta, Text: ev.Delta.OfString}, nil) {
						return
					}
				}
			case "response.reasoning_summary_text.delta":
				if ev.Delta.OfString != "" {
					acc.addThinking(ev.Delta.OfString)
					if !yield(StreamEvent{Kind: EventThinkingDelta, Text: ev.Delta.OfString}, nil) {
						return
					}
				}
			case "response.output_item.added":
				item := ev.Item
				if item.Type == "function_call" {
					acc.startTool(int(ev.OutputIndex), item.CallID, item.Name)
					if !yield(StreamEvent{Kind: EventToolCallStart, Index: int(ev.OutputIndex), ID: item.CallID, Name: item.Name}, nil) {
						return
					}
				}
			case "response.function_call_arguments.delta":
				acc.addToolArgs(int(ev.OutputIndex), ev.Delta.OfString)
				if ev.Delta.OfString != "" {
					if !yield(StreamEvent{Kind: EventToolCallDelta, Index: int(ev.OutputIndex), Text: ev.Delta.OfString}, nil) {
						return
					}
				}
			case "response.completed", "response.incomplete":
				resp := ev.Response
				finish = string(resp.Status)
				u := usageFromResponses(resp.Usage)
				acc.usage = u
				if !yield(StreamEvent{Kind: EventUsage, Usage: &u}, nil) {
					return
				}
				if len(resp.Output) > 0 {
					acc.ingestOutput(resp.Output)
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
		if finish == "" {
			yield(StreamEvent{}, &Error{Message: "openai-responses: stream ended without a terminal response event (truncated)", Retryable: true})
			return
		}
		u := acc.usage
		stop := StopEndTurn
		if finish == "incomplete" {
			stop = StopMaxTokens
		}
		if len(acc.tools) > 0 {
			stop = StopToolUse
		}
		yield(StreamEvent{Kind: EventStop, StopReason: stop, Usage: &u, Message: acc.message()}, nil)
	}
}

func (p *openaiResponsesProvider) buildParams(req Request) (responses.ResponseNewParams, error) {
	params := responses.ResponseNewParams{
		Model: openai.ChatModel(req.Model),
	}
	if strings.TrimSpace(req.System) != "" {
		params.Instructions = param.NewOpt(req.System)
	}
	items := make([]responses.ResponseInputItemUnionParam, 0, len(req.Messages))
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
				items = append(items, responses.ResponseInputItemParamOfFunctionCallOutput(b.ToolCallID, content))
			}
		case RoleAssistant:
			var text, reasoning strings.Builder
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					text.WriteString(b.Text)
				case BlockThinking:
					reasoning.WriteString(b.Text)
				case BlockToolCall:
					items = append(items, responses.ResponseInputItemParamOfFunctionCall(nonEmptyJSON(b.ArgumentsJSON), b.ID, b.Name))
				}
			}
			if text.Len() > 0 {
				items = append(items, responses.ResponseInputItemParamOfMessage(text.String(), responses.EasyInputMessageRoleAssistant))
			}
			_ = reasoning
		case RoleSystem:
			if t := m.Text(); t != "" {
				items = append(items, responses.ResponseInputItemParamOfMessage(t, responses.EasyInputMessageRoleSystem))
			}
		default:
			items = append(items, responses.ResponseInputItemParamOfMessage(m.Text(), responses.EasyInputMessageRoleUser))
		}
	}
	params.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: responses.ResponseInputParam(items)}
	for _, t := range req.Tools {
		ps := t.Parameters
		if ps == nil {
			ps = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		params.Tools = append(params.Tools, responses.ToolUnionParam{
			OfFunction: &responses.FunctionToolParam{
				Name:        t.Name,
				Description: param.NewOpt(t.Description),
				Parameters:  ps,
			},
		})
	}
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = p.cfg.MaxTokens
	}
	if maxTokens > 0 {
		params.MaxOutputTokens = param.NewOpt(int64(maxTokens))
	}
	if temp := req.Temperature; temp != nil {
		params.Temperature = param.NewOpt(*temp)
	}
	effort := req.ReasoningEffort
	if effort == "" {
		effort = p.cfg.ReasoningEffort
	}
	if effort != "" {
		params.Reasoning = shared.ReasoningParam{Effort: shared.ReasoningEffort(effort)}
	}
	return params, nil
}

func (a *openaiAccumulator) ingestOutput(items []responses.ResponseOutputItemUnion) {
	for i, it := range items {
		switch it.Type {
		case "message":
			for _, c := range it.Content {
				if c.Text != "" && !strings.Contains(a.text.String(), c.Text) {
					a.addText(c.Text)
				}
			}
		case "function_call":
			if _, ok := a.tools[i]; !ok {
				a.startTool(i, it.CallID, it.Name)
			}
			if it.Arguments != "" && a.tools[i].args.Len() == 0 {
				a.addToolArgs(i, it.Arguments)
			}
		}
	}
}

func usageFromResponses(u responses.ResponseUsage) Usage {
	return Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.InputTokensDetails.CachedTokens,
		CacheWriteTokens: 0,
	}
}

var _ = errors.New
