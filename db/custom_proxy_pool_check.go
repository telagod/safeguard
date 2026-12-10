package db

import (
	"database/sql"
	"strings"
)

// RecordProxyPoolCheck persists the outcome of a live connectivity check for
// proxy pool entry id. On success with a detected egress IP, egress_ip is
// updated; failed checks preserve the last known egress_ip alongside
// last_check_ok=false for diagnostics.
func (d *DB) RecordProxyPoolCheck(id int64, ok bool, egressIP string) (out ProxyPoolEntry, err error) {
	ip := strings.TrimSpace(egressIP)
	err = d.proxyPoolTx(func(tx *sql.Tx) error {
		row := tx.QueryRow(`
UPDATE proxy_pool
   SET last_check_at = now(),
       last_check_ok = $2,
       egress_ip = CASE WHEN $2 AND $3 <> '' THEN $3 ELSE egress_ip END
 WHERE id = $1
RETURNING `+proxyPoolCols, id, ok, ip)
		out, err = scanProxyPoolEntry(row)
		return err
	})
	return out, err
}
