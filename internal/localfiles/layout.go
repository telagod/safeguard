package localfiles

import (
	"os"
	"path/filepath"
)

// Only the storage layout under the trusted panel data directory may
// cross volumes. A path with the same basename inside an untrusted task
// or extracted archive cannot opt itself into this exception.
func storageVolume(rel string) bool {
	switch filepath.ToSlash(rel) {
	case "tasks", "sessions", "transcripts", "spill", "spill/tasks", "spill/sessions",
		"archives", "archives/tasks", "egress-audit", "traffic", "evidence":
		return true
	}
	return false
}

// OpenDataDir is OpenDir for a path relative to the panel data directory.
// For paths relative to a task, session or archive, use OpenDir.
func OpenDataDir(data *os.Root, rel string, mkdirMode os.FileMode) (*os.Root, error) {
	return openDir(data, rel, mkdirMode, true)
}

// OpenDataRegular is the corresponding file operation. Mounts on individual
// files are never part of the storage layout.
func OpenDataRegular(data *os.Root, rel string, want os.FileInfo) (*os.File, error) {
	return openRegular(data, rel, want, true)
}
