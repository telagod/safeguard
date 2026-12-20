package traffic

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const (
	archiveVersionV1 = 1
	archiveVersionV2 = 2
	archiveVersionV3 = 3 // validated task ownership and full stream/rewrite history
)

// ArchiveSnapshot is the portable traffic subset embedded in one task archive.
// Large content-addressed bodies are copied alongside this manifest rather than
// base64-encoded, preserving deduplication and allowing the tar writer to stream.
type ArchiveSnapshot struct {
	Version   int               `json:"version"`
	Exchanges []ArchiveExchange `json:"exchanges"`
	Blobs     []string          `json:"blobs"`
}

type ArchiveExchange struct {
	ID             string           `json:"id"`
	TaskID         string           `json:"task_id,omitempty"`
	Messages       []archiveMessage `json:"stream_messages,omitempty"`
	Trace          []archiveTrace   `json:"exchange_rewrites,omitempty"`
	TS             int64            `json:"ts"`
	Host           string           `json:"host"`
	Method         string           `json:"method"`
	URLTemplate    string           `json:"url_template"`
	URL            string           `json:"url"`
	Status         int              `json:"status"`
	ContentType    string           `json:"content_type"`
	ReqLen         int              `json:"req_len"`
	RespLen        int              `json:"resp_len"`
	ReqHead        string           `json:"req_head"`
	ReqBody        []byte           `json:"req_body"`
	ReqBlob        string           `json:"req_blob,omitempty"`
	RespHead       string           `json:"resp_head"`
	RespBody       []byte           `json:"resp_body"`
	RespBlob       string           `json:"resp_blob,omitempty"`
	Rewritten      bool             `json:"rewritten,omitempty"`
	RewriteRuleIDs []int64          `json:"rewrite_rule_ids,omitempty"`
}

// ExportHosts writes an exact-host snapshot to dir. It holds the traffic writer
// lock while reading SQLite and blobs, so each body and its index row come from
// one consistent point in time.
func (t *Traffic) ExportHosts(hosts []string, dir string) (_ int64, err error) {
	if t == nil || len(hosts) == 0 {
		return 0, nil
	}
	w, err := newArchiveWriter(dir, archiveVersionV2)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, w.abort()) }()
	t.wmu.Lock()
	defer t.wmu.Unlock()
	unique := uniqueArchiveHosts(hosts)
	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for i, host := range unique {
		placeholders[i] = "?"
		args[i] = host
	}
	rows, err := t.db.Query(`SELECT id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path
FROM exchanges WHERE host IN (`+strings.Join(placeholders, ",")+`) ORDER BY ts,id`, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var encoder archiveJSON
	for rows.Next() {
		var item ArchiveExchange
		var legacyPath string
		if err := rows.Scan(&item.ID, &item.TS, &item.Host, &item.Method, &item.URLTemplate,
			&item.URL, &item.Status, &item.ContentType, &item.ReqLen, &item.RespLen, &legacyPath); err != nil {
			return 0, err
		}
		var reqBlob, respBlob sql.NullString
		err := t.db.QueryRow(`SELECT req_head,req_body,req_blob,resp_head,resp_body,resp_blob
FROM exchange_bodies WHERE id=?`, item.ID).Scan(&item.ReqHead, &item.ReqBody, &reqBlob, &item.RespHead, &item.RespBody, &respBlob)
		if errors.Is(err, sql.ErrNoRows) && strings.TrimSpace(legacyPath) != "" {
			req, readErr := os.ReadFile(filepath.Join(t.dir, legacyPath, "request.http"))
			if readErr != nil && !os.IsNotExist(readErr) {
				return 0, readErr
			}
			resp, readErr := os.ReadFile(filepath.Join(t.dir, legacyPath, "response.http"))
			if readErr != nil && !os.IsNotExist(readErr) {
				return 0, readErr
			}
			item.ReqHead, item.RespHead = string(req), string(resp)
		} else if err != nil {
			return 0, err
		}
		item.ReqBlob, item.RespBlob = reqBlob.String, respBlob.String
		item.Rewritten, item.RewriteRuleIDs, err = t.RewriteInfo(item.ID)
		if err != nil {
			return 0, err
		}
		if err := w.next(); err != nil {
			return 0, err
		}
		raw, err := encoder.encode(&item)
		if err != nil {
			return 0, err
		}
		if _, err := w.out.Write(raw); err != nil {
			return 0, err
		}
		if err := w.reference(item.ReqBlob); err != nil {
			return 0, err
		}
		if err := w.reference(item.RespBlob); err != nil {
			return 0, err
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	if err := w.finish(t, nil); err != nil {
		return 0, err
	}
	return w.count, nil
}

// ImportArchive imports only missing exchange IDs. Current hot rows always win,
// and repeated restore attempts are safe after a partial external failure.
// Version 1 archives carry no rewrite provenance (imported as unrewritten).
// Version 2 archives carry per-exchange rewritten + rewrite_rule_ids and
// reconstruct minimal applied rows in exchange_rewrites (phase='archived',
// outcome='applied', rule_snapshot=NULL) so RewriteInfo and the rewritten list
// filter return the same provenance without inventing a rule snapshot.
func (t *Traffic) ImportArchive(dir string) (int64, error) {
	return t.importArchive(dir, "", 0, false)
}

// ImportLegacyTaskArchive checks the outer task count and refuses to consume
// an old package over a conflicting hot exchange. Legacy host membership
// alone cannot transfer a task identity.
func (t *Traffic) ImportLegacyTaskArchive(dir string, expected int64) (int64, error) {
	return t.importArchive(dir, "", expected, true)
}

// insertArchivedRewriteProvenance writes minimal applied rows so RewriteInfo
// and the traffic list's rewritten flag/filter return the exact archived
// provenance without fabricating a rule snapshot or request/response phase.
func insertArchivedRewriteProvenance(tx *sql.Tx, exchangeID string, ruleIDs []int64) error {
	ids := normalizeArchiveRuleIDs(ruleIDs)
	if len(ids) == 0 {
		_, err := tx.Exec(`INSERT INTO exchange_rewrites(exchange_id,seq,phase,rule_id,outcome,reason)
VALUES(?,0,'archived',NULL,'applied','archived')`, exchangeID)
		return err
	}
	for seq, rid := range ids {
		if _, err := tx.Exec(`INSERT INTO exchange_rewrites(exchange_id,seq,phase,rule_id,outcome,reason)
VALUES(?,?,'archived',?,'applied','archived')`, exchangeID, seq, rid); err != nil {
			return err
		}
	}
	return nil
}

func normalizeArchiveRuleIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func uniqueArchiveHosts(hosts []string) []string {
	seen := make(map[string]struct{}, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" {
			continue
		}
		if _, exists := seen[host]; exists {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	sort.Strings(out)
	return out
}
