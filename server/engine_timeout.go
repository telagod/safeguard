package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/observability"
)

// Task-level timeout coordinator (see docs/task-timeout-and-settle-design.md §4/§8.5).
// Absolute wall clock: one timer goroutine per task with a timeout; when it fires it drives
// the ordered settle sequence:
//   ① settling → ② workers stop claiming new intents / ③ planner drops normal notifies
//   ④ wait for running workers to drain (bounded by grace) → ⑤ one final planner round → ⑥ set the terminal state (guarded)

const (
	settleDrainGrace     = 90 * time.Second // upper bound for running workers to finish gracefully; beyond it, hard cancel
	deadlinePollInterval = 2 * time.Second  // poll interval while the deadline is unstamped / the LLM is not ready
	deadlineMaxSleep     = 30 * time.Second // longest single sleep (allows periodic terminal-state re-checks)
)

// ---------- settling state ----------

// The unique marker prevents a delayed finalizer from clearing the barrier
// installed for a different run of the same task.
type settleMarker struct {
	active   bool
	deadline bool
	review   string
}

const (
	// Stable tag in planner_progress.reason survives changes to the help text.
	settlementReviewTag = "[settlement_unconfirmed] "
	reviewInstructions  = "Review required. Check task activity, goals and usage. Keep the task paused or archive it after review."
	deadlineReview      = settlementReviewTag + "Deadline settlement unconfirmed. " + reviewInstructions
	budgetReview        = settlementReviewTag + "Run budget exhausted. Settlement unconfirmed. " + reviewInstructions
)

func (e *Engine) localSettlementReview(taskID string) string {
	if e != nil {
		if v, ok := e.settling.Load(taskID); ok {
			if marker, _ := v.(*settleMarker); marker != nil {
				return marker.review
			}
		}
	}
	return ""
}

func requiresSettlementReview(p db.PlanningProgress) bool {
	return p.State == "needs_attention" && strings.HasPrefix(p.Reason, settlementReviewTag)
}

// Do not let ordinary admission reset an unresolved final decision. The
// in-process barrier also covers a failed pause write. On reload a durable
// pause retains its review reason, separate from ordinary planner failures.
func (e *Engine) settlementReview(t *Task, paused bool) error {
	if review := e.localSettlementReview(t.ID); review != "" {
		return errors.New(review)
	}
	if !paused || t.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p, err := t.Store.PlanningProgress(ctx)
	if err != nil {
		return fmt.Errorf("cannot verify the paused task's review state: %w", err)
	}
	if requiresSettlementReview(p) {
		return errors.New(p.Reason)
	}
	return nil
}

func (e *Engine) isSettling(taskID string) bool {
	v, _ := e.settling.Load(taskID)
	if marker, ok := v.(*settleMarker); ok {
		return marker.active
	}
	b, _ := v.(bool)
	return b
}

// ---------- in-flight count (worker.Execute + planner.Plan), used for drain ----------

func (e *Engine) inflightCounter(taskID string) *int64 {
	v, _ := e.inflight.LoadOrStore(taskID, new(int64))
	return v.(*int64)
}

// beginTaskOperation atomically registers a task-owned operation unless deletion
// has already installed its barrier, or the engine is draining for shutdown.
// The delete handler and Wait can therefore wait for inflight==0 without a
// check-then-start race admitting work that outlives the drain.
func (e *Engine) beginTaskOperation(taskID string) bool {
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(taskID) {
		return false
	}
	e.runtimeMu.Lock()
	defer e.runtimeMu.Unlock()
	if e.draining {
		return false
	}
	atomic.AddInt64(e.inflightCounter(taskID), 1)
	return true
}

func (e *Engine) decInflight(taskID string) { atomic.AddInt64(e.inflightCounter(taskID), -1) }
func (e *Engine) inflightCount(taskID string) int64 {
	return atomic.LoadInt64(e.inflightCounter(taskID))
}

// inflightTotal is the sum of every task's admitted operations, including
// detached chat runs that are not members of a task WaitGroup.
func (e *Engine) inflightTotal() int64 {
	var n int64
	e.inflight.Range(func(_, v any) bool {
		n += atomic.LoadInt64(v.(*int64))
		return true
	})
	return n
}

// ---------- deadline ----------

// taskDeadline returns the task's absolute deadline (unix). Prefers the in-process
// map (stamped this session); falls back to the DB-loaded value (restart), seeding
// the map. 0 = no timeout / not yet stamped.
func (e *Engine) taskDeadline(t *Task) int64 {
	if v, ok := e.deadline.Load(t.ID); ok {
		return v.(int64)
	}
	deadlineAt := t.lifecycleSnapshot().DeadlineAt
	if deadlineAt > 0 {
		e.deadline.Store(t.ID, deadlineAt)
		return deadlineAt
	}
	return 0
}

// resetTimeoutRevival clears only the per-run timeout state after PostgreSQL has
// atomically committed timeout -> running and reset first_run_at/deadline_at. The
// configured TimeoutSeconds remains on Task, so the next real Planner/Worker run
// stamps a fresh full budget. coordStarted is reset because the coordinator that
// produced the timeout has already completed (or is in its final return path).
func (e *Engine) resetTimeoutRevival(taskID string) {
	e.resetSettledRun(taskID)
	e.deadline.Delete(taskID)
	e.stamped.Delete(taskID)
	e.coordStarted.Delete(taskID)
}

// resetSettledRun clears the settle state of a finished run (settling and the
// budget ledger) so a revived task can plan and claim again. The next ledger
// is seeded from llm_usage, so the spend already recorded still counts.
// It also clears the persisted end_reason of the previous run (ApplyTaskAdmission
// already did in the same UPDATE as the revive; this is idempotent and never
// touches a task that is terminal again).
func (e *Engine) resetSettledRun(taskID string) {
	e.settling.Delete(taskID)
	e.budgets.Delete(taskID)
	if e.m != nil && e.m.pg != nil {
		if n, err := strconv.ParseInt(taskID, 10, 64); err == nil {
			if err := e.m.pg.ClearRunEndReason(n); err != nil {
				log.Printf("[budget] task %s failed to clear end_reason: %v", taskID, err)
			}
		}
	}
}

// stampFirstRun records first_run_at + deadline_at on the FIRST real run (LLM ready)
// of a timeout task, once per process. No-op when the task has no timeout.
func (e *Engine) stampFirstRun(t *Task) {
	if t.TimeoutSeconds <= 0 {
		return
	}
	if _, loaded := e.stamped.LoadOrStore(t.ID, true); loaded {
		return
	}
	dl, err := e.m.StampTaskFirstRun(t.ID)
	if err != nil {
		log.Printf("[deadline] task %s failed to stamp first_run: %v", t.ID, err)
		e.stamped.Delete(t.ID) // allow the next attempt to retry
		return
	}
	if dl > 0 {
		e.deadline.Store(t.ID, dl)
		log.Printf("[deadline] task %s first run, deadline at %s", t.ID, time.Unix(dl, 0).Format("2006-01-02 15:04:05"))
	}
}

// clockCtx layers the task's TaskClock (absolute deadline) onto a run's context so
// worker/planner can clamp their wall-clock budget and pick per-run vs task-timeout
// wrap-up words. final marks the coordinator-driven terminal planner round.
func (e *Engine) clockCtx(base context.Context, t *Task, final bool) context.Context {
	dl := e.taskDeadline(t)
	if dl <= 0 && !final {
		return base // no timeout → unchanged behavior
	}
	return agent.WithTaskClock(base, agent.TaskClock{DeadlineUnix: dl, BudgetSeconds: t.TimeoutSeconds, Final: final})
}

// ---------- coordinator ----------

// startDeadlineCoordinator launches the per-task deadline timer once (idempotent).
// Called from Run() and from the restart reload path, so non-active timeout tasks
// still get settled after their deadline even without live planner/worker loops.
func (e *Engine) startDeadlineCoordinator(ctx context.Context, t *Task) {
	if t == nil || t.TimeoutSeconds <= 0 {
		return
	}
	e.deleteMu.RLock()
	if e.IsDeleting(t.ID) {
		e.deleteMu.RUnlock()
		return
	}
	if _, loaded := e.coordStarted.LoadOrStore(t.ID, true); loaded {
		e.deleteMu.RUnlock()
		return
	}
	rt := e.registerTaskRoutines(ctx, t.ID, 1)
	e.deleteMu.RUnlock()
	if rt == nil {
		e.coordStarted.Delete(t.ID)
		return
	}
	runTaskRoutine(rt, func(loopCtx context.Context) { e.deadlineCoordinator(loopCtx, t) })
}

// deadlineCoordinator waits until the task's absolute deadline, then runs the settle
// sequence. The budget counts running time only: it never settles while the task
// is user-paused, and resuming credits the paused interval back onto deadline_at
// (#1), so the deadline is re-read once the pause ends.
func (e *Engine) deadlineCoordinator(ctx context.Context, t *Task) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			return // already finished (goals met / failed) — nothing to time out
		}
		// Never enter a final round through an admission or pause barrier.
		// Only a user pause credits time back to the persisted deadline.
		life := t.lifecycleSnapshot()
		if life.Paused || life.Queued || e.IsPaused(t.ID) {
			if sleepCtx(ctx, deadlinePollInterval) {
				return
			}
			continue
		}
		dl := e.taskDeadline(t)
		if dl <= 0 {
			if sleepCtx(ctx, deadlinePollInterval) { // not yet stamped (task hasn't really run)
				return
			}
			continue
		}
		if remaining := time.Until(time.Unix(dl, 0)); remaining > 0 {
			nap := min(remaining, deadlineMaxSleep)
			if sleepCtx(ctx, nap) {
				return
			}
			continue
		}
		if live := t.lifecycleSnapshot().DeadlineAt; live > dl {
			// A resume credited the pause after this deadline was cached.
			e.deadline.Store(t.ID, live)
			continue
		}
		e.settleTask(ctx, t, false)
		return
	}
}

// settleTask runs the ordered settle sequence once (§4 steps ①–⑥). budget = the
// task run budget is exhausted (budget.go) instead of the deadline: same sequence,
// the final round carries the budget wrap-up words.
func (e *Engine) settleTask(ctx context.Context, t *Task, budget bool) {
	if ctx.Err() != nil || e.IsDeleting(t.ID) {
		return
	}
	if e.m == nil || e.m.pg == nil {
		// Even with no ledger connection, hard limits must cancel existing work.
		if e.budgetHardExhausted(t.ID) {
			e.cancelExec(t.ID, agent.AbortSettleDrainTimeout)
		}
		return
	}
	marker := &settleMarker{active: true, deadline: !budget}
	if _, loaded := e.settling.LoadOrStore(t.ID, marker); loaded {
		return
	}
	id, parseErr := strconv.ParseInt(t.ID, 10, 64)
	if parseErr != nil {
		e.settling.CompareAndDelete(t.ID, marker)
		return
	}
	defer func() {
		if !isTerminalStatus(t.lifecycleSnapshot().Status) && e.settling.CompareAndDelete(t.ID, marker) {
			e.coordStarted.Delete(t.ID)
		}
	}()
	if !e.canSettle(t) {
		return
	}
	revision, revErr := e.m.pg.TaskWorkRevision(id)
	if revErr != nil {
		log.Printf("[deadline] task %s could not verify run revision: %v", t.ID, revErr)
		if e.beginTaskOperation(t.ID) {
			defer e.decInflight(t.ID)
			e.blockSettlement(t, marker, "Task revision unavailable during settlement")
		}
		return
	}
	if budget {
		log.Printf("[budget] task %s run budget exhausted, entering the settle sequence", t.ID)
	} else {
		log.Printf("[deadline] task %s reached the timeout limit, entering the settle sequence", t.ID)
	}

	hardBudget := e.budgetHardExhausted(t.ID)
	if hardBudget {
		// Lifetime spend already exceeded budget + wrap-up reserve: cancel any
		// in-flight planner/worker calls immediately instead of letting them burn
		// through the full drain grace window.
		e.cancelExec(t.ID, agent.AbortSettleDrainTimeout)
	}

	// ④ wait for running workers/planners to drain (running runs enter wrap-up on their own
	// via the clamped MaxDuration); if not drained within the grace period, hard-cancel the
	// task's exec ctx (the settling-aware branches classify it correctly).
	hardStop := time.Now().Add(settleDrainGrace)
	for e.inflightCount(t.ID) > 0 {
		if time.Now().After(hardStop) {
			log.Printf("[deadline] task %s drain timed out (%s), hard-cancelling running runs", t.ID, settleDrainGrace)
			e.cancelExec(t.ID, agent.AbortSettleDrainTimeout)
			_ = sleepCtx(ctx, 3*time.Second) // give the worker branches a moment to persist/classify
			break
		}
		if sleepCtx(ctx, 500*time.Millisecond) {
			return // whole engine shutting down
		}
	}

	// ⑤ one final planner round (task-timeout words, final goal judgment, no new intents).
	// Circuit breaker: once lifetime spend has already exceeded the task budget plus
	// its wrap-up reserve, skip the final planner round so an over-budget task never
	// burns extra LLM calls while settling.
	var met bool
	if hardBudget || e.budgetHardExhausted(t.ID) {
		hardBudget = true
		log.Printf("[budget] task %s spend blocked or unavailable, skipping final planner round", t.ID)
	} else {
		met = e.runFinalPlannerRound(ctx, t, budget)
	}
	if !e.beginTaskOperation(t.ID) {
		return
	}
	defer e.decInflight(t.ID)

	// ⑥ set the terminal state (guarded): met → done (completed); otherwise timeout. If the
	// normal path already settled done first, the guard (SetTaskStatusGuarded) rejects the
	// overwrite, preserving the completed semantics. A budget-exhausted run reuses the
	// timeout state (a resource limit ended it; no new task status), is marked by an
	// activity record, and stores tasks.end_reason=budget with the status (read back by
	// the coverage ledger's completeness; cleared when a revive starts a new run).
	if e.budgetUnavailable(t.ID) || !e.dispatchAllowed() {
		e.blockSettlement(t, marker, "Budget accounting or dispatch ownership was not confirmed")
		return
	}
	status := "timeout"
	if met {
		status = "done"
	}
	endReason := ""
	if budget {
		endReason = db.EndReasonBudget
	}
	if ctx.Err() != nil || !e.canSettle(t) {
		return
	}
	won, err := e.m.setTaskTerminal(t.ID, status, endReason, &revision)
	if !won && err == nil && status == "done" {
		// A final round cannot declare success while work or required coverage
		// remains. Record the limit only if this is still the same revision.
		status = "timeout"
		won, err = e.m.setTaskTerminal(t.ID, status, endReason, &revision)
	}
	switch {
	case err != nil:
		log.Printf("[deadline] task %s failed to settle the terminal state: %v", t.ID, err)
		e.blockSettlement(t, marker, "Task settlement could not be confirmed")
	case won:
		log.Printf("[deadline] task %s settle complete, terminal state=%s", t.ID, status)
		if budget && t.Store != nil {
			summary := "Task run budget exhausted: task stopped (final state " + status + ")"
			if hardBudget {
				summary = "Task run budget exhausted beyond wrap-up reserve: skipped final planner round, task stopped (final state " + status + ")"
			}
			e.emitActivity(t, db.Activity{Worker: "system", Kind: "text", Summary: summary})
		}
	default:
		log.Printf("[deadline] task %s changed before settlement, outcome discarded", t.ID)
		e.blockSettlement(t, marker, "Task changed during settlement")
	}
}

// Resolution and drain can take time. An operator pause or queue transfer
// during either wait must not be followed by a new final call.
func (e *Engine) canSettle(t *Task) bool {
	life := t.lifecycleSnapshot()
	return !life.Paused && !life.Queued && !isTerminalStatus(life.Status) &&
		!e.IsPaused(t.ID) && !e.IsDeleting(t.ID)
}

// An uncommitted final decision is never a reason to retry a final round or
// leave the task running without its deadline. Quarantine the same active run
// for review. Preserve a concurrent pause, queue transfer, deletion or finish.
func (e *Engine) blockSettlement(t *Task, marker *settleMarker, reason string) {
	e.m.taskStateMu.Lock()
	current, _ := e.settling.Load(t.ID)
	life := t.lifecycleSnapshot()
	if current != marker || life.Paused || life.Queued || isTerminalStatus(life.Status) || e.IsDeleting(t.ID) {
		e.m.taskStateMu.Unlock()
		return
	}
	review := deadlineReview
	if !marker.deadline {
		review = budgetReview
	}
	// Replacing the marker prevents the old coordinator's deferred cleanup
	// from removing the review barrier or letting a second final round start.
	if !e.settling.CompareAndSwap(t.ID, marker, &settleMarker{active: true, review: review}) {
		e.m.taskStateMu.Unlock()
		return
	}
	e.paused.Store(t.ID, true)
	e.cancelExec(t.ID, errors.New(review))
	err := e.m.applyTaskPauseLocked(t.ID, false)
	e.m.taskStateMu.Unlock()
	if errors.Is(err, db.ErrDispatchLost) {
		// Keep the local barrier. The successor owns durable state and
		// must not inherit a new review reason from this callback.
		return
	}
	reason += ". " + review
	if err != nil {
		log.Printf("[deadline] task %s could not persist settlement pause: %v", t.ID, err)
		reason += " Persistent pause unconfirmed."
	}
	if t.Store == nil || e.IsDeleting(t.ID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	snapshot, err := t.Store.PlanningSnapshot(ctx)
	if err == nil {
		err = t.Store.SavePlanningProgress(ctx, snapshot, "needs_attention", review, nil)
	}
	if errors.Is(err, db.ErrDispatchLost) {
		return
	}
	if err != nil {
		log.Printf("[deadline] task %s could not persist review reason: %v", t.ID, err)
	}
	e.emitActivity(t, db.Activity{Worker: "system", Kind: "text", IsError: true, Summary: reason})
}

// runFinalPlannerRound drives exactly ONE terminal planner round with the
// task-timeout planner words (final goal judgment; no new intents). Waits for the
// LLM to be ready (bounded by ctx) so a completable task isn't mis-judged timeout.
func (e *Engine) runFinalPlannerRound(ctx context.Context, t *Task, budget bool) (met bool) {
	if ctx.Err() != nil || !e.canSettle(t) {
		return false
	}
	planner, _ := e.snapshotFor(t)
	for planner == nil {
		if sleepCtx(ctx, deadlinePollInterval) {
			return false
		}
		if !e.canSettle(t) {
			return false
		}
		planner, _ = e.snapshotFor(t)
	}
	if ctx.Err() != nil || !e.canSettle(t) {
		return false
	}
	// Independent ctx (not wired to execCancel, so a pause/hard cancel cannot interrupt this
	// final round), with Final injecting the task-timeout words.
	fctx := e.clockCtx(ctx, t, !budget)
	fctx, meter, ok := e.reservePlannerRound(fctx, t, true, budget)
	if !ok {
		return false
	}
	defer meter.Finish()
	label := "task timeout settle"
	if budget {
		label = "task budget settle"
	}
	if !e.beginTaskOperation(t.ID) {
		return false
	}
	defer e.decInflight(t.ID)
	emit := func(r db.Activity) { e.emitActivity(t, r) }
	e.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
		Summary: fmt.Sprintf("%s · final judgment (round %d)", label, e.nextPlannerRound(t.ID))})
	tTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	// The final round judges, it does not explore: a gated call never waits here.
	fctx = e.plannerGateContext(fctx, t, 0)
	e.BeginLLMCall(t.ID)
	spanCtx, span := observability.Default().StartSpan(fctx, "planner.final_round", map[string]any{
		"task_id": tTaskID, "label": label,
	})
	met, reason, err := planner.Plan(spanCtx, tTaskID, e.m.assets, t.Store, t.Goal, t.drainTriggers(), t.TargetGuard.Hooks(), emit)
	status := "ok"
	if err != nil {
		status = "error"
	}
	observability.Default().EndSpan(span, status, err)
	e.EndLLMCall(t.ID)
	if err != nil {
		log.Printf("[deadline] task %s final planning error: %v", t.ID, err)
	} else if met {
		log.Printf("[deadline] task %s final judgment: goal met: %q", t.ID, reason)
	}
	return met
}

// refreshTaskDeadline re-seeds the cached deadline from the live handle after an
// admission moved deadline_at (the paused interval credited back on resume).
func (e *Engine) refreshTaskDeadline(t *Task) {
	if dl := t.lifecycleSnapshot().DeadlineAt; dl > 0 {
		e.deadline.Store(t.ID, dl)
	}
}

// ExtendTaskDeadline updates the engine's cached deadline and ensures the
// deadline coordinator is running for this task.
func (e *Engine) ExtendTaskDeadline(ctx context.Context, t *Task, deadlineAt int64) {
	if e == nil || t == nil {
		return
	}
	if deadlineAt > 0 {
		e.deadline.Store(t.ID, deadlineAt)
	}
	e.startDeadlineCoordinator(ctx, t)
}
