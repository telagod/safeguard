package orch

import (
	"fmt"
	"strings"
	"time"
)

// Stagnation / sandbox-stall watchdog configuration and state.
//
// Design intent: a DeepLoop run has NO round or wall-clock cap (owner decision),
// but it must never spin forever with zero progress or against a dead sandbox.
// We therefore track concrete PROGRESS signals (new verified verdict, new
// hypothesis, new loot/claim, new distinct command output, state-changing tool
// call) and SANDBOX HEALTH (consecutive command timeouts / backend errors).
//
// When the run goes quiet for a long time we do a graceful escalation:
//   1) soft nudge + notify supervising Bot (stagnation event, keeps running)
//   2) hard budget reached -> set graceful exit reason ("stagnation" or
//      "sandbox_stalled") and stop cleanly at the next segment boundary.
// Any new progress signal resets the counters immediately.

const (
	defaultStagnationNoProgress    = 45 * time.Minute
	defaultStagnationHard          = 2 * time.Hour
	defaultSandboxStallTimeouts    = 6
	defaultSandboxStallWindow      = 30 * time.Minute
	defaultSandboxErrorBurst       = 8
	defaultStagnationNudgeInterval = 10 * time.Minute
)

// StagnationState is exported for depth/status views and tests.
type StagnationState struct {
	LastProgressAt   time.Time `json:"last_progress_at"`
	LastNudgeAt      time.Time `json:"last_nudge_at"`
	ProgressSignals  int64     `json:"progress_signals"`
	IdleMinutes      int       `json:"idle_minutes"`
	ConsecTimeouts   int       `json:"consec_timeouts"`
	ConsecBackErrors int       `json:"consec_backend_errors"`
	ExitReason       string    `json:"exit_reason,omitempty"`
}

func (c *Config) stagnationConfig() (soft, hard time.Duration, stallTimeouts int, stallWindow time.Duration, errorBurst int, nudgeEvery time.Duration) {
	soft = c.StagnationNoProgress
	if soft <= 0 {
		soft = defaultStagnationNoProgress
	}
	hard = c.StagnationHardExit
	if hard <= 0 {
		hard = defaultStagnationHard
	}
	if hard < soft {
		hard = soft
	}
	stallTimeouts = c.SandboxStallTimeouts
	if stallTimeouts <= 0 {
		stallTimeouts = defaultSandboxStallTimeouts
	}
	stallWindow = c.SandboxStallWindow
	if stallWindow <= 0 {
		stallWindow = defaultSandboxStallWindow
	}
	errorBurst = c.SandboxErrorBurst
	if errorBurst <= 0 {
		errorBurst = defaultSandboxErrorBurst
	}
	nudgeEvery = c.StagnationNudgeInterval
	if nudgeEvery <= 0 {
		nudgeEvery = defaultStagnationNudgeInterval
	}
	return
}

// markProgressLocked records a concrete progress signal and resets stall counters.
// Caller must hold o.stagMu.
func (o *Orch) markProgressLocked(kind string) {
	o.stagLastProgress = o.now()
	o.stagProgressSignals++
	o.stagConsecTimeouts = 0
	o.stagConsecBackendErr = 0
	_ = kind
}

// NoteProgress is the public hook for external progress observers (e.g. new
// verified loot arriving from the host verifier).
func (o *Orch) NoteProgress(kind string) {
	o.stagMu.Lock()
	o.markProgressLocked(kind)
	o.stagMu.Unlock()
}

// recordSandboxOutcome updates consecutive timeout/backend-error counters based
// on one tool execution result. Called from postExecute for bash calls.
func (o *Orch) recordSandboxOutcome(content string, isErr bool) {
	timedOut := strings.Contains(content, "Your command timed out after") ||
		strings.Contains(content, "timed out after") && strings.Contains(content, "partial output")
	backendErr := isErr && (strings.Contains(content, "backend") ||
		strings.Contains(content, "sandbox") ||
		strings.Contains(content, "connection refused") ||
		strings.Contains(content, "connection reset") ||
		strings.Contains(content, "no such container") ||
		strings.Contains(content, "i/o timeout") ||
		strings.Contains(content, "policy fenced") ||
		strings.Contains(content, "runner") && strings.Contains(content, "error"))
	now := o.now()
	o.stagMu.Lock()
	defer o.stagMu.Unlock()
	if o.stagLastProgress.IsZero() {
		o.stagLastProgress = now
	}
	if timedOut {
		o.stagConsecTimeouts++
		o.stagTimeoutTimes = append(o.stagTimeoutTimes, now)
	} else {
		o.stagConsecTimeouts = 0
		o.stagTimeoutTimes = nil
	}
	if backendErr {
		o.stagConsecBackendErr++
	} else if !isErr {
		o.stagConsecBackendErr = 0
	}
	// Drop timestamps outside the stall window.
	cut := now.Add(-defaultSandboxStallWindow)
	if len(o.stagTimeoutTimes) > 0 {
		kept := o.stagTimeoutTimes[:0]
		for _, t := range o.stagTimeoutTimes {
			if t.After(cut) {
				kept = append(kept, t)
			}
		}
		o.stagTimeoutTimes = kept
	}
}

// sandboxStalledLocked reports whether the sandbox appears dead or persistently
// unusable based on recent timeout/backend-error bursts.
func (o *Orch) sandboxStalledLocked() (bool, string) {
	_, _, stallTimeouts, stallWindow, errorBurst, _ := o.cfg.stagnationConfig()
	if o.stagConsecBackendErr >= errorBurst {
		return true, fmt.Sprintf("沙箱连续 %d 次后端错误（不可用）", o.stagConsecBackendErr)
	}
	if len(o.stagTimeoutTimes) >= stallTimeouts {
		cut := o.now().Add(-stallWindow)
		n := 0
		for _, t := range o.stagTimeoutTimes {
			if t.After(cut) {
				n++
			}
		}
		if n >= stallTimeouts {
			return true, fmt.Sprintf("沙箱在 %d 分钟内连续 %d 次命令超时", int(stallWindow.Minutes()), n)
		}
	}
	return false, ""
}

// checkStagnation evaluates the graceful-exit conditions. It is called at
// segment/cycle boundaries (never in the middle of a model call). It returns:
//   - exitReason (non-empty => caller should stop cleanly with this reason)
//   - nudge text (non-empty => emit a stagnation event / nudge the Bot)
func (o *Orch) checkStagnation() (exitReason, nudge string) {
	soft, hard, _, _, _, nudgeEvery := o.cfg.stagnationConfig()
	now := o.now()
	o.stagMu.Lock()
	defer o.stagMu.Unlock()
	if o.stagLastProgress.IsZero() {
		o.stagLastProgress = now
		return "", ""
	}
	if stalled, why := o.sandboxStalledLocked(); stalled {
		o.stagExitReason = "sandbox_stalled"
		return "sandbox_stalled", "沙箱疑似卡死：" + why
	}
	idle := now.Sub(o.stagLastProgress)
	if idle >= hard {
		o.stagExitReason = "stagnation"
		return "stagnation", fmt.Sprintf("连续 %d 分钟没有任何新进展（无新战果/新假设/新输出），优雅退出释放并发槽位", int(idle.Minutes()))
	}
	if idle >= soft && (o.stagLastNudge.IsZero() || now.Sub(o.stagLastNudge) >= nudgeEvery) {
		o.stagLastNudge = now
		return "", fmt.Sprintf("深度循环已连续 %d 分钟无任何新进展（当前已验证 %d 条、假设 %d 条）。请立即改变策略：换全新攻击面/参数/CVE 链，或若确实已无新角度请回复 `VERDICT: refuted`/由 Bot 执行 wrap_up 收尾；若连续无进展达到 %d 分钟系统将优雅退出并释放并发槽位。",
			int(idle.Minutes()), o.totalVerifiedKeyCount(), o.ledgerLen(), int(hard.Minutes()))
	}
	return "", ""
}

func (o *Orch) now() time.Time {
	if o.nowFn != nil {
		return o.nowFn()
	}
	return time.Now()
}

func (o *Orch) ledgerLen() int {
	hyps, _ := o.ledger.Snapshot()
	return len(hyps)
}

// StagnationSnapshot returns a read-only view of the watchdog state.
func (o *Orch) StagnationSnapshot() StagnationState {
	o.stagMu.Lock()
	defer o.stagMu.Unlock()
	st := StagnationState{
		LastProgressAt:   o.stagLastProgress,
		LastNudgeAt:      o.stagLastNudge,
		ProgressSignals:  o.stagProgressSignals,
		ConsecTimeouts:   o.stagConsecTimeouts,
		ConsecBackErrors: o.stagConsecBackendErr,
		ExitReason:       o.stagExitReason,
	}
	if !o.stagLastProgress.IsZero() {
		st.IdleMinutes = int(time.Since(o.stagLastProgress).Minutes())
	}
	return st
}

// stagnationStopRequested is the cheap check used inside loops.
func (o *Orch) stagnationStopRequested() bool {
	o.stagMu.Lock()
	defer o.stagMu.Unlock()
	return o.stagExitReason != ""
}

// GracefulExitRequested reports whether the watchdog requested a clean exit.
func (o *Orch) GracefulExitRequested() (bool, string) {
	o.stagMu.Lock()
	defer o.stagMu.Unlock()
	return o.stagExitReason != "", o.stagExitReason
}
