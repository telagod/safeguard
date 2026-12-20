//go:build !unix

package server

import "os"

// syncDir does nothing here: Windows does not support fsync on a directory
// handle (FlushFileBuffers fails on it), and the contents of the file written in
// the directory are already synced by the caller.
func syncDir(path string) error { return nil }

func syncArchiveDirectory(root *os.Root, rel string) error { return nil }
func syncDataDirectory(root *os.Root, rel string) error    { return nil }
