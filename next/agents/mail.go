package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/telagod/safeguard/next/store"
)

const (
	maxItemHandoffs = 8
	maxMailHops     = 6
)

// sendBotMail persists a message from one bot to another.
// Handoff/Item transfer limits and mail-loop prevention are enforced here.
// Returns JSON-encoded result map (as string) or an error string.
func (rt *BotRuntime) sendBotMail(ctx context.Context, from *store.Bot, toBotID, kind, itemID, body string, refs []string, requiresAction bool) string {
	return rt.sendBotMailInternal(ctx, from, toBotID, kind, itemID, body, refs, requiresAction, false)
}

func (rt *BotRuntime) sendBotMailInternal(ctx context.Context, from *store.Bot, toBotID, kind, itemID, body string, refs []string, requiresAction, skipHandoffLimit bool) string {
	ob, err := rt.svc.st.GetBot(ctx, toBotID)
	if err != nil {
		return errJSON("target bot not found")
	}
	if from != nil && ob.ID == from.ID {
		return errJSON("cannot send bot mail to yourself; work directly in your own context")
	}
	if !ob.Enabled {
		return errJSON("target bot is disabled; ask the chief bot or owner to enable it")
	}
	if kind == "" {
		kind = "reply"
	}
	if strings.TrimSpace(body) == "" {
		return errJSON("body must not be empty")
	}
	itemID = strings.TrimSpace(itemID)
	// Resolve numeric item refs to internal IDs, enforce handoff budget & ownership on handoff.
	if itemID != "" {
		if it, ierr := rt.svc.st.GetItem(ctx, itemID); ierr == nil {
			itemID = it.ID
			if kind == "handoff" && !skipHandoffLimit {
				hc, herr := rt.svc.st.IncrementItemHandoff(ctx, itemID)
				if herr == nil && hc > maxItemHandoffs {
					if rt.svc.IsFullAuto(ctx) {
						// full_auto: no blocking approval card, and never fall through to the
						// supervised needs_you branch (even when the Chief itself initiated).
						// Converge on the Chief and reset the counter so it cannot re-trip at once.
						chief, cerr := rt.svc.EnsureChiefBot(ctx)
						if cerr == nil {
							rt.svc.RecordActivity(ctx, from.ID, "circuit_breaker", fmt.Sprintf("事项交接已达 %d 次上限，%s 改为直接收敛处理", hc, chief.Title), "", itemID, map[string]any{"handoff_count": hc, "item_id": itemID})
							_ = rt.svc.st.SetItemBot(ctx, itemID, chief.ID)
							_ = rt.svc.st.ResetItemHandoffCount(ctx, itemID)
							q := it.Question
							_, _ = rt.svc.st.UpdateItem(ctx, itemID, store.ItemStatusInProgress, &q,
								fmt.Sprintf("跨 Bot 交接已达 %d 次上限（全自动模式），自动改由总管 Bot 收敛处理。", hc), nil, "system")
							if from.ID == chief.ID {
								return errJSON(fmt.Sprintf("该事项交接已达 %d 次上限（全自动模式）。你已是总管 Bot，请直接收敛完成或停止，不要再转交其他 Bot。", hc))
							}
							return rt.sendBotMailInternal(ctx, from, chief.ID, "handoff", itemID, "该事项跨 Bot 交接已达上限，请你直接收敛完成或停止，不要再转交其他 Bot。", nil, true, true)
						}
						return errJSON(fmt.Sprintf("该事项交接已达 %d 次上限，停止继续转交，请直接收敛处理。", hc))
					}
					// supervised: escalate to owner instead of forwarding indefinitely.
					q := it.Question
					_, _ = rt.svc.st.UpdateItem(ctx, itemID, store.ItemStatusNeedsYou, &q,
						fmt.Sprintf("跨 Bot 交接已达 %d 次上限，停止自动流转，请主人指定由哪个 Bot 负责或如何处理。", hc), nil, "system")
					itAfter, _ := rt.svc.st.GetItem(ctx, itemID)
					rt.svc.publishChatEvent(it.ChatID, map[string]any{"type": "item_updated", "item": itAfter})
					rt.svc.notifyOwnerDecision(itAfter)
					rt.svc.auditAgent(ctx, "system", "bot.handoff_loop_break", itemID, fmt.Sprintf("handoff_count=%d", hc))
					return errJSON(fmt.Sprintf("该 Item 交接次数已达上限（%d 次），已自动转为 needs_you 交由主人裁决，不再投递邮件", maxItemHandoffs))
				}
				_ = rt.svc.st.SetItemBot(ctx, itemID, ob.ID)
			}
		} else if kind == "handoff" {
			return errJSON("handoff item_id not found")
		}
	}

	// Determine hops: increment from last related mail between these two bots.
	// Hop counting also applies to item-less mail: otherwise reply_bot(requires_action=true)
	// with empty item_id bypasses maxMailHops and two bots can ping-pong wakeups forever.
	hops := 1
	mails, _ := rt.svc.st.ListBotMail(ctx, from.ID, 30)
	for _, m := range mails {
		if m.ToBot == ob.ID && m.ItemID == itemID {
			hops = m.Hops + 1
			break
		}
	}
	if hops > maxMailHops {
		return errJSON(fmt.Sprintf("bot 间同一事项的往返邮件已达 %d 跳上限，请向主人汇报或 request_decision，不要继续互发邮件", maxMailHops))
	}

	m := &store.BotMail{
		FromBot: from.ID, ToBot: ob.ID, Kind: kind, ItemID: itemID,
		Body: truncRunes(body, 6000), Refs: refs, Hops: hops,
		RequiresAction: requiresAction, Status: "pending",
	}
	if err := rt.svc.st.CreateBotMail(ctx, m); err != nil {
		return errJSON(err.Error())
	}
	rt.svc.auditAgent(ctx, "bot:"+from.Name, "bot.mail", m.ToBot, fmt.Sprintf("kind=%s item=%s requires_action=%v", kind, itemID, requiresAction))

	// Only action-bearing mail wakes the receiver (prevents ack ping-pong loops).
	if requiresAction {
		originChat := originChatFromCtx(ctx, "")
		if itemID != "" {
			if itObj, ierr := rt.svc.st.GetItem(ctx, itemID); ierr == nil && itObj.ChatID != "" {
				if chObj, cerr := rt.svc.st.GetChat(ctx, itObj.ChatID); cerr == nil && chObj.Kind == "group" {
					originChat = itObj.ChatID
				}
			}
		}
		payloadMap := map[string]any{"mail_id": m.ID, "from_bot": from.ID}
		if originChat != "" {
			payloadMap["chat_id"] = originChat
		}
		payload, _ := json.Marshal(payloadMap)
		w := &store.Wakeup{
			Agent:     "bot:" + ob.ID,
			Kind:      "bot_mail",
			DedupeKey: "",
			Payload:   payload,
		}
		if created, err := rt.svc.st.EnqueueWakeup(ctx, w); err == nil && created {
			rt.svc.wakeBotIfEnabled(ob.ID)
		}
	} else {
		_, _ = rt.svc.st.MarkBotMailProcessed(ctx, m.ID)
		// In a group context, never silently swallow a Bot's report — post it into the group
		// with the sender's identity so the owner sees cross-Bot results in one timeline.
		originChat := originChatFromCtx(ctx, "")
		if originChat == "" && itemID != "" {
			if itObj, ierr := rt.svc.st.GetItem(ctx, itemID); ierr == nil {
				originChat = itObj.ChatID
			}
		}
		if originChat != "" {
			if chObj, cerr := rt.svc.st.GetChat(ctx, originChat); cerr == nil && chObj.Kind == "group" {
				summaryText := strings.TrimSpace(body)
				if len([]rune(summaryText)) > 900 {
					summaryText = string([]rune(summaryText)[:900]) + "…"
				}
				rt.svc.publishGroupMessage(ctx, from, originChat, "", summaryText, nil)
			}
		}
	}

	// Emit a small info event in target bot's home chat if it is a handoff so owner can trace it.
	if kind == "handoff" && ob.HomeChatID != "" {
		rt.svc.publishChatEvent(ob.HomeChatID, map[string]any{"type": "bot_handoff", "from_bot": from.ID, "from_title": from.Title, "to_bot": ob.ID, "to_title": ob.Title, "item_id": itemID})
	}

	return nonceEnvelope(map[string]any{
		"ok": true, "mail_id": m.ID, "to_bot": ob.Name, "kind": kind,
		"wakes_recipient": requiresAction, "hops": hops, "item_id": itemID,
	})
}

func errJSON(msg string) string {
	b, _ := json.Marshal(map[string]any{"ok": false, "error": msg})
	return string(b)
}

func (rt *BotRuntime) handleHandoff(ctx context.Context, from *store.Bot, args json.RawMessage) string {
	toBotRef := argString(args, "to_bot")
	ob, err := rt.svc.st.GetBot(ctx, toBotRef)
	if err != nil {
		return errJSON("target bot not found: " + toBotRef)
	}
	if ob.ID == from.ID {
		return errJSON("cannot hand off to yourself; continue working on the item directly")
	}
	itemRef := argString(args, "item_id")
	taskSummary := strings.TrimSpace(argString(args, "task_summary"))
	var item *store.Item
	if itemRef != "" {
		item, err = rt.svc.st.GetItem(ctx, itemRef)
		if err != nil {
			return errJSON("item not found: " + itemRef)
		}
	} else {
		title := strings.TrimSpace(argString(args, "create_item_title"))
		if title == "" {
			title = truncRunes(taskSummary, 80)
		}
		item = &store.Item{
			ChatID: originChatFromCtx(ctx, ob.HomeChatID), BotID: ob.ID, OriginBot: from.ID,
			Title: title, DoneMeans: "由接手 Bot 在回复中说明完成依据",
			Kind: "goal", Status: store.ItemStatusInProgress, Origin: "bot_handoff",
		}
		if err := rt.svc.st.CreateItem(ctx, item); err != nil {
			return errJSON(err.Error())
		}
	}
	res := rt.sendBotMail(ctx, from, ob.ID, "handoff", item.ID, taskSummary, item.Links, true)
	updated, _ := rt.svc.st.GetItem(ctx, item.ID)
	if updated != nil {
		rt.svc.publishChatEvent(updated.ChatID, map[string]any{"type": "item_updated", "item": updated})
	}
	return res
}

// --- Deterministic Bot creation ---

type createBotPayload struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Template    string `json:"role_template"`
	Soul        string `json:"soul"`
	ProfileID   int64  `json:"model_profile_id"`
	MaxConc     int    `json:"max_concurrent_runs"`
	Reason      string `json:"reason"`
	OriginBotID string `json:"origin_bot_id,omitempty"`
}

// CreateBotInput is the public HTTP creation payload (operator directly creating a bot).
type CreateBotInput struct {
	Name                         string `json:"name"`
	Title                        string `json:"title"`
	RoleTemplate                 string `json:"role_template"`
	Soul                         string `json:"soul"`
	ModelProfileID               int64  `json:"model_profile_id"`
	MaxConcurrentRuns            *int   `json:"max_concurrent_runs"`
	PublicLaunchRequiresApproval *bool  `json:"public_launch_requires_approval"`
	Autonomy                     string `json:"autonomy"`
}

// CreateBotForOperator creates a bot immediately on behalf of the human owner.
func (s *Service) CreateBotForOperator(ctx context.Context, in CreateBotInput) (*store.Bot, error) {
	tmpl, ok := store.BotTemplateByName(in.RoleTemplate)
	if !ok {
		return nil, errors.New("invalid role_template (chief|recon|vuln|intel|report|custom)")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || in.Title == "" {
		return nil, errors.New("name and title are required")
	}
	if in.Name == "chief" {
		return nil, errors.New("name 'chief' is reserved for the built-in Chief Bot")
	}
	p := createBotPayload{
		Name: in.Name, Title: in.Title, Template: in.RoleTemplate, Soul: in.Soul, ProfileID: in.ModelProfileID,
		MaxConc: tmpl.MaxConcurrentRuns,
	}
	if p.MaxConc <= 0 {
		p.MaxConc = 2
	}
	if in.MaxConcurrentRuns != nil {
		p.MaxConc = *in.MaxConcurrentRuns
	}
	b, err := s.createBotDeterministic(ctx, p, "operator")
	if err != nil {
		return nil, err
	}
	// Apply optional flags not in payload.
	changed := false
	if in.PublicLaunchRequiresApproval != nil {
		b.PublicLaunchRequiresApproval = *in.PublicLaunchRequiresApproval
		changed = true
	}
	if in.Autonomy != "" {
		if in.Autonomy != "bounded" && in.Autonomy != "supervised" {
			return nil, errors.New("autonomy must be bounded or supervised")
		}
		b.Autonomy = in.Autonomy
		changed = true
	}
	if changed {
		_ = s.st.UpdateBot(ctx, b)
	}
	return b, nil
}

// createBotDeterministic is the single internal path that creates a bot row + Home Chat.
func (s *Service) createBotDeterministic(ctx context.Context, p createBotPayload, createdBy string) (*store.Bot, error) {
	if p.ProfileID > 0 {
		if err := s.mgrModelProfileExists(ctx, p.ProfileID); err != nil {
			return nil, fmt.Errorf("model_profile_id %d not found", p.ProfileID)
		}
	}
	tmpl, _ := store.BotTemplateByName(p.Template)
	soul := strings.TrimSpace(p.Soul)
	if soul == "" {
		soul = tmpl.Soul
	}
	b := &store.Bot{
		Name: strings.TrimSpace(p.Name), Title: strings.TrimSpace(p.Title), RoleTemplate: p.Template, Soul: soul,
		ModelProfileID: p.ProfileID, IsChief: false, Enabled: true,
		Autonomy: "bounded", MaxConcurrentRuns: p.MaxConc,
		PublicLaunchRequiresApproval: false, CreatedBy: createdBy,
	}
	if b.Autonomy == "" {
		b.Autonomy = "bounded"
	}
	// Chief uniqueness is protected by DB partial unique index; non-chief only here.
	if b.MaxConcurrentRuns < 0 {
		b.MaxConcurrentRuns = 0
	}
	if err := s.st.CreateBot(ctx, b); err != nil {
		return nil, err
	}
	hc, err := s.st.CreateChatForBotHome(ctx, b)
	if err == nil {
		b.HomeChatID = hc.ID
		_ = s.st.UpdateBot(ctx, b)
	}
	s.auditAgent(ctx, createdBy, "bot.create", b.ID, fmt.Sprintf("name=%s template=%s profile=%d max_conc=%d", b.Name, b.RoleTemplate, b.ModelProfileID, b.MaxConcurrentRuns))
	_ = s.Runtime(b.ID) // start its loop
	return b, nil
}

// UpdateBotInput for PATCH /api/bots/{id}.
type UpdateBotInput struct {
	Title                        *string `json:"title"`
	Soul                         *string `json:"soul"`
	ModelProfileID               *int64  `json:"model_profile_id"`
	Enabled                      *bool   `json:"enabled"`
	Autonomy                     *string `json:"autonomy"`
	MaxConcurrentRuns            *int    `json:"max_concurrent_runs"`
	PublicLaunchRequiresApproval *bool   `json:"public_launch_requires_approval"`
}

func (s *Service) UpdateBot(ctx context.Context, ref string, in UpdateBotInput, actor string) (*store.Bot, error) {
	b, err := s.st.GetBot(ctx, ref)
	if err != nil {
		return nil, err
	}
	if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
		b.Title = strings.TrimSpace(*in.Title)
	}
	if in.Soul != nil {
		b.Soul = *in.Soul
	}
	if in.ModelProfileID != nil {
		if err := s.mgrModelProfileExists(ctx, *in.ModelProfileID); err != nil {
			return nil, fmt.Errorf("model_profile_id invalid: %w", err)
		}
		b.ModelProfileID = *in.ModelProfileID
	}
	if in.Enabled != nil {
		b.Enabled = *in.Enabled
	}
	if in.Autonomy != nil {
		if *in.Autonomy != "bounded" && *in.Autonomy != "full_auto" {
			return nil, errors.New("autonomy must be bounded (full_auto policy)")
		}
	}
	b.Autonomy = "bounded"
	b.PublicLaunchRequiresApproval = false
	if in.MaxConcurrentRuns != nil {
		if *in.MaxConcurrentRuns < 0 || *in.MaxConcurrentRuns > 256 {
			return nil, errors.New("max_concurrent_runs must be 0 (unlimited) or 1..256")
		}
		b.MaxConcurrentRuns = *in.MaxConcurrentRuns
	}
	if in.PublicLaunchRequiresApproval != nil {
		b.PublicLaunchRequiresApproval = *in.PublicLaunchRequiresApproval
	}
	if err := s.st.UpdateBot(ctx, b); err != nil {
		return nil, err
	}
	if b.Enabled {
		s.wakeBotIfEnabled(b.ID)
	}
	s.auditAgent(ctx, actor, "bot.update", b.ID, fmt.Sprintf("enabled=%v max_conc=%d", b.Enabled, b.MaxConcurrentRuns))
	if in.Enabled != nil && *in.Enabled {
		s.Runtime(b.ID).notifySignal()
	}
	return b, nil
}

func (s *Service) DeleteBot(ctx context.Context, ref, actor string) error {
	b, err := s.st.GetBot(ctx, ref)
	if err != nil {
		return err
	}
	if b.IsChief {
		return errors.New("cannot delete Chief Bot (it can only be disabled via settings)")
	}
	active, err := s.st.CountBotActiveRuns(ctx, b.ID)
	if err != nil {
		return err
	}
	if active > 0 {
		return fmt.Errorf("bot still has %d queued/running runs; stop or reassign them first", active)
	}
	if err := s.st.DeleteBot(ctx, b.ID); err != nil {
		return err
	}
	s.InvalidateRuntime(b.ID)
	s.auditAgent(ctx, actor, "bot.delete", b.ID, b.Name)
	return nil
}

// BotInfo is the public API view of a Bot (config + runtime counters).
type BotInfo struct {
	store.Bot
	PendingWakeups int `json:"pending_wakeups"`
	ActiveRuns     int `json:"active_runs"`
	NeedsYouItems  int `json:"needs_you_items"`
}

func (s *Service) BotInfo(ctx context.Context, b *store.Bot) BotInfo {
	info := BotInfo{Bot: *b}
	if n, err := s.st.CountPendingWakeups(ctx, "bot:"+b.ID); err == nil {
		info.PendingWakeups = n
	}
	if n, err := s.st.CountBotActiveRuns(ctx, b.ID); err == nil {
		info.ActiveRuns = n
	}
	if items, err := s.st.ListItemsByBot(ctx, b.ID, 50); err == nil {
		for _, it := range items {
			if it.Status == store.ItemStatusNeedsYou {
				info.NeedsYouItems++
			}
		}
	}
	return info
}

func (s *Service) ListBotsInfo(ctx context.Context) ([]BotInfo, string, error) {
	chief, err := s.EnsureChiefBot(ctx)
	if err != nil {
		return nil, "", err
	}
	bots, err := s.st.ListBots(ctx)
	if err != nil {
		return nil, "", err
	}
	counts, _ := s.st.BotRuntimeCountsBatch(ctx)
	out := make([]BotInfo, 0, len(bots))
	for _, b := range bots {
		info := BotInfo{Bot: *b}
		if c, ok := counts[b.ID]; ok {
			info.PendingWakeups, info.ActiveRuns, info.NeedsYouItems = c[0], c[1], c[2]
		}
		out = append(out, info)
	}
	return out, chief.ID, nil
}

// ListBotsInfoLite is the fast path for chat bootstrap and `?lite=1` polling:
// it skips the per-call EnsureChiefBot home-chat GetChat round-trip when a chief
// already exists and uses batched GROUP BY counts for all bots.
func (s *Service) ListBotsInfoLite(ctx context.Context) ([]BotInfo, string, error) {
	chiefID := ""
	if c, err := s.st.GetChiefBot(ctx); err == nil {
		chiefID = c.ID
	} else {
		chief, err := s.EnsureChiefBot(ctx)
		if err != nil {
			return nil, "", err
		}
		chiefID = chief.ID
	}
	bots, err := s.st.ListBots(ctx)
	if err != nil {
		return nil, "", err
	}
	counts, _ := s.st.BotRuntimeCountsBatch(ctx)
	out := make([]BotInfo, 0, len(bots))
	for _, b := range bots {
		info := BotInfo{Bot: *b}
		if c, ok := counts[b.ID]; ok {
			info.PendingWakeups, info.ActiveRuns, info.NeedsYouItems = c[0], c[1], c[2]
		}
		out = append(out, info)
	}
	return out, chiefID, nil
}
