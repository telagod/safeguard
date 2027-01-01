package orch

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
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

type sliceOutcome struct {
	Kind               string // verdict | hot_handoff | stalled | idle | context_budget | timeout | cancelled | error
	Verdict            *VerdictDirective
	Text               string
	ToolCalls          int
	Compactions        int
	Err                error
	NewVerdicts        []Verdict
	HasVerifiedNew     bool
	VerifierRejects    int
	LastHostReasonText string
}

func (v sliceOutcome) LastHostReason() string { return v.LastHostReasonText }

type agentRoundStats struct {
	Text              string
	ToolCalls         int
	Compactions       int
	TurnKind          string
	InputTokens       int64
	TotalInputTokens  int64
	TotalOutputTokens int64
	UsageSeen         bool
	Err               error
}

// runPrimary is the deep-autonomy scheduler:
//   - Phase A (optional): bounded initial recon pass builds ledger via HYPOTHESIS markers.
//   - Phase B: repeatedly pick highest-priority open hypothesis and run ONE deep-dive
//     attack session on it. Plain text never ends an attack session; it ends only on
//     explicit VERDICT:, context-token hot handoff, compaction handoff, stall/idle limit,
//     or budget exhaustion.
func (o *Orch) runPrimary(ctx context.Context) primaryResult {
	res := primaryResult{StopReason: "completed", Rounds: o.resumeRound}
	sandboxWorkdir := path.Join(o.backend.Root(), "work")
	var dirErr error
	for attempt := 1; attempt <= 6; attempt++ {
		dirErr = o.backend.EnsureDir(ctx, sandboxWorkdir)
		if dirErr == nil {
			break
		}
		if ctx.Err() != nil {
			res.StopReason = o.stopReasonForCtx(ctx)
			return res
		}
		o.emit("verify", 0, fmt.Sprintf("沙箱工作目录初始化暂遇校验冲突（第 %d/6 次），退避重试中：%s", attempt, dirErr.Error()))
		wait := time.Duration(1<<minInt(attempt, 4)) * time.Second
		select {
		case <-ctx.Done():
			res.StopReason = o.stopReasonForCtx(ctx)
			return res
		case <-time.After(wait):
		}
	}
	if dirErr != nil {
		res.StopReason = "backend_init_error: " + dirErr.Error()
		return res
	}

	globalCompactions := 0
	stopReason := "completed"
	done := false
	o.stagMu.Lock()
	if o.stagLastProgress.IsZero() {
		o.stagLastProgress = o.now()
	}
	o.stagMu.Unlock()

	if err := o.deploySandboxHelpers(ctx, sandboxWorkdir); err != nil {
		o.emit("verify", 0, "沙箱 helper 部署警告："+err.Error())
	}
	// Always ensure the operator's explicit target is represented in the ledger.
	existingHyps, _ := o.ledger.Snapshot()
	if len(existingHyps) == 0 {
		o.ledger.AddHypothesis("直接目标探测与已知利用面验证："+o.brief.Target, o.brief.Target, classifyKindFromText(o.brief.ObjectiveOrDefault()), "", "操作者初始目标")
	}

	if !o.cfg.DisableInitPass {
		o.runInitPass(ctx, sandboxWorkdir, &res)
		if ctx.Err() != nil {
			res.StopReason = o.stopReasonForCtx(ctx)
			return res
		}
	}

	for {
		if ctx.Err() != nil {
			stopReason = o.stopReasonForCtx(ctx)
			break
		}
		if o.cfg.MaxRounds > 0 && res.Rounds >= o.cfg.MaxRounds {
			stopReason = "max_rounds"
			break
		}

		hyp := o.ledger.NextOpen(o.cfg.MaxHypothesisAttempts)
		if hyp == nil {
			hyps, _ := o.ledger.Snapshot()
			if o.cfg.DeepLoop {
				// Deep exploration cycle: reopen exhausted-but-not-refuted hypotheses or run a
				// fresh multi-round discovery cycle to seed new directions and keep drilling.
				if o.cfg.MaxRounds > 0 && res.Rounds >= o.cfg.MaxRounds {
					stopReason = "max_rounds"
					break
				}
				o.expansionCycle++
				if o.WrapUpRequested() {
					stopReason = "bot_wrap_up"
					break
				}
				if bo := o.deepCycleBackoff(ctx); bo > 0 {
					o.emitData("deep_cycle", res.Rounds, fmt.Sprintf("深度循环无新战果短退避 %s（已连续 %d 个周期无新增战果；新指令会立即唤醒）", bo.Round(time.Second), o.deepIdleCycles), map[string]any{"backoff_sec": int(bo.Seconds())})
					// Wakeable sleep: exit immediately when new steer arrives so Bot steering
					// and wrap_up are never delayed by a multi-minute sleep.
					if o.sleepInterruptibleBySteer(ctx, bo) {
						stopReason = o.stopReasonForCtx(ctx)
						break
					}
					if o.WrapUpRequested() {
						stopReason = "bot_wrap_up"
						break
					}
				}
				if exitReason, nudge := o.checkStagnation(); exitReason != "" {
					stopReason = exitReason
					o.emitData("status", res.Rounds, "任务优雅退出："+nudge, map[string]any{"stop_reason": exitReason, "graceful": true})
					break
				} else if nudge != "" {
					o.emitData("stagnation", res.Rounds, nudge, map[string]any{"msg_kind": "stagnation", "watchdog": true})
				}
				o.reopenExhaustedForDeepCycle()
				o.runDeepExpansionCycle(ctx, sandboxWorkdir, &res, o.expansionCycle)
				hyp = o.ledger.NextOpen(o.cfg.MaxHypothesisAttempts)
				if hyp == nil {
					// Expansion produced no new hypotheses (all angles reported refuted for this cycle):
					// seed a fresh exploratory meta-hypothesis from previously verified findings/assets so
					// the worker keeps drilling deeper instead of exiting.
					hyp = o.seedDeepContinuationHypothesis(o.expansionCycle)
				}
			} else {
				// Legacy non-deep mode: one bounded expansion pass when almost nothing was discovered.
				if len(hyps) <= 2 && !o.hasExpansionRun {
					o.hasExpansionRun = true
					o.runDiscoveryExpansionPass(ctx, sandboxWorkdir, &res)
					hyp = o.ledger.NextOpen(o.cfg.MaxHypothesisAttempts)
				}
				if hyp == nil {
					done = true
					stopReason = "all_hypotheses_closed"
					break
				}
			}
		}

		attemptNo := 0
		o.hypTrackMu.Lock()
		o.activeHypID = hyp.ID
		o.hypTrackMu.Unlock()
		o.ledger.Mutate(hyp.ID, func(h *Hypothesis) {
			h.Status = HypActive
			h.Attempts++
			attemptNo = h.Attempts
		})
		o.emitData("hypothesis", res.Rounds, fmt.Sprintf("深入战线 %s（第 %d 次会话）：%s", hyp.ID, attemptNo, hyp.Title), map[string]any{"hypothesis_id": hyp.ID, "hyp_title": hyp.Title, "attempt": attemptNo, "hyp_kind": hyp.Kind, "target": hyp.Target})

		o.syncLedgerToSandbox(ctx, sandboxWorkdir)
		seg := o.runAttackSegment(ctx, sandboxWorkdir, hyp, attemptNo, &res, &globalCompactions)

		o.hypTrackMu.Lock()
		o.activeHypID = ""
		o.hypTrackMu.Unlock()
		if o.WrapUpRequested() {
			stopReason = "bot_wrap_up"
			break
		}
		if exitReason, nudge := o.checkStagnation(); exitReason != "" {
			stopReason = exitReason
			o.emitData("status", res.Rounds, "任务优雅退出："+nudge, map[string]any{"stop_reason": exitReason, "graceful": true})
			break
		} else if nudge != "" {
			o.emitData("stagnation", res.Rounds, nudge, map[string]any{"msg_kind": "stagnation", "watchdog": true})
		}
		switch seg.Kind {
		case "stagnation":
			o.ledger.Mutate(hyp.ID, func(h *Hypothesis) { h.Status = HypOpen })
			_, why := o.GracefulExitRequested()
			if why == "" {
				why = "stagnation"
			}
			stopReason = why
			goto finish
		case "timeout", "cancelled":
			o.ledger.Mutate(hyp.ID, func(h *Hypothesis) { h.Status = HypOpen })
			stopReason = seg.Kind
			goto finish
		case "error":
			o.ledger.Mutate(hyp.ID, func(h *Hypothesis) {
				h.Status = HypOpen
				h.LastError = "模型错误中断：" + errString(seg.Err)
			})
			stopReason = "error: " + errString(seg.Err)
			goto finish
		}

		// Did this hypothesis produce host-verified loot? (from claims OR auto-harvest)
		freshHyp := o.ledger.Get(hyp.ID)
		if seg.HasVerifiedNew || (freshHyp != nil && len(freshHyp.VerifiedKeys) > 0) {
			o.ledger.Mutate(hyp.ID, func(h *Hypothesis) { h.Status = HypVerified })
			o.emitData("hypothesis_done", res.Rounds, "战线 "+hyp.ID+" 已确认战果，转入下一战线", map[string]any{"hypothesis_id": hyp.ID, "hyp_title": hyp.Title, "outcome": "verified"})
			continue
		}

		switch seg.Kind {
		case "verdict":
			vStatus := HypOpen
			var lastErrVal, bestSigVal, deadEntry string
			scoreDelta := 0

			switch seg.Verdict.Kind {
			case "refuted":
				vStatus = HypRefuted
				lastErrVal = firstNonEmptyStr(seg.Verdict.Reason, "模型提交了证伪理由")
			case "blocked":
				if o.cfg.MaxHypothesisAttempts > 0 && attemptNo >= o.cfg.MaxHypothesisAttempts {
					vStatus = HypExhausted
					lastErrVal = "多次尝试受阻：" + seg.Verdict.Reason
					deadEntry = hyp.Title + ": " + clipRunesStr(seg.Verdict.Reason, 150)
				} else {
					vStatus = HypOpen
					scoreDelta = -25
					bestSigVal = seg.Verdict.Reason
				}
			case "verified":
				lastReason := firstNonEmptyStr(seg.LastHostReason(), seg.Verdict.Reason)
				if o.cfg.MaxHypothesisAttempts > 0 && attemptNo >= o.cfg.MaxHypothesisAttempts {
					vStatus = HypExhausted
					lastErrVal = "声称已验证但宿主独立验证未通过：" + lastReason
					deadEntry = hyp.Title + ": 战果未通过宿主复现验证"
				} else {
					vStatus = HypOpen
					scoreDelta = -15
					lastErrVal = "声称已验证但未过宿主重放：" + lastReason
				}
			}
			o.ledger.Mutate(hyp.ID, func(h *Hypothesis) {
				h.Status = vStatus
				if lastErrVal != "" {
					h.LastError = lastErrVal
				}
				if bestSigVal != "" {
					h.BestSignal = bestSigVal
				}
				h.PriorityScore += scoreDelta
			})
			if vStatus == HypRefuted {
				o.stagMu.Lock()
				o.markProgressLocked("hypothesis_refuted")
				o.stagMu.Unlock()
				o.emitData("hypothesis_closed", res.Rounds, "战线 "+hyp.ID+" 已证伪："+lastErrVal, map[string]any{"hypothesis_id": hyp.ID, "hyp_title": hyp.Title, "outcome": "refuted", "reason": lastErrVal})
				o.ledger.RecordDeadEnd(hyp.Title + " (" + hyp.Target + "): " + clipRunesStr(lastErrVal, 160))
			} else if deadEntry != "" {
				o.ledger.RecordDeadEnd(deadEntry)
			}
			continue

		default: // hot_handoff | context_budget | stalled | idle
			res.Restarts++
			if o.cfg.MaxHypothesisAttempts > 0 && attemptNo >= o.cfg.MaxHypothesisAttempts {
				var lastSig, extraErr string
				o.ledger.Mutate(hyp.ID, func(h *Hypothesis) {
					h.Status = HypExhausted
					if h.LastError == "" {
						extraErr = "多次会话交接/停滞后仍未拿到宿主验证战果（最后进展：" + clipRunesStr(h.BestSignal, 160) + "）"
					}
					lastSig = firstNonEmptyStr(h.BestSignal, "未突破")
				})
				if extraErr != "" {
					o.ledger.Mutate(hyp.ID, func(h *Hypothesis) { h.LastError = extraErr })
				}
				o.ledger.RecordDeadEnd(hyp.Title + " (" + hyp.Target + "): " + clipRunesStr(lastSig, 140))
			} else {
				handoffTxt := seg.Text
				o.ledger.Mutate(hyp.ID, func(h *Hypothesis) {
					h.Status = HypOpen
					// Hot handoff keeps priority so a promising deep chain continues immediately;
					// stalls/idle get deprioritized so other routes also get a turn.
					if seg.Kind == "stalled" || seg.Kind == "idle" {
						h.PriorityScore -= 20
					}
					if strings.TrimSpace(handoffTxt) != "" {
						h.BestSignal = clipRunesStr("上次交接摘要（含精确 payload 与失败列表）："+handoffTxt, 2400)
					}
				})
			}
		}
	}

finish:
	res.StopReason = stopReason
	res.Done = done || stopReason == "all_hypotheses_closed"
	return res
}

func (o *Orch) stopReasonForCtx(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || o.timedOut.Load() {
		return "timeout"
	}
	return "cancelled"
}

func (b Brief) ObjectiveOrDefault() string {
	if strings.TrimSpace(b.Prompt) != "" {
		return b.Prompt
	}
	return "深度安全测试与高价值漏洞挖掘"
}

// --- Phase A: Initial recon & ledger building ---

func (o *Orch) runInitPass(ctx context.Context, workdir string, res *primaryResult) {
	processedSeq := int64(0)
	sess := o.createFreshSession(workdir)
	segCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	compactions := 0
	ag := o.buildAgentForSession(segCtx, sess, "init", &compactions, nil)
	defer func() {
		_ = ag.Cancel(true)
		_ = sess.Close()
	}()

	prompt := o.initialPrompt() + "\n\n" + o.initPassPrompt()
	modelRetries := 0
	for turns := 0; turns < o.cfg.InitPassBudget; turns++ {
		if ctx.Err() != nil || (o.cfg.MaxRounds > 0 && res.Rounds >= o.cfg.MaxRounds) {
			return
		}
		rn := res.Rounds + 1
		_, _ = o.journal.Append(JRoundStart, roundStartData{Round: rn, SessionPath: sess.ID()})
		o.emit("round_start", rn, "初始化测绘")

		stats := runOnePrompt(ctx, ag, prompt)
		res.ToolCalls += stats.ToolCalls
		_, _ = o.journal.Append(JRoundEnd, map[string]any{"round": rn, "tool_calls": stats.ToolCalls, "err": errString(stats.Err)})
		o.emit("round_end", rn, promptLine(stats.Text))
		res.Rounds = int(o.roundsUsedSnapshot())
		if o.cfg.MaxRounds > 0 && res.Rounds >= o.cfg.MaxRounds {
			return
		}
		if turns > o.cfg.InitPassBudget {
			return
		}

		afterSeq := processedSeq
		o.flushNewBotMessages(sess)
		o.collectLedgerItems(sess, afterSeq)
		claimCursor := afterSeq
		o.verifyModelClaimsInSegment(ctx, sess, &claimCursor, nil)
		processedSeq = maxAssistantSeq(sess)
		o.autoHarvestCredentials(ctx, sess, afterSeq)

		if ctx.Err() != nil {
			return
		}
		if stats.Err != nil {
			if errors.Is(stats.Err, context.Canceled) {
				return
			}
			if modelRetries < 4 && isRecoverableModelError(stats.Err) {
				modelRetries++
				bo := modelRetryBackoff(modelRetries)
				if ra := llm.RetryAfterFor(stats.Err); ra > bo {
					bo = ra
				}
				if o.sleepCtx(ctx, bo) {
					return
				}
				continue
			}
			return
		}
		modelRetries = 0

		if strings.Contains(stats.Text, "INIT_DONE") || ParseVerdictDirective(stats.Text) != nil {
			return
		}
		hyps, _ := o.ledger.Snapshot()
		if stats.ToolCalls == 0 && len(hyps) >= 2 {
			return
		}
		if stats.ToolCalls == 0 {
			prompt = "继续用 bash 完成剩余攻击面测绘。发现值得深挖的具体方向随时用 `HYPOTHESIS: {...}` 入账，全部过完主要面后回复 INIT_DONE。"
			continue
		}
		prompt = "继续测绘其余重要攻击面；发现可疑点用一行 `HYPOTHESIS: {\"title\":\"...\",\"target\":\"...\",\"kind\":\"...\",\"location\":\"...\",\"note\":\"为什么可疑与推荐测法\"}` 记入战线池。主要面过完回复 INIT_DONE。不要在单点死磕。"
	}
}

func (o *Orch) runDiscoveryExpansionPass(ctx context.Context, workdir string, res *primaryResult) {
	processedSeq := int64(0)
	sess := o.createFreshSession(workdir)
	compactions := 0
	ag := o.buildAgentForSession(ctx, sess, "expand", &compactions, nil)
	defer func() {
		_ = ag.Cancel(true)
		_ = sess.Close()
	}()
	hyps, dead := o.ledger.Snapshot()
	var deadText strings.Builder
	for _, h := range hyps {
		if h.Status == HypRefuted || h.Status == HypExhausted {
			deadText.WriteString(fmt.Sprintf("- %s (%s): %s\n", h.Title, h.Target, firstNonEmptyStr(h.LastError, "已试过未成功")))
		}
	}
	for _, d := range dead {
		deadText.WriteString("- " + d + "\n")
	}
	p := o.initialPrompt() + "\n\n这是一轮【新角度开拓】。账本里已有方向都已打过：\n" + clipRunesStr(deadText.String(), 3500) +
		"\n请用 bash 换完全不同的思路探测（新端口/隐藏路径/JS 接口/参数差异），最多 5 轮工具调用；若找到未被排除的新方向，用 `HYPOTHESIS: {\"title\":\"...\",\"target\":\"...\",\"kind\":\"...\",\"location\":\"...\",\"note\":\"...\"}` 输出，最后写一行 `VERDICT: refuted 本轮未找到更多可打假设`。"
	if o.cfg.MaxRounds > 0 && res.Rounds >= o.cfg.MaxRounds {
		return
	}
	res.Rounds++
	stats := runOnePrompt(ctx, ag, p)
	res.ToolCalls += stats.ToolCalls
	o.flushNewBotMessages(sess)
	o.collectLedgerItems(sess, processedSeq)
	o.verifyModelClaimsInSegment(ctx, sess, &processedSeq, nil)
}

// --- Deep Attack Session on ONE hypothesis ---

func (o *Orch) runAttackSegment(
	ctx context.Context, workdir string, hyp *Hypothesis, attemptNo int,
	res *primaryResult, globalCompactions *int,
) sliceOutcome {
	segProcessedSeq := int64(0)
	out := sliceOutcome{Kind: "idle"}
	sess := o.createFreshSession(workdir)
	segCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		lastInputTokens int
		noProgressTools int
	)
	liveInputTokens := &atomic.Int64{}
	localCompactions := &atomic.Int32{}
	modelCallsInSeg := 0
	maxSteps := 20

	baseCompactions := int(localCompactions.Load())
	_ = baseCompactions
	preStepStop := func() bool {
		// Fast sandbox-stall check: consecutive command timeouts / backend errors
		// inside this segment can abort the LLM loop without waiting for the
		// outer boundary, releasing the concurrency slot promptly.
		if o.stagnationStopRequested() {
			out.Kind = "stagnation"
			return true
		}
		if !o.cfg.DisableRestart && int(localCompactions.Load()) >= o.cfg.RestartAfterCompactions {
			out.Kind = "hot_handoff"
			return true
		}
		modelCallsInSeg++
		// Context/stall/handoff checks take priority over soft slice step pauses.
		if o.cfg.ContextTokenBudget > 0 && (lastInputTokens >= o.cfg.ContextTokenBudget || int(liveInputTokens.Load()) >= o.cfg.ContextTokenBudget) {
			out.Kind = "context_budget"
			return true
		}
		if o.cfg.NoProgressToolLimit > 0 && noProgressTools >= o.cfg.NoProgressToolLimit {
			out.Kind = "stalled"
			return true
		}
		if modelCallsInSeg > maxSteps {
			out.Kind = "step_pause"
			return true
		}
		// Persistent sandbox stalls (timeouts / backend errors) stop the session
		// early and let the outer watchdog decide graceful exit.
		o.stagMu.Lock()
		stalled, why := o.sandboxStalledLocked()
		if stalled && o.stagExitReason == "" {
			o.stagExitReason = "sandbox_stalled"
			o.stagMu.Unlock()
			o.emitData("status", res.Rounds, "任务优雅退出："+why, map[string]any{"stop_reason": "sandbox_stalled", "graceful": true})
			out.Kind = "stagnation"
			return true
		}
		o.stagMu.Unlock()
		return false
	}

	ag := o.buildAgentCustom(segCtx, sess, "hyp-"+hyp.ID, localCompactions, liveInputTokens, preStepStop)

	defer func() {
		_ = ag.Cancel(true)
		_ = sess.Close()
	}()

	prompt := o.hypothesisPrompt(hyp, attemptNo)
	emptyRetry := false
	if notes := o.drainForkNotes(""); notes != "" {
		prompt += "\n\n【宿主侦察支线结果汇总】\n" + notes
	}
	modelRetries := 0
	idleTextCount := 0
	seenOutputHash := map[string]bool{}

	for {
		if ctx.Err() != nil {
			out.Kind = o.stopReasonForCtx(ctx)
			out.Err = ctx.Err()
			return out
		}
		if o.stagnationStopRequested() {
			_, why := o.GracefulExitRequested()
			out.Kind = "stagnation"
			out.Text = why
			return out
		}
		res.Rounds = int(o.roundsUsedSnapshot())
		if o.cfg.MaxRounds > 0 && res.Rounds >= o.cfg.MaxRounds {
			out.Kind = "stalled" // budget-limited stop, treated by scheduler
			return out
		}

		roundPrompt := prompt
		if emptyRetry {
			roundPrompt = "" // retry in place WITHOUT appending duplicate user message to session
		}
		emptyRetry = false

		stats := runOnePrompt(segCtx, ag, roundPrompt)
		*globalCompactions = int(localCompactions.Load())
		if stats.UsageSeen {
			lastInputTokens = int(stats.InputTokens)
		}
		res.Rounds++
		res.ToolCalls += stats.ToolCalls
		out.ToolCalls += stats.ToolCalls
		out.Compactions = int(localCompactions.Load())
		rn := res.Rounds
		_, _ = o.journal.Append(JRoundEnd, map[string]any{"round": rn, "tool_calls": stats.ToolCalls, "turn_kind": stats.TurnKind, "err": errString(stats.Err), "hyp": hyp.ID})
		o.emit("round_end", rn, fmt.Sprintf("[%s] %s", hyp.ID, promptLine(stats.Text)))

		afterSeq := segProcessedSeq
		o.flushNewBotMessages(sess)
		o.collectLedgerItems(sess, afterSeq)
		claimCursor := afterSeq
		newVds := o.verifyModelClaimsInSegment(ctx, sess, &claimCursor, hyp)
		autoVds := o.autoHarvestCredentials(ctx, sess, afterSeq)
		segProcessedSeq = maxAssistantSeq(sess)
		out.NewVerdicts = append(out.NewVerdicts, newVds...)

		var hostRejectReasons []string
		for _, v := range newVds {
			if v.Status == VerdictVerified {
				out.HasVerifiedNew = true
				o.ledger.Mutate(hyp.ID, func(h *Hypothesis) { h.VerifiedKeys = appendUniqueStr(h.VerifiedKeys, v.Key) })
			} else if v.Status == VerdictUnverified || v.Status == VerdictRejected {
				hostRejectReasons = append(hostRejectReasons, v.Reason)
			}
		}
		for _, v := range autoVds {
			if v.Status == VerdictVerified {
				out.HasVerifiedNew = true
				o.ledger.Mutate(hyp.ID, func(h *Hypothesis) { h.VerifiedKeys = appendUniqueStr(h.VerifiedKeys, v.Key) })
			}
		}

		if stats.ToolCalls > 0 {
			if o.measureInformationGain(sess, seenOutputHash) {
				noProgressTools = 0
				o.stagMu.Lock()
				o.markProgressLocked("output")
				o.stagMu.Unlock()
			} else {
				noProgressTools += stats.ToolCalls
			}
		}

		if ctx.Err() != nil {
			out.Kind = o.stopReasonForCtx(ctx)
			out.Err = ctx.Err()
			return out
		}

		if stats.Err != nil {
			if errors.Is(stats.Err, context.Canceled) {
				out.Kind = "cancelled"
				out.Err = stats.Err
				return out
			}
			if llm.IsContextExceeded(stats.Err) {
				out.Kind = "context_budget"
			} else if modelRetries < 6 && isRecoverableModelError(stats.Err) {
				modelRetries++
				bo := modelRetryBackoff(modelRetries)
				if ra := llm.RetryAfterFor(stats.Err); ra > bo {
					bo = ra
				}
				emptyRetry = true // ag.Prompt("") does NOT append a new user message; re-runs existing context cleanly
				o.emit("verify", rn, fmt.Sprintf("模型连接异常，%s 后重试（%d/6）", bo.Round(time.Second), modelRetries))
				if o.sleepCtx(ctx, bo) {
					out.Kind = "cancelled"
					return out
				}
				continue
			} else {
				out.Kind = "error"
				out.Err = stats.Err
				return out
			}
		} else {
			modelRetries = 0
		}

		res.Rounds = int(o.roundsUsedSnapshot())

		// Soft step-budget slice pause

		if out.Kind == "step_pause" {
			modelCallsInSeg = 0
			out.Kind = ""
			prompt = "继续执行当前战线。如果还在有效推进就直接跑下一步命令；若已穷尽或已验证则写 VERDICT 结案。"
			continue
		}

		// Triggered handoff (from context budget / no-progress / PreStep compaction) -> stateless summary + close segment.
		if out.Kind == "context_budget" || out.Kind == "stalled" || out.Kind == "hot_handoff" {
			summary := o.generateHandoffSummary(ctx, sess, hyp, out.Kind)
			o.saveHandoffToSandbox(ctx, workdir, hyp.ID, summary)
			out.Text = summary
			return out
		}

		// Explicit VERDICT handling
		if vd := ParseVerdictDirective(stats.Text); vd != nil {
			if vd.Kind == "refuted" || vd.Kind == "blocked" {
				out.Kind = "verdict"
				out.Verdict = vd
				out.Text = stats.Text
				return out
			}
			// vd.Kind == "verified": MUST have host-verified loot
			if out.HasVerifiedNew || (o.ledger.Get(hyp.ID) != nil && len(o.ledger.Get(hyp.ID).VerifiedKeys) > 0) {
				out.Kind = "verdict"
				out.Verdict = vd
				out.Text = stats.Text
				return out
			}
			out.VerifierRejects++
			out.LastHostReasonText = joinNonEmpty(hostRejectReasons)
			if out.VerifierRejects > 3 {
				out.Kind = "verdict"
				out.Verdict = vd
				out.Text = stats.Text
				return out
			}
			pushback := "宿主尚未确认这条战线上的任何战果（你的 CLAIM 未通过宿主重放/基线验证，或还没提交 CLAIM）。"
			if out.LastHostReasonText != "" {
				pushback += "具体原因：" + out.LastHostReasonText
			}
			pushback += "\n请立刻用 bash 修正 PoC 脚本（或补 baseline_script）重跑验证后重新发 CLAIM；若确实没打穿，请回复 `VERDICT: refuted 具体原因`。"
			prompt = pushback
			continue
		}

		// Plain text without VERDICT never ends the chain.
		if stats.ToolCalls == 0 {
			idleTextCount++
			if exitReason, nudge := o.checkStagnation(); exitReason != "" {
				o.emitData("status", res.Rounds, "任务优雅退出："+nudge, map[string]any{"stop_reason": exitReason, "graceful": true})
				out.Kind = "stagnation"
				out.Text = nudge
				return out
			} else if nudge != "" {
				o.emitData("stagnation", res.Rounds, nudge, map[string]any{"msg_kind": "stagnation", "watchdog": true})
			}
			if idleTextCount >= o.cfg.IdlePromptLimit {
				out.Kind = "idle"
				out.Text = o.generateHandoffSummary(ctx, sess, hyp, "idle")
				o.saveHandoffToSandbox(ctx, workdir, hyp.ID, out.Text)
				return out
			}
			prompt = "继续用 bash 执行下一步命令。纯文本不会结束这条战线。已验证战果写 CLAIM 再写 VERDICT: verified；打不穿写 VERDICT: refuted 加原因。"
			if len(hostRejectReasons) > 0 {
				prompt += "\n上次 CLAIM 未过宿主验证：" + hostRejectReasons[len(hostRejectReasons)-1]
			}
			o.emit("nudge", rn, "纯文本未结案，继续推进")
			continue
		}
		idleTextCount = 0

		prompt = "继续推进当前战线 " + hyp.ID + "（" + hyp.Title + "，目标 " + hyp.Target + "），不要跑偏到无关目标。拿到确认战果按 CLAIM 格式提交并用 VERDICT: verified 结案。"
		if len(hostRejectReasons) > 0 {
			prompt += "\n【宿主验证反馈】上一条 CLAIM 未通过：" + strings.Join(hostRejectReasons, "；") + "。请修正后重跑。"
		} else if out.HasVerifiedNew {
			prompt = "这条战线已有战果通过宿主独立验证。可以继续顺藤摸瓜扩大同链影响后再写 VERDICT: verified，或现在直接写 VERDICT: verified 结束本战线去打下一战线。"
		}
	}
}

// --- Session & agent construction ---

func (o *Orch) createFreshSession(workdir string) *session.Session {
	sess, _, err := o.createSession(workdir)
	if err != nil {
		s, _ := session.Create("mem-"+fmt.Sprint(time.Now().UnixNano()), workdir, "")
		return s
	}
	return sess
}

func (o *Orch) buildAgentForSession(ctx context.Context, sess *session.Session, label string, compactions *int, preStepStop func() bool) *kagent.Agent {
	live := &atomic.Int64{}
	return o.buildAgentWithFlag(ctx, sess, compactions, live, preStepStop)
}

func (o *Orch) modelMaxTokens() int {
	if o.cfg.ModelMaxTokens > 0 {
		return o.cfg.ModelMaxTokens
	}
	return 0 // 0 = omit max_tokens (do not cap model below its native 64k+ output budget)
}

func (o *Orch) addUsage(u llm.Usage) {
	if u.InputTokens > 0 || u.OutputTokens > 0 {
		o.addTokens(u.InputTokens, u.OutputTokens)
	}
}

// stepBudgetAllow atomically enforces global MaxRounds at every model step
// boundary (including inside a single multi-tool Prompt turn).
// Returns false (reject step) when the round budget is exhausted.
func (o *Orch) stepBudgetAllow() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.cfg.MaxRounds > 0 && o.roundsUsed >= int64(o.cfg.MaxRounds) {
		return false
	}
	o.roundsUsed++
	return true
}

func (o *Orch) buildAgentCustom(ctx context.Context, sess *session.Session, label string, compactions *atomic.Int32, liveInput *atomic.Int64, preStepStop func() bool) *kagent.Agent {
	reg, _ := buildSessionTools(o.backend, sess.CWD(), 300*time.Second, 16000)
	compact := BuildSecurityCompactorWithUsage(o.cfg.Provider, o.cfg.Model, o.cfg.ContextTokenBudget, o.addUsage)
	ag, _ := kagent.New(kagent.Options{
		SystemPrompt:          o.cfg.Persona,
		Model:                 o.cfg.Model,
		Provider:              o.cfg.Provider,
		Tools:                 reg,
		Session:               sess,
		MaxTokens:             o.modelMaxTokens(),
		ReasoningEffort:       o.cfg.ReasoningEffort,
		Temperature:           o.cfg.Temperature,
		ThinkingType:          o.cfg.ThinkingType,
		ThinkingBudget:        o.cfg.ThinkingBudget,
		MaxTokensField:        o.cfg.MaxTokensField,
		MaxParallelToolCalls:  8,
		MaxCompactionsPerTurn: 4,
		Compact:               compact,
		PreStep: func(c context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
			o.flushNewBotMessages(sess)
			if preStepStop != nil && preStepStop() {
				return kagent.PreStepDecision{Reject: true}
			}
			// Hard per-step budget enforcement: a single Prompt can make many tool
			// steps without returning to the outer loop, so MaxRounds must also be
			// enforced here (never only between Prompt calls).
			if !o.stepBudgetAllow() {
				return kagent.PreStepDecision{Reject: true}
			}
			if notes := o.drainSteer(); len(notes) > 0 {
				out := append([]llm.Message{}, claimed...)
				out = append(out, notes...)
				return kagent.PreStepDecision{Claimed: out}
			}
			return kagent.PreStepDecision{}
		},
		OnEvent: func(ev kagent.Event) {
			if ev.Kind == kagent.EventCompacted {
				compactions.Add(1)
			}
			if ev.Kind == kagent.EventAssistantDone && ev.Usage != nil {
				o.addTokens(ev.Usage.InputTokens, ev.Usage.OutputTokens)
				if liveInput != nil {
					liveInput.Store(ev.Usage.InputTokens)
				}
			}
		},
		Hooks: kernelTool.Hooks{PostExecute: o.postExecute},
	})
	_ = label
	return ag
}

func (o *Orch) buildAgentWithFlag(ctx context.Context, sess *session.Session, compactions *int, liveInput *atomic.Int64, preStepStop func() bool) *kagent.Agent {
	reg, _ := buildSessionTools(o.backend, sess.CWD(), 300*time.Second, 16000)
	compact := BuildSecurityCompactorWithUsage(o.cfg.Provider, o.cfg.Model, o.cfg.ContextTokenBudget, o.addUsage)
	stepCounter := 0
	ag, _ := kagent.New(kagent.Options{
		SystemPrompt:          o.cfg.Persona,
		Model:                 o.cfg.Model,
		Provider:              o.cfg.Provider,
		Tools:                 reg,
		Session:               sess,
		MaxTokens:             o.modelMaxTokens(),
		ReasoningEffort:       o.cfg.ReasoningEffort,
		Temperature:           o.cfg.Temperature,
		ThinkingType:          o.cfg.ThinkingType,
		ThinkingBudget:        o.cfg.ThinkingBudget,
		MaxTokensField:        o.cfg.MaxTokensField,
		MaxParallelToolCalls:  8,
		MaxCompactionsPerTurn: 4,
		Compact:               compact,
		PreStep: func(c context.Context, sc kagent.StepContext, claimed []llm.Message) kagent.PreStepDecision {
			stepCounter++
			o.flushNewBotMessages(sess)
			if preStepStop != nil && preStepStop() {
				return kagent.PreStepDecision{Reject: true}
			}
			if !o.stepBudgetAllow() {
				return kagent.PreStepDecision{Reject: true}
			}
			notes := o.drainSteer()
			if stepCounter%12 == 0 || len(notes) > 0 {
				out := append([]llm.Message{}, claimed...)
				if stepCounter%12 == 0 {
					out = append(out, llm.NewTextMessage(llm.RoleUser,
						"[Host checkpoint] 上下文逐渐增大，请在继续当前战线的同时确认精确 payload/失败原因已记录在 handoff_notes.md 中。"))
				}
				out = append(out, notes...)
				return kagent.PreStepDecision{Claimed: out}
			}
			return kagent.PreStepDecision{}
		},
		OnEvent: func(ev kagent.Event) {
			if ev.Kind == kagent.EventCompacted {
				*compactions++
			}
			if ev.Kind == kagent.EventAssistantDone && ev.Usage != nil {
				o.addTokens(ev.Usage.InputTokens, ev.Usage.OutputTokens)
				if liveInput != nil {
					liveInput.Store(ev.Usage.InputTokens)
				}
			}
		},
		Hooks: kernelTool.Hooks{PostExecute: o.postExecute},
	})
	return ag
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
				st.TotalInputTokens += ev.Usage.InputTokens
				st.TotalOutputTokens += ev.Usage.OutputTokens
				st.InputTokens = ev.Usage.InputTokens
				st.UsageSeen = true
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
	if st.Text == "" {
		st.Text = textBuf.String()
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

func maxAssistantSeq(sess *session.Session) int64 {
	var max int64
	for _, ev := range sess.Events() {
		if ev.Type == session.EventAssistantMessage && ev.Seq > max {
			max = ev.Seq
		}
	}
	return max
}

// --- PostExecute repeat hints ---

func (o *Orch) postExecute(ctx context.Context, call llm.Block, res kernelTool.Result) kernelTool.Result {
	if call.Name == "bash" {
		o.recordSandboxOutcome(res.Content, res.IsError)
		// A non-timeout, non-error bash run that produced new output is real
		// forward progress; reset the stagnation clock.
		if !res.IsError && !strings.Contains(res.Content, "Your command timed out after") && strings.TrimSpace(res.Content) != "" && res.Content != "(no output)" {
			o.stagMu.Lock()
			o.markProgressLocked("bash_ok")
			o.stagMu.Unlock()
		}
	}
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
		o.recentSigs = nil
	}
	o.mu.Unlock()

	if stuckWindow {
		res.Content += "\n<hint>You are stuck repeating variations of the SAME command pattern. Change mechanism or conclude with VERDICT: refuted if exhausted.</hint>"
	} else if count >= o.cfg.RepeatCommandLimit {
		res.Content += fmt.Sprintf("\n<hint>Same exact command run %d times with no new progress. Change hypothesis or move forward.</hint>", count)
	}
	o.notifyTool("main", call, res)
	return res
}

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

var (
	quoteRe  = regexp.MustCompile(`'[^']*'|"[^"]*"`)
	hexRe    = regexp.MustCompile(`\b[0-9a-fA-F]{6,}\b`)
	numRe    = regexp.MustCompile(`\d+`)
	spaceRe2 = regexp.MustCompile(`\s+`)
)

func (o *Orch) measureInformationGain(sess *session.Session, seen map[string]bool) bool {
	pairs := extractSessionBashPairs(sess.Events())
	if len(pairs) == 0 {
		return true
	}
	gained := false
	start := len(pairs) - 3
	if start < 0 {
		start = 0
	}
	for _, p := range pairs[start:] {
		out := strings.TrimSpace(p.Output)
		norm := numRe.ReplaceAllString(out, "N")
		if len(norm) > 400 {
			norm = norm[:400]
		}
		if !seen[norm] {
			seen[norm] = true
			gained = true
		}
	}
	return gained
}

// --- Stateless handoff generation (one LLM call, never touches agent's session) ---

func (o *Orch) generateHandoffSummary(ctx context.Context, sess *session.Session, hyp *Hypothesis, reason string) string {
	evs := sess.Events()
	type item struct {
		role string
		text string
	}
	var items []item
	for _, ev := range evs {
		switch ev.Type {
		case session.EventUserMessage, session.EventAssistantMessage, session.EventToolResult:
			var md session.MessageData
			if json.Unmarshal(ev.Data, &md) != nil {
				continue
			}
			role := strings.ToUpper(string(md.Message.Role))
			txt := md.Message.Text()
			for _, tc := range md.Message.ToolCalls() {
				txt += " [CALL " + tc.Name + " " + clipRunesStr(tc.ArgumentsJSON, 800) + "]"
			}
			if role == "TOOL" {
				txt = clipRunesStr(txt, 1600)
			}
			items = append(items, item{role: role, text: txt})
		}
	}
	const maxItems = 28
	if len(items) > maxItems {
		items = items[len(items)-maxItems:]
	}
	var sb strings.Builder
	sb.WriteString("Summarize this security attack session into an EXHAUSTIVE, verbatim-preserving HANDOFF for a fresh agent continuing the SAME hypothesis. Never paraphrase exact values: copy URLs, cookies/tokens/credentials, headers, payloads (with exact quotes/escaping), script file paths and key contents. Include EVERY distinct failed variant you see and its exact blocking response. Output Markdown sections: ## Hypothesis, ## Exact State & Payloads, ## Scripts On Disk, ## Failed Variants, ## Next Commands.\n\n")
	sb.WriteString(fmt.Sprintf("Hypothesis: %s (Target: %s)\n\n", hyp.Title, hyp.Target))
	for _, it := range items {
		sb.WriteString("[" + it.role + "] " + clipRunesStr(it.text, 2000) + "\n")
	}

	cctx, cancel := context.WithTimeout(llm.WithPurpose(ctx, "handoff"), 30*time.Second)
	defer cancel()
	var summaryText string
	var usageReported bool
	for ev, err := range o.cfg.Provider.Stream(cctx, llm.Request{
		Model:     o.cfg.Model,
		System:    "You write precise, verbatim-preserving technical handoffs for security operators. Never drop exact payloads or tokens.",
		Messages:  []llm.Message{llm.NewTextMessage(llm.RoleUser, sb.String())},
		MaxTokens: 2500,
	}) {
		if err != nil {
			break
		}
		if ev.Kind == llm.EventUsage && ev.Usage != nil && !usageReported {
			o.addUsage(*ev.Usage)
			usageReported = true
		}
		if ev.Kind == llm.EventStop {
			summaryText = ev.Message.Text()
			if ev.Usage != nil && !usageReported {
				o.addUsage(*ev.Usage)
				usageReported = true
			}
		}
	}
	if strings.TrimSpace(summaryText) == "" {
		var fb strings.Builder
		fb.WriteString("### Recent tool runs (verbatim raw)\n")
		pairs := extractSessionBashPairs(evs)
		start := len(pairs) - 8
		if start < 0 {
			start = 0
		}
		for _, p := range pairs[start:] {
			fb.WriteString("$ " + clipRunesStr(p.Command, 500) + "\n" + clipRunesStr(p.Output, 700) + "\n")
		}
		summaryText = fb.String()
	}
	return summaryText
}

func (o *Orch) saveHandoffToSandbox(ctx context.Context, workdir, hypID, text string) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	env := map[string]string{"H_N": "0"}
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	const chunk = 4096
	parts := (len(b64) + chunk - 1) / chunk
	env["H_N"] = strconv.Itoa(parts)
	for i := 0; i < parts; i++ {
		s, e := i*chunk, (i+1)*chunk
		if e > len(b64) {
			e = len(b64)
		}
		env["H_"+strconv.Itoa(i)] = b64[s:e]
	}
	safeID := regexp.MustCompile(`[^A-Za-z0-9_]`).ReplaceAllString(hypID, "")
	py := "import os, base64\n" +
		"p = " + strconv.Quote(path.Join(workdir, "handoff_"+safeID+".md")) + "\n" +
		"n = int(os.environ.get('H_N', '0'))\n" +
		"data = base64.b64decode(''.join(os.environ.get('H_' + str(i), '') for i in range(n)))\n" +
		"open(p, 'w', encoding='utf-8').write(data.decode('utf-8'))\nprint(p)\n"
	_, _ = o.backend.Exec(cctx, ExecRequest{
		Argv:      []string{"python3", "-c", py},
		Env:       env,
		Workdir:   workdir,
		TimeoutMS: 10_000,
	})
}

func (o *Orch) readSandboxHandoff(ctx context.Context, workdir, hypID, fallback string) string {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	safeID := regexp.MustCompile(`[^A-Za-z0-9_]`).ReplaceAllString(hypID, "")
	r, err := o.backend.Exec(cctx, ExecRequest{
		Argv:      []string{"bash", "-c", "cat handoff_" + safeID + ".md 2>/dev/null || cat handoff_notes.md 2>/dev/null || cat NOTES.md 2>/dev/null || true"},
		Workdir:   workdir,
		TimeoutMS: 10_000,
	})
	if err == nil && r != nil && strings.TrimSpace(r.Stdout) != "" {
		return clipRunesStr(strings.TrimSpace(r.Stdout), 8000)
	}
	return clipRunesStr(strings.TrimSpace(fallback), 4000)
}

// --- Prompts ---

func (o *Orch) initialPrompt() string {
	p := o.brief.Prompt
	if strings.TrimSpace(p) == "" {
		p = "对授权目标进行深度安全测试，找出能产生真实影响的漏洞（未授权数据访问、RCE、认证绕过、可花费的大模型 API Key 等）。"
	}
	sc := o.currentScope()
	doms := strings.Join(sc.Domains, ", ")
	cidrs := strings.Join(sc.CIDRs, ", ")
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
	return fmt.Sprintf("授权目标：%s\n网络 Scope：%s（严禁测试 Scope 之外的目标；沙箱网络层已做白名单拦截）\n\n总目标：%s\n工作目录：%s（脚本、PoC、记录文件都保存在这里）",
		o.brief.Target, scopeDesc, p, path.Join(o.backend.Root(), "work"))
}

func (o *Orch) initPassPrompt() string {
	return `【当前阶段：初始化测绘与战线建账（暂不做长时间单点死磕）】
你的任务是用有限轮次摸清目标的整体攻击面，并把值得深入挖掘的每一条战线写进账本交给后续的专攻会话去打。
1. 快速识别开放端口/服务、Web 框架与技术栈、可访问的路由/接口/静态 JS、敏感路径（.env、.git、actuator、swagger 等）、公开泄露的凭据（看到 Key 仍用 CLAIM 提交，不要在笔记或报告中写入原文。宿主默认只做脱敏疑似泄露记录，不会自动外呼验证）。
2. 不要在一个难缠的点上反复试十几种 payload —— 把具体可疑点记录成 HYPOTHESIS，后面的专攻会话有充足预算深钻。
3. 每发现一个具体值得挖的方向，输出一行：
HYPOTHESIS: {"title":"具体假设标题","target":"host:port 或完整URL","kind":"unauth|idor|sqli|rce|ssrf|auth_bypass|credential|info","location":"路径或参数","note":"已观察到的现象和推荐的下一步测试方法"}
4. 完成主要面测绘后回复 INIT_DONE。`
}

func (o *Orch) hypothesisPrompt(h *Hypothesis, attemptNo int) string {
	ledgerSnap := o.ledger.SummaryForPrompt()
	lead := ""
	if strings.TrimSpace(h.BestSignal) != "" {
		lead = "\n【之前尝试/交接给你的现场摘要】：\n" + clipRunesStr(h.BestSignal, 2400) + "\n"
	}
	return o.initialPrompt() + "\n\n" + ledgerSnap + "\n" +
		fmt.Sprintf(`【你当前专攻的战线 %s（第 %d 次会话尝试）】
战线标题：%s
攻击目标：%s（漏洞类型倾向：%s，位置：%s）

纪律：
- 你只负责把这一条战线打穿或诚实证伪，**不要跑去打别的无关目标**（有新的独立发现可以用 HYPOTHESIS: 提给账本，宿主会安排别的会话打）。
- 之前的尝试现场（脚本、文件、cookie）仍在沙箱原目录里，先 ls / 读一下之前的脚本和 NOTES.md（如果有）快速进入状态，不要从零重复全量扫描。
%s
- 结案只有两个途径（纯文字汇报进度或说“我准备…”不会结束本战线）：
  1) 打出真战果：写好 PoC 脚本用 bash 跑通（越权/未授权类必须配 baseline_script 对照脚本），按 CLAIM 格式发出，宿主独立验证通过后回复 `+"`VERDICT: verified <简述>`"+`；
  2) 打不通：穷尽了不同机制（不是同一个 payload 换参数重复十次），确认这条路走死时，回复 `+"`VERDICT: refuted <具体失败原因与拦截证据>`"+`。
- 若被环境/WAF 硬阻断且你换了几种机制仍无法继续，回复 `+"`VERDICT: blocked <具体阻塞原因>`"+`。

现在直接开始行动。`,
			h.ID, attemptNo, h.Title, h.Target, h.Kind, h.Location, lead)
}

// --- Segment claim & ledger helpers ---

func (o *Orch) collectLedgerItems(sess *session.Session, afterSeq int64) {
	for _, ev := range sess.Events() {
		if ev.Type != session.EventAssistantMessage || ev.Seq <= afterSeq {
			continue
		}
		var md session.MessageData
		if json.Unmarshal(ev.Data, &md) != nil {
			continue
		}
		for _, h := range ParseHypothesisMarkers(md.Message.Text()) {
			target := h.Target
			if target == "" {
				target = o.brief.Target
			}
			if !o.briefAllowsHypTarget(target) {
				continue
			}
			newH, added := o.ledger.AddHypothesis(h.Title, target, h.Kind, h.Location, firstNonEmptyStr(h.Note, h.Reason))
			if added && newH != nil {
				o.stagMu.Lock()
				o.markProgressLocked("hypothesis")
				o.stagMu.Unlock()
				o.emitData("hypothesis_new", 0, "新候选战线入账："+h.Title, map[string]any{"hypothesis_id": newH.ID, "hyp_title": h.Title, "hyp_kind": newH.Kind, "target": target, "location": h.Location})
			}
		}
	}
}

func (o *Orch) briefAllowsHypTarget(target string) bool {
	sc := o.currentScope()
	if sc.AllowPublicEgress {
		return true
	}
	t := strings.TrimSpace(target)
	if !strings.Contains(t, ".") && !strings.Contains(t, ":") {
		return true
	}
	return sc.AllowsHost(t) || cidrScopeAllows(sc.CIDRs, t)
}

func (o *Orch) verifyModelClaimsInSegment(ctx context.Context, sess *session.Session, lastSeq *int64, hyp *Hypothesis) []Verdict {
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
	roundsSnap := int(o.roundsUsedSnapshot())
	o.mu.Lock()
	for _, vd := range vds {
		if vd.Status == VerdictVerified {
			o.stagMu.Lock()
			o.markProgressLocked("verified")
			o.stagMu.Unlock()
			break
		}
	}
	var out []Verdict
	for _, vd := range vds {
		prev, exists := o.verdicts[vd.Key]
		if exists && prev.Status == VerdictVerified {
			prev.Occurrences += vd.Occurrences
			o.verdicts[vd.Key] = prev
			continue
		}
		o.verdicts[vd.Key] = vd
		if vd.Status != VerdictVerified || !exists {
			verReason := strings.TrimSpace(vd.Reason)
			if len([]rune(verReason)) > 400 {
				verReason = string([]rune(verReason)[:400]) + "…"
			}
			vcls := vd.VulnClass
			vsev := vd.Severity
			o.emitData("verify", roundsSnap, "宿主验证裁决 ["+vcls+"] -> "+string(vd.Status)+": "+verReason, map[string]any{"verdict_status": string(vd.Status), "vuln_class": vcls, "severity": vsev})
		}
		// An evaluated credential claim supersedes any earlier unverified
		// auto-discovered lead for the same secret (the hash is independent
		// of the provider label guessed by the scanner).
		if h := credentialHashSuffix(vd.Key); h != "" && vd.Status != VerdictUnverified {
			for k, old := range o.verdicts {
				if k != vd.Key && credentialHashSuffix(k) == h && old.Status == VerdictUnverified {
					delete(o.verdicts, k)
				}
			}
		}
		out = append(out, vd)
	}
	o.mu.Unlock()
	for _, vd := range out {
		if o.cfg.OnVerdict != nil {
			o.cfg.OnVerdict(vd)
		}
	}
	_, _ = o.journal.Append(JVerdict, verdictJournalData{Key: outKey(out), Verdicts: out})
	return out
}

func (o *Orch) autoHarvestCredentials(_ context.Context, sess *session.Session, afterSeq int64) []Verdict {
	var out []Verdict
	for _, d := range DiscoverSecrets(sess, afterSeq) {
		vd := credentialLead(d.Provider, d.SecretKind, d.Secret, "宿主自动扫描发现疑似凭据")
		o.mu.Lock()
		if o.seenAutoSecrets[vd.Key] || o.hasEvaluatedCredentialLocked(vd.Key) {
			o.seenAutoSecrets[vd.Key] = true
			o.mu.Unlock()
			continue
		}
		o.seenAutoSecrets[vd.Key] = true
		o.verdicts[vd.Key] = vd
		o.mu.Unlock()
		o.stagMu.Lock()
		o.markProgressLocked("credential")
		o.stagMu.Unlock()
		out = append(out, vd)
		if o.cfg.OnVerdict != nil {
			o.cfg.OnVerdict(vd)
		}
	}
	return out
}

// hasEvaluatedCredentialLocked reports whether a credential verdict for the
// same secret hash already exists with an evaluated (non-unverified) status.
// Caller must hold o.mu.
func (o *Orch) hasEvaluatedCredentialLocked(key string) bool {
	h := credentialHashSuffix(key)
	if h == "" {
		return false
	}
	for k, v := range o.verdicts {
		if k != key && credentialHashSuffix(k) == h && v.Status != VerdictUnverified {
			return true
		}
	}
	return false
}

func (o *Orch) sleepInterruptibleBySteer(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-o.steerWake:
			// New instruction pending: let PreStep deliver it on next work item instead of sleeping further.
			return false
		case <-timer.C:
			return false
		}
	}
}

func (o *Orch) sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

func (o *Orch) addTokens(in, out int64) {
	o.mu.Lock()
	o.tokensUsed += in + out
	o.mu.Unlock()
}

func (o *Orch) roundsUsedSnapshot() int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.roundsUsed
}

func (o *Orch) totalTokensUsed() int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.tokensUsed
}

func (o *Orch) notifyTool(label string, call llm.Block, res kernelTool.Result) {
	if o.cfg.OnToolActivity != nil {
		o.cfg.OnToolActivity(label, call, res)
	}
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
		if le.StatusCode == 429 || le.StatusCode >= 500 || le.Retryable || le.StatusCode == 0 {
			return true
		}
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{"eof", "connection reset", "broken pipe", "timeout", "temporarily unavailable", "tls handshake timeout", "rate limit", "overloaded", "all profiles unavailable", "http 5", "http_5", "status 5", "503", "502", "504", "429", "transport"} {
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

func joinNonEmpty(parts []string) string {
	var non []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			non = append(non, p)
		}
	}
	return strings.Join(non, "；")
}

func appendUniqueStr(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func promptLine(s string) string {
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.TrimSpace(l) != "" {
			r := []rune(strings.TrimSpace(l))
			if len(r) > 100 {
				return string(r[:100])
			}
			return string(r)
		}
	}
	return ""
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func outKey(v []Verdict) string {
	var b strings.Builder
	for _, x := range v {
		b.WriteString(x.Key)
		b.WriteByte(',')
	}
	return b.String()
}

func lastEventSeq(sess *session.Session) int64 {
	evs := sess.Events()
	if len(evs) == 0 {
		return 0
	}
	return evs[len(evs)-1].Seq
}

func countAssistantUsageEvents(sess *session.Session, afterSeq int64) int {
	count := 0
	for _, ev := range sess.Events() {
		if ev.Seq <= afterSeq {
			continue
		}
		if ev.Type == session.EventAssistantMessage {
			var md session.MessageData
			if json.Unmarshal(ev.Data, &md) == nil && md.Usage != nil {
				count++
			}
		}
	}
	return count
}

// reopenExhaustedForDeepCycle reopens previously exhausted (NOT refuted) hypotheses with a small
// priority bump in early cycles so deep chains are revisited with new knowledge.
// reopenExhaustedForDeepCycle reopens exhausted (NOT refuted) hypotheses WITHOUT wiping
// their negative priority scores and WITHOUT endlessly resurrecting the same dead hypothesis:
// each hypothesis is reopened at most 2 times across the lifetime of the run.
func (o *Orch) reopenExhaustedForDeepCycle() {
	if o.deepReopenCounts == nil {
		o.deepReopenCounts = map[string]int{}
	}
	hyps, _ := o.ledger.Snapshot()
	for _, h := range hyps {
		if h.Status != HypExhausted {
			continue
		}
		if o.deepReopenCounts[h.ID] >= 2 {
			continue // stop recycling confirmed-dead hypotheses forever
		}
		o.deepReopenCounts[h.ID]++
		o.ledger.Mutate(h.ID, func(m *Hypothesis) {
			m.Status = HypOpen
			// Keep m.PriorityScore negative so genuinely dead low-priority leads are NOT promoted to 0.
		})
	}
}

// totalVerifiedKeyCount counts distinct verified loot/keys across all hypotheses.
func (o *Orch) totalVerifiedKeyCount() int {
	hyps, _ := o.ledger.Snapshot()
	seen := map[string]bool{}
	for _, h := range hyps {
		for _, k := range h.VerifiedKeys {
			if k != "" {
				seen[k] = true
			}
		}
	}
	return len(seen)
}

// deepCycleBackoff tracks zero-progress deep cycles and returns a backoff duration.
// Also flushes pending bot-to-run messages right before sleeping so operator guidance is read.
func (o *Orch) deepCycleBackoff(ctx context.Context) time.Duration {
	cur := o.totalVerifiedKeyCount()
	if cur > o.deepLastVKeyCount {
		o.deepLastVKeyCount = cur
		o.deepIdleCycles = 0
		return 0
	}
	o.deepIdleCycles++
	// On 2nd and 4th idle cycles, proactively notify the supervising Bot that the
	// current deep strategy is plateauing and suggest redirect/wrap_up (non-blocking).
	if o.deepIdleCycles == 2 || o.deepIdleCycles == 4 || o.deepIdleCycles == 8 {
		o.emitData("run_message", int(o.roundsUsedSnapshot()),
			fmt.Sprintf("深度循环已连续 %d 轮没有新增已验证战果（当前已验证关键点 %d 个）。建议负责 Bot 审阅当前战线与死路，决定：1) send_run_message 指定全新的具体子方向/CVE/资产；2) 目标已达成则 mode=wrap_up 收尾归档；3) 继续由 worker 自拓新维度。", o.deepIdleCycles, cur),
			map[string]any{"msg_kind": "stagnation", "idle_cycles": o.deepIdleCycles})
	}
	// Short backoff only (cap 10m) — holding a concurrency slot asleep for 60m starves
	// the queue (we saw a run queued for 19h) while ignoring steer messages during sleep.
	switch {
	case o.deepIdleCycles >= 6:
		return 10 * time.Minute
	case o.deepIdleCycles >= 4:
		return 6 * time.Minute
	case o.deepIdleCycles >= 2:
		return 3 * time.Minute
	default:
		return 0
	}
}

func (o *Orch) runDeepExpansionCycle(ctx context.Context, workdir string, res *primaryResult, cycle int) {
	o.emitData("deep_cycle", res.Rounds, fmt.Sprintf("深度探索第 %d 轮：全量重审死路与已确认情报，开拓新攻击面与深层链条", cycle), map[string]any{"cycle": cycle})
	sess := o.createFreshSession(workdir)
	compactions := 0
	ag := o.buildAgentForSession(ctx, sess, fmt.Sprintf("deep-expand-%d", cycle), &compactions, nil)
	defer func() {
		_ = ag.Cancel(true)
		_ = sess.Close()
	}()
	hyps, dead := o.ledger.Snapshot()
	var known strings.Builder
	var deadText strings.Builder
	for _, h := range hyps {
		if h.Status == HypVerified || len(h.VerifiedKeys) > 0 {
			known.WriteString(fmt.Sprintf("- [已确认成果] %s (%s)\n", h.Title, h.Target))
		} else {
			deadText.WriteString(fmt.Sprintf("- [%s] %s (%s): %s\n", h.Status, h.Title, h.Target, firstNonEmptyStr(h.LastError, "曾试过")))
		}
	}
	for _, d := range dead {
		deadText.WriteString("- " + d + "\n")
	}
	maxRounds := o.cfg.DeepExpansionRounds
	prompt := o.initialPrompt() + fmt.Sprintf(`

## 深度开拓第 %d 轮（必须真刀真枪跑工具，不要空谈）
之前账本里的主要战线已处理过一轮。现在要求你往【更深一层】或【新攻击维度】钻：
- 已有已确认成果（优先围绕它们扩大战果、横向/纵向深挖、组合利用，例如拿到未授权接口→尝试拿配置/密钥/数据库/云权限/内网可达面）：
%s
- 已试过的死路与受阻线索（避免原样重复 payload，但要换机制/编码/协议/新端点）：
%s

本周期指定主攻维度（防止与上一轮重复）：%s

行动要求（最多 %d 轮工具调用，必须充分利用工具）：
1. 读取 NOTES.md、facts.log 与 ../skills-ro/ 里相关 Skill 指南，用 bash 真实执行探测脚本。
2. 挖掘新的攻击维度（CVE 主线优先）：先检查是否已识别组件的精确版本但未匹配的 CVE（运行 ./.orch-bin/orch-cve search "<产品>" --version <版本> 与 orch-cve poc <CVE-ID> 拉取 PoC 复测）；再挖掘隐藏接口/参数、子域或相关 IP 资产（./.orch-bin/orch-platform list_assets、./.orch-bin/orch-intel web_search / shodan）、JS bundle 源码审计、认证绕过变体、SSRF/反序列化/RCE 链条组合等。不要把时间浪费在反复盲搜公开仓库泄露 Key 上。
3. 每发现值得验证的新方向立即输出一行 HYPOTHESIS: {"title":"...","target":"具体 host:port 或 URL","kind":"...","location":"...","note":"线索与测法"}（至少尝试提出 2-5 个具体可执行的新战线假设）。
4. 如果发现确认的可利用战果，直接写 PoC 脚本并输出 CLAIM。最后一行输出 INIT_DONE。`, cycle, firstNonEmptyStr(clipRunesStr(known.String(), 3000), "（暂无）"), firstNonEmptyStr(clipRunesStr(deadText.String(), 3500), "（暂无）"), deepCycleStrategyFocus(cycle), maxRounds)

	processedSeq := int64(0)
	for r := 0; r < maxRounds; r++ {
		if ctx.Err() != nil || (o.cfg.MaxRounds > 0 && res.Rounds >= o.cfg.MaxRounds) {
			return
		}
		if o.stagnationStopRequested() {
			return
		}
		stats := runOnePrompt(ctx, ag, prompt)
		res.ToolCalls += stats.ToolCalls
		res.Rounds = int(o.roundsUsedSnapshot())
		o.flushNewBotMessages(sess)
		o.collectLedgerItems(sess, processedSeq)
		o.verifyModelClaimsInSegment(ctx, sess, &processedSeq, nil)
		if stats.Text == "" && r > 0 {
			break
		}
		prompt = "继续执行，输出尚未覆盖的新 HYPOTHESIS 或推进 CLAIM，最后写 INIT_DONE。"
	}
}

func (o *Orch) seedDeepContinuationHypothesis(cycle int) *Hypothesis {
	brief := o.brief
	title := fmt.Sprintf("深度开拓第%d轮：组件版本复核与 CVE 利用链深挖（第%d波）", cycle, cycle)
	target := brief.Target
	kind := classifyKindFromText(brief.ObjectiveOrDefault() + " rce unauth auth_bypass ssrf")
	o.ledger.AddHypothesis(title, target, kind, fmt.Sprintf("deep-cycle-%d", cycle), fmt.Sprintf("深度循环第 %d 轮自动派生：先读 NOTES.md 与 facts.log 复用已有精确组件版本，用 ./.orch-bin/orch-cve search 复查新匹配 CVE 并用 orch-cve poc 拉取 PoC 改造验证，结合资产库 list_assets 横向扩展", cycle))
	hyps, _ := o.ledger.Snapshot()
	for i := range hyps {
		if strings.Contains(hyps[i].Location, fmt.Sprintf("deep-cycle-%d", cycle)) && hyps[i].Status == HypOpen {
			return &hyps[i]
		}
	}
	return o.ledger.NextOpen(o.cfg.MaxHypothesisAttempts)
}

var reReplyToBot = regexp.MustCompile(`(?m)^\s*REPLY_TO_BOT:\s*(.+)$`)
var reAskBotJSON = regexp.MustCompile(`ASK_BOT:\s*(\{[^
]+\})`)

type botMsgParsed struct {
	Kind  string
	Body  string
	Extra map[string]any
}

func parseBotMessagesFromText(text string) []botMsgParsed {
	var out []botMsgParsed
	for _, m := range reReplyToBot.FindAllStringSubmatch(text, -1) {
		body := strings.TrimSpace(m[1])
		if body == "" {
			continue
		}
		if len([]rune(body)) > 1500 {
			body = string([]rune(body)[:1500]) + "…"
		}
		out = append(out, botMsgParsed{Kind: "reply", Body: body})
	}
	for _, m := range reAskBotJSON.FindAllStringSubmatch(text, -1) {
		var q struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
		}
		if json.Unmarshal([]byte(m[1]), &q) == nil && strings.TrimSpace(q.Question) != "" {
			out = append(out, botMsgParsed{Kind: "question", Body: strings.TrimSpace(q.Question), Extra: map[string]any{"options": q.Options}})
		}
	}
	return out
}

// flushNewBotMessages scans session events newer than lastBotMsgSeq and emits
// any REPLY_TO_BOT / ASK_BOT messages immediately (called every PreStep and at segment end).
func (o *Orch) flushNewBotMessages(sess *session.Session) {
	if sess == nil {
		return
	}
	events := sess.Events()
	// The event Seq is session-local (each fresh segment restarts at 1), so track
	// the cursor per session identity, not per Orch: otherwise after the first
	// segment advances the cursor, every later segment's Seq is <= cursor and all
	// its REPLY_TO_BOT / ASK_BOT lines are silently dropped.
	sessKey := sess.ID()
	if sessKey == "" {
		sessKey = fmt.Sprintf("%p", sess)
	}
	o.repliedSeqMu.Lock()
	defer o.repliedSeqMu.Unlock()
	if o.lastBotMsgSessKey != sessKey {
		o.lastBotMsgSessKey = sessKey
		o.lastBotMsgSeq = 0
	}
	maxSeen := o.lastBotMsgSeq
	var emitList []botMsgParsed
	for _, ev := range events {
		if ev.Seq <= o.lastBotMsgSeq {
			continue
		}
		if ev.Seq > maxSeen {
			maxSeen = ev.Seq
		}
		if ev.Type != session.EventAssistantMessage {
			continue
		}
		var md session.MessageData
		if json.Unmarshal(ev.Data, &md) != nil {
			continue
		}
		emitList = append(emitList, parseBotMessagesFromText(md.Message.Text())...)
	}
	o.lastBotMsgSeq = maxSeen
	roundsSnap := int(o.roundsUsedSnapshot())
	for _, pm := range emitList {
		extra := map[string]any{"msg_kind": pm.Kind}
		for k, v := range pm.Extra {
			extra[k] = v
		}
		o.emitData("run_message", roundsSnap, pm.Body, extra)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// RoundCount and TokenCount expose real-time model-step progress for UI display.
func (o *Orch) RoundCount() int   { return int(o.roundsUsedSnapshot()) }
func (o *Orch) TokenCount() int64 { return o.totalTokensUsed() }

// deepCycleStrategyFocus rotates primary attack dimensions across deep cycles so
// the loop does not keep rediscovering the same generic CVE/key-hunting angles.
func deepCycleStrategyFocus(cycle int) string {
	foci := []string{
		"组件精确版本审计 + 未匹配 CVE 利用链（用 orch-cve search --version 严格比对已识别版本区间，拉 PoC 本地改造验证）",
		"攻击面扩张：从已发现 IP/域名/证书/仓库反查关联子域与相邻端口（list_assets、证书透明日志、JS bundle 端点抽取）",
		"认证与边界绕过：JWT/OAuth/OIDC 配置缺陷、反向代理 Host/路径归一化差异、SSRF 到内部元数据/内部 API（非内网禁止段）、会话固定",
		"已确认战果链式放大：把已有凭据/会话/文件读取能力组合到下一跳（读取配置文件中的二级凭据、横向鉴权复用、提权到控制面）",
		"源码与供应链审计：拉取目标开源组件对应版本源码做静态审计，定位未公开 PoC 的逻辑/反序列化/注入点",
		"隐藏接口与参数污染：从 robots/sitemap/swagger/graphql/OpenAPI/前端 sourcemap 找未鉴权调试/管理接口与参数级绕过",
	}
	return foci[cycle%len(foci)]
}
