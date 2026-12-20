//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

type runnerStartupFixture struct {
	*leaseBackendFixture
	builds, recoveries int
	fail               error
}

func newRunnerStartupFixture() *runnerStartupFixture {
	return &runnerStartupFixture{leaseBackendFixture: &leaseBackendFixture{fakeBackend: newFakeBackend()}}
}

func (f *runnerStartupFixture) build() (Backend, error) {
	f.builds++
	return f, nil
}

func (f *runnerStartupFixture) Recover(context.Context) (int, error) {
	f.recoveries++
	return 0, f.fail
}

func TestActiveRunnerExclusiveBeforeRecovery(t *testing.T) {
	root := filepath.Join(t.TempDir(), "audit")
	f := newRunnerStartupFixture()
	open := func() (*ActiveRunner, error) {
		return OpenActiveRunner(t.Context(), root, "fixture", "local", f.build)
	}
	first, err := open()
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(root, runnerLockName)
	st, err := os.Lstat(lock)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("non-private lock", err)
	}
	// The duplicate must not even try to read a journal. The interrupted
	// synthetic record is deliberately invalid and removed before restart.
	record := filepath.Join(root, ".runner-revocations", "99")
	if err := os.WriteFile(record, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := open(); !errors.Is(err, errRunnerInUse) || duplicate != nil {
		t.Fatalf("second startup touched recovery state: %v", err)
	}
	if f.builds != 1 || f.recoveries != 1 || len(f.deleted) != 0 || first.check() != nil {
		t.Fatalf("first runner interrupted: builds=%d recoveries=%d deletions=%d", f.builds, f.recoveries, len(f.deleted))
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	now, err := os.Lstat(lock)
	if err != nil || !os.SameFile(st, now) || f.recoveries != 2 {
		t.Fatal("restart lost lock inode", err)
	}
}

func TestActiveRunnerStartupFailureReleasesLock(t *testing.T) {
	root := t.TempDir()
	f := newRunnerStartupFixture()
	f.fail = errors.New("synthetic recovery failure")
	if _, err := OpenActiveRunner(t.Context(), root, "fixture", "local", f.build); !errors.Is(err, f.fail) {
		t.Fatal(err)
	}
	f.fail = nil
	r, err := OpenActiveRunner(t.Context(), root, "fixture", "local", f.build)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
}

func TestActiveRunnerLossIsPermanent(t *testing.T) {
	root := t.TempDir()
	f := newRunnerStartupFixture()
	r, err := OpenActiveRunner(t.Context(), root, "fixture", "local", f.build)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	path := filepath.Join(root, runnerLockName)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("lost ownership still serving: %d", response.Code)
		}
		if _, err := os.Stat(path + ".old"); err == nil {
			if err := os.Rename(path+".old", path); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := r.Watch(ctx); !errors.Is(err, errRunnerOwnershipLost) {
		t.Fatal("loss not reported", err)
	}
}

func TestActiveRunnerRejectsUnsafeLockBeforeBackend(t *testing.T) {
	for _, kind := range []string{"symlink", "link", "shared", "directory", "writable-root"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "audit")
			if err := os.Mkdir(root, 0750); err != nil {
				t.Fatal(err)
			}
			name := filepath.Join(root, runnerLockName)
			target := filepath.Join(base, "fixture")
			if err := os.WriteFile(target, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(target, name)
			case "link":
				err = os.Link(target, name)
			case "shared":
				if err = os.WriteFile(name, nil, 0600); err == nil {
					err = os.Chmod(name, 0644)
				}
			case "directory":
				err = os.Mkdir(name, 0700)
			case "writable-root":
				err = os.Chmod(root, 0775)
			}
			if err != nil {
				t.Fatal(err)
			}
			f := newRunnerStartupFixture()
			if _, err := OpenActiveRunner(t.Context(), root, "fixture", "local", f.build); err == nil || f.builds != 0 {
				t.Fatal("unsafe lock accepted")
			}
			if body, err := os.ReadFile(target); err != nil || string(body) != "fixture" {
				t.Fatal("fixture altered", err)
			}
		})
	}
}

// An idle timer can still be armed when a deployment is handed off. Neither
// that timer nor a queued revocation retry may reach the next instance.
func TestActiveRunnerHandoffRetiresLocalTimers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		f := newRunnerStartupFixture()
		first, err := OpenActiveRunner(t.Context(), root, "fixture", "local", f.build)
		if err != nil {
			t.Fatal(err)
		}
		_, _, done := leaseCallFixture(t, first.server, 1)
		done()
		f.unconfirmed.Store(true)
		if err := first.server.revokePolicy(t.Context(), "8", 2); err == nil {
			t.Fatal("accepted unconfirmed deletion")
		}
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		// Delay the successor's own reconciliation to isolate the old timers.
		second, err := acquireRunner(root)
		if err != nil {
			t.Fatal(err)
		}
		defer second.Close()
		f.unconfirmed.Store(false)
		f.workers["7"], f.workers["8"] = true, true
		time.Sleep(2 * leaseTTL)
		synctest.Wait()
		if f.WorkerCount() != 2 || len(f.deleted) != 0 {
			t.Fatal("old runner cleaned up a successor's resources")
		}
	})
}

type runnerDrainingFixture struct {
	*runnerStartupFixture
	started, finish chan struct{}
}

func (b *runnerDrainingFixture) Delete(ctx context.Context, id string) error {
	close(b.started)
	<-b.finish
	return b.runnerStartupFixture.Delete(ctx, id)
}

func TestActiveRunnerHoldsLockDuringDelayedCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		b := &runnerDrainingFixture{newRunnerStartupFixture(), make(chan struct{}), make(chan struct{})}
		r, err := OpenActiveRunner(t.Context(), root, "fixture", "local", func() (Backend, error) { return b, nil })
		if err != nil {
			t.Fatal(err)
		}
		_, _, done := leaseCallFixture(t, r.server, 1)
		done()
		time.Sleep(leaseTTL + time.Second)
		<-b.started
		closed := make(chan error, 1)
		go func() { closed <- r.Close() }()
		<-r.lifetime.Done()
		if successor, err := acquireRunner(root); !errors.Is(err, errRunnerInUse) || successor != nil {
			t.Error("concurrent cleanup and recovery allowed", err)
		}
		close(b.finish)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}

type pendingBody struct {
	io.ReadCloser
	started chan struct{}
}

func (b pendingBody) Read(p []byte) (int, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	return b.ReadCloser.Read(p)
}

func TestActiveRunnerPartialBodyDoesNotBlockHandoff(t *testing.T) {
	root := t.TempDir()
	f := newRunnerStartupFixture()
	active, err := OpenActiveRunner(t.Context(), root, t.Name(), "local", f.build)
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = pendingBody{r.Body, read}
		active.ServeHTTP(w, r)
	}))
	defer srv.Close()
	conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "POST /v2/tasks/7/lease HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer %s\r\nContent-Length: 2048\r\n\r\n{", t.Name()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-read:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not start reading the partial body")
	}
	closed := make(chan error, 1)
	go func() { closed <- active.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("partial HTTP body prevented runner shutdown")
	}
	next, err := OpenActiveRunner(t.Context(), root, t.Name(), "local", f.build)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
