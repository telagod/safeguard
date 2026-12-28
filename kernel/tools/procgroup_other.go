//go:build !windows && !linux

package tools

import (
	"sync/atomic"
	"syscall"
	"time"
)

// ptyShellEnvVar is the environment variable that tags every process spawned
// by a particular persistent shell (inherited by all descendants).
const ptyShellEnvVar = "__KERNEL_BASH_SHELL_ID"

var ptyShellSeq atomic.Uint64

func nextPTYShellSeq() uint64 { return ptyShellSeq.Add(1) }

// supportsWaitNoReap is false off Linux; exit detection relies on PTY EOF.
func supportsWaitNoReap() bool { return false }

// waitNoReapExited reports whether pid has terminated without reaping it by
// probing with signal 0 (ports without waitid support rely on PTY EOF for
// exit detection; this probe avoids signalling obviously-dead pids).
func waitNoReapExited(pid int) bool {
	if pid <= 0 {
		return true
	}
	return syscall.Kill(pid, 0) == syscall.ESRCH
}

func sweepSessionDescendants(leaderPID int, spawnSeq uint64, grace time.Duration) {
	// Non-Linux Unix platforms do not expose /proc; process-group kill in
	// killBeforeReap covers the common case.
}
