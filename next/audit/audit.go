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
	"time"

	"github.com/telagod/safeguard/next/store"
)

// Sink persists parsed egress rows (implemented by *store.Store).
type Sink interface {
	InsertEgressEvent(ctx context.Context, e *store.EgressEvent) (bool, error)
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
	// Start from the end of existing file so pre-existing rows are never replayed.
	if st, err := os.Stat(tl.path); err == nil {
		t.mu.Lock()
		if t.offsets[tl.runID] == 0 {
			t.offsets[tl.runID] = st.Size()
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
	f, err := os.Open(tl.path)
	if err != nil {
		return
	}
	defer f.Close()
	t.mu.Lock()
	off := t.offsets[tl.runID]
	t.mu.Unlock()
	st, err := f.Stat()
	if err != nil || st.Size() <= off {
		return
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return
	}
	r := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			// Partial line: rewind to the line start next time.
			break
		}
		off += int64(len(line))
		t.handleLine(ctx, tl.runID, strings.TrimSpace(line))
	}
	t.mu.Lock()
	t.offsets[tl.runID] = off
	t.mu.Unlock()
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
