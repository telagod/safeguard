//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package sandbox

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/telagod/safeguard/sandbox/instancelock"
)

func lockRunnerFile(path string) (*os.File, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := instancelock.Open(root, filepath.Base(path))
	if errors.Is(err, instancelock.ErrBusy) {
		return nil, errRunnerInUse
	}
	return f, err
}
