package traffic

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// Avoid separate body, stream and rewrite lookups for every ordinary HTTP
// row. The two existence checks use the child tables' exchange_id indexes.
const archiveExchangeSelect = `SELECT e.id,e.task_id,e.ts,e.host,e.method,e.url_template,e.url,e.status,e.content_type,e.req_len,e.resp_len,e.path,
 b.req_head,b.req_body,b.req_blob,b.resp_head,b.resp_body,b.resp_blob,
 b.req_body IS NOT NULL,b.resp_body IS NOT NULL,
 EXISTS(SELECT 1 FROM stream_messages m WHERE m.exchange_id=e.id),
 EXISTS(SELECT 1 FROM exchange_rewrites r WHERE r.exchange_id=e.id)
 FROM exchanges e LEFT JOIN exchange_bodies b ON b.id=e.id `

type archiveExchangeRow struct {
	ArchiveExchange
	messages bool
	rewrites bool
}

func scanArchiveExchange(row interface{ Scan(...any) error }) (*archiveExchangeRow, error) {
	item := new(archiveExchangeRow)
	var path string
	var reqBlob, respBlob sql.NullString
	var reqPresent, respPresent bool
	// For a cursor, the encoder consumes the body before Next. Loaned
	// bytes avoid an extra copy of both inline payloads. QueryRow closes
	// its cursor inside Scan and therefore needs owned bytes instead.
	var req, resp any = &item.ReqBody, &item.RespBody
	if _, ok := row.(*sql.Rows); ok {
		req, resp = (*sql.RawBytes)(&item.ReqBody), (*sql.RawBytes)(&item.RespBody)
	}
	err := row.Scan(&item.ID, &item.TaskID, &item.TS, &item.Host, &item.Method, &item.URLTemplate,
		&item.URL, &item.Status, &item.ContentType, &item.ReqLen, &item.RespLen, &path,
		&item.ReqHead, req, &reqBlob, &item.RespHead, resp, &respBlob,
		&reqPresent, &respPresent, &item.messages, &item.rewrites)
	if err != nil {
		return nil, err
	}
	if path != "" {
		return nil, fmt.Errorf("task exchange %s uses a legacy filesystem path, retaining hot data", item.ID)
	}
	item.ReqBlob, item.RespBlob = reqBlob.String, respBlob.String
	item.ReqBody = archivePayload(item.ReqBody, reqPresent)
	item.RespBody = archivePayload(item.RespBody, respPresent)
	return item, nil
}

// The SQLite driver may return a nil slice for a non-null zero-length BLOB.
// Preserve the SQL distinction in the v3 wire values null and "".
func archivePayload(raw []byte, present bool) []byte {
	if present && raw == nil {
		return []byte{}
	}
	return raw
}

// JSON rewrites invalid UTF-8 in text. Check all text columns before encoding,
// including nullable rewrite fields. Raw payloads are base64 byte strings.
func archiveText(values ...string) bool {
	for _, value := range values {
		if !utf8.ValidString(value) {
			return false
		}
	}
	return true
}

func archiveOptionalText(values ...*string) bool {
	for _, value := range values {
		if value != nil && !utf8.ValidString(*value) {
			return false
		}
	}
	return true
}

type exchangeEncoder struct {
	base   archiveJSON
	detail archiveJSON
	blobs  map[string]struct{}
}

func (e *exchangeEncoder) remember(digest string) {
	if digest == "" {
		return
	}
	if e.blobs == nil {
		e.blobs = make(map[string]struct{})
	}
	e.blobs[digest] = struct{}{}
}

func (e *exchangeEncoder) message(rows *sql.Rows) ([]byte, error) {
	var msg archiveMessage
	var present bool
	if err := rows.Scan(&msg.Seq, &msg.TS, &msg.Direction, &msg.Kind, &msg.Event, &msg.EventID, &msg.Retry,
		&msg.Size, (*sql.RawBytes)(&msg.Payload), &msg.PayloadBlob, &msg.Truncated, &present); err != nil {
		return nil, err
	}
	if !archiveText(msg.Direction, msg.Event, msg.EventID) || !archiveOptionalText(msg.PayloadBlob) {
		return nil, errors.New("traffic stream message cannot be archived losslessly")
	}
	if msg.PayloadBlob != nil {
		e.remember(*msg.PayloadBlob)
	}
	msg.Payload = archivePayload(msg.Payload, present)
	return e.detail.encode(&msg)
}

func (e *exchangeEncoder) rewrite(rows *sql.Rows) ([]byte, error) {
	var trace archiveTrace
	var present bool
	if err := rows.Scan(&trace.Seq, &trace.Phase, &trace.Source, &trace.RuleID, &trace.HookID, &trace.HookVersion,
		&trace.RuleSnapshot, &trace.Action, &trace.Field, &trace.Outcome, &trace.Reason, &trace.BeforeHash,
		&trace.AfterHash, (*sql.RawBytes)(&trace.AfterInline), &trace.AfterBlob, &present); err != nil {
		return nil, err
	}
	if !archiveText(trace.Phase, trace.Source, trace.Outcome, trace.Reason) ||
		!archiveOptionalText(trace.RuleSnapshot, trace.Action, trace.Field, trace.BeforeHash, trace.AfterHash, trace.AfterBlob) {
		return nil, errors.New("traffic rewrite cannot be archived losslessly")
	}
	if trace.AfterBlob != nil {
		e.remember(*trace.AfterBlob)
	}
	trace.AfterInline = archivePayload(trace.AfterInline, present)
	return e.detail.encode(&trace)
}

func writeExchangeArray(tx *sql.Tx, dst io.Writer, id, name, query string, encode func(*sql.Rows) ([]byte, error)) (err error) {
	rows, err := tx.Query(query, id)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if _, err = io.WriteString(dst, `,"`+name+`":[`); err != nil {
		return err
	}
	first := true
	for rows.Next() {
		if !first {
			if _, err = io.WriteString(dst, ","); err != nil {
				return err
			}
		}
		first = false
		data, err := encode(rows)
		if err != nil {
			return err
		}
		if _, err = dst.Write(data); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if first {
		return fmt.Errorf("traffic %s details disappeared", name)
	}
	_, err = io.WriteString(dst, "]")
	return err
}

// The same encoder computes cleanup receipts without reconstructing message
// slices. Preserve the original field order even for very long streams.
func (e *exchangeEncoder) write(tx *sql.Tx, item *archiveExchangeRow, dst io.Writer) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	if item.ID == "" || !archiveText(item.ID, item.TaskID, item.Host, item.Method, item.URLTemplate, item.URL,
		item.ContentType, item.ReqHead, item.ReqBlob, item.RespHead, item.RespBlob) {
		return digest, errors.New("traffic exchange cannot be archived losslessly")
	}
	clear(e.blobs)
	e.remember(item.ReqBlob)
	e.remember(item.RespBlob)
	raw, err := e.base.encode(&item.ArchiveExchange)
	if err != nil {
		return digest, err
	}
	if !item.messages && !item.rewrites {
		if dst != nil {
			if _, err := dst.Write(raw); err != nil {
				return digest, err
			}
		}
		return sha256.Sum256(raw), nil
	}
	// The two optional arrays precede ts in ArchiveExchange. A quoted
	// string's escaped quotes cannot match this unescaped JSON key.
	split := bytes.Index(raw, []byte(`,"ts":`))
	if split <= 0 {
		return digest, errors.New("missing traffic timestamp field")
	}
	h := sha256.New()
	if dst == nil {
		dst = h
	} else {
		dst = io.MultiWriter(dst, h)
	}
	if _, err = dst.Write(raw[:split]); err != nil {
		return digest, err
	}
	if item.messages {
		if err := writeExchangeArray(tx, dst, item.ID, "stream_messages",
			`SELECT seq,ts,direction,kind,event,event_id,retry,size,payload,payload_blob,truncated,payload IS NOT NULL
			 FROM stream_messages WHERE exchange_id=? ORDER BY seq`, e.message); err != nil {
			return digest, err
		}
	}
	if item.rewrites {
		if err := writeExchangeArray(tx, dst, item.ID, "exchange_rewrites",
			`SELECT seq,phase,source_kind,rule_id,hook_id,hook_version,rule_snapshot,action,field,outcome,
			 reason,before_hash,after_hash,after_inline,after_blob,after_inline IS NOT NULL FROM exchange_rewrites WHERE exchange_id=? ORDER BY seq`,
			e.rewrite); err != nil {
			return digest, err
		}
	}
	if _, err = dst.Write(raw[split:]); err != nil {
		return digest, err
	}
	h.Sum(digest[:0])
	return digest, nil
}
