package llm

import (
	"bytes"
	"context"
	"io"
	"net/http"
)

// doneWatch observes whether a streamed OpenAI SSE response carried the
// "[DONE]" terminal marker. The official openai-go SDK consumes [DONE]
// privately and does not expose it; we need it to distinguish a clean
// [DONE]-terminated stream (no finish_reason) from a truncated EOF.
//
// The watch is per-request: it is attached to the request context by the
// provider and looked up by the transport, so a provider instance can serve
// many concurrent streams safely.
type doneWatch struct {
	done bool
}

type doneWatchKey struct{}

func withDoneWatch(ctx context.Context) (context.Context, *doneWatch) {
	w := &doneWatch{}
	return context.WithValue(ctx, doneWatchKey{}, w), w
}

func doneWatchFrom(ctx context.Context) *doneWatch {
	w, _ := ctx.Value(doneWatchKey{}).(*doneWatch)
	return w
}

// wrapDoneClient wraps an http.Client's Transport so "[DONE]" in an SSE body is
// recorded on the per-request watch carried by the request context.
func wrapDoneClient(hc *http.Client) *http.Client {
	cp := &http.Client{}
	if hc != nil {
		c := *hc
		cp = &c
	}
	base := cp.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cp.Transport = &doneTransport{base: base}
	return cp
}

type doneTransport struct {
	base http.RoundTripper
}

func (t *doneTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	w := doneWatchFrom(req.Context())
	if w == nil {
		return resp, nil
	}
	if ct := resp.Header.Get("Content-Type"); !bytes.Contains([]byte(ct), []byte("event-stream")) {
		return resp, nil
	}
	resp.Body = &doneBody{rc: resp.Body, w: w}
	return resp, nil
}

type doneBody struct {
	rc io.ReadCloser
	w  *doneWatch
}

func (b *doneBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 && bytes.Contains(p[:n], []byte("[DONE]")) {
		b.w.done = true
	}
	return n, err
}

func (b *doneBody) Close() error { return b.rc.Close() }
