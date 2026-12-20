//go:build linux

package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestExecPrivateDirectoriesRejectLinks(t *testing.T) {
	data := t.TempDir()
	t.Setenv(envExecHome, "")
	priv := ExecPrivilege{Enabled: true, UID: DefaultExecUID, GID: DefaultExecGID}
	for _, name := range []string{execHomeDir, execScriptDir} {
		if err := os.Symlink(".", filepath.Join(data, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := prepareExecHome(priv, data); err == nil || os.Getenv(envExecHome) != "" {
		t.Fatal("published a linked executor home")
	}
	if path, err := prepareExecScriptDir(priv, data); err == nil || path != "" {
		t.Fatal("published a linked script directory")
	}
}

func TestExecPrivateDirectoriesRejectMountsAsRoot(t *testing.T) {
	data := t.TempDir()
	mountTmpfs(t, data)
	t.Setenv(envExecHome, "")
	priv := ExecPrivilege{Enabled: true, UID: DefaultExecUID, GID: DefaultExecGID}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	type identity struct {
		uid, gid uint32
		mode     os.FileMode
	}
	info := func(path string) identity {
		t.Helper()
		st, err := os.Stat(path)
		must(err)
		sys := st.Sys().(*syscall.Stat_t)
		return identity{sys.Uid, sys.Gid, st.Mode().Perm()}
	}
	other := filepath.Join(data, "other")
	mustWriteFile(t, filepath.Join(other, "nested", "marker"), "private")
	for _, name := range []string{execHomeDir, execScriptDir} {
		dir := filepath.Join(data, name)
		mustWriteFile(t, filepath.Join(dir, "nested", "marker"), "local")
		must(os.Chmod(dir, 0755))
		original := info(dir)
		prepare := func() (string, error) {
			if name == execScriptDir {
				return prepareExecScriptDir(priv, data)
			}
			err := prepareExecHome(priv, data)
			return os.Getenv(envExecHome), err
		}
		// Keep these operations on mountTmpfs's locked namespace thread.
		for _, rel := range []string{".", "nested", "nested/marker"} {
			source, target := filepath.Join(other, rel), filepath.Join(dir, rel)
			before := info(source)
			must(syscall.Mount(source, target, "", syscall.MS_BIND, ""))
			func() {
				defer func() { must(syscall.Unmount(target, syscall.MNT_DETACH)) }()
				if path, err := prepare(); err == nil || path != "" {
					t.Fatalf("published a directory containing a mount at %s", target)
				}
				if info(source) != before {
					t.Fatalf("changed the mounted source at %s", target)
				}
			}()
			if info(dir) != original {
				t.Fatalf("changed %s before rejecting its mount", name)
			}
		}
		path, err := prepare()
		must(err)
		want := identity{priv.UID, priv.GID, 0700}
		if name == execScriptDir {
			want = identity{0, priv.GID, 0750}
		}
		if path != dir || info(dir) != want {
			t.Fatalf("invalid directory or permissions after unmount: %s", name)
		}
	}
}
