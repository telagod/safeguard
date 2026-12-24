package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

const maxBatchControlIDs = 100

type taskControlResult struct {
	ID     string `json:"id"`
	Paused bool   `json:"paused"`
	Queued bool   `json:"queued"`
	Status string `json:"status"`
}

type intentControlResult struct {
	ID      int64             `json:"id"`
	State   string            `json:"state"`
	Deleted *db.IntentCleanup `json:"deleted,omitempty"`
}

// parsedTaskID carries one requested batch id together with whether it parsed.
// Invalid ids are kept rather than dropped so the response can name them.
type parsedTaskID struct {
	id    string
	valid bool
}

// normalizeBatchTaskIDs trims, canonicalizes and de-duplicates the ids of one
// batch request while preserving the caller's order. Shared by every batch
// endpoint so they agree on what counts as a duplicate.
func normalizeBatchTaskIDs(raw []string) []parsedTaskID {
	seen := map[string]bool{}
	seenInvalid := map[string]bool{}
	taskIDs := make([]parsedTaskID, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		id, valid := canonicalTaskID(trimmed)
		if !valid {
			if seenInvalid[trimmed] {
				continue
			}
			seenInvalid[trimmed] = true
			taskIDs = append(taskIDs, parsedTaskID{id: trimmed})
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		taskIDs = append(taskIDs, parsedTaskID{id: id, valid: true})
	}
	return taskIDs
}

type batchControlItem struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Status string `json:"status,omitempty"`
	Queued bool   `json:"queued,omitempty"`
	Error  string `json:"error,omitempty"`
}

func (s *Server) resumeAdmissionMode(t *Task) (string, error) {
	if t == nil || t.Store == nil {
		return "", errors.New("task store unavailable")
	}
	lifecycle := t.lifecycleSnapshot()
	id, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil {
		return "", err
	}
	pending, hasGoals, err := s.m.pg.InitializationState(id)
	if err != nil {
		return "", fmt.Errorf("cannot verify task initialization: %w", err)
	}
	if (pending || lifecycle.QueueMode == "bootstrap") && hasGoals {
		return "", db.ErrTaskInitializationPending
	}
	if pending || lifecycle.QueueMode == "bootstrap" || (lifecycle.FirstRunAt == 0 && !hasGoals) {
		return "bootstrap", nil
	}
	return "resume", nil
}

// applyTaskControl is shared by the single and batch endpoints. Task resume is
// deliberately limited to paused tasks; reruns and finding follow-ups use
// admitTask directly when they need to revive a terminal task.
func (s *Server) applyTaskControl(t *Task, action string) (taskControlResult, error) {
	return s.applyTaskControlWithCause(t, action, agent.AbortPausedByUser)
}

var errStopUnconfirmed = errors.New("task paused, but execution stop is unconfirmed. Retry pause before resuming")

// Exclude the caller's own operation while it still holds the control lock.
func (s *Server) taskStillStopping(id string, self int64) bool {
	if s.engine.inflightCount(id) > self || s.engine.ActiveLLMCalls(id) > 0 {
		return true
	}
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	return s.chatBusy[id]
}

func (s *Server) applyTaskControlWithCause(t *Task, action string, pauseCause error) (taskControlResult, error) {
	if t == nil {
		return taskControlResult{}, fmt.Errorf("task not found")
	}
	out := taskControlResult{ID: t.ID}
	switch action {
	case "pause":
		s.concMu.Lock()
		defer s.concMu.Unlock()
		current, exists := s.m.Task(t.ID)
		if !exists || current != t || s.engine.IsDeleting(t.ID) {
			return out, fmt.Errorf("task is being deleted, control unavailable")
		}
		if !s.engine.beginTaskOperation(t.ID) {
			return out, fmt.Errorf("task is being deleted, control unavailable")
		}
		defer s.engine.decInflight(t.ID)
		lifecycle := t.lifecycleSnapshot()
		if isTerminalStatus(lifecycle.Status) {
			return out, fmt.Errorf("cannot pause a task in a terminal state")
		}
		if lifecycle.Paused && !s.engine.StopUnconfirmed(t.ID) {
			return out, fmt.Errorf("task is already paused")
		}
		wasQueued := lifecycle.Queued
		wasEnginePaused := s.engine.IsPaused(t.ID)
		if pauseCause == nil {
			pauseCause = agent.AbortPausedByUser
		}
		// Persist the barrier before waiting for the runner. A crash during
		// cleanup will then re-check the stop on reload instead of resuming.
		s.engine.paused.Store(t.ID, true)
		s.engine.cancelExec(t.ID, pauseCause)
		var persistErr error
		if !lifecycle.Paused {
			persistErr = s.m.ApplyTaskPauseWithCause(t.ID, pauseCauseCode(pauseCause))
		}
		if err := persistErr; err != nil {
			// A safety pause must remain fail-closed if persistence fails. The
			// operator can retry pause or explicitly resume after recovery.
			isFailClosed := errors.Is(pauseCause, agent.AbortSandboxUnavailable) || errors.Is(pauseCause, agent.AbortProxyUnavailable)
			if !wasEnginePaused && !wasQueued && !isFailClosed {
				s.engine.Resume(t)
			}
			if isFailClosed {
				s.cancelTaskChat(t.ID, pauseCause)
				_ = s.engine.confirmTaskStop(t.ID)
			}
			return out, err
		}
		// Main Agent is independently cancellable. Only cancel its current turn
		// after the persistent pause commits, so a failed control request is fully
		// compensated and does not lose an otherwise valid conversation turn.
		s.cancelTaskChat(t.ID, agent.AbortChatPausedWithTask)
		out.Paused, out.Status = true, "paused"
		go s.reconcileConcurrency()
		if err := s.engine.confirmTaskStop(t.ID); err != nil {
			out.Status = "stop_unconfirmed"
			return out, errStopUnconfirmed
		}
		if s.taskStillStopping(t.ID, 1) {
			out.Status = "stopping"
		}
	case "resume":
		if s.engine.StopUnconfirmed(t.ID) {
			out.Status, out.Paused = "stop_unconfirmed", true
			return out, errStopUnconfirmed
		}
		// Verify proxy isolation readiness BEFORE admitting/resuming the task (and
		// before taking concMu) so all-failed proxies refuse resume immediately.
		if err := s.checkProxyIsolationReady(s.ctx); err != nil {
			return out, err
		}
		// User-initiated recovery must pass the same health check as startup.
		if err := s.checkSandboxReady(s.ctx); err != nil {
			return out, err
		}
		queued, err := s.admitPausedTask(t)
		if err != nil {
			return out, err
		}
		out.Queued = queued
		out.Status = map[bool]string{true: "queued", false: "running"}[queued]
	case "resume_planning":
		if s.engine.StopUnconfirmed(t.ID) {
			out.Status, out.Paused = "stop_unconfirmed", true
			return out, errStopUnconfirmed
		}
		// A paused task takes the full resume, which clears the planner
		// recovery state as well. Otherwise only planning is resumed.
		if state := t.lifecycleSnapshot(); state.Paused || (!state.Queued && s.engine.IsPaused(t.ID)) {
			return s.applyTaskControlWithCause(t, "resume", pauseCause)
		}
		s.concMu.Lock()
		defer s.concMu.Unlock()
		current, exists := s.m.Task(t.ID)
		if !exists || current != t || s.engine.IsDeleting(t.ID) {
			return out, fmt.Errorf("task is being deleted, control unavailable")
		}
		if !s.engine.beginTaskOperation(t.ID) {
			return out, fmt.Errorf("task is being deleted, control unavailable")
		}
		defer s.engine.decInflight(t.ID)
		lifecycle := t.lifecycleSnapshot()
		if isTerminalStatus(lifecycle.Status) {
			return out, fmt.Errorf("a terminal task cannot resume planning")
		}
		if lifecycle.Paused {
			return out, fmt.Errorf("task was paused meanwhile, resume it instead")
		}
		// A queued task keeps its Engine pause: it is the admission barrier,
		// lifted when the task is dequeued.
		if err := s.engine.ResumePlanning(t); err != nil {
			return out, err
		}
		out.Queued = lifecycle.Queued
		out.Status = map[bool]string{true: "queued", false: "running"}[lifecycle.Queued]
	case "confirm_initialization":
		// An interrupted startup left goals written but unconfirmed, which blocks
		// resume until a human reviews them. Release the hold, then resume (which
		// takes concMu itself — do not hold it across the recursive call).
		id, err := strconv.ParseInt(t.ID, 10, 64)
		if err != nil {
			return out, err
		}
		if err := s.m.pg.ConfirmReviewedInitialization(id); err != nil {
			return out, fmt.Errorf("task initialization cannot be confirmed yet: %w", err)
		}
		return s.applyTaskControlWithCause(t, "resume", pauseCause)
	default:
		return out, fmt.Errorf("action must be pause|resume|resume_planning|confirm_initialization")
	}
	slog.Info("[task] task state changed", "task_id", t.ID, "action", map[string]string{"pause": "paused", "resume": "resumed", "resume_planning": "planning resumed"}[action])
	return out, nil
}

// intentSummaryOf extracts the summary from the intent payload so the deletion notification has a record before the intent node disappears (hard delete).
func intentSummaryOf(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok {
			return s
		}
	}
	return ""
}

func (s *Server) applyIntentControl(ctx context.Context, t *Task, iid int64, action, reason, mode string) (intentControlResult, error) {
	out := intentControlResult{ID: iid}
	node, err := t.Store.IntentForControl(ctx, iid)
	if err != nil {
		return out, err
	}
	if node == nil {
		if inherited, sourceErr := t.Store.GetNodeWithSources(iid); sourceErr == nil && inherited != nil && inherited.Inherited {
			return out, fmt.Errorf("inherited intents are read-only and cannot be controlled")
		}
		return out, fmt.Errorf("intent not found")
	}
	if node.Kind != db.KindIntent {
		return out, fmt.Errorf("node is not an intent")
	}
	switch action {
	case "pause", "pause_handoff":
		if node.State != "running" {
			return out, fmt.Errorf("only running intents can be paused")
		}
		var ctrlErr error
		if action == "pause_handoff" {
			ctrlErr = s.engine.ControlWorkWithCause(ctx, iid, "pause", agent.AbortOperatorHandoff)
		} else {
			ctrlErr = s.engine.ControlWork(ctx, iid, "pause")
		}
		if ctrlErr != nil {
			return out, ctrlErr
		}
		out.State = "paused"
	case "resume":
		if node.State != "paused" {
			return out, fmt.Errorf("only paused intents can be resumed")
		}
		if err := t.Store.ResumeIntent(ctx, node); err != nil {
			return out, err
		}
		t.Notify()
		out.State = "open"
	case "cancel":
		// Deletion supports two modes:
		//   soft (default, soft delete): the intent moves to state='deleted', the deletion
		//     reason goes into the delete_reason field; the intent node and all outputs/lineage are kept, and no extra fact is hung on the graph.
		//   hard (hard delete): physically deletes the intent and the exclusive descendants "supported only by it" (cascading to leaves),
		//     avoiding orphaned data; shared nodes, goals, and the task root fact are kept.
		// Both modes use the cancelled trigger to inform the planner (intent content + deletion reason) so it can replan accordingly.
		if node.State != "running" && node.State != "paused" && node.State != "open" {
			return out, fmt.Errorf("only open/running/paused intents can be deleted")
		}
		reason = strings.TrimSpace(reason)
		if reason == "" {
			return out, fmt.Errorf("a deletion reason is required")
		}
		cleanup, err := t.Store.CancelIntentControlled(ctx, node, reason, mode == "hard", func() error {
			return s.engine.ControlWork(ctx, iid, "cancel")
		})
		if err != nil {
			return out, err
		}
		s.cancelWorkerSide(t.ID, t.ExpID, iid)
		t.NotifyCancelled(iid, intentSummaryOf(&node.Node), reason)
		if mode == "hard" {
			out.Deleted = &cleanup
		} else {
			out.State = db.StateIntentDeleted
		}
	default:
		return out, fmt.Errorf("action must be pause|resume|cancel")
	}
	return out, nil
}

// forceRecoverTask clears an unconfirmed stop barrier after an explicit
// operator request. It first retries normal confirmation; only when no policy
// revocation is pending and no delete/archive is active does it clear stale
// teardown holds and the in-memory barrier. It never resumes unless resume is
// true, and it logs the override for audit.
func (s *Server) forceRecoverTask(t *Task, resume bool) (taskControlResult, error) {
	var out taskControlResult
	if t == nil {
		return out, fmt.Errorf("task not found")
	}
	out.ID = t.ID
	if s.engine.IsDeleting(t.ID) {
		return out, fmt.Errorf("task is being deleted; recovery unavailable")
	}
	if !s.engine.StopUnconfirmed(t.ID) {
		if resume {
			return s.applyTaskControl(t, "resume")
		}
		state := t.lifecycleSnapshot()
		out.Paused, out.Status = state.Paused, "paused"
		return out, nil
	}
	if _, err := s.applyTaskControl(t, "pause"); err == nil {
		if resume {
			return s.applyTaskControl(t, "resume")
		}
		out.Paused, out.Status = true, "paused"
		return out, nil
	} else if !errors.Is(err, errStopUnconfirmed) {
		return out, err
	}
	if tid, err := strconv.ParseUint(t.ID, 10, 64); err == nil {
		defer s.engine.lockTaskStop(tid)()
	}
	if s.m.pg != nil {
		tid, _ := strconv.ParseInt(t.ID, 10, 64)
		if s.engine.sandboxMode == sandbox.ModeRequired {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			pending, err := s.m.pg.PendingSandboxRevocations(ctx, tid)
			cancel()
			if err != nil {
				return out, err
			}
			if len(pending) > 0 {
				return out, fmt.Errorf("pending sandbox revocations must be confirmed before force recovery")
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		clearErr := s.m.pg.ClearSandboxTeardowns(ctx, tid)
		cancel()
		if clearErr != nil {
			return out, clearErr
		}
	}
	// Best-effort final kill. The operator explicitly chose recovery, so a
	// runner that is still unavailable must not leave the task wedged forever.
	_ = s.engine.killSandboxTask(t.ID)
	s.engine.stopUnconfirmed.Delete(t.ID)
	s.engine.paused.Store(t.ID, true)
	log.Printf("[task] %s stop barrier force-cleared by operator", t.ID)
	out.Paused, out.Status = true, "paused"
	if resume {
		return s.applyTaskControl(t, "resume")
	}
	return out, nil
}

func (s *Server) controlTasksBatch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var req struct {
		TaskIDs []string `json:"task_ids"`
		Action  string   `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if req.Action != "pause" && req.Action != "resume" {
		writeErr(w, 400, "action must be pause|resume")
		return
	}
	taskIDs := normalizeBatchTaskIDs(req.TaskIDs)
	if len(taskIDs) == 0 || len(taskIDs) > maxBatchControlIDs {
		writeErr(w, 400, fmt.Sprintf("task_ids count must be 1-%d", maxBatchControlIDs))
		return
	}
	items := make([]batchControlItem, 0, len(taskIDs))
	for _, parsed := range taskIDs {
		item := batchControlItem{ID: parsed.id}
		if !parsed.valid {
			item.Error = "bad task id"
			items = append(items, item)
			continue
		}
		t, ok := s.m.Task(parsed.id)
		if !ok {
			item.Error = "task not found"
			items = append(items, item)
			continue
		}
		result, err := s.applyTaskControl(t, req.Action)
		if err != nil {
			item.Status = result.Status
			item.Error = err.Error()
		} else {
			item.OK, item.Status, item.Queued = true, result.Status, result.Queued
		}
		items = append(items, item)
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
