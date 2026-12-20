package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Simulate a transport whose peer stopped reading, without a socket. A write
// or buffered flush stays blocked until the transport deadline interrupts it.
type runnerReplyWriter struct {
	*httptest.ResponseRecorder
	block     string
	started   chan struct{}
	expired   chan struct{}
	once      sync.Once
	mu        sync.Mutex
	timer     *time.Timer
	deadlines []time.Time
}

func newRunnerReplyWriter(block string) *runnerReplyWriter {
	return &runnerReplyWriter{ResponseRecorder: httptest.NewRecorder(), block: block,
		started: make(chan struct{}), expired: make(chan struct{})}
}

func (w *runnerReplyWriter) expire() {
	w.once.Do(func() { close(w.expired) })
}

func (w *runnerReplyWriter) SetWriteDeadline(deadline time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadlines = append(w.deadlines, deadline)
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	if !deadline.IsZero() {
		if d := time.Until(deadline); d > 0 {
			w.timer = time.AfterFunc(d, w.expire)
		} else {
			w.expire()
		}
	}
	return nil
}

func (w *runnerReplyWriter) Write(p []byte) (int, error) {
	if w.block == "write" {
		close(w.started)
		<-w.expired
		return 0, context.DeadlineExceeded
	}
	return w.ResponseRecorder.Write(p)
}

func (w *runnerReplyWriter) FlushError() error {
	if w.block == "flush" {
		close(w.started)
		<-w.expired
		return context.DeadlineExceeded
	}
	w.ResponseRecorder.Flush()
	return nil
}

// Expose the actual controller through the standard ResponseWriter wrapper.
type runnerReplyWrapper struct{ http.ResponseWriter }

func (w runnerReplyWrapper) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type runnerReplyBackend struct {
	*leaseBackendFixture
	mode          string
	delay         time.Duration
	waitForCancel bool
}

func (b *runnerReplyBackend) enableLeases() string { return b.mode }
func (b *runnerReplyBackend) Exec(ctx context.Context, id string, r ExecRequest) (ExecResponse, error) {
	if b.delay > 0 {
		time.Sleep(b.delay)
	}
	res, err := b.fakeBackend.Exec(ctx, id, r)
	if b.waitForCancel {
		<-ctx.Done()
		return ExecResponse{}, ctx.Err()
	}
	return res, err
}
func (b *runnerReplyBackend) MCP(ctx context.Context, id string, _ MCPRequest) (MCPResponse, error) {
	_, err := b.Exec(ctx, id, ExecRequest{Argv: []string{"fixture"}})
	return MCPResponse{}, err
}

func runnerReplyFixture(t *testing.T, op string) (*RunnerServer, *runnerReplyBackend, func() *http.Request) {
	t.Helper()
	b := &runnerReplyBackend{leaseBackendFixture: &leaseBackendFixture{fakeBackend: newFakeBackend()}, mode: ModeRequired}
	req := ExecRequest{RunDir: "main", PolicyRevision: 1, Argv: []string{"fixture"}}
	var body any = req
	digest := executionDigest(req)
	if op == "mcp" {
		b.mode = IsolationShared
		body = MCPRequest{Server: "fixture", Method: "list", PolicyRevision: 1, TimeoutMS: 1000}
		digest = ""
	}
	rs, err := NewRunnerServer("fixture", "test", b)
	if err != nil {
		t.Fatal(err)
	}
	stopTestLeaseTimers(t, rs, "7")
	grant, err := rs.grantLease(leaseGrant{Protocol: protocolForIsolation(b.mode), Isolation: b.mode, Consumer: "7", Revision: 1, Operation: op, RequestDigest: digest})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return rs, b, func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v2/tasks/7/"+op, bytes.NewReader(data))
		r.Header.Set("Authorization", "Bearer fixture")
		r.Header.Set(ticketHeader, grant.Ticket)
		return r
	}
}

func TestRunnerReplyRevocationInterruptsBlockedOutput(t *testing.T) {
	for _, op := range []string{"exec", "mcp"} {
		for _, stage := range []string{"write", "flush"} {
			t.Run(op+"/"+stage, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					rs, b, request := runnerReplyFixture(t, op)
					w := newRunnerReplyWriter(stage)
					defer w.expire()
					finished := make(chan struct{})
					go func() {
						defer close(finished)
						rs.Handler().ServeHTTP(runnerReplyWrapper{w}, request())
					}()
					synctest.Wait()
					select {
					case <-w.started:
					default:
						t.Fatal("response did not reach the blocked transport")
					}
					f := rs.fence("7")
					f.mu.Lock()
					active := len(f.active)
					f.mu.Unlock()
					if active != 1 || b.WorkerCount() != 1 {
						t.Fatal("call was released before the slow write")
					}
					start := time.Now()
					revoked := make(chan error, 1)
					go func() { revoked <- rs.revokePolicy(t.Context(), "7", 2) }()
					synctest.Wait()
					select {
					case err := <-revoked:
						if err != nil {
							t.Fatal(err)
						}
					default:
						t.Fatal("revocation still waiting on a stalled reader")
					}
					select {
					case <-finished:
					default:
						t.Fatal("response handler has not finished")
					}
					if time.Since(start) != 0 || b.WorkerCount() != 0 {
						t.Fatal("revocation needed a timeout or left a worker")
					}
					rec := httptest.NewRecorder()
					rs.Handler().ServeHTTP(rec, request())
					if rec.Code != http.StatusConflict || b.WorkerCount() != 0 {
						t.Fatal("revoked ticket was reusable after a write error")
					}
				})
			})
		}
	}
}

func TestRunnerReplyRevokedBeforeOutputDoesNotWaitForConflict(t *testing.T) {
	for _, op := range []string{"exec", "mcp"} {
		t.Run(op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rs, b, request := runnerReplyFixture(t, op)
				b.waitForCancel = true
				w := newRunnerReplyWriter("write")
				defer w.expire()
				finished := make(chan struct{})
				go func() {
					defer close(finished)
					rs.Handler().ServeHTTP(runnerReplyWrapper{w}, request())
				}()
				synctest.Wait()
				if b.WorkerCount() != 1 {
					t.Fatal("call did not reach backend")
				}
				revoked := make(chan error, 1)
				go func() { revoked <- rs.revokePolicy(t.Context(), "7", 2) }()
				synctest.Wait()
				select {
				case <-w.started:
					if w.Code != http.StatusConflict {
						t.Fatal("cancelled request did not return a conflict", w.Code)
					}
				default:
					t.Fatal("cancelled backend never returned")
				}
				select {
				case err := <-revoked:
					if err != nil || b.WorkerCount() != 0 {
						t.Fatal("failed to retire worker", err)
					}
				default:
					t.Fatal("revocation waited for the client to accept an error")
				}
				select {
				case <-finished:
					t.Fatal("blocked conflict write was not exercised")
				default:
				}
				w.expire()
				synctest.Wait()
				select {
				case <-finished:
				default:
					t.Fatal("handler did not finish after the write")
				}
			})
		})
	}
}

func TestRunnerReplyWriteDeadlineWithoutRevocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, _, request := runnerReplyFixture(t, "exec")
		w := newRunnerReplyWriter("write")
		defer w.expire()
		done := make(chan struct{})
		go func() {
			defer close(done)
			rs.Handler().ServeHTTP(w, request())
		}()
		synctest.Wait()
		select {
		case <-w.started:
		default:
			t.Fatal("response did not block")
		}
		time.Sleep(runnerReplyTimeout - time.Second)
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("response interrupted before its write budget elapsed")
		default:
		}
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("write did not expire")
		}
		f := rs.fence("7")
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.active) != 0 || len(f.tickets) != 0 {
			t.Fatal("write timeout left an outstanding admission")
		}
	})
}

func TestRunnerReplyLongCommandAndConnectionReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, b, request := runnerReplyFixture(t, "exec")
		b.delay = runnerReplyTimeout + time.Second
		w := newRunnerReplyWriter("")
		start := time.Now()
		rs.Handler().ServeHTTP(runnerReplyWrapper{w}, request())
		synctest.Wait()
		if w.Code != http.StatusOK || !w.Flushed || !bytes.Contains(w.Body.Bytes(), []byte("ran:fixture")) {
			t.Fatal("response not delivered after a long command", w.Code)
		}
		// The deferred admission release also cancels the call. It must
		// not write a second, expired deadline onto a reusable connection.
		time.Sleep(runnerReplyTimeout + time.Second)
		synctest.Wait()
		w.mu.Lock()
		defer w.mu.Unlock()
		if len(w.deadlines) != 2 || !w.deadlines[0].Equal(start.Add(b.delay+runnerReplyTimeout)) || !w.deadlines[1].IsZero() {
			t.Fatal("incorrect deadline lifetime", w.deadlines)
		}
		select {
		case <-w.expired:
			t.Fatal("a stale callback interrupted the next response")
		default:
		}
	})
}
