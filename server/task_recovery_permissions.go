package server

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/telagod/safeguard/internal/localfiles"
)

// Startup migration skips private staging directories. Repair only a verified
// task or spill tree, while it is still staged. Never grant executor access
// to a staging parent, transcripts, or an already occupied live destination.
func repairRecoveredDirectory(parent *os.Root, name string, expected os.FileInfo, volume string, priv ExecPrivilege) error {
	if !priv.Enabled || volume == "transcripts" {
		return nil
	}
	repair := shareRestoredTaskDir
	switch volume {
	case "tasks":
	case filepath.Join("spill", "tasks"):
		repair = shareRestoredSpillDir
	default:
		return errPathEscape
	}

	child, err := localfiles.OpenChild(parent, name, 0)
	if err != nil {
		return err
	}
	defer child.Close()
	if st, err := child.Stat("."); err != nil || !os.SameFile(expected, st) {
		return errors.Join(errPathEscape, err)
	}
	// The existing migration helpers take a path. Keep its trusted parent
	// anchored to the volume handle throughout the repair on Linux.
	path := filepath.Join(parent.Name(), name)
	if runtime.GOOS == "linux" {
		handle, err := parent.Open(".")
		if err != nil {
			return err
		}
		defer handle.Close()
		path = filepath.Join("/proc/thread-self/fd", strconv.Itoa(int(handle.Fd())), name)
	}
	if err := repair(priv, path); err != nil {
		return err
	}
	if st, err := parent.Lstat(name); err != nil || !os.SameFile(expected, st) {
		return errors.Join(errPathEscape, err)
	}
	return nil
}
