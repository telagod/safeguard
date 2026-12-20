package db

import (
	"context"
	"database/sql"
	"errors"
	"maps"
)

const (
	DispatchEnabledKey   = "task_concurrency_enabled"
	DispatchLimitKey     = "task_concurrency_limit"
	DispatchWorkersKey   = "workers"
	DispatchModeKey      = "worker_scale_mode"
	DispatchMinKey       = "worker_auto_min"
	DispatchMaxKey       = "worker_auto_max"
	DispatchCPUKey       = "worker_auto_cpu_high"
	DispatchMemKey       = "worker_auto_mem_high"
	dispatchFormatKey    = "dispatch_settings_version"
	dispatchSettingsLock = 82
)

var dispatchSettingKeys = []string{
	DispatchEnabledKey, DispatchLimitKey, DispatchWorkersKey, DispatchModeKey,
	DispatchMinKey, DispatchMaxKey, DispatchCPUKey, DispatchMemKey, dispatchFormatKey,
}

// DispatchSettings reads the entire policy in a single statement snapshot.
// Legacy installs can have unset groups. After the first atomic save, a
// missing value is an incomplete policy and must not acquire a default.
func (d *DB) DispatchSettings(ctx context.Context) (values map[string]string, legacy bool, err error) {
	return readDispatchSettings(ctx, d)
}

func readDispatchSettings(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (map[string]string, bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT key,value FROM settings WHERE key=ANY($1::text[])`, dispatchSettingKeys)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	values := make(map[string]string, len(dispatchSettingKeys))
	legacy := true
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, false, err
		}
		if key == dispatchFormatKey {
			if value != "1" {
				return nil, false, errors.New("unsupported dispatch settings format")
			}
			legacy = false
			continue
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return values, legacy, nil
}

// UpdateDispatchSettings serializes even a first save into an empty table.
// The callback validates and merges into a private map without DB access.
// Obtain the epoch lock first, and get a fresh snapshot after the group
// lock. A stale owner or a revision mismatch cannot change any row.
func (d *DB) UpdateDispatchSettings(ctx context.Context, merge func(values map[string]string, legacy bool) error) error {
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1::integer,$2::integer)`, dispatchClass, dispatchSettingsLock); err != nil {
		return err
	}
	current, legacy, err := readDispatchSettings(ctx, tx)
	if err != nil {
		return err
	}
	next := maps.Clone(current)
	if err := merge(next, legacy); err != nil {
		return err
	}
	if !legacy {
		current[dispatchFormatKey] = "1"
	}
	next[dispatchFormatKey] = "1"
	if len(next) != len(dispatchSettingKeys) {
		return errors.New("unexpected dispatch settings")
	}
	var keys, values []string
	for _, key := range dispatchSettingKeys {
		value, ok := next[key]
		if !ok {
			return errors.New("missing dispatch setting")
		}
		if old, exists := current[key]; !exists || value != old {
			keys, values = append(keys, key), append(values, value)
		}
	}
	if len(keys) > 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value)
 SELECT k,v FROM unnest($1::text[], $2::text[]) AS change(k,v)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=clock_timestamp()
 WHERE settings.value IS DISTINCT FROM excluded.value`, keys, values); err != nil {
			return err
		}
		// A lost commit response can still mean the transaction succeeded.
		defer d.invalidateSettingCache(keys...)
	}
	return tx.Commit()
}
