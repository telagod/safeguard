package server

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

// rsiLessonsMode reads the shadow-mode switch:
//
//	off (default)  no new selection or logging. Prior blocks are still removed.
//	shadow         select lessons and log what would have been shown
//	inject         select, log, and append the block to planner/worker prompts
//
// The flag is read per attempt, including retries on a cached task bundle.
func rsiLessonsMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SAFEGUARD_RSI_LESSONS"))) {
	case "shadow":
		return "shadow"
	case "inject":
		return "inject"
	default:
		return "off"
	}
}

// taskLessonReader retains only the task ID. Recheck on every attempt,
// including retries after an operator withdrawal. Failed reads omit the block.
func (s *Server) taskLessonReader(id string) func(context.Context) string {
	taskID, err := strconv.ParseInt(id, 10, 64)
	if err != nil || taskID <= 0 {
		return nil
	}
	return func(ctx context.Context) string {
		if s == nil || s.m == nil || s.m.PG() == nil {
			return ""
		}
		return prepareLessonBlock(ctx, s.m.PG(), taskID)
	}
}

type lessonDispatchStore interface {
	TaskLessonBlock(context.Context, int64, []int64) (string, []int64, error)
	LogLessonUsage(context.Context, int64, []int64, string) error
}

func prepareLessonBlock(ctx context.Context, store lessonDispatchStore, taskID int64) string {
	mode := rsiLessonsMode()
	if mode == "off" || ctx.Err() != nil {
		return ""
	}
	block, ids, err := store.TaskLessonBlock(ctx, taskID, nil)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[rsi] lesson selection unavailable for task %d", taskID)
		}
		return ""
	}
	if block == "" || ctx.Err() != nil {
		return ""
	}
	// Usage records identify prepared candidates. They cannot establish
	// transmission, receipt or influence on a result.
	if err := store.LogLessonUsage(ctx, taskID, ids, mode); err != nil {
		if ctx.Err() == nil {
			log.Printf("[rsi] lesson usage unavailable for task %d", taskID)
		}
		return ""
	}
	if mode != "inject" || ctx.Err() != nil {
		return ""
	}
	// The usage write may have waited on another transaction. A later
	// revocation or changed selection must win before this physical attempt.
	current, currentIDs, err := store.TaskLessonBlock(ctx, taskID, ids)
	if err != nil || ctx.Err() != nil || rsiLessonsMode() != "inject" || current != block || !slices.Equal(currentIDs, ids) {
		return ""
	}
	return agent.FrameTaskLessons(current)
}

// taskLessons returns the lessons visible to one task plus the rendered block.
// Read-only: it never extracts.
func (s *Server) taskLessons(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	lessons, err := s.m.PG().TaskLessons(r.Context(), id, 50)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "task not found")
		return
	}
	if err != nil {
		log.Printf("[rsi] lesson list failed for task %d: %v", id, err)
		writeErr(w, 500, "lesson query failed")
		return
	}
	block, _ := db.RenderLessons(lessons[:min(8, len(lessons))], 1800)
	writeJSON(w, 200, map[string]any{
		"mode":    rsiLessonsMode(),
		"lessons": lessons,
		"block":   block,
		"count":   len(lessons),
	})
}

// extractTaskLessons derives candidate lessons from one task's findings and
// retests. It is idempotent; call it after the task closes (the manager does
// this automatically on terminal status) or manually for a backfill.
func (s *Server) extractTaskLessons(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	n, err := s.m.PG().ExtractLessonsForTask(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "task not found")
		return
	}
	if err != nil {
		log.Printf("[rsi] lesson extraction failed for task %d: %v", id, err)
		writeErr(w, 500, "lesson extraction failed")
		return
	}
	writeJSON(w, 200, map[string]any{"extracted": n})
}
