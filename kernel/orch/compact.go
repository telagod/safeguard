package orch

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

const summarySystemPrompt = "You write concise, faithful technical summaries for an autonomous operator. " +
	"Never invent facts or results that are not in the transcript."

const summaryPromptPrefix = `Summarize the conversation history below so work can continue with full precision.
Preserve:
1. The original objective and authorized scope constraints (verbatim where critical).
2. Confirmed results and evidence (exact endpoints, credentials found — redact nothing needed to continue —, file paths, PoC commands and key outputs).
3. Routes already tried and ruled out (and the specific control or response that blocked them, so they are not retried blindly).
4. Open hypotheses / leads not yet verified, and the exact NEXT step to execute.
5. Locations of any files, scripts, or loot saved on disk (NOTES.md, etc.).

History:
`

// buildCompactor summarizes the older two-thirds of the surface into one user
// message while keeping the initial objective and the most recent tail intact.
// It keeps assistant tool_call blocks and their tool results together.
func buildCompactor(prov llm.Provider, model string) func(ctx context.Context, sess *session.Session, model string) (bool, error) {
	return func(ctx context.Context, sess *session.Session, _ string) (bool, error) {
		nodes := sess.SurfaceNodes()
		if len(nodes) < 6 {
			return false, nil
		}
		events := sess.Events()
		bySeq := make(map[int64]session.Event, len(events))
		for _, e := range events {
			bySeq[e.Seq] = e
		}
		type item struct {
			idx int
			ev  session.Event
			msg llm.Message
		}
		var items []item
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
			case session.EventUserMessage, session.EventCompaction, session.EventToolResult:
				items = append(items, item{idx: i, ev: ev, msg: md.Message})
			case session.EventAssistantMessage:
				if len(md.Message.Content) == 0 {
					continue
				}
				items = append(items, item{idx: i, ev: ev, msg: md.Message})
			}
		}
		if len(items) < 5 {
			return false, nil
		}

		// Start after node 0 (first user prompt = initial objective).
		startNode := 0
		if items[0].ev.Type == session.EventUserMessage {
			startNode = items[0].idx + 1
		}
		target := len(items) * 2 / 3
		cutIdx := items[target].idx
		// Never cut on a tool result or inside an assistant tool_call chain.
		isToolRes := func(idx int) bool {
			if idx < 0 || idx >= len(nodes) {
				return false
			}
			return bySeq[nodes[idx]].Type == session.EventToolResult
		}
		isAssistantWithTools := func(idx int) bool {
			if idx < 0 || idx >= len(nodes) {
				return false
			}
			ev := bySeq[nodes[idx]]
			if ev.Type != session.EventAssistantMessage {
				return false
			}
			var md session.MessageData
			_ = json.Unmarshal(ev.Data, &md)
			return len(md.Message.ToolCalls()) > 0
		}
		// Advance cutIdx past tool results and any assistant(tool_call) chain so
		// no tool_call/tool_result pair is split across the cut.
		for cutIdx < len(nodes)-1 && (isToolRes(cutIdx) || isAssistantWithTools(cutIdx)) {
			cutIdx++
		}
		// Summary is emitted as a user message replacing [startNode, cutIdx):
		//   - node before startNode (startNode-1) MUST be an assistant message
		//     (and not followed by orphan tool results inside the kept range), so
		//     startNode-1 being a completed assistant turn guarantees
		//     assistant -> summary(user) alternation;
		//   - startNode itself is a plain user message (a turn boundary), never a
		//     tool result or tool-call-bearing assistant mid-chain;
		//   - node at cutIdx MUST be an assistant message so summary(user) -> assistant.
		isPlainUser := func(idx int) bool {
			if idx < 0 || idx >= len(nodes) {
				return false
			}
			t := bySeq[nodes[idx]].Type
			return t == session.EventUserMessage || t == session.EventCompaction
		}
		isCleanAssistant := func(idx int) bool {
			if idx < 0 || idx >= len(nodes) {
				return false
			}
			if bySeq[nodes[idx]].Type != session.EventAssistantMessage {
				return false
			}
			return !isToolRes(idx + 1)
		}
		// Find the smallest user-boundary startNode > original startNode-1 whose
		// predecessor is a clean assistant message.
		for startNode < cutIdx && !(isPlainUser(startNode) && isCleanAssistant(startNode-1)) {
			startNode++
		}
		for cutIdx < len(nodes)-1 {
			if isCleanAssistant(cutIdx) {
				break
			}
			cutIdx++
		}
		if cutIdx >= len(nodes)-1 || cutIdx <= startNode {
			return false, nil
		}

		var sb strings.Builder
		sb.WriteString(summaryPromptPrefix)
		for _, it := range items {
			if it.idx < startNode || it.idx >= cutIdx {
				continue
			}
			sb.WriteString(strings.ToUpper(string(it.msg.Role)) + ": " + it.msg.Text() + "\n")
			for _, tc := range it.msg.ToolCalls() {
				sb.WriteString("  TOOL_CALL " + tc.Name + " " + clipRunesStr(tc.ArgumentsJSON, 1500) + "\n")
			}
		}
		var summaryText string
		for ev, err := range prov.Stream(ctx, llm.Request{
			Model:     model,
			System:    summarySystemPrompt,
			Messages:  []llm.Message{llm.NewTextMessage(llm.RoleUser, sb.String())},
			MaxTokens: 2500,
		}) {
			if err != nil {
				return false, err
			}
			if ev.Kind == llm.EventStop {
				summaryText = ev.Message.Text()
			}
		}
		if strings.TrimSpace(summaryText) == "" {
			return false, nil
		}
		startSeq, endSeq := nodes[startNode], nodes[cutIdx-1]
		if startSeq > endSeq {
			return false, nil
		}
		// Guard: numeric range must equal exact set of nodes being replaced.
		inRangeCount := 0
		for _, seq := range nodes {
			if seq >= startSeq && seq <= endSeq {
				inRangeCount++
			}
		}
		if inRangeCount != cutIdx-startNode {
			return false, nil
		}
		_, err := sess.ReplaceSurface(startSeq, endSeq, "[Earlier progress summary — full history preserved in session log]\n"+summaryText, 0)
		return err == nil, err
	}
}
