package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Hold the original response at the transport after the runner has flushed
// and released the call. The next heartbeat has to observe that exact gap.
func TestExecutionLeaseCompletionWhileResultInTransit(t *testing.T) {
	for _, fault := range []string{"valid", "bad digest", "unknown field", "duplicate", "ordinary conflict", "revoked", "policy rejected", "missing result", "invalid result"} {
		t.Run(fault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rs, _ := leaseRunnerFixture(t)
				rs.isolation = ModeRequired
				stopTestLeaseTimers(t, rs, "7")
				var checks, receipts, commands atomic.Int32
				c := leaseClientFixture(t, rs, func(context.Context, string, int64) error {
					if checks.Add(1) > 1 && fault == "policy rejected" {
						return errors.New("authorization withdrawn")
					}
					return nil
				})
				c.isolation = ModeRequired
				release := make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				transport := c.http.Transport
				c.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
					resp, err := transport.RoundTrip(r)
					if err != nil {
						return nil, err
					}
					if strings.HasSuffix(r.URL.Path, "/exec") {
						commands.Add(1)
						select {
						case <-r.Context().Done():
							resp.Body.Close()
							return nil, r.Context().Err()
						case <-release:
							if fault == "invalid result" {
								resp.Body.Close()
								resp.Body = io.NopCloser(strings.NewReader(`{"stdout":"incomplete"}`))
								resp.ContentLength = -1
							}
							return resp, nil
						}
					}
					if resp.StatusCode != http.StatusGone {
						return resp, nil
					}
					receipts.Add(1)
					defer resp.Body.Close()
					var receipt leaseCompletion
					if err := json.NewDecoder(resp.Body).Decode(&receipt); err != nil {
						return nil, err
					}
					if fault == "bad digest" {
						receipt.Completed.RequestDigest = sha256Hex("other-request")
					}
					raw, _ := json.Marshal(receipt)
					body := string(raw)
					switch fault {
					case "unknown field":
						body = strings.TrimSuffix(body, "}") + `,"extra":true}`
					case "duplicate":
						body = strings.TrimSuffix(body, "}") + "," + body[1:]
					case "ordinary conflict":
						resp.StatusCode = http.StatusConflict
					}
					resp.Body = io.NopCloser(strings.NewReader(body))
					resp.ContentLength = int64(len(body))
					return resp, nil
				})
				type reply struct {
					res ExecResponse
					err error
				}
				done := make(chan reply, 1)
				start := time.Now()
				go func() {
					res, err := c.Exec(t.Context(), "7", ExecRequest{Argv: []string{"fixture"}, RunDir: "main", PolicyRevision: 1})
					done <- reply{res, err}
				}()
				synctest.Wait()
				f := rs.fence("7")
				f.mu.Lock()
				released := len(f.active) == 0 && len(f.tickets) == 0 && len(f.completed) == 1
				f.mu.Unlock()
				if !released || len(done) != 0 || commands.Load() != 1 {
					t.Fatal("fixture did not hold a completed call")
				}
				if fault == "revoked" {
					if err := rs.revokePolicy(t.Context(), "7", 2); err != nil {
						t.Fatal(err)
					}
					f.mu.Lock()
					left := len(f.completed)
					f.mu.Unlock()
					if left != 0 {
						t.Fatal("revocation retained proof")
					}
				}
				time.Sleep(leaseTTL/3 + time.Millisecond)
				synctest.Wait()
				validProof := fault == "valid" || fault == "missing result" || fault == "invalid result"
				if validProof {
					if len(done) != 0 || receipts.Load() != 1 {
						t.Fatal("completion was treated as a result or a renewal failure")
					}
					time.Sleep(leaseTTL / 3)
					synctest.Wait()
					if checks.Load() != 2 || len(done) != 0 {
						t.Fatal("client renewed a finished operation")
					}
					if fault == "missing result" {
						time.Sleep(time.Until(start.Add(leaseTTL)) + time.Millisecond)
					} else {
						unblock()
					}
					synctest.Wait()
				}
				if len(done) != 1 || commands.Load() != 1 {
					t.Fatal("lost, replayed or unbounded operation")
				}
				got := <-done
				if fault == "valid" {
					if got.err != nil || got.res.Stdout != "ran:fixture" {
						t.Fatal("lost a verified result", got.err)
					}
				} else if got.res.Stdout != "" || !(errors.Is(got.err, ErrRunnerUnavailable) ||
					((fault == "revoked" || fault == "policy rejected") && errors.Is(got.err, ErrPolicyFenced))) {
					t.Fatal("rejected authorization or invalid response accepted", got.err)
				}
			})
		})
	}
}

func completeFixtureCall(t *testing.T, rs *RunnerServer) leaseGrant {
	t.Helper()
	g, ctx, finish := leaseCallFixture(t, rs, 1)
	defer finish()
	r := httptest.NewRequest(http.MethodPost, "/v2/tasks/7/exec", nil)
	r.Header.Set(ticketHeader, g.Ticket)
	if !rs.resultAllowed(ctx, r, "7") {
		t.Fatal("result rejected")
	}
	return g
}

func TestExecutionLeaseCompletionIsNotRenewable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, _ := leaseRunnerFixture(t)
		stopTestLeaseTimers(t, rs, "7")
		g := completeFixtureCall(t, rs)
		if _, _, err := rs.startCall(t.Context(), "7", 1, "exec", g.Ticket, ""); err == nil {
			t.Fatal("finished ticket executed again")
		}
		g.Sequence++
		for _, mutate := range []func(*leaseGrant){
			func(g *leaseGrant) { g.Sequence++ },
			func(g *leaseGrant) { g.Revision++ },
			func(g *leaseGrant) { g.Operation = "mcp" },
			func(g *leaseGrant) { g.RequestDigest = sha256Hex("other") },
		} {
			bad := g
			mutate(&bad)
			if _, err := rs.grantLease(bad); err == nil || err == errLeaseCompleted {
				t.Fatal("mismatched heartbeat received proof")
			}
		}
		if out, err := rs.grantLease(g); err != errLeaseCompleted || out != (leaseGrant{}) {
			t.Fatal("exact late heartbeat received a usable grant", err)
		}
		if _, err := rs.grantLease(g); err == nil || err == errLeaseCompleted {
			t.Fatal("completion proof replayed")
		}
		f := rs.fence("7")
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.completed) != 0 || len(f.tickets) != 0 || len(f.active) != 0 {
			t.Fatal("completion revived authority")
		}
	})
}

func TestExecutionLeaseCompletionBoundedByOriginalDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, _ := leaseRunnerFixture(t)
		stopTestLeaseTimers(t, rs, "7")
		var first, overflow leaseGrant
		for i := 0; i <= maxExecutionLeases; i++ {
			g := completeFixtureCall(t, rs)
			if i == 0 {
				first = g
			}
			if i == maxExecutionLeases {
				overflow = g
			}
		}
		f := rs.fence("7")
		f.mu.Lock()
		count := len(f.completed)
		f.mu.Unlock()
		if count != maxExecutionLeases {
			t.Fatal("unexpected completion capacity", count)
		}
		overflow.Sequence++
		if _, err := rs.grantLease(overflow); err == nil || err == errLeaseCompleted {
			t.Fatal("overflow became authority")
		}
		// A new active call cancels idle retirement, so only the old
		// tickets' own deadlines can remove the finished receipts.
		time.Sleep(leaseTTL - time.Second)
		_, active, finish := leaseCallFixture(t, rs, 1)
		defer finish()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		first.Sequence++
		if _, err := rs.grantLease(first); err == nil || err == errLeaseCompleted {
			t.Fatal("expired proof accepted")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.completed) != 0 || len(f.tickets) != 1 || active.Err() != nil || f.retiring {
			t.Fatal("receipt outlived deadline or affected a live call")
		}
	})
}
