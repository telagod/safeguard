package server

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"slices"

	pgdb "github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/internal/localfiles"
)

// Marshal only the small envelope. Table values already contain complete
// JSON arrays and can be written directly. Stable key order lets the verifier
// reproduce the digest without a second copy of the entire manifest.
func writeArchiveMetadata(w io.Writer, snapshot *pgdb.TaskArchiveSnapshot) error {
	if snapshot == nil {
		return errors.New("missing archive manifest")
	}
	left, err := pgdb.TaskArchiveManifestLimit()
	if err != nil {
		return err
	}
	put := func(chunk []byte) error {
		if int64(len(chunk)) > left {
			return pgdb.ErrArchiveManifestSize
		}
		n, err := w.Write(chunk)
		if err == nil && n != len(chunk) {
			return io.ErrShortWrite
		}
		left -= int64(n)
		return err
	}
	// A non-embedded field takes precedence over the embedded tables map.
	header, err := json.Marshal(struct {
		*pgdb.TaskArchiveSnapshot
		Tables bool `json:"tables,omitempty"`
	}{TaskArchiveSnapshot: snapshot})
	if err != nil {
		return err
	}
	if len(header) < 2 || header[len(header)-1] != '}' {
		return pgdb.ErrTaskArchiveFormatMismatch
	}
	if err := put(header[:len(header)-1]); err != nil {
		return err
	}
	if snapshot.Tables == nil {
		return put([]byte(",\"tables\":null}\n"))
	}
	if err := put([]byte(`,"tables":{`)); err != nil {
		return err
	}
	for i, name := range slices.Sorted(maps.Keys(snapshot.Tables)) {
		if i > 0 {
			if err := put([]byte{','}); err != nil {
				return err
			}
		}
		key, err := json.Marshal(name)
		if err != nil {
			return err
		}
		if err := put(append(key, ':')); err != nil {
			return err
		}
		table := snapshot.Tables[name]
		if table == nil {
			table = []byte("null")
		}
		if int64(len(table)) > left {
			return pgdb.ErrArchiveManifestSize
		}
		if !json.Valid(table) {
			return pgdb.ErrTaskArchiveFormatMismatch
		}
		if err := put(table); err != nil {
			return err
		}
	}
	return put([]byte("}}\n"))
}

func readArchiveMetadata(dir string, snapshot *pgdb.TaskArchiveSnapshot) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return readArchiveMetadataAt(root, snapshot)
}

func readArchiveMetadataAt(root *os.Root, snapshot *pgdb.TaskArchiveSnapshot) error {
	limit, err := pgdb.TaskArchiveManifestLimit()
	if err != nil {
		return err
	}
	f, err := localfiles.OpenRegular(root, "manifest.json", nil)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() < 0 || info.Size() > limit {
		return pgdb.ErrArchiveManifestSize
	}
	data := make([]byte, int(info.Size()))
	if _, err := io.ReadFull(f, data); err != nil {
		return err
	}
	var extra [1]byte
	if n, err := f.Read(extra[:]); err != io.EOF || n != 0 {
		return errors.New("archive manifest read was incomplete or changed size")
	}
	return json.Unmarshal(data, snapshot)
}
