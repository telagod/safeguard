//go:build !windows

package tools

import "syscall"

func localSysProcAttr() *syscall.SysProcAttr {
	// Leave Setpgid unset: pty.StartWithSize sets Setsid=true and Setctty=true,
	// and Linux rejects combining Setpgid with Setctty (EPERM). Setsid already
	// creates a new process group with pgid == pid, so killProcessGroup works.
	return &syscall.SysProcAttr{}
}

func killProcessGroup(pid int) error {
	return syscall.Kill(-pid, syscall.SIGKILL)
}
