package agent

import "sync/atomic"

// File tool identity. The confined file tools (filetools.go) and the ingest tools
// open the paths the agent names inside the server process, which is root in the
// Docker image. With the executor privilege drop active (server/execpriv.go) the
// server sets the executor identity here, and each of those calls then reaches the
// file system as that uid and gid, with that gid as its only group: the kernel
// checks every open, create and directory read against the executor's rights, the
// rights of the agent's shell, on top of the os.Root confinement. Linux only; see
// filetools_identity_linux.go.

// FileToolIdentity is the uid and gid the file tools access files as.
type FileToolIdentity struct{ UID, GID uint32 }

var fileToolIdentity atomic.Pointer[FileToolIdentity]

// SetFileToolIdentity publishes an immutable snapshot for subsequent calls.
// A caller can reuse its struct without changing the identity of a running call.
// Only an explicit nil restores the server's own identity.
func SetFileToolIdentity(id *FileToolIdentity) {
	if id == nil {
		fileToolIdentity.Store(nil)
		return
	}
	snapshot := *id
	fileToolIdentity.Store(&snapshot)
}

// FileToolIdentityMatches lets the startup probe verify that the expected
// identity was installed even when the files it checks do not exist yet.
func FileToolIdentityMatches(want FileToolIdentity) bool {
	id := fileToolIdentity.Load()
	return id != nil && *id == want
}

// FileToolIdentitySupported reports whether the file tools can run as another
// identity on this platform.
func FileToolIdentitySupported() bool { return fileIdentitySupported }

// RunAsFileToolIdentity runs fn with the file tool identity, or directly when none
// is set. When it returns an error, fn did not run.
func RunAsFileToolIdentity(fn func()) error {
	id := fileToolIdentity.Load()
	if id == nil {
		fn()
		return nil
	}
	return runWithFileIdentity(*id, fn)
}
