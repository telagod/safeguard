package sandbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type leaseBackendFixture struct {
	*fakeBackend
	unconfirmed atomic.Bool
	slow        bool
}

func stopTestLeaseTimers(t *testing.T, rs *RunnerServer, id string) {
	t.Helper()
	t.Cleanup(func() {
		f := rs.fence(id)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.invalidateLeasesLocked()
	})
}

func (b *leaseBackendFixture) enableLeases() string { return IsolationShared }
func (b *leaseBackendFixture) confirmStopped(ctx context.Context, id string) error {
	if b.unconfirmed.Load() {
		return errors.New("incomplete inventory")
	}
	return nil
}
func (b *leaseBackendFixture) Delete(ctx context.Context, id string) error {
	err := b.fakeBackend.Delete(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
func (b *leaseBackendFixture) Exec(ctx context.Context, id string, req ExecRequest) (ExecResponse, error) {
	res, err := b.fakeBackend.Exec(ctx, id, req)
	if b.slow {
		select {
		case <-ctx.Done():
			return ExecResponse{}, ctx.Err()
		case <-time.After(2 * leaseTTL):
		}
	}
	return res, err
}

func leaseRunnerFixture(t *testing.T) (*RunnerServer, *leaseBackendFixture) {
	t.Helper()
	b := &leaseBackendFixture{fakeBackend: newFakeBackend()}
	rs, err := NewRunnerServer(t.Name(), "fixture", b)
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.RequireExecutionLeases(); err != nil {
		t.Fatal(err)
	}
	return rs, b
}

func leaseClientFixture(t *testing.T, rs *RunnerServer, current func(context.Context, string, int64) error) *Client {
	t.Helper()
	c, err := NewPolicyClient(PanelConfig{RunnerURL: "http://runner.invalid", RunnerToken: t.Name(), RunIsolation: IsolationShared}, current)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		rs.Handler().ServeHTTP(rec, r)
		return rec.Result(), nil
	})
	return c
}

func leaseCallFixture(t *testing.T, rs *RunnerServer, rev int64) (leaseGrant, context.Context, func()) {
	t.Helper()
	g, err := rs.grantLease(leaseGrant{Protocol: leaseProtocol, Isolation: IsolationShared, Consumer: "7", Revision: rev, Operation: "exec"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, done, err := rs.startCall(t.Context(), "7", rev, "exec", g.Ticket, "")
	if err != nil {
		t.Fatal(err)
	}
	return g, ctx, done
}

func TestExecutionLeaseIndependentExpiryAndOneUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, b := leaseRunnerFixture(t)
		b.workers["7"] = true
		old, first, endFirst := leaseCallFixture(t, rs, 12)
		live, second, endSecond := leaseCallFixture(t, rs, 12)
		if _, _, err := rs.startCall(t.Context(), "7", 12, "exec", old.Ticket, ""); err == nil {
			t.Fatal("ticket reused")
		}
		time.Sleep(leaseTTL / 2)
		live.Sequence++
		if _, err := rs.grantLease(live); err != nil {
			t.Fatal(err)
		}
		if _, err := rs.grantLease(live); err == nil {
			t.Fatal("replayed renewal extended lease")
		}
		stale := live
		stale.Revision++
		stale.Sequence++
		if _, err := rs.grantLease(stale); err == nil {
			t.Fatal("cross-revision renewal")
		}
		time.Sleep(leaseTTL/2 + time.Second)
		synctest.Wait()
		if first.Err() == nil || second.Err() != nil {
			t.Fatal("expiry canceled wrong call")
		}
		if _, err := rs.grantLease(old); err == nil {
			t.Fatal("expired ticket renewed")
		}
		endFirst()
		synctest.Wait()
		if b.WorkerCount() != 1 {
			t.Fatal("cleaned up while sibling still live")
		}
		endSecond()
		synctest.Wait()
		if b.WorkerCount() != 0 {
			t.Fatal("lost heartbeat left stale work")
		}
	})
}

func TestExecutionLeaseIdleRetirementAndHardLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, b := leaseRunnerFixture(t)
		b.workers["7"] = true
		_, _, done := leaseCallFixture(t, rs, 1)
		done()
		time.Sleep(leaseTTL - time.Second)
		g, ctx, finish := leaseCallFixture(t, rs, 1)
		for i := 0; i < 4; i++ {
			time.Sleep(leaseTTL / 3)
			g.Sequence++
			if _, err := rs.grantLease(g); err != nil {
				t.Fatal(err)
			}
		}
		if ctx.Err() != nil || b.WorkerCount() != 1 {
			t.Fatal("old idle timer retired a fresh worker")
		}
		finish()
		time.Sleep(leaseTTL + time.Second)
		if b.WorkerCount() != 0 {
			t.Fatal("idle worker not removed")
		}
		b.workers["7"] = true
		g, ctx, finish = leaseCallFixture(t, rs, 1)
		end := time.Now().Add(maxCallLifetime)
		for time.Now().Before(end) {
			time.Sleep(leaseTTL / 3)
			if !time.Now().Before(end) {
				break
			}
			g.Sequence++
			if _, err := rs.grantLease(g); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("renewals extended hard stop")
		}
		finish()
		synctest.Wait()
		if b.WorkerCount() != 0 {
			t.Fatal("hard stop did not retire worker")
		}
	})
}

func TestExecutionLeaseClientRenewsOnlyWithCurrentPolicy(t *testing.T) {
	for _, allow := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			rs, b := leaseRunnerFixture(t)
			b.slow = true
			var checks atomic.Int32
			c := leaseClientFixture(t, rs, func(_ context.Context, id string, rev int64) error {
				n := checks.Add(1)
				if id != "7" || rev != 2 || !allow && n > 1 {
					return errors.New("policy revoked")
				}
				return nil
			})
			req := ExecRequest{Argv: []string{"fixture"}, PolicyRevision: 2}
			_, err := c.Exec(t.Context(), "7", req)
			if (err == nil) != allow || checks.Load() < 2 {
				t.Fatalf("allow=%t count=%d err=%v", allow, checks.Load(), err)
			}
			time.Sleep(2 * leaseTTL)
			synctest.Wait()
			if b.WorkerCount() != 0 {
				t.Fatal("failed to retire worker")
			}
		})
	}
}

func TestExecutionLeasePendingInventoryRetryAndRestart(t *testing.T) {
	rs, b := leaseRunnerFixture(t)
	dir := t.TempDir()
	if err := rs.RestorePolicyFences(dir); err != nil {
		t.Fatal(err)
	}
	b.workers["7"] = true
	b.unconfirmed.Store(true)
	if err := rs.revokePolicy(t.Context(), "7", 4); err == nil {
		t.Fatal("accepted unconfirmed inventory")
	}
	f := rs.fence("7")
	f.mu.Lock()
	f.invalidateLeasesLocked() // synthetic shutdown before the scheduled retry
	f.mu.Unlock()
	synctest.Test(t, func(t *testing.T) {
		next, backend := leaseRunnerFixture(t)
		if err := next.RestorePolicyFences(dir); err != nil {
			t.Fatal(err)
		}
		backend.unconfirmed.Store(true)
		next.RetryPendingRevocations()
		synctest.Wait()
		if _, err := next.grantLease(leaseGrant{Consumer: "7", Revision: 4}); err == nil {
			t.Fatal("opened while pending")
		}
		backend.unconfirmed.Store(false)
		time.Sleep(leaseRetry + time.Second)
		synctest.Wait()
		_, _, finish := leaseCallFixture(t, next, 4)
		backend.workers["7"] = true
		if err := next.revokePolicy(t.Context(), "7", 4); err != nil {
			t.Fatal(err)
		}
		if backend.WorkerCount() != 1 {
			t.Fatal("duplicate receipt removed replacement")
		}
		finish()
		time.Sleep(leaseTTL + time.Second)
	})
}

func TestExecutionLeaseRejectsVersionSkewAndUnboundCalls(t *testing.T) {
	t.Setenv(EnvRunIsolation, "")
	if mode, err := RunIsolationFromEnv(); err != nil || mode != ModeRequired {
		t.Fatal("shared isolation default")
	}
	t.Setenv(EnvRunIsolation, "optional")
	if _, err := RunIsolationFromEnv(); err == nil {
		t.Fatal("accepted unknown mode")
	}
	rs, b := leaseRunnerFixture(t)
	current := func(context.Context, string, int64) error { return nil }
	c := leaseClientFixture(t, rs, current)
	if h, err := c.Health(t.Context()); err != nil || h.LeaseProtocol != leaseProtocol {
		t.Fatal(err)
	}
	if _, err := c.Exec(t.Context(), "7", ExecRequest{Argv: []string{"fixture"}}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("missing policy revision: %v", err)
	}
	c.isolation = ModeRequired
	if _, err := c.MCP(t.Context(), "7", MCPRequest{Server: "fixture", Method: "list", TimeoutMS: 200, PolicyRevision: 2}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("strict mode accepted task-level MCP: %v", err)
	}
	if _, err := c.Health(t.Context()); err == nil {
		t.Fatal("mismatched runner health")
	}
	req := ExecRequest{Argv: []string{"fixture"}, PolicyRevision: 2}
	if _, err := c.Exec(t.Context(), "7", req); err == nil {
		t.Fatal("downgraded required to shared")
	}
	c.isolation = ""
	if _, err := c.Exec(t.Context(), "7", req); err == nil {
		t.Fatal("accepted old panel")
	}
	c.isolation = IsolationShared
	rs.isolation = ""
	if _, err := c.Exec(t.Context(), "7", req); err == nil {
		t.Fatal("accepted old runner")
	}
	if b.WorkerCount() != 0 {
		t.Fatal("unexpected execution")
	}
}

func TestExecutionLeaseJournalFailureStillStopsManagedWorker(t *testing.T) {
	rs, b := leaseRunnerFixture(t)
	if err := rs.RestorePolicyFences(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rs.fenceDir); err != nil {
		t.Fatal(err)
	}
	b.workers["7"] = true
	if err := rs.revokePolicy(t.Context(), "7", 4); err == nil || b.WorkerCount() != 0 {
		t.Fatalf("stop despite journal error: %v", err)
	}
	if _, err := rs.grantLease(leaseGrant{Consumer: "7", Revision: 4}); err == nil {
		t.Fatal("reopened after failed journal write")
	}
	if err := os.Mkdir(rs.fenceDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := rs.revokePolicy(t.Context(), "7", 4); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionLeaseAdmissionAcrossIdleRetirement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rs, b := leaseRunnerFixture(t)
		b.workers["7"] = true
		_, _, finish := leaseCallFixture(t, rs, 1)
		finish()
		time.Sleep(leaseTTL - time.Second)
		permit, err := rs.grantLease(leaseGrant{Consumer: "7", Revision: 1, Operation: "exec"})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		if b.WorkerCount() != 1 {
			t.Fatal("idle retirement invalidated promised admission")
		}
		_, finish, err = rs.startCall(t.Context(), "7", 1, "exec", permit.Ticket, "")
		if err != nil {
			t.Fatal(err)
		}
		finish()
		time.Sleep(leaseTTL + time.Second)
		if b.WorkerCount() != 0 {
			t.Fatal("stale worker retained")
		}
	})
}

func TestExecutionLeaseStrictWorkspaceCheck(t *testing.T) {
	base := t.TempDir()
	owner, group := uint32(os.Geteuid()), uint32(os.Getegid())
	dir := filepath.Join(base, "7", "main")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, os.ModeSetgid|0770); err != nil {
		t.Fatal(err)
	}
	f := &runChecks{}
	verify := func() error { return f.verify(t.Context(), base, "7", "main", owner, group) }
	file := filepath.Join(dir, "ordinary")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "7", "alias")
	if err := os.Link(file, link); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err == nil {
		t.Fatal("legacy cross-run hard link accepted")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0770, os.ModeSetgid | 0777, os.ModeSetgid | 0775, os.ModeSetgid | 0771, os.ModeSetgid | os.ModeSticky | 0770, os.ModeSetgid | os.ModeSetuid | 0770} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if err := verify(); err == nil {
			t.Fatalf("cached unsafe mode %s", mode)
		}
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"-old", dir); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err == nil {
		t.Fatal("accepted replacement symlink")
	}
}
