package store

import (
	"context"
	"fmt"
	"time"
)

// Activity is an observable autonomous action/decision performed by a Bot or run.
type Activity struct {
	ID        string    `json:"id"`
	BotID     string    `json:"bot_id"`
	BotName   string    `json:"bot_name"`
	Kind      string    `json:"kind"`
	Summary   string    `json:"summary"`
	Detail    string    `json:"detail"`
	RunID     string    `json:"run_id,omitempty"`
	ItemID    string    `json:"item_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// InsertActivity appends an activity row and fills CreatedAt from the DB.
func (s *Store) InsertActivity(ctx context.Context, a *Activity) error {
	if a.ID == "" {
		a.ID = "act_" + newHexID()
	}
	if a.Detail == "" {
		a.Detail = "{}"
	}
	return s.pool.QueryRow(ctx, `INSERT INTO v2_activities (id, bot_id, bot_name, kind, summary, detail, run_id, item_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING created_at`,
		a.ID, a.BotID, a.BotName, a.Kind, a.Summary, a.Detail, a.RunID, a.ItemID).Scan(&a.CreatedAt)
}

// ListActivities lists recent activities (optionally filtered by botID or kind).
func (s *Store) ListActivities(ctx context.Context, botID, kind string, limit int) ([]*Activity, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT id, bot_id, bot_name, kind, summary, detail, run_id, item_id, created_at
		FROM v2_activities WHERE ($1 = '' OR bot_id = $1) AND ($2 = '' OR kind = $2)
		ORDER BY created_at DESC LIMIT $3`, botID, kind, limit)
	if err != nil {
		return nil, fmt.Errorf("list activities: %w", err)
	}
	defer rows.Close()
	out := []*Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.BotID, &a.BotName, &a.Kind, &a.Summary, &a.Detail, &a.RunID, &a.ItemID, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}
