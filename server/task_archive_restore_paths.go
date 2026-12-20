package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/telagod/safeguard/internal/localfiles"
)

// Keep every restore move under the same data root as archive staging.
// Checking just the final entry would still follow a linked parent.
type archiveRestoreRoot struct {
	*os.Root
	base string
}

func openArchiveRestoreRoot(base string) (*archiveRestoreRoot, error) {
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	return &archiveRestoreRoot{Root: root, base: base}, nil
}

func openRestoreArea(dataDir string, mode fs.FileMode) (*os.Root, error) {
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	return localfiles.OpenDataDir(data, filepath.Join("archives", "tasks", ".restore"), mode)
}

func newRestoreExtraction(dataDir, prefix string) (string, error) {
	area, err := openRestoreArea(dataDir, archiveDirMode)
	if err != nil {
		return "", err
	}
	defer area.Close()
	name := prefix + newWorkspaceStage()
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return "", errPathEscape
	}
	if err := area.Mkdir(name, archiveDirMode); err != nil {
		return "", err
	}
	return filepath.Join(taskArchiveRoot(dataDir), ".restore", name), nil
}

func listRestoreExtractions(dataDir string) ([]fs.DirEntry, error) {
	area, err := openRestoreArea(dataDir, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer area.Close()
	return fs.ReadDir(area.FS(), ".")
}

// Cleanup of a restore, archive stage or volume reservation must not follow
// links or nested mounts. A pending journal belongs to restart recovery.
func removeArchiveTree(base, path string, preserveJournal bool) error {
	rel, err := archiveRelUnder(base, path)
	if err != nil {
		return err
	}
	data, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer data.Close()
	parent, err := localfiles.OpenDataDir(data, filepath.Dir(rel), 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	name := filepath.Base(rel)
	dir, err := localfiles.OpenChild(parent, name, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if preserveJournal {
		_, err = dir.Lstat(restoreJournalName)
		if !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(err, dir.Close())
		}
	}
	if err := dir.Close(); err != nil {
		return err
	}
	if err := localfiles.RemoveTree(parent, name); err != nil {
		return err
	}
	return syncArchiveDirectory(parent, ".")
}

func (s *taskArchiveRestoreFiles) resolvedDataDir() string {
	base := s.dataDir
	if base == "" {
		// A stage reconstructed from an old extraction and its move list.
		base = filepath.Dir(s.extracted)
		if filepath.Base(base) == ".restore" {
			parent := filepath.Dir(filepath.Dir(filepath.Dir(base)))
			if base == filepath.Join(taskArchiveRoot(parent), ".restore") {
				base = parent
			}
		}
	}
	return base
}

func (s *taskArchiveRestoreFiles) openRoot() (*archiveRestoreRoot, error) {
	return openArchiveRestoreRoot(s.resolvedDataDir())
}

func (r *archiveRestoreRoot) directory(path string, mode fs.FileMode) (*os.Root, error) {
	rel, err := archiveRelUnder(r.base, path)
	if err != nil {
		return nil, err
	}
	return localfiles.OpenDataDir(r.Root, rel, mode)
}

func (r *archiveRestoreRoot) openRegular(path string) (*os.File, error) {
	// A stored package path may be absolute even when the configured data
	// directory is relative, or vice versa.
	base, err := filepath.Abs(r.base)
	if err != nil {
		return nil, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	rel, err := archiveRelUnder(base, path)
	if err != nil {
		return nil, err
	}
	return localfiles.OpenDataRegular(r.Root, rel, nil)
}

func (r *archiveRestoreRoot) entry(path string) (os.FileInfo, error) {
	parent, err := r.directory(filepath.Dir(path), 0)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return parent.Lstat(filepath.Base(path))
}

func (r *archiveRestoreRoot) entries(path string) ([]fs.DirEntry, error) {
	dir, err := r.directory(path, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return fs.ReadDir(dir.FS(), ".")
}

func (r *archiveRestoreRoot) checkDirectory(path string) error {
	dir, err := r.directory(path, 0)
	if err != nil {
		return err
	}
	return dir.Close()
}

// Recheck both parents for each publication and rollback. The restore journal
// is intentionally written before the first move, so either name may be absent
// during recovery. Never move a symlink or replace another live entry.
func (r *archiveRestoreRoot) move(source, target string, parentMode fs.FileMode) error {
	return r.moveIfSame(source, target, parentMode, nil)
}

func (r *archiveRestoreRoot) moveIfSame(source, target string, parentMode fs.FileMode, expected fs.FileInfo) error {
	from, err := archiveRelUnder(r.base, source)
	if err != nil {
		return err
	}
	to, err := archiveRelUnder(r.base, target)
	if err != nil {
		return err
	}
	src, err := r.directory(filepath.Dir(source), 0)
	if err != nil {
		return err
	}
	defer src.Close()
	before, err := src.Lstat(filepath.Base(from))
	if err != nil {
		return err
	}
	if expected != nil && !os.SameFile(expected, before) {
		return errPathEscape
	}
	if !before.IsDir() && (!before.Mode().IsRegular() || !localfiles.SingleLink(nil, before)) {
		return errPathEscape
	}
	dst, err := r.directory(filepath.Dir(target), parentMode)
	if err != nil {
		return err
	}
	defer dst.Close()
	if _, err := dst.Lstat(filepath.Base(to)); err == nil {
		return fmt.Errorf("restore destination already exists: %s", target)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := renameRestoredPath(r.Root, src, dst, from, to); err != nil {
		return err
	}
	after, err := dst.Lstat(filepath.Base(to))
	if err != nil || !os.SameFile(before, after) {
		return errPathEscape
	}
	return nil
}
