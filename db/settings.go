package db

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strconv"
)

// Settings is a tiny key-value store for global app config the UI toggles at
// runtime (e.g. traffic_capture). Missing keys fall back to caller defaults.

// GetSetting returns the stored value and ok=false when the key is unset. A
// secret setting (secretSettingKeys) is decrypted.
func (d *DB) GetSetting(key string) (value string, ok bool, err error) {
	err = d.QueryRow(`SELECT value FROM settings WHERE key=$1`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if c, secret := secretSetting(key); secret {
		if value, err = openSecret(c, value); err != nil {
			return "", false, err
		}
	}
	return value, true, nil
}

// sealSetting encrypts the value of a secret setting; other values pass as is.
func sealSetting(key, value string) (string, error) {
	if c, secret := secretSetting(key); secret {
		return sealSecret(c, value)
	}
	return value, nil
}

// SetSetting upserts a setting value.
func (d *DB) SetSetting(key, value string) error {
	value, err := sealSetting(key, value)
	if err != nil {
		return err
	}
	_, err = d.Exec(`
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, value)
	// A lost response can follow a committed write.
	d.invalidateSettingCache(key)
	return err
}

// InsertSettingIfAbsent writes only when the key does not exist yet; an existing key is
// kept as-is and inserted=false is returned.
// For keys like auth.password_hash that "may only be set on first run": the judgment rests
// on the database primary-key constraint. A caller doing GetSetting-then-write is just a
// fast-fail path — on a read error or a concurrent race, the existing value will not be
// silently overwritten by ON CONFLICT DO UPDATE.
func (d *DB) InsertSettingIfAbsent(key, value string) (inserted bool, err error) {
	if value, err = sealSetting(key, value); err != nil {
		return false, err
	}
	res, err := d.Exec(`
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO NOTHING`, key, value)
	d.invalidateSettingCache(key)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RotatePassword stores hash and increments the monotonic version in one
// transaction. A failure leaves both rows unchanged. The returned version is
// the value new sessions must carry. When revokeUser is set, every session of
// that user is revoked in the same transaction.
func (d *DB) RotatePassword(hashKey, hash, versionKey, revokeUser string) (int64, error) {
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	sealed, err := sealSetting(hashKey, hash)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, hashKey, sealed); err != nil {
		return 0, err
	}
	var raw string
	if err := tx.QueryRow(`
INSERT INTO settings(key, value) VALUES ($1, '1')
ON CONFLICT (key) DO UPDATE
SET value = (settings.value::bigint + 1)::text, updated_at = now()
RETURNING value`, versionKey).Scan(&raw); err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, err
	}
	if err := revokeSessionsOf(tx, revokeUser); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	d.invalidateSettingCache(hashKey, versionKey)
	return n, nil
}

// InsertPassword writes the hash only when that key is absent, and in the same
// transaction sets the version to 1, or to the stored version plus one when a
// version row is left from an earlier password (its hash was removed, for
// example by hand to run the first-time setup again). The version never goes
// back, so a token bound to an earlier password, which may have no session
// row to revoke, is not accepted again. inserted is false when the hash
// already exists; the version row is then left as it was. When revokeUser is
// set and the hash is written, every session of that user is revoked in the
// same transaction.
func (d *DB) InsertPassword(hashKey, hash, versionKey, revokeUser string) (version int64, inserted bool, err error) {
	tx, err := d.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	sealed, err := sealSetting(hashKey, hash)
	if err != nil {
		return 0, false, err
	}
	res, err := tx.Exec(`
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO NOTHING`, hashKey, sealed)
	if err != nil {
		return 0, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if n == 0 {
		return 0, false, nil
	}
	var raw string
	if err := tx.QueryRow(`
INSERT INTO settings(key, value) VALUES ($1, '1')
ON CONFLICT (key) DO UPDATE
SET value = (settings.value::bigint + 1)::text, updated_at = now()
RETURNING value`, versionKey).Scan(&raw); err != nil {
		return 0, false, err
	}
	version, err = strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false, err
	}
	if err := revokeSessionsOf(tx, revokeUser); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	d.invalidateSettingCache(hashKey, versionKey)
	return version, true, nil
}

// revokeSessionsOf revokes every active session of username (any letter
// case) inside tx. An empty username revokes nothing.
func revokeSessionsOf(tx *sql.Tx, username string) error {
	if username == "" {
		return nil
	}
	if _, err := tx.Exec(`UPDATE user_sessions SET revoked_at=now()
WHERE revoked_at IS NULL AND user_id IN (SELECT id FROM users WHERE lower(username)=lower($1))`, username); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	return nil
}

// GetBool returns the boolean setting, or def when unset/unparseable.
func (d *DB) GetBool(key string, def bool) bool {
	v, ok, err := d.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	return v == "true" || v == "1"
}

// SetBool stores a boolean setting as "true"/"false".
func (d *DB) SetBool(key string, val bool) error {
	if val {
		return d.SetSetting(key, "true")
	}
	return d.SetSetting(key, "false")
}

// SettingsSnapshot reads just the requested keys from one PostgreSQL
// statement snapshot. An absent key is distinct from a failed read.
func (d *DB) SettingsSnapshot(ctx context.Context, keys ...string) (map[string]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT key,value FROM settings WHERE key=ANY($1::text[])`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make(map[string]string, len(keys))
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		if c, secret := secretSetting(key); secret {
			if value, err = openSecret(c, value); err != nil {
				return nil, err
			}
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// SetSettingsAtomic is the single-statement equivalent of SetSetting for
// policy fields that must become visible together. Consistent lock order
// also serializes concurrent saves that touch overlapping keys.
func (d *DB) SetSettingsAtomic(ctx context.Context, changes map[string]string) error {
	if len(changes) == 0 {
		return nil
	}
	keys := slices.Sorted(maps.Keys(changes))
	values := make([]string, len(keys))
	for idx, key := range keys {
		value, err := sealSetting(key, changes[key])
		if err != nil {
			return err
		}
		values[idx] = value
	}
	_, err := d.ExecContext(ctx, `INSERT INTO settings(key,value)
 SELECT k,v FROM unnest($1::text[], $2::text[]) AS change(k,v) ORDER BY k
 ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=now()
 WHERE settings.value IS DISTINCT FROM excluded.value`, keys, values)
	// A lost response can follow a committed write.
	d.invalidateSettingCache(keys...)
	return err
}
