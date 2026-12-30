package manager

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/telagod/safeguard/next/store"
)

// publishNote emits a plain status note to the event stream.
func (m *Manager) publishNote(runID, text string) {
	m.emitEvent(runID, &store.Event{Kind: "status", Text: text})
}

// emitEvent persists an event to v2_events (getting its global sequence number)
// and broadcasts it to active SSE subscribers. Slow subscribers get dropped to
// prevent blocking the agent; SSE re-syncs via ListEventsSince on reconnect.
func (m *Manager) emitEvent(runID string, e *store.Event) {
	e.RunID = runID
	if err := m.store.AppendEvent(context.Background(), e); err != nil {
		// DB error: still try to fan out to in-memory listeners so live UI does not freeze.
		e.Seq = time.Now().UnixNano()
	}
	m.mu.Lock()
	for ch := range m.subs[runID] {
		select {
		case ch <- e:
		default:
			// Subscriber buffer full: drop event; client reconnects with Last-Event-ID to catch up.
		}
	}
	m.mu.Unlock()
}

// StreamEventSource is a non-streaming helper returning events since afterSeq (for REST polling too).
func (m *Manager) EventsSince(ctx context.Context, runID string, afterSeq int64) ([]*store.Event, error) {
	return m.store.ListEventsSince(ctx, runID, afterSeq, 500)
}

// ServeSSE streams historical events after afterSeq and then live events to w.
// Implements http.Flusher protocol via passed-in flush callback.
func (m *Manager) ServeSSE(ctx context.Context, runID string, afterSeq int64, w io.Writer, flush func()) {
	// Subscribe BEFORE fetching backlog so nothing written in between is lost.
	ch := make(chan *store.Event, 256)
	m.mu.Lock()
	if m.subs[runID] == nil {
		m.subs[runID] = map[chan *store.Event]struct{}{}
	}
	m.subs[runID][ch] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.subs[runID], ch)
		if len(m.subs[runID]) == 0 {
			delete(m.subs, runID)
		}
		m.mu.Unlock()
	}()

	lastSent := afterSeq
	if lastSent <= 0 {
		// Client opens SSE directly without REST preloading: start from current tail
		// rather than replaying entire history (avoids skip loop with newest-N query).
		if latest, err := m.store.ListEventsSince(ctx, runID, 0, 1); err == nil && len(latest) > 0 {
			lastSent = latest[len(latest)-1].Seq
		}
	}
	// Backlog catch-up loop.
	for {
		evs, err := m.store.ListEventsSince(ctx, runID, lastSent, 500)
		if err != nil || len(evs) == 0 {
			break
		}
		for _, e := range evs {
			writeSSEEvent(w, e)
			if e.Seq > lastSent {
				lastSent = e.Seq
			}
		}
		flush()
		if len(evs) < 500 {
			break
		}
	}

	// Drain any items that arrived in ch during backlog with seq <= lastSent.
	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-keepAlive.C:
			_, _ = io.WriteString(w, ": keepalive\n\n")
			flush()
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.Seq <= lastSent {
				continue
			}
			writeSSEEvent(w, e)
			lastSent = e.Seq
			flush()
		}
	}
}

func writeSSEEvent(w io.Writer, e *store.Event) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	_, _ = io.WriteString(w, "id: "+itoa64(e.Seq)+"\n")
	_, _ = io.WriteString(w, "event: message\n")
	_, _ = io.WriteString(w, "data: "+string(b)+"\n\n")
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
