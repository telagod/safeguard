//go:build linux

package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestWorkerFileIsolationMountsAsRoot(t *testing.T) {
	if os.Getenv("SAFEGUARD_ISOLATED_MOUNT_TEST") != "1" {
		t.Skip("requires the isolated mount fixture")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root in a disposable VM")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	runtime.LockOSThread() // leave locked so the namespace is discarded
	must(syscall.Unshare(syscall.CLONE_NEWNS))
	must(syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""))
	data := t.TempDir()
	volume := filepath.Join(data, "tasks")
	must(os.Mkdir(volume, 0755))
	must(syscall.Mount("tmpfs", volume, "tmpfs", 0, "size=4m"))
	defer func() { must(syscall.Unmount(volume, syscall.MNT_DETACH)) }()
	dir := filepath.Join(volume, "7", "i1")
	sibling := filepath.Join(volume, "7", "main")
	for _, path := range []string{dir, sibling} {
		must(os.MkdirAll(filepath.Join(path, "out"), 0755))
		must(os.WriteFile(filepath.Join(path, "out", "body"), []byte("fixture"), 0600))
	}
	for _, rel := range []string{".", "out", "out/body"} {
		w, err := openWorkRoot(data, dir)
		must(err)
		must(w.Close())
		target := filepath.Join(dir, rel)
		must(syscall.Mount(filepath.Join(sibling, rel), target, "", syscall.MS_BIND, ""))
		if w, err := openWorkRoot(data, dir); err == nil {
			w.Close()
			t.Errorf("file tool admitted bind at %s", rel)
		}
		must(syscall.Unmount(target, 0))
	}
}
