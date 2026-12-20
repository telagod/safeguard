//go:build unix

package server

import (
	"os"
	"syscall"
)

// A replacement must remain accessible to the original workspace owner.
// Do not propagate setuid, setgid or sticky bits onto a new file.
func copyWorkspacePermissions(out *os.File, before os.FileInfo) error {
	st, ok := before.Sys().(*syscall.Stat_t)
	if !ok {
		return errPathEscape
	}
	if err := out.Chown(int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	return out.Chmod(before.Mode().Perm())
}
