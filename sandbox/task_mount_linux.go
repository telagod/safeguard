//go:build linux

package sandbox

import (
	"os"
	"syscall"

	"github.com/telagod/safeguard/internal/localfiles"
)

func checkTaskMounts(root *os.Root, id string) error {
	if err := ValidateTaskID(id); err != nil {
		return err
	}
	return localfiles.CheckTreeMounts(root, id)
}

// Restoring the timestamp visible to callers cannot restore inode ctime.
func sameRunDirectoryChange(before, after os.FileInfo) bool {
	a, ok := before.Sys().(*syscall.Stat_t)
	b, ok2 := after.Sys().(*syscall.Stat_t)
	return ok && ok2 && a.Ctim == b.Ctim
}
