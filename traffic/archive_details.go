package traffic

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// A completed stream can contain substantially more data than a single
// exchange body. Process its children one at a time in the same transaction.
// The JSON field order is not significant, including inside each exchange.
func (r *archiveImport) taskExchange(dec *json.Decoder, src io.ReaderAt, item *importExchange) error {
	if err := archiveDelimiter(dec, '{'); err != nil {
		return err
	}
	fields := map[string]any{
		"id": &item.ID, "task_id": &item.TaskID, "ts": &item.TS, "host": &item.Host,
		"method": &item.Method, "url_template": &item.URLTemplate, "url": &item.URL, "status": &item.Status,
		"content_type": &item.ContentType, "req_len": &item.ReqLen, "resp_len": &item.RespLen,
		"req_head": &item.ReqHead, "req_body": &item.ReqBody, "req_blob": &item.ReqBlob,
		"resp_head": &item.RespHead, "resp_body": &item.RespBody, "resp_blob": &item.RespBlob,
		"rewritten": &item.Rewritten, "rewrite_rule_ids": &item.RewriteRuleIDs,
		"stream_messages": nil, "exchange_rewrites": nil,
	}
	var messages, rewrites *io.SectionReader
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		target, found := fields[name]
		if !ok || !found {
			return errors.New("unsupported or duplicate task traffic exchange field")
		}
		delete(fields, name)
		if target != nil {
			if err := dec.Decode(target); err != nil {
				return err
			}
			continue
		}
		if item.ID == "" || item.TaskID == "" {
			data, err := deferArchiveValue(dec, src)
			if err != nil {
				return err
			}
			if name == "stream_messages" {
				messages = data
			} else {
				rewrites = data
			}
			continue
		}
		if err := r.details(dec, item, name); err != nil {
			return err
		}
	}
	if err := archiveDelimiter(dec, '}'); err != nil {
		return err
	}
	if messages != nil {
		if err := r.details(json.NewDecoder(messages), item, "stream_messages"); err != nil {
			return err
		}
	}
	if rewrites != nil {
		return r.details(json.NewDecoder(rewrites), item, "exchange_rewrites")
	}
	return nil
}

func (r *archiveImport) details(dec *json.Decoder, item *importExchange, name string) error {
	if !item.reserved {
		if err := r.reserve(item); err != nil {
			return err
		}
	}
	// The live row may have additional or edited details. Check for missing
	// archived sequence numbers in bounded batches without keeping payloads.
	var seqs []any
	check := func() error {
		if len(seqs) == 0 {
			return nil
		}
		err := r.checkRetainedDetails(item, name, seqs)
		seqs = seqs[:0]
		return err
	}
	err := archiveArray(dec, func() error {
		var seq int64
		switch name {
		case "stream_messages":
			var m *archiveMessage
			if err := dec.Decode(&m); err != nil {
				return err
			}
			if m == nil {
				return errors.New("null archived stream message")
			}
			seq = m.Seq
			if m.PayloadBlob != nil {
				if err := r.reference(item, *m.PayloadBlob); err != nil {
					return err
				}
			}
			if item.inserted {
				if _, err := r.tx.Exec(`INSERT INTO stream_messages(exchange_id,seq,ts,direction,kind,event,event_id,retry,size,payload,payload_blob,truncated)
 VALUES(?,?,?,?,?,?,?,?,?,CAST(? AS BLOB),?,?)`, item.ID, m.Seq, m.TS, m.Direction, m.Kind, m.Event, m.EventID, m.Retry, m.Size,
					archivePayloadArg(m.Payload), m.PayloadBlob, m.Truncated); err != nil {
					return fmt.Errorf("restore stream messages: %w", err)
				}
			}
		case "exchange_rewrites":
			var line *archiveTrace
			if err := dec.Decode(&line); err != nil {
				return err
			}
			if line == nil {
				return errors.New("null archived rewrite")
			}
			seq = line.Seq
			if line.AfterBlob != nil {
				if err := r.reference(item, *line.AfterBlob); err != nil {
					return err
				}
			}
			if item.inserted {
				if _, err := r.tx.Exec(`INSERT INTO exchange_rewrites(exchange_id,seq,phase,source_kind,rule_id,hook_id,hook_version,rule_snapshot,
 action,field,outcome,reason,before_hash,after_hash,after_inline,after_blob)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,CAST(? AS BLOB),?)`, item.ID, line.Seq, line.Phase, line.Source, line.RuleID, line.HookID, line.HookVersion, line.RuleSnapshot,
					line.Action, line.Field, line.Outcome, line.Reason, line.BeforeHash, line.AfterHash, archivePayloadArg(line.AfterInline), line.AfterBlob); err != nil {
					return fmt.Errorf("restore rewrite details: %w", err)
				}
			}
		}
		if !item.inserted && !item.missingDetails {
			seqs = append(seqs, seq)
			if len(seqs) == archiveCleanupBatch {
				return check()
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return check()
}
