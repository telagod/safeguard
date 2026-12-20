//go:build !unix

package sandbox

import "os"

// A non-Unix runner cannot attest to the UID of a worker bind mount.
func trustedOwner(os.FileInfo) bool                        { return false }
func proxyOwner(os.FileInfo) bool                          { return false }
func validRunOwner(os.FileInfo, uint32, uint32, bool) bool { return false }
func safeRunEntry(os.FileInfo, os.FileInfo) bool           { return false }
