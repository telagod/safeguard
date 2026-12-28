// Package preset assembles an Agent from a declarative manifest of component
// rows, in the spirit of DSH's agent presets.
//
// A preset is NOT a special loop implementation. Every preset uses the same
// agent.Agent loop, tool.Registry and execution pipeline; what differs is the
// set of manifest rows enabled for the session.
//
// The shipped `minimal` preset exposes only:
//   - a fixed complete persona ("You are a helpful software engineer assistant.")
//   - persistent `bash` (300s timeout)
//   - `str_replace_editor` (16000 max output chars)
//
// and mounts NO compaction, NO skills, NO subagents, NO plan mode, NO approvals.
package preset

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/sandbox"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/kernel/tools"
)

// DefaultMinimalPersona is the exact DSH minimal preset persona text.
const DefaultMinimalPersona = "You are a helpful software engineer assistant."

// Built-in row identifiers recognized by Build.
const (
	RowBashPersistent   = "bash-persistent"
	RowStrReplaceEditor = "str-replace-editor"
	RowCompactionBasic  = "compaction-basic"
	RowReadImage        = "read-image"
)

// Row is one declarative entry in a preset manifest. Disabled rows are kept
// in the manifest (so profiles can override them) but not mounted.
type Row struct {
	ID      string         `json:"id" yaml:"id"`
	Name    string         `json:"name,omitempty" yaml:"name,omitempty"`
	Enabled *bool          `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	Params  map[string]any `json:"params,omitempty" yaml:"params,omitempty"`
}

// Preset is a declarative agent composition.
type Preset struct {
	ID      string `json:"id" yaml:"id"`
	Persona string `json:"persona" yaml:"persona"`
	// PersonaComplete locks the persona as the entire system prompt: no
	// runtime context, identity sections or listeners can append text.
	PersonaComplete       bool `json:"persona_complete" yaml:"persona_complete"`
	IncludeRuntimeContext bool `json:"include_runtime_context" yaml:"include_runtime_context"`
	// ApprovalMode is "none" (default: never ask, sandbox is the boundary) or
	// "guarded" (PreExecute guards may deny specific calls).
	ApprovalMode         string `json:"approval_mode" yaml:"approval_mode"`
	MaxParallelToolCalls int    `json:"max_parallel_tool_calls,omitempty" yaml:"max_parallel_tool_calls,omitempty"`
	MaxTokens            int    `json:"max_tokens,omitempty" yaml:"max_tokens,omitempty"`
	Rows                 []Row  `json:"rows" yaml:"rows"`
}

// Parse decodes a Preset manifest from YAML or JSON.
func Parse(data []byte) (*Preset, error) {
	var p Preset
	trim := bytes.TrimSpace(data)
	if len(trim) == 0 {
		return nil, errors.New("empty preset manifest")
	}
	if trim[0] == '{' {
		if err := json.Unmarshal(trim, &p); err != nil {
			return nil, fmt.Errorf("parse preset json: %w", err)
		}
	} else {
		if err := yaml.Unmarshal(trim, &p); err != nil {
			return nil, fmt.Errorf("parse preset yaml: %w", err)
		}
	}
	if p.ID == "" {
		p.ID = "custom"
	}
	return &p, nil
}

// Minimal returns the DSH-style minimal preset manifest.
func Minimal() *Preset {
	yes := true
	return &Preset{
		ID:                    "minimal",
		Persona:               DefaultMinimalPersona,
		PersonaComplete:       true,
		IncludeRuntimeContext: false,
		ApprovalMode:          "none",
		MaxParallelToolCalls:  10,
		Rows: []Row{
			{ID: RowBashPersistent, Enabled: &yes, Params: map[string]any{"timeout_ms": 300000}},
			{ID: RowStrReplaceEditor, Enabled: &yes, Params: map[string]any{"max_output_chars": 16000}},
			// Explicitly disabled rows document what minimal does NOT mount,
			// matching DSH's preset structure where capabilities are absent rows.
			{ID: RowCompactionBasic, Enabled: boolPtr(false)},
		},
	}
}

func boolPtr(b bool) *bool { return &b }

func (p *Preset) isRowEnabled(id string) (map[string]any, bool) {
	for _, r := range p.Rows {
		if r.ID != id {
			continue
		}
		if r.Enabled != nil && !*r.Enabled {
			return nil, false
		}
		return r.Params, true
	}
	return nil, false
}

// BuildDeps supplies runtime dependencies for building an Agent from a preset.
type BuildDeps struct {
	Provider   llm.Provider
	Model      string
	Session    *session.Session
	SessionDir string // when Session is nil and SessionDir set, persist JSONL here
	SessionID  string
	CWD        string // initial working directory for bash and local fs

	// BashBackend overrides the bash backend (default: local PTY bash).
	BashBackend tools.BashBackend
	// SandboxRunner, when non-nil, executes bash inside a safeguard-runner
	// sandbox instead of a local PTY, and confines str_replace_editor to
	// sandbox-side execution via RunnerFS.
	SandboxRunner *sandbox.RunnerClient
	// FSRoot confines str_replace_editor paths to this directory (default "" = unconfined).
	FSRoot string

	// ExtraRows maps custom Row IDs to a tool factory. Lets callers extend a
	// preset declaratively (e.g. adding skills or search rows) without touching loop.
	ExtraRows map[string]func(params map[string]any) (*kernelTool.Tool, error)
	// ExtraTools registers additional tools directly (e.g. MCP tools).
	ExtraTools []*kernelTool.Tool

	// OnEvent, Hooks and ToolContextEnricher wire host-level integrations.
	OnEvent    func(ev kagent.Event) error
	RawOnEvent func(ev kagent.Event)
	Hooks      kernelTool.Hooks
}

// BuiltAgent bundles the assembled Agent and its owned per-agent resources.
type BuiltAgent struct {
	Agent  *kagent.Agent
	Scope  *tools.Scope
	Preset *Preset
	close  func()
}

// Close releases persistent shells and closes the underlying agent/session.
func (b *BuiltAgent) Close() error {
	if b == nil {
		return nil
	}
	err := b.Agent.Close()
	if b.Scope != nil {
		b.Scope.Close()
	}
	if b.close != nil {
		b.close()
	}
	return err
}

// Build assembles an Agent from the preset manifest.
func Build(p *Preset, deps BuildDeps) (*BuiltAgent, error) {
	if p == nil {
		return nil, errors.New("preset is nil")
	}
	if deps.Provider == nil {
		return nil, errors.New("provider is required")
	}
	if deps.Model == "" {
		return nil, errors.New("model is required")
	}
	if p.ApprovalMode != "" && p.ApprovalMode != "none" {
		return nil, fmt.Errorf("unsupported approval_mode %q: agents run without approvals (safety comes from the execution sandbox)", p.ApprovalMode)
	}

	sess := deps.Session
	if sess == nil {
		var err error
		if deps.SessionDir != "" {
			id := deps.SessionID
			if id == "" {
				id = fmt.Sprintf("sess-%d", time.Now().UnixNano())
			}
			sess, err = session.Create(id, deps.CWD, deps.SessionDir+"/"+id+".jsonl")
		} else {
			sess, err = session.Create(deps.SessionID, deps.CWD, "")
		}
		if err != nil {
			return nil, err
		}
	}

	reg := kernelTool.NewRegistry()
	scope := tools.NewScope()

	var usedRemoteEditor bool
	if params, ok := p.isRowEnabled(RowBashPersistent); ok {
		if err := validateRowParams(RowBashPersistent, params, map[string]bool{
			"timeout_ms": true, "max_output_chars": true, "description": true,
		}); err != nil {
			return nil, err
		}
		bcfg := tools.BashConfig{Backend: deps.BashBackend, CWD: deps.CWD}
		if v, ok := intParam(params, "timeout_ms"); ok && v > 0 {
			bcfg.Timeout = time.Duration(v * int(time.Millisecond))
		}
		if v, ok := intParam(params, "max_output_chars"); ok && v > 0 {
			bcfg.MaxOutputChars = v
		}
		if s, ok := params["description"].(string); ok && s != "" {
			bcfg.Description = s
		}
		if deps.SandboxRunner != nil {
			rcfg := sandbox.RunnerBashConfig{
				Client:         deps.SandboxRunner,
				Workdir:        deps.CWD,
				Timeout:        bcfg.Timeout,
				MaxOutputChars: bcfg.MaxOutputChars,
				Description:    bcfg.Description,
			}
			if err := reg.Register(sandbox.NewRunnerBashTool(rcfg)); err != nil {
				return nil, err
			}
			usedRemoteEditor = true
		} else {
			if err := reg.Register(tools.NewPersistentBash(bcfg)); err != nil {
				return nil, err
			}
		}
	}

	if params, ok := p.isRowEnabled(RowStrReplaceEditor); ok {
		if err := validateRowParams(RowStrReplaceEditor, params, map[string]bool{
			"max_output_chars": true, "description": true,
		}); err != nil {
			return nil, err
		}
		// Confine the local editor to the workspace by default: when FSRoot is
		// unset and CWD is known, default FSRoot to CWD so a caller that only
		// sets CWD does not get host-wide file access. With SandboxRunner the
		// editor executes inside the sandbox (RunnerFS), so host FSRoot does not
		// apply; workspace confinement there is enforced by the sandbox worker.
		fsRoot := deps.FSRoot
		if fsRoot == "" && deps.CWD != "" {
			fsRoot = deps.CWD
		}
		ecfg := tools.EditorConfig{Root: fsRoot}
		if v, ok := intParam(params, "max_output_chars"); ok && v > 0 {
			ecfg.MaxOutputChars = v
		}
		if s, ok := params["description"].(string); ok && s != "" {
			ecfg.Description = s
		}
		if deps.SandboxRunner != nil {
			t := sandbox.NewRunnerEditorTool(sandbox.RunnerEditorConfig{
				Client: deps.SandboxRunner, Workdir: deps.CWD, MaxOutputChars: ecfg.MaxOutputChars, Description: ecfg.Description,
			})
			if err := reg.Register(t); err != nil {
				return nil, err
			}
		} else {
			if err := reg.Register(tools.NewStrReplaceEditor(ecfg)); err != nil {
				return nil, err
			}
		}
	}
	_ = usedRemoteEditor

	builtinIDs := map[string]bool{
		RowBashPersistent:   true,
		RowStrReplaceEditor: true,
		RowCompactionBasic:  true,
	}
	// Validate params for every enabled builtin row, including compaction-basic.
	if params, ok := p.isRowEnabled(RowCompactionBasic); ok {
		if err := validateRowParams(RowCompactionBasic, params, map[string]bool{}); err != nil {
			return nil, err
		}
	}
	for _, row := range p.Rows {
		en := row.Enabled == nil || *row.Enabled
		if !en || builtinIDs[row.ID] {
			continue
		}
		// ExtraRows factories take precedence over builtin rejections so a
		// caller can supply e.g. a read-image loader without the builtin check
		// failing the whole build.
		if deps.ExtraRows != nil {
			if factory, ok := deps.ExtraRows[row.ID]; ok {
				t, err := factory(row.Params)
				if err != nil {
					return nil, fmt.Errorf("preset row %s: %w", row.ID, err)
				}
				if t != nil {
					if err := reg.Register(t); err != nil {
						return nil, err
					}
				}
				continue
			}
		}
		if row.ID == RowReadImage {
			return nil, errors.New("read-image row requires a multimodal image loader (not enabled in minimal preset)")
		}
		return nil, fmt.Errorf("preset row %q is not supported by this build", row.ID)
	}

	for _, t := range deps.ExtraTools {
		if err := reg.Register(t); err != nil {
			return nil, err
		}
	}

	maxPar := p.MaxParallelToolCalls
	if maxPar <= 0 {
		maxPar = 10
	}

	systemPrompt := strings.TrimSpace(p.Persona)
	if systemPrompt == "" {
		systemPrompt = DefaultMinimalPersona
	}
	if p.IncludeRuntimeContext && !p.PersonaComplete && deps.CWD != "" {
		systemPrompt += fmt.Sprintf("\n\nCurrent working directory: %s", deps.CWD)
	}

	var compact kagent.Compactor
	if _, ok := p.isRowEnabled(RowCompactionBasic); ok {
		compact = buildBasicCompactor(deps.Provider, deps.Model, systemPrompt)
	}

	ag, err := kagent.New(kagent.Options{
		SystemPrompt:         systemPrompt,
		Model:                deps.Model,
		Provider:             deps.Provider,
		Tools:                reg,
		Session:              sess,
		MaxTokens:            p.MaxTokens,
		MaxParallelToolCalls: maxPar,
		Compact:              compact,
		OnEvent:              deps.RawOnEvent,
		Hooks:                deps.Hooks,
		ToolContextEnricher: func(ctx context.Context) context.Context {
			return tools.WithScope(ctx, scope)
		},
		ScopeCleaner: func() error {
			scope.Close()
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	return &BuiltAgent{Agent: ag, Scope: scope, Preset: p}, nil
}

func intParam(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}

// validateRowParams rejects unknown parameter keys for builtin rows so typos
// (e.g. "timeout" instead of "timeout_ms") are not silently ignored.
func validateRowParams(rowID string, params map[string]any, allowed map[string]bool) error {
	for k := range params {
		if !allowed[k] {
			return fmt.Errorf("preset row %q: unknown parameter %q", rowID, k)
		}
	}
	return nil
}
