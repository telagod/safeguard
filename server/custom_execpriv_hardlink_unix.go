//go:build unix

package server

import "syscall"

// allowPreSharedHardLink reports whether a regular file with Nlink > 1 is
// already owned by a non-root user in the executor group (for example,
// hard links created inside a workspace when extracting a container layer
// or cloning a git repository). Leaving such files untouched avoids
// aborting startup while still refusing to chown/chmod any root-owned or
// cross-group hard link.
func allowPreSharedHardLink(st *syscall.Stat_t, gid int) bool {
	if st == nil || gid <= 0 {
		return false
	}
	return st.Uid != 0 && st.Gid == uint32(gid)
}
