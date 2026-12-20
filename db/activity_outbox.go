package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
)

// activityOutboxMaxAttempts is how many times a row may fail AppendActivity
// before it is dropped. One stuck row must not sit at the head of the queue
// and keep every later row from being replayed.
const activityOutboxMaxAttempts = 5

// activityOutboxPayload is Activity plus Detail. Activity.Detail is omitted
// from ordinary JSON (the list payload stays small); the outbox has to keep it
// so a replayed row is the same step that failed to store.
type activityOutboxPayload struct {
	Activity
	Detail string `json:"detail,omitempty"`
}

func marshalActivity(a Activity) ([]byte, error) {
	return json.Marshal(activityOutboxPayload{Activity: a, Detail: a.Detail})
}

func unmarshalActivity(raw []byte) (Activity, error) {
	var payload activityOutboxPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Activity{}, err
	}
	a := payload.Activity
	a.Detail = payload.Detail
	return a, nil
}

// EnqueueActivity keeps one activity that AppendActivity could not store.
func (s *ExplorationStore) EnqueueActivity(a Activity, cause string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("activity outbox: no store")
	}
	raw, err := marshalActivity(a)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO activity_outbox (exploration_id, payload, last_error) VALUES ($1, $2::jsonb, $3)`, s.expID, string(raw), cause)
	return err
}

// FlushActivityOutbox inserts queued activities in order and deletes each row
// that lands. The insert and the delete commit together, so a crash cannot
// leave the activity stored and the outbox row still queued. A row that still
// cannot be inserted stays, with its attempt count increased, and the flush
// continues with the next row. After activityOutboxMaxAttempts the row is
// dropped and logged. A payload that cannot be decoded is discarded.
func (s *ExplorationStore) FlushActivityOutbox() (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("activity outbox: no store")
	}
	rows, err := s.db.Query(`SELECT id, attempts FROM activity_outbox WHERE exploration_id=$1 ORDER BY id`, s.expID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type item struct {
		id       int64
		attempts int
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.attempts); err != nil {
			return 0, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	stored := 0
	for _, it := range items {
		tx, err := s.db.beginDispatchTx(context.Background())
		if err != nil {
			return stored, err
		}
		// Another flush may have consumed or advanced the same item after
		// the initial list. Only the transaction that took this exact row
		// may append it. A failed append rolls the deletion back.
		var payload []byte
		err = tx.QueryRow(`DELETE FROM activity_outbox
			WHERE id=$1 AND exploration_id=$2 AND attempts=$3 RETURNING payload`, it.id, s.expID, it.attempts).Scan(&payload)
		if err != nil {
			_ = tx.Rollback()
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return stored, err
		}
		a, err := unmarshalActivity(payload)
		if err != nil {
			if commitErr := tx.Commit(); commitErr != nil {
				return stored, commitErr
			}
			continue
		}
		if _, err := s.appendActivity(tx, a); err != nil {
			_ = tx.Rollback()
			next := it.attempts + 1
			if next >= activityOutboxMaxAttempts {
				res, delErr := s.db.execDispatch(`DELETE FROM activity_outbox WHERE id=$1 AND exploration_id=$2 AND attempts=$3`, it.id, s.expID, it.attempts)
				if delErr != nil {
					return stored, delErr
				}
				if n, _ := res.RowsAffected(); n > 0 {
					slog.Error("[activity] outbox entry dropped", "outbox_id", it.id, "exploration_id", s.expID, "attempts", next, "err", err)
				}
				continue
			}
			if _, updErr := s.db.execDispatch(`UPDATE activity_outbox SET attempts=attempts+1, last_error=$4
				WHERE id=$1 AND exploration_id=$2 AND attempts=$3`, it.id, s.expID, it.attempts, err.Error()); updErr != nil {
				return stored, updErr
			}
			continue
		}
		if err := tx.Commit(); err != nil {
			return stored, err
		}
		stored++
	}
	return stored, nil
}
