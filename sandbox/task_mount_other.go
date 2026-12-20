//go:build !linux

package sandbox

import "os"

// The Linux worker host also enforces mount isolation in the wrapper.
// Other platforms retain their existing device and directory validation.
func checkTaskMounts(*os.Root, string) error { return nil }

func sameRunDirectoryChange(before, after os.FileInfo) bool {
	return before.Mode() == after.Mode()
}
