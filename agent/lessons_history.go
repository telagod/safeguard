package agent

import (
	"regexp"
	"strings"
)

// Recognize code-owned lesson frames, including copies in fields that have
// already passed through dataMarkerNeutraliser. A different data field or
// nonce cannot close the lesson. Never modify the stored message.
var historicalLessonOpen = regexp.MustCompile(`\[\[(SAFEGUARD_DATA|safeguard-data-marker-removed) nonce=([0-9a-f]{32}) field=lessons\]\]`)

func StripTaskLessonFrames(text string) string {
	if !strings.Contains(text, " field=lessons]]") {
		return text
	}
	var out strings.Builder
	for {
		m := historicalLessonOpen.FindStringSubmatchIndex(text)
		if m == nil {
			break
		}
		nonce := text[m[4]:m[5]]
		prefix := text[:m[0]]
		intro := (dataEnvelope{nonce: nonce}).intro() + "\n\n"
		end := dataClosePrefix + nonce + "]]"
		if text[m[2]:m[3]] != dataMarkerStem {
			intro = dataMarkerNeutraliser.Replace(intro)
			end = dataMarkerNeutraliser.Replace(end)
		}
		prefix = strings.TrimSuffix(prefix, intro)
		prefix = strings.TrimSuffix(prefix, strings.TrimPrefix(intro, "\n\n"))
		out.WriteString(prefix)
		text = text[m[1]:]
		i := strings.Index(text, end)
		if i < 0 {
			return out.String()
		} // truncated copy is still derived data
		text = text[i+len(end):]
	}
	if out.Len() == 0 {
		return text
	}
	out.WriteString(text)
	return out.String()
}

// Planner and worker launch messages carry operator words and generated
// history in the same user message. Only touch complete, code-owned fields
// of a recognized envelope. Requiring its introduction and matching nonce
// keeps ordinary operator prose and unrelated marker examples untouched.
const historyIntroPrefix = "[Data envelope (code-owned)]: this message's nonce is "

var historicalDataMarker = regexp.MustCompile(
	regexp.QuoteMeta(historyIntroPrefix) + `([0-9a-f]{32})\.|` +
		regexp.QuoteMeta(dataOpenPrefix) + `([0-9a-f]{32}) field=([a-z_]+)\]\]\r?\n|` +
		regexp.QuoteMeta(dataClosePrefix) + `([0-9a-f]{32})\]\]`)

// HasLessonHistoryFrames is a cheap precheck for a mixed-origin message.
// A matching prefix alone never authorizes a rewrite.
func HasLessonHistoryFrames(text string) bool {
	return strings.Contains(text, historyIntroPrefix) && strings.Contains(text, dataOpenPrefix)
}

// RewriteLessonHistoryFrames preserves the envelope itself and all text
// outside it. Scan once even for a malformed sequence of unmatched markers.
func RewriteLessonHistoryFrames(text string, clean func(field, body string) string) string {
	if !HasLessonHistoryFrames(text) {
		return text
	}
	var out strings.Builder
	var nonce, field string
	var copied, body int
	for at := 0; at < len(text); {
		m := historicalDataMarker.FindStringSubmatchIndex(text[at:])
		if m == nil {
			break
		}
		start, end := at+m[0], at+m[1]
		switch {
		case m[2] >= 0:
			id := text[at+m[2] : at+m[3]]
			intro := strings.TrimPrefix((dataEnvelope{nonce: id}).intro(), "\n\n")
			if strings.HasPrefix(text[start:], intro) {
				nonce, field = id, ""
				end = start + len(intro)
			}
		case m[4] >= 0:
			field = ""
			if text[at+m[4]:at+m[5]] == nonce {
				field = text[at+m[6] : at+m[7]]
				body = end
			}
		default:
			if field != "" && text[at+m[8]:at+m[9]] == nonce && start > body && text[start-1] == '\n' {
				stop := start - 1
				if stop > body && text[stop-1] == '\r' {
					stop--
				}
				original := text[body:stop]
				if cleaned := clean(field, original); cleaned != original {
					out.WriteString(text[copied:body])
					// Removal must never create a new data marker across a join.
					out.WriteString(dataMarkerNeutraliser.Replace(cleaned))
					copied = stop
				}
			}
			field = ""
		}
		at = end
	}
	if copied == 0 {
		return text
	}
	out.WriteString(text[copied:])
	return out.String()
}
