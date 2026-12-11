package selfupdate

import (
	"errors"
	"os"
	"strings"
)

// ExitCodeRestart (EX_TEMPFAIL) signals the supervisor (start.sh) to restart immediately without crash backoff.
const ExitCodeRestart = 75

// DockerUpgradeCommand is the canonical operator instruction returned when running inside a container.
const DockerUpgradeCommand = "docker compose pull && docker compose up -d"

// ErrContainerManaged is returned when binary self-update or rollback is attempted inside a container image.
var ErrContainerManaged = errors.New("binary self-update is disabled in container deployments; upgrade with: " + DockerUpgradeCommand)

// ContainerDetector allows deterministic unit testing of runtime environment detection.
type ContainerDetector struct {
	Stat   func(string) (os.FileInfo, error)
	Getenv func(string) string
}

var defaultDetector = ContainerDetector{
	Stat:   os.Stat,
	Getenv: os.Getenv,
}

// IsContainerRuntime reports whether the current process is running inside Docker/Podman
// or a container-enforced sandbox deployment.
func IsContainerRuntime() bool {
	return defaultDetector.IsContainerRuntime()
}

func (d ContainerDetector) IsContainerRuntime() bool {
	statFn := d.Stat
	if statFn == nil {
		statFn = os.Stat
	}
	getenvFn := d.Getenv
	if getenvFn == nil {
		getenvFn = os.Getenv
	}
	if strings.TrimSpace(getenvFn("SAFEGUARD_CONTAINER")) == "1" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(getenvFn("SAFEGUARD_SANDBOX")), "required") {
		return true
	}
	if _, err := statFn("/.dockerenv"); err == nil {
		return true
	}
	if _, err := statFn("/run/.containerenv"); err == nil {
		return true
	}
	return false
}
