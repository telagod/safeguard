package orch

import (
	"context"

	"fmt"
	"github.com/telagod/safeguard/kernel/llm"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"path"
	"strings"
	"time"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/session"
)

// Fork scouts are host-spawned, short-lived, read-only reconnaissance helpers.
// Design constraints:
//   - No model-visible `delegate` tool. The host decides when a scout helps
//     (e.g. enumerating many subdomains or checking many open ports while the
//     primary stays deep on one exploit chain), or callers call SpawnFork.
//   - Forks NEVER write NOTES.md and never touch the primary's working files.
//     Each fork gets its own sandbox subdirectory `scouts/fork-<n>` inside the
//     SAME RunDir (so runner never retires the worker container).
//   - Cancellation only cancels that fork's context and per-exec TimeoutMS;
//     Kill() on the shared TaskID is NEVER called.

// SpawnFork starts one bounded read-only scout task in the background.
// Returns immediately. When the fork finishes, its condensed summary is queued
// for injection into the primary agent at the next round boundary.
func (o *Orch) SpawnFork(question string) bool {
	if o.forksSem == nil {
		return false
	}
	unbounded := o.cfg.ForkMaxConcurrent <= 0
	if !unbounded {
		// Non-blocking slot acquisition when a cap is configured.
		select {
		case o.forksSem <- struct{}{}:
		default:
			return false
		}
	}

	o.forkMu.Lock()
	if o.shuttingDown {
		o.forkMu.Unlock()
		if !unbounded {
			<-o.forksSem
		}
		return false
	}
	parent := o.runCtx
	if parent == nil {
		parent = context.Background()
	}
	var forkCtx context.Context
	var cancel context.CancelFunc
	if o.cfg.ForkTimeout > 0 {
		forkCtx, cancel = context.WithTimeout(llm.WithPurpose(parent, "fork"), o.cfg.ForkTimeout)
	} else {
		forkCtx, cancel = context.WithCancel(llm.WithPurpose(parent, "fork"))
	}
	o.forkSeq++
	id := o.forkSeq
	o.forkCancels = append(o.forkCancels, cancel)
	o.forkMu.Unlock()

	_, _ = o.journal.Append(JForkStart, map[string]any{"fork": id, "question": question})
	o.recordForkStart(id, question)
	o.emitData("fork_start", 0, question, map[string]any{"fork_id": id})

	go func() {
		defer func() {
			cancel()
			if !unbounded {
				<-o.forksSem
			}
		}()
		summary := o.runFork(forkCtx, id, question)
		_, _ = o.journal.Append(JForkEnd, map[string]any{"fork": id, "summary": summary})
		o.recordForkEnd(id, summary)
		o.emitData("fork_end", 0, summary, map[string]any{"fork_id": id, "summary": summary})
		select {
		case o.forkNotes <- fmt.Sprintf("[侦察支线 #%d 结果汇总]（问题：%s）\n%s", id, clipRunesStr(question, 120), summary):
		default:
			// Channel full: drop oldest to avoid blocking.
			select {
			case <-o.forkNotes:
			default:
			}
			o.forkNotes <- summary
		}
	}()
	return true
}

func (o *Orch) runFork(ctx context.Context, id int, question string) string {
	workdir := path.Join(o.backend.Root(), "scouts", fmt.Sprintf("fork-%d", id))
	if err := o.backend.EnsureDir(ctx, workdir); err != nil {
		return "支线初始化目录失败：" + err.Error()
	}
	sess, err := session.Create(fmt.Sprintf("fork-%d-%d", id, time.Now().UnixNano()), workdir, "")
	if err != nil {
		return "支线会话创建失败"
	}
	defer sess.Close()

	reg, err := buildSessionTools(o.backend, workdir, 45*time.Second, 8000)
	if err != nil {
		return "支线工具初始化失败"
	}
	ag, err := kagent.New(kagent.Options{
		Hooks: kernelTool.Hooks{
			PostExecute: func(c context.Context, call llm.Block, res kernelTool.Result) kernelTool.Result {
				o.notifyTool(fmt.Sprintf("scout-%d", id), call, res)
				return res
			},
		},
		SystemPrompt: "You are a fast, read-only reconnaissance scout inside an isolated sandbox. " +
			"Answer ONLY the specific factual question given. Use bash to run quick bounded commands (never destructive, never brute-force, max 60s per command). " +
			"Do NOT touch ../work or NOTES.md. Do not ask questions. Return a concise bulleted factual summary (<=400 words) with exact URLs/ports/titles/status codes.",
		Model:     o.cfg.Model,
		Provider:  o.cfg.Provider,
		Tools:     reg,
		Session:   sess,
		MaxTokens: 2048,
	})
	if err != nil {
		return "支线 agent 初始化失败"
	}
	defer func() { _ = ag.Cancel(true) }()

	rounds := 0
	prompt := question
	for o.cfg.ForkMaxRounds <= 0 || rounds < o.cfg.ForkMaxRounds {
		if ctx.Err() != nil {
			return "支线超时或已取消（部分结果见主线已有侦察）"
		}
		rounds++
		var lastTxt string
		for ev, err := range ag.Prompt(ctx, prompt) {
			if err != nil {
				return "支线执行中断：" + err.Error()
			}
			if ev.Kind == kagent.EventTextDelta {
				lastTxt += ev.Text
			}
		}
		_ = lastTxt
		// Check if model produced a final text reply without tool calls.
		evs := sess.Events()
		turnTools := 0
		for _, e := range evs {
			if e.Turn == rounds && e.Type == session.EventToolCall {
				turnTools++
			}
		}
		txt := lastAssistantText(sess, "")
		if turnTools == 0 && strings.TrimSpace(txt) != "" {
			return clipRunesStr(strings.TrimSpace(txt), 4000)
		}
		prompt = "Give your concise final bulleted summary NOW in plain text with no tool calls."
	}
	return clipRunesStr(lastAssistantText(sess, "（支线未在轮次预算内收敛）"), 3000)
}

func (o *Orch) drainForkNotes(base string) string {
	var parts []string
	for {
		select {
		case note := <-o.forkNotes:
			parts = append(parts, note)
		default:
			if len(parts) == 0 {
				return base
			}
			joined := strings.Join(parts, "\n\n")
			if base == "" {
				return joined
			}
			return base + "\n\n" + joined
		}
	}
}

// MaybeSpawnScoutForTargets is a convenience helper callers can invoke to fan
// out bounded read-only enumeration across a list of discovered subdomains or
// ports (batches of 4 domains per fork).
func (o *Orch) MaybeSpawnScoutForTargets(subdomains []string) int {
	spawned := 0
	const batch = 4
	for i := 0; i < len(subdomains); i += batch {
		end := i + batch
		if end > len(subdomains) {
			end = len(subdomains)
		}
		chunk := strings.Join(subdomains[i:end], ", ")
		ok := o.SpawnFork("快速枚举这些目标的 HTTP/HTTPS 状态码、服务标题和暴露的敏感路径（/.env, /.git/HEAD, /actuator/env, /swagger）：" + chunk)
		if !ok {
			break
		}
		spawned++
	}
	return spawned
}

func (o *Orch) recordForkStart(id int, question string) {
	o.forkMu.Lock()
	defer o.forkMu.Unlock()
	o.forksInfo = append(o.forksInfo, forkRecord{ID: id, Question: question, Running: true, StartedAt: time.Now()})
	if len(o.forksInfo) > 50 {
		o.forksInfo = append([]forkRecord(nil), o.forksInfo[len(o.forksInfo)-50:]...)
	}
}

func (o *Orch) recordForkEnd(id int, summary string) {
	o.forkMu.Lock()
	defer o.forkMu.Unlock()
	for i := range o.forksInfo {
		if o.forksInfo[i].ID == id {
			o.forksInfo[i].Running = false
			o.forksInfo[i].Summary = summary
			o.forksInfo[i].EndedAt = time.Now()
			return
		}
	}
}

// SnapshotRuntimeInfo returns lightweight runtime counters from Orch (active hypothesis, expansion cycle, forks).
func (o *Orch) SnapshotRuntimeInfo() (activeHypID string, expansionCycle int, forks []ForkInfoSnapshot) {
	o.hypTrackMu.RLock()
	activeHypID = o.activeHypID
	o.hypTrackMu.RUnlock()
	expansionCycle = o.expansionCycle
	o.forkMu.Lock()
	for _, f := range o.forksInfo {
		forks = append(forks, ForkInfoSnapshot{ID: f.ID, Question: f.Question, Running: f.Running, Summary: f.Summary, StartedAt: f.StartedAt, EndedAt: f.EndedAt})
	}
	o.forkMu.Unlock()
	return
}

type ForkInfoSnapshot struct {
	ID        int
	Question  string
	Running   bool
	Summary   string
	StartedAt time.Time
	EndedAt   time.Time
}
