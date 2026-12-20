//go:build linux

package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ABI 3 is the first version covering truncate. Handle every filesystem
// right in that ABI, granting no right to create device files.
const (
	landlockRead  = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	landlockWrite = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_SYM |
		unix.LANDLOCK_ACCESS_FS_REFER | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	landlockHandled = landlockRead | landlockWrite | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK
)

func landlockVersion() (int, error) {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, errno
	}
	return int(abi), nil
}

func grantPath(ruleset, fd int, rights uint64) error {
	attr := unix.LandlockPathBeneathAttr{Allowed_access: rights, Parent_fd: int32(fd)}
	_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(ruleset), unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&attr)), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func grantSystemPaths(ruleset int) error {
	// Skip aliases such as /bin -> /usr/bin. The resolved system tree must
	// have its own explicit rule. None of the temporary mounts are shared.
	for _, name := range []string{"/bin", "/sbin", "/lib", "/lib64", "/usr", "/opt", "/etc"} {
		fd, err := unix.Open(name, unix.O_DIRECTORY|unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
			continue
		}
		if err != nil {
			return err
		}
		err = grantPath(ruleset, fd, landlockRead)
		_ = unix.Close(fd)
		if err != nil {
			return fmt.Errorf("read rule %s: %w", name, err)
		}
	}
	for _, name := range []string{"/dev/null", "/dev/random", "/dev/urandom", "/dev/zero"} {
		fd, err := unix.Open(name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		rights := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE)
		if name == "/dev/null" {
			rights |= unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
		}
		err = grantPath(ruleset, fd, rights)
		_ = unix.Close(fd)
		if err != nil {
			return fmt.Errorf("device rule %s: %w", name, err)
		}
	}
	return nil
}

func pinWorkingDirectory(run int, sub string) (int, error) {
	if sub == "" || filepath.Clean(sub) != sub || !filepath.IsLocal(sub) {
		return -1, errors.New("invalid run working directory")
	}
	prev := run
	for _, component := range strings.Split(sub, "/") {
		fd, err := unix.Openat(prev, component, unix.O_DIRECTORY|unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if prev != run {
			_ = unix.Close(prev)
		}
		if err != nil {
			return -1, err
		}
		prev = fd
	}
	return prev, nil
}

// Mounts with the same backing device still have distinct mount IDs. The
// descriptor belongs to this process and is inspected before hiding procfs.
func mountID(fd int) (uint64, error) {
	f, err := os.Open("/proc/thread-self/fdinfo/" + strconv.Itoa(fd))
	if err != nil {
		return 0, err
	}
	raw, err := io.ReadAll(f)
	if err := errors.Join(err, f.Close()); err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			id, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			if err == nil && id != 0 {
				return id, nil
			}
			break
		}
	}
	return 0, errors.New("missing worker mount identity")
}

// Use mountinfo's ID relationships. Escaped paths and aliases of the same
// underlying device cannot hide a descendant. A child mount anywhere below
// the run would inherit its Landlock rule, even outside the requested cwd.
func checkMountTree(info io.ReadCloser, parent, run uint64) (err error) {
	defer func() { err = errors.Join(err, info.Close()) }()
	var seenParent, seenRun bool
	scan := bufio.NewScanner(info)
	for scan.Scan() {
		first, tail, _ := bytes.Cut(scan.Bytes(), []byte(" "))
		second, fields, _ := bytes.Cut(tail, []byte(" "))
		id, idErr := strconv.ParseUint(string(first), 10, 64)
		up, upErr := strconv.ParseUint(string(second), 10, 64)
		if idErr != nil || upErr != nil || id == 0 || !bytes.Contains(fields, []byte(" - ")) {
			return errors.New("invalid worker mount information")
		}
		if up == run {
			return errors.New("nested mount in assigned directory")
		}
		switch id {
		case parent:
			if seenParent {
				return errors.New("ambiguous worker parent mount")
			}
			seenParent = true
		case run:
			if seenRun || up != parent {
				return errors.New("unexpected worker mount ancestry")
			}
			seenRun = true
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if !seenParent || !seenRun {
		return errors.New("missing worker mount information")
	}
	return nil
}

// A whole-task bind would reveal sibling file metadata even with Landlock.
// The immutable image supplies an empty parent. Its sole entry must be a
// separate mount for the exact scheduler assignment.
func checkRunMount(root, run int, leaf string) error {
	parentMount, err := mountID(root)
	if err != nil {
		return err
	}
	runMount, err := mountID(run)
	if err != nil {
		return err
	}
	if parentMount == runMount {
		return errors.New("assigned directory must be a separate mount")
	}
	fd, err := unix.Openat(root, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), "workspace")
	names, err := dir.Readdirnames(2)
	if err := errors.Join(err, dir.Close()); err != nil {
		return err
	}
	if len(names) != 1 || names[0] != leaf {
		return errors.New("workspace does not contain exactly the assigned mount")
	}
	info, err := os.Open("/proc/thread-self/mountinfo")
	if err != nil {
		return err
	}
	return checkMountTree(info, parentMount, runMount)
}

func restrictRun(base, leaf, sub string, owner, group uint32) error {
	return applyRunRestriction(base, leaf, sub, owner, group, checkRunMount)
}

// applyRunRestriction applies to the calling thread and all future children. The
// wrapper exits after waiting for that child. It must never unlock the thread,
// switch threads before Start, or retry a failed exec without restrictions.
func applyRunRestriction(base, leaf, sub string, owner, group uint32, checkMount func(int, int, string) error) error {
	if leaf != "main" {
		id, err := strconv.ParseInt(strings.TrimPrefix(leaf, "i"), 10, 64)
		if err != nil || id <= 0 || leaf != "i"+strconv.FormatInt(id, 10) {
			return errors.New("invalid run directory")
		}
	}
	abi, err := landlockVersion()
	if err != nil {
		return fmt.Errorf("Landlock ABI query: %w", err)
	}
	if abi < 3 {
		return errors.New("Landlock ABI 3 or newer is required")
	}
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	root, err := unix.Open(base, flags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(root)
	var st unix.Stat_t
	if err := unix.Fstat(root, &st); err != nil {
		return err
	}
	if st.Mode&0022 != 0 || st.Uid != owner {
		return errors.New("untrusted workspace parent")
	}
	run, err := unix.Openat(root, leaf, flags, 0)
	if err != nil {
		return fmt.Errorf("open assigned directory: %w", err)
	}
	defer unix.Close(run)
	var leafStat unix.Stat_t
	if err := unix.Fstat(run, &leafStat); err != nil {
		return err
	}
	if leafStat.Uid != owner || leafStat.Gid != group || leafStat.Mode&07777 != 02770 {
		return errors.New("untrusted run directory, check the panel permission migration")
	}
	if err := checkMount(root, run, leaf); err != nil {
		return fmt.Errorf("run mount: %w", err)
	}
	cwd, err := pinWorkingDirectory(run, sub)
	if err != nil {
		return fmt.Errorf("open run working directory: %w", err)
	}
	defer unix.Close(cwd)
	// ABI 5 adds device control and ABI 6 adds process and abstract
	// socket scoping. Use these additional restrictions when supported.
	rules := struct{ FS, Net, Scope uint64 }{FS: landlockHandled}
	size := unsafe.Sizeof(rules.FS)
	if abi >= 5 {
		rules.FS |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	if abi >= 6 {
		rules.Scope = unix.LANDLOCK_SCOPE_SIGNAL | unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET
		size = unsafe.Sizeof(rules)
	}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&rules)), size, 0)
	if errno != 0 {
		return fmt.Errorf("create Landlock rules: %w", errno)
	}
	defer unix.Close(int(fd))
	if err := grantSystemPaths(int(fd)); err != nil {
		return err
	}
	if err := grantPath(int(fd), run, landlockRead|landlockWrite); err != nil {
		return fmt.Errorf("run rule: %w", err)
	}
	// No task-wide scratch directory, cache or home directory is writable.
	for _, key := range []string{"HOME", "TMPDIR", "TMP", "TEMP", "XDG_CACHE_HOME"} {
		if err := os.Setenv(key, filepath.Join(base, leaf)); err != nil {
			return err
		}
	}
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0)
	if errno != 0 {
		return fmt.Errorf("apply Landlock rules: %w", errno)
	}
	return unix.Fchdir(cwd)
}
