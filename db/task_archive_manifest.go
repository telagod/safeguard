package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
)

// The manifest is kept in memory. The model stream, evidence bodies,
// workspaces and traffic have independent readers and do not use this limit.
// A large legacy package can be retried on a properly sized recovery host.
var ErrArchiveManifestSize = errors.New("task archive metadata exceeds SAFEGUARD_ARCHIVE_MANIFEST_MIB")

func TaskArchiveManifestLimit() (int64, error) {
	const mib = 1 << 20
	raw := strings.TrimSpace(os.Getenv("SAFEGUARD_ARCHIVE_MANIFEST_MIB"))
	if raw == "" {
		return 256 * mib, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt/mib || n > (1<<47)/mib {
		return 0, errors.New("SAFEGUARD_ARCHIVE_MANIFEST_MIB must be a positive, representable whole number of MiB")
	}
	return n * mib, nil
}

type archiveQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func readArchiveRows(q archiveQueryer, inner string, args ...any) (*sql.Rows, error) {
	// No jsonb_agg. A PostgreSQL array of otherwise valid rows can exceed
	// the jsonb element limit even when each separate row is small.
	return q.Query(`SELECT row_to_json(row_data)::text FROM (`+inner+`) row_data`, args...)
}

// Share one budget across all tables in the current snapshot.
type archiveRowBudget struct{ left int64 }

func (b *archiveRowBudget) read(q archiveQueryer, inner string, args ...any) (json.RawMessage, int64, error) {
	rows, err := readArchiveRows(q, inner, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	return b.encode(rows)
}

type archiveRowReader interface {
	Next() bool
	Scan(...any) error
	Err() error
}

func (b *archiveRowBudget) encode(rows archiveRowReader) (json.RawMessage, int64, error) {
	if b.left < 2 {
		return nil, 0, ErrArchiveManifestSize
	}
	b.left -= 2
	var buf bytes.Buffer
	buf.WriteByte('[')
	var count int64
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, 0, err
		}
		needed := int64(len(raw))
		if count > 0 {
			needed++
		}
		if needed > b.left {
			return nil, 0, ErrArchiveManifestSize
		}
		b.left -= needed
		if count > 0 {
			buf.WriteByte(',')
		}
		buf.Write(raw)
		count++
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	buf.WriteByte(']')
	return buf.Bytes(), count, nil
}

// Compare one ordered row at a time under the same locks as compaction.
// Normalizing only on mismatch accommodates JSON escaping in serialized
// snapshots without ever converting database identifiers to float64.
func matchArchiveRows(tx *sql.Tx, saved json.RawMessage, count int64, inner string, args ...any) error {
	rows, err := readArchiveRows(tx, inner, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	changed := fmt.Errorf("%w: data changed during packaging, retry archive", ErrTaskArchiveState)
	dec := json.NewDecoder(bytes.NewReader(saved))
	if token, err := dec.Token(); err != nil || token != json.Delim('[') {
		return changed
	}
	var previous json.RawMessage
	var n int64
	for rows.Next() {
		var row sql.RawBytes
		if err := rows.Scan(&row); err != nil {
			return err
		}
		if !dec.More() || dec.Decode(&previous) != nil {
			return changed
		}
		if !bytes.Equal(row, previous) {
			live, err := json.Marshal(json.RawMessage(row))
			if err != nil {
				return err
			}
			stored, err := json.Marshal(previous)
			if err != nil {
				return err
			}
			if !bytes.Equal(live, stored) {
				return changed
			}
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if n != count || dec.More() {
		return changed
	}
	if token, err := dec.Token(); err != nil || token != json.Delim(']') || dec.Decode(new(json.RawMessage)) != io.EOF {
		return changed
	}
	return nil
}
