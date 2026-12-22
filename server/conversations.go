package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/internal/localfiles"
	"github.com/telagod/safeguard/llmrec"
	"github.com/telagod/safeguard/sandbox"
	"github.com/telagod/safeguard/sidequestion"
)

const (
	maxConversationRequestBytes  = 64 << 10
	maxConversationAgentKeyRunes = 120
	maxConversationTitleRunes    = 200
)

func decodeConversationRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxConversationRequestBytes)
	if err := decode(w, r, value); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "Request body too large")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return false
	}
	return true
}

// ---------- conversations (chat page) ----------
//
// A conversation is a ChatGPT-style thread bound to an agent key, independent of
// the assessment task graph. Turns run on ChatAgent; steps persist to
// conversation_activities and the browser POLLS ?since=cursor for live updates
// (no per-conversation SSE broadcaster needed).

type conversationListItem struct {
	*db.Conversation
	Running bool `json:"running"`
}

func (s *Server) pgListConversations(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	filter := db.ConversationFilter{
		Query:    strings.TrimSpace(q.Get("q")),
		AgentKey: strings.TrimSpace(q.Get("agent")),
		View:     strings.TrimSpace(q.Get("view")),
		Outcome:  strings.TrimSpace(q.Get("outcome")),
		Tag:      strings.TrimSpace(q.Get("tag")),
		Linked:   strings.TrimSpace(q.Get("linked")),
		Sort:     strings.TrimSpace(q.Get("sort")),
		Cursor:   strings.TrimSpace(q.Get("cursor")),
		Limit:    atoiDefault(q.Get("limit"), 50),
	}
	if filter.View == "" {
		filter.View = "active"
	}
	if q.Get("all") == "1" {
		filter.View = "all"
		filter.Limit = 1000
	}
	s.chatMu.Lock()
	for key, busy := range s.chatBusy {
		if !busy || !strings.HasPrefix(key, "conv-") {
			continue
		}
		if id, err := strconv.ParseInt(strings.TrimPrefix(key, "conv-"), 10, 64); err == nil && id > 0 {
			filter.RunningIDs = append(filter.RunningIDs, id)
		}
	}
	s.chatMu.Unlock()
	page, err := pg.ListConversationsPage(filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	items := make([]conversationListItem, 0, len(page.Items))
	s.chatMu.Lock()
	for _, c := range page.Items {
		running := s.chatBusy[s.convBusyKey(c.ID)]
		c.Running = running
		items = append(items, conversationListItem{Conversation: c, Running: running})
	}
	s.chatMu.Unlock()
	page.Counts.Running = len(filter.RunningIDs)
	writeJSON(w, 200, map[string]any{
		"conversations": items,
		"items":         items,
		"next_cursor":   page.NextCursor,
		"total":         page.Total,
		"counts":        page.Counts,
	})
}

func (s *Server) pgCreateConversation(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		AgentKey     string `json:"agent_key"`
		Title        string `json:"title"`
		LLMProfileID *int64 `json:"llm_profile_id"`
		TargetGate   bool   `json:"target_gate"` // approval gate for asset targets, opt-in
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	req.AgentKey = strings.TrimSpace(req.AgentKey)
	if req.AgentKey == "" {
		writeErr(w, 400, "agent_key cannot be empty")
		return
	}
	if utf8.RuneCountInString(req.AgentKey) > maxConversationAgentKeyRunes {
		writeErr(w, 400, fmt.Sprintf("agent_key must be at most %d characters", maxConversationAgentKeyRunes))
		return
	}
	a, err := pg.GetAgentByKey(req.AgentKey)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if a == nil {
		writeErr(w, 404, "agent not found")
		return
	}
	if req.LLMProfileID != nil {
		if _, ok := s.loadProfileConfig(*req.LLMProfileID); !ok {
			writeErr(w, 400, "The specified LLM profile does not exist or is not usable (no API key for the key-requiring formats)")
			return
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "New conversation"
	}
	if utf8.RuneCountInString(title) > maxConversationTitleRunes {
		writeErr(w, 400, fmt.Sprintf("Title must be at most %d characters", maxConversationTitleRunes))
		return
	}
	c, err := pg.CreateConversationGated(req.AgentKey, title, req.LLMProfileID, req.TargetGate)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) pgUpdateConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		LLMProfileID *int64 `json:"llm_profile_id"` // null clears the override
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	if req.LLMProfileID != nil {
		if _, ok := s.loadProfileConfig(*req.LLMProfileID); !ok {
			writeErr(w, 400, "The specified LLM profile does not exist or is not usable (no API key for the key-requiring formats)")
			return
		}
	}
	if err := pg.UpdateConversationProfile(c.ID, req.LLMProfileID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// convByID resolves the {id} path value to a conversation (404 if absent).
func (s *Server) convByID(w http.ResponseWriter, r *http.Request) (*db.DB, *db.Conversation, bool) {
	pg := s.pg(w)
	if pg == nil {
		return nil, nil, false
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad conversation id")
		return nil, nil, false
	}
	c, err := pg.GetConversation(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return nil, nil, false
	}
	if c == nil {
		writeErr(w, 404, "conversation not found")
		return nil, nil, false
	}
	return pg, c, true
}

func (s *Server) pgRenameConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Title            *string    `json:"title"`
		Pinned           *bool      `json:"pinned"`
		TargetGate       *bool      `json:"target_gate"`
		Archived         *bool      `json:"archived"`
		Tags             *[]string  `json:"tags"`
		Outcome          *string    `json:"outcome"`
		OutcomeSummary   *string    `json:"outcome_summary"`
		OutcomeNextSteps *string    `json:"outcome_next_steps"`
		BranchLabel      *string    `json:"branch_label"`
		SnoozedUntil     *time.Time `json:"snoozed_until"`
		TitleSource      *string    `json:"title_source"`
		TaskID           *int64     `json:"task_id"`
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	if req.Title == nil && req.Pinned == nil && req.TargetGate == nil && req.Archived == nil && req.Tags == nil &&
		req.Outcome == nil && req.OutcomeSummary == nil && req.OutcomeNextSteps == nil && req.BranchLabel == nil &&
		req.SnoozedUntil == nil && req.TitleSource == nil && req.TaskID == nil {
		writeErr(w, 400, "Provide at least one field to update: title, pinned, target_gate, archived, tags, outcome, branch_label, snoozed_until, title_source, task_id")
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			writeErr(w, 400, "Title cannot be empty")
			return
		}
		if utf8.RuneCountInString(title) > maxConversationTitleRunes {
			writeErr(w, 400, fmt.Sprintf("Title must be at most %d characters", maxConversationTitleRunes))
			return
		}
		req.Title = &title
	}
	if req.Tags != nil {
		clean := make([]string, 0, len(*req.Tags))
		seen := map[string]bool{}
		for _, tag := range *req.Tags {
			tag = strings.TrimSpace(tag)
			if tag == "" || seen[tag] {
				continue
			}
			seen[tag] = true
			clean = append(clean, tag)
		}
		req.Tags = &clean
	}
	updated, err := pg.UpdateConversation(c.ID, db.ConversationPatch{
		Title: req.Title, Pinned: req.Pinned, TargetGate: req.TargetGate, Archived: req.Archived,
		Tags: req.Tags, Outcome: req.Outcome, OutcomeSummary: req.OutcomeSummary, OutcomeNextSteps: req.OutcomeNextSteps,
		BranchLabel: req.BranchLabel, SnoozedUntil: req.SnoozedUntil, TitleSource: req.TitleSource, TaskID: req.TaskID,
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if updated == nil {
		writeErr(w, 404, "conversation not found")
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) pgDeleteConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	s.cancelConversation(c.ID)
	s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == c.ID })
	if err := pg.DeleteConversation(c.ID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.removeConversationSpill(c.ID)
	writeJSON(w, 200, map[string]any{"deleted": c.ID})
}

// removeConversationSpill removes the command-output spill directory of a deleted
// conversation's chat session (<data>/spill/sessions/conv-<id>).
func (s *Server) removeConversationSpill(id int64) {
	if err := removeSessionSpill(s.m.dir, s.convBusyKey(id)); err != nil {
		log.Printf("[conv %d] remove the spill directory: %v", id, err)
	}
}

func removeSessionSpill(dataDir, session string) error {
	root, err := os.OpenRoot(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	parent, err := localfiles.OpenDataDir(root, filepath.Join("spill", "sessions"), 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	return localfiles.RemoveTree(parent, session)
}

const maxConversationDeleteBatch = 100

type conversationDeleteItem struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (s *Server) cancelConversation(id int64) {
	busyKey := s.convBusyKey(id)
	s.chatMu.Lock()
	cancel := s.chatCancel[busyKey]
	s.chatMu.Unlock()
	if cancel != nil {
		cancel(agent.AbortChatStoppedByUser)
	}
}

// pgDeleteConversationsBatch deletes up to 100 selected conversations in one
// database statement. Missing ids are reported per item so a stale list does not
// hide what was actually removed.
func (s *Server) pgDeleteConversationsBatch(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var request struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeConversationRequest(w, r, &request) {
		return
	}
	ids := make([]int64, 0, len(request.IDs))
	seen := make(map[int64]struct{}, len(request.IDs))
	for _, id := range request.IDs {
		if id <= 0 {
			writeErr(w, http.StatusBadRequest, "invalid conversation id")
			return
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 || len(ids) > maxConversationDeleteBatch {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("ids must contain 1-%d entries", maxConversationDeleteBatch))
		return
	}
	for _, id := range ids {
		s.cancelConversation(id)
		s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == id })
	}
	deleted, err := pg.DeleteConversations(ids)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	deletedSet := make(map[int64]struct{}, len(deleted))
	for _, id := range deleted {
		deletedSet[id] = struct{}{}
		s.removeConversationSpill(id)
	}
	items := make([]conversationDeleteItem, 0, len(ids))
	for _, id := range ids {
		_, ok := deletedSet[id]
		item := conversationDeleteItem{ID: id, OK: ok}
		if !ok {
			item.Error = "conversation not found"
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) convBusyKey(id int64) string { return "conv-" + strconv.FormatInt(id, 10) }

// pgConversationMessages returns steps after ?since=cursor plus whether a turn is
// still running (so the client knows to keep polling). Same item shape as the task
// activity stream, so the frontend transcript renderer is reused verbatim.
func (s *Server) pgConversationMessages(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	s.chatMu.Lock()
	running := s.chatBusy[s.convBusyKey(c.ID)]
	s.chatMu.Unlock()

	// Incremental tail: ?since=N returns steps after id N (ASC) — used by the live
	// poll and the post-send fetch. Capped so a huge limit cannot materialise the
	// whole transcript in one response.
	if sv := q.Get("since"); sv != "" {
		since, _ := strconv.ParseInt(sv, 10, 64)
		items, cursor, err := pg.ConvActivityList(c.ID, since, 1000)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor, "running": running, "hasMore": false})
		return
	}

	// History page (reverse pagination): no ?since → the latest page; ?before=N →
	// the page of older steps ending before id N. hasMore lets the client stop
	// loading earlier history once the top of the thread is reached.
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	items, hasMore, err := pg.ConvActivityPage(c.ID, before, convMessageLimit(q.Get("limit"), 200, 200))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	cursor := before
	if n := len(items); n > 0 {
		cursor = items[n-1].ID
	}
	writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor, "running": running, "hasMore": hasMore})
}

// convMessageLimit clamps a page size. Missing or invalid values use def; the
// result is at most cap so a huge query cannot materialise the whole transcript.
func convMessageLimit(raw string, maxN, def int) int {
	n := atoiDefault(raw, def)
	if n < 1 {
		n = def
	}
	if n > maxN {
		n = maxN
	}
	return n
}

// pgConversationMsgDetail lazily returns one step's full detail blob.
func (s *Server) pgConversationMsgDetail(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	seq, ok := pathInt(r, "seq")
	if !ok {
		writeErr(w, 400, "bad seq")
		return
	}
	detail, err := pg.ConvActivityDetail(c.ID, seq)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"detail": detail})
}

// pgStopConversation aborts the in-flight run for one conversation (manual stop —
// the run/stop button in the chat UI). It cancels only THIS session's agent run;
// the P3 trigger queue is untouched, so the agent's next queued fire still starts.
func (s *Server) pgStopConversation(w http.ResponseWriter, r *http.Request) {
	_, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	cancel := s.chatCancel[busyKey]
	s.chatMu.Unlock()
	if cancel == nil {
		writeJSON(w, 200, map[string]any{"status": "idle"}) // nothing running
		return
	}
	cancel(agent.AbortChatStoppedByUser)
	writeJSON(w, 200, map[string]any{"status": "stopping"})
}

// truncateConversationTranscript trims <dataDir>/transcripts/conv-<id>.jsonl to keep
// at most keepUserTurns human prompt blocks so subsequent turns resume cleanly.
func (s *Server) truncateConversationTranscript(convID int64, keepUserTurns int) {
	if s == nil || s.m == nil || s.m.dir == "" {
		return
	}
	p := filepath.Join(s.m.dir, "transcripts", s.convBusyKey(convID)+".jsonl")
	if keepUserTurns <= 0 {
		_ = os.Remove(p)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		return
	}
	var kept [][]byte
	userSeen := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := bytes.Clone(sc.Bytes())
		var rec struct {
			Role string `json:"role"`
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &rec) == nil {
			isUser := strings.EqualFold(rec.Role, "user") || strings.EqualFold(rec.Type, "user")
			if isUser {
				userSeen++
				if userSeen > keepUserTurns {
					break
				}
			}
		}
		kept = append(kept, line)
	}
	f.Close()
	if err := sc.Err(); err != nil {
		return
	}
	var buf bytes.Buffer
	for _, line := range kept {
		buf.Write(line)
		buf.WriteByte('\n')
	}
	_ = os.WriteFile(p, buf.Bytes(), 0o600)
}

func (s *Server) pgRollbackConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	busy := s.chatBusy[busyKey]
	s.chatMu.Unlock()
	if busy {
		writeErr(w, 409, "cannot rollback while conversation turn is running")
		return
	}
	var req struct {
		MessageID int64 `json:"message_id"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	deleted, remUsers, err := pg.RollbackConversationAfter(c.ID, req.MessageID)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.truncateConversationTranscript(c.ID, remUsers)
	writeJSON(w, 200, map[string]any{
		"rolled_back":          true,
		"deleted_activities":   deleted,
		"remaining_user_turns": remUsers,
	})
}

func (s *Server) pgRetryConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	if s.resolveChatAgent(c) == nil {
		writeErr(w, 503, s.chatUnavailableReason())
		return
	}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	if s.chatBusy[busyKey] {
		s.chatMu.Unlock()
		writeErr(w, 409, "This conversation is still processing the previous message; please wait")
		return
	}
	s.chatBusy[busyKey] = true
	s.chatMu.Unlock()

	rawMsg, remUsersBefore, err := pg.PopLastConversationTurnForRetry(c.ID)
	if err != nil {
		s.chatMu.Lock()
		delete(s.chatBusy, busyKey)
		s.chatMu.Unlock()
		writeErr(w, 400, err.Error())
		return
	}
	s.truncateConversationTranscript(c.ID, remUsersBefore)

	// Reconstruct plain message/attachments if Detail stored attachment JSON payload.
	msgText := rawMsg
	var attachments []chatAttachment
	var attPayload struct {
		Text        string           `json:"text"`
		Attachments []chatAttachment `json:"attachments"`
	}
	if strings.HasPrefix(strings.TrimSpace(rawMsg), "{") && json.Unmarshal([]byte(rawMsg), &attPayload) == nil && len(attPayload.Attachments) > 0 {
		msgText = attPayload.Text
		attachments = attPayload.Attachments
	}
	agentMessage := msgText
	if msgText != "" {
		if expanded, okm := s.prepareChatMentionMessage(w, msgText); okm {
			agentMessage = expanded
		} else {
			s.chatMu.Lock()
			delete(s.chatBusy, busyKey)
			s.chatMu.Unlock()
			return
		}
	}

	ua := userActivityWithAttachments(c.AgentKey, msgText, attachments)
	ua.Summary = firstLine(msgText, 200)
	if ua.Detail == "" {
		ua.Detail = msgText
	}
	if _, aerr := pg.AppendConvActivity(c.ID, ua); aerr != nil {
		log.Printf("[conv %d] retry append user msg failed: %v", c.ID, aerr)
	}
	_ = pg.TouchConversation(c.ID)

	baseDir := filepath.Join(s.m.dir, "sessions", busyKey)
	s.runConversation(c, composeAgentMessage(agentMessage, attachments, baseDir), busyKey, msgText)
	writeJSON(w, 202, map[string]any{"status": "retrying", "message": msgText})
}

// pgSendConversationMessage persists the human turn, then runs the agent in the
// background (steps stream to conversation_activities, polled by the client). One
// in-flight turn per conversation.
func (s *Server) pgSendConversationMessage(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Message     string           `json:"message"`
		Attachments []chatAttachment `json:"attachments,omitempty"` // files uploaded via method 1 (paths relative to the conversation working dir)
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" && len(req.Attachments) == 0 {
		writeErr(w, 400, "Message cannot be empty")
		return
	}
	agentMessage, ok := s.prepareChatMentionMessage(w, msg)
	if !ok {
		return
	}
	// Same resolution as the background runner: honour the agent binding / this
	// conversation's chosen profile before falling back to the global config, so a
	// conversation that picked a valid LLM is not rejected just because no global
	// config is active.
	if s.resolveChatAgent(c) == nil {
		writeErr(w, 503, s.chatUnavailableReason())
		return
	}

	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	if s.chatBusy[busyKey] {
		s.chatMu.Unlock()
		writeErr(w, 409, "This conversation is still processing the previous message; please wait")
		return
	}
	s.chatBusy[busyKey] = true
	s.chatMu.Unlock()

	// persist + float the human turn; auto-title the thread from the first message.
	// Worker is the agent key (not "user") so the transcript stays a single lane
	// (no worker chips) — the kind='user' already right-aligns it as a human bubble.
	// With attachments, Detail carries {text, attachments} JSON so the transcript
	// renders attachment cards; without, Detail is the full text (Summary is truncated,
	// so the transcript lazy-loads Detail to show the message untruncated).
	ua := userActivityWithAttachments(c.AgentKey, msg, req.Attachments)
	ua.Summary = firstLine(msg, 200)
	if ua.Detail == "" {
		ua.Detail = msg
	}
	if _, err := pg.AppendConvActivity(c.ID, ua); err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	if c.Title == "" || c.Title == "New conversation" {
		title := firstLine(msg, 40)
		if title == "" {
			title = "Message with attachments"
		}
		_ = pg.RenameConversation(c.ID, title)
	}
	_ = pg.TouchConversation(c.ID)

	// Append the uploaded files' ABSOLUTE paths so the ChatAgent opens them with its
	// Read/Bash tools. baseDir = the agent's per-session CWD (<workDir>/sessions/
	// conv-<id>/), matching chatUpload's landing dir and agent/chat.go's sessionWorkDir
	// — busyKey == convBusyKey(c.ID) == "conv-<id>" == that session id.
	baseDir := filepath.Join(s.m.dir, "sessions", busyKey)
	s.runConversation(c, composeAgentMessage(agentMessage, req.Attachments, baseDir), busyKey, msg)
	writeJSON(w, 202, map[string]any{"status": "accepted"})
}

// runConversation runs ONE agent turn on a conversation in a background goroutine
// (each conversation is independent → parallel). Steps stream to
// conversation_activities. Shared by the chat HTTP handler and the P3 scheduler.
// busyKey clears when the run ends (best-effort in-flight marker).
func (s *Server) runConversation(c *db.Conversation, msg, busyKey string, userMessage ...string) {
	ctx, cancel := s.conversationRunContext(c.ID, busyKey)
	// Only the human-message handler supplies this field, before adding the
	// attachment manifest. Scheduler/retest prompts must not be labelled as users.
	if len(userMessage) == 1 {
		ctx = intercept.WithReviewContext(ctx, "", intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: userMessage[0]})
	}
	ctx = llmrec.WithDefaultWorker(ctx, c.AgentKey)
	ctx = llmrec.WithConversationID(ctx, c.ID)
	s.conversationWG.Add(1)
	go func() {
		defer s.conversationWG.Done()
		s.runConversationTurn(ctx, cancel, c, msg, busyKey)
	}()
}

// runConversationSync runs ONE agent turn on a conversation and BLOCKS until the
// run ends (clearing busyKey). runConversation wraps it in a goroutine for the
// fire-and-forget chat path; the P3 trigger queue calls it directly so it can wait
// for completion before starting the next queued fire for the same agent.
func (s *Server) runConversationSync(c *db.Conversation, msg, busyKey string, sourceTaskIDs []int64) {
	ctx, cancel := s.conversationRunContext(c.ID, busyKey)
	// A triggered chat turn acts on behalf of the task(s) that fired it. Attach
	// them as a server-owned value (never from tool arguments) so finding tools
	// can scope writes to the originating task; no source task = no task context.
	ctx = agent.WithSourceTasks(ctx, sourceTaskIDs)
	ctx = llmrec.WithDefaultWorker(ctx, c.AgentKey)
	ctx = llmrec.WithConversationID(ctx, c.ID)
	s.conversationWG.Add(1)
	defer s.conversationWG.Done()
	s.runConversationTurn(ctx, cancel, c, msg, busyKey)
}

// Register cancellation before returning 202, so an immediate stop/delete cannot
// miss a background goroutine which has not started yet.
func (s *Server) conversationRunContext(id int64, busyKey string) (context.Context, context.CancelCauseFunc) {
	// Per-run cancellable context so a manual stop (pgStopConversation) can abort
	// just this session. Registered under chatMu so the stop handler can find it.
	ctx, cancel := context.WithCancelCause(intercept.WithConvID(s.ctx, id))
	s.chatMu.Lock()
	s.chatCancel[busyKey] = cancel
	s.chatMu.Unlock()
	return ctx, cancel
}

func (s *Server) runConversationTurn(ctx context.Context, cancel context.CancelCauseFunc, c *db.Conversation, msg, busyKey string) {
	defer func() {
		cancel(agent.AbortChatTurnFinished)
		s.chatMu.Lock()
		delete(s.chatBusy, busyKey)
		delete(s.chatCancel, busyKey)
		s.chatMu.Unlock()
	}()
	// Only the first turn executes a historical retest. Follow-up conversation
	// turns may explain the sealed result; the result tool refuses to overwrite it.
	finishStatus, finishReason := "failed", "retest failed to start"
	defer func() {
		status := finishStatus
		if ctx.Err() != nil {
			status = "stopped"
		}
		if status == "" {
			status = "completed"
		}
		_, _ = s.m.pg.Exec(`UPDATE conversations SET last_run_status=$2, last_run_error=$3 WHERE id=$1`, c.ID, status, finishReason)
	}()
	if c.AgentKey == db.FindingRetestAgentKey {
		// Read without the run cancellation so an immediate stop still seals pending.
		r, err := s.m.pg.FindingRetestForConversation(context.Background(), c.ID)
		if err != nil {
			// The sealing defer below needs r.ID, which we do not have here. Seal by
			// conversation instead, otherwise the row stays 'pending' forever.
			log.Printf("[conv %d] load retest: %v", c.ID, err)
			if err := s.m.pg.FailPendingRetestForConversation(c.ID, "failed to read retest status; please start it again"); err != nil {
				log.Printf("[conv %d] seal retest: %v", c.ID, err)
			}
			return
		}
		if r != nil && r.Status == "pending" {
			defer func() {
				if ctx.Err() != nil {
					finishStatus, finishReason = "stopped", "retest stopped or service shut down"
				}
				s.finishRetest(r.ID, finishStatus, finishReason)
			}()
			if ctx.Err() != nil {
				return
			}
			started, err := s.m.pg.StartFindingRetest(ctx, r.ID)
			if err != nil {
				finishReason = err.Error()
				return
			}
			if !started {
				return
			}
			sandboxCtx, cleanup, err := s.retestSandboxContext(ctx, r)
			if err != nil {
				finishReason = err.Error()
				return
			}
			ctx = sandboxCtx
			defer cleanup()
		}
	}
	if c.FindingID != nil && *c.FindingID > 0 {
		var srcTaskID int64
		// loot_verifier and reporter receive dedicated task-tailored user prompts;
		// skip attaching the full interactive Finding Capsule into their system prompt
		// to eliminate 2x-3x prompt duplication on every automated run.
		if c.AgentKey == db.LootVerifierAgentKey || c.AgentKey == "reporter" {
			if finding, ferr := s.m.pg.GetFinding(*c.FindingID); ferr == nil && finding != nil && finding.TaskID != nil && *finding.TaskID > 0 {
				srcTaskID = *finding.TaskID
			}
		} else {
			var appendix string
			appendix, srcTaskID = s.buildFindingChatSystemAppendix(ctx, c)
			if appendix != "" {
				ctx = agent.WithChatSystemAppendix(ctx, appendix)
			}
		}
		if srcTaskID > 0 && len(agent.SourceTasksFrom(ctx)) == 0 {
			ctx = agent.WithSourceTasks(ctx, []int64{srcTaskID})
		}
		if srcTaskID > 0 && llmrec.TaskIDFrom(ctx) == "" {
			ctx = llmrec.WithTaskID(ctx, strconv.FormatInt(srcTaskID, 10))
		}
		if s.sandboxMode == sandbox.ModeRequired &&
			c.AgentKey != db.FindingRetestAgentKey &&
			c.AgentKey != db.LootVerifierAgentKey &&
			c.AgentKey != "auto" {
			sandboxCtx, cleanup, serr := s.findingChatSandboxContext(ctx, c.ID, srcTaskID)
			if serr != nil {
				log.Printf("[conv %d] finding chat sandbox setup skipped (Q&A continues): %v", c.ID, serr)
			} else {
				ctx = sandboxCtx
				defer cleanup()
			}
		}
	}
	if c.AgentKey == db.LootVerifierAgentKey {
		var srcTaskID int64
		if srcTasks := agent.SourceTasksFrom(ctx); len(srcTasks) > 0 && srcTasks[0] > 0 {
			srcTaskID = srcTasks[0]
		}
		sandboxCtx, cleanup, err := s.lootVerifySandboxContext(ctx, c.ID, srcTaskID)
		if err != nil {
			finishReason = err.Error()
			return
		}
		ctx = sandboxCtx
		defer cleanup()
	}
	if ctx.Err() != nil {
		return
	}
	// precedence: the conversation agent's own binding → this conversation's pin → global.
	ca := s.resolveChatAgent(c)
	if ca == nil {
		finishReason = s.chatUnavailableReason()
		return
	}
	pg := s.m.pg
	maxTurns := s.agentMaxTurns(c.AgentKey)
	maxDuration := time.Duration(s.agentRunSeconds(c.AgentKey)) * time.Second
	webSearch := false
	if a, err := pg.GetAgentByKey(c.AgentKey); err == nil && a != nil {
		webSearch = a.WebSearch
	}
	sessionID := s.convBusyKey(c.ID) // "conv-<id>" transcript session
	emit := func(rec db.Activity) {
		if _, err := pg.AppendConvActivity(c.ID, rec); err != nil {
			log.Printf("[conv %d] append activity failed: %v", c.ID, err)
		}
	}
	// Approval scope of this turn's tool calls for the target gate (chat and retester).
	// The conversation's opt-in flag is the one read when the turn started: a
	// switch through the API applies from the next turn.
	gate := c.TargetGate
	gctx := intercept.WithTargetScope(ctx, intercept.TargetScope{ConversationID: c.ID, Enabled: func() bool { return gate },
		WaitBound: intercept.DefaultTargetWaitBound, Interceptor: s.m.interceptor})
	// On a manual stop ctx is cancelled; Chat already emits a clean "stopped by the user"
	// step, so skip the raw-error entry — only surface genuine failures.
	if _, err := ca.Chat(gctx, c.AgentKey, sessionID, msg, maxTurns, maxDuration, webSearch, emit); err != nil {
		finishReason = err.Error()
		if ctx.Err() == nil {
			_, _ = pg.AppendConvActivity(c.ID, db.Activity{Worker: c.AgentKey, Kind: "text", IsError: true,
				Summary: "(error: " + err.Error() + ")", Detail: err.Error()})
		}
	} else {
		finishStatus, finishReason = "completed", ""
	}
	_ = pg.TouchConversation(c.ID)
}

// triggerBehavior is an agent's cached P3 trigger post-processing policy (see the
// agents table trigger_* columns). Read once per fire in StartTriggeredRun so the
// pump never touches the DB while holding queueMu.
type triggerBehavior struct {
	runMode     string // serial | parallel
	mergeMode   string // by_task | all | none (used by serial; parallel ignores it, each fire gets its own conversation)
	maxParallel int    // per-agent concurrency cap used by parallel; <=0 = unlimited
}

// readTriggerBehavior reports failed or disabled policies to scheduled callers.
func (s *Server) readTriggerBehavior(agentKey string) (triggerBehavior, bool) {
	b := triggerBehavior{runMode: "serial", mergeMode: "none", maxParallel: 5}
	if s.m.pg == nil {
		return b, false
	}
	a, err := s.m.pg.GetAgentByKey(agentKey)
	if err != nil || a == nil {
		return b, false
	}
	if a.TriggerRunMode == "parallel" {
		b.runMode = "parallel"
	}
	switch a.TriggerMergeMode {
	case "by_task", "all":
		b.mergeMode = "by_task"
	}
	b.maxParallel = a.TriggerMaxParallel
	return b, a.Enabled
}

// StartTriggeredRun enqueues a P3 trigger fire for agentKey and pumps the queue. The
// agent's policy decides concurrency + merge: serial → run one at a time (optionally
// merging compatible events within one task); parallel → run each fire in its own concurrent
// conversation up to trigger_max_parallel. Distinct agents always run concurrently.
func (s *Server) StartTriggeredRun(agentKey, title, message string, taskID int64, mergeable bool, taskDesc, taskGoal string) {
	s.StartTriggeredFindingRun(agentKey, title, message, taskID, 0, "", mergeable, taskDesc, taskGoal)
}

// StartTriggeredFindingRun enqueues a triggered conversation optionally linked to
// a standalone findingID (and contextKey), so automated agent threads surface in
// the finding's linked chat history.
func (s *Server) StartTriggeredFindingRun(agentKey, title, message string, taskID, findingID int64, contextKey string, mergeable bool, taskDesc, taskGoal string) {
	s.enqueueTriggeredRun(triggeredRun{agentKey: agentKey, title: title, message: message, taskID: taskID,
		taskDesc: taskDesc, taskGoal: taskGoal, mergeable: mergeable, findingID: findingID, findingContextKey: strings.TrimSpace(contextKey)})
}

func (s *Server) finishTrigger(item triggeredRun, outcome, reason string, conversationID int64) bool {
	if len(item.deliveryIDs) == 0 {
		return true
	}
	if s.m == nil || s.m.pg == nil {
		return false
	}
	if err := s.m.pg.FinishTriggerDeliveries(item.deliveryIDs, outcome, reason, conversationID); err != nil {
		log.Printf("[trigger] delivery status unconfirmed for %d event(s)", len(item.deliveryIDs))
		return false
	}
	return true
}

func (s *Server) enqueueTriggeredRun(item triggeredRun) {
	if s.m == nil || s.m.pg == nil || s.chatAgentRef() == nil || s.ctx == nil || s.ctx.Err() != nil {
		s.finishTrigger(item, "failed", "runtime_unavailable", 0)
		return
	}
	agentKey, taskID := item.agentKey, item.taskID
	cfg, active := s.readTriggerBehavior(agentKey)
	if !active && len(item.deliveryIDs) > 0 {
		s.finishTrigger(item, "failed", "agent_unavailable", 0)
		return
	}
	// A conversation triggered by a gated task is gated (the flag only, never pins),
	// except automated post-confirmation report writing (reporter).
	gated := false
	if agentKey != db.ReporterAgentKey {
		if t, ok := s.m.Task(strconv.FormatInt(taskID, 10)); ok && taskID > 0 {
			gated = t.targetGate.Load()
		}
	}
	s.queueMu.Lock()
	s.triggerCfg[agentKey] = cfg
	var sourceTaskIDs []int64
	if taskID > 0 {
		sourceTaskIDs = []int64{taskID}
	}
	item.sourceTaskIDs, item.targetGate = sourceTaskIDs, gated
	s.triggerQ[agentKey] = append(s.triggerQ[agentKey], item)
	s.pumpLocked(agentKey)
	s.queueMu.Unlock()
}

// pumpLocked launches queued fires for one agent up to its concurrency limit, then
// returns. Serial → limit 1; parallel → limit = maxParallel (<=0 → unlimited). Each
// launched run re-pumps on completion (runAndPump) to fill the freed slot. Caller
// holds queueMu.
func (s *Server) pumpLocked(agentKey string) {
	if s.ctx.Err() != nil {
		return
	}
	cfg := s.triggerCfg[agentKey]
	limit := 1
	if cfg.runMode == "parallel" {
		if cfg.maxParallel <= 0 {
			limit = math.MaxInt
		} else {
			limit = cfg.maxParallel
		}
	}
	for s.triggerActive[agentKey] < limit && len(s.triggerQ[agentKey]) > 0 {
		item := s.nextTriggerRun(agentKey, cfg)
		s.triggerActive[agentKey]++
		go s.runAndPump(agentKey, item)
	}
}

// runAndPump runs one fire to completion, then decrements the active counter and
// re-pumps to fill the freed slot (cleaning up the agent's maps when fully idle).
func (s *Server) runAndPump(agentKey string, item triggeredRun) {
	s.runTriggeredRun(item)
	s.queueMu.Lock()
	s.triggerActive[agentKey]--
	if s.triggerActive[agentKey] <= 0 && len(s.triggerQ[agentKey]) == 0 {
		delete(s.triggerActive, agentKey)
		delete(s.triggerQ, agentKey)
		delete(s.triggerCfg, agentKey)
	} else {
		s.pumpLocked(agentKey)
	}
	s.queueMu.Unlock()
}

// A trigger may only share a conversation with other events from its own
// task and policy snapshot. Finding-specific threads keep their identity even
// if a caller accidentally marks one mergeable. An unknown scope stays alone.
func shareableTrigger(item triggeredRun) bool {
	return item.mergeable && item.taskID > 0 && item.findingID == 0 && item.findingContextKey == "" &&
		len(item.sourceTaskIDs) == 1 && item.sourceTaskIDs[0] == item.taskID
}

// nextTriggerRun dequeues one compatible group under queueMu. "all" is the
// legacy name for a burst and is now subject to the same boundary as by_task.
func (s *Server) nextTriggerRun(agentKey string, cfg triggerBehavior) triggeredRun {
	q := s.triggerQ[agentKey]
	head := q[0]
	s.triggerQ[agentKey] = q[1:]
	if cfg.runMode != "serial" || (cfg.mergeMode != "by_task" && cfg.mergeMode != "all") || !shareableTrigger(head) {
		return head
	}
	group := []triggeredRun{head}
	rest := q[:0:0]
	for _, item := range q[1:] {
		if item.taskID == head.taskID && item.agentKey == head.agentKey && shareableTrigger(item) &&
			(len(item.deliveryIDs) > 0) == (len(head.deliveryIDs) > 0) &&
			item.targetGate == head.targetGate && item.taskDesc == head.taskDesc && item.taskGoal == head.taskGoal {
			group = append(group, item)
		} else {
			rest = append(rest, item)
		}
	}
	s.triggerQ[agentKey] = rest
	return mergeTriggeredRuns(group)
}

// taskContextHeader renders a task's description/goal once. Same-task fires share
// this block, so the scheduler no longer repeats it per event (a long task goal
// times N fires was the dominant bloat). Returns "" for interval/none triggers
// (taskID==0, no task context). desc/goal are truncated to keep even a single copy
// bounded.
func taskContextHeader(taskID int64, desc, goal string) string {
	if desc == "" && goal == "" {
		// No task context to show (interval/none fire, or a merged run that already
		// embedded its per-task headers and cleared these fields).
		return ""
	}
	if goal != "" {
		return fmt.Sprintf("[Task #%d %s (goal: %s)]", taskID, trunc(desc, 200), trunc(goal, 500))
	}
	return fmt.Sprintf("[Task #%d %s]", taskID, trunc(desc, 200))
}

// finalTriggerMessage renders the message actually sent to the agent for a single
// (non-merged) fire: the task-context header (written once) followed by the event
// body. Merged runs embed their per-task headers inline and clear taskDesc/taskGoal,
// so this returns their message unchanged.
func finalTriggerMessage(item triggeredRun) string {
	if h := taskContextHeader(item.taskID, item.taskDesc, item.taskGoal); h != "" {
		return h + "\n" + item.message
	}
	return item.message
}

// mergeTriggeredRuns folds several same-task event fires into one run: the shared
// task-context header written ONCE, then each fire's event body, so the agent handles
// the task's burst in a single conversation without repeating the (possibly long)
// task description/goal per event.
func mergeTriggeredRuns(items []triggeredRun) triggeredRun {
	if len(items) == 1 {
		return items[0]
	}
	first := items[0]
	var deliveryIDs []int64
	for _, it := range items {
		deliveryIDs = append(deliveryIDs, it.deliveryIDs...)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[This conversation merges task #%d's %d trigger events; handle them together]\n", first.taskID, len(items))
	if h := taskContextHeader(first.taskID, first.taskDesc, first.taskGoal); h != "" {
		fmt.Fprintf(&b, "%s\n", h) // same task → task context appears once
	}
	for i, it := range items {
		fmt.Fprintf(&b, "\n── trigger %d ──\n%s\n", i+1, it.message)
	}
	return triggeredRun{
		agentKey:      first.agentKey,
		deliveryIDs:   deliveryIDs,
		title:         fmt.Sprintf("Merged triggers · task#%d · %d items", first.taskID, len(items)),
		message:       b.String(),
		taskID:        first.taskID,
		mergeable:     true,
		sourceTaskIDs: triggerSourceTasks(items),
		targetGate:    anyTriggerGated(items),
		// taskDesc/taskGoal left empty: header already embedded above.
	}
}

// triggerSourceTasks returns the deduped, first-seen-ordered tasks whose events
// fired one (possibly merged) run.
func triggerSourceTasks(items []triggeredRun) []int64 {
	var out []int64
	seen := map[int64]bool{}
	for _, it := range items {
		for _, id := range it.sourceTaskIDs {
			if id > 0 && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// anyTriggerGated reports whether any fire of a merged run came from a gated task.
func anyTriggerGated(items []triggeredRun) bool {
	for _, it := range items {
		if it.targetGate {
			return true
		}
	}
	return false
}

// runTriggeredRun creates the conversation for one queued fire, records the human
// turn, and runs it synchronously (blocks until the run ends). recover keeps a
// panic from killing the drain loop and wedging the agent's queue.
func (s *Server) runTriggeredRun(item triggeredRun) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[trigger] run for %s panicked: %v", item.agentKey, r)
		}
	}()
	pg := s.m.pg
	msg := finalTriggerMessage(item)
	var c *db.Conversation
	var err error
	if len(item.deliveryIDs) > 0 {
		if s.ctx == nil || s.ctx.Err() != nil || s.chatAgentRef() == nil {
			s.finishTrigger(item, "failed", "runtime_unavailable", 0)
			return
		}
		c, err = pg.RecordTriggerInput(s.ctx, db.TriggerInput{
			DeliveryIDs: item.deliveryIDs, AgentKey: item.agentKey, TaskID: item.taskID, FindingID: item.findingID,
			TargetGate: item.targetGate, FindingContext: item.findingContextKey, Title: firstLine(item.title, 60),
			Summary: firstLine(msg, 200), Message: msg,
		})
		if errors.Is(err, db.ErrTriggerInputConflict) {
			s.finishTrigger(item, "skipped", "subscription_or_source_changed", 0)
			return
		}
		if err != nil {
			// A late error may be a lost commit acknowledgement. The
			// guarded transition cannot replace a durable input receipt.
			s.finishTrigger(item, "failed", "input_not_recorded", 0)
			return
		}
	} else {
		// Unscheduled handoffs do not carry scheduler receipt IDs.
		if item.findingID > 0 {
			c, err = pg.CreateFindingConversation(item.agentKey, firstLine(item.title, 60), nil, item.targetGate, item.findingID, item.findingContextKey)
		} else {
			c, err = pg.CreateConversationGated(item.agentKey, firstLine(item.title, 60), nil, item.targetGate)
		}
		if err != nil {
			log.Printf("[trigger] conversation creation failed for %s", item.agentKey)
			return
		}
		if _, err := pg.AppendConvActivity(c.ID, db.Activity{Worker: item.agentKey, Kind: "user", Summary: firstLine(msg, 200), Detail: msg}); err != nil {
			log.Printf("[trigger] conversation input unavailable")
			return
		}
	}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	s.chatBusy[busyKey] = true
	s.chatMu.Unlock()
	s.runConversationSync(c, msg, busyKey, item.sourceTaskIDs)
}

// firstLine returns a single-line, length-capped preview (shared with summaries).
func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}
