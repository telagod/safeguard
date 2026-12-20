//go:build linux

package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRunRestrictionUnknownProtocolNeverExecutes(t *testing.T) {
	saved := os.Args
	defer func() { os.Args = saved }()
	marker := filepath.Join(t.TempDir(), "unexpected")
	for _, prefix := range [][]string{
		{"--restrict-run"},
		{"--restrict-run-v3"},
		{"--restrict-run-v4=main"},
		{"--shared-v2", "--restrict-run-v3=main"},
		{"--shared-v3"},
		{"0"},
		{"9223372036854775807"},
	} {
		os.Args = append([]string{saved[0]}, prefix...)
		os.Args = append(os.Args, "--", "/bin/sh", "-c", `: > "$1"`, "test", marker)
		if status := run(); status != 2 && status != 125 {
			t.Errorf("unexpected status %d for %q", status, prefix)
		}
		if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected execution for %q", prefix)
		}
	}
}

type mountInfoFixture struct {
	io.Reader
	closeErr error
	closed   bool
}

func (m *mountInfoFixture) Close() error {
	m.closed = true
	return m.closeErr
}

func TestRunRestrictionMountInfo(t *testing.T) {
	const parent = "15 9 0:11 / / rw - overlay overlay rw\n"
	const leaf = "41 15 0:11 /path\\040with\\011space /workspace/i1 rw shared:1 - ext4 /dev/test rw\n"
	const child = "27 41 0:11 / /workspace/i1/nested\\134path rw - ext4 /dev/test rw\n"
	const unrelated = "410 15 0:11 / /workspace-other/i1 rw - ext4 /dev/test rw\n"
	for _, tc := range []struct {
		name, data string
		valid      bool
	}{
		{"escaped-same-device", leaf + unrelated + parent, true},
		{"nested", parent + leaf + child, false},
		{"nested-before-leaf", child + parent + leaf, false},
		{"wrong-parent", parent + strings.Replace(leaf, "41 15 ", "41 11 ", 1), false},
		{"absent-root", leaf, false},
		{"absent-leaf", parent, false},
		{"duplicate", parent + leaf + leaf, false},
		{"invalid-parent", parent + leaf + "17 x 0:11 / / rw - ext4 /dev/test rw\n", false},
		{"truncated", parent + leaf + "17 15 0:11 /\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &mountInfoFixture{Reader: strings.NewReader(tc.data)}
			err := checkMountTree(f, 15, 41)
			if (err == nil) != tc.valid || !f.closed {
				t.Fatalf("mount check error %v, closed %t", err, f.closed)
			}
		})
	}
	closed, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*mountInfoFixture{
		{Reader: io.MultiReader(strings.NewReader(parent+leaf), closed)},
		{Reader: strings.NewReader(parent + leaf), closeErr: os.ErrClosed},
	} {
		if err := checkMountTree(f, 15, 41); !errors.Is(err, os.ErrClosed) || !f.closed {
			t.Fatalf("incomplete mount check error %v, closed %t", err, f.closed)
		}
	}
}

func TestRunRestrictionRequiresSeparateMount(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "main"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := inspectTestMount(base, "main"); err == nil {
		t.Fatal("ordinary directory accepted as a separate mount")
	}
	if _, err := mountID(-1); err == nil {
		t.Fatal("missing descriptor treated as a mount")
	}
}

func inspectTestMount(base, leaf string) error {
	root, err := os.Open(base)
	if err != nil {
		return err
	}
	defer root.Close()
	run, err := os.Open(filepath.Join(base, leaf))
	if err != nil {
		return err
	}
	defer run.Close()
	return checkRunMount(int(root.Fd()), int(run.Fd()), leaf)
}

func TestRunRestrictionAssignedMountAsRoot(t *testing.T) {
	const optIn = "SAFEGUARD_ISOLATED_MOUNT_TEST"
	const child = "SAFEGUARD_MOUNT_TEST_WORKER"
	const leaf = "i9"
	const worker = 10001
	if os.Getenv(optIn) != "1" {
		t.Skip("requires an explicitly enabled disposable Linux VM")
	}
	if os.Getenv(child) == "1" {
		if os.Geteuid() != worker || os.Getegid() != worker {
			t.Fatal("unexpected worker identity")
		}
		root, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := restrictRun(root, leaf, "active", 0, worker); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("result", []byte("local"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"HOME", "TMPDIR", "TMP", "TEMP", "XDG_CACHE_HOME"} {
			if os.Getenv(key) != filepath.Join(root, leaf) {
				t.Errorf("%s is outside the run", key)
			}
		}
		return
	}
	if os.Geteuid() != 0 {
		t.Fatal("mount test requires root")
	}
	// Keep all mounts in a private namespace. The test goroutine exits
	// locked so the runtime retires this thread together with the namespace.
	runtime.LockOSThread()
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		t.Fatal(err)
	}
	// t.TempDir's private parent prevents the actual worker UID traversing
	// the test path. Give this fixture its own temporary root in the VM.
	base, err := os.MkdirTemp("/tmp", "run-mount-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	}()
	root, source := filepath.Join(base, "task with space"), filepath.Join(base, "source")
	active, nested := filepath.Join(source, "active"), filepath.Join(source, "nested\tdir")
	run := filepath.Join(root, leaf)
	for _, path := range []string{run, active, nested} {
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{base, root} {
		if err := os.Chmod(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chown(source, 0, worker); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(source, os.ModeSetgid|0770); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(active, worker, worker); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount(source, run, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unix.Unmount(run, 0); err != nil {
			t.Error(err)
		}
	}()
	if err := inspectTestMount(root, leaf); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(root, "main")
	if err := os.Mkdir(sibling, 0755); err != nil {
		t.Fatal(err)
	}
	if err := inspectTestMount(root, leaf); err == nil {
		t.Error("extra entry visible beside the assigned mount")
	}
	if err := os.Remove(sibling); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(run, filepath.Base(nested))
	if err := unix.Mount(active, target, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	if err := inspectTestMount(root, leaf); err == nil {
		t.Error("nested bind mount accepted")
	}
	if err := unix.Unmount(target, 0); err != nil {
		t.Fatal(err)
	}

	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	cmd := exec.Command("/proc/self/fd/3", "-test.run=^TestRunRestrictionAssignedMountAsRoot$")
	cmd.ExtraFiles = []*os.File{exe}
	cmd.Dir = root
	cmd.Env = []string{optIn + "=1", child + "=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: worker, Gid: worker}}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restricted worker failed: %v, %s", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(active, "result")); err != nil || string(b) != "local" {
		t.Fatal("worker did not use the assigned working directory")
	}
}
