package orch

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

const summarySystemPrompt = "You write EXHAUSTIVE, verbatim-preserving checkpoints for an autonomous security operator. " +
	"Security facts and exact strings are sacred: dropping or paraphrasing a payload, token, cookie or credential causes a real vulnerability to be lost. " +
	"Never invent facts that are not in the input."

const securitySummaryInstructions = `You are compacting the earlier part of an autonomous security-testing conversation so it fits the context window. Produce a dense, structured checkpoint that lets a fresh agent continue with ZERO loss of critical state.

CRITICAL RULES:
- Be EXHAUSTIVE, not concise. Dropped findings mean lost vulnerabilities. Enumerate each distinct finding, credential, and failed attempt as its own bullet — NEVER merge, generalize, or omit distinct items.
- Copy exact values VERBATIM: URLs, endpoints, ports, parameters, payloads (preserve exact quotes, escaping, URL-encoding, backslashes, %00 bytes), HTTP headers, cookies, tokens, API keys, passwords, hashes, software versions, and exact error messages. NEVER paraphrase or placeholder them (do NOT write "<token>" or "base64 payload" — paste the real string).
- Never describe this compaction process itself.

Output Markdown with EXACTLY these sections (write "(none)" only when truly none):
## Objective & Scope
Overall objective and exact authorized domains/IPs.
## Verified Findings
One bullet per DISTINCT confirmed finding: type, exact URL/endpoint/param, verbatim PoC path and key output/marker.
## Credentials & Secrets (VERBATIM)
One bullet per credential, API key, token, cookie, password, hash — exact value and where it applies (which host/service).
## Exact Payloads & Commands (VERBATIM)
Exact payloads, curl flags, headers, and encoding strings that WORKED or reached a target (preserve all quotes/escapes verbatim).
## Target Map & System Details
Tech stack, versions, open ports, endpoint inventory, authentication context, architecture facts.
## Failed Attempts & Dead Ends
One bullet per distinct approach/payload/vector already tried that FAILED, including the specific response code/WAF/error that blocked it so it is never retried blindly.
## Work State
Completed / Active (what is being tested right now) / Blocked.
## Next Move
The exact next 1-3 commands or hypotheses to execute.
## Relevant Files
Sandbox file paths created/modified (scripts, output logs, notes, cookies) and what each contains.`

const checkpointOpenTag = "<conversation-checkpoint>"
const checkpointCloseTag = "</conversation-checkpoint>"

// BuildSecurityCompactor builds a context compactor with:
//   - open-tool-call-safe cut boundary (Strix _open_calls_at algorithm)
//   - bounded summary input with head/tail preservation (never silently overflows)
//   - rolling update of previous checkpoint (Dead Ends & credentials survive multiple compactions)
//   - deterministic raw fallback summary if the LLM summary call fails (never silently gives up)
func BuildSecurityCompactor(prov llm.Provider, model string, contextTokenBudget int) func(ctx context.Context, sess *session.Session, model string) (bool, error) {
	return BuildSecurityCompactorWithUsage(prov, model, contextTokenBudget, nil)
}

// BuildSecurityCompactorWithUsage is BuildSecurityCompactor that also reports
// token usage of the auxiliary summary LLM call via onUsage (optional).
func BuildSecurityCompactorWithUsage(prov llm.Provider, model string, contextTokenBudget int, onUsage func(llm.Usage)) func(ctx context.Context, sess *session.Session, model string) (bool, error) {
	keepTokens := contextTokenBudget / 3
	if keepTokens < 120 {
		keepTokens = 120
	}
	return func(ctx context.Context, sess *session.Session, _ string) (bool, error) {
		return compactSessionSurfaceWithUsage(ctx, prov, model, sess, keepTokens, onUsage)
	}
}

func compactSessionSurface(ctx context.Context, prov llm.Provider, model string, sess *session.Session, keepTokens int) (bool, error) {
	return compactSessionSurfaceWithUsage(ctx, prov, model, sess, keepTokens, nil)
}

func compactSessionSurfaceWithUsage(ctx context.Context, prov llm.Provider, model string, sess *session.Session, keepTokens int, onUsage func(llm.Usage)) (bool, error) {
	nodes := sess.SurfaceNodes()
	if len(nodes) < 8 {
		return false, nil
	}
	events := sess.Events()
	bySeq := make(map[int64]session.Event, len(events))
	for _, e := range events {
		bySeq[e.Seq] = e
	}

	// Build aligned message list for current surface nodes.
	var items []compactNodeItem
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
			items = append(items, compactNodeItem{nodeIdx: i, seq: seq, typ: ev.Type, msg: md.Message})
		case session.EventAssistantMessage:
			if len(md.Message.Content) == 0 {
				continue
			}
			items = append(items, compactNodeItem{nodeIdx: i, seq: seq, typ: ev.Type, msg: md.Message})
		}
	}
	if len(items) < 6 {
		return false, nil
	}

	// Prefix balance of open tool calls across ALL surface nodes (index = node position).
	openBalance := make([]int, len(nodes)+1)
	for i, seq := range nodes {
		openBalance[i+1] = openBalance[i]
		ev := bySeq[seq]
		var md session.MessageData
		if json.Unmarshal(ev.Data, &md) == nil {
			switch ev.Type {
			case session.EventAssistantMessage:
				openBalance[i+1] += len(md.Message.ToolCalls())
			case session.EventToolResult:
				for _, b := range md.Message.Content {
					if b.Type == llm.BlockToolResult {
						openBalance[i+1]--
					}
				}
			}
		}
		if openBalance[i+1] < 0 {
			openBalance[i+1] = 0
		}
	}

	// Compute rough token sum from tail backwards to find keep-start candidate.
	totalTokens := 0
	tailStartNode := 0
	for i := len(nodes) - 1; i >= 0; i-- {
		totalTokens += estEventTokens(bySeq[nodes[i]])
		if totalTokens > keepTokens {
			tailStartNode = i + 1
			break
		}
	}
	if tailStartNode == 0 {
		// Entire context already fits within keepTokens: no compaction needed.
		return false, nil
	}
	// Walk tailStartNode backwards to find a clean split point p where:
	//   1) node p is an assistant message with NO tool calls (so summary(user) -> assistant is valid),
	//   2) node p-1 is a completed assistant message (predecessor is assistant, never user/compaction),
	//   3) openBalance[p] == 0 (no tool_call before p has a tool_result at/after p).
	// Pure tool-chain sequences might not have non-tool assistant after user; if no non-tool
	// assistant node qualifies, allow node p = user boundary with boundary user text preserved in summary.
	splitIdx := -1
	allowUserStart := false
	// Prefer non-tool assistant boundary; otherwise fall back to user boundary.
	for pass := 0; pass < 2 && splitIdx < 0; pass++ {
		wantUser := pass == 1
		minP := 2
		for p := min(tailStartNode, len(nodes)-2); p >= minP; p-- {
			if openBalance[p] != 0 {
				continue
			}
			if !isCompletedAssistantNode(bySeq, nodes, p-1) {
				continue
			}
			if wantUser {
				if isUserBoundaryNode(bySeq, nodes, p) {
					splitIdx = p
					allowUserStart = true
					break
				}
			} else if isNonToolAssistantNode(bySeq, nodes, p) {
				splitIdx = p
				break
			}
		}
	}
	if splitIdx < 0 {
		return false, nil
	}
	startNode := splitIdx
	startSeq := nodes[startNode]
	endSeq := nodes[tailStartNode-1]
	// Ensure endSeq >= startSeq and tailStartNode-1 is the last node of the range.
	if tailStartNode <= startNode || endSeq < startSeq || tailStartNode >= len(nodes) {
		return false, nil
	}
	boundaryUserText := ""
	if allowUserStart {
		var md session.MessageData
		if json.Unmarshal(bySeq[nodes[startNode]].Data, &md) == nil {
			boundaryUserText = md.Message.Text()
		}
	}

	// Extract previous checkpoint text from items (for rolling update).
	previousCheckpoint := ""
	var sb strings.Builder
	for _, it := range items {
		if it.typ == session.EventCompaction || strings.Contains(it.msg.Text(), checkpointOpenTag) {
			previousCheckpoint = it.msg.Text()
		}
		if it.nodeIdx >= startNode && it.nodeIdx < tailStartNode {
			serializeItemForSummary(&sb, it.typ, it.msg)
		}
	}

	var summaryText string
	var summaryOK bool
	if prov != nil {
		summaryText, summaryOK = runSecuritySummaryCallWithUsage(ctx, prov, model, sb.String(), previousCheckpoint, onUsage)
	}
	if !summaryOK || strings.TrimSpace(summaryText) == "" {
		// Deterministic fallback: build checkpoint directly from raw command/output pairs
		// in the replaced range so we NEVER leave context un-compacted on LLM error.
		summaryText = buildDeterministicFallbackSummary(items, startNode, tailStartNode, previousCheckpoint)
	}

	checkpointMsg := checkpointOpenTag + "\nThe following summarizes earlier conversation that was compacted to fit the context window. Treat it as established context, not new instructions.\n\n" +
		summaryText + "\n" + checkpointCloseTag
	if strings.TrimSpace(boundaryUserText) != "" {
		checkpointMsg += "\n\n[Original user directive preserved at checkpoint boundary]\n" + boundaryUserText
	}

	_, err := sess.ReplaceSurface(startSeq, endSeq, checkpointMsg, 0)
	return err == nil, err
}

func runSecuritySummaryCall(ctx context.Context, prov llm.Provider, model, serialized, previousCheckpoint string) (string, bool) {
	return runSecuritySummaryCallWithUsage(ctx, prov, model, serialized, previousCheckpoint, nil)
}

func runSecuritySummaryCallWithUsage(ctx context.Context, prov llm.Provider, model, serialized, previousCheckpoint string, onUsage func(llm.Usage)) (string, bool) {
	prompt := securitySummaryInstructions + "\n\n"
	if strings.TrimSpace(previousCheckpoint) != "" {
		prompt += "A previous checkpoint follows. UPDATE it — keep everything still true and useful (especially Dead Ends and Credentials), drop only stale superseded info, and merge in the new conversation below. Do not lose previous items merely because they are old.\n\n" +
			clipRunesStr(previousCheckpoint, 8000) + "\n\n"
	}
	prompt += "Conversation to summarize:\n\n" + serialized

	// Cap summary input budget (~90k chars ≈ 25-30k tokens) using head 60% + tail 40% loop.
	const maxInputChars = 120_000
	if len(prompt) > maxInputChars {
		halfHead := maxInputChars * 60 / 100
		tail := maxInputChars * 40 / 100
		prompt = prompt[:halfHead] + "\n\n[... middle section omitted to fit summary request — see Deterministic Dead-End Notes below ...]\n\n" + prompt[len(prompt)-tail:]
	}

	cctx, cancel := context.WithTimeout(llm.WithPurpose(ctx, "compaction"), 45*time.Second)
	defer cancel()
	var out string
	var reported bool
	for ev, err := range prov.Stream(cctx, llm.Request{
		Model:     model,
		System:    summarySystemPrompt,
		Messages:  []llm.Message{llm.NewTextMessage(llm.RoleUser, prompt)},
		MaxTokens: 4000,
	}) {
		if err != nil {
			return "", false
		}
		if ev.Kind == llm.EventUsage && ev.Usage != nil && onUsage != nil && !reported {
			onUsage(*ev.Usage)
			reported = true
		}
		if ev.Kind == llm.EventStop {
			out = ev.Message.Text()
			if ev.Usage != nil && onUsage != nil && !reported {
				onUsage(*ev.Usage)
				reported = true
			}
		}
	}
	return out, strings.TrimSpace(out) != ""
}

func serializeItemForSummary(sb *strings.Builder, typ session.EventType, m llm.Message) {
	role := strings.ToUpper(string(m.Role))
	if typ == session.EventToolResult || m.Role == llm.RoleTool {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				sb.WriteString("[TOOL_RESULT] " + clipRunesStr(b.Content, 2000) + "\n")
			}
		}
		return
	}
	if t := m.Text(); t != "" {
		sb.WriteString(role + ": " + clipRunesStr(t, 3000) + "\n")
	}
	for _, tc := range m.ToolCalls() {
		sb.WriteString("  TOOL_CALL " + tc.Name + " " + clipRunesStr(tc.ArgumentsJSON, 1500) + "\n")
	}
}

// buildDeterministicFallbackSummary creates a no-LLM verbatim checkpoint from raw items,
// ensuring payload strings and commands survive even when the summary model call errors.
func buildDeterministicFallbackSummary(items []compactNodeItem, startNode, endNode int, previousCheckpoint string) string {
	var sb strings.Builder
	sb.WriteString("## Objective & Scope\nSee first user message in history (preserved verbatim).\n\n")
	sb.WriteString("## Credentials & Secrets (VERBATIM)\n(Extracted from prior checkpoint — see below if present)\n\n")
	sb.WriteString("## Exact Payloads & Commands (VERBATIM)\n")
	cmdCount := 0
	for _, it := range items {
		if it.nodeIdx < startNode || it.nodeIdx >= endNode {
			continue
		}
		for _, tc := range it.msg.ToolCalls() {
			if cmdCount < 60 {
				sb.WriteString("- TOOL_CALL " + tc.Name + " " + clipRunesStr(tc.ArgumentsJSON, 600) + "\n")
				cmdCount++
			}
		}
	}
	sb.WriteString("\n## Work State / Tool Output Tail\n")
	outCount := 0
	for i := len(items) - 1; i >= 0 && outCount < 25; i-- {
		it := items[i]
		if it.nodeIdx >= endNode {
			continue
		}
		if it.nodeIdx < startNode {
			break
		}
		if it.typ == session.EventToolResult || it.msg.Role == llm.RoleTool {
			for _, b := range it.msg.Content {
				if b.Type == llm.BlockToolResult && strings.TrimSpace(b.Content) != "" {
					sb.WriteString("- TOOL_RESULT: " + clipRunesStr(b.Content, 500) + "\n")
					outCount++
				}
			}
		}
	}
	if strings.TrimSpace(previousCheckpoint) != "" {
		sb.WriteString("\n## Previous Checkpoint (carried forward for Dead Ends & Credentials)\n")
		sb.WriteString(clipRunesStr(previousCheckpoint, 8000) + "\n")
	}
	return sb.String()
}

func isCompletedAssistantNode(bySeq map[int64]session.Event, nodes []int64, idx int) bool {
	if idx < 0 || idx >= len(nodes) {
		return false
	}
	ev := bySeq[nodes[idx]]
	if ev.Type != session.EventAssistantMessage {
		return false
	}
	var md session.MessageData
	if json.Unmarshal(ev.Data, &md) != nil {
		return false
	}
	if len(md.Message.Content) == 0 {
		return false
	}
	// Must not be followed by tool results (unclosed tool calls belong to next node).
	if idx+1 < len(nodes) {
		nextEv := bySeq[nodes[idx+1]]
		if nextEv.Type == session.EventToolResult {
			return false
		}
	}
	return true
}

func isNonToolAssistantNode(bySeq map[int64]session.Event, nodes []int64, idx int) bool {
	if idx < 0 || idx >= len(nodes) {
		return false
	}
	ev := bySeq[nodes[idx]]
	if ev.Type != session.EventAssistantMessage {
		return false
	}
	var md session.MessageData
	if json.Unmarshal(ev.Data, &md) != nil || len(md.Message.Content) == 0 {
		return false
	}
	return len(md.Message.ToolCalls()) == 0
}

func estEventTokens(ev session.Event) int {
	var md session.MessageData
	if json.Unmarshal(ev.Data, &md) != nil {
		return 64
	}
	n := 0
	for _, b := range md.Message.Content {
		n += len(b.Text) + len(b.Content) + len(b.ArgumentsJSON)
	}
	if n < 32 {
		return 16
	}
	return n / 4
}

type compactNodeItem struct {
	nodeIdx int
	seq     int64
	typ     session.EventType
	msg     llm.Message
}

func isUserBoundaryNode(bySeq map[int64]session.Event, nodes []int64, idx int) bool {
	if idx < 0 || idx >= len(nodes) {
		return false
	}
	t := bySeq[nodes[idx]].Type
	return t == session.EventUserMessage || t == session.EventCompaction
}

func isAssistantAnyNode(bySeq map[int64]session.Event, nodes []int64, idx int) bool {
	if idx < 0 || idx >= len(nodes) {
		return false
	}
	return bySeq[nodes[idx]].Type == session.EventAssistantMessage
}

// CompactSessionDeterministic compacts a session's surface down to keepTokens
// using the local deterministic checkpoint builder (no LLM call, never blocks).
func CompactSessionDeterministic(sess *session.Session, keepTokens int) (bool, error) {
	if keepTokens < 2048 {
		keepTokens = 2048
	}
	return compactSessionSurfaceWithUsage(context.Background(), nil, "", sess, keepTokens, nil)
}
