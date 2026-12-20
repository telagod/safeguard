package sandbox

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

// Keep one command active while another request passes HTTP admission and
// enters the real assignment queue. No process or engine is involved.
type queuedLeaseBackend struct {
	*leaseBackendFixture
	runs    runQueue
	entered chan string
}

func (b *queuedLeaseBackend) enableLeases() string { return ModeRequired }

func (b *queuedLeaseBackend) Exec(ctx context.Context, id string, req ExecRequest) (ExecResponse, error) {
	release, err := b.runs.acquire(ctx, id, req)
	if err != nil {
		return ExecResponse{}, err
	}
	defer release()
	b.entered <- req.RunDir
	<-ctx.Done()
	return ExecResponse{}, ctx.Err()
}

func TestStrictQueueCancellationPreservesOnlyUntouchedLease(t *testing.T) {
	for _, kind := range []string{"ordinary", "deadline", "unknown cancellation", "already executing", "lease expired", "expiry racing cancellation", "already retiring", "revocation"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &queuedLeaseBackend{leaseBackendFixture: &leaseBackendFixture{fakeBackend: newFakeBackend()}, entered: make(chan string, 3)}
				rs, err := NewRunnerServer(t.Name(), "fixture", b)
				if err != nil {
					t.Fatal(err)
				}
				stopTestLeaseTimers(t, rs, "7")
				c := leaseClientFixture(t, rs, func(context.Context, string, int64) error { return nil })
				c.isolation = ModeRequired
				main := ExecRequest{RunDir: "main", PolicyRevision: 1, Argv: []string{"fixture"}}
				other := main
				if kind != "already executing" {
					other.RunDir = "i1"
				}
				request := func(r ExecRequest) (leaseGrant, error) {
					return c.requestLease(t.Context(), "7", leaseGrant{Protocol: protocolForIsolation(ModeRequired), Isolation: ModeRequired, Operation: "exec", Consumer: "7", Revision: 1, RequestDigest: executionDigest(r)})
				}
				grant := func(r ExecRequest) leaseGrant {
					t.Helper()
					g, err := request(r)
					if err != nil {
						t.Fatal(err)
					}
					return g
				}
				call := func(ctx context.Context, g leaseGrant, r ExecRequest) <-chan error {
					done := make(chan error, 1)
					go func() {
						ctx := context.WithValue(ctx, executionTicketKey{}, g.Ticket)
						done <- c.doJSON(ctx, http.MethodPost, "/v2/tasks/7/exec", r, nil)
					}()
					synctest.Wait()
					if len(done) != 0 {
						t.Fatal("call ended before cancellation")
					}
					return done
				}
				firstCtx, stopFirst := context.WithCancel(t.Context())
				defer stopFirst()
				firstGrant := grant(main)
				first := call(firstCtx, firstGrant, main)
				if len(b.entered) != 1 || <-b.entered != "main" {
					t.Fatal("first command did not enter")
				}
				spare := grant(main)
				waitCtx, stopWait := context.WithCancelCause(t.Context())
				defer stopWait(nil)
				if kind == "deadline" {
					var cancel context.CancelFunc
					waitCtx, cancel = context.WithTimeout(waitCtx, time.Second)
					defer cancel()
				}
				waitGrant := grant(other)
				waiter := call(waitCtx, waitGrant, other)
				started := kind == "already executing"
				b.runs.mu.Lock()
				batches := len(b.runs.tasks["7"])
				b.runs.mu.Unlock()
				if (started && (batches != 1 || len(b.entered) != 1)) || (!started && (batches != 2 || len(b.entered) != 0)) {
					t.Fatal("assignment queue did not reach the intended state")
				}

				f := rs.fence("7")
				switch kind {
				case "revocation":
					if err := rs.revokePolicy(t.Context(), "7", 2); err != nil {
						t.Fatal(err)
					}
				case "deadline":
					time.Sleep(time.Second)
				case "lease expired", "expiry racing cancellation":
					f.mu.Lock()
					lease := f.tickets[waitGrant.Ticket]
					lease.expires = time.Now()
					f.mu.Unlock()
					if kind == "lease expired" {
						rs.expireTicket(f, lease)
					} else {
						stopWait(nil)
					}
				case "already retiring":
					f.mu.Lock()
					f.retiring = true
					f.mu.Unlock()
					stopWait(nil)
				case "unknown cancellation":
					stopWait(errors.New("uncertain cancellation"))
				default:
					stopWait(nil)
				}
				synctest.Wait()
				if err := <-waiter; err == nil {
					t.Fatal("canceled command returned a result")
				}
				f.mu.Lock()
				_, retained := f.tickets[waitGrant.Ticket]
				retiring, active := f.retiring, len(f.active)
				f.mu.Unlock()
				if retained {
					t.Fatal("abandoned ticket was not consumed")
				}
				if kind == "revocation" {
					if active != 0 || <-first == nil {
						t.Fatal("revocation failed to drain both calls")
					}
				} else if active != 1 || len(first) != 0 || retiring != (kind != "ordinary") {
					t.Fatalf("wrong state after cancellation: active=%d retiring=%t", active, retiring)
				}
				if _, err := request(main); (err == nil) != (kind == "ordinary") {
					t.Fatal("wrong admission result for fresh permit", err)
				}
				if _, done, err := rs.startCall(t.Context(), "7", 1, "exec", spare.Ticket, spare.RequestDigest); err == nil {
					done()
					if kind != "ordinary" {
						t.Fatal("prior permit crossed retirement")
					}
				} else if kind == "ordinary" {
					t.Fatal("unrelated unused lease was fenced", err)
				}
				if _, done, err := rs.startCall(t.Context(), "7", 1, "exec", waitGrant.Ticket, waitGrant.RequestDigest); err == nil {
					done()
					t.Fatal("canceled ticket could be reused")
				}
				if kind != "revocation" {
					stopFirst()
					if err := <-first; err == nil {
						t.Fatal("expected cancellation of the active fixture")
					}
				}
				synctest.Wait()
				b.runs.mu.Lock()
				remaining := len(b.runs.tasks)
				b.runs.mu.Unlock()
				if remaining != 0 || (!started && len(b.entered) != 0) {
					t.Fatal("queue leaked or canceled assignment entered")
				}
			})
		})
	}
}

func TestStrictQueueRechecksExpiryBeforeDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, _ := leaseRunnerFixture(t)
		rs.isolation = ModeRequired
		stopTestLeaseTimers(t, rs, "7")
		var q runQueue
		active, err := q.acquire(t.Context(), "7", ExecRequest{RunDir: "main", restrictRun: true})
		if err != nil {
			t.Fatal(err)
		}
		defer active()
		req := ExecRequest{RunDir: "i1", restrictRun: true, Argv: []string{"fixture"}, PolicyRevision: 1}
		g, err := rs.grantLease(leaseGrant{Protocol: protocolForIsolation(ModeRequired), Isolation: ModeRequired, Consumer: "7", Revision: 1, Operation: "exec", RequestDigest: executionDigest(req)})
		if err != nil {
			t.Fatal(err)
		}
		ctx, finish, err := rs.startCall(t.Context(), "7", 1, "exec", g.Ticket, g.RequestDigest)
		if err != nil {
			t.Fatal(err)
		}
		defer finish()
		done := make(chan error, 1)
		go func() {
			release, err := q.acquire(ctx, "7", req)
			if release != nil {
				release()
			}
			done <- err
		}()
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("waiting assignment bypassed queue")
		}
		// Move only the authorization deadline. The timer has yet to run.
		f := rs.fence("7")
		f.mu.Lock()
		f.tickets[g.Ticket].expires = time.Now()
		f.mu.Unlock()
		active()
		if err := <-done; !errors.Is(err, context.Canceled) || ctx.Err() == nil {
			t.Fatal("expired queued call became executable before its timer ran")
		}
	})
}
