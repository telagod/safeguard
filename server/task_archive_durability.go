package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/telagod/safeguard/internal/localfiles"
)

// Flush a rename and any parent directories created for it. Resolve each
// component relative to the open storage root, even during rollback.
func syncArchiveParents(root *os.Root, names ...string) error {
	seen := make(map[string]bool)
	for _, name := range names {
		if !filepath.IsLocal(name) {
			return errPathEscape
		}
		for dir := filepath.Dir(name); !seen[dir]; dir = filepath.Dir(dir) {
			seen[dir] = true
			if err := syncDataDirectory(root, dir); err != nil {
				return err
			}
			if dir == "." {
				break
			}
		}
	}
	return nil
}

func syncArchiveMoves(dataDir string, moves []restoredArchivePath) error {
	if len(moves) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	names := make([]string, 0, 2*len(moves))
	for _, move := range moves {
		for _, path := range []string{move.Target, move.Source} {
			rel, err := archiveRelUnder(dataDir, path)
			if err != nil {
				return err
			}
			names = append(names, rel)
		}
	}
	return syncArchiveParents(root, names...)
}

// Reuse one copy buffer across all transcripts and directories in a pass.
type archiveReceiptReader struct{ buffer []byte }

// Preserve the original layout hash for old journals. A second hash also
// covers every file's bytes, in the same deterministic traversal order.
func (r *archiveReceiptReader) fingerprint(data *archiveRestoreRoot, path string, flush, withContent bool) (string, string, error) {
	parent, err := data.directory(filepath.Dir(path), 0)
	if err != nil {
		return "", "", err
	}
	defer parent.Close()
	hash := sha256.New()
	content := sha256.New()
	metadata := io.MultiWriter(hash, content)
	record := func(root *os.Root, rel string, info fs.FileInfo) error {
		switch {
		case info.IsDir():
			fmt.Fprintf(metadata, "d%q\n", rel)
		case info.Mode().IsRegular() && localfiles.SingleLink(nil, info):
			fmt.Fprintf(metadata, "f%q:%d\n", rel, info.Size())
			if !withContent {
				return nil
			}
			name := filepath.FromSlash(rel)
			if root == nil {
				root, name = parent, filepath.Base(path)
			}
			f, err := localfiles.OpenRegular(root, name, info)
			if err != nil {
				return err
			}
			if r.buffer == nil {
				r.buffer = make([]byte, 64<<10)
			}
			n, copyErr := io.CopyBuffer(content, io.LimitReader(f, info.Size()), r.buffer)
			after, statErr := f.Stat()
			if err := errors.Join(copyErr, statErr, f.Close()); err != nil {
				return err
			}
			if n != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
				return errors.New("installed archive file changed during verification")
			}
		default:
			return errPathEscape
		}
		return nil
	}
	info, err := parent.Lstat(filepath.Base(path))
	if err != nil {
		return "", "", err
	}
	if err := record(nil, ".", info); err != nil {
		return "", "", err
	}
	if info.IsDir() {
		root, err := localfiles.OpenChild(parent, filepath.Base(path), 0)
		if err != nil {
			return "", "", err
		}
		defer root.Close()
		if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
			return "", "", errPathEscape
		}
		err = walkTaskArchiveRoot(root, ".", func(rel string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if flush && info.IsDir() {
				if err := syncArchiveDirectory(root, filepath.FromSlash(rel)); err != nil {
					return err
				}
			}
			return record(root, rel, info)
		})
		if err != nil {
			return "", "", err
		}
		if flush {
			if err := syncArchiveDirectory(root, "."); err != nil {
				return "", "", err
			}
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), hex.EncodeToString(content.Sum(nil)), nil
}

func (s *taskArchiveRestoreFiles) verifyInstalled(flush bool) error {
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	var reader archiveReceiptReader
	for _, move := range s.moves {
		if err := reader.verifyPath(root, move, move.Target, flush); err != nil {
			return err
		}
	}
	return nil
}

// Flush the installed layout before the metadata transaction. Before consuming
// a package or rolling an install back, re-read regular files as well.
func (r *archiveReceiptReader) verifyPath(root *archiveRestoreRoot, move restoredArchivePath, path string, flush bool) error {
	full := !flush && move.ContentSHA256 != ""
	digest, content, err := r.fingerprint(root, path, flush, full)
	if err != nil {
		return fmt.Errorf("cannot confirm installed archive target %s: %w", path, err)
	}
	if move.LayoutSHA256 != "" && move.LayoutSHA256 != digest {
		return errors.New("installed archive file layout changed, retaining package for review")
	}
	if full && content != move.ContentSHA256 {
		return errors.New("installed archive content changed, retaining package for review")
	}
	return nil
}

// The presence of a target does not prove that it is still our installation.
// A cross-volume copy may also have the original reference tree. A same-volume
// legacy move needs the package to rebuild a receipt before moving live data.
func (r *archiveReceiptReader) rollbackEntry(root *archiveRestoreRoot, move restoredArchivePath, copied bool) (os.FileInfo, error) {
	before, err := root.entry(move.Target)
	if err != nil {
		return nil, err
	}
	if move.ContentSHA256 == "" {
		if !copied {
			return nil, errors.New("missing restore content receipt, retain the installed files for review")
		}
		_, move.ContentSHA256, err = r.fingerprint(root, move.Source, false, true)
		if err != nil {
			return nil, err
		}
	}
	if err := r.verifyPath(root, move, move.Target, false); err != nil {
		return nil, err
	}
	return before, nil
}
