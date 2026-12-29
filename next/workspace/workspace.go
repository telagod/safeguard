// Package workspace prepares host-side run directories and skill files for a
// strict safeguard-runner (run_isolation=required) WITHOUT importing server/ or
// db/.
//
// Why the host backend (not a sandbox command) must prepare these:
//   - Runner enforces Landlock per run leaf and verifies directory ownership and
//     modes on every Exec. Leaf directories must be uid=0, gid=WorkerGID (10001)
//     and mode 02770 (setgid so files created by uid 10001 stay in group 10001).
//   - A command run inside the sandbox executes as uid 10001 and cannot create
//     root-owned setgid directories. The host backend mounts the exact same
//     host workspace root as the runner (e.g. /app/data-next/tasks) and prepares
//     the leaf directly on that filesystem before the first Exec.
package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	prodsandbox "github.com/telagod/safeguard/sandbox"
)

const (
	// ModeTaskParent: root:root 0755 (not group-writable so uid 10001 cannot swap its parent).
	ModeTaskParent = 0o755
	// ModeRunLeaf: root:10001 02770 (setgid sticky-free group-writable leaf).
	ModeRunLeaf = 0o770 | os.ModeSetgid
	// ModeAuditTask: owned by WorkerUID/WorkerGID for the egress proxy audit logs.
	ModeAuditTask = 0o700
)

// ValidRunLeaf mirrors runner's validRunLeaf: "main" or "i<positive int64>".
func ValidRunLeaf(leaf string) bool {
	if leaf == "main" {
		return true
	}
	if !strings.HasPrefix(leaf, "i") || len(leaf) < 2 {
		return false
	}
	n, err := strconv.ParseInt(leaf[1:], 10, 64)
	return err == nil && n > 0 && leaf == "i"+strconv.FormatInt(n, 10)
}

// PrepareTaskRun prepares:
//   - workspaceRoot (mode 0755, non-symlink, root or current euid owned)
//   - workspaceRoot/<taskID> (mode 0755, uid 0)
//   - workspaceRoot/<taskID>/<leaf> (mode 02770, uid 0, gid 10001)
//   - auditRoot/<taskID> (mode 0700, uid/gid 10001)
func PrepareTaskRun(workspaceRoot, auditRoot, taskID, leaf string) error {
	if err := prodsandbox.ValidateTaskID(taskID); err != nil {
		return fmt.Errorf("invalid taskID %q: %w", taskID, err)
	}
	if !ValidRunLeaf(leaf) {
		return fmt.Errorf("invalid run leaf %q (expected main or i<N>)", leaf)
	}
	if strings.TrimSpace(workspaceRoot) == "" || strings.TrimSpace(auditRoot) == "" {
		return errors.New("workspaceRoot and auditRoot are required")
	}
	wsAbs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return err
	}
	auAbs, err := filepath.Abs(auditRoot)
	if err != nil {
		return err
	}
	// Ensure roots exist with strict 0755 (or 0750) non-group-writable perms.
	for _, base := range []string{wsAbs, auAbs} {
		if err := os.MkdirAll(base, 0o755); err != nil {
			return err
		}
		if err := ensureBaseTrusted(base); err != nil {
			return err
		}
	}

	taskDir := filepath.Join(wsAbs, taskID)
	if err := makeSecureDir(taskDir, 0, ModeTaskParent); err != nil {
		return fmt.Errorf("create task dir: %w", err)
	}
	leafDir := filepath.Join(taskDir, leaf)
	if err := makeSecureDir(leafDir, prodsandbox.WorkerGID, ModeRunLeaf); err != nil {
		return fmt.Errorf("create run leaf: %w", err)
	}

	auDir := filepath.Join(auAbs, taskID)
	if err := os.MkdirAll(auDir, ModeAuditTask); err != nil {
		return err
	}
	_ = os.Chown(auDir, prodsandbox.WorkerUID, prodsandbox.WorkerGID)
	_ = os.Chmod(auDir, ModeAuditTask)
	return nil
}

// EnsureSkills seeds skill files from srcSkillsDir into <leafDir>/skills-ro with
// root:root ownership, 0755 directories and 0644 regular files. Inside the
// sandbox (uid 10001 under Landlock) the model can READ /workspace/<leaf>/skills-ro
// and cat any SKILL.md, but CANNOT modify or delete them (parent dirs are 0755
// root-owned). This gives us "skill library" power with ZERO extra tools and
// zero mid-run tool-list changes. Returns number of SKILL.md files seeded.
func EnsureSkills(leafDir, srcSkillsDir string) (int, error) {
	if strings.TrimSpace(srcSkillsDir) == "" {
		return 0, nil
	}
	dstRoot := filepath.Join(leafDir, "skills-ro")
	if err := makeSecureDir(dstRoot, 0, 0o755); err != nil {
		return 0, err
	}
	count := 0
	err := filepath.WalkDir(srcSkillsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(srcSkillsDir, path)
		if rerr != nil || rel == "." {
			return rerr
		}
		// Skip disabled skills (top-level dir containing .disabled) and internal marker files.
		parts := strings.Split(rel, string(os.PathSeparator))
		if strings.HasPrefix(parts[0], ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		skillRoot := filepath.Join(srcSkillsDir, parts[0])
		if _, err := os.Stat(filepath.Join(skillRoot, ".disabled")); err == nil {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Never follow symlinks out of skills tree.
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		target := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			if err := os.Mkdir(target, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			_ = os.Chown(target, 0, 0)
			_ = os.Chmod(target, 0o755)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		tmp := target + ".tmp"
		if werr := os.WriteFile(tmp, data, 0o644); werr != nil {
			return werr
		}
		_ = os.Chown(tmp, 0, 0)
		_ = os.Chmod(tmp, 0o644)
		if rerr := os.Rename(tmp, target); rerr != nil {
			return rerr
		}
		if strings.EqualFold(filepath.Base(rel), "SKILL.md") {
			count++
		}
		return nil
	})
	return count, err
}

// ReleaseRunScratch removes leftover sandbox-created subdirectories after a run
// finishes? NO — callers may want to inspect artifacts! We only fix ownership
// on session persistence dirs if needed. Kept minimal.

func ensureBaseTrusted(base string) error {
	st, err := os.Lstat(base)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("base %s must be a real directory (not symlink)", base)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("stat without syscall info")
	}
	if sys.Uid != 0 && int(sys.Uid) != os.Geteuid() {
		return fmt.Errorf("base %s owned by untrusted uid %d", base, sys.Uid)
	}
	if sys.Uid == uint32(prodsandbox.WorkerUID) {
		return fmt.Errorf("base %s must not be owned by worker uid", base)
	}
	if st.Mode().Perm()&0o022 != 0 {
		// Tighten root- or euid-owned base directory to 0755.
		if err := os.Chmod(base, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func makeSecureDir(dir string, gid int, mode os.FileMode) error {
	if fi, err := os.Lstat(dir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return fmt.Errorf("%s exists and is not a real directory", dir)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(dir, mode.Perm()); err != nil {
			return err
		}
	} else {
		return err
	}
	if err := os.Chown(dir, 0, gid); err != nil {
		return err
	}
	if err := os.Chmod(dir, mode); err != nil {
		return err
	}
	return nil
}
