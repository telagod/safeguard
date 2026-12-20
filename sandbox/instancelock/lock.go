//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

// Package instancelock provides the nonblocking file lock shared by the
// panel and runner. Callers validate directory ownership and file identity.
package instancelock

import (
	"errors"
	"os"
	"syscall"
)

var ErrBusy = errors.New("exclusive file lock is already held")

// Open uses a writable descriptor for volumes implementing flock with a
// whole-file write lock. Close releases ownership. Never unlink a lock file.
func Open(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return f, nil
}
