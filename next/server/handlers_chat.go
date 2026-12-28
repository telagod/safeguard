package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/next/agents"
	"github.com/telagod/safeguard/next/auth"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/store"
)

// --- Helpers ---

func (s *Server) requireAgents(w http.ResponseWriter) bool {
	if s.Agents == nil {
		writeErr(w, http.StatusServiceUnavailable, "agent service is not enabled on this server")
		return false
	}
	return true
}

func (s *Server) requireFacade(w http.ResponseWriter) bool {
	if s.Facade == nil {
		writeErr(w, http.StatusServiceUnavailable, "supervisor facade is not enabled on this server")
		return false
	}
	return true
}

func (s *Server) actorOf(r *http.Request) string {
	if v := r.Context().Value(claimsKey{}); v != nil {
		if c, ok := v.(*auth.Claims); ok && c.Subject != "" {
			return c.Subject
		}
	}
	return "admin"
}

func queryInt(r *http.Request, key string, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// --- Chats ---

func (s *Server) handleListChats(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	if _, err := s.Agents.HomeChatID(r.Context()); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	list, err := s.Store.ListChats(r.Context(), queryInt(r, "limit", 50))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": list, "home_chat_id": mustHomeChat(s, r)})
}

func mustHomeChat(s *Server, r *http.Request) string {
	id, _ := s.Agents.HomeChatID(r.Context())
	return id
}

func (s *Server) handleCreateChat(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	_ = decodeJSON(r, &body)
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "新对话"
	}
	c := &store.Chat{Kind: "chat", Title: truncRunesLocal(title, 120)}
	if err := s.Store.CreateChat(r.Context(), c); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "chat.create", c.ID, c.Title)
	writeJSON(w, 201, c)
}

func truncRunesLocal(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (s *Server) handleGetChat(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	id := r.PathValue("id")
	c, err := s.Store.GetChat(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "chat not found")
		return
	}
	msgs, err := s.Store.ListChatMessages(r.Context(), id, int64(queryInt(r, "after", 0)), queryInt(r, "limit", 100))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"chat": c, "messages": msgs})
}

func (s *Server) handleSendChatMessage(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	id := r.PathValue("id")
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	turnID, err := s.Agents.Chat().SendMessage(r.Context(), id, body.Text)
	if err != nil {
		status := 400
		if errors.Is(err, store.ErrNotFound) {
			status = 404
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "chat.message", id, truncRunesLocal(body.Text, 200))
	writeJSON(w, http.StatusAccepted, map[string]any{"turn_id": turnID, "chat_id": id, "status": "accepted"})
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	id := r.PathValue("id")
	if _, err := s.Store.GetChat(r.Context(), id); err != nil {
		writeErr(w, 404, "chat not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	s.Agents.Chat().ServeSSE(r.Context(), id, w, flusher.Flush)
}

func (s *Server) handleResetChat(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	nc, err := s.Agents.Chat().ResetChat(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "chat.reset", r.PathValue("id"), nc.ID)
	writeJSON(w, 200, nc)
}

// --- Items ---

func (s *Server) handleListItems(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.ListItems(r.Context(), r.URL.Query().Get("status"), queryInt(r, "limit", 50))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleCreateItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title       string `json:"title"`
		DoneMeans   string `json:"done_means"`
		ChatID      string `json:"chat_id"`
		Instruction string `json:"instruction"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.Title) == "" {
		writeErr(w, 400, "title is required")
		return
	}
	chatID := body.ChatID
	if chatID == "" && s.Agents != nil {
		chatID, _ = s.Agents.HomeChatID(r.Context())
	}
	it := &store.Item{
		ChatID: chatID, Title: truncRunesLocal(body.Title, 200), DoneMeans: body.DoneMeans,
		Kind: "goal", Status: store.ItemStatusPlanned, Origin: "operator",
	}
	if err := s.Store.CreateItem(r.Context(), it); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if s.Agents != nil {
		ins := strings.TrimSpace(body.Instruction)
		if ins == "" {
			ins = fmt.Sprintf("接管目标 Item #%d（%s）。完成标准：%s。", it.Number, it.Title, it.DoneMeans)
		}
		_, _ = s.Agents.Supervisor().Instruct(r.Context(), s.actorOf(r), ins, nil)
	}
	s.audit(r, "item.create", it.ID, it.Title)
	writeJSON(w, 201, it)
}

func (s *Server) handleGetItem(w http.ResponseWriter, r *http.Request) {
	it, err := s.Store.GetItem(r.Context(), r.PathValue("n"))
	if err != nil {
		writeErr(w, 404, "item not found")
		return
	}
	events, _ := s.Store.ListItemEvents(r.Context(), it.ID, 50)
	writeJSON(w, 200, map[string]any{"item": it, "events": events})
}

func (s *Server) handleAnswerItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var body struct {
		Answer  string `json:"answer"`
		Approve *bool  `json:"approve"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	approve := true
	if body.Approve != nil {
		approve = *body.Approve
	} else {
		// Fallback text match for simple callers.
		ans := strings.TrimSpace(body.Answer)
		if strings.Contains(ans, "拒绝") || strings.Contains(ans, "否") || strings.EqualFold(ans, "no") {
			approve = false
		}
	}
	it, err := s.Agents.AnswerItem(r.Context(), s.actorOf(r), r.PathValue("n"), body.Answer, approve)
	if err != nil {
		status := 400
		if errors.Is(err, store.ErrNotFound) {
			status = 404
		}
		writeErr(w, status, err.Error())
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) handleSetItemStatus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.Status) == "" {
		writeErr(w, 400, "status is required")
		return
	}
	if body.Status == store.ItemStatusNeedsYou {
		writeErr(w, 400, "status needs_you can only be set by supervisor")
		return
	}
	it, err := s.Store.UpdateItem(r.Context(), r.PathValue("n"), body.Status, nil, body.Note, nil, s.actorOf(r))
	if err != nil {
		status := 400
		if errors.Is(err, store.ErrNotFound) {
			status = 404
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "item.status", it.ID, body.Status)
	writeJSON(w, 200, it)
}

// --- Supervisor ---

func (s *Server) handleGetSupervisor(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	out := s.Agents.Supervisor().Status(r.Context())
	recent, _ := s.Store.ListRecentWakeups(r.Context(), 10)
	writeJSON(w, 200, map[string]any{"supervisor": out, "recent_wakeups": recent, "settings": s.Manager.Settings().Current(r.Context()).Agents})
}

func (s *Server) handleSupervisorInstruct(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var body struct {
		Text   string   `json:"text"`
		RunIDs []string `json:"run_ids"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.Text) == "" {
		writeErr(w, 400, "text is required")
		return
	}
	wk, err := s.Agents.Supervisor().Instruct(r.Context(), s.actorOf(r), body.Text, body.RunIDs)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"wakeup_id": wk.ID, "status": "queued"})
}

// --- Facade-routed run handlers (replace direct Manager.Create/Stop/... calls) ---

func (s *Server) operatorCreateRun(w http.ResponseWriter, r *http.Request, in manager.CreateInput, auditAction string) {
	if !s.requireFacade(w) {
		return
	}
	_ = auditAction
	run, err := s.Facade.CreateRun(r.Context(), s.actorOf(r), in)
	if err != nil {
		var de *agents.DelegatedError
		if errors.As(err, &de) {
			writeJSON(w, http.StatusAccepted, map[string]any{"delegated": true, "wakeup_id": de.WakeupID, "message": de.Message})
			return
		}
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, run)
}

func (s *Server) handleSteerRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Text        string `json:"text"`
		Instruction string `json:"instruction"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	text := body.Text
	if strings.TrimSpace(text) == "" {
		text = body.Instruction
	}
	if !s.requireFacade(w) {
		return
	}
	if err := s.Facade.SteerRun(r.Context(), s.actorOf(r), id, text); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "run.steer", id, truncRunesLocal(text, 200))
	writeJSON(w, 200, map[string]any{"ok": true, "at": time.Now().UTC()})
}
