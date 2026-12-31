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

func (s *Server) requireAgents(w http.ResponseWriter) bool {
	if s.Agents == nil {
		writeErr(w, http.StatusServiceUnavailable, "agent service is not enabled on this server")
		return false
	}
	return true
}

func (s *Server) requireFacade(w http.ResponseWriter) bool {
	if s.Facade == nil {
		writeErr(w, http.StatusServiceUnavailable, "facade is not enabled on this server")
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

// --- Chats (all Bot-owned; /api/chats without bot_id defaults to Chief Bot Home) ---

func (s *Server) handleListChats(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	chiefHomeID := mustHomeChat(s, r)
	botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	var (
		list []*store.Chat
		err  error
	)
	if botID != "" {
		list, err = s.Store.ListChatsByBot(r.Context(), botID)
	} else {
		list, err = s.Store.ListChats(r.Context(), queryInt(r, "limit", 100))
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": list, "home_chat_id": chiefHomeID})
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
		BotID string `json:"bot_id"`
	}
	_ = decodeJSON(r, &body)
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "新对话"
	}
	botID := strings.TrimSpace(body.BotID)
	if botID != "" {
		b, err := s.Store.GetBot(r.Context(), botID)
		if err != nil {
			writeErr(w, 404, "bot not found")
			return
		}
		botID = b.ID
	}
	c := &store.Chat{Kind: "chat", Title: truncRunesLocal(title, 120), BotID: botID}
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
	beforeID, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	afterID, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	msgs, hasMore, err := s.Store.ListChatMessagesPage(r.Context(), id, beforeID, afterID, queryInt(r, "limit", 30))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"chat": c, "messages": msgs, "has_more": hasMore})
}

func (s *Server) handleSendChatMessage(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	id := r.PathValue("id")
	var body struct {
		Text  string `json:"text"`
		BotID string `json:"bot_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	chatID, turnID, err := s.Agents.SendBotMessage(r.Context(), id, body.BotID, body.Text)
	if err != nil {
		status := 400
		if errors.Is(err, store.ErrNotFound) {
			status = 404
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "chat.message", chatID, truncRunesLocal(body.Text, 200))
	writeJSON(w, http.StatusAccepted, map[string]any{"turn_id": turnID, "chat_id": chatID, "status": "accepted"})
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
	s.Agents.ServeSSE(r.Context(), id, w, flusher.Flush)
}

func (s *Server) handleResetChat(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	nc, err := s.Agents.ResetChat(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "chat.reset", r.PathValue("id"), nc.ID)
	writeJSON(w, 200, nc)
}

// --- Items ---

func (s *Server) handleListItems(w http.ResponseWriter, r *http.Request) {
	if rawIDs := strings.TrimSpace(r.URL.Query().Get("ids")); rawIDs != "" {
		var nums []int64
		for _, part := range strings.Split(rawIDs, ",") {
			if n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(part, "#")), 10, 64); err == nil && n > 0 {
				nums = append(nums, n)
			}
		}
		items, err := s.Store.ListItemsByNumbers(r.Context(), nums)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if items == nil {
			items = []*store.Item{}
		}
		writeJSON(w, 200, map[string]any{"items": items})
		return
	}
	items, err := s.Store.ListItemsFiltered(r.Context(), r.URL.Query().Get("status"), r.URL.Query().Get("bot_id"), queryInt(r, "limit", 50))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleCreateItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var body struct {
		Title       string `json:"title"`
		DoneMeans   string `json:"done_means"`
		ChatID      string `json:"chat_id"`
		BotID       string `json:"bot_id"`
		Instruction string `json:"instruction"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.Title) == "" {
		writeErr(w, 400, "title is required")
		return
	}
	b, err := s.Agents.ResolveOwnerBot(r.Context(), body.BotID)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	chatID := body.ChatID
	if chatID == "" {
		if hc, herr := s.Agents.EnsureBotHomeChat(r.Context(), b); herr == nil {
			chatID = hc.ID
		}
	}
	it := &store.Item{
		ChatID: chatID, BotID: b.ID, OriginBot: b.ID,
		Title: truncRunesLocal(body.Title, 200), DoneMeans: body.DoneMeans,
		Kind: "goal", Status: store.ItemStatusInProgress, Origin: "operator",
	}
	if err := s.Store.CreateItem(r.Context(), it); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	ins := strings.TrimSpace(body.Instruction)
	if ins == "" {
		ins = fmt.Sprintf("接管目标 Item #%d（%s）。完成标准：%s。请推进执行。", it.Number, it.Title, it.DoneMeans)
	}
	_, _ = s.Agents.InstructBot(r.Context(), b.ID, s.actorOf(r), ins, nil)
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
		writeErr(w, 400, "status needs_you can only be set by bots or policy gates")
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

// --- Supervisor compatibility endpoints (mapped to Chief Bot) ---

type supervisorCompatStatus struct {
	State           string     `json:"state"`
	LastSummary     string     `json:"last_summary,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastTurnAt      *time.Time `json:"last_turn_at,omitempty"`
	TurnsTotal      int        `json:"turns_total"`
	PendingWakeups  int        `json:"pending_wakeups"`
	RecentDecisions []string   `json:"recent_decisions"`
	ChiefBotID      string     `json:"chief_bot_id"`
}

func (s *Server) handleGetSupervisor(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	chief, err := s.Agents.EnsureChiefBot(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := s.Agents.BotStatus(r.Context(), chief.ID)
	recent, _ := s.Store.ListRecentWakeups(r.Context(), 10)
	cs := supervisorCompatStatus{
		State: out.State, LastSummary: out.LastSummary, LastError: out.LastError, LastTurnAt: out.LastTurnAt,
		TurnsTotal: out.TurnsTotal, PendingWakeups: out.PendingWakeups, RecentDecisions: out.RecentDecisions, ChiefBotID: chief.ID,
	}
	writeJSON(w, 200, map[string]any{"supervisor": cs, "recent_wakeups": recent, "settings": s.Manager.Settings().Current(r.Context()).Agents})
}

func (s *Server) handleSupervisorInstruct(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var body struct {
		Text   string   `json:"text"`
		RunIDs []string `json:"run_ids"`
		BotID  string   `json:"bot_id"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.Text) == "" {
		writeErr(w, 400, "text is required")
		return
	}
	botID := strings.TrimSpace(body.BotID)
	if botID == "" {
		chief, err := s.Agents.EnsureChiefBot(r.Context())
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		botID = chief.ID
	}
	wk, err := s.Agents.InstructBot(r.Context(), botID, s.actorOf(r), body.Text, body.RunIDs)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"wakeup_id": wk.ID, "status": "queued"})
}

// --- Facade-routed run handlers ---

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
