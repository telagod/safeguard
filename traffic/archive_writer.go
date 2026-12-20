package traffic

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

// Encode one object into reusable storage with the exact bytes of json.Marshal.
// The encoder writes a newline after each value. It is not part of v1-v3 JSON.
type archiveJSON struct {
	buf bytes.Buffer
	enc *json.Encoder
}

func (j *archiveJSON) encode(v any) ([]byte, error) {
	if j.enc == nil {
		j.enc = json.NewEncoder(&j.buf)
	}
	j.buf.Reset()
	if err := j.enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(j.buf.Bytes(), []byte{'\n'}), nil
}

// Publish traffic.json last. Its digest covers the exact bytes consumed by
// the package writer, including null slices and the sorted body inventory.
type archiveWriter struct {
	dir    string
	file   *os.File
	out    *bufio.Writer
	digest hash.Hash
	blobs  map[string]struct{}
	count  int64
}

func newArchiveWriter(dir string, version int) (*archiveWriter, error) {
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0o700); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, ".traffic-*.tmp")
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	out := bufio.NewWriterSize(io.MultiWriter(file, h), 64<<10)
	w := &archiveWriter{dir: dir, file: file, out: out, digest: h, blobs: make(map[string]struct{})}
	if _, err := out.WriteString(`{"version":` + strconv.Itoa(version) + `,"exchanges":`); err != nil {
		return nil, errors.Join(err, w.abort())
	}
	return w, nil
}

func (w *archiveWriter) abort() error {
	if w.file == nil {
		return nil
	}
	f := w.file
	w.file = nil
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

func (w *archiveWriter) next() error {
	sep := byte(',')
	if w.count == 0 {
		sep = '['
	}
	w.count++
	return w.out.WriteByte(sep)
}

func (w *archiveWriter) reference(digest string) error {
	if digest == "" {
		return nil
	}
	if !blobHashRe.MatchString(digest) {
		return errors.New("invalid archived traffic blob hash")
	}
	w.blobs[digest] = struct{}{}
	return nil
}

func (w *archiveWriter) finish(t *Traffic, receipt *TaskArchiveReceipt) (err error) {
	if w.count == 0 {
		_, _ = w.out.WriteString("null")
	} else {
		_ = w.out.WriteByte(']')
	}
	_, _ = w.out.WriteString(`,"blobs":`)
	var hashes []string
	for digest := range w.blobs {
		hashes = append(hashes, digest)
	}
	sort.Strings(hashes)
	if len(hashes) == 0 {
		_, _ = w.out.WriteString("null")
	} else {
		_ = w.out.WriteByte('[')
		for i, digest := range hashes {
			if i > 0 {
				_ = w.out.WriteByte(',')
			}
			// reference has already checked these are lowercase hex.
			_ = w.out.WriteByte('"')
			_, _ = w.out.WriteString(digest)
			_ = w.out.WriteByte('"')
		}
		_ = w.out.WriteByte(']')
	}
	_ = w.out.WriteByte('}')
	// bufio.Writer reports the first failed write again at Flush.
	if err := w.out.Flush(); err != nil {
		return err
	}
	if err := w.file.Sync(); err != nil {
		return err
	}
	f := w.file
	w.file = nil
	var copies archiveBlobs
	defer func() {
		if err != nil {
			err = errors.Join(err, copies.rollback(), os.Remove(f.Name()))
		}
	}()
	if err := f.Close(); err != nil {
		return err
	}
	for _, digest := range hashes {
		source, err := t.blobPath(digest)
		if err != nil {
			return err
		}
		target := filepath.Join(w.dir, "blobs", digest+".bin")
		if err := copies.install(source, target, digest); err != nil {
			return err
		}
		if receipt != nil {
			receipt.files["traffic/blobs/"+digest+".bin"] = digest
		}
	}
	if receipt != nil {
		if receipt.Count() != w.count {
			return errors.New("task traffic archive count mismatch")
		}
		receipt.files["traffic/traffic.json"] = hex.EncodeToString(w.digest.Sum(nil))
	}
	return os.Rename(f.Name(), filepath.Join(w.dir, "traffic.json"))
}
