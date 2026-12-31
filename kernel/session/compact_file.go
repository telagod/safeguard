package session

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

// CompactLogFile compacts a JSONL session file on disk by collapsing the oldest
// surface messages into a single summary user message while keeping at least
// keepSurface trailing surface nodes. The cut point is always placed immediately
// before a real user message (role=user, not a tool result), so tool call/result
// pairs never straddle the cut boundary.
//
// Writes atomically via .compact.tmp -> fsync -> rename with 0600 permissions.
// Caller must guarantee no writer holds the file open concurrently.
func CompactLogFile(path string, keepSurface int) (bool, int64, error) {
	st, err := os.Stat(path)
	if err != nil || st.Size() == 0 {
		return false, 0, err
	}
	sess, err := Open(path)
	if err != nil {
		return false, 0, err
	}
	nodes := sess.SurfaceNodes()
	bySeq := map[int64]Event{}
	for _, e := range sess.Events() {
		bySeq[e.Seq] = e
	}
	_ = sess.Close()

	if len(nodes) <= keepSurface+2 {
		return false, 0, nil
	}
	msgOf := func(seq int64) (llm.Message, bool) {
		ev, ok := bySeq[seq]
		if !ok {
			return llm.Message{}, false
		}
		var md MessageData
		if json.Unmarshal(ev.Data, &md) != nil {
			return llm.Message{}, false
		}
		return md.Message, true
	}

	// Choose earliest cut index such that:
	//  - enough nodes remain (>= keepSurface)
	//  - message at cut index is a genuine user turn (RoleUser and Text non-empty or non-tool)
	//  - we actually collapse a meaningful prefix (>= 4 nodes)
	cutIdx := -1
	for i := 4; i <= len(nodes)-keepSurface; i++ {
		m, ok := msgOf(nodes[i])
		if ok && m.Role == llm.RoleUser && m.Text() != "" {
			cutIdx = i
			break
		}
	}
	if cutIdx < 0 {
		return false, 0, nil // no clean user-turn boundary; never risk orphan tool pairs
	}

	var sb strings.Builder
	sb.WriteString("【早期对话历史已压缩为摘要】\n")
	count := 0
	for _, seq := range nodes[:cutIdx] {
		m, ok := msgOf(seq)
		if !ok {
			continue
		}
		switch m.Role {
		case llm.RoleUser, llm.RoleAssistant:
			txt := strings.TrimSpace(m.Text())
			if txt == "" {
				continue
			}
			count++
			if count <= 80 {
				if len(txt) > 320 {
					txt = txt[:320] + "…"
				}
				sb.WriteString("- ")
				sb.WriteString(string(m.Role))
				sb.WriteString(": ")
				sb.WriteString(txt)
				sb.WriteByte('\n')
			}
		}
	}
	sb.WriteString("（压缩前的原始细节已归档；后续以当前对话和状态快照为准）")

	type item struct {
		typ  EventType
		turn int
		msg  llm.Message
	}
	compact := []item{{typ: EventCompaction, turn: 0, msg: llm.NewTextMessage(llm.RoleUser, sb.String())}}
	for _, seq := range nodes[cutIdx:] {
		ev, ok := bySeq[seq]
		if !ok {
			continue
		}
		m, ok := msgOf(seq)
		if !ok || len(m.Content) == 0 {
			continue
		}
		switch ev.Type {
		case EventUserMessage, EventCompaction, EventAssistantMessage, EventToolResult:
			compact = append(compact, item{typ: ev.Type, turn: ev.Turn, msg: m})
		}
	}

	tmp := path + ".compact.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return false, 0, err
	}
	now := time.Now().UTC()
	for i, it := range compact {
		ev := Event{
			Seq: int64(i + 1), Time: now, Type: it.typ, Turn: it.turn,
			SurfaceOp: AppendSurface, Data: mustMarshalMessageData(it.msg),
		}
		line, jerr := json.Marshal(ev)
		if jerr != nil {
			continue
		}
		if _, werr := out.Write(append(line, '\n')); werr != nil {
			out.Close()
			os.Remove(tmp)
			return false, 0, werr
		}
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return false, 0, err
	}
	out.Close()
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false, 0, err
	}
	newSz := int64(0)
	if fi, err := os.Stat(path); err == nil {
		newSz = fi.Size()
	}
	// Ensure non-negative sanity.
	freed := st.Size() - newSz
	if freed < 0 {
		freed = 0
	}
	return true, freed, nil
}

func mustMarshalMessageData(m llm.Message) json.RawMessage {
	b, err := json.Marshal(MessageData{Message: m})
	if err != nil {
		return json.RawMessage(fmt.Sprintf(`{"message":{"role":"user","content":[{"type":"text","text":"%d"}]}}`, 0))
	}
	return b
}
