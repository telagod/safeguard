package server

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/telagod/safeguard/internal/localfiles"
)

// The Desktop tasks volume may be on another filesystem. The journal names
// a private sibling for the original workspace (archive) or a new, unpublished
// copy (restore). Older single-volume journals have no token.
func newWorkspaceStage() string { return rand.Text() }

func validWorkspaceStage(token string) bool {
	return token == "" || (len(token) >= 26 && len(token) <= 64 &&
		strings.Trim(token, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") == "")
}

func archiveWorkspaceStage(token string) string {
	return filepath.Join("tasks", ".archive-"+token)
}

// The same confinement and identity checks as the tar writer apply to a
// cross-volume copy. A staging failure never removes the original workspace.
func copyWorkspaceTree(src, dst *os.Root) error {
	return walkTaskArchiveRoot(src, ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		name := filepath.FromSlash(rel)
		if info.IsDir() {
			return dst.Mkdir(name, archiveDirMode)
		}
		if !info.Mode().IsRegular() {
			// Match the package writer's symlink and special-file exclusion.
			log.Printf("[task-archive] skipping unsupported workspace entry: %s", rel)
			return nil
		}
		input, err := localfiles.OpenRegular(src, name, info)
		if err != nil {
			return err
		}
		defer input.Close()
		out, err := dst.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, input)
		if err := errors.Join(copyErr, out.Sync(), out.Close()); err != nil {
			return err
		}
		after, err := input.Stat()
		if err != nil {
			return err
		}
		if n != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			return fmt.Errorf("workspace file changed during archive copy: %s", rel)
		}
		return nil
	})
}

// stageWorkspaceOnVolume keeps the original on the tasks volume until the
// database commits. An interrupted copy is never mistaken for a complete one.
func stageWorkspaceOnVolume(root *os.Root, source, destination, token string) error {
	if token == "" || !validWorkspaceStage(token) || filepath.Dir(source) != "tasks" {
		return errors.New("invalid archive workspace reservation")
	}
	tasks, err := localfiles.OpenDataDir(root, "tasks", 0)
	if err != nil {
		return err
	}
	defer tasks.Close()
	parent, err := localfiles.OpenDataDir(root, filepath.Dir(destination), 0)
	if err != nil {
		return err
	}
	defer parent.Close()
	local := archiveWorkspaceStage(token)
	if _, err := tasks.Lstat(filepath.Base(local)); errors.Is(err, fs.ErrNotExist) {
		if err := renameRestoredPath(root, tasks, tasks, source, local); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if _, err := tasks.Lstat(filepath.Base(source)); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("both original and staged task workspaces exist")
	}
	src, err := localfiles.OpenChild(tasks, filepath.Base(local), 0)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := destination + ".partial-" + token
	if err := localfiles.RemoveTree(parent, filepath.Base(tmp)); err != nil {
		return err
	}
	if err := parent.Mkdir(filepath.Base(tmp), archiveDirMode); err != nil {
		return err
	}
	dst, err := localfiles.OpenChild(parent, filepath.Base(tmp), 0)
	if err != nil {
		return err
	}
	if err := errors.Join(copyWorkspaceTree(src, dst), dst.Close()); err != nil {
		return err
	}
	return renameRestoredPath(root, parent, parent, tmp, destination)
}

func (s *taskArchiveFileStage) removeLocalStage() error {
	for _, move := range s.journal.Moves {
		if move.WorkspaceToken == "" {
			continue
		}
		if !validWorkspaceStage(move.WorkspaceToken) {
			return errors.New("invalid archive workspace reservation")
		}
		data := s.resolvedDataDir()
		if err := removeArchiveTree(data, filepath.Join(data, archiveWorkspaceStage(move.WorkspaceToken)), false); err != nil {
			return err
		}
	}
	return nil
}

// Publish by a single rename inside the tasks volume. The original stays in
// the extraction directory until the database commit. The ready marker and
// the absence of the copy together prove that publication happened.
func installWorkspaceOnVolume(move restoredArchivePath) error {
	data, err := openArchiveRestoreRoot(filepath.Dir(filepath.Dir(move.Target)))
	if err != nil {
		return err
	}
	defer data.Close()
	return data.installWorkspaceOnVolume(move)
}

func (data *archiveRestoreRoot) installWorkspaceOnVolume(move restoredArchivePath) error {
	if move.WorkspaceToken == "" || !validWorkspaceStage(move.WorkspaceToken) {
		return errors.New("invalid restore workspace reservation")
	}
	src, err := data.directory(move.Source, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	root, err := data.directory(filepath.Dir(move.Target), 0)
	if err != nil {
		return err
	}
	defer root.Close()
	local := ".restore-" + move.WorkspaceToken
	if err := root.Mkdir(local, archiveDirMode); err != nil {
		return err
	}
	reservation, err := localfiles.OpenChild(root, local, 0)
	if err != nil {
		return err
	}
	defer reservation.Close()
	copyName := filepath.Join(local, "workspace")
	if err := reservation.Mkdir("workspace", archiveDirMode); err != nil {
		return err
	}
	dst, err := localfiles.OpenChild(reservation, "workspace", 0)
	if err != nil {
		return err
	}
	if err := errors.Join(copyWorkspaceTree(src, dst), dst.Close()); err != nil {
		return err
	}
	target := filepath.Base(move.Target)
	if _, err := root.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("restore workspace target already exists")
	}
	if err := reservation.Mkdir("ready", archiveDirMode); err != nil {
		return err
	}
	if err := errors.Join(syncArchiveDirectory(reservation, "."), syncArchiveDirectory(root, ".")); err != nil {
		return err
	}
	if err := renameRestoredPath(root, reservation, root, copyName, target); err != nil {
		return err
	}
	return errors.Join(syncArchiveDirectory(root, "."), syncArchiveDirectory(reservation, "."))
}

func (move restoredArchivePath) finishWorkspaceCopy(data *archiveRestoreRoot, commit bool) (handled bool, err error) {
	if move.WorkspaceToken == "" {
		return false, nil
	}
	if !validWorkspaceStage(move.WorkspaceToken) {
		return true, errors.New("invalid restore workspace reservation")
	}
	root, err := data.directory(filepath.Dir(move.Target), 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	defer root.Close()
	local := ".restore-" + move.WorkspaceToken
	reservation, err := localfiles.OpenChild(root, local, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	defer func() {
		if reservation != nil {
			err = errors.Join(err, reservation.Close())
		}
	}()
	if !commit {
		info, err := reservation.Lstat("ready")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true, err
		}
		if err == nil {
			if !info.IsDir() {
				return true, errors.New("invalid restore workspace marker")
			}
			copyName := filepath.Join(local, "workspace")
			if _, err := reservation.Lstat("workspace"); errors.Is(err, fs.ErrNotExist) {
				var reader archiveReceiptReader
				before, err := reader.rollbackEntry(data, move, true)
				if err != nil {
					return true, err
				}
				target := filepath.Base(move.Target)
				if info, err := root.Lstat(target); err != nil || !info.IsDir() || !os.SameFile(info, before) {
					return true, errors.Join(errPathEscape, err)
				}
				if err := renameRestoredPath(root, root, reservation, target, copyName); err != nil {
					return true, err
				}
				if info, err := reservation.Lstat("workspace"); err != nil || !os.SameFile(info, before) {
					return true, errors.Join(errPathEscape, err)
				}
			} else if err != nil {
				return true, err
			}
		}
	}
	err = reservation.Close()
	reservation = nil
	if err != nil {
		return true, err
	}
	return true, localfiles.RemoveTree(root, local)
}
