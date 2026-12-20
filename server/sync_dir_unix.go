//go:build unix

package server

import (
	"errors"
	"os"

	"github.com/telagod/safeguard/internal/localfiles"
)

// syncDir flushes a directory, so that an entry just created or renamed in it
// survives a crash.
func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func syncArchiveDirectory(root *os.Root, rel string) error {
	return syncPinnedDirectory(localfiles.OpenDir(root, rel, 0))
}

func syncDataDirectory(root *os.Root, rel string) error {
	return syncPinnedDirectory(localfiles.OpenDataDir(root, rel, 0))
}

func syncPinnedDirectory(dir *os.Root, err error) error {
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
