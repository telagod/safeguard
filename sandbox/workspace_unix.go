//go:build unix

package sandbox

import (
	"os"
	"syscall"
)

// The runner and the panel may run under their own uid or as root.
// A worker, an unrelated account or unknown ownership cannot be trusted.
func trustedOwner(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	return ok && s.Uid != WorkerUID && (s.Uid == 0 || int(s.Uid) == os.Geteuid())
}

func proxyOwner(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	return ok && s.Uid == WorkerUID && s.Gid == WorkerGID
}

func validRunOwner(st os.FileInfo, owner, group uint32, leaf bool) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != owner || st.Mode().Perm()&0002 != 0 {
		return false
	}
	if !leaf {
		return st.Mode().Perm()&0020 == 0
	}
	return s.Gid == group && st.Mode()&(os.ModePerm|os.ModeSetgid|os.ModeSetuid|os.ModeSticky) == os.ModeSetgid|0770
}

func safeRunEntry(root, st os.FileInfo) bool {
	parent, pok := root.Sys().(*syscall.Stat_t)
	s, ok := st.Sys().(*syscall.Stat_t)
	if !pok || !ok || parent.Dev != s.Dev {
		return false
	}
	return st.IsDir() || (st.Mode()&os.ModeSymlink != 0 || st.Mode().IsRegular()) && s.Nlink == 1
}
