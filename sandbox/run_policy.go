package sandbox

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// A bound leaf is mandatory in strict mode. The runner never infers the
// caller's identity from argv or the requested working directory.
func (r *ExecRequest) applyRunPolicy(required bool) error {
	r.restrictRun = required
	if !required {
		return nil
	}
	if !validRunLeaf(r.RunDir) {
		return fmt.Errorf("%w: missing or invalid scheduler-assigned run directory", ErrBadRequest)
	}
	leaf := "/workspace/" + r.RunDir
	wd := path.Clean(r.Workdir)
	if r.Workdir == "" || wd == "/workspace" {
		wd = leaf
	}
	if wd != leaf && !strings.HasPrefix(wd, leaf+"/") {
		return fmt.Errorf("%w: working directory outside assigned run", ErrBadRequest)
	}
	r.Workdir = wd
	return nil
}

func validRunLeaf(name string) bool {
	if name == "main" {
		return true
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(name, "i"), 10, 64)
	return err == nil && id > 0 && name == "i"+strconv.FormatInt(id, 10)
}

func (r ExecRequest) wrapperCommand() []string {
	cmd := []string{"/usr/local/bin/safeguard-exec-wrap"}
	if r.restrictRun {
		// The old wrapper expects "--" at argv[2], so it rejects this form.
		sub := strings.TrimPrefix(strings.TrimPrefix(r.Workdir, "/workspace/"+r.RunDir), "/")
		cmd = append(cmd, "--restrict-run-v3="+r.RunDir, "--cwd="+path.Clean(sub))
	} else if r.leased {
		cmd = append(cmd, "--shared-v2")
	}
	cmd = append(cmd, strconv.Itoa(r.TimeoutMS), "--")
	return append(cmd, r.Argv...)
}

func (r ExecRequest) initialDirectory() string {
	if r.restrictRun || r.Workdir == "" {
		// The runtime must not follow a user-writable component before
		// the wrapper has pinned the authorized directory by descriptor.
		return "/workspace"
	}
	return r.Workdir
}
