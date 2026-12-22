package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

type policyRevoker interface {
	Revoke(context.Context, string, int64) (sandbox.RevocationReceipt, error)
}

// Install a durable admission hold before waiting on agents or the runner.
// Success consumes the hold in the database commit. An aborted operation
// releases just its own hold, leaving unconfirmed consumer revisions intact.
// A nil release and nil error means the source task no longer exists.
func (s *Server) fenceTaskTeardown(parent context.Context, taskID string) (func(), error) {
	tid, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	hold, err := s.m.pg.BeginSandboxStop(ctx, tid, true)
	if err != nil || hold == 0 {
		return nil, err
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.m.pg.AbortSandboxTeardown(ctx, tid, hold); err != nil {
			log.Printf("[sandbox] task %s still fenced, retry delete or archive: %v", taskID, err)
		}
	}, nil
}

// A panel may have exited after the last receipt but before committing task
// storage. Recreate the stop barrier even when no revocations remain to drain,
// including local-mode tasks. Only retrying the delete/archive consumes a hold.
func (s *Server) restoreSandboxTeardowns() map[string]bool {
	held := make(map[string]bool)
	if s == nil || s.m == nil || s.m.pg == nil || s.engine == nil {
		return held
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ids, err := s.m.pg.PendingSandboxTeardowns(ctx)
	if err != nil {
		// An unreadable list cannot justify starting work. Avoid committing a
		// blanket pause to storage when the affected IDs are unknown.
		log.Printf("[sandbox] cannot verify interrupted task cleanup: %v", err)
		for _, task := range s.m.List() {
			held[task.ID] = true
		}
	} else {
		for _, id := range ids {
			held[strconv.FormatInt(id, 10)] = true
		}
	}
	for id := range held {
		task, ok := s.m.Task(id)
		if !ok {
			continue
		}
		s.engine.stopUnconfirmed.Store(id, true)
		s.engine.paused.Store(id, true)
		state := task.lifecycleSnapshot()
		if err == nil && !state.Paused && !db.IsTerminal(state.Status) {
			if pauseErr := s.m.ApplyTaskPause(id); pauseErr != nil {
				log.Printf("[sandbox] task %s interrupted cleanup, persist pause: %v", id, pauseErr)
			}
		}
		log.Printf("[sandbox] task %s cleanup unconfirmed, retry deletion or archive", id)
	}
	return held
}

// restorePausedStop runs only when reloading an already paused task. Hold the
// same admission and stop locks as an explicit pause. A concurrent resume
// must not leave a late reload free to stop the replacement worker.
func (s *Server) restorePausedStop(task *Task) error {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	e := s.engine
	current, exists := s.m.Task(task.ID)
	if !exists || current != task || !task.lifecycleSnapshot().Paused || e.IsDeleting(task.ID) {
		return nil
	}
	if e.sandboxMode != sandbox.ModeRequired {
		return e.Pause(task.ID, agent.AbortPausedOnReload)
	}
	tid, err := strconv.ParseInt(task.ID, 10, 64)
	if err != nil || tid <= 0 {
		return db.ErrSandboxRevocationPending
	}
	defer e.lockTaskStop(uint64(tid))()
	e.paused.Store(task.ID, true)
	e.stopUnconfirmed.Store(task.ID, true)
	e.cancelExec(task.ID, agent.AbortPausedOnReload)
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	confirmed, err := s.m.pg.PausedSandboxReceipt(ctx, tid)
	if err != nil {
		return err
	}
	if confirmed {
		e.stopUnconfirmed.Delete(task.ID)
		return nil
	}
	// A missing lease is possible for an older task. It still requires a
	// successful, verified stop. Never issue one on behalf of a stale panel.
	if ctx.Err() != nil || !s.ownsDispatch() {
		return db.ErrSandboxRevocationPending
	}
	return e.confirmStopLocked(task.ID, uint64(tid), false)
}

// watchUnconfirmedStops retries stop confirmation for paused tasks whose
// previous stop was not acknowledged (runner outage, restart, stale teardown).
// It only clears the stop barrier; it never resumes a task on its own.
func (s *Server) watchUnconfirmedStops() {
	if s == nil || s.m == nil || s.engine == nil || s.ctx == nil {
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	lastLog := map[string]time.Time{}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if s.ctx.Err() != nil || !s.ownsDispatch() {
				continue
			}
			for _, t := range s.m.List() {
				if !s.engine.StopUnconfirmed(t.ID) || s.engine.IsDeleting(t.ID) {
					continue
				}
				if !t.lifecycleSnapshot().Paused {
					continue
				}
				if err := s.restorePausedStop(t); err != nil {
					if time.Since(lastLog[t.ID]) > time.Minute {
						log.Printf("[sandbox] task %s stop still unconfirmed: %v", t.ID, err)
						lastLog[t.ID] = time.Now()
					}
					continue
				}
				delete(lastLog, t.ID)
			}
		}
	}
}

// Revoke the source sandbox and any conversation sandbox using that grant.
// A plain DELETE, a route 404 or an older revision is not an acknowledgement.
func (e *Engine) confirmPolicyRevocations(ctx context.Context, taskID string) (bool, error) {
	if e.m == nil || e.m.pg == nil {
		return false, nil
	}
	tid, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || tid <= 0 {
		return false, nil
	}
	entries, err := e.m.pg.PendingSandboxRevocations(ctx, tid)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 {
		return false, nil
	}
	client, ok := e.sandboxClient.(policyRevoker)
	if !ok || e.sandboxMode != sandbox.ModeRequired {
		return false, db.ErrSandboxRevocationPending
	}
	var errs []error
	var sourceHandled bool
	for _, entry := range entries {
		// Never follow a failed versioned request with an unversioned stop
		// that could hit a replacement started by a different panel.
		if taskID == entry.SandboxID {
			sourceHandled = true
		}
		receipt, err := client.Revoke(ctx, entry.SandboxID, entry.Revision)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !receipt.Deleted || receipt.Revision != entry.Revision || receipt.Consumer != entry.SandboxID {
			errs = append(errs, db.ErrSandboxRevocationPending)
			continue
		}
		if err := e.m.pg.ConfirmSandboxRevocation(ctx, entry); err != nil {
			errs = append(errs, err)
			continue
		}
	}
	return sourceHandled, errors.Join(errs...)
}

func (s *Server) drainPolicyRevocations(taskID int64) error {
	if s == nil || s.m == nil || s.m.pg == nil || s.engine == nil {
		return nil
	}
	s.revocationMu.Lock()
	defer s.revocationMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	entries, err := s.m.pg.PendingSandboxRevocations(ctx, taskID)
	cancel()
	if err != nil || len(entries) == 0 {
		return err
	}
	// Freeze all affected dispatchers before waiting on any individual
	// runner. Keep capacity/admission locks out of slow network calls.
	ids := map[string]bool{}
	var errs []error
	s.concMu.Lock()
	// A pause may have drained the first snapshot while we waited for
	// concMu. Refresh in one bounded query before touching any task state.
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	entries, err = s.m.pg.PendingSandboxRevocations(ctx, taskID)
	cancel()
	if err != nil {
		s.concMu.Unlock()
		return err
	}
	for _, entry := range entries {
		id := strconv.FormatInt(entry.TaskID, 10)
		if _, seen := ids[id]; seen {
			continue
		}
		// The teardown owns these receipts. Do not race its drain or apply a
		// stale watcher snapshot after another stop has already completed.
		if s.engine.IsDeleting(id) {
			errs = append(errs, db.ErrSandboxRevocationPending)
			continue
		}
		ids[id] = false
		s.engine.stopUnconfirmed.Store(id, true)
		s.engine.paused.Store(id, true)
		s.engine.cancelExec(id, agent.AbortPausedByUser)
		s.cancelTaskChat(id, agent.AbortChatPausedWithTask)
		if task, ok := s.m.Task(id); ok {
			state := task.lifecycleSnapshot()
			if !state.Paused && !state.Queued && !db.IsTerminal(state.Status) {
				if err := s.m.ApplyTaskPause(id); err != nil {
					errs = append(errs, err)
					ids[id] = true
				}
			}
		}
	}
	s.concMu.Unlock()
	var mu sync.Mutex
	var wg sync.WaitGroup
	limit := make(chan struct{}, 4)
	for id, failedPersist := range ids {
		limit <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-limit }()
			if failedPersist {
				// Keep the durable revocation unacknowledged for a later retry.
				_ = s.engine.killSandboxTask(id)
				return
			}
			if err := s.engine.confirmStop(id, true); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("task %s: %w", id, err))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// The scope was already saved. Failure to drain requires an explicit
// pending result, never a UI indication that enforcement succeeded.
func (s *Server) confirmScopeEdit(w http.ResponseWriter, id int64) bool {
	if err := s.drainPolicyRevocations(id); err != nil {
		log.Printf("[sandbox] revocation pending for source %d: %v", id, err)
		writeJSON(w, http.StatusConflict, map[string]any{"saved": true, "revocation_pending": true, "status": "stop_unconfirmed", "error": "Scope saved. Previous sandbox policy removal is unconfirmed. Retry pause before resuming."})
		return false
	}
	return true
}

// Also cover indirect scope changes (such as removing a company), failed
// receipts and changes made by a second panel instance. This loop can only
// revoke access; it never starts tasks or restores previous grants.
func (s *Server) watchPolicyRevocations() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.drainPolicyRevocations(0); err != nil {
				log.Printf("[sandbox] revocation pending: %v", err)
			}
		}
	}
}
