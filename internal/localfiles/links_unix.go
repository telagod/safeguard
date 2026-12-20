//go:build unix

package localfiles

import (
	"os"
	"syscall"
)

// A FIFO substituted after Lstat must not block a reader, and a substituted
// terminal must not become the server's controlling terminal.
const safeRegularOpenFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_NOCTTY

func SingleLink(_ *os.File, info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1
}
