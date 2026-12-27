package preset

import (
	"context"
	"strings"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

// buildBasicCompactor summarizes older surface messages into one summary user
// message when context overflows. Only mounted when `compaction-basic` row is
// enabled in the preset (absent from `minimal`).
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
		// Summarize the older two-thirds of the surface, keeping the most recent
		// third verbatim so current tool context stays fresh.
		cutIdx := len(nodes) * 2 / 3
		// Never split in the middle of a tool-result chain: advance cutIdx forward
		// until the next node is NOT a tool/result (so assistant->tool adjacency holds).
		for cutIdx < len(nodes)-1 {
			ev := bySeq[nodes[cutIdx]]
			if ev.Type != session.EventToolResult {
				break
			}
			cutIdx++
		}
		if cutIdx == 0 || cutIdx >= len(nodes)-1 {
			return false, nil
		}
		msgs := sess.DeriveMessages()
		if len(msgs) < len(nodes) {
			return false, nil
		}
		old := msgs[:cutIdx]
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
			} else if ev.Kind == llm.EventTextDelta {
				_ = ev
			}
		}
		if summaryText == "" {
			return false, nil
		}
		startSeq := nodes[0]
		endSeq := nodes[cutIdx-1]
		_, err := sess.ReplaceSurface(startSeq, endSeq, "[Conversation summary — replaces earlier history]\n"+summaryText, 0)
		return err == nil, err
	}
}
