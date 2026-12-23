package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// NewPolicyClient is the production panel client. A grant is never renewed
// from cached task state, nor after a request has finished.
func NewPolicyClient(cfg PanelConfig, current func(context.Context, string, int64) error) (*Client, error) {
	if current == nil || (cfg.RunIsolation != ModeRequired && cfg.RunIsolation != IsolationShared) {
		return nil, errors.New("missing sandbox authorization check or run isolation")
	}
	c := NewClient(cfg.RunnerURL, cfg.RunnerToken)
	c.isolation, c.current = cfg.RunIsolation, current
	return c, nil
}

type executionTicketKey struct{}

var errWorkerRetiring = errors.New("sandbox worker retiring, retry after cleanup")

// errLeaseRetired marks an in-flight call whose worker was retired while it
// was running. The command may already have executed, so it is never retried
// automatically and must not pause the task as a runner outage.
var errLeaseRetired = errors.New("sandbox execution lease retired")

func (c *Client) requestLease(ctx context.Context, id string, grant leaseGrant) (leaseGrant, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.current(ctx, id, grant.Revision); err != nil {
		if ctx.Err() != nil {
			return leaseGrant{}, ctx.Err()
		}
		return leaseGrant{}, fmt.Errorf("%w: sandbox grant is not current: %v", ErrPolicyFenced, err)
	}
	var out leaseGrant
	err := c.doJSON(ctx, http.MethodPost, "/v2/tasks/"+url.PathEscape(id)+"/lease", grant, &out)
	if err != nil {
		return leaseGrant{}, err
	}
	want := grant
	want.Ticket = out.Ticket
	if out != want || out.Ticket == "" || grant.Ticket != "" && out.Ticket != grant.Ticket {
		return leaseGrant{}, fmt.Errorf("%w: unmatched sandbox lease receipt", ErrPolicyFenced)
	}
	return out, nil
}

func retryDelay(ctx context.Context, attempt int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second * time.Duration(1<<min(attempt, 3))):
		return nil
	}
}

func (c *Client) runLeased(ctx context.Context, id, op string, grant leaseGrant, req, out any) error {
	issuedAt := time.Now()
	// This context follows the exact RPC. Calls for the same consumer do
	// not keep each other alive. At most one renewal may be in flight.
	rpc, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func(grant leaseGrant) {
		tick := time.NewTicker(leaseTTL / 3)
		defer tick.Stop()
		// Use the start of the last successful request as a conservative
		// deadline. A completion receipt adds no time to the old lease.
		hardStop := issuedAt.Add(maxCallLifetime)
		validUntil := earlier(issuedAt.Add(leaseTTL), hardStop)
		for {
			select {
			case <-rpc.Done():
				return
			case <-tick.C:
				requested := time.Now()
				grant.Sequence++
				if _, err := c.requestLease(rpc, id, grant); err != nil {
					if err == errLeaseCompleted {
						// Only the original RPC can supply the result. Stop
						// heartbeats, but never wait beyond the last grant.
						select {
						case <-rpc.Done():
							return
						case <-time.After(time.Until(validUntil)):
							cancel(fmt.Errorf("%w: completed execution result missing", ErrRunnerUnavailable))
							return
						}
					}
					switch {
					case errors.Is(err, errWorkerRetiring):
						cancel(errLeaseRetired)
					case errors.Is(err, ErrPolicyFenced):
						cancel(fmt.Errorf("%w: execution lease renewal fenced", ErrPolicyFenced))
					default:
						cancel(fmt.Errorf("%w: execution lease renewal failed: %v", ErrRunnerUnavailable, err))
					}
					return
				}
				validUntil = earlier(requested.Add(leaseTTL), hardStop)
			}
		}
	}(grant)
	err := c.doJSON(context.WithValue(rpc, executionTicketKey{}, grant.Ticket), http.MethodPost, "/v2/tasks/"+url.PathEscape(id)+"/"+op, req, out)
	if cause := context.Cause(rpc); cause != nil && cause != context.Canceled && cause != context.DeadlineExceeded {
		if errors.Is(cause, ErrRunnerUnavailable) || errors.Is(cause, errWorkerRetiring) ||
			errors.Is(cause, errLeaseRetired) || errors.Is(cause, ErrPolicyFenced) {
			return cause
		}
	}
	return err
}

func (c *Client) executionRequest(ctx context.Context, id, op string, revision int64, req, out any) error {
	if err := ValidateTaskID(id); err != nil {
		return err
	}
	if c == nil || c.isolation == "" {
		// Embedded clients do not know the PG authority. Production runners
		// reject calls without a one-use v2 ticket.
		return c.doJSON(ctx, http.MethodPost, "/v1/tasks/"+url.PathEscape(id)+"/"+op, req, out)
	}
	if revision <= 0 {
		return fmt.Errorf("%w: missing sandbox policy revision", ErrBadRequest)
	}
	if op == "mcp" && c.isolation != IsolationShared {
		return fmt.Errorf("%w: shared stdio MCP unavailable with required isolation", ErrBadRequest)
	}
	var digest string
	if c.isolation == ModeRequired {
		exec, ok := req.(ExecRequest)
		if !ok || !validRunLeaf(exec.RunDir) {
			return fmt.Errorf("%w: invalid strict execution assignment", ErrBadRequest)
		}
		digest = executionDigest(exec)
		if digest == "" {
			return fmt.Errorf("%w: invalid strict execution request", ErrBadRequest)
		}
	}
	// Only preflight can be retried. A command is never submitted twice.
	// A retiring worker or a policy fence at admission is safe to retry with
	// a fresh lease; an outage is not.
	var lastErr error
	for attempt := 0; attempt < 7; attempt++ {
		if attempt > 0 {
			if err := retryDelay(ctx, attempt-1); err != nil {
				return err
			}
		}
		grant, err := c.requestLease(ctx, id, leaseGrant{RequestDigest: digest, Protocol: protocolForIsolation(c.isolation), Isolation: c.isolation, Consumer: id, Revision: revision, Operation: op})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, errWorkerRetiring) {
				lastErr = err
				continue
			}
			if errors.Is(err, ErrPolicyFenced) || errors.Is(err, ErrBadRequest) {
				return fmt.Errorf("cannot obtain execution lease: %w", err)
			}
			return fmt.Errorf("%w: cannot obtain execution lease: %v", ErrRunnerUnavailable, err)
		}
		err = c.runLeased(ctx, id, op, grant, req, out)
		if errors.Is(err, errWorkerRetiring) {
			// Admission rejected before the backend ran; retry with a fresh lease.
			lastErr = err
			continue
		}
		return err
	}
	if lastErr != nil {
		return lastErr
	}
	return errWorkerRetiring
}
