//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/telagod/safeguard/sandbox/instancelock"
	"github.com/telagod/safeguard/server"
)

type workspaceDirectoryFixture struct {
	os.FileInfo
	owner syscall.Stat_t
}

func (d workspaceDirectoryFixture) Sys() any { return &d.owner }

func TestWorkspaceLocksRejectExecutorOwnedAndWritableParents(t *testing.T) {
	dir, priv := syntheticWorkspace(t)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	l := &workspaceLocks{priv: priv}
	for _, owner := range []syscall.Stat_t{
		{Uid: priv.UID}, {Gid: priv.GID},
		{Uid: server.DefaultExecUID}, {Gid: server.DefaultExecGID},
	} {
		if l.safeDir(workspaceDirectoryFixture{info, owner}, false) {
			t.Fatal("worker could replace a workspace lock")
		}
	}
	if !l.safeDir(workspaceDirectoryFixture{info, syscall.Stat_t{Uid: 1200, Gid: 1200}}, false) {
		t.Fatal("a bind mount with an unrelated administrator UID must still work")
	}
}

func syntheticWorkspace(t *testing.T) (string, server.ExecPrivilege) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "data"), server.ExecPrivilege{Enabled: true, UID: 23571, GID: 23571}
}

func TestWorkspaceLocksExcludeMigrationThroughShutdown(t *testing.T) {
	dir, priv := syntheticWorkspace(t)
	active, err := acquireWorkspaceLocks(dir, priv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(active.Close)
	leaf := filepath.Join(dir, "tasks", "2", "main")
	if err := os.MkdirAll(leaf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(leaf, os.ModeSetgid|0o770); err != nil {
		t.Fatal(err)
	}
	if err := active.Check(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, panelLockName)
	before, err := os.Lstat(path)
	if err != nil || before.Mode().Perm() != 0o600 {
		t.Fatal("expected a private lock", err)
	}
	other := priv
	other.GID++
	if duplicate, err := acquireWorkspaceLocks(dir, other); duplicate != nil || !errors.Is(err, instancelock.ErrBusy) {
		t.Fatal("second executor must not touch an active workspace", err)
	}
	active.Close()
	restarted, err := acquireWorkspaceLocks(dir, priv)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("lock must be reused across restart", err)
	}
	if st, err := os.Stat(leaf); err != nil || st.Mode().Perm() != 0o770 {
		t.Fatal("startup guard changed a run directory", err)
	}
}

func TestWorkspaceLocksReleasePartialAcquisition(t *testing.T) {
	for _, volume := range []string{"tasks", "sessions"} {
		t.Run(volume, func(t *testing.T) {
			dir, priv := syntheticWorkspace(t)
			if err := os.MkdirAll(filepath.Join(dir, volume), 0o755); err != nil {
				t.Fatal(err)
			}
			// Simulate another panel with its own data root and a shared volume.
			holder := &workspaceLocks{priv: priv}
			if err := holder.lockDir(filepath.Join(dir, volume)); err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			if duplicate, err := acquireWorkspaceLocks(dir, priv); duplicate != nil || !errors.Is(err, instancelock.ErrBusy) {
				t.Fatal("shared volume was not protected", err)
			}
			holder.Close()
			retry, err := acquireWorkspaceLocks(dir, priv)
			if err != nil {
				t.Fatal("incomplete acquisition must release earlier locks", err)
			}
			retry.Close()
		})
	}
}

func TestWorkspaceLocksRejectUnsafeLocations(t *testing.T) {
	for _, scenario := range []string{"linked ancestor", "linked root", "linked task volume", "linked file", "hard link", "public file", "writable root", "writable volume"} {
		t.Run(scenario, func(t *testing.T) {
			dir, priv := syntheticWorkspace(t)
			other := filepath.Join(filepath.Dir(dir), "outside")
			if err := os.Mkdir(other, 0o700); err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(other, "fixture")
			if err := os.WriteFile(sentinel, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			lock := filepath.Join(dir, panelLockName)
			var err error
			switch scenario {
			case "linked ancestor":
				err = os.Symlink(other, filepath.Join(dir, "link"))
				dir = filepath.Join(dir, "link", "child")
			case "linked root":
				dir = filepath.Join(dir, "link")
				err = os.Symlink(other, dir)
			case "linked task volume":
				err = os.Symlink(other, filepath.Join(dir, "tasks"))
			case "linked file":
				err = os.Symlink(sentinel, lock)
			case "hard link":
				err = os.Link(sentinel, lock)
			case "public file":
				if err := os.WriteFile(lock, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				err = os.Chmod(lock, 0o644)
			case "writable root":
				err = os.Chmod(dir, 0o777)
			case "writable volume":
				if err := os.Mkdir(filepath.Join(dir, "sessions"), 0o755); err != nil {
					t.Fatal(err)
				}
				err = os.Chmod(filepath.Join(dir, "sessions"), 0o777)
			}
			if err != nil {
				t.Fatal(err)
			}
			if held, err := acquireWorkspaceLocks(dir, priv); err == nil || held != nil {
				t.Fatal("unsafe workspace was accepted")
			}
			entries, err := os.ReadDir(other)
			if err != nil || len(entries) != 1 || entries[0].Name() != "fixture" {
				t.Fatal("lock affected a different tree", err)
			}
		})
	}
}

func TestWorkspaceLocksDetectReplacedRootOrFile(t *testing.T) {
	for _, item := range []string{"tasks", panelLockName} {
		t.Run(item, func(t *testing.T) {
			dir, priv := syntheticWorkspace(t)
			held, err := acquireWorkspaceLocks(dir, priv)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			path := filepath.Join(dir, item)
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			if item == panelLockName {
				err = os.WriteFile(path, nil, 0o600)
			} else {
				err = os.Mkdir(path, 0o755)
			}
			if err != nil || held.Check() == nil {
				t.Fatal("replaced workspace must lose ownership", err)
			}
		})
	}
}
