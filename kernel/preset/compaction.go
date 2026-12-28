package preset

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

// buildBasicCompactor summarizes older surface messages into one summary user
// message when context overflows. Only mounted when `compaction-basic` row is
// enabled in the preset (absent from `minimal`).
//
// The replaced surface range is always [nodes[startNode] .. nodes[cutNode-1]]:
//   - Tool atomicity: never split an assistant tool_call from its tool/result
//     pair. Both boundaries respect tool chains: startNode never starts at a
//     tool result (and if the node before startNode is an assistant message
//     carrying tool_calls, the cut starts earlier), and cutNode advances past
//     any tool results / assistant-with-tool_calls so a tool_call and all its
//     results are entirely inside or entirely outside the replaced range.
//   - Prompt preservation: the first user prompt is always kept outside the
//     replaced range (startNode is at least 1 when node 0 is a user message,
//     and a leading user message node is never replaced).
//   - Valid alternation: the summary is emitted as a user message. The first
//     retained derived message at/after cutNode must be an assistant message;
//     if it is a user message (or a prior summary row), move cutNode forward
//     so the summary is never adjacent to another user message.
func buildBasicCompactor(prov llm.Provider, model, system string) func(ctx context.Context, sess *session.Session, model string) (bool, error) {
	return func(ctx context.Context, sess *session.Session, model string) (bool, error) {
		nodes := sess.SurfaceNodes()
		if len(nodes) <= 6 {
			return false, nil
		}
		events := sess.Events()
		bySeq := map[int64]session.Event{}
		for _, e := range events {
			bySeq[e.Seq] = e
		}
		msgs := deriveAlignedMessages(nodes, bySeq)
		if len(msgs) < 3 {
			return false, nil
		}

		evAt := func(nodeIdx int) session.Event { return bySeq[nodes[nodeIdx]] }
		isAssistantMsg := func(nodeIdx int) bool {
			if nodeIdx < 0 || nodeIdx >= len(nodes) {
				return false
			}
			return evAt(nodeIdx).Type == session.EventAssistantMessage
		}
		isToolResultNode := func(nodeIdx int) bool {
			if nodeIdx < 0 || nodeIdx >= len(nodes) {
				return false
			}
			return evAt(nodeIdx).Type == session.EventToolResult
		}

		// Target cut: the older two-thirds of the derived messages.
		targetMsgIdx := len(msgs) * 2 / 3
		if targetMsgIdx >= len(msgs)-1 {
			targetMsgIdx = len(msgs) - 1
		}
		if targetMsgIdx < 1 {
			return false, nil
		}
		cutNode := msgs[targetMsgIdx].node

		// Tool atomicity: if cutNode lands on a tool result (or inside a tool
		// chain), advance until we are past the entire chain so no
		// assistant(tool_call) is left with orphaned results on the kept side.
		// Also advance if the node right before cutNode is an assistant message
		// with tool_calls and its results are on the kept side: advance past
		// those results so the assistant + results stay together on the kept
		// side. (Moving cutNode backwards instead would leave the assistant
		// tool_call inside the replaced prefix while its results stay retained,
		// which is equally invalid, so always advance forward.)
		for cutNode < len(nodes)-1 {
			if isToolResultNode(cutNode) {
				cutNode++
				continue
			}
			prev := cutNode - 1
			if prev >= 0 && isAssistantMsg(prev) && hasToolCalls(evAt(prev)) {
				// The assistant with tool_calls is at the boundary; include it
				// and its following tool results in the replaced prefix by
				// advancing to after the chain.
				cutNode++
				continue
			}
			break
		}

		// Prompt preservation: keep the first user prompt outside the replaced
		// range. If node 0 is a user message, keep it together with its first
		// plain assistant reply (following any assistant tool_call -> tool_result
		// chain) so the surface stays valid and the first prompt is never lost.
		// The replacement starts right after that reply; the summary (a user
		// message) then lands before a retained assistant message, so there are
		// never two adjacent user messages.
		startNode := 0
		if isUserNode(evAt(0)) {
			// Find the first non-empty assistant message without tool calls after
			// node 0 (empty usage-anchor assistant messages are skipped by
			// DeriveMessages, so they cannot serve as a visible reply boundary).
			firstReplyEnd := -1
			for i := 1; i < len(nodes); i++ {
				ev := evAt(i)
				if ev.Type == session.EventAssistantMessage && !hasToolCalls(ev) && !isEmptyAssistant(ev) {
					firstReplyEnd = i
					break
				}
				if ev.Type == session.EventUserMessage || ev.Type == session.EventCompaction {
					break
				}
			}
			if firstReplyEnd >= 0 {
				startNode = firstReplyEnd + 1
				if cutNode < startNode {
					cutNode = startNode
				}
			}
		}
		// A start node must not be a tool result (would orphan the preceding
		// assistant tool_call kept outside the range). Advance past it.
		for startNode < cutNode && isToolResultNode(startNode) {
			startNode++
		}
		if cutNode <= startNode {
			return false, nil
		}
		// Keep at least one message retained after the summary.
		if cutNode >= len(nodes)-1 {
			return false, nil
		}

		// Valid alternation: the first retained node at cutNode must be an
		// assistant message. A user message (or prior summary row) there would
		// become adjacent to the summary user message; absorb it into the
		// replaced range and keep moving until we land on an assistant message.
		// Tool results at cutNode are handled above; if we reached here with a
		// tool result as the retained first node, it must follow a retained
		// assistant tool_call (which means cutNode is just after that
		// assistant—handled by the loop above).
		for cutNode < len(nodes)-1 {
			ev := evAt(cutNode)
			if ev.Type == session.EventAssistantMessage {
				break
			}
			// User message / compaction summary / anything non-assistant at the
			// retained boundary -> include it in the replaced range.
			cutNode++
		}
		if cutNode >= len(nodes)-1 {
			return false, nil
		}
		if evAt(cutNode).Type != session.EventAssistantMessage {
			return false, nil
		}

		// Collect the derived messages actually replaced: aligned entries whose
		// node index lies in [startNode, cutNode).
		old := make([]llm.Message, 0, len(msgs))
		for _, a := range msgs {
			if a.node >= startNode && a.node < cutNode {
				old = append(old, a.msg)
			}
		}
		if len(old) == 0 {
			return false, nil
		}

		var sb strings.Builder
		sb.WriteString("Summarize the following conversation history concisely, preserving all concrete facts, file paths, commands run, results, and current state:\n\n")
		for _, m := range old {
			sb.WriteString(strings.ToUpper(string(m.Role)) + ": " + m.Text() + "\n")
			for _, tc := range m.ToolCalls() {
				sb.WriteString("  TOOL_CALL " + tc.Name + " " + tc.ArgumentsJSON + "\n")
			}
		}
		var summaryText string
		req := llm.Request{
			Model: model, System: "You write concise, factual technical summaries.",
			Messages:  []llm.Message{llm.NewTextMessage(llm.RoleUser, sb.String())},
			MaxTokens: 2048,
		}
		for ev, err := range prov.Stream(ctx, req) {
			if err != nil {
				return false, err
			}
			if ev.Kind == llm.EventStop {
				summaryText = ev.Message.Text()
			}
		}
		if summaryText == "" {
			return false, nil
		}
		startSeq := nodes[startNode]
		endSeq := nodes[cutNode-1]
		// session.ReplaceSurface matches by numeric seq range, so it is only safe
		// when the seq range [startSeq,endSeq] selects exactly the nodes being
		// replaced. After a previous compaction the inserted summary node has a
		// newer seq than retained older nodes (surface order is not seq-monotonic);
		// skip rather than corrupt the surface.
		if startSeq > endSeq {
			return false, nil
		}
		for _, seq := range nodes {
			inRange := seq >= startSeq && seq <= endSeq
			inNodes := false
			for i := startNode; i < cutNode; i++ {
				if nodes[i] == seq {
					inNodes = true
					break
				}
			}
			if inRange != inNodes {
				return false, nil
			}
		}
		_, err := sess.ReplaceSurface(startSeq, endSeq, "[Conversation summary — replaces earlier history]\n"+summaryText, 0)
		return err == nil, err
	}
}

func isUserNode(ev session.Event) bool { return ev.Type == session.EventUserMessage }

func isEmptyAssistant(ev session.Event) bool {
	var md session.MessageData
	if json.Unmarshal(ev.Data, &md) != nil {
		return true
	}
	return len(md.Message.Content) == 0
}

func hasToolCalls(ev session.Event) bool {
	var md session.MessageData
	if json.Unmarshal(ev.Data, &md) != nil {
		return false
	}
	return len(md.Message.ToolCalls()) > 0
}

type alignedMsg struct {
	msg  llm.Message
	typ  session.EventType
	node int
}

// deriveAlignedMessages mirrors session.DeriveMessages but records the surface
// node index each derived message came from so compaction boundaries can be
// computed in node space without the divergence caused by skipped empty
// assistant messages. Note: session.DeriveMessages skips EventCompaction rows
// (it only handles user/assistant/tool_result), so they are skipped here too.
func deriveAlignedMessages(nodes []int64, bySeq map[int64]session.Event) []alignedMsg {
	out := make([]alignedMsg, 0, len(nodes))
	for i, seq := range nodes {
		ev, ok := bySeq[seq]
		if !ok {
			continue
		}
		var md session.MessageData
		if json.Unmarshal(ev.Data, &md) != nil {
			continue
		}
		switch ev.Type {
		case session.EventUserMessage:
			out = append(out, alignedMsg{msg: md.Message, typ: ev.Type, node: i})
		case session.EventAssistantMessage:
			if len(md.Message.Content) == 0 {
				continue
			}
			out = append(out, alignedMsg{msg: md.Message, typ: ev.Type, node: i})
		case session.EventToolResult:
			out = append(out, alignedMsg{msg: md.Message, typ: ev.Type, node: i})
		}
	}
	return out
}
