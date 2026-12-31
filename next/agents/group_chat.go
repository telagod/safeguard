package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/telagod/safeguard/next/store"
)

// AttachmentRef is stored in ChatMessage.Refs alongside runRefs and mentions.
type AttachmentRef struct {
	Name    string `json:"name"`
	Mime    string `json:"mime"`
	Size    int64  `json:"size"`
	URL     string `json:"url"`      // /api/uploads/<file> for browser display
	IsImage bool   `json:"is_image"` // rendered inline in chat bubbles
	Text    string `json:"text,omitempty"`
}

type chatMsgMeta struct {
	Runs        []string        `json:"runs,omitempty"`
	Attachments []AttachmentRef `json:"attachments,omitempty"`
}

func parseChatMsgMeta(raw json.RawMessage) chatMsgMeta {
	var m chatMsgMeta
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

// SendRichBotMessage persists an operator message (with run references and uploaded
// file/image attachments) and dispatches it in either a 1-on-1 chat or a group chat.
func (s *Service) SendRichBotMessage(ctx context.Context, chatID, botID, text string, runIDs []string, attachments []AttachmentRef) (string, string, error) {
	text = strings.TrimSpace(text)
	if text == "" && len(attachments) == 0 && len(runIDs) == 0 {
		return "", "", errors.New("message text or attachment is required")
	}
	if len([]rune(text)) > 20000 {
		return "", "", errors.New("message too long (max 20000 chars)")
	}

	// Resolve @botname at start of text (only for bot handles, never @任务 or bot titles).
	var explicitBot *store.Bot
	if botID != "" {
		explicitBot, _ = s.st.GetBot(ctx, botID)
	}

	// If chatID is empty, use bot's home chat.
	if chatID == "" {
		b := explicitBot
		if b == nil {
			b, _ = s.EnsureChiefBot(ctx)
		}
		hc, err := s.EnsureBotHomeChat(ctx, b)
		if err != nil {
			return "", "", err
		}
		chatID = hc.ID
	}

	ch, err := s.st.GetChat(ctx, chatID)
	if err != nil || ch.ClosedAt != nil {
		b := explicitBot
		if b == nil {
			b, _ = s.EnsureChiefBot(ctx)
		}
		hc, herr := s.EnsureBotHomeChat(ctx, b)
		if herr != nil {
			return "", "", herr
		}
		chatID = hc.ID
		ch = hc
	}

	turnID := fmt.Sprintf("ct-%d", time.Now().UnixNano())
	meta := chatMsgMeta{Runs: cleanRunIDs(runIDs), Attachments: attachments}

	if ch.Kind == "group" {
		return s.sendGroupOperatorMessage(ctx, ch, text, meta, explicitBot, turnID)
	}

	// 1-on-1 Bot chat: resolve who owns/receives this message.
	b := explicitBot
	cleanText := text
	if strings.HasPrefix(text, "@") {
		fields := strings.Fields(text)
		mention := strings.TrimPrefix(fields[0], "@")
		if cand, err := s.st.GetBot(ctx, mention); err == nil {
			b = cand
			if rest := strings.TrimSpace(strings.TrimPrefix(text, fields[0])); rest != "" {
				cleanText = rest
			}
		}
	}
	if b == nil {
		b, cleanText = s.ResolveChatBot(ctx, chatID, botID, text)
	}
	if b == nil {
		b, _ = s.EnsureChiefBot(ctx)
	}

	// Private conversation with Bot A stays in that chat only; if user explicitly addressed another bot
	// in the body via @mention, route to that bot's own home chat (original UX).
	if b.ID != ch.BotID {
		hc, herr := s.EnsureBotHomeChat(ctx, b)
		if herr == nil {
			chatID = hc.ID
		}
	}

	userMsg, err := s.st.AppendChatMessageRefs(ctx, chatID, turnID, b.ID, "user", "operator", cleanText, meta)
	if err != nil {
		return "", "", err
	}
	s.publishChatEvent(chatID, map[string]any{"type": "chat_message", "message": userMsg, "turn_id": turnID, "bot_id": b.ID})
	_ = s.st.TouchChat(ctx, chatID)

	rt := s.Runtime(b.ID)
	go rt.runRichChatTurnAsync(b.ID, chatID, turnID, cleanText, meta, "", 0)
	return chatID, turnID, nil
}

func cleanRunIDs(ids []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || len(out) >= 10 {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// --- Group chat orchestration ---

func (s *Service) sendGroupOperatorMessage(ctx context.Context, ch *store.Chat, text string, meta chatMsgMeta, explicitBot *store.Bot, turnID string) (string, string, error) {
	userMsg, err := s.st.AppendChatMessageRefs(ctx, ch.ID, turnID, "", "user", "operator", text, meta)
	if err != nil {
		return "", "", err
	}
	s.publishChatEvent(ch.ID, map[string]any{"type": "chat_message", "message": userMsg, "turn_id": turnID})
	_ = s.st.TouchChat(ctx, ch.ID)

	memberIDs, err := s.st.GroupMemberIDs(ctx, ch.ID)
	if err != nil || len(memberIDs) == 0 {
		chief, cerr := s.EnsureChiefBot(ctx)
		if cerr != nil {
			return ch.ID, turnID, cerr
		}
		_ = s.st.AddGroupMember(ctx, ch.ID, chief.ID)
		memberIDs = []string{chief.ID}
	}

	members := make([]*store.Bot, 0, len(memberIDs))
	for _, mid := range memberIDs {
		if b, err := s.st.GetBot(ctx, mid); err == nil && b.Enabled {
			members = append(members, b)
		}
	}
	if len(members) == 0 {
		s.postBotMessageToGroup(ctx, ch.ID, "群里暂时没有启用状态的 Bot 成员，请在右上角「群成员」里拉入 Bot。")
		return ch.ID, turnID, nil
	}

	// Routing in group:
	// 1. explicit Bot from API body (only when it's in this group)
	// 2. @botname or bot display title mentioned in text -> those bots (in mention order)
	// 3. otherwise Chief if in group, else first member
	selected := []string{}
	if explicitBot != nil {
		for _, m := range members {
			if m.ID == explicitBot.ID {
				selected = append(selected, m.ID)
			}
		}
	}
	if len(selected) == 0 {
		lowerText := strings.ToLower(text)
		type hit struct {
			id  string
			pos int
		}
		hits := []hit{}
		for _, m := range members {
			p := -1
			if idx := strings.Index(lowerText, "@"+strings.ToLower(m.Name)); idx >= 0 {
				p = idx
			}
			if m.Title != "" {
				if idx := strings.Index(lowerText, strings.ToLower(m.Title)); idx >= 0 && (p < 0 || idx < p) {
					p = idx
				}
			}
			if p >= 0 {
				hits = append(hits, hit{m.ID, p})
			}
		}
		// Dedup preserve order
		seen := map[string]bool{}
		for i := 0; i < len(hits); i++ {
			for j := i + 1; j < len(hits); j++ {
				if hits[j].pos < hits[i].pos {
					hits[i], hits[j] = hits[j], hits[i]
				}
			}
		}
		for _, h := range hits {
			if !seen[h.id] {
				seen[h.id] = true
				selected = append(selected, h.id)
			}
		}
	}
	if len(selected) == 0 {
		chiefID := ""
		for _, m := range members {
			if m.IsChief {
				chiefID = m.ID
			}
		}
		if chiefID != "" {
			selected = []string{chiefID}
		} else {
			selected = []string{members[0].ID}
		}
	}

	go s.runGroupRound(ch.ID, selected, text, meta, turnID, 0)
	return ch.ID, turnID, nil
}

func (s *Service) runGroupRound(chatID string, speakerIDs []string, operatorText string, meta chatMsgMeta, rootTurnID string, depth int) {
	if depth > 2 {
		return
	}
	for i, bid := range speakerIDs {
		s.Runtime(bid).preemptBackgroundTurn()
		b, err := s.st.GetBot(context.Background(), bid)
		if err != nil || !b.Enabled {
			continue
		}
		turnID := fmt.Sprintf("%s-g%d-%d", rootTurnID, depth, i)
		s.publishChatEvent(chatID, map[string]any{"type": "turn_start", "turn_id": turnID, "bot_id": b.ID})
		_ = s.st.SetBotRuntimeState(context.Background(), b.ID, "thinking", "", "", false)

		groupPrompt := s.buildGroupTurnPrompt(context.Background(), b, chatID, operatorText, meta, depth, i > 0)
		rt := s.Runtime(b.ID)

		// Serialize with this Bot's wakeup turns so two LLM turns never race on the same runtime/session state.
		rt.mu.Lock()
		var reply string
		var lastErr error
		for attempt := 0; attempt < 2; attempt++ {
			if attempt > 0 {
				time.Sleep(2 * time.Second)
			}
			reply, _, lastErr = rt.executeTurn(context.Background(), b, chatID, s.botSessionPath(b, chatID), groupPrompt, "", "group:"+b.ID, turnID, true)
			if lastErr == nil {
				break
			}
		}
		rt.mu.Unlock()
		if lastErr != nil {
			errMsg := fmt.Sprintf("（%s 本轮处理出错：%s）", b.Title, truncRunes(lastErr.Error(), 200))
			s.postBotMessageToGroup(context.Background(), chatID, errMsg)
			s.publishChatEvent(chatID, map[string]any{"type": "chat_error", "turn_id": turnID, "bot_id": b.ID, "silent": true, "error": lastErr.Error()})
			_ = s.st.SetBotRuntimeState(context.Background(), b.ID, "idle", "", lastErr.Error(), false)
			continue
		}
		reply = strings.TrimSpace(reply)
		_ = s.st.SetBotRuntimeState(context.Background(), b.ID, "idle", truncRunes(reply, 500), "", true)
		if reply == "" || strings.EqualFold(reply, "NO_REPLY") {
			s.publishChatEvent(chatID, map[string]any{"type": "chat_error", "turn_id": turnID, "bot_id": b.ID, "silent": true, "error": "no_reply"})
			continue
		}
		s.publishGroupMessage(context.Background(), b, chatID, turnID, reply, nil)

		if depth < 2 && depth == 0 && i == len(speakerIDs)-1 {
			followers := s.parseGroupFollowupMentions(context.Background(), chatID, b.ID, reply)
			if len(followers) > 0 {
				go s.runGroupRound(chatID, followers, reply, meta, rootTurnID, depth+1)
			}
		}
	}
}

func (s *Service) parseGroupFollowupMentions(ctx context.Context, chatID, selfID, reply string) []string {
	memberIDs, err := s.st.GroupMemberIDs(ctx, chatID)
	if err != nil {
		return nil
	}
	seen := map[string]bool{selfID: true}
	out := []string{}
	for _, mid := range memberIDs {
		if seen[mid] {
			continue
		}
		mb, err := s.st.GetBot(ctx, mid)
		if err != nil || !mb.Enabled {
			continue
		}
		pat := regexp.MustCompile(`(?i)@` + regexp.QuoteMeta(mb.Name) + `\b`)
		if pat.MatchString(reply) {
			seen[mid] = true
			out = append(out, mid)
		}
	}
	return out
}

func (s *Service) buildGroupTurnPrompt(ctx context.Context, self *store.Bot, chatID, operatorText string, meta chatMsgMeta, depth int, isFollowup bool) string {
	ch, _ := s.st.GetChat(ctx, chatID)
	memberIDs, _ := s.st.GroupMemberIDs(ctx, chatID)
	roster := []string{}
	for _, mid := range memberIDs {
		if mb, err := s.st.GetBot(ctx, mid); err == nil {
			roster = append(roster, fmt.Sprintf("%s（@%s，%s）", mb.Title, mb.Name, mb.RoleTemplate))
		}
	}
	msgs, _ := s.st.ListChatMessages(ctx, chatID, 0, 500)
	// Take the most recent 30 messages for group context.
	if len(msgs) > 30 {
		msgs = msgs[len(msgs)-30:]
	}
	var history strings.Builder
	for _, m := range msgs {
		speaker := "主人（操作者）"
		if m.Author != "operator" && m.BotID != "" {
			if mb, err := s.st.GetBot(ctx, m.BotID); err == nil {
				speaker = mb.Title + "（@" + mb.Name + "）"
			}
		}
		if m.Text != "" {
			history.WriteString(speaker + ": " + truncRunes(m.Text, 1200) + "\n")
		}
		for _, a := range parseChatMsgMeta(m.Refs).Attachments {
			history.WriteString(fmt.Sprintf("[附件：%s，可用 read_chat_attachment 工具按文件名读取内容]\n", a.Name))
		}
	}

	groupTitle := ""
	if ch != nil {
		groupTitle = ch.Title
	}
	b := &strings.Builder{}
	b.WriteString(fmt.Sprintf("你正在群聊「%s」中与其他 Bot 和主人一起讨论。\n群成员：%s\n", groupTitle, strings.Join(roster, "、")))
	b.WriteString("群聊规则：直接以你的身份发表专业意见或汇报，不要复述聊天历史；控制在简明要点内；如果需要其他成员接话处理，在回复中写 @其英文name（如 @recon）即可触发它；如果无需补充可只输出 NO_REPLY。\n\n")
	b.WriteString("【群聊最近对话记录（数据）】\n" + nonceEnvelopeStr(history.String()) + "\n\n")
	if isFollowup {
		b.WriteString("【刚才你的同伴消息 / 需要你接话的内容】\n" + nonceEnvelopeStr(operatorText) + "\n")
	} else {
		b.WriteString("【主人刚在群里说】\n" + nonceEnvelopeStr(operatorText) + "\n")
	}
	b.WriteString("\n" + s.buildMentionedRunsContext(ctx, meta.Runs))
	return b.String()
}

func nonceEnvelopeStr(s string) string {
	enc, _ := json.Marshal(map[string]string{"data": s})
	return string(enc)
}

func (s *Service) postBotMessageToGroup(ctx context.Context, chatID, text string) {
	msg, err := s.st.AppendChatMessageRefs(ctx, chatID, "", "", "assistant", "bot", text, nil)
	if err != nil || msg == nil {
		return
	}
	s.publishChatEvent(chatID, map[string]any{"type": "chat_message", "message": msg})
}

func (s *Service) publishGroupMessage(ctx context.Context, b *store.Bot, chatID, turnID, text string, extraRefs any) {
	var refs any
	if extraRefs != nil {
		refs = extraRefs
	}
	msg, err := s.st.AppendChatMessageRefs(ctx, chatID, turnID, b.ID, "assistant", "bot", text, refs)
	if err != nil {
		return
	}
	s.publishChatEvent(chatID, map[string]any{"type": "chat_message", "message": msg, "turn_id": turnID, "bot_id": b.ID})
	_ = s.st.TouchChat(ctx, chatID)
	_ = s.st.SetBotRuntimeState(context.Background(), b.ID, "idle", truncRunes(text, 500), "", true)
}

// runRichChatTurnAsync mirrors runChatTurnAsync but carries run refs + attachment metadata context.
func (rt *BotRuntime) runRichChatTurnAsync(botID, chatID, turnID, text string, meta chatMsgMeta, groupExtra string, depth int) {
	botCtx := rt.svc.ctx
	h := rt.svc.chatStateFor(chatID)
	h.turnMu.Lock()
	defer h.turnMu.Unlock()

	rt.preemptBackgroundTurn()
	rt.mu.Lock()
	defer rt.mu.Unlock()

	b, err := rt.svc.st.GetBot(botCtx, botID)
	if err != nil {
		return
	}
	if !b.Enabled {
		rt.svc.postBotMessage(b.ID, chatID, "该 Bot 当前已暂停（disabled）。可在 Bot 设置中重新启用后再对话。")
		return
	}
	_ = rt.svc.st.SetBotRuntimeState(botCtx, b.ID, "thinking", "", "", false)
	defer func() { _ = rt.svc.st.SetBotState(context.Background(), b.ID, "idle") }()

	rt.svc.publishChatEvent(chatID, map[string]any{"type": "turn_start", "turn_id": turnID, "bot_id": b.ID})
	dyn := rt.buildDynamicContext(botCtx, b) + "\n\n" + rt.svc.buildMentionedRunsContext(botCtx, meta.Runs) + rt.svc.buildAttachmentsContext(botCtx, chatID, meta.Attachments) + groupExtra

	var reply string
	var tools []map[string]any
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
		}
		reply, tools, lastErr = rt.executeTurn(botCtx, b, chatID, rt.svc.botSessionPath(b, chatID), text+"\n\n"+rt.svc.buildMentionedRunsContext(botCtx, meta.Runs)+rt.svc.buildAttachmentsContext(botCtx, chatID, meta.Attachments)+groupExtra, dyn, "chat:"+b.ID, turnID, true)
		if lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		rt.svc.publishChatEvent(chatID, map[string]any{"type": "chat_error", "turn_id": turnID, "bot_id": b.ID, "error": lastErr.Error()})
		_ = rt.svc.st.SetBotRuntimeState(context.Background(), b.ID, "idle", "", lastErr.Error(), false)
		return
	}
	reply = strings.TrimSpace(reply)
	_ = rt.svc.st.SetBotRuntimeState(context.Background(), b.ID, "idle", truncRunes(reply, 500), "", true)
	if reply == "" || strings.EqualFold(reply, "NO_REPLY") {
		rt.svc.publishChatEvent(chatID, map[string]any{"type": "chat_error", "turn_id": turnID, "bot_id": b.ID, "silent": true, "error": "no_reply"})
		return
	}
	toolJSON, _ := json.Marshal(tools)
	am := &store.ChatMessage{ChatID: chatID, BotID: b.ID, TurnID: turnID, Role: "assistant", Author: "bot", Text: reply, ToolCalls: toolJSON}
	_ = rt.svc.st.AppendChatMessage(context.Background(), am)
	rt.svc.publishChatEvent(chatID, map[string]any{"type": "chat_message", "message": am, "turn_id": turnID, "bot_id": b.ID})
}

func (s *Service) buildMentionedRunsContext(ctx context.Context, runIDs []string) string {
	if len(runIDs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n\n【主人通过 @任务 明确引用的具体任务详情（重点针对这些任务回答/操作）】\n")
	for _, rid := range cleanRunIDs(runIDs) {
		r, err := s.st.GetRun(ctx, rid)
		if err != nil {
			sb.WriteString(fmt.Sprintf("- 任务 %s：未找到记录\n", rid))
			continue
		}
		loot, _ := s.st.QueryLoot(ctx, store.LootFilter{Verdict: "verified", Q: r.Target, Limit: 5})
		b, _ := json.Marshal(map[string]any{
			"run":                                 runSummaryMap(r),
			"scope":                               map[string]any{"domains": r.ScopeDomains, "cidrs": r.ScopeCIDRs, "allow_public_egress": r.AllowPublicEgress},
			"recent_verified_findings_for_target": loot,
		})
		sb.WriteString(string(b) + "\n")
	}
	return sb.String()
}

// buildAttachmentsContext describes attached files (and inline text content for small text files).
func (s *Service) buildAttachmentsContext(ctx context.Context, chatID string, atts []AttachmentRef) string {
	if len(atts) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n\n【主人刚上传的附件】（图片已自动 OCR 提取文字如下；大文件/原始文件可调用 read_chat_attachment 工具按 file_url 或文件名读取）\n")
	for _, a := range atts {
		if a.IsImage {
			sb.WriteString(fmt.Sprintf("- 图片文件：%s（类型 %s，%d 字节），file_url=%s\n", a.Name, a.Mime, a.Size, a.URL))
			if a.Text != "" {
				sb.WriteString("  图片 OCR 文字内容（供参考，可能包含噪声）：\n" + nonceEnvelopeStr(truncRunes(a.Text, 4000)) + "\n")
			}
		} else {
			sb.WriteString(fmt.Sprintf("- 文本/文件附件：%s（%d 字节），file_url=%s\n", a.Name, a.Size, a.URL))
			if a.Text != "" {
				sb.WriteString("  内容预览：\n" + nonceEnvelopeStr(truncRunes(a.Text, 6000)) + "\n")
			}
		}
	}
	return sb.String()
}

// OCRImageFile runs tesseract (if installed in the container) on an uploaded image and returns extracted text.
func OCRImageFile(filePath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tesseract", filePath, "stdout", "-l", "chi_sim+eng")
	out, err := cmd.Output()
	if err != nil {
		// Fallback to eng-only if chi_sim is missing.
		cmd2 := exec.CommandContext(ctx, "tesseract", filePath, "stdout", "-l", "eng")
		out2, err2 := cmd2.Output()
		if err2 != nil {
			return ""
		}
		return strings.TrimSpace(string(out2))
	}
	return strings.TrimSpace(string(out))
}

// ReadAttachmentFromDisk returns file bytes (and text preview) for a stored upload filename.
func (s *Service) ReadUploadedFile(name string) ([]byte, string, error) {
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return nil, "", errors.New("invalid file name")
	}
	dir := filepath.Join(s.cfg.DataDir, "uploads")
	full := filepath.Join(dir, name)
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, "", err
	}
	return data, full, nil
}

// SendGroupOperatorHTTP is the HTTP entry point for posting a message into a group chat.
func (s *Service) SendGroupOperatorHTTP(ctx context.Context, ch *store.Chat, text string, botID string, runIDs []string, attachments []AttachmentRef) (string, string, error) {
	var explicitBot *store.Bot
	if botID != "" {
		explicitBot, _ = s.st.GetBot(ctx, botID)
	}
	turnID := fmt.Sprintf("ct-%d", time.Now().UnixNano())
	meta := chatMsgMeta{Runs: cleanRunIDs(runIDs), Attachments: attachments}
	return s.sendGroupOperatorMessage(ctx, ch, strings.TrimSpace(text), meta, explicitBot, turnID)
}

// RecoverUnansweredChats resumes recent chats whose latest persisted message is from the
// operator without a following bot reply (e.g. container restarted mid-turn).
func (s *Service) RecoverUnansweredChats(ctx context.Context) int {
	cutoff := time.Now().Add(-2 * time.Hour)
	chats, err := s.st.ListChats(ctx, 100)
	if err != nil {
		return 0
	}
	groups, _, _ := s.st.ListGroupChatsWithMembers(ctx)
	groupSet := map[string]bool{}
	for _, g := range groups {
		groupSet[g.ID] = true
	}
	recovered := 0
	for _, c := range chats {
		if c.LastActivityAt.Before(cutoff) {
			continue
		}
		msgs, err := s.st.ListChatMessages(ctx, c.ID, 0, 500)
		if err != nil || len(msgs) == 0 {
			continue
		}
		lastBotIdx := -1
		for i, m := range msgs {
			if m.Author != "operator" {
				lastBotIdx = i
			}
		}
		if lastBotIdx == len(msgs)-1 {
			continue
		}
		lastUserIdx := -1
		for i := len(msgs) - 1; i > lastBotIdx; i-- {
			if msgs[i].Author == "operator" {
				lastUserIdx = i
				break
			}
		}
		if lastUserIdx < 0 {
			continue
		}
		if time.Since(msgs[lastUserIdx].CreatedAt) < 8*time.Second {
			continue
		}
		um := msgs[lastUserIdx]
		recoveryNote := "\n\n（系统恢复提示：主人刚才的这条消息因服务重启/中断尚未收到完整回复，请直接继续处理并给出明确答复。）"
		if groupSet[c.ID] || c.Kind == "group" {
			meta := parseChatMsgMeta(um.Refs)
			memberIDs, _ := s.st.GroupMemberIDs(ctx, c.ID)
			sel := s.pickGroupResponders(ctx, memberIDs, um.Text, nil)
			if len(sel) > 0 {
				go s.runGroupRound(c.ID, sel, um.Text+recoveryNote, meta, fmt.Sprintf("rec-%d", time.Now().UnixNano()), 0)
				recovered++
			}
		} else if c.BotID != "" {
			b, berr := s.st.GetBot(ctx, c.BotID)
			if berr == nil && b.Enabled {
				meta := parseChatMsgMeta(um.Refs)
				turnID := fmt.Sprintf("rec-%d", time.Now().UnixNano())
				go s.Runtime(b.ID).runRichChatTurnAsync(b.ID, c.ID, turnID, um.Text+recoveryNote, meta, "", 0)
				recovered++
			}
		}
	}
	return recovered
}

func (s *Service) pickGroupResponders(ctx context.Context, memberIDs []string, text string, explicitBot *store.Bot) []string {
	members := make([]*store.Bot, 0, len(memberIDs))
	for _, mid := range memberIDs {
		if b, err := s.st.GetBot(ctx, mid); err == nil && b.Enabled {
			members = append(members, b)
		}
	}
	if len(members) == 0 {
		return nil
	}
	if explicitBot != nil {
		for _, m := range members {
			if m.ID == explicitBot.ID {
				return []string{m.ID}
			}
		}
	}
	selected := []string{}
	lowerText := strings.ToLower(text)
	for _, m := range members {
		if (strings.Contains(lowerText, "@"+strings.ToLower(m.Name)) && m.Name != "") ||
			(m.Title != "" && strings.Contains(lowerText, strings.ToLower(m.Title))) {
			selected = append(selected, m.ID)
		}
	}
	if len(selected) > 0 {
		return selected
	}
	for _, m := range members {
		if m.IsChief {
			return []string{m.ID}
		}
	}
	return []string{members[0].ID}
}

// drivePersistentGoals keeps non-terminal goal items continuously moving.
// When a goal item is in_progress/planned but has NO queued/running run associated with it
// (either never launched, finished, or interrupted), the owning Bot is woken with a concrete
// mandate to launch the next run or steer direction — never to park or stop.
func (s *Service) drivePersistentGoals(ctx context.Context) {
	items, err := s.st.ListItemsFiltered(ctx, "open", "", 100)
	if err != nil {
		return
	}
	// Active runs snapshot to map by ItemID.
	activeByItem := map[string]int{}
	for _, stq := range []string{store.RunStatusQueued, store.RunStatusRunning} {
		if runs, rerr := s.st.ListRunsByStatus(ctx, stq, 200); rerr == nil {
			for _, r := range runs {
				if r.ItemID != "" {
					activeByItem[r.ItemID]++
				}
			}
		}
	}
	for _, it := range items {
		if it.Kind != "goal" || it.BotID == "" {
			continue
		}
		if it.Status != store.ItemStatusInProgress && it.Status != store.ItemStatusPlanned {
			continue
		}
		if activeByItem[it.ID] > 0 {
			continue
		}
		// Cooldown: don't re-drive if the item saw activity in the last 75 seconds (e.g. Bot is mid-turn).
		if time.Since(it.LastActivityAt) < 75*time.Second {
			continue
		}
		b, berr := s.st.GetBot(ctx, it.BotID)
		if berr != nil || !b.Enabled {
			continue
		}
		// Dedupe wakeup per item per 5-minute bucket (or per turn batch).
		bucket := time.Now().Unix() / 240
		originChat := it.ChatID
		payloadMap := map[string]any{
			"item_id": it.ID, "item_number": it.Number, "title": it.Title, "done_means": it.DoneMeans,
			"note": fmt.Sprintf("持续推进指令（平台代码自动驱动）：目标事项 #%d「%s」当前没有任何正在排队/运行的 run。你必须立即采取下一步推进动作：分析 item note 与已有线索，用 launch_run（或 steer 你名下现有 run）启动下一轮具体探索/验证任务（自主选定具体域名/IP/组件/Bucket 等目标）。严禁回复「需要主人提供目标」或「保持 NO_REPLY 等待」，只有确实达成了 done_means（附证据 note 标记 done）才可停止推进。", it.Number, truncRunes(it.Title, 60)),
		}
		if originChat != "" {
			if cObj, cerr := s.st.GetChat(ctx, originChat); cerr == nil && cObj.Kind == "group" {
				payloadMap["chat_id"] = originChat
			}
		}
		payload, _ := json.Marshal(payloadMap)
		w := &store.Wakeup{
			Agent:     "bot:" + b.ID,
			Kind:      "continue_goal",
			DedupeKey: fmt.Sprintf("drive:%s:%d", it.ID, bucket),
			Payload:   payload,
		}
		if created, werr := s.st.EnqueueWakeup(ctx, w); werr == nil && created {
			s.wakeBotIfEnabled(b.ID)
			s.RecordActivity(ctx, b.ID, "continue_goal", fmt.Sprintf("持续推进器唤醒：%s 继续推进「%s」（当前无活跃 run）", b.Title, truncRunes(it.Title, 50)), "", it.ID, nil)
		}
	}
}
