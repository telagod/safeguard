package server

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"crypto/rand"
	"encoding/hex"
	"os"
	"time"

	"github.com/telagod/safeguard/next/agents"
	"github.com/telagod/safeguard/next/store"
)

// --- Group chats ---

type groupView struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	BotIDs    []string `json:"bot_ids"`
	LastText  string   `json:"last_text,omitempty"`
	UpdatedAt string   `json:"updated_at"`
}

func (s *Server) listGroupViews(ctx context.Context) ([]groupView, error) {
	chats, members, err := s.Store.ListGroupChatsWithMembers(ctx)
	if err != nil {
		return nil, err
	}
	chatIDs := make([]string, 0, len(chats))
	for _, c := range chats {
		chatIDs = append(chatIDs, c.ID)
	}
	lastTexts, _ := s.Store.LastTextsByChatBatch(ctx, chatIDs)
	out := make([]groupView, 0, len(chats))
	for _, c := range chats {
		ids := members[c.ID]
		if ids == nil {
			ids = []string{}
		}
		out = append(out, groupView{
			ID: c.ID, Kind: c.Kind, Title: c.Title, BotIDs: ids,
			LastText: lastTexts[c.ID], UpdatedAt: c.LastActivityAt.Format(time.RFC3339),
		})
	}
	return out, nil
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	out, err := s.listGroupViews(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": out})
}

// handleChatBootstrap returns the chat page's initial sidebar payload (bots,
// groups, chief_id) in one fast request with batched count/preview queries.
func (s *Server) handleChatBootstrap(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	lite := r.URL.Query().Get("lite") == "1"
	_ = lite
	var (
		bots    []agents.BotInfo
		chiefID string
		err     error
	)
	if s.Agents != nil {
		bots, chiefID, err = s.Agents.ListBotsInfoLite(r.Context())
	} else {
		bots, err = nil, nil
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if bots == nil {
		bots = []agents.BotInfo{}
	}
	groups, err := s.listGroupViews(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"bots": bots, "groups": groups, "chief_id": chiefID})
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var body struct {
		Title      string   `json:"title"`
		BotIDs     []string `json:"bot_ids"`
		EnsureBots []string `json:"ensure_roles"` // optional role templates to auto-create before joining
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	existing, err := s.Store.ListBots(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	haveRole := map[string]bool{}
	for _, b := range existing {
		if b.Enabled {
			haveRole[b.RoleTemplate] = true
		}
	}
	botIDs := append([]string{}, body.BotIDs...)
	// Auto-create default expert Bots requested by the user so they can be added to the group immediately.
	for _, role := range body.EnsureBots {
		role = strings.TrimSpace(role)
		if role == "" || haveRole[role] {
			continue
		}
		t, ok := store.BotTemplateByName(role)
		if !ok || role == "chief" {
			continue
		}
		name := role
		existsName := false
		for _, eb := range existing {
			if strings.EqualFold(eb.Name, name) {
				existsName = true
				break
			}
		}
		if existsName {
			name = fmt.Sprintf("%s_%s", role, strings.ToLower(newShortSuffix()))
		}
		nb, err := s.Agents.CreateBotForOperator(r.Context(), agents.CreateBotInput{
			Name: name, Title: t.Title, RoleTemplate: t.RoleTemplate, Soul: t.Soul,
		})
		if err == nil && nb != nil {
			botIDs = append(botIDs, nb.ID)
			haveRole[role] = true
		}
	}
	_ = haveRole
	// Always include Chief if group has no members yet (so it can coordinate).
	if len(botIDs) == 0 {
		if chief, err := s.Agents.EnsureChiefBot(r.Context()); err == nil && chief != nil {
			botIDs = []string{chief.ID}
		}
	}
	c, err := s.Store.CreateGroupChat(r.Context(), body.Title, botIDs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "group.create", c.ID, c.Title)
	writeJSON(w, 201, c)
}

func (s *Server) handleAddGroupMember(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	gid := r.PathValue("id")
	c, err := s.Store.GetChat(r.Context(), gid)
	if err != nil || c.Kind != "group" {
		writeErr(w, 404, "group chat not found")
		return
	}
	var body struct {
		BotID string `json:"bot_id"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.BotID) == "" {
		writeErr(w, 400, "bot_id is required")
		return
	}
	if _, err := s.Store.GetBot(r.Context(), body.BotID); err != nil {
		writeErr(w, 404, "bot not found")
		return
	}
	if err := s.Store.AddGroupMember(r.Context(), gid, body.BotID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleRemoveGroupMember(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.RemoveGroupMember(r.Context(), r.PathValue("id"), r.PathValue("bot_id")); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleSendGroupMessage(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	gid := r.PathValue("id")
	var body struct {
		Text        string                 `json:"text"`
		BotID       string                 `json:"bot_id"`
		RunIDs      []string               `json:"run_ids"`
		Attachments []agents.AttachmentRef `json:"attachments"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	c, err := s.Store.GetChat(r.Context(), gid)
	if err != nil || c.Kind != "group" {
		writeErr(w, 404, "group chat not found")
		return
	}
	cid, turnID, err := s.Agents.SendGroupOperatorHTTP(r.Context(), c, body.Text, body.BotID, body.RunIDs, body.Attachments)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"chat_id": cid, "turn_id": turnID, "status": "accepted"})
}

func ensureDirPrivate(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

func writeFilePrivate(path string, data []byte) error {
	return os.WriteFile(path, data, 0o644)
}

func isTextLikeUpload(ext, mt string, data []byte) bool {
	ext = strings.ToLower(ext)
	switch ext {
	case ".txt", ".md", ".json", ".jsonl", ".csv", ".log", ".html", ".htm", ".xml", ".yaml", ".yml", ".http", ".har", ".py", ".js", ".ts", ".go", ".sh", ".sql", ".conf", ".cfg", ".ini", ".pem":
		return true
	}
	if strings.HasPrefix(strings.ToLower(mt), "text/") {
		return true
	}
	// Heuristic: no NUL bytes in first 4KB means text.
	limit := len(data)
	if limit > 4096 {
		limit = 4096
	}
	for i := 0; i < limit; i++ {
		if data[i] == 0 {
			return false
		}
	}
	return true
}

// --- File & image uploads ---

func (s *Server) handleUploadChatAttachments(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	if s.Manager == nil {
		writeErr(w, 503, "manager unavailable")
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "multipart form required (max 32MB)")
		return
	}
	dir := filepath.Join(s.Manager.DataDir(), "uploads")
	if err := ensureDirPrivate(dir); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := []agents.AttachmentRef{}
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}
	for _, fh := range files {
		if len(out) >= 10 {
			break
		}
		if fh.Size > 20<<20 {
			continue
		}
		f, err := fh.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, 20<<20))
		_ = f.Close()
		if err != nil || len(data) == 0 {
			continue
		}
		ext := strings.ToLower(filepath.Ext(fh.Filename))
		if ext == "" {
			ext = ".bin"
		}
		buf := make([]byte, 6)
		_, _ = rand.Read(buf)
		storedName := fmt.Sprintf("up-%x-%s%s", time.Now().UnixMilli(), hex.EncodeToString(buf), ext)
		fullPath := filepath.Join(dir, storedName)
		if err := writeFilePrivate(fullPath, data); err != nil {
			continue
		}
		mt := fh.Header.Get("Content-Type")
		if mt == "" {
			mt = mime.TypeByExtension(ext)
		}
		isImage := strings.HasPrefix(strings.ToLower(mt), "image/") || ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif"
		ref := agents.AttachmentRef{
			Name:    filepath.Base(fh.Filename),
			Mime:    mt,
			Size:    int64(len(data)),
			URL:     "/api/uploads/" + storedName,
			IsImage: isImage,
		}
		// Extract preview text for Bot context (OCR for images, raw snippet for text-like files).
		if isImage {
			ref.Text = agents.OCRImageFile(fullPath)
		} else if isTextLikeUpload(ext, mt, data) {
			maxN := len(data)
			if maxN > 24000 {
				maxN = 24000
			}
			ref.Text = string(data[:maxN])
		}
		out = append(out, ref)
	}
	writeJSON(w, 200, map[string]any{"items": out})
}

func (s *Server) handleServeUpload(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager unavailable")
		return
	}
	name := r.PathValue("name")
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		writeErr(w, 400, "invalid name")
		return
	}
	full := filepath.Join(s.Manager.DataDir(), "uploads", name)
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if mt == "" {
		mt = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mt)
	w.Header().Set("Content-Disposition", "inline; filename=\""+name+"\"")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, full)
}

// Extend handleBotSendMessage to support run_ids and attachments.
type richMessageBody struct {
	Text        string                 `json:"text"`
	ChatID      string                 `json:"chat_id"`
	RunIDs      []string               `json:"run_ids"`
	Attachments []agents.AttachmentRef `json:"attachments"`
}

func (s *Server) handleSendRichChatMessage(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgents(w) {
		return
	}
	var body richMessageBody
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	cid, turnID, err := s.Agents.SendRichBotMessage(r.Context(), r.PathValue("id"), body.ChatID, body.Text, body.RunIDs, body.Attachments)
	if err != nil {
		status := 400
		if strings.Contains(err.Error(), "required") || strings.Contains(err.Error(), "too long") {
			status = 400
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "chat.message", cid, truncRunesLocal(body.Text, 200))
	writeJSON(w, http.StatusAccepted, map[string]any{"turn_id": turnID, "chat_id": cid, "status": "accepted"})
}

func newShortSuffix() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
