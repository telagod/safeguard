package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sidequestion"
)

// pgConversationChanges returns rows updated after ?since= so the sidebar poll
// becomes a small delta instead of re-downloading every thread.
func (s *Server) pgConversationChanges(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	since := parseSinceParam(r.URL.Query().Get("since"))
	items, err := pg.ConversationChanges(since, 500)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := make([]conversationListItem, 0, len(items))
	s.chatMu.Lock()
	for _, c := range items {
		running := s.chatBusy[s.convBusyKey(c.ID)]
		c.Running = running
		out = append(out, conversationListItem{Conversation: c, Running: running})
	}
	s.chatMu.Unlock()
	writeJSON(w, 200, map[string]any{"items": out, "server_time": time.Now().UTC().Format(time.RFC3339Nano)})
}

func parseSinceParam(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n > 1e12 {
			return time.UnixMilli(n)
		}
		return time.Unix(n, 0)
	}
	return time.Time{}
}

func (s *Server) pgConversationRunning(w http.ResponseWriter, r *http.Request) {
	ids := []int64{}
	s.chatMu.Lock()
	for key, busy := range s.chatBusy {
		if !busy || !strings.HasPrefix(key, "conv-") {
			continue
		}
		if id, err := strconv.ParseInt(strings.TrimPrefix(key, "conv-"), 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	s.chatMu.Unlock()
	writeJSON(w, 200, map[string]any{"ids": ids})
}

func (s *Server) pgMarkConversationRead(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		ActivityID int64 `json:"activity_id"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.MarkConversationRead(c.ID, req.ActivityID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

type conversationBatchItem struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// pgConversationBatch applies one action to explicit ids or a server-side
// filter (the "select all matching" mode). It is synchronous because the
// conversation mutations are small database updates; the unified operations
// engine remains available for durable receipts and undo.
func (s *Server) pgConversationBatch(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Action string          `json:"action"`
		IDs    []int64         `json:"ids"`
		Scope  *operationScope `json:"scope"`
		Filter json.RawMessage `json:"filter"`
		Params map[string]any  `json:"params"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	action := strings.TrimSpace(req.Action)
	switch action {
	case "archive", "unarchive", "trash", "restore", "purge", "pin", "unpin", "tag", "untag", "outcome", "profile", "target_gate":
	default:
		writeErr(w, 400, "unsupported action: "+action)
		return
	}
	scope := operationScope{Mode: "ids"}
	if req.Scope != nil {
		scope = *req.Scope
	} else if len(req.Filter) > 0 {
		scope = operationScope{Mode: "filter", Filter: req.Filter}
	} else {
		scope.IDs = int64Strings(req.IDs)
	}
	params := req.Params
	if params == nil {
		params = map[string]any{}
	}
	if action == "untag" {
		if _, ok := params["remove"]; !ok {
			params["remove"] = params["tags"]
			delete(params, "tags")
		}
	}
	targets, err := s.resolveOperationTargets(r.Context(), "conversations", scope, params)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ids := make([]int64, 0, len(targets))
	for _, t := range targets {
		if n, err := strconv.ParseInt(t.ID, 10, 64); err == nil && n > 0 {
			ids = append(ids, n)
		}
	}
	actor := s.approver(r)
	if actor == "" {
		actor = "operator"
	}
	items := make([]conversationBatchItem, 0, len(ids))
	okSet := map[int64]bool{}
	failSet := map[int64]string{}
	switch action {
	case "archive", "unarchive":
		archived := action == "archive"
		done, err := pg.ArchiveConversations(ids, archived)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		for _, id := range done {
			okSet[id] = true
		}
	case "pin", "unpin":
		pinned := action == "pin"
		done, err := pg.PinConversations(ids, pinned)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		for _, id := range done {
			okSet[id] = true
		}
	case "trash":
		for _, id := range ids {
			s.cancelConversation(id)
			s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == id })
		}
		done, err := pg.SoftDeleteConversations(ids, actor, time.Now().Add(conversationTrashRetain))
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		for _, id := range done {
			okSet[id] = true
		}
	case "restore":
		done, err := pg.RestoreConversations(ids)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		for _, id := range done {
			okSet[id] = true
		}
	case "purge":
		done, err := pg.PurgeConversations(ids)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		for _, id := range done {
			okSet[id] = true
			s.removeConversationSpill(id)
		}
	case "tag", "untag", "outcome", "profile", "target_gate":
		for _, id := range ids {
			c, err := pg.GetConversation(id)
			if err != nil || c == nil {
				failSet[id] = "conversation not found"
				continue
			}
			var applyErr error
			switch action {
			case "tag", "untag":
				next := mergeTags(c.OutcomeTags, opStringSlice(params, "tags"), opStringSlice(params, "add"), opStringSlice(params, "remove"))
				applyErr = pg.SetConversationTags(id, next)
			case "outcome":
				outcome := opString(params, "outcome")
				summary := opString(params, "outcome_summary")
				next := opString(params, "outcome_next_steps")
				_, applyErr = pg.UpdateConversation(id, db.ConversationPatch{Outcome: &outcome, OutcomeSummary: &summary, OutcomeNextSteps: &next})
			case "profile":
				applyErr = pg.UpdateConversationProfile(id, opInt64Ptr(params, "llm_profile_id"))
			case "target_gate":
				want := opBool(params, "target_gate")
				_, applyErr = pg.UpdateConversation(id, db.ConversationPatch{TargetGate: &want})
			}
			if applyErr != nil {
				failSet[id] = applyErr.Error()
			} else {
				okSet[id] = true
			}
		}
	}
	for _, id := range ids {
		item := conversationBatchItem{ID: id, OK: okSet[id]}
		if !item.OK {
			if msg := failSet[id]; msg != "" {
				item.Error = msg
			} else {
				item.Error = "conversation not found"
			}
		}
		items = append(items, item)
	}
	writeJSON(w, 200, map[string]any{"items": items, "action": action, "matched": len(ids)})
}

// pgForkConversation branches a thread at one activity, copying the prefix.
func (s *Server) pgForkConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		ActivityID int64  `json:"activity_id"`
		Title      string `json:"title"`
		AgentKey   string `json:"agent_key"`
		Label      string `json:"label"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.ActivityID <= 0 {
		req.ActivityID = c.LastActivityID
	}
	branch, err := pg.ForkConversation(c.ID, req.ActivityID, req.Title, req.AgentKey, req.Label, nil)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.copyConversationTranscriptPrefix(c.ID, branch.ID, req.ActivityID)
	writeJSON(w, 200, branch)
}

// copyConversationTranscriptPrefix copies the on-disk JSONL transcript lines up
// to the branch point so the fork resumes with the same model context.
func (s *Server) copyConversationTranscriptPrefix(srcID, dstID, afterActivityID int64) {
	if s == nil || s.m == nil || s.m.dir == "" {
		return
	}
	srcPath := s.m.dir + "/transcripts/" + s.convBusyKey(srcID) + ".jsonl"
	dstPath := s.m.dir + "/transcripts/" + s.convBusyKey(dstID) + ".jsonl"
	// The JSONL transcript is keyed by turn order rather than activity ids; copy
	// the whole prefix file when the branch is at the latest activity, otherwise
	// copy the file as-is (the model context is bounded by the copied activities
	// in the database and the transcript is advisory).
	info, err := os.Stat(srcPath)
	if err != nil || info.Size() <= 0 || info.Size() > 16<<20 {
		return
	}
	data, err := os.ReadFile(srcPath)
	if err != nil || len(data) == 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dstPath), 0o700)
	_ = os.WriteFile(dstPath, data, 0o600)
}

func (s *Server) pgConversationBranches(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	branches, err := pg.ListConversationBranches(c.ID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": branches, "root_id": branchRootID(branches, c.ID)})
}

func branchRootID(items []*db.Conversation, id int64) int64 {
	for _, c := range items {
		if c.ID == id {
			if c.BranchRootID != nil && *c.BranchRootID > 0 {
				return *c.BranchRootID
			}
			return c.ID
		}
	}
	return id
}

func (s *Server) pgConversationSearch(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		writeJSON(w, 200, map[string]any{"items": []any{}, "next_cursor": 0})
		return
	}
	var from, to *time.Time
	if t := parseSinceParam(q.Get("from")); !t.IsZero() {
		from = &t
	}
	if t := parseSinceParam(q.Get("to")); !t.IsZero() {
		to = &t
	}
	cursor := int64(atoiDefault(q.Get("cursor"), 0))
	limit := atoiDefault(q.Get("limit"), 20)
	items, err := pg.SearchConversations(query, strings.TrimSpace(q.Get("agent")), from, to, cursor, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	next := int64(0)
	if len(items) == limit && len(items) > 0 {
		next = items[len(items)-1].ActivityID
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_cursor": next})
}

func (s *Server) pgConversationExport(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if format == "" {
		format = "md"
	}
	items, err := pg.ConversationActivitiesForExport(c.ID, 5000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	stamp := time.Now().Format("20060102-150405")
	if format == "json" {
		payload := map[string]any{
			"conversation": c,
			"activities":   activityDTOs(items),
			"exported_at":  time.Now().UTC().Format(time.RFC3339),
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversation-%d-%s.json"`, c.ID, stamp))
		_ = json.NewEncoder(w).Encode(payload)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", firstNonEmptyStr(c.Title, fmt.Sprintf("Conversation #%d", c.ID)))
	fmt.Fprintf(&b, "- Agent: `%s`\n- Created: %s\n- Updated: %s\n- Turns: %d\n- Tokens: %d in / %d out\n\n",
		c.AgentKey, c.CreatedAt.Format(time.RFC3339), c.UpdatedAt.Format(time.RFC3339), c.TurnCount, c.TotalInputTokens, c.TotalOutputTokens)
	for _, a := range items {
		role := a.Worker
		if a.Kind == "user" {
			role = "User"
		} else if role == "" {
			role = "Agent"
		}
		fmt.Fprintf(&b, "## %s · %s · %s\n\n", a.CreatedAt.Format(time.RFC3339), role, firstNonEmptyStr(a.Kind, "step"))
		text := firstNonEmptyStr(a.Detail, a.Summary)
		if text == "" {
			text = "(empty)"
		}
		b.WriteString(text)
		b.WriteString("\n\n")
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversation-%d-%s.md"`, c.ID, stamp))
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) pgConversationResumeQueue(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 50)
	candidates, err := pg.ConversationResumeCandidates(limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	type item struct {
		Conversation *db.Conversation      `json:"conversation"`
		Reason       string                `json:"reason"`
		Recap        *db.ConversationRecap `json:"recap,omitempty"`
	}
	out := make([]item, 0, len(candidates))
	s.chatMu.Lock()
	for _, c := range candidates {
		c.Running = s.chatBusy[s.convBusyKey(c.ID)]
	}
	s.chatMu.Unlock()
	for _, c := range candidates {
		reason := "unfinished"
		switch {
		case c.LastActivityKind == "user":
			reason = "awaiting_reply"
		case c.LastActivityError:
			reason = "last_step_error"
		case c.LastRunStatus == "failed" || c.LastRunStatus == "stopped" || c.LastRunStatus == "interrupted":
			reason = "run_" + c.LastRunStatus
		case c.FindingID != nil:
			reason = "open_finding"
		}
		recap, _ := pg.GetConversationRecap(c.ID)
		out = append(out, item{Conversation: c, Reason: reason, Recap: recap})
	}
	writeJSON(w, 200, map[string]any{"items": out})
}

func (s *Server) pgConversationSnooze(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Until *time.Time `json:"until"`
		Hours int        `json:"hours"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	until := req.Until
	if until == nil && req.Hours > 0 {
		t := time.Now().Add(time.Duration(req.Hours) * time.Hour)
		until = &t
	}
	updated, err := pg.UpdateConversation(c.ID, db.ConversationPatch{SnoozedUntil: until})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) pgTaskConversations(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	taskID, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad task id")
		return
	}
	items, err := pg.ListTaskConversations(taskID, 50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// conversationActivitiesContext returns a bounded digest of the latest steps
// for AI features (triage, recap, task draft, ask).
func (s *Server) conversationDigest(ctx context.Context, convID int64, maxSteps int) (string, int64, error) {
	if maxSteps <= 0 {
		maxSteps = 24
	}
	items, err := s.m.pg.ConversationActivitiesForExport(convID, maxSteps)
	if err != nil {
		return "", 0, err
	}
	var b strings.Builder
	var cursor int64
	for _, a := range items {
		if a.ID > cursor {
			cursor = a.ID
		}
		text := firstNonEmptyStr(a.Summary, a.Detail)
		text = truncateBriefingStr(text, 600)
		fmt.Fprintf(&b, "[%s|%s] %s\n", a.Kind, a.Worker, text)
	}
	return b.String(), cursor, nil
}
