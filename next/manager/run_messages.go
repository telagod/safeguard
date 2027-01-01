package manager

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/next/store"
)

// SendRunMessage is the primary Bot -> Task communication primitive.
// Messages are persisted to v2_run_messages (durable across restarts and queue waits)
// and injected into the running worker at the next step via Orch.SteerFromBot.
// mode: "append" (default, non-blocking steer), "wrap_up" (finish & report back to Bot).
func (m *Manager) SendRunMessage(ctx context.Context, runID, botID, message, mode string) (*store.RunMessage, error) {
	runID = strings.TrimSpace(runID)
	message = strings.TrimSpace(message)
	if runID == "" || message == "" {
		return nil, errStr("run_id and message are required")
	}
	r, err := m.store.GetRun(ctx, runID)
	if err != nil {
		return nil, errStr("run not found")
	}
	if r.Status != store.RunStatusQueued && r.Status != store.RunStatusRunning {
		return nil, errStr("run is not active (status=" + r.Status + "); messages can only be delivered to queued or running runs")
	}
	if mode == "" {
		mode = "append"
	}
	body := message
	if mode == "wrap_up" {
		body = "【收尾指令】请完成当前手头战线后收尾：确保所有已验证战果已通过 CLAIM 提交且 PoC 脚本与报告落盘，写清 PoC 脚本路径、关键证据和下一步建议后输出 REPLY_TO_BOT 汇报并结束任务。\n补充说明：" + message
	}
	rm, err := m.store.InsertRunMessage(ctx, &store.RunMessage{
		RunID: runID, Direction: "bot_to_run", Kind: "instruction", Body: body, BotID: botID, Status: "pending",
	})
	if err != nil {
		return nil, err
	}
	if mode == "wrap_up" {
		m.mu.Lock()
		ar := m.active[runID]
		m.mu.Unlock()
		if ar != nil {
			if o := ar.orch.Load(); o != nil {
				o.RequestWrapUp(message)
			}
		}
	}
	m.deliverPendingMessagesToRun(runID)
	m.emitEvent(runID, &store.Event{Kind: "bot_message", Text: "📨 Bot 发来调度消息：" + clipRunesBody(message, 400), Data: map[string]any{"msg_id": rm.ID, "mode": mode}})
	return rm, nil
}

// deliverPendingMessagesToRun pushes persisted pending bot_to_run messages into live Orch steerCh.
func (m *Manager) deliverPendingMessagesToRun(runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	grouped, err := m.store.ClaimPendingBotToRunMulti(ctx, []string{runID}, 20)
	if err != nil {
		return
	}
	if pending := grouped[runID]; len(pending) > 0 {
		m.deliverPendingListToRun(runID, pending)
	}
}

func (m *Manager) deliverPendingListToRun(runID string, pending []*store.RunMessage) {
	m.mu.Lock()
	ar := m.active[runID]
	m.mu.Unlock()
	if ar == nil {
		return
	}
	o := ar.orch.Load()
	if o == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var okIDs, leftIDs []int64
	for _, pm := range pending {
		if o.SteerFromBot(pm.Body) {
			okIDs = append(okIDs, pm.ID)
		} else {
			leftIDs = append(leftIDs, pm.ID)
		}
	}
	if len(okIDs) > 0 {
		_ = m.store.MarkBotMessagesDeliveredToWorker(ctx, okIDs)
	}
	if len(leftIDs) > 0 {
		_ = m.store.RequeueBotMessages(ctx, leftIDs)
	}
}

// MessagePollLoop runs every 2 seconds for active runs to deliver queued Bot messages reliably
// (even if Orch was still starting when Bot sent the message).
func (m *Manager) messageDeliveryLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.mu.Lock()
			ids := make([]string, 0, len(m.active))
			for id := range m.active {
				ids = append(ids, id)
			}
			m.mu.Unlock()
			if len(ids) == 0 {
				continue
			}
			// ONE batched atomic claim for all active runs instead of N per-run queries.
			qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			grouped, err := m.store.ClaimPendingBotToRunMulti(qctx, ids, 20)
			cancel()
			if err != nil {
				continue
			}
			for id, pending := range grouped {
				if len(pending) == 0 {
					continue
				}
				m.deliverPendingListToRun(id, pending)
			}
		}
	}
}

type runMsgBatch struct {
	mu      sync.Mutex
	pending []string
	timer   *time.Timer
	runID   string
	botID   string
	chatID  string
	manager *Manager
}

// forwardMessageToBot aggregates task messages to the responsible Bot within a 15-second window
// so bursts of REPLY_TO_BOT do not wake the Bot 10 times in a row.
func (m *Manager) forwardMessageToBot(runID, botID, originChatID, kind, body string, extra map[string]any) {
	if strings.TrimSpace(body) == "" {
		return
	}
	meta := map[string]any{}
	for k, v := range extra {
		meta[k] = v
	}
	if strings.TrimSpace(botID) == "" {
		return // operator-owned run without a bot: nothing to deliver to, do not insert an orphan row
	}
	rm, err := m.store.InsertRunMessage(context.Background(), &store.RunMessage{
		RunID: runID, Direction: "run_to_bot", Kind: kind, Body: clipRunesBody(body, 1800), BotID: botID, Meta: meta,
	})
	if err != nil {
		return
	}
	_ = rm

	m.runMsgBatchesMu.Lock()
	if m.runMsgBatches == nil {
		m.runMsgBatches = map[string]*runMsgBatch{}
	}
	b := m.runMsgBatches[runID]
	if b == nil {
		b = &runMsgBatch{runID: runID, manager: m}
		m.runMsgBatches[runID] = b
	}
	b.mu.Lock()
	b.botID = botID
	b.chatID = originChatID
	b.pending = append(b.pending, "["+kind+"] "+clipRunesBody(body, 900))
	if len(b.pending) > 30 {
		b.pending = b.pending[len(b.pending)-30:]
	}
	// Anchor the batching window to the first buffered message: a steady stream
	// of worker events must not keep resetting the timer and starve the Bot.
	if b.timer == nil {
		b.timer = time.AfterFunc(12*time.Second, func() {
			b.mu.Lock()
			items := append([]string(nil), b.pending...)
			b.pending = nil
			b.timer = nil
			b.mu.Unlock()
			m.flushMessagesToBot(b.runID, b.botID, b.chatID, items)
		})
	}
	b.mu.Unlock()
	m.runMsgBatchesMu.Unlock()
}

func (m *Manager) flushMessagesToBot(runID, botID, originChatID string, items []string) {
	if botID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Atomically claim unread run_to_bot rows for this run so each message is reported once.
	unread, uerr := m.store.TakeUnreadRunToBot(ctx, runID, 30)
	if uerr != nil {
		return // claim failed: leave rows unread for the next cycle instead of double-reporting
	}
	var detailLines []string
	for _, u := range unread {
		detailLines = append(detailLines, "• ["+u.Kind+"] "+u.Body)
	}
	if len(detailLines) == 0 {
		if len(items) == 0 {
			return
		}
		detailLines = items
	}
	if len(items) == 0 && len(unread) == 0 {
		return
	}
	r, err := m.store.GetRun(ctx, runID)
	if err != nil {
		return
	}
	var sb strings.Builder
	sb.WriteString("任务 Agent 给你发来了回执消息（run_id=" + runID + "，目标 " + r.Target + "，当前状态 " + r.Status + "）：\n")
	sb.WriteString(strings.Join(detailLines, "\n"))
	sb.WriteString("\n\n【你的职责 · 只调度不亲自动手】你负责这个任务的调度与收发消息，不要自己发请求探测目标：\n")
	sb.WriteString("1. 用 send_run_message(run_id, message) 回复任务（指派下一条攻击目标/具体 CVE PoC 验证方向，或追问细节；要让它收尾就传 mode=\"wrap_up\"）。\n")
	sb.WriteString("2. 若需要开新方向或并行验证新目标，用 launch_run 新建任务；属于其他专家领域的用 handoff_to_bot 交接。\n")
	sb.WriteString("3. 若任务的目标已全部达成（有真实证据），用 update_item 标记 done 并向主人汇报战果；否则给主人简短同步关键进展（不要刷屏，可回复 NO_REPLY 保持静默等下一个回信）。")

	_ = originChatID
	m.emitLifecycle(LifecycleEvent{
		Kind: "run_message", RunID: runID, Target: r.Target, Status: r.Status, Summary: sb.String(), At: time.Now().UTC(),
	})
}

func clipRunesBody(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

type errStr string

func (e errStr) Error() string { return string(e) }
