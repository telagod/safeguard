//go:build !unix && !windows

package localfiles

import "os"

const safeRegularOpenFlags = 0

// The supported builds expose a link count through stat or a Windows handle.
func SingleLink(_ *os.File, _ os.FileInfo) bool { return false }
