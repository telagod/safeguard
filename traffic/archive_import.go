package traffic

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Only compact identities and body references outlive the current exchange.
// Insertions remain invisible until the complete manifest and all bodies pass.
type archiveImport struct {
	store    *Traffic
	tx       *sql.Tx
	strict   bool
	owner    string
	version  int
	expected int64
	count    int64
	imported int64
	seen     map[string]struct{}
	refs     map[string]bool
	listed   map[string]bool
	hashes   []string
	retained map[string]struct{}
}

func (t *Traffic) importArchive(dir, owner string, expected int64, strict bool) (_ int64, err error) {
	if expected < 0 {
		return 0, errors.New("invalid traffic archive count")
	}
	if t == nil && !strict {
		return 0, nil
	}
	f, info, err := openArchiveInput(filepath.Join(dir, "traffic.json"))
	if os.IsNotExist(err) && expected == 0 {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	r := &archiveImport{
		store: t, owner: owner, expected: expected, strict: strict,
		seen: make(map[string]struct{}), refs: make(map[string]bool), listed: make(map[string]bool),
	}
	if t == nil {
		return 0, r.decode(f)
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	tx, err := t.db.Begin()
	if err != nil {
		return 0, err
	}
	r.tx = tx
	defer tx.Rollback()
	if err := r.decode(f); err != nil {
		return 0, err
	}
	after, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return 0, errors.New("traffic archive manifest changed during import")
	}
	var bodies archiveBlobs
	// A shared digest listed in the archive goes through installBlob below.
	// A newer row's own digests have no package copy and must already exist.
	for digest := range r.retained {
		if r.listed[digest] {
			continue
		}
		path, err := t.blobPath(digest)
		if err == nil {
			err = bodies.copyChecked(path, digest, nil)
		}
		if err != nil {
			return 0, fmt.Errorf("cannot verify retained traffic body, retain archive: %w", err)
		}
	}
	for _, digest := range r.hashes {
		source := filepath.Join(dir, "blobs", digest+".bin")
		if err := r.installBlob(&bodies, source, digest); err != nil {
			return 0, errors.Join(err, bodies.rollback())
		}
	}
	// A failed commit can be ambiguous. Retain verified content-addressed
	// files in that case so a committed reference can never be left dangling.
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return r.imported, nil
}

func (r *archiveImport) installBlob(bodies *archiveBlobs, source, digest string) error {
	// A newer hot row can supersede the archived one. Validate the package
	// but avoid installing an orphan that no current row references.
	if r.strict && !r.refs[digest] {
		var referenced bool
		if err := r.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM blob_refs WHERE hash=?)`, digest).Scan(&referenced); err != nil {
			return err
		}
		if !referenced {
			return bodies.copyChecked(source, digest, nil)
		}
	}
	target := filepath.Join(r.store.dir, "_blobs", "sha256", digest[:2], digest+".bin")
	if existing, err := r.store.blobPath(digest); err == nil {
		target = existing // Also reuse the older two-level bucket layout.
	}
	return bodies.install(source, target, digest)
}

func archiveDelimiter(dec *json.Decoder, want json.Delim) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	if token != want {
		return fmt.Errorf("expected %c in traffic archive", want)
	}
	return nil
}

func archiveArray(dec *json.Decoder, next func() error) error {
	token, err := dec.Token()
	if err != nil || token == nil {
		return err // An empty slice was encoded as null by older writers.
	}
	if token != json.Delim('[') {
		return errors.New("expected traffic archive array")
	}
	for dec.More() {
		if err := next(); err != nil {
			return err
		}
	}
	return archiveDelimiter(dec, ']')
}

func (r *archiveImport) decode(file *os.File) error {
	dec := json.NewDecoder(file)
	if err := archiveDelimiter(dec, '{'); err != nil {
		return err
	}
	seen := make(map[string]bool)
	var deferred *io.SectionReader
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return errors.New("invalid or duplicate traffic archive field")
		}
		seen[name] = true
		switch name {
		case "version":
			if err := dec.Decode(&r.version); err != nil {
				return err
			}
			if r.owner != "" {
				if r.version != archiveVersionV3 {
					return errors.New("task traffic archive version mismatch")
				}
			} else if r.version != archiveVersionV1 && r.version != archiveVersionV2 {
				return fmt.Errorf("unsupported traffic archive version %d", r.version)
			}
		case "exchanges":
			if seen["version"] {
				if err := r.exchanges(dec, file); err != nil {
					return err
				}
			} else {
				// JSON object fields may be reordered. Save offsets, never
				// all exchanges, when the version follows the array.
				deferred, err = deferArchiveValue(dec, file)
				if err != nil {
					return err
				}
			}
		case "blobs":
			if err := archiveArray(dec, func() error {
				var hash string
				if err := dec.Decode(&hash); err != nil {
					return err
				}
				if !blobHashRe.MatchString(hash) || r.listed[hash] {
					return errors.New("invalid or duplicate archived traffic blob")
				}
				r.listed[hash] = true
				r.hashes = append(r.hashes, hash)
				return nil
			}); err != nil {
				return err
			}
		default:
			return errors.New("unsupported traffic archive field")
		}
	}
	if err := archiveDelimiter(dec, '}'); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after traffic archive")
	}
	if !seen["version"] {
		return errors.New("unsupported traffic archive version")
	}
	if deferred != nil {
		if err := r.exchanges(json.NewDecoder(deferred), deferred); err != nil {
			return err
		}
	}
	if r.strict {
		if r.count != r.expected {
			return errors.New("traffic count does not match the task manifest")
		}
		for hash := range r.refs {
			if !r.listed[hash] {
				return errors.New("missing task traffic blob")
			}
		}
		if len(r.refs) != len(r.listed) {
			return errors.New("unrelated task traffic blob")
		}
	}
	return nil
}

// Normal v3 output lists version and owner before their dependent arrays.
// For reordered documents only, save the original section for a later pass.
func deferArchiveValue(dec *json.Decoder, src io.ReaderAt) (*io.SectionReader, error) {
	token, err := dec.Token()
	if err != nil || token == nil {
		return nil, err
	}
	if token != json.Delim('[') {
		return nil, errors.New("expected deferred traffic archive array")
	}
	start := dec.InputOffset() - 1 // The opening bracket.
	for depth := 1; depth > 0; {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch token {
		case json.Delim('['), json.Delim('{'):
			depth++
		case json.Delim(']'), json.Delim('}'):
			depth--
		}
	}
	return io.NewSectionReader(src, start, dec.InputOffset()-start), nil
}

type importExchange struct {
	ArchiveExchange
	reserved       bool
	inserted       bool
	rowID          int64
	missingDetails bool
	retainedAt     int64
}

func (r *archiveImport) exchanges(dec *json.Decoder, src io.ReaderAt) error {
	return archiveArray(dec, func() error {
		r.count++
		if r.strict && r.count > r.expected {
			return errors.New("too many traffic exchanges for task manifest")
		}
		if r.store == nil {
			return errors.New("archived traffic requires an available traffic store")
		}
		var item importExchange
		if r.owner != "" {
			if err := r.taskExchange(dec, src, &item); err != nil {
				return err
			}
		} else {
			if err := dec.Decode(&item.ArchiveExchange); err != nil {
				return err
			}
			if item.TaskID != "" || len(item.Messages) > 0 || len(item.Trace) > 0 {
				return errors.New("task-owned traffic requires a versioned task archive")
			}
		}
		if r.strict && ((r.version != archiveVersionV2 && (item.Rewritten || len(item.RewriteRuleIDs) != 0)) ||
			(!item.Rewritten && len(item.RewriteRuleIDs) > 0)) {
			return errors.New("invalid legacy traffic rewrite provenance")
		}
		return r.finishExchange(&item)
	})
}

// Bind empty bytes as empty text for CAST(... AS BLOB). Binding a nil
// interface keeps SQL NULL intact, including in message and trace columns.
func archivePayloadArg(raw []byte) any {
	if raw == nil {
		return nil
	}
	if len(raw) == 0 {
		return ""
	}
	return raw
}

func (r *archiveImport) reserve(item *importExchange) error {
	if r.strict {
		_, seen := r.seen[item.ID]
		if item.ID == "" || seen || item.TaskID != r.owner {
			return errors.New("task traffic archive has a duplicate id or conflicting owner")
		}
		r.seen[item.ID] = struct{}{}
	}
	item.reserved = true
	tx := r.tx
	res, err := tx.Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path,task_id)
VALUES(?,?,?,?,?,?,?,?,?,?,'',?) ON CONFLICT(id) DO NOTHING`, item.ID, item.TS, item.Host, item.Method, item.URLTemplate,
		item.URL, item.Status, item.ContentType, item.ReqLen, item.RespLen, r.owner)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		if r.owner != "" {
			return r.verifyRetainedExchange(item)
		}
		if r.strict {
			return verifyLegacyExchange(tx, item.ArchiveExchange, r.version)
		}
		return nil
	}
	item.inserted = true
	item.rowID, err = res.LastInsertId()
	return err
}

func (r *archiveImport) reference(item *importExchange, hash string) error {
	if hash == "" {
		return nil
	}
	if !blobHashRe.MatchString(hash) {
		return errors.New("invalid task traffic blob hash")
	}
	r.refs[hash] = r.refs[hash] || item.inserted
	if !item.inserted {
		return nil
	}
	_, err := r.tx.Exec(`INSERT OR IGNORE INTO blob_refs(hash,exchange_id) VALUES(?,?)`, hash, item.ID)
	return err
}

func (r *archiveImport) finishExchange(item *importExchange) error {
	tx := r.tx
	if !item.reserved {
		if err := r.reserve(item); err != nil {
			return err
		}
	} else if item.inserted {
		// Stream details precede most scalar fields in v3. Complete the
		// private row reserved for them before the transaction is published.
		if _, err := tx.Exec(`UPDATE exchanges SET ts=?,host=?,method=?,url_template=?,url=?,status=?,content_type=?,req_len=?,resp_len=?
			WHERE id=? AND task_id=?`, item.TS, item.Host, item.Method, item.URLTemplate, item.URL, item.Status,
			item.ContentType, item.ReqLen, item.RespLen, item.ID, r.owner); err != nil {
			return err
		}
	}
	if err := r.reference(item, item.ReqBlob); err != nil {
		return err
	}
	if err := r.reference(item, item.RespBlob); err != nil {
		return err
	}
	if !item.inserted {
		// The normal wire order puts ts after the detail arrays. Only a
		// demonstrably later replacement may lack their sequence numbers.
		if item.missingDetails && item.retainedAt <= item.TS {
			return fmt.Errorf("traffic exchange %s is missing archived details, retain archive", item.ID)
		}
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO exchange_bodies(id,req_head,req_body,req_blob,resp_head,resp_body,resp_blob)
VALUES(?,?,CAST(? AS BLOB),?,?,CAST(? AS BLOB),?)`, item.ID, item.ReqHead, archivePayloadArg(item.ReqBody), nullIfEmpty(item.ReqBlob),
		item.RespHead, archivePayloadArg(item.RespBody), nullIfEmpty(item.RespBlob)); err != nil {
		return err
	}
	if r.version == archiveVersionV2 && item.Rewritten {
		if err := insertArchivedRewriteProvenance(tx, item.ID, item.RewriteRuleIDs); err != nil {
			return err
		}
	}
	if r.store.fts {
		var text strings.Builder
		text.Grow(len(item.URL) + len(item.ReqHead) + len(item.ReqBody) + len(item.RespHead) + len(item.RespBody) + 4)
		text.WriteString(item.URL)
		text.WriteByte('\n')
		text.WriteString(item.ReqHead)
		text.WriteByte('\n')
		text.Write(item.ReqBody)
		text.WriteByte('\n')
		text.WriteString(item.RespHead)
		text.WriteByte('\n')
		text.Write(item.RespBody)
		if _, err := tx.Exec(`INSERT INTO ex_fts(rowid,content) VALUES(?,?)`, item.rowID, text.String()); err != nil {
			return err
		}
	}
	r.imported++
	return nil
}
