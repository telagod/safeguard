//go:build !linux

package server

import "os"

func renameRestoredPath(root, _, _ *os.Root, from, to string) error {
	return root.Rename(from, to)
}
