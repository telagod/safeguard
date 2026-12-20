//go:build linux

package server

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Private stages are intentionally skipped by the startup migration. Exercise
// the two startup recovery paths after the executor group changed while down.
func TestPermissionMigrationRecoveryAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	for _, which := range []string{"delete", "archive", "archive-volume"} {
		t.Run(which, func(t *testing.T) {
			data := t.TempDir()
			if which == "archive-volume" {
				mountTmpfs(t, filepath.Join(data, "tasks"))
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			task := filepath.Join(data, "tasks", "78")
			leaf := filepath.Join(task, "i2")
			spill := filepath.Join(data, "spill", "tasks", "78", "i2")
			output := filepath.Join(spill, "output-1-1.txt")
			image := filepath.Join(task, "uploads", "ask-operator-1-12345678-sha256-"+strings.Repeat("a", 64)+".png")
			for _, path := range []string{filepath.Join(leaf, "notes"), output, image} {
				writeStageFixture(t, path, "synthetic")
				must(os.Chown(path, 0, DefaultExecGID))
				must(os.Chmod(path, 0644))
			}
			must(os.Chown(leaf, 0, DefaultExecGID))
			must(os.Chmod(leaf, os.ModeSetgid|0775))
			priv := ExecPrivilege{Enabled: true, UID: DefaultExecUID, GID: DefaultExecGID + 1}
			var restore func() error
			if which == "delete" {
				_, err := stageTaskFiles(data, "78", 5)
				must(err)
				restore = func() error {
					return recoverTaskFileStages(data, priv, taskAliveFunc(map[int64]bool{78: true}))
				}
			} else {
				stage, err := stageTaskArchiveFiles(data, 71, "78", 5)
				must(err)
				restore = func() error { return stage.rollbackWithPrivilege(priv) }
			}
			must(shareRunDirs(data, priv.UID, int(priv.GID)))
			assertPathMissing(t, task)
			must(restore())
			checkDir(t, task, 0, parentDirMode)
			checkDir(t, leaf, priv.GID, leafDirMode)
			checkDir(t, filepath.Dir(spill), priv.GID, spillDirMode)
			checkDir(t, spill, priv.GID, spillDirMode)
			for _, tc := range []struct {
				path string
				mode os.FileMode
				gid  uint32
			}{{image, 0600, uint32(os.Getegid())}, {output, 0640, priv.GID}} {
				st, err := os.Lstat(tc.path)
				must(err)
				if v := st.Sys().(*syscall.Stat_t); v.Uid != 0 || v.Gid != tc.gid || st.Mode() != tc.mode {
					t.Fatalf("incorrect recovery permissions on %s: %v %d:%d", tc.path, st.Mode(), v.Uid, v.Gid)
				}
				raw, err := os.ReadFile(tc.path)
				must(err)
				if string(raw) != "synthetic" {
					t.Fatal("recovery changed file contents")
				}
			}
		})
	}
}

func TestPermissionMigrationFailedRecoveryAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	data := t.TempDir()
	other := filepath.Join(data, "outside")
	path := filepath.Join(data, "tasks", "78", "i2", "record")
	writeStageFixture(t, path, "synthetic")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, other); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskFiles(data, "78", 5)
	if err != nil {
		t.Fatal(err)
	}
	priv := ExecPrivilege{Enabled: true, UID: DefaultExecUID, GID: DefaultExecGID}
	recoverFiles := func() error { return recoverTaskFileStages(data, priv, taskAliveFunc(map[int64]bool{78: true})) }
	if err := recoverFiles(); err == nil {
		t.Fatal("exposed a staged task with an external hard link")
	}
	assertPathMissing(t, filepath.Join(data, "tasks", "78"))
	checkDir(t, stage.stageDirs[0], 0, 0700)
	st, err := os.Stat(other)
	if err != nil || st.Mode() != 0600 {
		t.Fatal("changed an external file", err)
	}
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if err := recoverFiles(); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "synthetic" {
		t.Fatal("retry lost original", err)
	}
}
