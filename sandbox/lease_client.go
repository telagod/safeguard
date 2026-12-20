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

func (c *Client) requestLease(ctx context.Context, id string, grant leaseGrant) (leaseGrant, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.current(ctx, id, grant.Revision); err != nil {
		return leaseGrant{}, fmt.Errorf("sandbox grant is not current: %w", err)
	}
	var out leaseGrant
	err := c.doJSON(ctx, http.MethodPost, "/v2/tasks/"+url.PathEscape(id)+"/lease", grant, &out)
	if err != nil {
		return leaseGrant{}, err
	}
	want := grant
	want.Ticket = out.Ticket
	if out != want || out.Ticket == "" || grant.Ticket != "" && out.Ticket != grant.Ticket {
		return leaseGrant{}, errors.New("unmatched sandbox lease receipt")
	}
	return out, nil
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
	var grant leaseGrant
	var issuedAt time.Time
	var err error
	// Only preflight can be retried. A command is never submitted twice.
	// Cleanup after normal idle retirement need not pause a healthy task.
	for attempt := 0; ; attempt++ {
		issuedAt = time.Now()
		grant, err = c.requestLease(ctx, id, leaseGrant{RequestDigest: digest, Protocol: protocolForIsolation(c.isolation), Isolation: c.isolation, Consumer: id, Revision: revision, Operation: op})
		if !errors.Is(err, errWorkerRetiring) {
			break
		}
		if attempt >= 6 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second * time.Duration(1<<min(attempt, 3))):
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: cannot obtain execution lease: %v", ErrRunnerUnavailable, err)
	}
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
					cancel(fmt.Errorf("%w: execution lease renewal failed: %v", ErrRunnerUnavailable, err))
					return
				}
				validUntil = earlier(requested.Add(leaseTTL), hardStop)
			}
		}
	}(grant)
	err = c.doJSON(context.WithValue(rpc, executionTicketKey{}, grant.Ticket), http.MethodPost, "/v2/tasks/"+url.PathEscape(id)+"/"+op, req, out)
	if cause := context.Cause(rpc); errors.Is(cause, ErrRunnerUnavailable) {
		return cause
	}
	return err
}
