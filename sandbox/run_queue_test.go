package sandbox

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
)

func TestRunQueueKeepsConcurrencyAndOrdersDifferentAssignments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q runQueue
		main := ExecRequest{RunDir: "main", restrictRun: true}
		first, err := q.acquire(t.Context(), "one", main)
		if err != nil {
			t.Fatal(err)
		}
		second, err := q.acquire(t.Context(), "one", main)
		if err != nil {
			t.Fatal(err)
		}
		other, err := q.acquire(t.Context(), "two", main)
		if err != nil {
			t.Fatal(err)
		}
		other()

		type result struct {
			done func()
			err  error
		}
		queue := func(ctx context.Context, req ExecRequest) <-chan result {
			t.Helper()
			c := make(chan result, 1)
			go func() {
				done, err := q.acquire(ctx, "one", req)
				c <- result{done, err}
			}()
			synctest.Wait()
			if len(c) != 0 {
				t.Fatal("crossed an active assignment")
			}
			return c
		}
		intent := ExecRequest{RunDir: "i1", restrictRun: true}
		i1, i2 := queue(t.Context(), intent), queue(t.Context(), intent)
		ctx, cancel := context.WithCancel(t.Context())
		withdrawn := queue(ctx, ExecRequest{RunDir: "i2", restrictRun: true})
		back := queue(t.Context(), main)
		changed := main
		changed.ScopeDomains = []string{"example.invalid"}
		scope := queue(t.Context(), changed)
		cancel()
		if res := <-withdrawn; res.done != nil || !errors.Is(res.err, context.Canceled) {
			t.Fatal("cancelled assignment admitted", res.err)
		}
		first()
		first()
		synctest.Wait()
		if len(i1)+len(i2)+len(back)+len(scope) != 0 {
			t.Fatal("advanced before the entire active batch drained")
		}
		second()
		synctest.Wait()
		if len(i1) != 1 || len(i2) != 1 || len(back) != 0 || len(scope) != 0 {
			t.Fatal("FIFO batch ordering or same-leaf concurrency lost")
		}
		(<-i1).done()
		(<-i2).done()
		synctest.Wait()
		if len(back) != 1 || len(scope) != 0 {
			t.Fatal("a policy change overlapped the previous worker")
		}
		(<-back).done()
		(<-scope).done()
		if len(q.tasks) != 0 {
			t.Fatal("finished assignments retained")
		}
	})
}

func TestRunQueueRevocationCannotWakeCancelledCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q runQueue
		active, err := q.acquire(t.Context(), "a", ExecRequest{RunDir: "main", restrictRun: true})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 64; i++ {
			ctx, cancel := context.WithCancel(t.Context())
			wait := make(chan error, 1)
			go func() {
				done, err := q.acquire(ctx, "a", ExecRequest{RunDir: "i1", restrictRun: true})
				if done != nil {
					done()
				}
				wait <- err
			}()
			synctest.Wait()
			cancel()
			if err := <-wait; !errors.Is(err, context.Canceled) {
				t.Fatalf("call %d: %v", i, err)
			}
			if len(q.tasks["a"]) != 1 {
				t.Fatal("cancelled slot leaked")
			}
		}
		active()
		if len(q.tasks) != 0 {
			t.Fatal("queue leak")
		}
	})
}

func TestStrictLeaseProtocolRejectsTaskWideRunner(t *testing.T) {
	rs, _ := leaseRunnerFixture(t)
	current := func(context.Context, string, int64) error { return nil }
	c := leaseClientFixture(t, rs, current)
	c.isolation, rs.isolation = ModeRequired, ModeRequired
	if h, err := c.Health(t.Context()); err != nil || h.LeaseProtocol != 3 {
		t.Fatalf("required mount protocol: %+v %v", h, err)
	}
	g := leaseGrant{Protocol: 2, Consumer: "7", Operation: "exec", Isolation: ModeRequired, Revision: 1}
	if _, err := c.requestLease(t.Context(), "7", g); err == nil {
		t.Fatal("old runner protocol issued a strict lease")
	}
	g.Protocol = 3
	g.RequestDigest = executionDigest(ExecRequest{Argv: []string{"true"}, PolicyRevision: 1, RunDir: "main"})
	if _, err := c.requestLease(t.Context(), "7", g); err != nil {
		t.Fatal(err)
	}
	stopTestLeaseTimers(t, rs, "7")
}

func TestStrictTicketBindsExactExecution(t *testing.T) {
	rs, _ := leaseRunnerFixture(t)
	current := func(context.Context, string, int64) error { return nil }
	c := leaseClientFixture(t, rs, current)
	c.isolation, rs.isolation = ModeRequired, ModeRequired
	stopTestLeaseTimers(t, rs, "7")
	original := ExecRequest{RunDir: "main", Argv: []string{"true"}, PolicyRevision: 3, TimeoutMS: 2400, ScopeDomains: []string{"example.invalid"}}
	g, err := c.requestLease(t.Context(), "7", leaseGrant{Protocol: 3, RequestDigest: executionDigest(original), Consumer: "7", Operation: "exec", Isolation: ModeRequired, Revision: 3})
	if err != nil {
		t.Fatal(err)
	}
	send := func(r ExecRequest) error {
		ctx := context.WithValue(t.Context(), executionTicketKey{}, g.Ticket)
		return c.doJSON(ctx, http.MethodPost, "/v2/tasks/7/exec", r, nil)
	}
	for label, mutate := range map[string]func(*ExecRequest){
		"run":         func(r *ExecRequest) { r.RunDir = "i1" },
		"cwd":         func(r *ExecRequest) { r.Workdir = "/workspace/main/sub" },
		"scope":       func(r *ExecRequest) { r.ScopeDomains = []string{"different.invalid"} },
		"access":      func(r *ExecRequest) { r.AllowPublicEgress = true },
		"duration":    func(r *ExecRequest) { r.TimeoutMS-- },
		"argv":        func(r *ExecRequest) { r.Argv = []string{"false"} },
		"environment": func(r *ExecRequest) { r.Env = map[string]string{"TEST": "other"} },
	} {
		changed := original
		mutate(&changed)
		if err := send(changed); !errors.Is(err, ErrDockerUnavailable) {
			t.Errorf("%s mismatch accepted: %v", label, err)
		}
	}
	if err := send(original); err != nil {
		t.Fatal("ticket rejected exact request", err)
	}
	if err := send(original); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatal("reused ticket", err)
	}
}

func TestSharedQueueSeparatesScopesWithoutSplittingDirectories(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q runQueue
		a, _ := q.acquire(t.Context(), "one", ExecRequest{RunDir: "i2"})
		b, _ := q.acquire(t.Context(), "one", ExecRequest{RunDir: "main"})
		next := make(chan func(), 1)
		go func() {
			done, _ := q.acquire(t.Context(), "one", ExecRequest{AllowPublicEgress: true})
			next <- done
		}()
		a()
		synctest.Wait()
		if len(next) != 0 {
			t.Fatal("changed policy during an active shared session")
		}
		b()
		(<-next)()
		if len(q.tasks) != 0 {
			t.Fatal("leaked shared queue")
		}
	})
}
