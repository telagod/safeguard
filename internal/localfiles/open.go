// Package localfiles pins directories and regular files beneath a trusted root.
// Callers choose when a missing directory may be created and own all handles.
package localfiles

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var ErrInvalidPath = errors.New("invalid path")

// OpenDir descends one component per root. Once a directory has
// been checked and opened, the following lookup cannot be redirected by
// replacing its name. A zero mode requires the complete path to exist.
// The caller owns the returned root, including for ".".
func OpenDir(root *os.Root, rel string, mkdirMode os.FileMode) (*os.Root, error) {
	return openDir(root, rel, mkdirMode, false)
}

func openDir(root *os.Root, rel string, mkdirMode os.FileMode, data bool) (*os.Root, error) {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return nil, ErrInvalidPath
	}
	if rel == "." {
		return root.OpenRoot(".")
	}
	parent := root
	var prefix string
	for name := range strings.SplitSeq(rel, string(filepath.Separator)) {
		if data {
			prefix = filepath.Join(prefix, name)
		}
		child, err := openChild(parent, name, mkdirMode, data && storageVolume(prefix))
		if parent != root {
			parent.Close()
		}
		if err != nil {
			return nil, err
		}
		parent = child
	}
	return parent, nil
}

func OpenChild(parent *os.Root, name string, mkdirMode os.FileMode) (*os.Root, error) {
	return openChild(parent, name, mkdirMode, false)
}

func openChild(parent *os.Root, name string, mkdirMode os.FileMode, volume bool) (*os.Root, error) {
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name {
		return nil, ErrInvalidPath
	}
	if mkdirMode != 0 {
		if err := parent.Mkdir(name, mkdirMode); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	want, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !want.IsDir() || want.Mode()&os.ModeSymlink != 0 {
		return nil, ErrInvalidPath
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	got, err := child.Stat(".")
	if err != nil || !os.SameFile(want, got) {
		child.Close()
		return nil, ErrInvalidPath
	}
	if !volume {
		if err := checkChildMount(parent, child); err != nil {
			child.Close()
			return nil, err
		}
	}
	return child, nil
}

// OpenRegular returns the checked descriptor, never a pathname to
// reopen. Optional want pins the identity observed in a previous listing.
func OpenRegular(root *os.Root, rel string, want os.FileInfo) (*os.File, error) {
	return openRegular(root, rel, want, false)
}

func openRegular(root *os.Root, rel string, want os.FileInfo, data bool) (*os.File, error) {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || rel == "." {
		return nil, ErrInvalidPath
	}
	parent, err := openDir(root, filepath.Dir(rel), 0, data)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name := filepath.Base(rel)
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || !SingleLink(nil, before) {
		return nil, ErrInvalidPath
	}
	if want != nil && (!want.Mode().IsRegular() || !SingleLink(nil, want) || !os.SameFile(want, before)) {
		return nil, ErrInvalidPath
	}
	file, err := parent.OpenFile(name, os.O_RDONLY|safeRegularOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	got, err := file.Stat()
	if err != nil || !got.Mode().IsRegular() || !SingleLink(file, got) || !os.SameFile(before, got) {
		file.Close()
		return nil, ErrInvalidPath
	}
	if err := checkFileMount(parent, file); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// RemoveTree removes a single entry in a pinned parent. RemoveAll alone
// can empty an entire bind mount before it fails to unlink the mount point.
// Check the whole subtree, including the final entry, before the first unlink.
func RemoveTree(parent *os.Root, name string) error {
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name {
		return ErrInvalidPath
	}
	if err := CheckTreeMounts(parent, name); err != nil {
		return errors.Join(ErrInvalidPath, err)
	}
	return parent.RemoveAll(name)
}
