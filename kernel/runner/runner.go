// Package runner provides a thin outer goal loop around the minimal kernel
// agent for long-running, fully autonomous execution.
//
// Design principles (deliberately restrained):
//   - The model still sees ONLY two tools: persistent bash and str_replace_editor.
//   - No extra LLM calls for planning or mentoring. Detection is deterministic
//     (repeat commands, premature stop without verification, tool-less replies).
//   - State lives on disk in NOTES.md in the agent's workspace so long runs
//     survive context compaction and clean-context restarts.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/preset"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

const defaultPersona = "You are an autonomous security operator working inside an isolated sandbox. " +
	"Use bash and str_replace_editor to achieve the objective. Keep concise working notes in NOTES.md " +
	"in your working directory (current state, key findings, dead ends). " +
	"Verify results with real commands before finishing; never report unverified claims as fact. " +
	"Reply in the user's language. When the objective is proven, end your reply with 'DONE: ' followed by one short plain-language result line."

// Config configures the autonomous outer loop.
type Config struct {
	// MaxRounds bounds total turns (initial + auto-continuations). Default 60.
	MaxRounds int
	// VerifyPrompts bounds how many times the agent is asked for proof when it
	// stops without an explicit "DONE:" marker. Default 3.
	VerifyPrompts int
	// IdlePromptLimit bounds consecutive tool-less replies without DONE before
	// stopping. Default 3.
	IdlePromptLimit int
	// RepeatCommandLimit attaches a short hint to a bash result when the exact
	// same command repeats this many times in a row. Default 3.
	RepeatCommandLimit int
	// RestartAfterCompactions starts a fresh session carrying NOTES.md after
	// this many context compactions in one session. Default 4.
	// DisableRestart turns this off.
	RestartAfterCompactions int
	DisableRestart          bool
	// Preset is the underlying preset manifest. Default: preset.Minimal() with
	// compaction-basic enabled (two tools: bash and str_replace_editor).
	Preset *preset.Preset
	// Persona overrides the built-in concise persona.
	Persona string
	// MaxDuration is an overall wall-clock deadline for Run (0 = caller ctx only).
	MaxDuration time.Duration
}

func (c *Config) defaults() {
	if c.MaxRounds <= 0 {
		c.MaxRounds = 60
	}
	if c.VerifyPrompts <= 0 {
		c.VerifyPrompts = 3
	}
	if c.IdlePromptLimit <= 0 {
		c.IdlePromptLimit = 3
	}
	if c.RepeatCommandLimit <= 0 {
		c.RepeatCommandLimit = 3
	}
	if c.RestartAfterCompactions <= 0 && !c.DisableRestart {
		c.RestartAfterCompactions = 4
	}
	if c.Preset == nil {
		p := preset.Minimal()
		p.ID = "deep-autonomous"
		yes := true
		for i := range p.Rows {
			if p.Rows[i].ID == preset.RowCompactionBasic {
				p.Rows[i].Enabled = &yes
			}
		}
		c.Preset = p
	}
	// Frozen complete persona; never append runtime context snapshots.
	p := *c.Preset
	p.PersonaComplete = true
	p.IncludeRuntimeContext = false
	p.ApprovalMode = "none"
	if strings.TrimSpace(c.Persona) == "" {
		c.Persona = defaultPersona
	}
	p.Persona = c.Persona
	c.Preset = &p
}

// Result summarizes a completed (or budget-bounded) Run.
type Result struct {
	Done       bool   `json:"done"`
	Rounds     int    `json:"rounds"`
	Restarts   int    `json:"restarts"`
	Summary    string `json:"summary"`
	StopReason string `json:"stop_reason"`
}

// StreamItem carries either an outer progress status or an inner agent event.
type StreamItem struct {
	Status *Status
	Agent  *kagent.Event
	Result *Result
}

// Status reports an outer-loop transition.
type Status struct {
	Kind    string // verify | nudge | restart | done | stop
	Round   int
	Message string
}

// Runner drives a minimal agent toward one objective.
type Runner struct {
	cfg  Config
	deps preset.BuildDeps

	mu          sync.Mutex
	lastCommand string
	repeatCount int
	compactions int
}

// New builds a Runner. deps supplies Provider, Model, SandboxRunner/CWD, etc.
func New(cfg Config, deps preset.BuildDeps) *Runner {
	cfg.defaults()
	return &Runner{cfg: cfg, deps: deps}
}

// Run executes objective and streams outer statuses and inner agent events.
func (r *Runner) Run(ctx context.Context, objective string) func(func(StreamItem, error) bool) {
	return func(yield func(StreamItem, error) bool) {
		if strings.TrimSpace(objective) == "" {
			yield(StreamItem{}, errors.New("objective is required"))
			return
		}
		runCtx := ctx
		if r.cfg.MaxDuration > 0 {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeout(ctx, r.cfg.MaxDuration)
			defer cancel()
		}

		basePrompt := objective + "\n\n" +
			"Keep NOTES.md updated with state, findings and dead ends. " +
			"When the objective is proven by real command evidence, finish with a line 'DONE: <plain result>'."

		prompt := basePrompt
		rounds := 0
		restarts := 0
		verifyCount := 0
		idleCount := 0
		totalToolCalls := 0
		lastSummary := ""
		stopReason := "completed"

		for rounds < r.cfg.MaxRounds {
			if runCtx.Err() != nil {
				stopReason = "timeout"
				break
			}

			built, err := preset.Build(r.cfg.Preset, preset.BuildDeps{
				Provider:      r.deps.Provider,
				Model:         r.deps.Model,
				CWD:           r.deps.CWD,
				FSRoot:        r.deps.FSRoot,
				BashBackend:   r.deps.BashBackend,
				SandboxRunner: r.deps.SandboxRunner,
				ExtraRows:     r.deps.ExtraRows,
				SessionDir:    r.deps.SessionDir,
				RawOnEvent: func(ev kagent.Event) {
					// Forward inner events to the caller synchronously.
					item := StreamItem{Agent: &ev}
					// Non-blocking-ish: use a buffered bridge if needed; here Prompt
					// already forwards every event via its iterator, so only record
					// compaction count via this callback.
					_ = item
					if ev.Kind == kagent.EventCompacted {
						r.mu.Lock()
						r.compactions++
						r.mu.Unlock()
					}
				},
				Hooks: kernelTool.Hooks{
					PostExecute: r.postExecute,
				},
			})
			if err != nil {
				yield(StreamItem{}, err)
				return
			}
			rounds++
			var (
				textOut   strings.Builder
				toolCalls int
				turnKind  = "completed"
				runErr    error
			)
			for ev, err := range built.Agent.Prompt(runCtx, prompt) {
				if err != nil {
					runErr = err
					break
				}
				evCopy := ev
				if !yield(StreamItem{Agent: &evCopy}, nil) {
					_ = built.Agent.Cancel(false)
					runErr = context.Canceled
					break
				}
				switch ev.Kind {
				case kagent.EventTextDelta:
					textOut.WriteString(ev.Text)
				case kagent.EventToolCall:
					toolCalls++
					totalToolCalls++
				case kagent.EventTurnEnd:
					turnKind = ev.Reason.Kind
				}
			}
			_ = built.Close()

			r.mu.Lock()
			compactedCount := r.compactions
			r.mu.Unlock()

			lastSummary = strings.TrimSpace(textOut.String())
			if runCtx.Err() != nil {
				stopReason = "timeout"
				break
			}
			if runErr != nil {
				if errors.Is(runErr, context.Canceled) {
					stopReason = "cancelled"
				} else {
					stopReason = "error: " + runErr.Error()
				}
				break
			}
			if turnKind == "aborted" {
				stopReason = "cancelled"
				break
			}
			if turnKind == "error" {
				stopReason = "turn_error"
				break
			}

			// Clean-context restart when one session compacted too many times.
			if !r.cfg.DisableRestart && compactedCount >= r.cfg.RestartAfterCompactions {
				notes := r.readNotes()
				prompt = basePrompt + "\n\n[Previous context summarized below; NOTES.md is your durable memory. Continue from current progress.]\nPrevious notes:\n" + notes
				restarts++
				r.mu.Lock()
				r.compactions = 0
				r.mu.Unlock()
				if !yield(StreamItem{Status: &Status{Kind: "restart", Round: rounds, Message: "fresh context from NOTES.md"}}, nil) {
					stopReason = "cancelled"
					break
				}
				continue
			}

			// Goal achieved: explicit DONE marker backed by at least one real tool call.
			if hasDoneMarker(lastSummary) && totalToolCalls > 0 {
				stopReason = "done"
				break
			}

			// Model stopped with no tool call: nudge to act (bounded).
			if toolCalls == 0 {
				idleCount++
				if idleCount >= r.cfg.IdlePromptLimit {
					stopReason = "idle_without_action"
					break
				}
				prompt = "Do not just describe or summarize. Execute the next concrete command with bash now."
				if !yield(StreamItem{Status: &Status{Kind: "nudge", Round: rounds, Message: prompt}}, nil) {
					stopReason = "cancelled"
					break
				}
				continue
			}
			idleCount = 0

			// Model stopped with tool work but without DONE: ask to verify or continue (bounded).
			verifyCount++
			if verifyCount > r.cfg.VerifyPrompts {
				stopReason = "verify_exhausted"
				break
			}
			prompt = "Do not stop early. Verify the remaining part of the objective with real commands. If fully proven, state the evidence and finish with a line 'DONE: <plain result>'."
			if !yield(StreamItem{Status: &Status{Kind: "verify", Round: rounds, Message: prompt}}, nil) {
				stopReason = "cancelled"
				break
			}
		}

		if stopReason == "completed" && rounds >= r.cfg.MaxRounds {
			stopReason = "max_rounds"
		}
		res := Result{
			Done:       stopReason == "done",
			Rounds:     rounds,
			Restarts:   restarts,
			Summary:    lastSummary,
			StopReason: stopReason,
		}
		_ = yield(StreamItem{Status: &Status{Kind: "stop", Round: rounds, Message: res.StopReason}}, nil)
		yield(StreamItem{Result: &res}, nil)
	}
}

func (r *Runner) postExecute(ctx context.Context, call llm.Block, res kernelTool.Result) kernelTool.Result {
	if call.Name != "bash" {
		return res
	}
	var args struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal([]byte(call.ArgumentsJSON), &args)
	cmd := strings.Join(strings.Fields(args.Command), " ")
	if cmd == "" {
		return res
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if cmd == r.lastCommand {
		r.repeatCount++
	} else {
		r.lastCommand = cmd
		r.repeatCount = 1
	}
	if r.repeatCount >= r.cfg.RepeatCommandLimit {
		res.Content += "\n<hint>Same command repeated without new progress. Change approach or try another hypothesis.</hint>"
		r.repeatCount = 0
	}
	return res
}

func (r *Runner) readNotes() string {
	dir := r.deps.CWD
	if dir == "" {
		dir = "."
	}
	b, err := os.ReadFile(filepath.Join(dir, "NOTES.md"))
	if err != nil {
		return "(no NOTES.md written yet)"
	}
	s := strings.TrimSpace(string(b))
	if len([]rune(s)) > 6000 {
		s = string([]rune(s)[:6000])
	}
	return s
}

func hasDoneMarker(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "DONE:") {
			return true
		}
	}
	return false
}
