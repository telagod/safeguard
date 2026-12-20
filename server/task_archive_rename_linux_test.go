//go:build linux

package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/telagod/safeguard/internal/localfiles"
)

func TestTaskArchiveRestoreRenameUsesPinnedParents(t *testing.T) {
	data := t.TempDir()
	mustWriteFile(t, filepath.Join(data, "from", "note"), "original")
	mustWriteFile(t, filepath.Join(data, "to", "note"), "present")
	root, err := os.OpenRoot(data)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	src, err := localfiles.OpenChild(root, "from", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := localfiles.OpenChild(root, "to", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err := renameRestoredPath(root, src, dst, "from/note", "to/note"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected a destination conflict, got %v", err)
	}
	for _, name := range []string{"from", "to"} {
		if err := root.Rename(name, name+"-pinned"); err != nil {
			t.Fatal(err)
		}
		if err := root.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	mustWriteFile(t, filepath.Join(data, "from", "note"), "replacement")
	if err := renameRestoredPath(root, src, dst, "from/note", "to/new"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"from/note": "replacement", "to-pinned/note": "present", "to-pinned/new": "original"} {
		got, err := root.ReadFile(name)
		if err != nil || string(got) != want {
			t.Fatalf("unexpected content at %s: %q, %v", name, got, err)
		}
	}
	if _, err := root.Lstat("to/new"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("changed the replacement destination: %v", err)
	}
}
