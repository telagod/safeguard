package traffic

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

// CoverageCitations reads only index keys. A foreign ID is indistinguishable
// from a missing ID. Never infer ownership from a store with no attribution.
func (t *Traffic) CoverageCitations(ctx context.Context, taskID int64, ids []string) (map[string]bool, error) {
	if t == nil || t.db == nil || taskID <= 0 {
		return nil, errors.New("coverage capture index unavailable")
	}
	found := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return found, nil
	}
	tx, err := t.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	owner := strconv.FormatInt(taskID, 10)
	for len(ids) > 0 {
		n := min(len(ids), 500)
		args := make([]any, n+1)
		args[0] = owner
		for i, id := range ids[:n] {
			args[i+1] = id
		}
		ids = ids[n:]
		rows, err := tx.QueryContext(ctx, `SELECT id,COALESCE(task_id,'') FROM exchanges
 WHERE (task_id=? OR task_id IN ('','0') OR task_id IS NULL)
 AND id IN (?`+strings.Repeat(",?", n-1)+")", args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, task string
			if err := rows.Scan(&id, &task); err != nil {
				rows.Close()
				return nil, err
			}
			found[id] = task == owner
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return found, nil
}
