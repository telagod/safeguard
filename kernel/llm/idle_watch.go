package llm

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

// idleWatch cancels a streaming request when no response bytes arrive for the
// configured IdleTimeout. http.Client.Timeout would bound the WHOLE request
// (killing long streaming completions), so total timeout stays off and stall
// detection lives here: a stream that stops producing bytes for IdleTimeout is
// aborted with a retryable idle-timeout error.
type idleWatch struct {
	mu      sync.Mutex
	timeout time.Duration
	timer   *time.Timer
	cancel  context.CancelFunc
	fired   bool
}

func newIdleWatch(parent context.Context, timeout time.Duration) (context.Context, *idleWatch) {
	if timeout <= 0 {
		return parent, nil
	}
	wctx, cancel := context.WithCancel(parent)
	w := &idleWatch{timeout: timeout, cancel: cancel}
	w.timer = time.AfterFunc(timeout, func() {
		w.mu.Lock()
		w.fired = true
		w.mu.Unlock()
		cancel()
	})
	return withIdleWatchVal(wctx, w), w
}

func (w *idleWatch) touch() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if !w.fired {
		w.timer.Reset(w.timeout)
	}
	w.mu.Unlock()
}

func (w *idleWatch) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.timer.Stop()
	w.mu.Unlock()
}

func (w *idleWatch) timedOut() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fired
}

type idleWatchKey struct{}

func withIdleWatchVal(ctx context.Context, w *idleWatch) context.Context {
	if w == nil {
		return ctx
	}
	return context.WithValue(ctx, idleWatchKey{}, w)
}

// idleTransport attaches the idle watchdog carried in the request context to
// the response body.
type idleTransport struct {
	base http.RoundTripper
}

func (t *idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	w, _ := req.Context().Value(idleWatchKey{}).(*idleWatch)
	if w == nil {
		return resp, nil
	}
	resp.Body = &idleBody{rc: resp.Body, w: w}
	return resp, nil
}

type idleBody struct {
	rc io.ReadCloser
	w  *idleWatch
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.w.touch()
	}
	return n, err
}

func (b *idleBody) Close() error { return b.rc.Close() }

// wrapIdleClient wraps the http.Client's transport so the per-request idle
// watchdog is applied to streaming response bodies.
func wrapIdleClient(hc *http.Client) *http.Client {
	cp := &http.Client{}
	if hc != nil {
		c := *hc
		cp = &c
	}
	base := cp.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cp.Transport = &idleTransport{base: base}
	return cp
}
