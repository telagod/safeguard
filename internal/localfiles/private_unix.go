//go:build unix

package localfiles

import (
	"os"
	"syscall"
)

// PrivateDirectory identifies service-owned staging, not user-supplied
// directories with similar names. Extra inherited group bits are unsafe.
func PrivateDirectory(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.IsDir() && info.Mode().Perm()&0077 == 0 && int(st.Uid) == os.Geteuid()
}
