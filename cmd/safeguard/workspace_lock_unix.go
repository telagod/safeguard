//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/telagod/safeguard/sandbox/instancelock"
	"github.com/telagod/safeguard/server"
)

const panelLockName = ".safeguard-panel.lock"

type workspaceLock struct {
	dir  string
	base os.FileInfo
	file *os.File
}

type workspaceLocks struct {
	priv server.ExecPrivilege
	held []workspaceLock
}

// A host bind mount may have its own administrator UID. The default worker
// and any custom executor must both be unable to replace entries. Sticky
// ancestors (such as /tmp) protect their trusted child from replacement.
func (l *workspaceLocks) safeDir(st os.FileInfo, ancestor bool) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || s.Uid == l.priv.UID || s.Uid == server.DefaultExecUID {
		return false
	}
	if ancestor && st.Mode()&os.ModeSticky != 0 {
		return true
	}
	return st.Mode().Perm()&0o002 == 0 &&
		(st.Mode().Perm()&0o020 == 0 || s.Gid != l.priv.GID && s.Gid != server.DefaultExecGID)
}

func validPanelLock(base, entry os.FileInfo) bool {
	dir, dirOK := base.Sys().(*syscall.Stat_t)
	file, fileOK := entry.Sys().(*syscall.Stat_t)
	return dirOK && fileOK && dir.Dev == file.Dev && file.Nlink == 1 && file.Uid == uint32(os.Geteuid()) &&
		entry.Mode().IsRegular() && entry.Mode().Perm()&0o077 == 0 && entry.Size() == 0
}

// Hold the data root before touching its children. The task and session
// roots may be separate volumes shared by panels with distinct data roots.
// A duplicate must not migrate any permissions, even if its PG DSN differs.
func acquireWorkspaceLocks(data string, priv server.ExecPrivilege) (*workspaceLocks, error) {
	l := &workspaceLocks{priv: priv}
	if !priv.Enabled {
		return l, nil
	}
	if !filepath.IsAbs(data) || filepath.Clean(data) != data || data == "/" {
		return nil, errors.New("workspace requires an absolute data directory below the filesystem root")
	}
	base := "/"
	parts := strings.Split(strings.TrimPrefix(data, "/"), "/")
	for i, part := range parts {
		base = filepath.Join(base, part)
		if err := l.ensureDir(base, i < len(parts)-1); err != nil {
			return nil, err
		}
	}
	for _, dir := range []string{data, filepath.Join(data, "tasks"), filepath.Join(data, "sessions")} {
		if err := l.lockDir(dir); err != nil {
			l.Close()
			return nil, fmt.Errorf("lock %s: %w", dir, err)
		}
	}
	if err := l.Check(); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Validate each parent before creating the next component. MkdirAll would
// follow an existing symlink and create entries beyond the configured tree.
func (l *workspaceLocks) ensureDir(path string, ancestor bool) error {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(path, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		st, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if !l.safeDir(st, ancestor) {
		return fmt.Errorf("workspace directory %s is linked or writable by the executor", path)
	}
	return nil
}

func (l *workspaceLocks) lockDir(dir string) error {
	if err := l.ensureDir(dir, false); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	base, err := root.Stat(".")
	if err != nil || !l.safeDir(base, false) {
		return errors.New("workspace directory changed")
	}
	if entry, err := root.Lstat(panelLockName); err == nil {
		if !validPanelLock(base, entry) {
			return errors.New("unsafe workspace lock file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := instancelock.Open(root, panelLockName)
	if err != nil {
		return err
	}
	l.held = append(l.held, workspaceLock{dir, base, file})
	// Reject filesystems which silently accept conflicting exclusive locks.
	probe, err := instancelock.Open(root, panelLockName)
	if probe != nil {
		_ = probe.Close()
	}
	if !errors.Is(err, instancelock.ErrBusy) {
		return errors.New("cannot verify exclusive workspace file locking")
	}
	return nil
}

func (l *workspaceLocks) Check() error {
	for _, held := range l.held {
		base, baseErr := os.Lstat(held.dir)
		file, statErr := held.file.Stat()
		entry, entryErr := os.Lstat(filepath.Join(held.dir, panelLockName))
		if baseErr != nil || statErr != nil || entryErr != nil || !l.safeDir(base, false) ||
			!os.SameFile(base, held.base) || !validPanelLock(base, entry) || !os.SameFile(file, entry) {
			return fmt.Errorf("workspace ownership lost for %s", held.dir)
		}
	}
	return nil
}

func (l *workspaceLocks) Close() {
	for i := len(l.held) - 1; i >= 0; i-- {
		_ = l.held[i].file.Close()
	}
}
