package traffic

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Keep one transfer buffer for an entire archive. In particular a large
// content-addressed body must never be allocated as a single byte slice.
type archiveBlobs struct {
	buffer []byte
	added  []archiveBlobFile
}

type archiveBlobFile struct {
	path string
	info os.FileInfo
}

func openArchiveInput(path string) (*os.File, os.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, errors.New("traffic archive input is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, nil, errors.Join(err, f.Close())
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return nil, nil, errors.Join(errors.New("traffic archive input changed while opening"), f.Close())
	}
	return f, info, nil
}

// copyChecked consumes an entire ordinary file even when the destination
// already exists. Deduplication must not conceal a damaged package or store.
func (b *archiveBlobs) copyChecked(path, digest string, dst io.Writer) (err error) {
	f, info, err := openArchiveInput(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := sha256.New()
	var output io.Writer = h
	if dst != nil {
		output = io.MultiWriter(dst, h)
	}
	if b.buffer == nil {
		b.buffer = make([]byte, 64<<10)
	}
	// Bound the transfer even if the file is being appended externally.
	n, err := io.CopyBuffer(output, io.LimitReader(f, info.Size()), b.buffer)
	if err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if n != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) || hex.EncodeToString(h.Sum(nil)) != digest {
		return fmt.Errorf("traffic blob checksum mismatch: %s", digest)
	}
	return nil
}

// The caller holds the store writer lock. Publish only complete, verified
// bodies. A subsequent failure may remove just the files we installed.
func (b *archiveBlobs) install(source, target, digest string) (err error) {
	if _, err := os.Lstat(target); err == nil {
		if err := b.copyChecked(source, digest, nil); err != nil {
			return err
		}
		if err := b.copyChecked(target, digest, nil); err != nil {
			return fmt.Errorf("existing traffic blob checksum mismatch: %w", err)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".archive-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if tmp != "" {
			if removeErr := os.Remove(tmp); removeErr != nil && !os.IsNotExist(removeErr) {
				err = errors.Join(err, removeErr)
			}
		}
	}()
	copyErr := b.copyChecked(source, digest, f)
	info, statErr := f.Stat()
	if copyErr == nil && statErr == nil {
		copyErr = f.Sync()
	}
	if err := errors.Join(copyErr, statErr, f.Close()); err != nil {
		return err
	}
	if _, err := os.Lstat(target); err == nil {
		return b.copyChecked(target, digest, nil)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	tmp = ""
	b.added = append(b.added, archiveBlobFile{target, info})
	return nil
}

func (b *archiveBlobs) rollback() error {
	var result error
	for _, added := range b.added {
		info, err := os.Lstat(added.path)
		if err == nil && os.SameFile(added.info, info) {
			err = os.Remove(added.path)
		}
		if err != nil && !os.IsNotExist(err) {
			result = errors.Join(result, err)
		}
	}
	return result
}
