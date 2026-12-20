//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package sandbox

import (
	"errors"
	"os"
)

func lockRunnerFile(string) (*os.File, error) {
	return nil, errors.New("exclusive runner file locking unavailable on this platform")
}
