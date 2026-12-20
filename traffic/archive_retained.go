package traffic

import (
	"errors"
	"fmt"
	"strings"
)

// A complete hot row wins over the old package, including any edits made
// since export. A bare index entry or an unregistered body is not durable.
// Examine metadata only. Stream lengths may describe messages rather than
// the inline HTTP payload, so they do not imply an HTTP body in that case.
func (r *archiveImport) verifyRetainedExchange(item *importExchange) error {
	var owner, path string
	var body, missingBody, external, messages, rewrites bool
	err := r.tx.QueryRow(`SELECT e.task_id,e.ts,e.path,b.id IS NOT NULL,
		(e.req_len>0 AND coalesce(length(b.req_body),0)=0 AND coalesce(b.req_blob,'')='')
		OR (e.resp_len>0 AND coalesce(length(b.resp_body),0)=0 AND coalesce(b.resp_blob,'')=''),
		b.req_blob IS NOT NULL OR b.resp_blob IS NOT NULL,
		EXISTS(SELECT 1 FROM stream_messages WHERE exchange_id=e.id),
		EXISTS(SELECT 1 FROM exchange_rewrites WHERE exchange_id=e.id)
		FROM exchanges e LEFT JOIN exchange_bodies b ON b.id=e.id WHERE e.id=?`, item.ID).
		Scan(&owner, &item.retainedAt, &path, &body, &missingBody, &external, &messages, &rewrites)
	if err != nil {
		return err
	}
	if owner != r.owner {
		return fmt.Errorf("traffic exchange %s has a different owner", item.ID)
	}
	if !body || path != "" || (missingBody && !messages) || r.store.activeStreams[item.ID] > 0 {
		return fmt.Errorf("traffic exchange %s has incomplete or pending live data, retain archive", item.ID)
	}
	if !external && !messages && !rewrites {
		return nil
	}

	// Derive hashes from the live body and child rows, not from the archive
	// or the GC index. A different exchange sharing a hash cannot supply this
	// exchange's missing reference when it is later deleted.
	rows, err := r.tx.Query(`WITH bodies(hash) AS (
		SELECT req_blob FROM exchange_bodies WHERE id=?1
		UNION ALL SELECT resp_blob FROM exchange_bodies WHERE id=?1
		UNION ALL SELECT payload_blob FROM stream_messages WHERE exchange_id=?1
		UNION ALL SELECT after_blob FROM exchange_rewrites WHERE exchange_id=?1
	) SELECT hash,EXISTS(SELECT 1 FROM blob_refs b WHERE b.hash=bodies.hash AND b.exchange_id=?1)
		FROM bodies WHERE hash IS NOT NULL AND hash<>''`, item.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var digest string
		var registered bool
		if err := rows.Scan(&digest, &registered); err != nil {
			return err
		}
		if !registered || !blobHashRe.MatchString(digest) {
			return fmt.Errorf("traffic exchange %s has an unverified live body reference, retain archive", item.ID)
		}
		if r.retained == nil {
			r.retained = make(map[string]struct{})
		}
		r.retained[digest] = struct{}{}
	}
	return errors.Join(rows.Err(), rows.Close())
}

func (r *archiveImport) checkRetainedDetails(item *importExchange, table string, seqs []any) error {
	if table != "stream_messages" && table != "exchange_rewrites" {
		return errors.New("unknown archived traffic detail")
	}
	params := "?" + strings.Repeat(",?", len(seqs)-1)
	var count int
	err := r.tx.QueryRow(`SELECT count(*) FROM `+table+` WHERE seq IN (`+params+`) AND exchange_id=?`, append(seqs, item.ID)...).Scan(&count)
	if err == nil && count != len(seqs) {
		item.missingDetails = true
	}
	return err
}
