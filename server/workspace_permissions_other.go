//go:build !unix

package server

import "os"

func copyWorkspacePermissions(out *os.File, before os.FileInfo) error {
	return out.Chmod(before.Mode().Perm())
}
