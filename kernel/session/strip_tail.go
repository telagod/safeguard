package session

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/telagod/safeguard/kernel/llm"
)

// StripUserTextTails removes trailing legacy context blocks (identified by
// marker, e.g. the Bot "current state snapshot" that used to be concatenated
// into user prompts and persisted into session history) from every user
// message in the JSONL log, keeping Seq and SurfaceOp untouched so tool
// call/result pairing and compaction ranges stay intact. Returns true if
// any line was rewritten.
func StripUserTextTails(path string, markers ...string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	lines := splitLines(raw)
	out := make([]byte, 0, len(raw))
	changed := false
	for _, ln := range lines {
		if len(ln) == 0 {
			continue
		}
		var ev Event
		if json.Unmarshal(ln, &ev) != nil {
			continue
		}
		if ev.Type == EventUserMessage {
			var md MessageData
			if json.Unmarshal(ev.Data, &md) == nil {
				for _, m := range markers {
					for bi := range md.Message.Content {
						blk := &md.Message.Content[bi]
						if blk.Type != llm.BlockText {
							continue
						}
						if idx := strings.LastIndex(blk.Text, "\n\n"+m); idx >= 0 {
							blk.Text = strings.TrimRight(blk.Text[:idx], "\n")
							changed = true
						}
					}
				}
				if nb, merr := json.Marshal(md); merr == nil {
					ev.Data = nb
				}
			}
		}
		b, merr := json.Marshal(ev)
		if merr != nil {
			continue
		}
		out = append(out, b...)
		out = append(out, '\n')
	}
	if !changed {
		return false
	}
	// Keep original file permissions; write atomically via temp rename.
	tmp := path + ".strip.tmp"
	if werr := os.WriteFile(tmp, out, 0o600); werr != nil {
		return false
	}
	if rerr := os.Rename(tmp, path); rerr != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}
