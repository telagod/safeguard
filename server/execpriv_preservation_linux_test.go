//go:build linux

package server

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

// Both ordinary startup and the root migration must leave the panel's
// plaintext and the operator's historical files byte-for-byte intact.
func TestPermissionMigrationPreservesPanelAndLegacyBytes(t *testing.T) {
	base, priv := t.TempDir(), ExecPrivilege{}
	if os.Geteuid() == 0 {
		f := newExecRootFixture(t)
		base, priv = f.data, f.priv
	}
	config := filepath.Join(base, "config.json")
	legacy := filepath.Join(base, "tasks", "7", "uploads", "legacy.txt")
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		config: []byte("{\r\n  \"operator\": \"local\", \"legacy_field\": \"保留原文\"\r\n}\r\n"),
		legacy: []byte("old attachment\n\x00tail\n"),
	}
	for name, body := range files {
		if err := os.WriteFile(name, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if priv.Enabled {
		if err := os.Chown(config, int(priv.UID), int(priv.GID)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(config, 0644); err != nil {
		t.Fatal(err)
	}
	for pass := range 2 {
		if err := PrepareExecPrivilege(&priv, base, "", config); err != nil {
			t.Fatal(err)
		}
		for name, want := range files {
			if got, err := os.ReadFile(name); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("startup %d changed %s: %v", pass, filepath.Base(name), err)
			}
		}
		fi, err := os.Lstat(config)
		if err != nil || fi.Mode() != 0600 || int(fi.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
			t.Fatalf("panel file ownership or permissions changed unexpectedly: %v", err)
		}
		if !priv.Enabled {
			if fi, err := os.Lstat(legacy); err != nil || fi.Mode().Perm() != 0600 {
				t.Fatalf("local startup changed the legacy file mode: %v", err)
			}
			continue
		}
		assertSharedPermissionFile(t, legacy, priv.GID)
		cmd := exec.Command("sh", "-c", `test -r "$1" && test ! -r "$2" && test ! -w "$2"`, "probe", legacy, config)
		applyExecCredential(cmd, priv)
		if err := cmd.Run(); err != nil {
			t.Fatalf("startup %d did not separate legacy access from panel access: %v", pass, err)
		}
	}
}

func TestPermissionMigrationLegacyEntryAccessAsRoot(t *testing.T) {
	f := newExecRootFixture(t)
	task := filepath.Join(f.data, "tasks", "7")
	uploads, oldDir := filepath.Join(task, "uploads"), filepath.Join(task, "old")
	main := filepath.Join(task, "main")
	for _, dir := range []string{uploads, oldDir, main} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chown(uploads, 0, DefaultExecGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(uploads, os.ModeSetgid|0775); err != nil {
		t.Fatal(err)
	}
	note, tool := filepath.Join(task, "notes.txt"), filepath.Join(task, "tool")
	attachment := filepath.Join(uploads, "old.txt")
	nested, runFile := filepath.Join(oldDir, "tool"), filepath.Join(main, "tool")
	for path, mode := range map[string]os.FileMode{note: 0644, tool: 0755, attachment: 0644, nested: 0755, runFile: 0755} {
		if err := os.WriteFile(path, []byte("fixture"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a matching v3 record for an uploads directory with the old
	// 02775 permissions. Only the policy change invalidates this record.
	_, sig, err := execPermissionSignature(uploads)
	if err != nil || sig == "" {
		t.Fatalf("legacy signature: %v", err)
	}
	record := filepath.Join(f.data, execPermissionCacheDir, fmt.Sprintf("%x", sha256.Sum256([]byte("tasks/7/uploads"))))
	old := fmt.Sprintf("v3 %d %d %o\n%s", f.priv.UID, f.priv.GID, runDirMode, sig)
	if err := os.WriteFile(record, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	other := f.priv
	other.UID++
	other.GID++
	probe := func(p ExecPrivilege, script string) {
		t.Helper()
		cmd := exec.Command("sh", "-ec", script, "probe", task, note, tool, attachment, nested)
		applyExecCredential(cmd, p)
		if err := cmd.Run(); err != nil {
			t.Fatalf("unexpected legacy access for uid %d: %v", p.UID, err)
		}
	}
	probe(other, `cat "$2" "$3" "$4" "$5" >/dev/null`)
	check := func() {
		t.Helper()
		checkDir(t, task, 0, parentDirMode)
		for _, dir := range []string{uploads, oldDir, main} {
			checkDir(t, dir, DefaultExecGID, leafDirMode)
		}
		for path, mode := range map[string]os.FileMode{note: 0660, tool: 0770, attachment: 0664, nested: 0775, runFile: 0775} {
			if st, err := os.Lstat(path); err != nil || st.Mode() != mode || st.Sys().(*syscall.Stat_t).Gid != f.priv.GID {
				t.Fatalf("unexpected mode or group on %s: %v, %v", path, st, err)
			}
		}
		probe(f.priv, `cat "$2" "$3" "$4" "$5" >/dev/null
test -x "$3"
test -x "$5"
shift
for file do test -w "$file"; done`)
		probe(other, `test -x "$1"
shift
for file do
    if cat "$file" >/dev/null 2>&1 || test -w "$file" || test -x "$file"; then exit 1; fi
done`)
	}
	for range 2 {
		if err := shareRunDirs(f.data, f.priv.UID, int(f.priv.GID)); err != nil {
			t.Fatal(err)
		}
		check()
	}
	if b, err := os.ReadFile(record); err != nil || !bytes.HasPrefix(b, []byte("v4 ")) {
		t.Fatal("old migration completion was not replaced")
	}
	if err := os.Chmod(uploads, os.ModeSetgid|0775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(note, 0644); err != nil {
		t.Fatal(err)
	}
	if err := shareRestoredTaskDir(f.priv, task); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestPermissionMigrationLegacyHardLinkAsRoot(t *testing.T) {
	f := newExecRootFixture(t)
	task := filepath.Dir(f.work)
	entry, alias := filepath.Join(task, "legacy.txt"), filepath.Join(f.data, "alias")
	if err := os.WriteFile(alias, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(alias, DefaultExecUID, DefaultExecGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(alias, entry); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0644, 0640} {
		if err := os.Chmod(alias, mode); err != nil {
			t.Fatal(err)
		}
		err := shareTaskDir(task, DefaultExecGID)
		if (err == nil) != (mode == 0640) {
			t.Fatalf("unexpected hard link migration result for %o: %v", mode, err)
		}
		if st, err := os.Lstat(alias); err != nil || st.Mode() != mode {
			t.Fatal("migration changed an alias outside the task")
		}
	}
}
