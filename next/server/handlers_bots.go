package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/next/agents"
	"github.com/telagod/safeguard/next/store"
)

func (s *Server) handleListBots(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var (
		list    []agents.BotInfo
		chiefID string
		err     error
	)
	if r.URL.Query().Get("lite") == "1" {
		list, chiefID, err = s.Agents.ListBotsInfoLite(r.Context())
	} else {
		list, chiefID, err = s.Agents.ListBotsInfo(r.Context())
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": list, "chief_id": chiefID})
}

func (s *Server) handleListBotTemplates(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"items": store.BotTemplates()})
}

func (s *Server) handleCreateBot(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var in agents.CreateBotInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	b, err := s.Agents.CreateBotForOperator(r.Context(), in)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, s.Agents.BotInfo(r.Context(), b))
}

func (s *Server) handleGetBot(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	b, err := s.Store.GetBot(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	mems, _ := s.Store.ListMemories(r.Context(), "bot:"+b.ID, 100)
	items, _ := s.Store.ListItemsByBot(r.Context(), b.ID, 50)
	chats, _ := s.Store.ListChatsByBot(r.Context(), b.ID)
	myRuns, _ := s.Store.ListRunsByBot(r.Context(), b.ID, 100)
	if myRuns == nil {
		myRuns = []*store.Run{}
	}
	writeJSON(w, 200, map[string]any{
		"bot": s.Agents.BotInfo(r.Context(), b), "memories": mems, "items": items,
		"chats": chats, "runs": myRuns,
	})
}

func (s *Server) handleUpdateBot(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var in agents.UpdateBotInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	b, err := s.Agents.UpdateBot(r.Context(), r.PathValue("id"), in, s.actorOf(r))
	if err != nil {
		status := 400
		if errors.Is(err, store.ErrNotFound) {
			status = 404
		}
		writeErr(w, status, err.Error())
		return
	}
	if in.Enabled != nil && *in.Enabled {
		s.Agents.NotifyBotEnabled(b.ID)
	}
	writeJSON(w, 200, s.Agents.BotInfo(r.Context(), b))
}

func (s *Server) handleDeleteBot(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	if err := s.Agents.DeleteBot(r.Context(), r.PathValue("id"), s.actorOf(r)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleBotChats(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	b, err := s.Store.GetBot(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	hc, err := s.Agents.EnsureBotHomeChat(r.Context(), b)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	list, _ := s.Store.ListChatsByBot(r.Context(), b.ID)
	writeJSON(w, 200, map[string]any{"items": list, "home_chat_id": hc.ID})
}

func (s *Server) handleBotSendMessage(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	b, err := s.Store.GetBot(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	var body richMessageBody
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	chatID := strings.TrimSpace(body.ChatID)
	if chatID == "" {
		hc, herr := s.Agents.EnsureBotHomeChat(r.Context(), b)
		if herr != nil {
			writeErr(w, 500, herr.Error())
			return
		}
		chatID = hc.ID
	}
	cid, turnID, err := s.Agents.SendRichBotMessage(r.Context(), chatID, b.ID, body.Text, body.RunIDs, body.Attachments)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"turn_id": turnID, "chat_id": cid, "status": "accepted"})
}

func (s *Server) handleBotInstruct(w http.ResponseWriter, r *http.Request) {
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
	wk, err := s.Agents.InstructBot(r.Context(), r.PathValue("id"), s.actorOf(r), body.Text, body.RunIDs)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"wakeup_id": wk.ID, "status": "queued"})
}

func (s *Server) handleListBotMails(w http.ResponseWriter, r *http.Request) {
	b, err := s.Store.GetBot(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	list, _ := s.Store.ListBotMail(r.Context(), b.ID, queryInt(r, "limit", 50))
	writeJSON(w, 200, map[string]any{"items": list})
}

func (s *Server) handleListBotMemories(w http.ResponseWriter, r *http.Request) {
	b, err := s.Store.GetBot(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	list, _ := s.Store.ListMemories(r.Context(), "bot:"+b.ID, 200)
	writeJSON(w, 200, map[string]any{"items": list})
}

func (s *Server) handleAddBotMemory(w http.ResponseWriter, r *http.Request) {
	b, err := s.Store.GetBot(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	var body struct {
		Fact string `json:"fact"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	fact := strings.ReplaceAll(strings.TrimSpace(body.Fact), "\n", " ")
	if fact == "" || len([]rune(fact)) > 300 {
		writeErr(w, 400, "fact must be 1..300 chars")
		return
	}
	if store.LooksLikeSecret(fact) {
		writeErr(w, 400, "refusing to store secret-like material in memory")
		return
	}
	if err := s.Store.AddMemory(r.Context(), "bot:"+b.ID, fact, "operator"); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "bot.memory_add", b.ID, fact)
	writeJSON(w, 201, map[string]any{"ok": true})
}

func (s *Server) handleDeleteBotMemory(w http.ResponseWriter, r *http.Request) {
	b, err := s.Store.GetBot(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	mid, _ := strconv.ParseInt(r.PathValue("mid"), 10, 64)
	if mid <= 0 {
		writeErr(w, 400, "invalid memory id")
		return
	}
	if err := s.Store.DeleteMemory(r.Context(), "bot:"+b.ID, mid); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "bot.memory_del", b.ID, strconv.FormatInt(mid, 10))
	writeJSON(w, 200, map[string]any{"ok": true})
}
