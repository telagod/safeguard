package sandbox

import (
	"context"
	"errors"
	"testing"
)

func TestLeaseRetirementIsRetryableAndPolicyFenceIsNotDocker(t *testing.T) {
	rs, _ := leaseRunnerFixture(t)
	stopTestLeaseTimers(t, rs, "7")
	rs.isolation = ModeRequired
	c := leaseClientFixture(t, rs, func(context.Context, string, int64) error { return nil })
	c.isolation = ModeRequired
	req := ExecRequest{RunDir: "main", Argv: []string{"true"}, PolicyRevision: 1}
	grant := leaseGrant{
		Protocol: protocolForIsolation(ModeRequired), RequestDigest: executionDigest(req),
		Consumer: "7", Operation: "exec", Isolation: ModeRequired, Revision: 1,
	}
	f := rs.fence("7")
	f.mu.Lock()
	f.retiring = true
	f.mu.Unlock()
	if _, err := c.requestLease(t.Context(), "7", grant); !errors.Is(err, errWorkerRetiring) {
		t.Fatalf("retiring lease error = %v, want retryable retirement", err)
	}
	f.mu.Lock()
	f.retiring = false
	f.pending = true
	f.minimum = 2
	f.mu.Unlock()
	_, err := c.requestLease(t.Context(), "7", grant)
	if !errors.Is(err, ErrPolicyFenced) {
		t.Fatalf("fenced lease error = %v, want ErrPolicyFenced", err)
	}
	if IsUnavailable(err) {
		t.Fatal("policy fence must not be classified as a runner or Docker outage")
	}
}
