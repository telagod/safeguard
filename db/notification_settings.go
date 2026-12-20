package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
)

// NotificationSettings is the complete set of global inputs to a notification.
// Compare the content actually reviewed or rendered. An absent master switch is
// semantically on, even before its lock row has been materialized.
type NotificationSettings struct {
	Enabled                                           bool
	BaseURL, DigestMinutes, SummaryRunes, AssetsShown string
}

func (v NotificationSettings) Revision() string {
	data, _ := json.Marshal(v) // booleans and strings only
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

var ErrNotificationSettingsChanged = errors.New("notification settings changed")

const (
	NotifyEnabledKey = "notify_enabled"
	NotifyBaseURLKey = "notify_public_base_url"
	NotifyDigestKey  = "notify_digest_interval_min"
	NotifySummaryKey = "notify_summary_max_runes"
	NotifyAssetsKey  = "notify_assets_max_shown"
)

var notificationSettingKeys = []string{NotifyEnabledKey, NotifyBaseURLKey, NotifyDigestKey, NotifySummaryKey, NotifyAssetsKey}

func (d *DB) NotificationSettings(ctx context.Context) (NotificationSettings, error) {
	return readNotificationSettings(ctx, d)
}

func readNotificationSettings(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (NotificationSettings, error) {
	rows, err := q.QueryContext(ctx, `SELECT key,value FROM settings WHERE key=ANY($1::text[])`, notificationSettingKeys)
	if err != nil {
		return NotificationSettings{}, err
	}
	defer rows.Close()
	cfg := NotificationSettings{Enabled: true}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return NotificationSettings{}, err
		}
		switch k {
		case NotifyEnabledKey:
			cfg.Enabled = v == "true" || v == "1"
		case NotifyBaseURLKey:
			cfg.BaseURL = v
		case NotifyDigestKey:
			cfg.DigestMinutes = v
		case NotifySummaryKey:
			cfg.SummaryRunes = v
		case NotifyAssetsKey:
			cfg.AssetsShown = v
		}
	}
	return cfg, rows.Err()
}

// All application writes to this group serialize on the same row as delivery.
// Read the settings in a separate statement AFTER obtaining the lock, so the
// snapshot includes any update for which the lock had to wait.
func lockedNotificationSettings(ctx context.Context, tx *sql.Tx, write bool) (NotificationSettings, error) {
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES('notify_enabled','true') ON CONFLICT (key) DO NOTHING`); err != nil {
		return NotificationSettings{}, err
	}
	lock := " FOR SHARE"
	if write {
		lock = " FOR UPDATE"
	}
	var present bool
	if err := tx.QueryRowContext(ctx, `SELECT true FROM settings WHERE key='notify_enabled'`+lock).Scan(&present); err != nil {
		return NotificationSettings{}, err
	}
	return readNotificationSettings(ctx, tx)
}

// UpdateNotificationSettings takes only validated, non-secret notification
// fields. An older settings client can still send an unversioned partial edit.
func (d *DB) UpdateNotificationSettings(ctx context.Context, revision *string, patch map[string]string) error {
	if len(patch) == 0 {
		return nil
	}
	var keys, values []string
	for _, key := range notificationSettingKeys {
		if v, ok := patch[key]; ok {
			keys = append(keys, key)
			values = append(values, v)
		}
	}
	if len(keys) != len(patch) {
		return errors.New("unexpected notification setting")
	}
	tx, err := d.beginDispatchTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := lockedNotificationSettings(ctx, tx, true)
	if err != nil {
		return err
	}
	if revision != nil && (*revision == "" || *revision != current.Revision()) {
		return ErrNotificationSettingsChanged
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value)
 SELECT k,v FROM unnest($1::text[], $2::text[]) AS change(k,v)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=clock_timestamp()
 WHERE settings.value IS DISTINCT FROM excluded.value`, keys, values); err != nil {
		return err
	}
	err = tx.Commit()
	if !slices.Contains(keys, NotifyEnabledKey) {
		keys = append(keys, NotifyEnabledKey)
	}
	d.invalidateSettingCache(keys...)
	return err
}
