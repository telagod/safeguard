package llmrec

import (
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
)

// The normalized view is a diagnostic mirror. Give the answer and thinking
// separate budgets so a long reasoning stream cannot hide the answer. The
// provider's message and every event pass through unchanged.
type traceField struct {
	b         strings.Builder
	truncated bool
}

func (f *traceField) append(s string) {
	if f.truncated {
		return
	}
	left := maxAttemptBody - f.b.Len()
	if len(s) > left {
		f.truncated = true
		s = s[:left]
	}
	f.b.WriteString(s)
}

func (f *traceField) text() string {
	s := f.b.String()
	// A Unicode scalar can span several stream chunks. Drop an unfinished
	// scalar at the recording boundary only after assembling all events.
	if f.truncated && len(s) > 0 {
		for i := len(s) - 1; i >= max(0, len(s)-utf8.UTFMax); i-- {
			if utf8.RuneStart(s[i]) {
				if !utf8.FullRuneInString(s[i:]) {
					return s[:i]
				}
				break
			}
		}
	}
	return s
}

type responseTrace struct{ answer, thinking traceField }

func (t *responseTrace) collect(msg llm.Message) {
	for _, block := range msg.Content {
		switch block.Type {
		case llm.BlockText:
			t.answer.append(block.Text)
		case llm.BlockThinking:
			t.thinking.append(block.Thinking)
		}
	}
}

func (t *responseTrace) describe(resp map[string]any, capt *Capture) {
	resp["text"] = t.answer.text()
	if thinking := t.thinking.text(); thinking != "" {
		resp["thinking"] = thinking
	}
	var clipped []string
	if t.answer.truncated {
		clipped = append(clipped, "text")
	}
	if t.thinking.truncated {
		clipped = append(clipped, "thinking")
	}
	raw, attempts := capt.truncated()
	if raw {
		clipped = append(clipped, "raw_response")
	}
	if attempts {
		clipped = append(clipped, "http_attempts")
	}
	if len(clipped) > 0 {
		resp["trace_truncated"] = clipped
	}
}

// A raw capture can end partway through a UTF-8 scalar or contain a NUL.
// PostgreSQL rejects these TEXT values. Preserve valid wire data verbatim,
// flag any repairs, and never discard the entire diagnostic row for one byte.
func traceWireText(body, key string, repaired *[]string) string {
	if utf8.ValidString(body) && !strings.ContainsRune(body, 0) {
		return body
	}
	*repaired = append(*repaired, key)
	body = strings.ToValidUTF8(body, "\uFFFD")
	return strings.ReplaceAll(body, "\x00", "\uFFFD")
}
