//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package main

import (
	"errors"

	"github.com/telagod/safeguard/server"
)

// Non-Unix development builds do not support dropping privileges or changing
// workspace ownership. Platforms without flock must never run that migration.
type workspaceLocks struct{}

func acquireWorkspaceLocks(_ string, priv server.ExecPrivilege) (*workspaceLocks, error) {
	if priv.Enabled {
		return nil, errors.New("exclusive workspace migration locking unavailable on this platform")
	}
	return &workspaceLocks{}, nil
}

func (*workspaceLocks) Check() error { return nil }
func (*workspaceLocks) Close()       {}
