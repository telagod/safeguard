//go:build linux

package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLiveRunFixtureWithChownOnly(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root in an isolated Linux test environment")
	}
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		// Scope the drop to this thread. Go discards the locked thread when
		// the goroutine exits, leaving the rest of the test process untouched.
		runtime.LockOSThread()
		header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
		var caps [2]unix.CapUserData
		caps[0].Effective, caps[0].Permitted = 1<<unix.CAP_CHOWN, 1<<unix.CAP_CHOWN
		if err := unix.Capset(&header, &caps[0]); err != nil {
			done <- err
			return
		}
		done <- newLiveRunLeaves(dir)
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "main"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := newLiveRunLeaves(dir); !errors.Is(err, os.ErrExist) {
		t.Fatal("attempted to repair existing run leaf", err)
	}
	if st, err := os.Lstat(filepath.Join(dir, "main")); err != nil || st.Mode().Perm() != 0700 {
		t.Fatal("existing run leaf mutated", err)
	}
}
