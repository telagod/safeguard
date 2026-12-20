package evidence

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/telagod/safeguard/internal/localfiles"
)

// The store and each export or restore directory must be real directories.
// Keep subsequent operations beneath that checked directory.
func openEvidenceRoot(dir string) (*os.Root, error) {
	before, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errors.New("invalid evidence directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		root.Close()
		return nil, errors.New("evidence directory changed")
	}
	return root, nil
}

func hashPath(dir, hash string) (string, error) {
	if len(hash) != 2*sha256.Size {
		return "", errors.New("invalid evidence hash")
	}
	if _, err := hex.DecodeString(hash); err != nil || strings.ToLower(hash) != hash {
		return "", errors.New("invalid evidence hash")
	}
	return filepath.Join(dir, "blobs", hash[:2], hash+".bin"), nil
}

// Only descriptor identity and length are checked here. Each caller must
// authenticate the bytes, including copies taken from an extracted archive.
func openBodyFile(root *os.Root, hash string, length int64) (*os.File, error) {
	rel, err := hashPath("", hash)
	if err != nil {
		return nil, err
	}
	if length < 0 || length == math.MaxInt64 {
		return nil, errors.New("invalid evidence length")
	}
	f, err := localfiles.OpenRegular(root, rel, nil)
	if err != nil {
		return nil, err
	}
	stat, err := f.Stat()
	if err != nil || stat.Size() != length {
		f.Close()
		return nil, errors.New("evidence body length mismatch")
	}
	return f, nil
}

func copyBodyChecked(out io.Writer, r io.Reader, length int64, expectedHash string) (string, error) {
	if length < 0 || length == math.MaxInt64 {
		return "", errors.New("invalid evidence length")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(r, length+1))
	if err != nil {
		return "", err
	}
	if n != length {
		return "", errors.New("evidence body length mismatch")
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if expectedHash != "" && expectedHash != hash {
		return "", errors.New("evidence body hash mismatch")
	}
	return hash, nil
}

func checkStoredBody(root *os.Root, hash string, length int64) error {
	f, err := openBodyFile(root, hash, length)
	if err != nil {
		return err
	}
	_, err = copyBodyChecked(io.Discard, f, length, hash)
	return errors.Join(err, f.Close())
}

func makeEvidenceRoot(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return openEvidenceRoot(dir)
}

// The caller holds the evidence lock. An existing body may be shared by many
// snapshots. Verify both streams before reusing it and renew its GC grace.
func reuseBody(root *os.Root, hash string, length int64, src io.Reader) (bool, error) {
	rel, err := hashPath("", hash)
	if err != nil {
		return false, err
	}
	if _, err = root.Lstat(rel); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := checkStoredBody(root, hash, length); err != nil {
		return false, err
	}
	if src != nil {
		if _, err := copyBodyChecked(io.Discard, src, length, hash); err != nil {
			return false, err
		}
	}
	now := time.Now()
	return true, root.Chtimes(rel, now, now)
}

// A new body becomes visible only after a durable write. Failed SQL commits
// may leave unreferenced files. GC reaps those after a full day of grace.
func (s *Store) writeBody(r io.Reader, length int64, expectedHash string) (string, error) {
	root, err := makeEvidenceRoot(s.Dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if expectedHash != "" {
		if exists, err := reuseBody(root, expectedHash, length, r); err != nil {
			return "", err
		} else if exists {
			return expectedHash, nil
		}
	}
	stage, err := localfiles.OpenChild(root, ".staging", 0700)
	if err != nil {
		return "", err
	}
	defer stage.Close()
	name := "body-" + rand.Text()
	f, err := stage.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer stage.Remove(name)
	defer f.Close()
	hash, err := copyBodyChecked(f, r, length, expectedHash)
	if err != nil {
		return "", err
	}
	if expectedHash == "" {
		if exists, err := reuseBody(root, hash, length, nil); err != nil {
			return "", err
		} else if exists {
			return hash, nil
		}
	}
	rel, err := hashPath("", hash)
	if err != nil {
		return "", err
	}
	parent, err := localfiles.OpenDir(root, filepath.Dir(rel), 0700)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return "", err
	}
	if err := root.Rename(filepath.Join(".staging", name), rel); err != nil {
		return "", err
	}
	dir, err := parent.Open(".")
	if err != nil {
		return "", err
	}
	return hash, errors.Join(dir.Sync(), dir.Close())
}

func copySnapshotBody(src, dst *os.Root, hash string, length int64) error {
	f, err := openBodyFile(src, hash, length)
	if err != nil {
		return err
	}
	defer f.Close()
	rel, _ := hashPath("", hash)
	parent, err := localfiles.OpenDir(dst, filepath.Dir(rel), 0700)
	if err != nil {
		return err
	}
	defer parent.Close()
	name := filepath.Base(rel)
	out, err := parent.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if os.IsExist(err) {
		if _, err := copyBodyChecked(io.Discard, f, length, hash); err != nil {
			return err
		}
		return checkStoredBody(dst, hash, length)
	}
	if err != nil {
		return err
	}
	// Copy and verify in one pass. The private staging destination is never
	// handed off on an error, even if the input changed after its initial stat.
	_, err = copyBodyChecked(out, f, length, hash)
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		_ = parent.Remove(name)
	}
	return err
}
