package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	pgdb "github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/internal/localfiles"
)

const (
	packageDeleteMarker  = ".deleting-"
	maxArchiveDeleteName = 255
)

func validPackageDeleteDigest(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// Without a database row, only the exact original server naming scheme
// identifies a deletion. In particular, the two archive IDs must agree.
func packageDeleteTaskID(name string, archiveID int64) (int64, bool) {
	id, ok := strings.CutPrefix(name, "task-")
	if !ok || archiveID <= 0 {
		return 0, false
	}
	id, ok = strings.CutSuffix(id, fmt.Sprintf("-%d.tar.zst", archiveID))
	if !ok || !isValidArchiveTaskID(id) {
		return 0, false
	}
	taskID, _ := strconv.ParseInt(id, 10, 64)
	return taskID, true
}

func archiveDeleteDirectory(dataDir string) (*os.Root, error) {
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	return localfiles.OpenDataDir(data, filepath.Join("archives", "tasks"), 0)
}

// Old packages can have a custom name. They need both a matching database
// path and a checksum. A reserved task name must always match both IDs.
func archiveDeleteName(dataDir string, job *pgdb.TaskArchive) (string, error) {
	if job.ID <= 0 || job.TaskID <= 0 || strings.HasPrefix(job.ArchivePath, "s3://") {
		return "", errPathEscape
	}
	parent, err := filepath.Abs(taskArchiveRoot(dataDir))
	if err != nil {
		return "", err
	}
	path, err := filepath.Abs(job.ArchivePath)
	if err != nil {
		return "", err
	}
	name := filepath.Base(path)
	if filepath.Dir(path) != parent || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".tar.zst") {
		return "", errPathEscape
	}
	if len(name) > maxArchiveDeleteName {
		return "", errors.New("archive package name exceeds 255 bytes")
	}
	if job.SHA256 != "" && !validPackageDeleteDigest(job.SHA256) {
		return "", errors.New("invalid archive package checksum")
	}
	if id, ok := packageDeleteTaskID(name, job.ID); !ok || id != job.TaskID {
		if strings.HasPrefix(name, "task-") || job.SHA256 == "" {
			return "", errPathEscape
		}
	}
	return name, nil
}

// Keep the original inode and its parent pinned across the metadata
// transaction. Recheck the directory entry before rollback or unlink.
type localArchiveDelete struct {
	dir              *os.Root
	original, staged string
	file             *os.File
	identity         os.FileInfo
}

func (d *localArchiveDelete) close() error {
	if d.file != nil {
		return d.file.Close()
	}
	return nil
}

func (d *localArchiveDelete) pin(name, checksum string) error {
	f, err := localfiles.OpenRegular(d.dir, name, nil)
	if err != nil {
		return err
	}
	d.file = f
	d.identity, err = f.Stat()
	if err != nil {
		return err
	}
	if checksum != "" {
		if err := verifyArchiveFileDigest(f, checksum); err != nil {
			return err
		}
	}
	if runtime.GOOS == "windows" {
		// An open file can block a Windows rename. Keep its file identity.
		d.file = nil
		return f.Close()
	}
	return nil
}

func (d *localArchiveDelete) check(name string) error {
	f, err := localfiles.OpenRegular(d.dir, name, d.identity)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil && (info.Size() != d.identity.Size() || !info.ModTime().Equal(d.identity.ModTime())) {
		err = errors.New("archive package changed during deletion")
	}
	return errors.Join(err, f.Close())
}

func (d *localArchiveDelete) rename(from, to string) error {
	if err := d.check(from); err != nil {
		return err
	}
	if _, err := d.dir.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return errors.New("archive package original and delete-staging files both exist")
		}
		return err
	}
	if err := renameRestoredPath(d.dir, d.dir, d.dir, from, to); err != nil {
		return err
	}
	return errors.Join(d.check(to), syncArchiveDirectory(d.dir, "."))
}

func (d *localArchiveDelete) commit() error {
	if err := d.check(d.staged); err != nil {
		return err
	}
	if err := d.dir.Remove(d.staged); err != nil {
		return err
	}
	return syncArchiveDirectory(d.dir, ".")
}

// A canonical name with the full checksum lets restart recovery verify the
// contents even after the database row disappears. The longest reservation
// has three 19-digit IDs and fits easily in a 255-byte directory entry.
func newLocalArchiveDelete(dir *os.Root, dataDir string, job *pgdb.TaskArchive) (*localArchiveDelete, error) {
	name, err := archiveDeleteName(dataDir, job)
	if err != nil {
		return nil, err
	}
	canonical := filepath.Base(taskArchivePath(dataDir, job.ID, strconv.FormatInt(job.TaskID, 10)))
	staged := canonical + packageDeleteMarker + strconv.FormatInt(job.ID, 10)
	if job.SHA256 != "" {
		staged += "." + strings.ToLower(job.SHA256)
	}
	return &localArchiveDelete{dir: dir, original: name, staged: staged}, nil
}

func (d *localArchiveDelete) stage(job *pgdb.TaskArchive) error {
	previous := d.original + packageDeleteMarker + strconv.FormatInt(job.ID, 10)
	names := []string{d.original, d.staged}
	// A long legacy package may fit on disk even though the old appended
	// suffix could never have been created on that filesystem.
	if previous != d.staged && len(previous) <= maxArchiveDeleteName {
		names = append(names, previous)
	}
	var source string
	for _, name := range names {
		if _, err := d.dir.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if source != "" {
			return errors.New("conflicting archive package deletion entries")
		}
		source = name
	}
	if source == "" {
		return nil // Both names are already absent.
	}
	if err := d.pin(source, job.SHA256); err != nil {
		return err
	}
	if source == d.staged {
		return errors.Join(d.check(source), syncArchiveDirectory(d.dir, "."))
	}
	return d.rename(source, d.staged)
}

func stageLocalArchiveDelete(dataDir string, job *pgdb.TaskArchive) (*localArchiveDelete, error) {
	dir, err := archiveDeleteDirectory(dataDir)
	if errors.Is(err, fs.ErrNotExist) {
		_, err := archiveDeleteName(dataDir, job)
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	d, err := newLocalArchiveDelete(dir, dataDir, job)
	if err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	if err := d.stage(job); err != nil || d.identity == nil {
		return nil, errors.Join(err, d.close(), dir.Close())
	}
	return d, nil
}

func recoverLocalArchiveDeletes(dataDir string, lookup func(int64) (*pgdb.TaskArchive, error)) error {
	dir, err := archiveDeleteDirectory(dataDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		marker := strings.LastIndex(name, packageDeleteMarker)
		if marker < 0 || !strings.HasSuffix(name[:marker], ".tar.zst") {
			continue
		}
		suffix, digest, hashed := strings.Cut(name[marker+len(packageDeleteMarker):], ".")
		if !isValidArchiveTaskID(suffix) || hashed && (!validPackageDeleteDigest(digest) || digest != strings.ToLower(digest)) {
			continue
		}
		id, _ := strconv.ParseInt(suffix, 10, 64)
		if err := recoverLocalArchiveDelete(dir, dataDir, name[:marker], name, digest, id, lookup); err != nil {
			errs = append(errs, fmt.Errorf("recover archive deletion %d: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func recoverLocalArchiveDelete(dir *os.Root, dataDir, original, staged, digest string, id int64, lookup func(int64) (*pgdb.TaskArchive, error)) error {
	job, err := lookup(id)
	if err != nil {
		return err
	}
	// A nonstandard name can only be an old reservation matching the stored
	// basename. Ignore other files, even when their suffix names a live job.
	if _, ok := packageDeleteTaskID(original, id); !ok && (job == nil || digest != "" || original != filepath.Base(job.ArchivePath)) {
		return nil
	}
	if job == nil {
		d := &localArchiveDelete{dir: dir, original: original, staged: staged}
		defer d.close()
		if err := d.pin(staged, digest); err != nil {
			return err
		}
		return d.commit()
	}
	d, err := newLocalArchiveDelete(dir, dataDir, job)
	if err != nil {
		return err
	}
	if job.ID != id || (d.staged != staged && (digest != "" || d.original != original)) {
		return errors.New("package delete reservation does not match the archive")
	}
	if job.State == pgdb.DeleteQueued || job.State == pgdb.Deleting || job.State == pgdb.DeleteFailed {
		return nil // The delete worker will recheck both names and the file.
	}
	defer d.close()
	if err := d.pin(staged, job.SHA256); err != nil {
		return err
	}
	return d.rename(staged, d.original)
}
