// Package session implements an append-only JSONL session log with a
// model-visible surface projection.
//
// Design mirrors DSH's session surface rule: the append-only log is the
// durable source of truth. Only user/message, assistant/message and
// tool/result events marked with a SurfaceOp enter the model-visible surface.
// Replace operations shadow a range of surface nodes (used by compaction),
// while the underlying log retains the full transcript.
package session

import (
	"bufio"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

// EventType identifies a session log event.
type EventType string

const (
	EventTurnStart        EventType = "turn/start"
	EventTurnEnd          EventType = "turn/end"
	EventStepStart        EventType = "step/start"
	EventStepEnd          EventType = "step/end"
	EventUserMessage      EventType = "user/message"
	EventAssistantMessage EventType = "assistant/message"
	EventToolCall         EventType = "tool/call"
	EventToolResult       EventType = "tool/result"
	EventRequestHeader    EventType = "request/header"
	EventCompaction       EventType = "compaction/summary"
)

// SurfaceOp marks how a surface-eligible event joins the model-visible surface.
type SurfaceOp struct {
	Op    string `json:"op"`              // "append" | "replace"
	Start int64  `json:"start,omitempty"` // inclusive seq for replace
	End   int64  `json:"end,omitempty"`   // inclusive seq for replace
}

// AppendSurface appends to the surface at its own position.
var AppendSurface = &SurfaceOp{Op: "append"}

// ReplaceSurface shadows surface nodes in [start, end] (inclusive).
func ReplaceSurface(start, end int64) *SurfaceOp {
	return &SurfaceOp{Op: "replace", Start: start, End: end}
}

// TurnEndReason describes why a turn ended.
type TurnEndReason struct {
	Kind   string `json:"kind"` // completed | max-tokens | aborted | error | blocked
	Error  string `json:"error,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Event is one durable record in the session log.
type Event struct {
	Seq       int64           `json:"seq"`
	Time      time.Time       `json:"time"`
	Type      EventType       `json:"type"`
	Turn      int             `json:"turn,omitempty"`
	Step      int             `json:"step,omitempty"`
	SurfaceOp *SurfaceOp      `json:"surface_op,omitempty"`
	Data      json.RawMessage `json:"data"`
}

// MessageData is the payload stored inside surface message events.
type MessageData struct {
	Message llm.Message `json:"message"`
	Usage   *llm.Usage  `json:"usage,omitempty"`
}

// ToolCallData records a dispatched tool call in the log (for audit/UI).
type ToolCallData struct {
	Turn      int    `json:"turn"`
	Step      int    `json:"step"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// AppendOption customizes event placement on the surface.
type AppendOption func(*appendConfig)

type appendConfig struct {
	surface *SurfaceOp
	turn    int
	step    int
}

// WithSurface marks a message-producing event as surface-visible.
func WithSurface(op *SurfaceOp, turn, step int) AppendOption {
	return func(c *appendConfig) {
		c.surface = op
		c.turn = turn
		c.step = step
	}
}

// WithoutSurface records an audit/trace event that does not enter the model surface.
func WithoutSurface(turn, step int) AppendOption {
	return func(c *appendConfig) {
		c.surface = nil
		c.turn = turn
		c.step = step
	}
}

// Session is a single agent conversation backed by an append-only event log.
// A Session is safe for concurrent read/append use from one driver plus UI readers.
type Session struct {
	mu       sync.RWMutex
	id       string
	cwd      string
	path     string // empty = memory-only
	file     *os.File
	writer   *bufio.Writer
	events   []Event
	bySeq    map[int64]Event
	nodes    []int64 // ordered surface event seqs
	nextSeq  int64
	unsynced bool
}

// Create creates a new memory-only or JSONL-backed session.
// When path != "" the file is created (O_EXCL not required; append if empty).
func Create(id, cwd, path string) (*Session, error) {
	if id == "" {
		id = "sess-" + randomID()
	}
	s := &Session{
		id: id, cwd: cwd, path: path,
		bySeq:   map[int64]Event{},
		nextSeq: 1,
	}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		s.file = f
		s.writer = bufio.NewWriterSize(f, 64*1024)
	}
	return s, nil
}

// Open reopens a JSONL session log from disk, rebuilding the surface.
func Open(path string) (*Session, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	s := &Session{
		path: path, file: f, writer: bufio.NewWriterSize(f, 64*1024),
		bySeq: map[int64]Event{}, nextSeq: 1,
	}
	if err := s.load(); err != nil {
		f.Close()
		return nil, err
	}
	// O_APPEND already writes at EOF; Seek keeps the handle offset consistent for readers.
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

func (s *Session) load() error {
	// Read via a separate handle so file offsets stay independent.
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	committedBytes := 0
	lines := splitLines(raw)
	for _, ln := range lines {
		if len(ln) == 0 {
			committedBytes += 1
			continue
		}
		// O(1) terminator check: slice boundaries of lines are separated by newline,
		// so a non-final line always ended with newline. Never re-split the whole file per line.
		endsWithNewline := committedBytes+len(ln) < len(raw) && raw[committedBytes+len(ln)] == '\n'
		if !endsWithNewline {
			break
		}
		var ev Event
		if err := json.Unmarshal(ln, &ev); err != nil {
			break
		}
		if ev.Seq <= 0 || ev.Seq != s.nextSeq {
			// Non-contiguous seq: corrupt tail; truncate from prior contiguous prefix.
			break
		}
		s.index(ev)
		committedBytes += len(ln) + 1
	}
	// Truncate any torn/uncommitted tail before appending recovery closers.
	if committedBytes < len(raw) {
		if err := s.file.Truncate(int64(committedBytes)); err != nil {
			return err
		}
	}
	// Append crash-repair closers for any unclosed turn from a prior run.
	for _, fix := range interruptedTurnClosers(s.events, s.nextSeq) {
		s.index(fix)
		s.unsynced = true
		if s.writer != nil {
			line, _ := json.Marshal(fix)
			line = append(line, '\n')
			if _, werr := s.writer.Write(line); werr != nil {
				return werr
			}
		}
	}
	return s.syncLocked()
}

func splitLines(b []byte) [][]byte {
	n := 1
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	out := make([][]byte, 0, n)
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, b[start:i])
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, b[start:])
	}
	return out
}

// ID returns the session identifier.
func (s *Session) ID() string { return s.id }

// CWD returns the session's working directory.
func (s *Session) CWD() string { return s.cwd }

// Events returns a copy of all logged events in seq order.
func (s *Session) Events() []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Event, len(s.events))
	copy(out, s.events)
	return out
}

// SurfaceNodes returns the current surface event seqs in model-visible order.
func (s *Session) SurfaceNodes() []int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]int64, len(s.nodes))
	copy(out, s.nodes)
	return out
}

func (s *Session) index(ev Event) {
	s.events = append(s.events, ev)
	s.bySeq[ev.Seq] = ev
	if ev.Seq >= s.nextSeq {
		s.nextSeq = ev.Seq + 1
	}
	s.applySurfaceLocked(ev)
}

func (s *Session) applySurfaceLocked(ev Event) {
	if ev.SurfaceOp == nil {
		return
	}
	switch ev.SurfaceOp.Op {
	case "append":
		s.nodes = append(s.nodes, ev.Seq)
	case "replace":
		start, end := ev.SurfaceOp.Start, ev.SurfaceOp.End
		next := make([]int64, 0, len(s.nodes)+1)
		inserted := false
		for _, seq := range s.nodes {
			if seq >= start && seq <= end {
				if !inserted {
					next = append(next, ev.Seq)
					inserted = true
				}
				continue
			}
			next = append(next, seq)
		}
		if !inserted {
			// Pre-validation guarantees the range exists; fallback never fires.
			return
		}
		s.nodes = next
	}
}

// Append appends one event to the log. For surface events pass WithSurface;
// for trace/audit events pass WithoutSurface.
func (s *Session) Append(typ EventType, payload any, opts ...AppendOption) (Event, error) {
	cfg := appendConfig{}
	for _, o := range opts {
		o(&cfg)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Event{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg.surface != nil && cfg.surface.Op == "replace" {
		startIdx, endIdx := -1, -1
		for i, seq := range s.nodes {
			if seq == cfg.surface.Start {
				startIdx = i
			}
			if seq == cfg.surface.End {
				endIdx = i
			}
		}
		if startIdx < 0 || endIdx < 0 || startIdx > endIdx {
			return Event{}, errInvalidSurfaceRange
		}
	}
	ev := Event{
		Seq: s.nextSeq, Time: time.Now().UTC(), Type: typ,
		Turn: cfg.turn, Step: cfg.step, SurfaceOp: cfg.surface, Data: raw,
	}
	if ev.SurfaceOp != nil {
		op := *ev.SurfaceOp
		ev.SurfaceOp = &op
	}
	s.index(ev)
	s.unsynced = true
	if s.writer != nil {
		line, _ := json.Marshal(ev)
		line = append(line, '\n')
		if _, werr := s.writer.Write(line); werr != nil {
			return Event{}, werr
		}
	}
	return ev, nil
}

// AppendUserMessage logs a user prompt (enters the surface).
func (s *Session) AppendUserMessage(m llm.Message, turn int) (Event, error) {
	return s.Append(EventUserMessage, MessageData{Message: m}, WithSurface(AppendSurface, turn, 0))
}

// AppendAssistantMessage logs an assistant message (enters the surface).
func (s *Session) AppendAssistantMessage(m llm.Message, usage *llm.Usage, turn, step int) (Event, error) {
	return s.Append(EventAssistantMessage, MessageData{Message: m, Usage: usage}, WithSurface(AppendSurface, turn, step))
}

// AppendToolResult logs a tool result message (enters the surface).
func (s *Session) AppendToolResult(r ResultPayload, turn, step int) (Event, error) {
	return s.Append(EventToolResult, MessageData{Message: r.Message}, WithSurface(AppendSurface, turn, step))
}

// ResultPayload is a convenience wrapper for tool results in the log.
type ResultPayload struct {
	Message llm.Message
}

// ToolResultPayload builds the MessageData wrapper for a tool result block.
func ToolResultPayload(block llm.Block) ResultPayload {
	return ResultPayload{Message: llm.Message{Role: llm.RoleTool, Content: []llm.Block{block}}}
}

// Sync flushes buffered log writes to disk (checkpoint).
func (s *Session) Sync() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.syncLocked()
}

func (s *Session) syncLocked() error {
	if s.writer == nil {
		s.unsynced = false
		return nil
	}
	if err := s.writer.Flush(); err != nil {
		return err
	}
	if s.file != nil {
		if err := s.file.Sync(); err != nil {
			return err
		}
	}
	s.unsynced = false
	return nil
}

// Close flushes and closes the underlying file. The session must not be used after.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.syncLocked(); err != nil {
		return err
	}
	if s.file != nil {
		err := s.file.Close()
		s.file = nil
		s.writer = nil
		return err
	}
	return nil
}

// DeriveMessages folds the model-visible surface into the message slice sent
// to the model. Non-surface events (turn/step boundaries, tool/call traces,
// headers) never appear; empty assistant messages (usage-only) are skipped.
func (s *Session) DeriveMessages() []llm.Message {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]llm.Message, 0, len(s.nodes))
	for _, seq := range s.nodes {
		ev, ok := s.bySeq[seq]
		if !ok {
			continue
		}
		var md MessageData
		if err := json.Unmarshal(ev.Data, &md); err != nil {
			continue
		}
		switch ev.Type {
		case EventUserMessage, EventCompaction:
			out = append(out, md.Message)
		case EventAssistantMessage:
			if len(md.Message.Content) == 0 {
				continue
			}
			out = append(out, md.Message)
		case EventToolResult:
			out = append(out, md.Message)
		}
	}
	return out
}

// ReplaceSurface replaces the surface events whose seqs lie in [start, end]
// with a single summary user message, appending it to the log with SurfaceOp
// replace. Used by an optional compaction plugin (not mounted by minimal).
func (s *Session) ReplaceSurface(start, end int64, summaryText string, turn int) (Event, error) {
	m := llm.NewTextMessage(llm.RoleUser, summaryText)
	return s.Append(EventCompaction, MessageData{Message: m}, WithSurface(ReplaceSurface(start, end), turn, 0))
}

var errInvalidSurfaceRange = errors.New("surface replace range not found in current surface")

func randomID() string {
	var b [8]byte
	_, _ = crand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// interruptedTurnClosers builds the balancing events needed when a previous
// process crashed mid-turn: synthetic tool results for unclosed calls (with
// distinct guidance for started-vs-unknown outcome), step/end, turn/end.
func interruptedTurnClosers(events []Event, nextSeq int64) []Event {
	type pendingOcc struct {
		id      string
		started bool
		onSurf  bool // corresponds to a tool_call block in a surface assistant message
	}
	openTurn := false
	openStep := false
	turnNum, stepNum := 0, 0
	// pendByID keeps an ordered queue of unfulfilled tool_call occurrences per ID,
	// so duplicate IDs or multiple results for the same ID pair deterministically.
	pendByID := map[string][]pendingOcc{}
	var pendingOrder []string // FIFO ids with pending occurrences
	startedIDs := map[string]bool{}

	removeOneOcc := func(id string) {
		q := pendByID[id]
		if len(q) <= 1 {
			delete(pendByID, id)
			for i, x := range pendingOrder {
				if x == id {
					pendingOrder = append(pendingOrder[:i], pendingOrder[i+1:]...)
					break
				}
			}
			return
		}
		pendByID[id] = q[1:]
	}

	for _, ev := range events {
		switch ev.Type {
		case EventTurnStart:
			openTurn = true
			turnNum = ev.Turn
			pendByID = map[string][]pendingOcc{}
			pendingOrder = nil
			startedIDs = map[string]bool{}
		case EventStepStart:
			openStep = true
			stepNum = ev.Step
		case EventAssistantMessage:
			var md MessageData
			if json.Unmarshal(ev.Data, &md) == nil {
				for _, b := range md.Message.ToolCalls() {
					pendByID[b.ID] = append(pendByID[b.ID], pendingOcc{id: b.ID, onSurf: true})
					if len(pendByID[b.ID]) == 1 {
						pendingOrder = append(pendingOrder, b.ID)
					}
				}
			}
		case EventToolCall:
			var tc ToolCallData
			if json.Unmarshal(ev.Data, &tc) == nil {
				// Only mark started=true; NEVER synthesize a tool/result for a call
				// that is not part of a surface assistant message (would create an
				// orphan tool result in the model transcript).
				q := pendByID[tc.CallID]
				if len(q) > 0 {
					for i := range q {
						if !q[i].started {
							q[i].started = true
							break
						}
					}
					pendByID[tc.CallID] = q
					startedIDs[tc.CallID] = true
				}
			}
		case EventToolResult:
			var md MessageData
			if json.Unmarshal(ev.Data, &md) == nil {
				for _, b := range md.Message.Content {
					if b.Type == llm.BlockToolResult {
						removeOneOcc(b.ToolCallID)
					}
				}
			}
		case EventStepEnd:
			openStep = false
		case EventTurnEnd:
			openTurn = false
			openStep = false
			pendByID = map[string][]pendingOcc{}
			pendingOrder = nil
			startedIDs = map[string]bool{}
		}
	}
	if !openTurn {
		return nil
	}
	var out []Event
	if nextSeq <= 0 {
		nextSeq = 1
	}
	if len(events) > 0 && events[len(events)-1].Seq >= nextSeq {
		nextSeq = events[len(events)-1].Seq + 1
	}
	var stamp time.Time
	if len(events) > 0 {
		stamp = events[len(events)-1].Time
	} else {
		stamp = time.Now().UTC()
	}
	mk := func(typ EventType, payload any, surf *SurfaceOp) {
		raw, _ := json.Marshal(payload)
		ev := Event{Seq: nextSeq, Time: stamp, Type: typ, Turn: turnNum, Step: stepNum, SurfaceOp: surf, Data: raw}
		nextSeq++
		out = append(out, ev)
	}
	// Emit in deterministic original assistant-message order by iterating pendingOrder
	// and draining each ID's queue.
	for _, id := range pendingOrder {
		for _, occ := range pendByID[id] {
			if !occ.onSurf {
				continue
			}
			if occ.started {
				text := "The tool call was interrupted after it was recorded, but no result was durably recorded. Its outcome is unknown. Decide whether to retry from the tool semantics: retry only if the operation is read-only or idempotent; if it may have side effects, first verify external state or ask the user. Do not retry blindly."
				b := llm.Block{Type: llm.BlockToolResult, ToolCallID: id, Content: text, IsError: true}
				mk(EventToolResult, MessageData{Message: llm.Message{Role: llm.RoleTool, Content: []llm.Block{b}}}, AppendSurface)
			} else {
				b := llm.Block{Type: llm.BlockToolResult, ToolCallID: id, Content: "The tool call was interrupted before it started. Retry it if it is still needed.", IsError: true}
				mk(EventToolResult, MessageData{Message: llm.Message{Role: llm.RoleTool, Content: []llm.Block{b}}}, AppendSurface)
			}
		}
	}
	if openStep {
		mk(EventStepEnd, map[string]int{"turn": turnNum, "step": stepNum}, nil)
	}
	mk(EventTurnEnd, map[string]any{"turn": turnNum, "reason": TurnEndReason{Kind: "interrupted"}}, nil)
	return out
}
