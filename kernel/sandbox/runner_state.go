package sandbox

import (
	"crypto/rand"
	"encoding/hex"
	"path"
	"strings"
)

// bashOwnerName is the file inside the private state dir that records the
// owning tool instance's nonce.
const bashOwnerName = ".owner"

// bashMkdirRetries bounds how many fresh random state directory names the
// bash tool tries when a name collides with a pre-planted path.
const bashMkdirRetries = 4

// randomStateID returns a 16-byte (32 hex chars) cryptographically random id
// used as a per-instance nonce that claims the private state directory.
func randomStateID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// shellStateDir validates an explicitly configured state directory. It must be
// an absolute path and never the filesystem root.
func shellStateDir(configured string) (string, error) {
	d := strings.TrimSpace(configured)
	if d == "" {
		return "", &stateDirError{what: "StateDir", dir: d, reason: "must not be empty"}
	}
	if !strings.HasPrefix(d, "/") {
		return "", &stateDirError{what: "StateDir", dir: d, reason: "must be an absolute path"}
	}
	clean := path.Clean(d)
	if clean == "/" {
		return "", &stateDirError{what: "StateDir", dir: d, reason: "must not be the filesystem root"}
	}
	return clean, nil
}

// shellDefaultStateDirExpr returns the shell expression for the default
// private state directory. It resolves TMPDIR inside the sandbox because the
// runner sets TMPDIR to the writable run directory in strict run isolation
// mode (where /tmp is read-only under Landlock). The path is quoted so spaces
// or globs in TMPDIR cannot split or expand it.
func shellDefaultStateDirExpr(nonce string) string {
	return `"${TMPDIR:-/tmp}/.kernel-bash-` + nonce + `"`
}

// stateDirError describes a rejected state directory configuration.
type stateDirError struct {
	what   string
	dir    string
	reason string
}

func (e *stateDirError) Error() string {
	return "kernel/sandbox: invalid " + e.what + " " + e.dir + ": " + e.reason
}
