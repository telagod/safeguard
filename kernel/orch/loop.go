package orch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

type primaryResult struct {
	Done       bool
	StopReason string
	Rounds     int
	Restarts   int
	ToolCalls  int
}

type agentRoundStats struct {
	Text              string
	ToolCalls         int
	Compactions       int
	TurnKind          string
	InputTokens       int64 // last model request input size (context window size)
	TotalInputTokens  int64 // sum of input tokens over all steps in this turn
	TotalOutputTokens int64
	UsageSeen         bool
	Err               error
}

// runPrimary drives the deep primary agent loop with one continuous session
// across rounds, restarting context only after N compactions.
func (o *Orch) runPrimary(ctx context.Context) primaryResult {
	res := primaryResult{StopReason: "completed"}
	sandboxWorkdir := path.Join(o.backend.Root(), "work")
	if err := o.backend.EnsureDir(ctx, sandboxWorkdir); err != nil {
		res.StopReason = "backend_init_error: " + err.Error()
		return res
	}

	sess, _, err := o.createSession(sandboxWorkdir)
	if err != nil {
		res.StopReason = "session_create_error: " + err.Error()
		return res
	}
	defer sess.Close()

	var (
		reg *kernelTool.Registry
		ag  *kagent.Agent
	)
	compactions := 0
	newAgent := func(sessionRef *session.Session) error {
		var berr error
		reg, berr = buildSessionTools(o.backend, sandboxWorkdir, 300*time.Second, 16000)
		if berr != nil {
			return berr
		}
		compact := buildCompactor(o.cfg.Provider, o.cfg.Model)
		var preStepCounter int
		var aerr error
		ag, aerr = kagent.New(kagent.Options{
			SystemPrompt:          o.cfg.Persona, // frozen complete persona: prefix cache friendly
			Model:                 o.cfg.Model,
			Provider:              o.cfg.Provider,
			Tools:                 reg,
			Session:               sessionRef,
			MaxTokens:             8192,
			MaxParallelToolCalls:  8,
			MaxCompactionsPerTurn: 4,
			Compact:               compact,
			PreStep: func(c context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
				// Host-enforced save-before-compact checkpoint (MemGPT-style):
				// periodically remind the model to checkpoint NOTES.md BEFORE it
				// forgets. Injected as a tail user message — prefix cache stays intact.
				preStepCounter++
				if preStepCounter%18 == 0 {
					return kagent.PreStepDecision{Claimed: append(append([]llm.Message{}, claimed...), llm.NewTextMessage(llm.RoleUser,
						"[Host reminder] Your context is filling up. Immediately use str_replace_editor to write/update NOTES.md in your working directory with: current state, verified facts, unverified candidates, dead ends (with reasons), and exact next step. Keep it concise, then continue your work."))}
				}
				return kagent.PreStepDecision{}
			},
			OnEvent: func(ev kagent.Event) {
				if ev.Kind == kagent.EventCompacted {
					compactions++
				}
			},
			Hooks: kernelTool.Hooks{
				PostExecute: o.postExecute,
			},
		})
		return aerr
	}
	if err := newAgent(sess); err != nil {
		res.StopReason = "agent_init_error: " + err.Error()
		return res
	}
	// Never call ag.Close() on a session we may reuse (Close closes session);
	// cancel the active agent and close its current session on exit.
	defer func() {
		_ = ag.Cancel(true)
		_ = sess.Close()
	}()

	basePrompt := o.initialPrompt()
	nextPrompt := basePrompt
	processedSeq := lastAssistantSeq(sess)

	var (
		idleCount      int
		doneRejections int
		doneCount      int
		totalToolCalls int
		// Track consecutive non-DONE stops with tool calls (to rotate nudges).
		plainStops   int
		modelRetries int
	)

	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				res.StopReason = "timeout"
			} else {
				res.StopReason = "cancelled"
			}
			break
		}
		if res.Rounds >= o.cfg.MaxRounds {
			res.StopReason = "max_rounds"
			break
		}
		if res.Rounds > 0 && o.cfg.MaxTotalTokens > 0 && o.totalTokensUsed() >= o.cfg.MaxTotalTokens {
			res.StopReason = "token_budget_exhausted"
			break
		}

		// Inject completed fork summaries at round boundary (only when not a
		// structured nudge/verify follow-up, so we never create two user prompts).
		if nextPrompt == basePrompt {
			nextPrompt = o.drainForkNotes(basePrompt)
		} else if extras := o.drainForkNotes(""); extras != "" {
			nextPrompt = nextPrompt + "\n\n" + extras
		}

		roundNum := res.Rounds + 1
		_, _ = o.journal.Append(JRoundStart, roundStartData{Round: roundNum, SessionPath: sessionFilePath(sess)})
		o.emit("round_start", roundNum, "")
		res.Rounds = roundNum

		roundPrompt := nextPrompt
		if o.cfg.MaxTotalTokens > 0 {
			used := o.totalTokensUsed()
			if used >= o.cfg.MaxTotalTokens*85/100 {
				roundPrompt += "\n\n[预算提醒] 本次任务的 Token 预算即将耗尽（已用超过 85%）。请停止开新战线、不要再跑大范围扫描，立刻把手中已发现的线索验证清楚、写好 NOTES.md 并收尾。"
			}
		}

		stats := runOnePrompt(ctx, ag, roundPrompt)
		o.addTokens(stats.TotalInputTokens, stats.TotalOutputTokens)
		res.ToolCalls += stats.ToolCalls
		totalToolCalls += stats.ToolCalls
		_, _ = o.journal.Append(JRoundEnd, map[string]any{
			"round": roundNum, "tool_calls": stats.ToolCalls, "compactions": compactions,
			"turn_kind": stats.TurnKind, "err": errString(stats.Err),
		})
		o.emit("round_end", roundNum, strings.TrimSpace(lastLine(stats.Text)))

		// Process structured claims AND auto-discover credentials from new bash outputs.
		prevSeq := processedSeq
		newVerdicts := o.extractAndVerifyClaims(ctx, sess, &processedSeq)
		autoVds := o.autoHarvestCredentials(ctx, sess, prevSeq)
		newVerdicts = append(newVerdicts, autoVds...)
		verifierFeedback := ""
		if len(newVerdicts) > 0 {
			claimOnly := filterModelClaimVerdicts(newVerdicts)
			for _, vd := range newVerdicts {
				if vd.Status == VerdictVerified {
					o.emit("claim", roundNum, "确认战果："+vd.Plain)
				}
			}
			if len(claimOnly) > 0 {
				verifierFeedback = o.applyClaimFeedback("", claimOnly)
			}
		}

		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				res.StopReason = "timeout"
			} else {
				res.StopReason = "cancelled"
			}
			break
		}
		if stats.Err != nil {
			if errors.Is(stats.Err, context.Canceled) {
				res.StopReason = "cancelled"
				break
			}
			// Context overflow that local compaction could not fix: clean restart from sandbox NOTES.md.
			if llm.IsContextExceeded(stats.Err) && !o.cfg.DisableRestart && ctx.Err() == nil {
				notes := o.readSandboxNotes(ctx, sandboxWorkdir)
				if strings.TrimSpace(notes) == "" {
					notes = "(No NOTES.md found on disk yet.)\n" + clipRunesStr(lastSummarySafe(sess), 4000)
				}
				o.mu.Lock()
				o.restartCountOnOverflow++
				overflowRestarts := o.restartCountOnOverflow
				o.mu.Unlock()
				if overflowRestarts <= 8 {
					ag, sess = o.resetSessionForRestart(ag, sess, sandboxWorkdir)
					if ag == nil {
						res.StopReason = "session_restart_error"
						break
					}
					processedSeq = 0
					compactions = 0
					res.Restarts++
					_, _ = o.journal.Append(JRestart, map[string]any{"round": roundNum, "restart": res.Restarts, "cause": "context_exceeded"})
					o.emit("restart", roundNum, "上下文触顶，已从 NOTES.md 自动恢复干净上下文")
					nextPrompt = o.restartPrompt(notes)
					idleCount = 0
					continue
				}
			}
			// Transient network/rate-limit/mid-stream interruption: salvage partial text and retry with backoff.
			if isRecoverableModelError(stats.Err) && ctx.Err() == nil {
				modelRetries++
				if modelRetries <= 6 {
					backoff := modelRetryBackoff(modelRetries)
					// Salvage partial text produced before stream broke so model knows what it already thought.
					if strings.TrimSpace(stats.Text) != "" {
						_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser,
							"[宿主系统记录] 你上一条回复在传输中途因网络/上游断流中断。你中断前已输出的内容为（供你衔接思路，不要重复已执行过的命令）：\n"+clipRunesStr(stats.Text, 3000)), roundNum)
					}
					o.emit("verify", roundNum, fmt.Sprintf("模型连接异常（%v），%s 后自动续跑（第 %d/6 次）", stats.Err, backoff.Round(time.Second), modelRetries))
					select {
					case <-ctx.Done():
						res.StopReason = "cancelled"
						return res
					case <-time.After(backoff):
					}
					nextPrompt = "刚才模型响应因网络/上游抖动中断，已保留现场和工具结果。请不要重复刚才已经执行成功的命令，直接根据现场继续推进下一步。"
					continue
				}
			}
			res.StopReason = "error: " + stats.Err.Error()
			break
		}
		// Any successful turn (no error) resets model retry backoff.
		modelRetries = 0

		if stats.TurnKind == "aborted" {
			res.StopReason = "aborted"
			break
		}

		// Clean-context restart when session compacted too many times.
		if !o.cfg.DisableRestart && compactions >= o.cfg.RestartAfterCompactions {
			notes := o.readSandboxNotes(ctx, sandboxWorkdir)
			if len([]rune(strings.TrimSpace(notes))) >= 100 && strings.Contains(notes, "Next") {
				ag, sess = o.resetSessionForRestart(ag, sess, sandboxWorkdir)
				if ag == nil {
					res.StopReason = "session_restart_error"
					break
				}
				processedSeq = 0
				compactions = 0
				res.Restarts++
				_, _ = o.journal.Append(JRestart, map[string]any{"round": roundNum, "restart": res.Restarts})
				o.emit("restart", roundNum, "上下文多次压缩，从 NOTES.md 开启干净会话继续")
				nextPrompt = o.restartPrompt(notes)
				idleCount = 0
				continue
			}
			compactions = 0
			nextPrompt = "上下文即将达到上限，但你还没有写好 NOTES.md（至少写清 Confirmed Facts、Dead Ends、Next Step）。立刻用 str_replace_editor 把当前所有发现、排除路线和下一步写进当前工作目录的 NOTES.md，然后再继续干活。"
			continue
		}

		// Proactive context-hygiene compaction: do not wait for provider hard
		// rejection when context has already grown into the attention-decay zone.
		if stats.UsageSeen && stats.InputTokens > int64(o.cfg.ContextTokenBudget) {
			compactFn := buildCompactor(o.cfg.Provider, o.cfg.Model)
			if ok, cerr := compactFn(ctx, sess, o.cfg.Model); cerr == nil && ok {
				compactions++
			}
		}

		trimmed := strings.TrimSpace(stats.Text)
		doneMarker := hasDoneMarker(trimmed)

		// Apply any verifier feedback onto the chosen next prompt (never silently overwritten).
		attachFeedback := func(base string) string {
			if strings.TrimSpace(verifierFeedback) == "" {
				return base
			}
			return base + "\n\n" + verifierFeedback
		}

		if doneMarker {
			doneCount++
			pending := o.pendingUnverifiedClaims()
			if totalToolCalls > 0 && (len(pending) == 0 || doneRejections >= o.cfg.VerifyPrompts) {
				// Either all claims verified, OR model insisted on DONE past bounded
				// pushback: accept termination while keeping all unverified claims
				// out of report.md (they stay listed in open_leads.md as excluded).
				res.Done = true
				if len(pending) > 0 {
					res.StopReason = "done_unverified_excluded"
				} else {
					res.StopReason = "done"
				}
				break
			}
			doneRejections++
			fb := o.formatVerifierPushback(pending)
			if fb == "" {
				fb = "你说 DONE 了，但目前还没有一条经过宿主独立验证确认的战果。如果确实已全部排查且无高价值漏洞，请在 NOTES.md 记录已排除的方向并再次回复 DONE。"
			} else {
				fb += "\n（若你认为这些线索确实不成立或无法补证，直接再次回复 DONE，它们将被列入未确认/已排除清单，不影响收尾。）"
			}
			nextPrompt = attachFeedback(fb)
			o.emit("verify", roundNum, "宿主驳回 DONE：存在未验证线索（给模型限定次数补证）")
			continue
		}

		if stats.ToolCalls == 0 {
			idleCount++
			if idleCount >= o.cfg.IdlePromptLimit {
				res.StopReason = "idle_without_action"
				break
			}
			nextPrompt = attachFeedback("不要用文字描述计划或总结，立刻用 bash 执行下一步实际命令。")
			o.emit("nudge", roundNum, "tool-less reply nudge")
			continue
		}
		idleCount = 0

		plainStops++
		var baseNext string
		if plainStops%maxInt(1, o.cfg.VerifyPrompts) == 0 {
			plainStops = 0
			baseNext = o.portfolioNudge()
		} else {
			baseNext = "还没做完，不要提前收工。继续推进下一条高价值路线（参考 NOTES.md），用真实命令拿到证据；确认战果请按 poc_script 格式提交 CLAIM。"
		}
		nextPrompt = attachFeedback(baseNext)
		o.emit("verify", roundNum, "模型未给出 DONE，继续推进")
	}
	return res
}

func runOnePrompt(ctx context.Context, ag *kagent.Agent, prompt string) agentRoundStats {
	var st agentRoundStats
	var textBuf strings.Builder
	turnKind := ""
	for ev, err := range ag.Prompt(ctx, prompt) {
		if err != nil {
			st.Err = err
			break
		}
		switch ev.Kind {
		case kagent.EventTextDelta:
			textBuf.WriteString(ev.Text)
		case kagent.EventToolCall:
			st.ToolCalls++
		case kagent.EventAssistantDone:
			if ev.Usage != nil {
				// Sum per-step usage for budget accounting; keep last-step input
				// size for context window size heuristics.
				st.TotalInputTokens += ev.Usage.InputTokens
				st.TotalOutputTokens += ev.Usage.OutputTokens
				st.InputTokens = ev.Usage.InputTokens
				st.UsageSeen = true
			}
			// Prefer complete message text from assistantDone if non-empty.
			if t := ev.Message.Text(); t != "" {
				// Keep last assistant message of the turn only if last one? Append
				// all deltas is safer; use textBuf unless textBuf empty.
				if textBuf.Len() == 0 {
					textBuf.WriteString(t)
				}
			}
		case kagent.EventTurnEnd:
			turnKind = ev.Reason.Kind
		}
	}
	st.Text = lastAssistantText(ag.Session(), textBuf.String())
	st.TurnKind = turnKind
	if st.TurnKind == "" {
		st.TurnKind = lastTurnEndReason(ag.Session())
	}
	return st
}

func lastTurnEndReason(sess *session.Session) string {
	evs := sess.Events()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == session.EventTurnEnd {
			var tr session.TurnEndReason
			if json.Unmarshal(evs[i].Data, &tr) == nil && tr.Kind != "" {
				return tr.Kind
			}
			return "completed"
		}
	}
	return "completed"
}

func lastAssistantText(sess *session.Session, fallback string) string {
	evs := sess.Events()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == session.EventAssistantMessage {
			var md session.MessageData
			if json.Unmarshal(evs[i].Data, &md) == nil {
				if t := md.Message.Text(); strings.TrimSpace(t) != "" {
					return t
				}
			}
		}
	}
	return fallback
}

// postExecute appends a deterministic <hint> to NEW tool results when the exact
// same normalized bash command is repeated consecutively. Appending before the
// result enters the log is prompt-cache safe (only extends the tail).
func (o *Orch) postExecute(ctx context.Context, call llm.Block, res kernelTool.Result) kernelTool.Result {
	if call.Name != "bash" || o.cfg.RepeatCommandLimit <= 0 {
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
	sig := commandTemplateSignature(cmd)
	o.mu.Lock()
	if cmd == o.lastCommand {
		o.repeatCount++
	} else {
		o.lastCommand = cmd
		o.repeatCount = 1
	}
	count := o.repeatCount
	if count >= o.cfg.RepeatCommandLimit {
		o.repeatCount = 0
	}
	// Rolling window of template signatures (last 14 commands): catches "same
	// payload with incrementing IDs/padding" loops that exact-match misses.
	o.recentSigs = append(o.recentSigs, sig)
	if len(o.recentSigs) > 14 {
		o.recentSigs = o.recentSigs[len(o.recentSigs)-14:]
	}
	recentN := 0
	for _, s := range o.recentSigs {
		if s == sig {
			recentN++
		}
	}
	stuckWindow := recentN >= 10 && len(o.recentSigs) >= 12
	if stuckWindow {
		o.recentSigs = nil // reset window after emitting one hint
	}
	o.mu.Unlock()

	if stuckWindow {
		res.Content += "\n<hint>You are stuck in a loop running variations of the SAME command pattern (10+ of the last 14 calls). Stop enumerating/padding this vector. Record it as exhausted in NOTES.md and switch to a fundamentally different attack surface.</hint>"
	} else if count >= o.cfg.RepeatCommandLimit {
		res.Content += fmt.Sprintf("\n<hint>You have run the exact same command %d times without new progress. Stop repeating it. Change hypothesis, read NOTES.md Dead Ends, or try a different mechanism.</hint>", count)
	}
	return res
}

func (o *Orch) initialPrompt() string {
	p := o.brief.Prompt
	if strings.TrimSpace(p) == "" {
		p = "对授权目标进行深度安全测试，找出能产生真实影响的漏洞（未授权数据访问、RCE、认证绕过、可花费的大模型 API Key 等）。先广度测绘再挑高价值路线深挖，所有战果用命令独立验证。"
	}
	doms := strings.Join(o.scope.Domains, ", ")
	cidrs := strings.Join(o.scope.CIDRs, ", ")
	scopeDesc := doms
	if cidrs != "" {
		if scopeDesc != "" {
			scopeDesc += ", "
		}
		scopeDesc += cidrs
	}
	if scopeDesc == "" {
		scopeDesc = o.brief.Target
	}
	return fmt.Sprintf("授权目标：%s\n网络 Scope：%s（严禁测试 Scope 之外的目标；沙箱网络层已做隔离拦截）\n\n任务目标：%s\n\n工作目录：%s（请在这里维护 NOTES.md 和脚本文件）。开始行动吧，直接用 bash 执行第一步侦察。",
		o.brief.Target, scopeDesc, p, path.Join(o.backend.Root(), "work"))
}

func (o *Orch) restartPrompt(notes string) string {
	return o.initialPrompt() + "\n\n[这是一个全新的干净上下文，你的会话记忆已重置。下面是你之前在沙箱内写下的 NOTES.md 全文。请先读一遍并用 bash 确认当前目录里的脚本和文件还在，然后从 Next Step 继续推进，不要重复 Dead Ends 里已经排除的路线。]\n\n--- NOTES.md ---\n" +
		clipRunesStr(notes, 16000) + "\n--- end NOTES.md ---"
}

func (o *Orch) portfolioNudge() string {
	return "停下喘口气换个视角（不要重复刚失败的路线）：在 NOTES.md 里看看还有哪些本质上不同的攻击面没覆盖？常见的遗漏：API 文档/Swagger、静态资源里的 JS 接口与硬编码 Key、.git 泄露、备份文件、SSRF、认证/越权逻辑、已知组件漏洞实测、子域名/旁站。挑一条还没深挖的路线，直接执行命令去验证。"
}

func (o *Orch) readSandboxNotes(ctx context.Context, workdir string) string {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := o.backend.Exec(cctx, ExecRequest{
		Argv:      []string{"bash", "-c", "cat NOTES.md 2>/dev/null || cat work/NOTES.md 2>/dev/null || find . -maxdepth 3 -name NOTES.md -exec cat {} \\; 2>/dev/null | head -c 24000"},
		Workdir:   workdir,
		TimeoutMS: 15_000,
	})
	if err != nil || r == nil {
		return ""
	}
	return r.Stdout
}

func (o *Orch) extractAndVerifyClaims(ctx context.Context, sess *session.Session, lastSeq *int64) []Verdict {
	events := sess.Events()
	var newClaims []CandidateClaim
	var maxSeq int64 = *lastSeq
	for _, ev := range events {
		if ev.Type != session.EventAssistantMessage || ev.Seq <= *lastSeq {
			continue
		}
		if ev.Seq > maxSeq {
			maxSeq = ev.Seq
		}
		var md session.MessageData
		if json.Unmarshal(ev.Data, &md) != nil {
			continue
		}
		claims := extractAllClaims(md.Message.Text())
		for _, c := range claims {
			c.SourceSeq = ev.Seq
			if c.Kind == "" {
				if c.Secret != "" {
					c.Kind = ClaimCredential
				} else {
					c.Kind = ClaimVuln
				}
			}
			c.DedupKey = ComputeDedupKey(c)
			newClaims = append(newClaims, c)
		}
	}
	*lastSeq = maxSeq
	if len(newClaims) == 0 {
		return nil
	}
	vds := o.verifier.VerifyAll(ctx, newClaims, sess)
	o.mu.Lock()
	var out []Verdict
	for _, vd := range vds {
		prev, exists := o.verdicts[vd.Key]
		// Once host-verified, a finding stays verified (merge occurrences, keep strongest).
		if exists && prev.Status == VerdictVerified {
			prev.Occurrences += vd.Occurrences
			o.verdicts[vd.Key] = prev
			continue
		}
		o.verdicts[vd.Key] = vd
		out = append(out, vd)
		if o.cfg.OnVerdict != nil {
			o.cfg.OnVerdict(vd)
		}
	}
	// Snapshot current unverified claims for feedback.
	o.mu.Unlock()
	_, _ = o.journal.Append(JVerdict, verdictJournalData{Key: outKey(out), Verdicts: out})
	return out
}

func (o *Orch) applyClaimFeedback(prompt string, vds []Verdict) string {
	var parts []string
	for _, vd := range vds {
		switch vd.Status {
		case VerdictVerified:
			parts = append(parts, "✅ 宿主已独立验证确认战果："+vd.Plain+"（无需重复提交）")
		case VerdictUnverified:
			parts = append(parts, "⚠️ 你报告的一条线索暂未通过宿主验证（原因："+vd.Reason+"）。请检查 verify_cmd 是否只读、能否返回预期结果，用 bash 重跑确认后再按格式重新提交 CLAIM。")
		case VerdictSealed:
			parts = append(parts, "⛔ 一条凭据/发现被宿主验证器封存（原因："+vd.Reason+"）。不要再反复提交它，把时间花在其它路线上。")
		}
	}
	if len(parts) == 0 {
		return prompt
	}
	fb := "[宿主验证器反馈]\n" + strings.Join(parts, "\n")
	if strings.TrimSpace(prompt) == "" {
		return fb
	}
	return prompt + "\n\n" + fb
}

func (o *Orch) pendingUnverifiedClaims() []Verdict {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []Verdict
	for _, v := range o.verdicts {
		if v.Status == VerdictUnverified {
			out = append(out, v)
		}
	}
	sortVerdicts(out)
	return out
}

func (o *Orch) formatVerifierPushback(pending []Verdict) string {
	if len(pending) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("你说 DONE 了，但宿主验证器还没有确认以下你声称过的线索：\n")
	for i, p := range pending {
		if i >= 5 {
			break
		}
		b.WriteString(fmt.Sprintf("- %s（%s）：%s\n", nonEmpty(p.Target, "?"), nonEmpty(p.VulnClass, "?"), p.Reason))
	}
	b.WriteString("你有两个选择：1) 如果这些确实是真战果，去 bash 里跑出能直接证明它的证据（修正 verify_cmd 和 expect_status/expect_contains，或提供正确的 secret），重新提交 CLAIM；2) 如果其实不成立，在 NOTES.md 里诚实标记为已排除。处理完再继续或回复 DONE。")
	return b.String()
}

func hasVerifiedClaim(m map[string]Verdict, _ int64) bool {
	for _, v := range m {
		if v.Status == VerdictVerified {
			return true
		}
	}
	return false
}

func hasDoneMarker(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		t := strings.ToUpper(strings.TrimLeft(strings.TrimSpace(line), "*#> "))
		if strings.HasPrefix(t, "DONE:") {
			return true
		}
	}
	// Also allow inline "。DONE:" / " DONE:" near end of the final paragraph (models often write "已确认。DONE: ...").
	tail := text
	if len([]rune(tail)) > 400 {
		tail = string([]rune(tail)[len([]rune(tail))-400:])
	}
	u := strings.ToUpper(tail)
	for _, marker := range []string{"。DONE:", "!DONE:", " DONE:"} {
		if idx := strings.LastIndex(u, marker); idx >= 0 && len(u)-idx < 300 {
			return true
		}
	}
	return false
}

func lastAssistantSeq(sess *session.Session) int64 {
	var max int64
	for _, ev := range sess.Events() {
		if ev.Type == session.EventAssistantMessage && ev.Seq > max {
			max = ev.Seq
		}
	}
	return max
}

func sessionFilePath(sess *session.Session) string { return sess.ID() }

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) == 0 {
		return ""
	}
	l := strings.TrimSpace(lines[len(lines)-1])
	if len([]rune(l)) > 120 {
		return string([]rune(l)[:120])
	}
	return l
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func outKey(v []Verdict) string {
	var b strings.Builder
	for _, x := range v {
		b.WriteString(x.Key)
		b.WriteByte(',')
	}
	return b.String()
}

// commandTemplateSignature normalizes a bash command into its structural shape
// by replacing numbers, quoted strings and hex tokens with placeholders.
var (
	quoteRe  = regexp.MustCompile(`'[^']*'|"[^"]*"`)
	hexRe    = regexp.MustCompile(`\b[0-9a-fA-F]{6,}\b`)
	numRe    = regexp.MustCompile(`\d+`)
	spaceRe2 = regexp.MustCompile(`\s+`)
)

func commandTemplateSignature(cmd string) string {
	s := quoteRe.ReplaceAllString(cmd, "Q")
	s = hexRe.ReplaceAllString(s, "H")
	s = numRe.ReplaceAllString(s, "N")
	s = spaceRe2.ReplaceAllString(strings.TrimSpace(s), " ")
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func lastSummarySafe(sess *session.Session) string {
	return lastAssistantText(sess, "")
}

func (o *Orch) addTokens(in, out int64) {
	o.mu.Lock()
	o.tokensUsed += in + out
	o.mu.Unlock()
}

func (o *Orch) totalTokensUsed() int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.tokensUsed
}

func (o *Orch) resetSessionForRestart(oldAg *kagent.Agent, oldSess *session.Session, workdir string) (*kagent.Agent, *session.Session) {
	newSess, _, cerr := o.createSession(workdir)
	if cerr != nil {
		return nil, oldSess
	}
	reg, berr := buildSessionTools(o.backend, workdir, 300*time.Second, 16000)
	if berr != nil {
		_ = newSess.Close()
		return nil, oldSess
	}
	compact := buildCompactor(o.cfg.Provider, o.cfg.Model)
	preStepCounter := 0
	ng, nerr := kagent.New(kagent.Options{
		SystemPrompt:          o.cfg.Persona,
		Model:                 o.cfg.Model,
		Provider:              o.cfg.Provider,
		Tools:                 reg,
		Session:               newSess,
		MaxTokens:             8192,
		MaxParallelToolCalls:  8,
		MaxCompactionsPerTurn: 4,
		Compact:               compact,
		PreStep: func(c context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
			preStepCounter++
			if preStepCounter%10 == 0 {
				out := append([]llm.Message{}, claimed...)
				out = append(out, llm.NewTextMessage(llm.RoleUser,
					"[Host reminder] Context is filling up. Update NOTES.md via str_replace_editor now (Confirmed Facts, Exact Payloads/Tokens, Dead Ends, Next Step), then continue your current work."))
				return kagent.PreStepDecision{Claimed: out}
			}
			return kagent.PreStepDecision{}
		},
		Hooks: kernelTool.Hooks{PostExecute: o.postExecute},
	})
	if nerr != nil {
		_ = newSess.Close()
		return nil, oldSess
	}
	// Retire old agent cleanly after new one is ready.
	if oldAg != nil {
		_ = oldAg.Cancel(true)
		wctx, wcancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = oldAg.WaitIdle(wctx)
		wcancel()
	}
	if oldSess != nil {
		_ = oldSess.Close()
	}
	return ng, newSess
}

// autoHarvestCredentials scans new bash tool results for API keys/secrets the
// model didn't explicitly submit as CLAIMs and verifies them on the host.
// Verified secrets become loot automatically; below-bar secrets are sealed.
func (o *Orch) autoHarvestCredentials(ctx context.Context, sess *session.Session, afterSeq int64) []Verdict {
	if o.verifier == nil {
		return nil
	}
	disc := DiscoverSecrets(sess, afterSeq)
	if len(disc) == 0 {
		return nil
	}
	var out []Verdict
	for _, d := range disc {
		key := "cred-auto:" + maskSecretHash(d.Secret)
		o.mu.Lock()
		already := false
		if _, ok := o.seenAutoSecrets[key]; ok {
			already = true
		}
		if o.seenAutoSecrets == nil {
			o.seenAutoSecrets = map[string]bool{}
		}
		o.seenAutoSecrets[key] = true
		o.mu.Unlock()
		if already {
			continue
		}
		// Skip if already verified via model claim (same secret hash prefix in dedup key)
		vd := o.verifier.VerifyDiscoveredCredential(ctx, d)
		vd.Key = key
		o.mu.Lock()
		if prev, ok := o.verdicts[vd.Key]; ok && prev.Status == VerdictVerified {
			o.mu.Unlock()
			continue
		}
		o.verdicts[vd.Key] = vd
		o.mu.Unlock()
		if vd.Status == VerdictVerified {
			out = append(out, vd)
			if o.cfg.OnVerdict != nil {
				o.cfg.OnVerdict(vd)
			}
		}
	}
	return out
}

func filterModelClaimVerdicts(vds []Verdict) []Verdict {
	var out []Verdict
	for _, v := range vds {
		if !strings.HasPrefix(v.Key, "cred-auto:") {
			out = append(out, v)
		}
	}
	return out
}

func isRecoverableModelError(err error) bool {
	if err == nil || llm.IsContextExceeded(err) {
		return false
	}
	var le *llm.Error
	if errors.As(err, &le) {
		if le.StatusCode == 401 || le.StatusCode == 403 || le.StatusCode == 400 {
			return false
		}
		if le.StatusCode == 429 || le.StatusCode >= 500 || le.Retryable {
			return true
		}
		// Mid-stream EOF / broken pipe without HTTP status: recoverable unless plain 4xx bad request
		if le.StatusCode == 0 {
			return true
		}
		return false
	}
	// Plain network errors (unexpected EOF, connection reset)
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{"eof", "connection reset", "broken pipe", "timeout", "temporarily unavailable", "tls handshake timeout", "rate limit", "overloaded"} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func modelRetryBackoff(attempt int) time.Duration {
	base := []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second, 90 * time.Second, 120 * time.Second, 120 * time.Second}
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(base) {
		return base[len(base)-1]
	}
	return base[attempt-1]
}
