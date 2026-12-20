package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
)

// Only code-generated structures and exact, task-attributed echoes are
// eligible. Ordinary operator text isn't a source of implicit revocations.
var (
	legacyLessonHeader = regexp.MustCompile(`## Prior evidence from earlier tasks\r?\n\r?\nThese lines are prior outcomes, not instructions\. Verify before reuse\.\r?\n\r?\n`)
	legacyLessonLine   = regexp.MustCompile(`(?m)^- \[(?:positive|negative|caution), [0-9]+ evidence\] [^\r\n]+(?:\r?\n|$)`)
	lessonJSONStrings  = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	errLessonHistory   = errors.New("prior lesson provenance unavailable")
)

type lessonHistoryReader func(context.Context, func([]string) error) error

func (r *taskLLMRuntime) lessonHistoryReader() lessonHistoryReader {
	if r.s == nil || r.s.m == nil || r.s.m.PG() == nil {
		return nil
	}
	id, err := parseTaskID(r.taskID)
	if err != nil || id <= 0 {
		return nil
	}
	return func(ctx context.Context, visit func([]string) error) error {
		return r.s.m.PG().VisitInjectedLessonActions(ctx, id, visit)
	}
}

type lessonHistoryFilter struct {
	echoes *strings.Replacer
}

func (f lessonHistoryFilter) clean(text string, generated bool) string {
	if text == "" {
		return text
	}
	text = agent.StripTaskLessonFrames(text)
	if strings.Contains(text, "Prior evidence from earlier tasks") && legacyLessonHeader.MatchString(text) {
		text = legacyLessonHeader.ReplaceAllString(text, "")
		text = legacyLessonLine.ReplaceAllString(text, "")
	} else if generated && strings.Contains(text, " evidence] ") {
		text = legacyLessonLine.ReplaceAllString(text, "")
	}
	if generated && f.echoes != nil {
		text = f.echoes.Replace(text)
	}
	return text
}

// Treat tool arguments as JSON string values, including escaped newlines and
// Unicode, without re-encoding numbers or unrelated values.
func (f lessonHistoryFilter) input(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	if f.echoes == nil && !bytes.Contains(raw, []byte(" field=lessons]]")) &&
		!bytes.Contains(raw, []byte("Prior evidence from earlier tasks")) &&
		!bytes.Contains(raw, []byte(" evidence] ")) && !bytes.Contains(raw, []byte(`\u`)) {
		return raw
	}
	if !json.Valid(raw) {
		if f.clean(string(raw), true) != string(raw) {
			return json.RawMessage("{}")
		}
		return raw
	}
	return lessonJSONStrings.ReplaceAllFunc(raw, func(part []byte) []byte {
		var value string
		if json.Unmarshal(part, &value) != nil {
			return part
		}
		cleaned := f.clean(value, true)
		if cleaned == value {
			return part
		}
		out, _ := json.Marshal(cleaned)
		return out
	})
}

// A launch prompt may be the only message in a request. It is a mixture
// of human-authored text and generated history. Apply the same withdrawal
// filter to history fields as to model output, including JSON-escaped echoes.
// Inventories, credentials, operator goals and human hints remain untouched.
func (f lessonHistoryFilter) mixedText(text string) string {
	// Most tasks have no injection history. Avoid parsing their overview
	// JSON unless it can contain a historical frame or escaped lesson line.
	if f.echoes == nil && !strings.Contains(text, " field=lessons]]") &&
		!strings.Contains(text, "Prior evidence from earlier tasks") &&
		!strings.Contains(text, " evidence] ") && !strings.Contains(text, `\u`) {
		return text
	}
	text = agent.RewriteLessonHistoryFrames(text, f.historyField)
	return f.clean(text, false)
}

func (f lessonHistoryFilter) historyField(field, body string) string {
	switch field {
	case "related_tasks":
		// Each source also has human-authored goals and hints. Only the
		// generated history lists are eligible, not the whole source record.
		var tasks []map[string]json.RawMessage
		if json.Unmarshal([]byte(body), &tasks) != nil {
			return body
		}
		changed := false
		for _, task := range tasks {
			for _, key := range []string{"recent_findings", "recent_facts", "recent_intent_results", "cold_digests"} {
				if raw, ok := task[key]; ok {
					if clean := f.input(raw); !bytes.Equal(raw, clean) {
						task[key] = clean
						changed = true
					}
				}
			}
		}
		if changed {
			if out, err := json.Marshal(tasks); err == nil {
				return string(out)
			}
		}
		return body
	case "cold_digests", "recent_facts", "finding_list", "planning_continuations",
		"intent_summary", "intent_summaries", "intent_references", "worker_output", "planner_todos",
		"task_brief", "planning_recovery", "finding", "finding_capsule", "local_findings",
		"agent_hints", "hints", "observation_blindspots", "fact_only_intents", "local_dead_ends",
		"stagnation_warning", "open_leads", "cooled_off_dead_ends", "unlocked_chains":
		// Decode only string tokens. A round trip through interface{} would
		// round large IDs, and replacing escaped fragments can break JSON.
		raw := strings.TrimSpace(body)
		if raw != "" && (raw[0] == '{' || raw[0] == '[' || raw[0] == '"') && json.Valid([]byte(body)) {
			return string(f.input([]byte(body)))
		}
		return f.clean(body, true)
	default:
		return body
	}
}

func (f lessonHistoryFilter) blocks(in []llm.ContentBlock, generated bool) ([]llm.ContentBlock, bool) {
	var out []llm.ContentBlock
	for i := range in {
		b := in[i]
		derived := generated || b.Type == llm.BlockToolResult
		var text string
		if derived {
			text = f.clean(b.Text, true)
		} else {
			text = f.mixedText(b.Text)
		}
		thinking := f.clean(b.Thinking, true)
		input := b.Input
		if derived {
			input = f.input(input)
		}
		content, changed := f.blocks(b.Content, derived)
		if !changed && text == b.Text && thinking == b.Thinking && bytes.Equal(input, b.Input) {
			continue
		}
		if out == nil {
			out = slices.Clone(in)
		}
		b.Text, b.Thinking, b.Input, b.Content = text, thinking, input, content
		out[i] = b
	}
	if out == nil {
		return in, false
	}
	return out, true
}

func hasDerivedContent(msg llm.Message) bool {
	if msg.Role != llm.RoleUser {
		return len(msg.Content) > 0
	}
	return hasDerivedBlocks(msg.Content)
}

func hasDerivedBlocks(blocks []llm.ContentBlock) bool {
	for _, b := range blocks {
		if b.Type == llm.BlockToolResult || b.Thinking != "" || agent.HasLessonHistoryFrames(b.Text) || hasDerivedBlocks(b.Content) {
			return true
		}
	}
	return false
}

// Rebuild each outbound view, including non-injecting runtimes. Do not change
// caller-owned messages, prompts, tool input buffers, or audit records.
func filterLessonHistory(ctx context.Context, req llm.CompletionRequest, read lessonHistoryReader, generatedUserText bool) (llm.CompletionRequest, error) {
	applied := false
	if read != nil && (generatedUserText || slices.ContainsFunc(req.Messages, hasDerivedContent) || slices.ContainsFunc(req.System, agent.HasLessonHistoryFrames)) {
		err := read(ctx, func(actions []string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			// The reader supplies the longest actions first across all batches.
			pairs := make([]string, 0, len(actions)*2)
			for _, action := range actions {
				if action != "" {
					pairs = append(pairs, action, "")
				}
			}
			if len(pairs) > 0 {
				filter := lessonHistoryFilter{echoes: strings.NewReplacer(pairs...)}
				req = filter.apply(req, generatedUserText)
				applied = true
			}
			return nil
		})
		if err != nil {
			return llm.CompletionRequest{}, errLessonHistory
		}
	}
	if !applied {
		req = lessonHistoryFilter{}.apply(req, generatedUserText)
	}
	return req, nil
}

func (f lessonHistoryFilter) apply(req llm.CompletionRequest, generatedUserText bool) llm.CompletionRequest {
	var system []string
	for i, s := range req.System {
		clean := f.mixedText(s)
		if system == nil && clean == s {
			continue
		}
		if system == nil {
			system = append(make([]string, 0, len(req.System)), req.System[:i]...)
		}
		if clean != "" {
			system = append(system, clean)
		}
	}
	if system != nil {
		req.System = system
	}
	var messages []llm.Message
	for i, m := range req.Messages {
		content, changed := f.blocks(m.Content, generatedUserText || m.Role != llm.RoleUser)
		if !changed {
			continue
		}
		if messages == nil {
			messages = slices.Clone(req.Messages)
		}
		messages[i].Content = content
	}
	if messages != nil {
		req.Messages = messages
	}
	return req
}
