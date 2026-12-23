package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A fence is scoped to a single consumer ID, including derived sandboxes.
// It stops admissions before cancellation and waits for every admitted
// handler before deleting the old proxy. A stale retry must never remove a
// replacement that started after a successful acknowledgement.
type policyFence struct {
	leaseState
	mu       sync.Mutex
	minimum  int64
	pending  bool
	draining bool
	active   map[*policyCall]struct{}
	empty    chan struct{}
}
type policyCall struct {
	cancel          context.CancelFunc
	queueFence      *policyFence
	ticket          string
	canceledInQueue bool // protected by queueFence.mu
}

type strictQueueCallKey struct{}

// The previous batch may release the queue while a drain is still canceling
// its other calls. Recheck admission under the drain lock before dispatch.
// No queue or backend lock is held while waiting for this lock.
func (c *policyCall) leaveQueue(ctx context.Context) error {
	f := c.queueFence
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		c.canceledInQueue = err == context.Canceled
		return err
	}
	l := f.tickets[c.ticket]
	if f.draining || f.pending || l == nil || l.call != c || !time.Now().Before(l.expires) {
		c.cancel()
		return context.Canceled
	}
	return nil
}

type persistedFence struct {
	Consumer string `json:"consumer"`
	Revision int64  `json:"revision"`
	Pending  *bool  `json:"pending"`
}

// RestorePolicyFences must run before the production runner accepts calls.
// This directory is a sibling of the individual audit mounts. Task IDs can
// never start with a dot, so no worker or per-task proxy mounts the journal.
func (rs *RunnerServer) RestorePolicyFences(auditRoot string) error {
	if auditRoot == "" || rs.fenceDir != "" {
		return errors.New("invalid runner policy state directory")
	}
	if err := os.MkdirAll(auditRoot, 0750); err != nil {
		return err
	}
	if _, err := trustedDirectory(auditRoot); err != nil {
		return err
	}
	dir := filepath.Join(auditRoot, ".runner-revocations")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || !trustedOwner(st) || st.Mode().Perm()&0077 != 0 {
		return errors.New("runner policy state directory must be private")
	}
	if err := syncFenceDirectory(auditRoot); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id := entry.Name()
		if strings.HasPrefix(id, ".tmp-") {
			continue // Unpublished write interrupted before atomic rename.
		}
		meta, err := entry.Info()
		if err != nil {
			return err
		}
		if !isValidTaskID(id) || !meta.Mode().IsRegular() || !trustedOwner(meta) || meta.Mode().Perm()&0077 != 0 || meta.Size() > 512 {
			return fmt.Errorf("invalid runner policy record %q", id)
		}
		data, err := os.ReadFile(filepath.Join(dir, id))
		if err != nil {
			return err
		}
		var rec persistedFence
		if json.Unmarshal(data, &rec) != nil || rec.Consumer != id || rec.Revision <= 0 || rec.Pending == nil {
			return fmt.Errorf("invalid runner policy record %q", id)
		}
		rs.fences.Store(id, &policyFence{minimum: rec.Revision, pending: *rec.Pending})
	}
	rs.fenceDir = dir
	return nil
}

func syncFenceDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (rs *RunnerServer) persistFence(id string, revision int64, pending bool) error {
	if rs.fenceDir == "" {
		return nil // In-memory runners embedded in tests.
	}
	tmp, err := os.CreateTemp(rs.fenceDir, ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = json.NewEncoder(tmp).Encode(persistedFence{id, revision, &pending}); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(rs.fenceDir, id)); err != nil {
		return err
	}
	return syncFenceDirectory(rs.fenceDir)
}

func (rs *RunnerServer) fence(id string) *policyFence {
	v, _ := rs.fences.LoadOrStore(id, &policyFence{})
	return v.(*policyFence)
}

func (rs *RunnerServer) policyCall(ctx context.Context, id string, revision int64) (context.Context, func(), error) {
	return rs.startCall(ctx, id, revision, "", "", "")
}

func (rs *RunnerServer) startCall(ctx context.Context, id string, revision int64, op, ticket, digest string) (context.Context, func(), error) {
	if !isValidTaskID(id) {
		return nil, nil, ErrBadRequest
	}
	f := rs.fence(id)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending || revision < f.minimum {
		return nil, nil, fmt.Errorf("%w: policy was revoked", errPolicyFenced)
	}
	if f.draining || f.retiring {
		return nil, nil, errWorkerRetiring
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	c := &policyCall{cancel: cancel}
	if rs.isolation != "" {
		if err := rs.bindLeaseLocked(f, id, revision, op, ticket, digest, c); err != nil {
			cancel()
			return nil, nil, fmt.Errorf("%w: %v", errPolicyFenced, err)
		}
		if rs.isolation == ModeRequired && op == "exec" {
			c.queueFence, c.ticket = f, ticket
			ctx = context.WithValue(ctx, strictQueueCallKey{}, c)
		}
	}
	if len(f.active) == 0 {
		f.empty = make(chan struct{})
		f.active = make(map[*policyCall]struct{})
	}
	f.active[c] = struct{}{}
	// A rejected result can release its call before sending the fixed error.
	// The handler also defers this cleanup to cover every return and panic.
	return ctx, sync.OnceFunc(func() {
		canceled := ctx.Err() != nil
		cancel()
		f.mu.Lock()
		defer f.mu.Unlock()
		// A caller may abandon an assignment before it ever touched the
		// worker. The ticket is still consumed. A revocation, expiry or
		// previously scheduled retirement remains authoritative under f.mu.
		if c.canceledInQueue && context.Cause(parent) == context.Canceled {
			canceled = false
		}
		delete(f.active, c)
		if len(f.active) == 0 {
			close(f.empty)
		}
		if rs.isolation != "" {
			rs.releaseLeaseLocked(f, id, ticket, canceled)
		}
	}), nil
}

func (rs *RunnerServer) revokePolicy(ctx context.Context, id string, revision int64) error {
	if revision <= 0 {
		return ErrBadRequest
	}
	return rs.drainConsumer(ctx, id, revision, rs.verifiedDelete)
}

// Legacy kill/delete must also drain handlers that have passed admission but
// have not yet reached the backend. They cannot settle a versioned revocation.
func (rs *RunnerServer) drainConsumer(ctx context.Context, id string, revision int64, stop func(context.Context, string) error) (result error) {
	if !isValidTaskID(id) {
		return ErrBadRequest
	}
	f := rs.fence(id)
	f.mu.Lock()
	if f.draining || (revision == 0 && f.pending) || (revision > 0 && revision < f.minimum) {
		f.mu.Unlock()
		return errors.New("policy revision superseded or draining")
	}
	if revision > 0 && revision == f.minimum && !f.pending {
		f.mu.Unlock()
		return nil
	}
	if revision > 0 {
		f.minimum, f.pending = revision, true
	}
	f.draining = true
	f.invalidateLeasesLocked()
	for c := range f.active {
		c.cancel()
	}
	empty, wait := f.empty, len(f.active) > 0
	f.mu.Unlock()
	defer func() { rs.finishDrain(f, id, result) }()
	var journalErr error
	if revision > 0 {
		if err := rs.persistFence(id, revision, true); err != nil {
			journalErr = fmt.Errorf("record pending policy revocation: %w", err)
			if rs.isolation == "" {
				return journalErr
			}
			// Managed backends can independently verify an absent worker.
			// Keep the fence closed and retry the missing record, but do
			// not let a full audit volume keep the old worker running.
		}
	}
	if wait {
		select {
		case <-empty:
		case <-ctx.Done():
			return errors.Join(journalErr, ctx.Err())
		}
	}
	if err := stop(ctx, id); err != nil || revision == 0 || journalErr != nil {
		return errors.Join(journalErr, err)
	}
	// The matching acknowledgement is durable before a replacement can be
	// admitted. After restart a duplicate receipt cannot delete the new worker.
	if err := rs.persistFence(id, revision, false); err != nil {
		return fmt.Errorf("record completed policy revocation: %w", err)
	}
	f.mu.Lock()
	f.pending = false
	f.mu.Unlock()
	return nil
}

type RevocationReceipt struct {
	Consumer string `json:"consumer,omitempty"`
	Revision int64  `json:"revision"`
	Deleted  bool   `json:"deleted"`
}

func (rs *RunnerServer) handleRevoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Revision int64 `json:"revision"`
	}
	if ValidateTaskID(id) != nil || !readRunnerJSON(w, r, 4096, &in) || in.Revision <= 0 {
		writeRunnerErr(w, 400, "invalid revocation request")
		return
	}
	if err := rs.revokePolicy(r.Context(), id, in.Revision); err != nil {
		rs.writeBackendErr(w, id, err)
		return
	}
	writeRunnerJSON(w, 200, RevocationReceipt{Revision: in.Revision, Deleted: true, Consumer: id})
}

func (c *Client) Revoke(ctx context.Context, taskID string, revision int64) (RevocationReceipt, error) {
	if err := ValidateTaskID(taskID); err != nil {
		return RevocationReceipt{}, err
	}
	if revision <= 0 {
		return RevocationReceipt{}, ErrBadRequest
	}
	var out RevocationReceipt
	err := c.doJSON(ctx, http.MethodPost, "/v1/tasks/"+url.PathEscape(taskID)+"/revoke", map[string]int64{"revision": revision}, &out)
	if err == nil && (!out.Deleted || out.Revision != revision || c.isolation != "" && out.Consumer != taskID) {
		err = fmt.Errorf("%w: unmatched policy receipt", ErrRunnerUnavailable)
	}
	return out, err
}
