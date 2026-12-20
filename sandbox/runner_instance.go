package sandbox

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const runnerLockName = ".safeguard-runner.lock"

var (
	errRunnerInUse         = errors.New("another runner owns this audit volume")
	errRunnerOwnershipLost = errors.New("runner audit volume ownership cannot be verified")
)

// ActiveRunner holds the one deployment lock across recovery, admission,
// revocation and HTTP shutdown. The lock inode is never removed on release.
// Replacing either the trusted directory or the file irrevocably stops this
// instance. Cluster deployments also require reliable cross-node locking.
type ActiveRunner struct {
	root       string
	rootInfo   os.FileInfo
	lock       *os.File
	server     *RunnerServer
	lifetime   context.Context
	invalidate context.CancelFunc
	work       sync.RWMutex
}

func validRunnerLock(root, st os.FileInfo) bool {
	return st.Mode().IsRegular() && st.Mode().Perm()&0077 == 0 && trustedOwner(st) && safeRunEntry(root, st)
}

func acquireRunner(root string) (*ActiveRunner, error) {
	if !safeBindRoot(root) {
		return nil, errors.New("invalid runner audit root")
	}
	if err := os.MkdirAll(root, 0750); err != nil {
		return nil, err
	}
	st, err := trustedDirectory(root)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, runnerLockName)
	if lock, err := os.Lstat(path); err == nil {
		if !validRunnerLock(st, lock) {
			return nil, errRunnerOwnershipLost
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := lockRunnerFile(path)
	if err != nil {
		return nil, err
	}
	lifetime, invalidate := context.WithCancel(context.Background())
	r := &ActiveRunner{root: root, rootInfo: st, lock: f, lifetime: lifetime, invalidate: invalidate}
	if err := r.check(); err != nil {
		_ = r.Close()
		return nil, err
	}
	// Reject mounts which silently accept every flock. This verifies local
	// exclusion only. The storage provider still has to enforce it remotely.
	probe, err := lockRunnerFile(path)
	if !errors.Is(err, errRunnerInUse) {
		if probe != nil {
			_ = probe.Close()
		}
		_ = r.Close()
		return nil, errors.New("cannot verify exclusive runner file locking")
	}
	return r, nil
}

func (r *ActiveRunner) check() error {
	select {
	case <-r.lifetime.Done():
		return errRunnerOwnershipLost
	default:
	}
	root, err := trustedDirectory(r.root)
	if err == nil && os.SameFile(root, r.rootInfo) {
		held, statErr := r.lock.Stat()
		current, pathErr := os.Lstat(filepath.Join(r.root, runnerLockName))
		if statErr == nil && pathErr == nil && validRunnerLock(root, current) && os.SameFile(held, current) {
			return nil
		}
	}
	r.invalidate()
	return errRunnerOwnershipLost
}

// OpenActiveRunner acquires ownership before even constructing the backend.
// A competing process must not touch the deployment ID, recovery journal or
// managed workers before discovering that the first process is still live.
func OpenActiveRunner(ctx context.Context, root, token, version string, build func() (Backend, error)) (*ActiveRunner, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, err := acquireRunner(root)
	if err != nil {
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			_ = r.Close()
		}
	}()
	backend, err := build()
	if err != nil {
		return nil, err
	}
	rs, err := NewRunnerServer(token, version, backend)
	if err != nil {
		return nil, err
	}
	if err := rs.RequireExecutionLeases(); err != nil {
		return nil, err
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	if err := rs.RestorePolicyFences(root); err != nil {
		return nil, fmt.Errorf("recover sandbox revocations: %w", err)
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := backend.Recover(ctx); err != nil {
		return nil, fmt.Errorf("verify managed resources during recovery: %w", err)
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.server, rs.owner = rs, r
	rs.RetryPendingRevocations()
	if reaper, ok := backend.(interface {
		startIdleReaper(context.Context, *ActiveRunner)
	}); ok {
		reaper.startIdleReaper(r.lifetime, r)
	}
	ready = true
	log.Print("[runner] exclusive recovery completed")
	return r, nil
}

// An ownership check must cover the whole operation. A delayed timer from a
// previous instance cannot clean up a successor's resources after handoff.
func (r *ActiveRunner) beginWork() bool {
	r.work.RLock()
	if r.check() != nil {
		r.work.RUnlock()
		return false
	}
	return true
}

func (r *ActiveRunner) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !r.beginWork() {
		http.Error(w, errRunnerOwnershipLost.Error(), http.StatusServiceUnavailable)
		return
	}
	defer r.work.RUnlock()
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.lifetime, func() {
		defer close(interrupted)
		cancel()
		// Body.Close may wait for an ongoing Read. Interrupt transport I/O
		// before closing, including a slow reader of the response.
		ctl := http.NewResponseController(w)
		now := time.Now()
		_ = ctl.SetReadDeadline(now)
		_ = ctl.SetWriteDeadline(now)
		if req.Body != nil {
			_ = req.Body.Close()
		}
	})
	defer func() {
		// ResponseWriter belongs to this handler only until it returns.
		if !stop() {
			<-interrupted
		}
	}()
	r.server.Handler().ServeHTTP(w, req.WithContext(ctx))
}

// Watch also stops a runner whose audit volume was replaced while idle.
func (r *ActiveRunner) Watch(ctx context.Context) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.lifetime.Done():
			return errRunnerOwnershipLost
		case <-ticker.C:
			if err := r.check(); err != nil {
				return err
			}
		}
	}
}

func (r *ActiveRunner) Close() error {
	r.invalidate()
	r.work.Lock()
	defer r.work.Unlock()
	if r.server != nil {
		r.server.fences.Range(func(_, value any) bool {
			f := value.(*policyFence)
			f.mu.Lock()
			f.invalidateLeasesLocked()
			f.mu.Unlock()
			return true
		})
	}
	return r.lock.Close()
}
