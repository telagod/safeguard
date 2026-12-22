package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

type goalSpec struct {
	Text      string
	VulnClass string
}

// launchTask runs the shared post-creation sequence for a task created via ANY
// path (HTTP createTask or orchestration spawn_task), avoiding copy-paste in both places:
//  1. seed the root assets to feed the event-driven loop;
//  2. an optional seed intent so the worker starts without waiting for the first planner round;
//  3. decompose goals asynchronously in the background (emit a "round 0 goal decomposition" round + LLM decomposition steps + each goal, visible in the UI),
//     then engine.Run once done — the engine starts only after the goal nodes are ready, avoiding a race where the planner runs before the goals exist.
//
// Asynchronous (goroutine) so the caller returns immediately; both paths behave the same: the task exists in seconds and goals decompose in the background.
func (s *Server) launchTask(t *Task, seedText string, seedFirstIntent bool) {
	if !s.engine.beginTaskOperation(t.ID) {
		_ = s.failAdmission(t, errors.New("startup interrupted"))
		return
	}
	s.seed(t, seedText)
	s.fingerprintTaskAsync(t, seedText)
	if seedFirstIntent {
		s.seedFirstIntent(t)
	}
	s.engine.decInflight(t.ID)
	if _, err := s.admitTask(t, "bootstrap"); err != nil {
		_ = s.failAdmission(t, err)
		log.Printf("[concurrency] task %s failed to start: %v", t.ID, err)
	}
}

func (s *Server) startTaskEngine(t *Task) {
	ctx := s.engine.execContextFor(s.ctx, t.ID)
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	id, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil {
		_ = s.failAdmission(t, err)
		return
	}
	attempt, err := s.m.pg.BeginTaskInitialization(id)
	if err != nil {
		if !errors.Is(err, db.ErrTaskInitializationPending) {
			_ = s.failAdmission(t, err)
		}
		return
	}
	s.engine.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
		Summary: "round 0 goal decomposition"})
	goals, err := s.createGoals(ctx, t, func(r db.Activity) {
		s.engine.emitActivity(t, r)
	})
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	if err != nil {
		log.Printf("[goals] task %s goal decomposition failed: %v", t.ID, err)
		s.engine.emitActivity(t, db.Activity{
			Worker:  "planner",
			Kind:    "result",
			IsError: true,
			Summary: "Goal decomposition failed: " + err.Error(),
			Detail:  err.Error(),
		})
		if won, ferr := s.m.setTaskTerminal(t.ID, "failed", "", &attempt); won {
			go s.reconcileConcurrency()
		} else {
			s.blockInitialization(t, attempt, errors.Join(err, ferr))
		}
		return
	}
	if err := s.m.pg.ConfirmTaskInitialization(id, attempt, len(goals)); err != nil {
		s.blockInitialization(t, attempt, err)
		return
	}
	for _, g := range goals {
		summary := g.Text
		if g.VulnClass != "" {
			summary = fmt.Sprintf("[%s] %s", g.VulnClass, g.Text)
		}
		s.engine.emitActivity(t, db.Activity{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	if err := s.engine.Run(s.ctx, t); err != nil {
		s.failAdmission(t, err)
	}
}

// A partial attempt must not enter normal execution, even if one goal exists.
// Compare the attempt in the pause itself to protect a new owner or FIFO hold.
func (s *Server) blockInitialization(t *Task, attempt int64, cause error) {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	s.m.taskStateMu.Lock()
	err := s.m.applyTaskPauseForAttemptLocked(t.ID, false, &attempt, pauseCauseCode(cause))
	s.m.taskStateMu.Unlock()
	if errors.Is(err, db.ErrTaskInitializationPending) {
		return
	}
	s.engine.paused.Store(t.ID, true)
	s.engine.cancelExec(t.ID, cause)
	if err != nil {
		log.Printf("[goals] task %s failed to persist initialization hold: %v", t.ID, err)
	}
	s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "result", IsError: true, Summary: "Task initialization incomplete. Check submitted goals and constraints before retrying.", Detail: cause.Error()})
}

func (s *Server) occupiesConcurrencySlot(t *Task) bool {
	if t == nil {
		return false
	}
	lifecycle := t.lifecycleSnapshot()
	if lifecycle.Queued || lifecycle.Paused || isTerminalStatus(lifecycle.Status) {
		return false
	}
	// Deletion temporarily pauses the Engine but has not committed yet. Preserve
	// the task's slot until PostgreSQL deletion succeeds; otherwise FIFO promotion
	// during the drain window could over-admit if deletion later aborts and the
	// persisted running task is restored.
	if s.engine.IsDeleting(t.ID) {
		return true
	}
	return !s.engine.IsPaused(t.ID) && (s.engine.ReadyFor(t) || s.engine.ActiveLLMCalls(t.ID) > 0)
}

func (s *Server) runningTaskCount(excludeID string) int {
	count := 0
	for _, task := range s.m.List() {
		if task.ID != excludeID && s.occupiesConcurrencySlot(task) {
			count++
		}
	}
	return count
}

// admitTask is the single admission path for new, resumed, rerun and follow-up
// work. It atomically either starts the task or appends it to the persistent FIFO
// queue. mode is bootstrap for a freshly-created task and resume otherwise.
func (s *Server) admitTask(t *Task, mode string) (queued bool, err error) {
	return s.admitTaskWhen(t, mode, false, false)
}

// admitPausedTask is the task-control resume path. The paused precondition is
// checked under the same scheduler lock as admission so a concurrent pause,
// dequeue or FIFO promotion cannot leave database and Engine state divergent.
func (s *Server) admitPausedTask(t *Task) (queued bool, err error) {
	return s.admitTaskWhen(t, "resume", true, false)
}

func (s *Server) admitTaskWhen(t *Task, mode string, requirePaused, blockTimeoutRevive bool) (queued bool, err error) {
	if t == nil {
		return false, fmt.Errorf("task not found")
	}
	if mode != "bootstrap" {
		mode = "resume"
	}
	s.concMu.Lock()
	defer s.concMu.Unlock()
	// Delete installs its barrier under concMu as well. Re-resolve after acquiring
	// the lock so a request that captured a task pointer before successful deletion
	// cannot revive that stale handle after StopTask clears its Engine maps.
	current, exists := s.m.Task(t.ID)
	if !exists || current != t || s.engine.IsDeleting(t.ID) {
		return false, fmt.Errorf("task is being deleted")
	}
	if !s.engine.beginTaskOperation(t.ID) {
		return false, fmt.Errorf("task is being deleted")
	}
	defer s.engine.decInflight(t.ID)
	lifecycle := t.lifecycleSnapshot()
	if mode == "bootstrap" && lifecycle.Paused && !requirePaused {
		return false, errors.New("initial admission was interrupted by a pause")
	}
	if s.engine.StopUnconfirmed(t.ID) {
		return false, errStopUnconfirmed
	}
	if !s.engine.dispatchAllowed() {
		return false, db.ErrDispatchLost
	}
	if err := s.engine.settlementReview(t, lifecycle.Paused); err != nil {
		return false, err
	}
	if s.engine.budgetUnavailable(t.ID) {
		return false, errBudgetUnknown
	}
	if requirePaused {
		if lifecycle.Paused && s.taskStillStopping(t.ID, 1) {
			return false, errors.New("task is still stopping")
		}
		if isTerminalStatus(lifecycle.Status) {
			return false, fmt.Errorf("a terminal task cannot be resumed")
		}
		// Older sandbox failures (or a failed pause write) can leave only the
		// Engine paused. Allow explicit recovery, but never treat the FIFO
		// admission barrier as an operator-resumable pause.
		if !lifecycle.Paused && (!s.engine.IsPaused(t.ID) || lifecycle.Queued) {
			return false, fmt.Errorf("only a paused task can be resumed")
		}
		mode, err = s.resumeAdmissionMode(t)
		if err != nil {
			return false, err
		}
	}
	wasTerminal := isTerminalStatus(lifecycle.Status)
	if !wasTerminal && s.engine.isSettling(t.ID) {
		return false, fmt.Errorf("task %s is settling and cannot be admitted", t.ID)
	}
	if blockTimeoutRevive && lifecycle.Status == "timeout" {
		return false, fmt.Errorf("task %s is timed out and cannot be revived automatically", t.ID)
	}
	if wasTerminal {
		if err := s.engine.budgetReadmissionError(t.ID, lifecycle.Status == "timeout" && !blockTimeoutRevive); err != nil {
			return false, fmt.Errorf("task %s %w", t.ID, err)
		}
	}
	wasPaused := lifecycle.Paused || s.engine.IsPaused(t.ID)
	wasQueued := lifecycle.Queued
	engineWasPaused := s.engine.IsPaused(t.ID)
	dispatch, err := s.m.dispatchSettings(context.Background())
	if err != nil {
		return false, err
	}
	enabled, limit := dispatch.ConcurrencyEnabled, dispatch.ConcurrencyLimit
	ready := s.engine.ReadyFor(t)

	// Work added to a task that is already admitted only needs a wake-up. This
	// matters when the configured limit was lowered below the current running
	// count: an existing task must not suddenly mark itself queued while its
	// planner/workers are still live. Still compare-and-commit the persisted
	// status: a concurrent terminal transition must win instead of being silently
	// reported as a successful follow-up admission.
	if !wasTerminal && !wasPaused && !wasQueued && s.engine.Started(t.ID) && (!enabled || ready) {
		if err := s.m.applyTaskAdmission(t.ID, lifecycle, lifecycle.Status, false, "resume", false, false); err != nil {
			return false, err
		}
		return false, s.startAdmittedTask(t, "resume")
	}

	// Preserve the original first-run mode across repeated admissions. Legacy
	// queued rows have an empty queue_mode, so infer bootstrap from their graph.
	if wasQueued {
		switch lifecycle.QueueMode {
		case "bootstrap":
			mode = "bootstrap"
		case "":
			mode, err = s.resumeAdmissionMode(t)
			if err != nil {
				return false, err
			}
		}
	}

	readyBacklog := enabled && s.hasReadyQueuedTask(t.ID)
	atCapacity := enabled && s.runningTaskCount(t.ID) >= limit
	shouldQueue := enabled && (!ready || readyBacklog || atCapacity)

	// Install the execution barrier before reviving a terminal/paused task. Without
	// this ordering, its already-running worker loops can claim the newly-opened
	// intent in the gap between status=running and queued=true.
	if shouldQueue || wasTerminal || wasPaused || wasQueued {
		if err := s.engine.Pause(t.ID, agent.Causef("queued_for_admission", "task waiting for admission to run",
			"the task is waiting on the concurrency queue or for its admission status to commit; this execution has stopped, and intents are claimed again only once it holds a run slot")); err != nil {
			return false, s.failAdmission(t, errStopUnconfirmed)
		}
	}

	status := lifecycle.Status
	if wasTerminal {
		status = "running"
	}
	if err := s.m.applyTaskAdmission(t.ID, lifecycle, status, shouldQueue, mode, wasQueued, requirePaused); err != nil {
		if !engineWasPaused && !wasPaused && !wasQueued {
			s.engine.Resume(t)
		}
		return false, err
	}
	if wasPaused {
		// Leaving a pause credits the paused interval onto deadline_at; the
		// engine's cached deadline must follow or it still fires at the old one.
		s.engine.refreshTaskDeadline(t)
	}
	if lifecycle.Status == "timeout" && status == "running" {
		// ApplyTaskAdmission reset this timed-out run's persisted clock. Clear the
		// matching Engine gates before either parking it in FIFO or starting work;
		// otherwise the old settling flag would make every worker skip forever.
		s.engine.resetTimeoutRevival(t.ID)
	}
	if wasTerminal && status == "running" {
		// done/failed -> running: the previous run's settle state must not gate the new one.
		s.engine.resetSettledRun(t.ID)
	}
	if shouldQueue {
		if !wasQueued {
			summary := fmt.Sprintf("Queued: concurrency limit %d reached; starts automatically once a slot frees up", limit)
			switch {
			case !ready:
				summary = "Queued: no runnable LLM configuration right now; starts automatically once one is available"
			case readyBacklog:
				summary = "Queued: earlier tasks are already waiting; starts automatically in FIFO order"
			}
			s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "text", Summary: summary})
		}
		return true, nil
	}
	return false, s.startAdmittedTask(t, mode)
}

func (s *Server) hasReadyQueuedTask(excludeID string) bool {
	for _, task := range s.m.List() {
		lifecycle := task.lifecycleSnapshot()
		if task.ID != excludeID && lifecycle.Queued && !lifecycle.Paused && !isTerminalStatus(lifecycle.Status) && s.engine.ReadyFor(task) {
			return true
		}
	}
	return false
}

// Keep the durable task state consistent with an engine that refused to
// start. Never compensate a failed health check by waking the old loops.
func (s *Server) failAdmission(t *Task, cause error) error {
	s.engine.paused.Store(t.ID, true)
	s.engine.cancelExec(t.ID, cause)
	if !t.lifecycleSnapshot().Paused && !s.engine.IsDeleting(t.ID) {
		if err := s.m.ApplyTaskPauseWithCause(t.ID, pauseCauseCode(cause)); err != nil {
			log.Printf("[concurrency] task %s could not persist blocked startup: %v", t.ID, err)
			return errors.Join(cause, err)
		}
	}
	return cause
}

func (s *Server) startAdmittedTask(t *Task, mode string) error {
	if s.engine.StopUnconfirmed(t.ID) {
		return s.failAdmission(t, errStopUnconfirmed)
	}
	if mode == "bootstrap" {
		if err := s.checkSandboxReady(s.ctx); err != nil {
			return s.failAdmission(t, err)
		}
		if !s.engine.beginTaskOperation(t.ID) {
			return errors.New("task cannot start during shutdown or deletion")
		}
		// A first-run task may have kept the Engine pause barrier while waiting
		// in the concurrency queue. Clear it only after operation admission, or
		// startTaskEngine's first execContextFor call would return a cancelled
		// context and silently strand the dequeued task.
		if s.engine.IsPaused(t.ID) {
			s.engine.Resume(t)
		}
		go func() {
			defer s.engine.decInflight(t.ID)
			s.startTaskEngine(t)
		}()
		return nil
	}
	if err := s.engine.Run(s.ctx, t); err != nil {
		return s.failAdmission(t, err)
	}
	s.engine.Resume(t)
	// Run returns early for an already-started task. Explicitly ensure a timeout
	// coordinator exists after resume; resetTimeoutRevival cleared the completed
	// coordinator's marker and the next real call will stamp a fresh deadline.
	s.engine.startDeadlineCoordinator(s.ctx, t)
	return nil
}

func (s *Server) reconcileConcurrency() {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	dispatch, err := s.m.dispatchSettings(context.Background())
	if err != nil {
		return // Preserve the queue and existing tasks until the policy is known.
	}
	enabled, limit := dispatch.ConcurrencyEnabled, dispatch.ConcurrencyLimit

	// A task whose provider chain becomes unavailable cannot do useful work and
	// must not reserve a limited running slot forever. Park it persistently so a
	// later profile edit/recovery can re-enter through the same FIFO path.
	if enabled {
		for _, task := range s.m.List() {
			lifecycle := task.lifecycleSnapshot()
			if lifecycle.Queued || lifecycle.Paused || s.engine.IsPaused(task.ID) || s.engine.IsDeleting(task.ID) ||
				isTerminalStatus(lifecycle.Status) || s.engine.ReadyFor(task) || s.engine.ActiveLLMCalls(task.ID) > 0 {
				continue
			}
			mode, modeErr := s.resumeAdmissionMode(task)
			if modeErr != nil {
				_ = s.failAdmission(task, modeErr)
				continue
			}
			if stopErr := s.engine.Pause(task.ID, agent.Causef("llm_unavailable_queued", "LLM unavailable, task moved to the wait queue",
				"the task currently cannot resolve a runnable Planner/Worker LLM and has released its concurrency slot; it continues in queue order once the configuration recovers")); stopErr != nil {
				_ = s.failAdmission(task, stopErr)
				continue
			}
			if err := s.m.EnqueueTask(task.ID, mode); err != nil {
				s.engine.Resume(task)
				log.Printf("[concurrency] task %s failed to enqueue due to LLM unavailability: %v", task.ID, err)
				continue
			}
			s.engine.emitActivity(task, db.Activity{Worker: "system", Kind: "text",
				Summary: "Queued: no runnable LLM configuration right now; starts automatically once one is available"})
		}
	}

	type queuedTask struct {
		task      *Task
		lifecycle taskLifecycleState
	}
	queued := []queuedTask{}
	for _, task := range s.m.List() {
		lifecycle := task.lifecycleSnapshot()
		if lifecycle.Queued && !isTerminalStatus(lifecycle.Status) {
			queued = append(queued, queuedTask{task: task, lifecycle: lifecycle})
		}
	}
	sort.SliceStable(queued, func(i, j int) bool {
		left, right := queued[i].lifecycle.QueuedAt, queued[j].lifecycle.QueuedAt
		if left == 0 {
			left = queued[i].task.CreatedAt * int64(1e9)
		}
		if right == 0 {
			right = queued[j].task.CreatedAt * int64(1e9)
		}
		if left != right {
			return left < right
		}
		// Old rows may not have queued_at and task creation timestamps are only
		// kept to second precision in memory. Task ids are monotonic, providing a
		// deterministic oldest-first fallback for those ties.
		leftID, leftErr := strconv.ParseInt(queued[i].task.ID, 10, 64)
		rightID, rightErr := strconv.ParseInt(queued[j].task.ID, 10, 64)
		if leftErr == nil && rightErr == nil {
			return leftID < rightID
		}
		return queued[i].task.ID < queued[j].task.ID
	})
	slots := len(queued)
	if enabled {
		slots = limit - s.runningTaskCount("")
	}
	for _, entry := range queued {
		if slots <= 0 {
			break
		}
		task := entry.task
		lifecycle := task.lifecycleSnapshot()
		// Keep FIFO order, but do not consume a concurrency slot for a task
		// whose explicit chain/global provider is unavailable. It will be retried
		// after the user configures or resets its LLM chain.
		if lifecycle.Paused || s.engine.StopUnconfirmed(task.ID) || (enabled && !s.engine.ReadyFor(task)) {
			continue
		}
		mode := lifecycle.QueueMode
		if mode != "resume" {
			var modeErr error
			mode, modeErr = s.resumeAdmissionMode(task)
			if modeErr != nil {
				_ = s.failAdmission(task, modeErr)
				continue
			}
		}
		if mode != "bootstrap" {
			mode = "resume"
		}
		if !s.engine.beginTaskOperation(task.ID) {
			continue
		}
		if err := s.m.applyTaskAdmission(task.ID, lifecycle, lifecycle.Status, false, mode, false, false); err != nil {
			s.engine.decInflight(task.ID)
			continue
		}
		err := s.startAdmittedTask(task, mode)
		s.engine.decInflight(task.ID)
		if err != nil {
			log.Printf("[concurrency] task %s failed to start: %v", task.ID, err)
			continue
		}
		slots--
	}
}

// reviveTask brings a stopped task back to running: pull a terminal state (done/failed/timeout) back to running,
// lift the pause, and (re)start the engine loop + wake it. A task already running and not paused: only one Notify
// inside Run, nearly side-effect free. Used by "main agent set_goals adds a goal" and "rerun a blocked intent".
//
// Why revival must be explicit: the terminal-state gate of the planner/worker loops (engine.go)
// swallows ordinary notifies — graph edits + Notify cannot wake a task judged complete; after a restart its goroutine may be gone, hence Run.
func (s *Server) reviveTask(t *Task) {
	if t == nil {
		return
	}
	if _, err := s.admitTask(t, "resume"); err != nil {
		log.Printf("[revive] task %s failed to revive: %v", t.ID, err)
	}
}

// reviveTaskFromAgent is the automatic revival callback for agent tools
// (set_goals / add_intent via orchestration or mainagent). Unlike explicit UI
// actions, it refuses to pull a timed-out task back to running, and shares the
// in-flight settlement and run-budget exhaustion guards inside admitTaskWhen.
func (s *Server) reviveTaskFromAgent(t *Task) {
	if t == nil {
		return
	}
	if _, err := s.admitTaskWhen(t, "resume", false, true); err != nil {
		log.Printf("[revive] task %s skipped automatic agent revival: %v", t.ID, err)
	}
}

// createGoals materializes the goal node(s) under the task root (rel objective)
// through the LLM Goal Decomposer's structured set_goals tool call. It returns an
// explicit error if the task has no goal or if the decomposer fails to submit at
// least one non-empty goal via a structured tool call (including after its single
// strict retry) — empty goals or raw fallbacks are never materialized.
// emit, when non-nil, is forwarded to DecomposeGoals so LLM steps are visible in the UI.
func (s *Server) createGoals(ctx context.Context, t *Task, emit func(db.Activity)) ([]goalSpec, error) {
	if t == nil {
		return nil, fmt.Errorf("task is nil")
	}
	if strings.TrimSpace(t.Goal) == "" {
		return nil, fmt.Errorf("task %s has empty goal", t.ID)
	}
	// Use the SAME LLM the task runs on (its pinned profile, else the active profile),
	// NOT agent.FromEnv() — the LLM is configured via the UI (DB profile), not env vars.
	var as *db.AssetStore
	if s.m != nil {
		as = s.m.Assets()
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	s.engine.BeginLLMCall(t.ID)
	goalRuntime := s.agentsForTask(t).runtime
	decomposed, err := agent.DecomposeGoalsWithProvider(ctx, goalRuntime, s.m.dir, t.Goal, t.Description, as, t.Store, taskID, goalRuntime.nonStreaming(), goalRuntime.maxTokens(), emit)
	s.engine.EndLLMCall(t.ID)
	if err != nil {
		if errors.Is(err, agent.ErrGoalDecompositionNoProvider) {
			// No LLM provider is configured yet: preserve the pre-existing fallback
			// so the task gets a single raw goal node linked to its origin fact and
			// stays alive until an LLM is configured. Structured contract failures
			// from an actual model remain strict and fail the task.
			g := strings.TrimSpace(t.Goal)
			log.Printf("[goals] task %s: no LLM provider configured, seeding raw goal as a single goal", t.ID)
			origin, originErr := t.Store.OriginFactID()
			if originErr != nil {
				return nil, fmt.Errorf("read task root: %w", originErr)
			}
			id, addErr := t.Store.AddNode(db.KindGoal, map[string]any{"text": g}, 0, "open", "system", nil)
			if addErr != nil {
				return nil, fmt.Errorf("seed raw goal: %w", addErr)
			}
			if origin > 0 && id > 0 {
				if linkErr := t.Store.Link(origin, db.RelSpawns, id); linkErr != nil {
					return nil, fmt.Errorf("link initial goal: %w", linkErr)
				}
			}
			return []goalSpec{{Text: g}}, nil
		}
		return nil, err
	}
	var specs []goalSpec
	for _, g := range decomposed {
		if text := strings.TrimSpace(g.Text); text != "" {
			specs = append(specs, goalSpec{Text: text, VulnClass: strings.TrimSpace(g.VulnClass)})
		}
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("goal decomposition produced no valid goals")
	}
	return specs, nil
}
