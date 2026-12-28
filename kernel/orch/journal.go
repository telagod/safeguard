package orch

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

// Journal event types recorded in run.jsonl.
const (
	JRunStart         = "run_start"
	JRoundStart       = "round_start"
	JRoundEnd         = "round_end"
	JRoundInterrupted = "round_interrupted"
	JRestart          = "restart"
	JClaim            = "claim"
	JVerdict          = "verdict"
	JForkStart        = "fork_start"
	JForkEnd          = "fork_end"
	JRunEnd           = "run_end"
)

// JournalEvent is one line in the append-only orchestration log.
type JournalEvent struct {
	Seq  int64           `json:"seq"`
	Time time.Time       `json:"time"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Journal is an append-only JSONL file that fsyncs every record before
// returning, so an abrupt process exit can resume without losing committed
// verdicts or re-running closed rounds blindly.
type Journal struct {
	mu     sync.Mutex
	path   string
	f      *os.File
	next   int64
	closed bool
}

// OpenJournal opens or creates the journal at path and replays existing lines.
// A trailing partial line (not terminated by '\n') is truncated so subsequent
// appends stay line-aligned.
func OpenJournal(path string) (*Journal, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	j := &Journal{path: path, f: f}
	raw0, err := io.ReadAll(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	validLen := 0
	corruptAt := -1
	var maxSeq int64
	openRounds := map[int]bool{}
	raw := raw0
	for len(raw) > 0 {
		idx := bytes.IndexByte(raw, '\n')
		if idx < 0 {
			// Torn tail: discard it.
			break
		}
		line := bytes.TrimSpace(raw[:idx])
		validLen += idx + 1
		raw = raw[idx+1:]
		if len(line) == 0 {
			continue
		}
		var ev JournalEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			// Corrupt complete line: preserve the original journal first, then
			// truncate from this line onward so subsequent appends stay aligned.
			corruptAt = validLen - idx - 1
			validLen -= idx + 1
			break
		}
		if ev.Seq > maxSeq {
			maxSeq = ev.Seq
		}
		switch ev.Type {
		case JRoundStart:
			var rd roundStartData
			if json.Unmarshal(ev.Data, &rd) == nil {
				openRounds[rd.Round] = true
			}
		case JRoundEnd, JRoundInterrupted:
			var rd roundStartData
			if json.Unmarshal(ev.Data, &rd) == nil {
				delete(openRounds, rd.Round)
			}
		}
	}
	if corruptAt >= 0 {
		// Preserve the full original (pre-truncation) journal for manual
		// inspection before overwriting it below.
		_ = os.WriteFile(path+".corrupt.bak", raw0, 0o600)
	}
	if fi, err := f.Stat(); err == nil && fi.Size() != int64(validLen) {
		if err := f.Truncate(int64(validLen)); err != nil {
			f.Close()
			return nil, err
		}
	}
	if _, err := f.Seek(int64(validLen), io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	j.next = maxSeq + 1
	return j, nil
}

// Path returns the journal file path.
func (j *Journal) Path() string { return j.path }

// Append writes one JSON line and fsyncs it before returning.
func (j *Journal) Append(typ string, payload any) (JournalEvent, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return JournalEvent{}, errors.New("journal is closed")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return JournalEvent{}, err
	}
	ev := JournalEvent{Seq: j.next, Time: time.Now().UTC(), Type: typ, Data: data}
	b, err := json.Marshal(ev)
	if err != nil {
		return JournalEvent{}, err
	}
	b = append(b, '\n')
	// Reserve the sequence number BEFORE writing so even a failed Sync can
	// never cause a later Append to reuse the same Seq number.
	j.next++
	n, werr := j.f.Write(b)
	if werr == nil && n != len(b) {
		werr = io.ErrShortWrite
	}
	if werr != nil {
		return JournalEvent{}, werr
	}
	if err := j.f.Sync(); err != nil {
		return JournalEvent{}, err
	}
	return ev, nil
}

// ReadJournal reads all complete JSONL events from path (for replay/recovery).
func ReadJournal(path string) ([]JournalEvent, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []JournalEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev JournalEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			// Truncated/corrupt tail line: ignore remainder.
			break
		}
		out = append(out, ev)
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return out, err
	}
	return out, nil
}

// Close flushes and closes the journal file.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	_ = j.f.Sync()
	return j.f.Close()
}

type roundStartData struct {
	Round       int    `json:"round"`
	SessionPath string `json:"session_path"`
}

type verdictJournalData struct {
	Key      string    `json:"key"`
	Verdicts []Verdict `json:"verdicts"`
}
