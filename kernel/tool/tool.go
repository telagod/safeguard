// Package tool implements the tool contract, registry and execution pipeline
// used by the minimal agent loop. It is self-contained (stdlib + kernel/llm).
package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

// Result is the outcome of executing one tool call.
type Result struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error"`
	Skipped    bool   `json:"skipped,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// Block converts a Result into the model-facing tool result block.
func (r Result) Block() llm.Block {
	return llm.Block{
		Type: llm.BlockToolResult, ToolCallID: r.ToolCallID,
		Content: r.Content, IsError: r.IsError,
	}
}

// Tool is a registered model-callable capability.
//
// Tools never ask for interactive approval inside the minimal loop. Safety is
// enforced by the execution backend (sandbox / runner / filesystem policy) and
// optional PreExecute guards; default policy is unrestricted execution inside
// that isolated boundary.
type Tool struct {
	Name        string
	Description string
	// Parameters is the JSON Schema object describing tool input.
	Parameters map[string]any
	// ConcurrencySafe marks tools that may run in parallel with sibling
	// concurrency-safe calls. Mutating tools leave this false (exclusive barrier).
	ConcurrencySafe bool
	// Timeout is an optional per-call wall-clock timeout (0 = no tool timeout).
	Timeout time.Duration
	// Execute runs the tool. Returning an error produces an error tool result
	// (the model sees the message and can adapt); it never panics the loop.
	Execute func(ctx context.Context, args json.RawMessage) (string, error)
}

// Schema returns the model-facing tool definition.
func (t *Tool) Schema() llm.ToolDef {
	params := t.Parameters
	if params == nil {
		params = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return llm.ToolDef{Name: t.Name, Description: t.Description, Parameters: params}
}

// Validate validates the required fields and primitive types of a JSON object
// argument payload against the tool's simple JSON Schema.
func (t *Tool) Validate(args map[string]any) error {
	if t.Parameters == nil {
		return nil
	}
	if reqRaw, ok := t.Parameters["required"]; ok {
		if reqList, ok := reqRaw.([]string); ok {
			for _, k := range reqList {
				v, exists := args[k]
				if !exists || v == nil {
					return fmt.Errorf("missing required parameter `%s`", k)
				}
			}
		}
		if reqAny, ok := reqRaw.([]any); ok {
			for _, item := range reqAny {
				if k, ok := item.(string); ok {
					v, exists := args[k]
					if !exists || v == nil {
						return fmt.Errorf("missing required parameter `%s`", k)
					}
				}
			}
		}
	}
	props, _ := t.Parameters["properties"].(map[string]any)
	for k, v := range args {
		if v == nil {
			continue
		}
		specRaw, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		typ, _ := specRaw["type"].(string)
		switch typ {
		case "string":
			if _, ok := v.(string); !ok {
				return fmt.Errorf("parameter `%s` must be a string", k)
			}
		case "integer":
			switch n := v.(type) {
			case float64:
				if n != float64(int64(n)) {
					return fmt.Errorf("parameter `%s` must be an integer", k)
				}
			case json.Number:
				if _, err := n.Int64(); err != nil {
					return fmt.Errorf("parameter `%s` must be an integer", k)
				}
			default:
				return fmt.Errorf("parameter `%s` must be an integer", k)
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return fmt.Errorf("parameter `%s` must be a boolean", k)
			}
		}
		if enumRaw, ok := specRaw["enum"].([]any); ok && len(enumRaw) > 0 {
			matched := false
			for _, e := range enumRaw {
				if fmt.Sprint(e) == fmt.Sprint(v) {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("invalid value for `%s`: allowed values are %s", k, joinAny(enumRaw, ", "))
			}
		}
	}
	return nil
}

func joinAny(items []any, sep string) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = "`" + fmt.Sprint(it) + "`"
	}
	return strings.Join(parts, sep)
}

// Decision is the output of a PreExecute guard.
type Decision struct {
	Allow     bool
	Reason    string
	Arguments json.RawMessage // optional rewritten arguments when Allow=true
}

// Hooks intercept tool execution. All hooks are optional.
type Hooks struct {
	// PreExecute runs before executing a call. When nil or returning Allow=true
	// with nil Arguments, the original arguments are used.
	PreExecute func(ctx context.Context, call llm.Block) Decision
	// PostExecute observes (and may rewrite) a tool result before it is recorded.
	PostExecute func(ctx context.Context, call llm.Block, res Result) Result
}

// Registry holds an agent's visible tool set. Registration order is not
// exposed: Definitions() sorts by name so tool schemas are cache-stable.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]*Tool
}

// NewRegistry builds an empty registry.
func NewRegistry() *Registry {
	return &Registry{tools: map[string]*Tool{}}
}

// Register adds or replaces a tool by name.
func (r *Registry) Register(t *Tool) error {
	if t == nil || strings.TrimSpace(t.Name) == "" {
		return errors.New("tool name is required")
	}
	if t.Execute == nil {
		return fmt.Errorf("tool %q has no Execute function", t.Name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[t.Name] = t
	return nil
}

// Get looks up a tool by name.
func (r *Registry) Get(name string) (*Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Names returns sorted registered tool names.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.tools))
	for name := range r.tools {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Definitions returns all tool schemas sorted by name.
func (r *Registry) Definitions() []llm.ToolDef {
	names := r.Names()
	out := make([]llm.ToolDef, 0, len(names))
	for _, n := range names {
		t, _ := r.Get(n)
		out = append(out, t.Schema())
	}
	return out
}

// BatchOptions controls tool batch execution.
type BatchOptions struct {
	// MaxParallel caps parallel concurrency-safe tool calls (default 10).
	MaxParallel int
	Hooks       Hooks
}

// ExecuteBatch runs a single assistant message's tool calls through the
// pipeline, preserving model order in the returned slice.
//
// Semantics mirror DSH's root registry: consecutive ConcurrencySafe calls form
// parallel batches (bounded by MaxParallel); any non-ConcurrencySafe call runs
// alone as an exclusive barrier between parallel batches. Errors (unknown
// tool, invalid JSON, missing params, guard deny, timeout, panic) become
// tool results with IsError=true, never dropping a tool_call_id pairing.
func ExecuteBatch(ctx context.Context, reg *Registry, calls []llm.Block, opts BatchOptions) []Result {
	results := make([]Result, len(calls))
	if len(calls) == 0 {
		return results
	}
	maxPar := opts.MaxParallel
	if maxPar <= 0 {
		maxPar = 10
	}
	i := 0
	for i < len(calls) {
		toolForCall, _ := reg.Get(calls[i].Name)
		if toolForCall != nil && toolForCall.ConcurrencySafe {
			// Collect contiguous concurrency-safe run.
			j := i
			for j < len(calls) {
				tj, _ := reg.Get(calls[j].Name)
				if tj == nil || !tj.ConcurrencySafe {
					break
				}
				j++
			}
			runParallel(ctx, reg, calls[i:j], results[i:j], maxPar, opts.Hooks)
			i = j
			continue
		}
		runOne(ctx, reg, calls[i], &results[i], opts.Hooks)
		i++
	}
	return results
}

func runParallel(ctx context.Context, reg *Registry, calls []llm.Block, out []Result, maxPar int, hooks Hooks) {
	sem := make(chan struct{}, maxPar)
	var wg sync.WaitGroup
	for k := range calls {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				out[idx] = cancelledResult(calls[idx], ctx.Err())
				return
			}
			runOne(ctx, reg, calls[idx], &out[idx], hooks)
		}(k)
	}
	wg.Wait()
}

func cancelledResult(call llm.Block, err error) Result {
	msg := "tool execution cancelled"
	if err != nil {
		msg = err.Error()
	}
	return Result{ToolCallID: call.ID, Name: call.Name, Content: msg, IsError: true}
}

func runOne(ctx context.Context, reg *Registry, call llm.Block, out *Result, hooks Hooks) {
	start := time.Now()
	defer func() {
		if r := recover(); r != nil {
			out.Content = fmt.Sprintf("tool %s panicked: %v", call.Name, r)
			out.IsError = true
			out.ToolCallID = call.ID
			out.Name = call.Name
			out.DurationMS = time.Since(start).Milliseconds()
		}
		out.DurationMS = time.Since(start).Milliseconds()
	}()

	res := Result{ToolCallID: call.ID, Name: call.Name}
	*out = res

	if err := ctx.Err(); err != nil {
		out.Content = err.Error()
		out.IsError = true
		return
	}

	t, ok := reg.Get(call.Name)
	if !ok {
		out.Content = prefixError(fmt.Sprintf("Tool %q is not available in this session. Use only the advertised tools.", call.Name))
		out.IsError = true
		return
	}

	argsJSON := strings.TrimSpace(call.ArgumentsJSON)
	if argsJSON == "" {
		argsJSON = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(argsJSON))
	dec.UseNumber()
	var parsed map[string]any
	if err := dec.Decode(&parsed); err != nil || parsed == nil {
		out.Content = prefixError(fmt.Sprintf("Invalid JSON arguments for tool %s: %v", call.Name, err))
		out.IsError = true
		return
	}
	if err := t.Validate(parsed); err != nil {
		out.Content = prefixError(fmt.Sprintf("Invalid parameters for tool %s: %v", t.Name, err))
		out.IsError = true
		return
	}

	if hooks.PreExecute != nil {
		d := hooks.PreExecute(ctx, call)
		if !d.Allow {
			if strings.TrimSpace(d.Reason) == "" {
				d.Reason = "tool call denied by guard"
			}
			out.Content = d.Reason
			out.IsError = true
			return
		}
		if len(d.Arguments) > 0 {
			argsJSON = string(d.Arguments)
		}
	}

	execCtx := ctx
	var cancel context.CancelFunc
	if t.Timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, t.Timeout)
		defer cancel()
	}

	content, err := t.Execute(execCtx, json.RawMessage(argsJSON))
	out.Content = content
	if err != nil {
		out.IsError = true
		msg := err.Error()
		if content != "" {
			msg = content + "\n" + msg
		}
		out.Content = prefixError(msg)
	}
	if execCtx.Err() != nil && ctx.Err() == nil {
		out.IsError = true
		if out.Content == "" {
			out.Content = fmt.Sprintf("tool timed out after %s", t.Timeout)
		}
	}
	if hooks.PostExecute != nil {
		*out = hooks.PostExecute(ctx, call, *out)
	}
	out.ToolCallID = call.ID
	out.Name = call.Name
}

func prefixError(s string) string {
	if strings.HasPrefix(s, "Error: ") {
		return s
	}
	return "Error: " + s
}
