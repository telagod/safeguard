package sandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/telagod/safeguard/sandbox/leasepolicy"
)

const (
	ticketHeader       = "X-Safeguard-Execution-Ticket"
	leaseProtocol      = 2
	leaseTTL           = leasepolicy.TTL
	leaseRetry         = 5 * time.Second
	maxExecutionLeases = 1024
	// Stop admitting into an old worker well before its independent PID 1
	// lifetime limit, allowing in-flight calls their full deadline.
	rotateWorker      = leasepolicy.RotateAfter
	maxCallLifetime   = leasepolicy.MaxCallLifetime
	containerLifetime = leasepolicy.ContainerLifetime
)

// The HTTP path stays at /v2. Strict callers must not negotiate a
// pre-mount worker generation with the older shared-directory runner.
func protocolForIsolation(isolation string) int {
	if isolation == ModeRequired {
		return 3
	}
	return leaseProtocol
}

// A strict ticket authorizes exactly the request submitted at preflight.
// Serialize the decoded wire struct before applying defaults or filtering
// scope. The lease retains a digest, never argv, environment or file data.
func executionDigest(req ExecRequest) string {
	data, err := json.Marshal(req)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func validExecutionDigest(isolation, digest string) bool {
	if isolation != ModeRequired {
		return digest == ""
	}
	if len(digest) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

type leaseGrant struct {
	Protocol      int    `json:"protocol"`
	RequestDigest string `json:"request_digest,omitempty"`
	Isolation     string `json:"isolation"`
	Consumer      string `json:"consumer"`
	Revision      int64  `json:"revision"`
	Operation     string `json:"operation"`
	Ticket        string `json:"ticket,omitempty"`
	Sequence      uint64 `json:"sequence,omitempty"`
}

// This is a terminal receipt, never an execution or renewal grant. Its
// payload must match the one next heartbeat for the completed call.
type leaseCompletion struct {
	Completed leaseGrant `json:"completed"`
}

var errLeaseCompleted = errors.New("execution completed before renewal")

// errPolicyFenced marks a request rejected because the consumer's policy
// revision is stale or a revocation is pending. It is distinct from a worker
// retirement, which is retryable, and from a Docker outage.
var errPolicyFenced = errors.New("consumer fenced")

type executionLease struct {
	leaseGrant
	expires, hardStop time.Time
	call              *policyCall
	timer             *time.Timer
	replyAllowed      bool
}

// Protected by policyFence.mu. There is a timer per issued or active
// command, and at most one idle or retry timer per live consumer. No full
// scans of the historical revocation journal on the heartbeat path.
type leaseState struct {
	tickets   map[string]*executionLease
	completed map[string]*executionLease
	retiring  bool
	reaping   bool
	rotateAt  time.Time
	reap      *time.Timer
}

type managedLeaseBackend interface {
	enableLeases() string
	confirmStopped(context.Context, string) error
}

// RequireExecutionLeases is called before recovery and before HTTP startup.
// Derive the advertised policy from the actual backend, not a second flag.
func (rs *RunnerServer) RequireExecutionLeases() error {
	if rs.isolation != "" {
		return nil
	}
	b, ok := rs.backend.(managedLeaseBackend)
	if !ok {
		return errors.New("backend lacks local lease enforcement")
	}
	rs.isolation = b.enableLeases()
	if rs.isolation != ModeRequired && rs.isolation != IsolationShared {
		return errors.New("invalid run isolation")
	}
	log.Printf("[runner] execution leases v%d, run isolation=%s, lease=%s", protocolForIsolation(rs.isolation), rs.isolation, leaseTTL)
	if rs.isolation == IsolationShared {
		log.Print("[runner] WARNING: explicit shared workspace compatibility mode, no per-run isolation")
	}
	return nil
}

func (rs *RunnerServer) handleLease(w http.ResponseWriter, r *http.Request) {
	var in leaseGrant
	id := r.PathValue("id")
	if ValidateTaskID(id) != nil || !readRunnerJSON(w, r, 4096, &in) ||
		!validExecutionDigest(rs.isolation, in.RequestDigest) || in.Consumer != id || in.Revision <= 0 || in.Protocol != protocolForIsolation(rs.isolation) || in.Isolation != rs.isolation || rs.isolation == "" ||
		(in.Operation != "exec" && (in.Operation != "mcp" || rs.isolation != IsolationShared)) {
		writeRunnerErrCode(w, http.StatusConflict, "lease_invalid", "incompatible execution policy or lease request")
		return
	}
	out, err := rs.grantLease(in)
	if err == errLeaseCompleted {
		writeRunnerJSON(w, http.StatusGone, leaseCompletion{Completed: in})
		return
	}
	switch {
	case errors.Is(err, errWorkerRetiring):
		writeRunnerErrCode(w, http.StatusTooEarly, "worker_retiring", err.Error())
	case errors.Is(err, errPolicyFenced):
		writeRunnerErrCode(w, http.StatusConflict, "policy_fenced", err.Error())
	case err != nil:
		writeRunnerErrCode(w, http.StatusConflict, "lease_invalid", "lease request rejected")
	default:
		writeRunnerJSON(w, http.StatusOK, out)
	}
}

func (rs *RunnerServer) grantLease(in leaseGrant) (leaseGrant, error) {
	f := rs.fence(in.Consumer)
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if f.pending || in.Revision < f.minimum {
		return leaseGrant{}, fmt.Errorf("%w: policy revision pending or superseded", errPolicyFenced)
	}
	// A retiring/draining worker is a normal lifecycle state. Return the
	// retryable TooEarly signal for both new leases and renewals so the panel
	// waits for cleanup instead of treating this as a Docker outage.
	if f.draining || f.reaping || f.retiring {
		return leaseGrant{}, errWorkerRetiring
	}
	if in.Ticket != "" {
		// A renewal can extend only a live handler. Neither an unused ticket
		// nor an expired or reordered renewal can start a new lifetime.
		l := f.tickets[in.Ticket]
		if l == nil {
			// The last heartbeat may reach us after the response has been
			// flushed but before the panel has received it. Consume a single
			// exact match without recreating a permit or extending its timer.
			if done := f.completed[in.Ticket]; done != nil && now.Before(done.expires) && now.Before(done.hardStop) {
				next := done.leaseGrant
				next.Sequence++
				if in == next {
					done.timer.Stop()
					delete(f.completed, in.Ticket)
					return leaseGrant{}, errLeaseCompleted
				}
			}
		}
		if l == nil || l.call == nil || !now.Before(l.expires) || !now.Before(l.hardStop) {
			return leaseGrant{}, fmt.Errorf("%w: execution lease no longer active", errPolicyFenced)
		}
		expected := l.leaseGrant
		expected.Sequence++
		if in != expected {
			return leaseGrant{}, fmt.Errorf("%w: execution lease mismatch", errPolicyFenced)
		}
		l.Sequence = in.Sequence
		l.expires = earlier(now.Add(leaseTTL), l.hardStop)
		l.timer.Reset(time.Until(l.expires))
		return l.leaseGrant, nil
	}
	if !f.rotateAt.IsZero() && !now.Before(f.rotateAt) {
		return leaseGrant{}, errWorkerRetiring
	}
	if in.Sequence != 0 {
		return leaseGrant{}, fmt.Errorf("%w: missing execution ticket", errPolicyFenced)
	}
	if len(f.tickets) >= maxExecutionLeases {
		return leaseGrant{}, errWorkerRetiring
	}
	if f.tickets == nil {
		f.tickets = make(map[string]*executionLease)
	}
	in.Ticket = rand.Text()
	l := &executionLease{leaseGrant: in, expires: now.Add(leaseTTL), hardStop: now.Add(maxCallLifetime)}
	f.tickets[l.Ticket] = l
	l.timer = time.AfterFunc(leaseTTL, func() { rs.expireTicket(f, l) })
	return in, nil
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (rs *RunnerServer) admit(r *http.Request, id string, revision int64, digest string) (context.Context, func(), error) {
	op := "exec"
	if strings.HasSuffix(r.URL.Path, "/mcp") {
		op = "mcp"
	}
	if (rs.isolation != "") != strings.HasPrefix(r.URL.Path, "/v2/") {
		return nil, nil, errors.New("incompatible execution lease protocol")
	}
	return rs.startCall(r.Context(), id, revision, op, r.Header.Get(ticketHeader), digest)
}

func (rs *RunnerServer) resultAllowed(ctx context.Context, r *http.Request, id string) bool {
	if rs.isolation == "" {
		return true
	}
	f := rs.fence(id)
	f.mu.Lock()
	defer f.mu.Unlock()
	permit := f.tickets[r.Header.Get(ticketHeader)]
	if permit == nil || permit.call == nil || ctx.Err() != nil || !time.Now().Before(permit.expires) {
		return false
	}
	permit.replyAllowed = true
	return true
}

func (rs *RunnerServer) bindLeaseLocked(f *policyFence, id string, revision int64, op, ticket, digest string, c *policyCall) error {
	now := time.Now()
	l := f.tickets[ticket]
	if l == nil || l.call != nil || l.Consumer != id || l.Operation != op || l.RequestDigest != digest || !validExecutionDigest(rs.isolation, digest) || l.Revision != revision || !now.Before(l.expires) {
		return errors.New("missing, expired or reused execution ticket")
	}
	if f.reap != nil {
		f.reap.Stop()
		f.reap = nil
	}
	if f.rotateAt.IsZero() {
		f.rotateAt = now.Add(rotateWorker)
	}
	l.call = c
	return nil
}

func (rs *RunnerServer) expireTicket(f *policyFence, l *executionLease) {
	f.mu.Lock()
	defer f.mu.Unlock()
	completed := f.completed[l.Ticket] == l
	if !completed && f.tickets[l.Ticket] != l {
		return
	}
	if d := time.Until(l.expires); d > 0 {
		l.timer.Reset(d)
		return
	}
	if completed {
		delete(f.completed, l.Ticket)
		if len(f.completed) == 0 {
			f.completed = nil
		}
		return
	}
	delete(f.tickets, l.Ticket)
	if l.call == nil {
		return
	}
	// Only the stale RPC is cancelled here. Other live commands have
	// independent hard stops and can finish while new calls are fenced.
	f.retiring = true
	l.call.cancel()
	log.Printf("[runner] task %s: execution lease expired at policy revision %d, retiring worker", l.Consumer, l.Revision)
}

func (rs *RunnerServer) releaseLeaseLocked(f *policyFence, id, ticket string, canceled bool) {
	if l := f.tickets[ticket]; l != nil {
		delete(f.tickets, ticket)
		canceled = canceled || !time.Now().Before(l.expires)
		if !canceled && l.replyAllowed && !f.draining && !f.pending && !f.retiring && len(f.completed) < maxExecutionLeases {
			// Retain only the non-renewable proof under the original timer.
			// It does not count as active work or postpone retirement.
			if f.completed == nil {
				f.completed = make(map[string]*executionLease)
			}
			l.call = nil
			f.completed[ticket] = l
		} else {
			l.timer.Stop()
		}
	}
	if f.draining || f.pending {
		return
	}
	f.retiring = f.retiring || canceled || !time.Now().Before(f.rotateAt)
	if len(f.active) == 0 {
		delay := min(leaseTTL, time.Until(f.rotateAt))
		if f.retiring {
			delay = 0
		}
		rs.scheduleRetirementLocked(f, id, delay)
	}
}

func (f *policyFence) invalidateLeasesLocked() {
	if f.reap != nil {
		f.reap.Stop()
		f.reap = nil
	}
	for k, l := range f.tickets {
		l.timer.Stop()
		delete(f.tickets, k)
	}
	for _, l := range f.completed {
		l.timer.Stop()
	}
	f.completed = nil
}

// A timer racing with fresh work must recheck identity under the same lock
// as admission. Local retirement never manufactures a PG revocation number.
func (rs *RunnerServer) scheduleRetirementLocked(f *policyFence, id string, delay time.Duration) {
	if f.reap != nil {
		f.reap.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(delay, func() {
		if rs.owner != nil {
			if !rs.owner.beginWork() {
				return
			}
			defer rs.owner.work.RUnlock()
		}
		f.mu.Lock()
		if f.reap != t || f.draining {
			f.mu.Unlock()
			return
		}
		f.reap = nil
		if f.pending {
			rev := f.minimum
			f.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := rs.revokePolicy(ctx, id, rev); err != nil {
				log.Printf("[runner] task %s: revocation retry: %v", id, err)
			}
			return
		}
		if len(f.active) > 0 {
			f.mu.Unlock()
			return
		}
		if !f.retiring {
			// Honor a one-use permit issued just before the idle deadline.
			// Its expiry is fixed until bound to an active request.
			var deadline time.Time
			for _, permit := range f.tickets {
				if permit.expires.After(deadline) {
					deadline = permit.expires
				}
			}
			if d := time.Until(deadline); d > 0 {
				rs.scheduleRetirementLocked(f, id, d)
				f.mu.Unlock()
				return
			}
		}
		f.invalidateLeasesLocked()
		f.retiring, f.draining, f.reaping = true, true, true
		f.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err := rs.verifiedDelete(ctx, id)
		rs.finishDrain(f, id, err)
	})
	f.reap = t
}

func (rs *RunnerServer) finishDrain(f *policyFence, id string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.draining, f.reaping = false, false
	if rs.isolation == "" {
		return
	}
	if err == nil {
		f.retiring = false
		f.rotateAt = time.Time{}
		return
	}
	f.retiring = true
	log.Printf("[runner] task %s: cleanup unconfirmed, retrying: %v", id, err)
	rs.scheduleRetirementLocked(f, id, leaseRetry)
}

func (rs *RunnerServer) verifiedDelete(ctx context.Context, id string) error {
	if err := rs.backend.Delete(ctx, id); err != nil {
		return err
	}
	if rs.isolation != "" {
		if err := rs.backend.(managedLeaseBackend).confirmStopped(ctx, id); err != nil {
			return fmt.Errorf("post-delete inventory: %w", err)
		}
	}
	return nil
}

// Retry journal entries even if the panel never reconnects. Completed
// revisions remain idempotent across restart.
func (rs *RunnerServer) RetryPendingRevocations() {
	rs.fences.Range(func(k, v any) bool {
		f := v.(*policyFence)
		f.mu.Lock()
		if f.pending && !f.draining && f.reap == nil {
			rs.scheduleRetirementLocked(f, k.(string), 0)
		}
		f.mu.Unlock()
		return true
	})
}
