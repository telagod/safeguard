// Package audit tails the runner's per-task egress audit logs
// (<auditRoot>/<taskID>/egress.jsonl) into v2_egress_events and pushes live
// egress events to the manager's event stream.
package audit

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/telagod/safeguard/next/store"
)

// Sink persists parsed egress rows (implemented by *store.Store).
type Sink interface {
	InsertEgressEvent(ctx context.Context, e *store.EgressEvent) (bool, error)
}

// BatchSink is an optional extension for batched INSERT (avoids per-row roundtrips).
type BatchSink interface {
	InsertEgressEventsBatch(ctx context.Context, rows []*store.EgressEvent) ([]bool, error)
}

// OnEvent receives each newly inserted row (live SSE fan-out).
type OnEvent func(e *store.EgressEvent)

// Tailed represents one run's egress log tailer.
type Tailed struct {
	runID string
	path  string
	stop  chan struct{}
	once  sync.Once
	done  chan struct{}
	ino   uint64
}

// Tailer tracks and tails egress.jsonl files per run.
type Tailer struct {
	auditRoot string
	sink      Sink
	onEvent   OnEvent

	mu      sync.Mutex
	tails   map[string]*Tailed
	offsets map[string]int64
}

// New builds a Tailer. auditRoot is the runner's host audit root (same path
// the runner uses as SAFEGUARD_AUDIT_ROOT); task ID == run ID.
func New(auditRoot string, sink Sink, onEvent OnEvent) *Tailer {
	return &Tailer{auditRoot: auditRoot, sink: sink, onEvent: onEvent, tails: map[string]*Tailed{}, offsets: map[string]int64{}}
}

// Path returns the audit log path for a run.
func (t *Tailer) Path(runID string) string {
	return filepath.Join(t.auditRoot, runID, "egress.jsonl")
}

// Start begins tailing one run's egress log until ctx is done or the run ends.
// It returns immediately; a final read happens when ctx is cancelled.
func (t *Tailer) Start(ctx context.Context, runID string) {
	if t.auditRoot == "" {
		return
	}
	t.mu.Lock()
	if _, ok := t.tails[runID]; ok {
		t.mu.Unlock()
		return
	}
	tl := &Tailed{runID: runID, path: t.Path(runID), stop: make(chan struct{}), done: make(chan struct{})}
	delete(t.offsets, runID)
	t.tails[runID] = tl
	t.mu.Unlock()
	go t.loop(ctx, tl)
}

// Stop stops tailing one run (waiting for the final read).
func (t *Tailer) Stop(runID string) {
	t.mu.Lock()
	tl := t.tails[runID]
	delete(t.tails, runID)
	t.mu.Unlock()
	if tl != nil {
		tl.once.Do(func() { close(tl.stop) })
		<-tl.done
	}
}

// StopAll stops every tailer.
func (t *Tailer) StopAll() {
	t.mu.Lock()
	ids := make([]string, 0, len(t.tails))
	for id := range t.tails {
		ids = append(ids, id)
	}
	t.mu.Unlock()
	for _, id := range ids {
		t.Stop(id)
	}
}

func (t *Tailer) loop(ctx context.Context, tl *Tailed) {
	defer close(tl.done)
	defer func() {
		t.mu.Lock()
		// Only remove map entry if it still points to THIS tailer instance.
		if cur, ok := t.tails[tl.runID]; ok && cur == tl {
			delete(t.tails, tl.runID)
			delete(t.offsets, tl.runID)
		}
		t.mu.Unlock()
	}()
	// Start from the end of existing file so pre-existing rows are never replayed.
	if st, err := os.Stat(tl.path); err == nil {
		t.mu.Lock()
		if _, set := t.offsets[tl.runID]; !set {
			t.offsets[tl.runID] = st.Size()
			tl.ino = fileIno(st)
		}
		t.mu.Unlock()
	}
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	for {
		t.readNew(ctx, tl)
		select {
		case <-ctx.Done():
			t.readNew(context.Background(), tl)
			return
		case <-tl.stop:
			t.readNew(context.Background(), tl)
			return
		case <-tick.C:
		}
	}
}

// readNew reads complete lines appended since the last offset. A partial line
// (no trailing newline) is left for the next tick.
func (t *Tailer) readNew(ctx context.Context, tl *Tailed) {
	t.mu.Lock()
	knownOff, hasOff := t.offsets[tl.runID]
	knownIno := tl.ino
	t.mu.Unlock()

	f, err := os.Open(tl.path)
	if err != nil {
		return
	}
	st, serr := f.Stat()
	f.Close()
	if serr != nil {
		return
	}
	curIno := fileIno(st)
	if !hasOff || curIno != knownIno || st.Size() < knownOff {
		// Rotated or truncated: drain .1 remainder from old offset, then read fresh file from 0.
		_ = t.readLinesFrom(ctx, tl.runID, tl.path+".1", knownOff) // drain tail of rotated file (deduped in DB)
		knownOff = 0
	}
	newOff := t.readLinesFrom(ctx, tl.runID, tl.path, knownOff)
	t.mu.Lock()
	tl.ino = curIno
	if cur, ok := t.offsets[tl.runID]; !ok || curIno != knownIno || cur < newOff {
		t.offsets[tl.runID] = newOff
	}
	t.mu.Unlock()
}

func (t *Tailer) readLinesFrom(ctx context.Context, runID, path string, startOff int64) int64 {
	f, err := os.Open(path)
	if err != nil {
		return startOff
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= startOff {
		return startOff
	}
	if _, err := f.Seek(startOff, io.SeekStart); err != nil {
		return startOff
	}
	r := bufio.NewReaderSize(f, 64*1024)
	off := startOff
	type item struct {
		lineLen int64
		text    string
	}
	var batch []item
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		lines := make([]string, len(batch))
		for i, b := range batch {
			lines[i] = b.text
		}
		if !t.flushLines(ctx, runID, lines) {
			return false
		}
		for _, b := range batch {
			off += b.lineLen
		}
		batch = batch[:0]
		return true
	}
	for {
		line, rerr := r.ReadString('\n')
		if rerr != nil {
			break
		}
		batch = append(batch, item{lineLen: int64(len(line)), text: strings.TrimSpace(line)})
		if len(batch) >= 200 {
			if !flush() {
				return off
			}
		}
	}
	_ = flush()
	return off
}

// flushLines persists a batch and fires onEvent for newly inserted rows; returns
// false if DB write failed (caller then leaves offset unchanged so lines retry).
func (t *Tailer) flushLines(ctx context.Context, runID string, lines []string) bool {
	evs := make([]*store.EgressEvent, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		var l logLine
		if json.Unmarshal([]byte(line), &l) != nil {
			continue
		}
		evs = append(evs, &store.EgressEvent{
			RunID: runID, TS: l.TS, Host: l.Host, Port: l.Port, ResolvedIP: l.ResolvedIP,
			Protocol: l.Protocol, Decision: l.Decision, Bytes: l.Bytes, UpstreamID: l.UpstreamID,
			ErrorCode: l.ErrorCode, Attempts: l.Attempts, StatusCode: l.StatusCode,
		})
	}
	if len(evs) == 0 {
		return true
	}
	if t.sink != nil {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if bs, ok := t.sink.(BatchSink); ok {
			inserted, err := bs.InsertEgressEventsBatch(cctx, evs)
			if err != nil {
				return false
			}
			if t.onEvent != nil {
				for i, e := range evs {
					if i < len(inserted) && inserted[i] {
						t.onEvent(e)
					}
				}
			}
			return true
		}
		for _, e := range evs {
			ok, err := t.sink.InsertEgressEvent(cctx, e)
			if err != nil {
				return false
			}
			if t.onEvent != nil && ok {
				t.onEvent(e)
			}
		}
		return true
	}
	if t.onEvent != nil {
		for _, e := range evs {
			t.onEvent(e)
		}
	}
	return true
}

type logLine struct {
	TaskID     string `json:"task_id"`
	TS         string `json:"ts"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	ResolvedIP string `json:"resolved_ip"`
	Protocol   string `json:"protocol"`
	Decision   string `json:"decision"`
	Bytes      int64  `json:"bytes"`
	UpstreamID string `json:"upstream_id"`
	ErrorCode  string `json:"error_code"`
	Attempts   int    `json:"attempts"`
	StatusCode int    `json:"status_code"`
}

func (t *Tailer) handleLine(ctx context.Context, runID, line string) {
	if line == "" {
		return
	}
	var l logLine
	if json.Unmarshal([]byte(line), &l) != nil {
		return
	}
	e := &store.EgressEvent{
		RunID: runID, TS: l.TS, Host: l.Host, Port: l.Port, ResolvedIP: l.ResolvedIP,
		Protocol: l.Protocol, Decision: l.Decision, Bytes: l.Bytes, UpstreamID: l.UpstreamID,
		ErrorCode: l.ErrorCode, Attempts: l.Attempts, StatusCode: l.StatusCode,
	}
	inserted := true
	if t.sink != nil {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ok, err := t.sink.InsertEgressEvent(cctx, e)
		cancel()
		if err != nil {
			return
		}
		inserted = ok
	}
	if t.onEvent != nil && inserted {
		t.onEvent(e)
	}
}

// Reset clears the byte offset for a run (e.g. after re-creating the log).
func (t *Tailer) Reset(runID string) {
	t.mu.Lock()
	delete(t.offsets, runID)
	t.mu.Unlock()
}

func fileIno(fi os.FileInfo) uint64 {
	if sys := fi.Sys(); sys != nil {
		if st, ok := sys.(*syscall.Stat_t); ok {
			return st.Ino
		}
	}
	return 0
}
