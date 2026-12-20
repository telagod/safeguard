//go:build linux

package server

import (
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/telagod/safeguard/internal/localfiles"
)

// Open real, separate storage volumes and then introduce same-device file
// and directory binds. Only opt in from an isolated root namespace.
func TestPermissionMigrationMountBoundariesAsRoot(t *testing.T) {
	data := t.TempDir()
	tasks, sessions := filepath.Join(data, "tasks"), filepath.Join(data, "sessions")
	out, chat := filepath.Join(data, "spill", "tasks"), filepath.Join(data, "spill", "sessions")
	mountTmpfs(t, tasks, sessions, out, chat)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	priv := ExecPrivilege{Enabled: true, UID: DefaultExecUID, GID: DefaultExecGID}
	server := newTestWorkspaceServer(data)
	root, err := os.OpenRoot(data)
	must(err)
	defer root.Close()
	fixtures := []struct {
		volume, leaf string
		spill        bool
	}{
		{tasks, "9/i1", false}, {sessions, "conversation", false},
		{out, "9/i1", true}, {chat, "conversation", true},
	}
	for _, fixture := range fixtures {
		writeStageFixture(t, filepath.Join(fixture.volume, fixture.leaf, "nested", "body"), "local")
	}
	must(shareRunDirs(data, priv.UID, int(priv.GID)))
	for _, fixture := range fixtures {
		leaf := filepath.Join(fixture.volume, fixture.leaf)
		rel, err := filepath.Rel(data, leaf)
		must(err)
		f, err := localfiles.OpenDataRegular(root, filepath.Join(rel, "nested", "body"), nil)
		must(err)
		must(f.Close())
		// Never start a subtest goroutine here. The private namespace
		// belongs to the thread locked by mountTmpfs.
		for _, child := range []string{".", "nested", "nested/body"} {
			target := filepath.Join(leaf, child)
			source := filepath.Join(fixture.volume, ".fixture")
			writeStageFixture(t, filepath.Join(source, "body"), "private")
			if child == "." {
				writeStageFixture(t, filepath.Join(source, "nested", "body"), "private")
			}
			if child == "nested/body" {
				source = filepath.Join(source, "body")
			}
			must(os.Chmod(source, 0700))
			before, err := os.Stat(source)
			must(err)
			must(syscall.Mount(source, target, "", syscall.MS_BIND, ""))
			func() {
				defer func() { must(syscall.Unmount(target, syscall.MNT_DETACH)) }()
				if err := shareRunDirs(data, priv.UID, int(priv.GID)); err == nil {
					t.Errorf("warm migration admitted bind at %s", target)
				}
				if err := shareRunDirs(data, priv.UID, int(priv.GID)+1); err == nil {
					t.Errorf("group update admitted bind at %s", target)
				}
				if fixture.spill {
					if err := makeSpillDir(data, leaf, int(priv.GID)); err == nil {
						t.Errorf("spill admitted bind at %s", target)
					}
					if err := shareRestoredSpillDir(priv, leaf); err == nil {
						t.Errorf("spill restore admitted bind at %s", target)
					}
				} else {
					if err := makeRunDir(data, leaf, int(priv.GID)); err == nil {
						t.Errorf("run admitted bind at %s", target)
					}
					if fixture.volume == tasks {
						if err := shareRestoredTaskDir(priv, filepath.Dir(leaf)); err == nil {
							t.Errorf("task restore admitted bind at %s", target)
						}
					}
				}
				if f, err := localfiles.OpenDataRegular(root, filepath.Join(rel, "nested", "body"), nil); err == nil {
					f.Close()
					t.Errorf("opened file through bind at %s", target)
				}
				resp := doJSONReq(t, http.MethodDelete, "/api/workspace/delete?path="+rel, nil, server.wsDelete)
				if resp.Code != http.StatusConflict {
					t.Errorf("delete with bind at %s returned %d", target, resp.Code)
				}
				after, err := os.Stat(source)
				must(err)
				pre, post := before.Sys().(*syscall.Stat_t), after.Sys().(*syscall.Stat_t)
				if pre.Uid != post.Uid || pre.Gid != post.Gid || pre.Mode != post.Mode || !os.SameFile(before, after) {
					t.Fatalf("modified source of %s", target)
				}
				if got, err := os.ReadFile(filepath.Join(leaf, "nested", "body")); err != nil || string(got) != "private" {
					t.Fatal("delete modified bind contents")
				}
			}()
			if got, err := os.ReadFile(filepath.Join(leaf, "nested", "body")); err != nil || string(got) != "local" {
				t.Fatal("delete partially removed original workspace")
			}
		}
	}
}

func TestPermissionMigrationSpillGroupChangeAsRoot(t *testing.T) {
	f := newExecRootFixture(t)
	dirs := []string{"spill/tasks/8", "spill/tasks/8/i2", "spill/sessions/demo"}
	for _, dir := range dirs {
		writeStageFixture(t, filepath.Join(f.data, dir, "output-1-1.txt"), "saved output")
	}
	for _, gid := range []int{DefaultExecGID, DefaultExecGID + 1, DefaultExecGID + 1} {
		if err := shareRunDirs(f.data, DefaultExecUID, gid); err != nil {
			t.Fatal(err)
		}
		for _, rel := range dirs {
			dir := filepath.Join(f.data, rel)
			checkDir(t, dir, uint32(gid), spillDirMode)
			path := filepath.Join(dir, "output-1-1.txt")
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			st := info.Sys().(*syscall.Stat_t)
			if st.Uid != 0 || int(st.Gid) != gid || info.Mode() != 0640 {
				t.Fatalf("%s retained previous permissions", rel)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "saved output" {
				t.Fatal("spill migration modified plaintext")
			}
		}
	}
}
