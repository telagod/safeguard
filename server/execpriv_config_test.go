//go:build unix

package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestExecPrivilegeRejectsSharedSecretLocationsBeforeMigration(t *testing.T) {
	p := ExecPrivilege{Enabled: true, UID: DefaultExecUID, GID: DefaultExecGID}
	dir := t.TempDir()
	for _, name := range []string{"tasks/7/main", "sessions/conv-1", "spill/tasks/7", execHomeDir, execScriptDir} {
		path := filepath.Join(dir, name)
		for _, pair := range [][2]string{{path, ""}, {"", filepath.Join(path, "config.json")}} {
			if err := PrepareExecPrivilege(&p, dir, pair[0], pair[1]); err == nil {
				t.Fatalf("accepted panel data under %s", name)
			}
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("modified shared tree before validation: %v, %v", entries, err)
	}
}

func TestRestrictionRefusesAliasedOrSpecialPanelFiles(t *testing.T) {
	for _, tc := range []string{"symlink", "dangling", "hardlink", "fifo", "directory", "linked-parent"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			outside := filepath.Join(t.TempDir(), "untouched")
			if err := os.WriteFile(outside, []byte("fixture"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(outside, 0o644); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config.json")
			var err error
			switch tc {
			case "symlink":
				err = os.Symlink(outside, path)
			case "dangling":
				err = os.Symlink("missing", path)
			case "hardlink":
				err = os.Link(outside, path)
			case "fifo":
				err = syscall.Mkfifo(path, 0o600)
			case "directory":
				err = os.Mkdir(path, 0o755)
			case "linked-parent":
				err = os.Symlink(filepath.Dir(outside), filepath.Join(dir, "alias"))
				path = filepath.Join(dir, "alias", filepath.Base(outside))
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := PrepareExecPrivilege(&ExecPrivilege{}, dir, "", path); err == nil {
				t.Fatal("configuration restriction accepted unsafe entry")
			}
			if err := restrictPanelFile(path, true, true); err == nil {
				t.Fatal("key restriction accepted unsafe entry")
			}
			if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o644 {
				t.Fatalf("outside metadata changed: %v %v", fi, err)
			}
		})
	}
}

// The config file holds the database password/DSN. PrepareExecPrivilege used to
// return immediately when the executor drop was disabled (a non-root local
// start), leaving the ambient umask in charge of config.json. Tightening must
// happen on every start (GHSA-8g8c).
func TestPrepareExecPrivilegeTightensConfigFileWithoutExecDrop(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := []byte(`{"database":{"user":"safeguard","password":"s3cret"}}`)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { // ignore the ambient umask
		t.Fatal(err)
	}
	p := ExecPrivilege{} // Enabled=false: the non-root local start path
	if err := PrepareExecPrivilege(&p, t.TempDir(), "", path); err != nil {
		t.Fatalf("disabled exec privilege must still tighten the config file: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("config.json mode = %04o, want 0600", got)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(body) {
		t.Fatalf("config.json content changed: %q err=%v", got, err)
	}
	// A missing config file is not an error (DSN may come from the environment).
	if err := PrepareExecPrivilege(&p, t.TempDir(), "", filepath.Join(dir, "absent.json")); err != nil {
		t.Fatalf("absent config must be a no-op: %v", err)
	}
}
