//go:build linux

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRunRestrictionDeniesSiblingAccess(t *testing.T) {
	const key = "TEST_ISOLATION_SUBPROCESS"
	if root := os.Getenv(key); root != "" {
		// Exercise the Landlock layer against a deliberately visible sibling
		// on one filesystem. The separate mount is tested independently.
		if err := applyRunRestriction(root, "i1", ".", uint32(os.Geteuid()), uint32(os.Getegid()), func(int, int, string) error { return nil }); err != nil {
			t.Fatal(err)
		}
		sibling := filepath.Join(root, "i2", "marker")
		mine := filepath.Join(root, "i1", "created")
		if err := os.WriteFile(mine, []byte("local"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(mine); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadDir(filepath.Join(root, "i2")); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("list sibling: %v", err)
		}
		for _, name := range []string{sibling, filepath.Join(root, "i1", "alias")} {
			if _, err := os.ReadFile(name); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("read sibling: %v", err)
			}
			if err := os.WriteFile(name, []byte("changed"), 0600); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("write sibling: %v", err)
			}
			if err := os.Truncate(name, 0); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("truncate sibling: %v", err)
			}
		}
		if err := os.Remove(sibling); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("remove sibling: %v", err)
		}
		if err := os.Rename(mine, sibling); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("replace sibling: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "task-file"), nil, 0600); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("write parent: %v", err)
		}
		// The spawned process must inherit the same locked OS thread policy.
		cmd := exec.Command("/bin/sh", "-c", `printf x > "$HOME/child" && ! cat "$1" > /dev/null 2>&1`, "child", sibling)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child restrictions: %v (%s)", err, out)
		}
		return
	}
	root := t.TempDir()
	for _, d := range []string{"i1", "i2"} {
		if err := os.Mkdir(filepath.Join(root, d), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(root, d), os.ModeSetgid|0770); err != nil {
			t.Fatal(err)
		}
	}
	sibling := filepath.Join(root, "i2", "marker")
	if err := os.WriteFile(sibling, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sibling, filepath.Join(root, "i1", "alias")); err != nil {
		t.Fatal(err)
	}
	if ver, err := landlockVersion(); err != nil || ver < 3 {
		if restrictRun(root, "i1", ".", uint32(os.Geteuid()), uint32(os.Getegid())) == nil {
			t.Fatal("unsupported Landlock ran unrestricted")
		}
		t.Skipf("kernel cannot enforce Landlock ABI 3 (%d, %v), refusal verified", ver, err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunRestrictionDeniesSiblingAccess$")
	cmd.Env = append(os.Environ(), key+"="+root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("isolated process: %v, %s", err, out)
	}
	if data, err := os.ReadFile(sibling); err != nil || string(data) != "original" {
		t.Fatal("sibling data altered")
	}
	if data, err := os.ReadFile(filepath.Join(root, "i1", "child")); err != nil || string(data) != "x" {
		t.Fatal("child lost its assigned leaf")
	}
}

func TestRunRestrictionPinsEachWorkingDirectoryComponent(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "nested", "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested", filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	run, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer run.Close()
	fd, err := pinWorkingDirectory(int(run.Fd()), "nested/dir")
	if err != nil {
		t.Fatal(err)
	}
	os.NewFile(uintptr(fd), "pinned").Close()
	for _, sub := range []string{"linked", "linked/dir", "..", "nested/../nested", root} {
		if fd, err := pinWorkingDirectory(int(run.Fd()), sub); err == nil {
			os.NewFile(uintptr(fd), "unexpected").Close()
			t.Fatalf("untrusted working directory accepted: %q", sub)
		}
	}
}

func TestRunRestrictionRejectsInvalidLeaf(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "i3")); err != nil {
		t.Fatal(err)
	}
	for _, leaf := range []string{"", "../main", "i0", "i3", "i01", "i2/../main", "i77"} {
		if err := restrictRun(root, leaf, ".", uint32(os.Geteuid()), uint32(os.Getegid())); err == nil {
			t.Fatalf("unsafe leaf accepted: %q", leaf)
		}
	}
}
