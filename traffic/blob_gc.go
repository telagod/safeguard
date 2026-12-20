package traffic

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/telagod/safeguard/internal/localfiles"
)

// All callers hold wmu, from the reference check to the final unlink.
func (t *Traffic) gcBlobs() error { return t.gcBlobsOnly(nil) }

const blobGCBatch = 128

func (t *Traffic) gcBlobsOnly(candidates map[string]struct{}) error {
	if candidates != nil && len(candidates) == 0 {
		return nil
	}
	root, err := os.OpenRoot(t.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	bodies, err := localfiles.OpenDir(root, filepath.Join("_blobs", "sha256"), 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer bodies.Close()

	// Resolve every legacy pointer before deleting anything. An unreadable
	// side of a surviving exchange may contain the last live reference.
	legacy, err := t.legacyBlobRefs(root, candidates)
	if err != nil {
		return fmt.Errorf("cannot verify legacy traffic references, retain bodies: %w", err)
	}
	if candidates == nil {
		return t.collectBlobTree(bodies, "", legacy)
	}
	// Task compaction already knows the exact set of digests. Avoid a global
	// blob_refs scan or a walk of unrelated directories, even for one digest.
	batch := make([]string, 0, blobGCBatch)
	for hash := range candidates {
		if !blobHashRe.MatchString(hash) {
			return errors.New("invalid traffic cleanup candidate")
		}
		if _, keep := legacy[hash]; keep {
			continue
		}
		batch = append(batch, hash)
		if len(batch) == cap(batch) {
			if err := t.collectBlobBatch(bodies, batch, true); err != nil {
				return err
			}
			batch = batch[:0]
		}
	}
	return t.collectBlobBatch(bodies, batch, true)
}

func (t *Traffic) collectBlobBatch(dir *os.Root, hashes []string, targeted bool) error {
	if len(hashes) == 0 {
		return nil
	}
	args := make([]any, len(hashes))
	for i, hash := range hashes {
		args[i] = hash
	}
	marks := "?" + strings.Repeat(",?", len(args)-1)
	rows, err := t.db.Query(`SELECT DISTINCT hash FROM blob_refs WHERE hash IN (`+marks+`)`, args...)
	if err != nil {
		return err
	}
	live := make(map[string]struct{}, len(args))
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return errors.Join(err, rows.Close())
		}
		live[hash] = struct{}{}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, hash := range hashes {
		if _, keep := live[hash]; keep {
			continue
		}
		if targeted {
			err = removeArchiveBlob(dir, hash)
		} else {
			err = removeRegularBlob(dir, hash+".bin")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func removeRegularBlob(dir *os.Root, name string) error {
	st, err := dir.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || !localfiles.SingleLink(nil, st) {
		return fmt.Errorf("unexpected traffic body file %q", name)
	}
	return dir.Remove(name)
}

// Both the original two-level tree and the current one-level layout may
// contain this digest. Remove bucket directories only if they are empty.
func removeArchiveBlob(root *os.Root, hash string) error {
	bucket, err := localfiles.OpenChild(root, hash[:2], 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		bucket.Close()
		_ = root.Remove(hash[:2])
	}()
	if err := removeRegularBlob(bucket, hash+".bin"); err != nil {
		return err
	}
	older, err := localfiles.OpenChild(bucket, hash[2:4], 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	err = removeRegularBlob(older, hash+".bin")
	older.Close()
	_ = bucket.Remove(hash[2:4])
	return err
}

// Full sweeps read bounded directory and SQLite batches, even in a large
// bucket. Unknown files are retained. Interrupted local writers leave only
// their private temporary names, which no live writer uses under wmu.
func (t *Traffic) collectBlobTree(dir *os.Root, prefix string, legacy map[string]struct{}) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(blobGCBatch)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		hashes := make([]string, 0, len(entries))
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				if len(prefix) >= 4 || len(name) != 2 || strings.Trim(name, "0123456789abcdef") != "" {
					continue
				}
				child, err := localfiles.OpenChild(dir, name, 0)
				if err != nil {
					return err
				}
				err = t.collectBlobTree(child, prefix+name, legacy)
				child.Close()
				if err != nil {
					return err
				}
				_ = dir.Remove(name)
				continue
			}
			if prefix == "" || !entry.Type().IsRegular() {
				continue
			}
			hash, ok := strings.CutSuffix(name, ".bin")
			if ok && strings.HasPrefix(hash, prefix) && blobHashRe.MatchString(hash) {
				if _, keep := legacy[hash]; !keep {
					hashes = append(hashes, hash)
				}
			} else if strings.HasSuffix(name, ".tmp") && (strings.HasPrefix(name, ".archive-") ||
				(len(name) > 64 && name[64] == '.' && blobHashRe.MatchString(name[:64]))) {
				if err := removeRegularBlob(dir, name); err != nil {
					return err
				}
			}
		}
		if err := t.collectBlobBatch(dir, hashes, false); err != nil {
			return err
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

func (t *Traffic) legacyBlobRefs(root *os.Root, candidates map[string]struct{}) (map[string]struct{}, error) {
	rows, err := t.db.Query(`SELECT path FROM exchanges WHERE path<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := make(map[string]struct{})
	var reader *bufio.Reader
	for rows.Next() {
		var rel string
		if err := rows.Scan(&rel); err != nil {
			return nil, err
		}
		dir, err := localfiles.OpenDir(root, filepath.FromSlash(rel), 0)
		if err != nil {
			return nil, err
		}
		if reader == nil {
			reader = bufio.NewReaderSize(nil, 64<<10)
		}
		for _, name := range []string{"request.http", "response.http"} {
			if err := readLegacyBlobRefs(dir, name, reader, refs, candidates); err != nil {
				dir.Close()
				return nil, err
			}
		}
		dir.Close()
	}
	return refs, errors.Join(rows.Err(), rows.Close())
}

// ReadSlice with a single-byte delimiter handles long binary payloads and
// markers split across reads without retaining the original HTTP message.
func readLegacyBlobRefs(dir *os.Root, name string, reader *bufio.Reader, refs, candidates map[string]struct{}) (err error) {
	f, err := localfiles.OpenRegular(dir, name, nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	before, err := f.Stat()
	if err != nil {
		return err
	}
	limited := &io.LimitedReader{R: f, N: before.Size()}
	reader.Reset(limited)
	const marker = "blob sha256:"
	for {
		_, err := reader.ReadSlice('@')
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		buf, err := reader.Peek(len(marker) + 64)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if bytes.HasPrefix(buf, []byte(marker)) && blobHashRe.Match(buf[len(marker):]) {
			hash := string(buf[len(marker):])
			if _, candidate := candidates[hash]; candidates == nil || candidate {
				refs[hash] = struct{}{}
			}
		}
	}
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if limited.N != 0 || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return errors.New("legacy traffic file changed during collection")
	}
	return nil
}
