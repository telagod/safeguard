package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/telagod/safeguard/llmrec"
)

// The transport is the only layer that still sees the wire bodies: norma builds
// the request body internally and decodes the SSE response before the recorder
// gets it. This checks the round trip preserves both directions untouched.
func TestRoundTripCapturesRawBodies(t *testing.T) {
	const sse = "event: message_start\ndata: {\"type\":\"message_start\"}\n\nevent: message_stop\ndata: {}\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	}))
	defer srv.Close()

	client, err := quotaAwareHTTPClient("", "", "")
	if err != nil {
		t.Fatalf("client: %v", err)
	}

	const reqBody = `{"model":"claude","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"t","input_schema":{}}]}`
	req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(reqBody))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	ctx, capt := llmrec.NewCapture(req.Context())
	req = req.WithContext(ctx)

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	_ = resp.Body.Close()

	if string(got) != sse {
		t.Fatal("capture altered the response delivered to norma")
	}
	if capt.RawRequest() != reqBody {
		t.Fatalf("RawRequest()=%q want %q", capt.RawRequest(), reqBody)
	}
	if capt.RawResponse() != sse {
		t.Fatalf("RawResponse()=%q want the raw SSE frames", capt.RawResponse())
	}
}

// A 429 body is read and replaced in-place by the quota check. Capturing must
// still see it, and the replacement body must remain readable downstream.
func TestRoundTripCaptures429BodyAlongsideQuotaRewrite(t *testing.T) {
	const body = `{"error":{"message":"insufficient_quota"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	client, err := quotaAwareHTTPClient("", "", "")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	ctx, capt := llmrec.NewCapture(req.Context())
	req = req.WithContext(ctx)

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()

	// Quota exhaustion is normalized to 402 so the router fails over.
	if resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("status=%d want 402", resp.StatusCode)
	}
	if capt.RawResponse() != body {
		t.Fatalf("RawResponse()=%q want %q", capt.RawResponse(), body)
	}
	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read replaced body: %v", err)
	}
	if string(rest) != body {
		t.Fatalf("replaced body=%q want it still readable", rest)
	}
}

// Recording off = no Capture on the context. The transport must behave exactly
// as before, including the quota rewrite.
func TestRoundTripWithoutCaptureIsUnchanged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	client, err := quotaAwareHTTPClient("", "", "")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	resp, err := client.Post(srv.URL, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "ok" {
		t.Fatalf("body=%q", got)
	}
}

// Measure just the transport's optional mirror. No HTTP connection, model
// inference or request encoding is part of the timing.
func BenchmarkProviderRequestMirror(b *testing.B) {
	const size = 256 << 10
	rt := quotaAwareTransport{base: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	for _, mode := range []string{"off", "first", "retry"} {
		b.Run(mode, func(b *testing.B) {
			content := strings.Repeat("X", size)
			req, err := http.NewRequestWithContext(b.Context(), http.MethodPost, "http://fixture.invalid/", strings.NewReader(content))
			if err != nil {
				b.Fatal(err)
			}
			// GetBody retains the original snapshot while the fake wire is empty.
			req.Body = http.NoBody
			if mode == "retry" {
				ctx, capt := llmrec.NewCapture(b.Context())
				capt.SetRequest(content)
				req = req.WithContext(ctx)
			}
			b.ReportAllocs()
			for b.Loop() {
				call := req
				if mode == "first" {
					ctx, _ := llmrec.NewCapture(b.Context())
					call = req.WithContext(ctx)
				}
				resp, err := rt.RoundTrip(call)
				if err != nil {
					b.Fatal(err)
				}
				resp.Body.Close()
			}
		})
	}
}

func TestRoundTripOnlySnapshotsEnabledFirstAttempt(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://fixture.invalid/", strings.NewReader("sample"))
	if err != nil {
		t.Fatal(err)
	}
	snapshots := 0
	req.GetBody = func() (io.ReadCloser, error) {
		snapshots++
		return io.NopCloser(strings.NewReader("copy")), nil
	}
	rt := quotaAwareTransport{base: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	send := func() {
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	send()
	if snapshots != 0 {
		t.Error("recording disabled but transport copied the body")
	}
	ctx, capt := llmrec.NewCapture(req.Context())
	req = req.WithContext(ctx)
	send()
	send()
	if snapshots != 1 || capt.RawRequest() != "copy" {
		t.Fatal("transport copied more than the first recorded request")
	}
}

type quotaDocumentBody struct {
	*strings.Reader
	closed bool
}

func (q *quotaDocumentBody) Close() error { q.closed = true; return nil }

func TestRoundTripKeepsOversizedQuotaDocumentStreaming(t *testing.T) {
	content := `{"error":"insufficient_quota"}` + strings.Repeat(" ", maxQuotaDocument)
	body := &quotaDocumentBody{Reader: strings.NewReader(content)}
	rt := quotaAwareTransport{base: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, ContentLength: int64(len(content)), Body: body}, nil
	})}
	ctx, capt := llmrec.NewCapture(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fixture.invalid/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 429 || body.closed || body.Len() != len(content)-maxQuotaDocument-1 {
		t.Fatal("the proxy buffered or classified an incomplete document")
	}
	all, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(all) != content || capt.RawResponse() != content {
		t.Fatal("oversized response lost or duplicated bytes")
	}
	if err := resp.Body.Close(); err != nil || !body.closed {
		t.Fatal("source was not closed")
	}
}
