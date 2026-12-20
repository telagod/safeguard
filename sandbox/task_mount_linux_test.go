//go:build linux

package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// None of these submounts changes st_dev. Only touch synthetic temporary
// directories on a private mount namespace in the explicitly enabled VM.
func TestTaskSubmountsAsRoot(t *testing.T) {
	if os.Getenv("SAFEGUARD_ISOLATED_MOUNT_TEST") != "1" {
		t.Skip("requires a disposable Linux VM with private mount tests enabled")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root")
	}
	for _, which := range []string{"task", "audit", "leaf", "nested", "file"} {
		t.Run(which, func(t *testing.T) {
			runtime.LockOSThread() // discard this thread with the namespace
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(unix.Unshare(unix.CLONE_NEWNS))
			must(unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""))
			ws := filepath.Join(t.TempDir(), "data space\tslash\\")
			au := t.TempDir()
			must(prepareTaskDirectories(ws, au, "7"))
			task := filepath.Join(ws, "7")
			must(newLiveRunLeaves(task))
			main := filepath.Join(task, "main")
			var receipt runChecks
			must(receipt.verify(t.Context(), ws, "7", "main", 0, WorkerGID))
			target := task
			src := t.TempDir()
			switch which {
			case "audit":
				target = filepath.Join(au, "7")
			case "leaf":
				target = main
				must(os.Chown(src, 0, WorkerGID))
				must(os.Chmod(src, os.ModeSetgid|0770))
			case "nested":
				target = filepath.Join(main, "sub dir\nline")
				must(os.Mkdir(target, 0700))
			case "file":
				src = filepath.Join(src, "item")
				target = filepath.Join(main, "file")
				must(os.WriteFile(src, []byte("fixture"), 0600))
				must(os.WriteFile(target, nil, 0600))
			}
			before, err := os.Lstat(src)
			must(err)
			must(unix.Mount(src, target, "", unix.MS_BIND, ""))
			defer func() { must(unix.Unmount(target, 0)) }()
			if err := prepareTaskDirectories(ws, au, "7"); err == nil {
				t.Error("unexpected mount accepted during preparation")
			}
			if which != "audit" {
				if _, err := receipt.bind(t.Context(), ws, "7", "main"); !errors.Is(err, errUntrustedRun) {
					t.Errorf("cached receipt accepted a new mount: %v", err)
				}
				if _, err := (runChecks{}).bind(t.Context(), ws, "7", "main"); !errors.Is(err, errUntrustedRun) {
					t.Errorf("fresh worker accepted an unexpected mount: %v", err)
				}
			}
			after, err := os.Lstat(src)
			must(err)
			if !os.SameFile(before, after) || before.Mode() != after.Mode() || !trustedOwner(after) {
				t.Error("preparation modified mounted source")
			}
		})
	}
}
