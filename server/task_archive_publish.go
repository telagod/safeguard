package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/telagod/safeguard/internal/localfiles"
)

// Retain the staging journal if the uncommitted package could not be
// removed. Startup checks the database before retrying the cleanup.
var errArchiveCleanupPending = errors.New("archive package cleanup pending")

type archivePublication struct {
	file     *os.File
	path     string
	identity os.FileInfo
}

func beginArchivePublication(path string) (*archivePublication, error) {
	tmp := path + ".partial"
	if err := removeLocalArchivePackage(tmp); err != nil {
		return nil, errors.Join(errArchiveCleanupPending, err)
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveFileMode)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, errors.Join(errArchiveCleanupPending, err, f.Close())
	}
	return &archivePublication{file: f, path: tmp, identity: info}, nil
}

func (p *archivePublication) check() error {
	current, err := os.Lstat(p.path)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(p.identity, current) {
		return errPathEscape
	}
	return nil
}

// Update the cleanup path immediately after rename. A failed directory
// sync must never leave a complete but untracked package behind.
func (p *archivePublication) publish(path string, syncParent func(string) error) (int64, error) {
	f := p.file
	if err := f.Chmod(archiveFileMode); err != nil {
		return 0, err
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !localfiles.SingleLink(f, info) {
		return 0, errPathEscape
	}
	p.file = nil
	if err := f.Close(); err != nil {
		return 0, err
	}
	if err := p.check(); err != nil {
		return 0, err
	}
	if err := os.Rename(p.path, path); err != nil {
		return 0, err
	}
	p.path = path
	if err := syncParent(filepath.Dir(path)); err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (p *archivePublication) abort() error {
	var closeErr error
	if p.file != nil {
		closeErr = p.file.Close()
		p.file = nil
	}
	err := p.check()
	if err == nil {
		err = discardArchivePackage(p.path)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return errors.Join(errArchiveCleanupPending, closeErr, err)
	}
	return closeErr
}

func discardArchivePackage(path string) error {
	if err := removeLocalArchivePackage(path); err != nil {
		return fmt.Errorf("%w: %w", errArchiveCleanupPending, err)
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		return errors.Join(errArchiveCleanupPending, err)
	}
	return nil
}

func (s *taskArchiveFileStage) rollbackPublication(cause error) error {
	if errors.Is(cause, errArchiveCleanupPending) {
		// Return the task files immediately. Keep the journal for the
		// uncommitted package and refuse to clear the task's hold.
		return errors.Join(errArchiveCleanupPending, s.rollbackFiles())
	}
	return s.rollback()
}
