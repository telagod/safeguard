package server

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/db"
)

// One validation pass precedes every setting write, including a master
// switch change accompanying stricter disclosure limits.
type notifySettingsPatch struct {
	NotifyEnabled         *bool   `json:"notify_enabled"`
	NotifyBaseURL         *string `json:"notify_public_base_url"`
	NotifyDigestMins      *int    `json:"notify_digest_interval_min"`
	NotifySummaryMaxRunes *int    `json:"notify_summary_max_runes"`
	NotifyAssetsMaxShown  *int    `json:"notify_assets_max_shown"`
	NotifyRevision        *string `json:"notify_revision"`
}

func (p notifySettingsPatch) values() (map[string]string, error) {
	updates := make(map[string]string, 5)
	if p.NotifyEnabled != nil {
		updates[db.NotifyEnabledKey] = strconv.FormatBool(*p.NotifyEnabled)
	}
	if p.NotifyBaseURL != nil {
		raw := strings.TrimSpace(*p.NotifyBaseURL)
		base := trimTrailingSlash(raw)
		if raw != "" {
			u, err := url.Parse(base)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(base, "?# \t\r\n\\") {
				return nil, errors.New("backlink base URL must be an HTTP(S) address without user info, query or fragment")
			}
		}
		updates[db.NotifyBaseURLKey] = base
	}
	if v := p.NotifyDigestMins; v != nil {
		if *v < 1 || *v > 1440 {
			return nil, errors.New("digest interval must be between 1 and 1440 minutes")
		}
		updates[db.NotifyDigestKey] = strconv.Itoa(*v)
	}
	if v := p.NotifySummaryMaxRunes; v != nil {
		if *v < 0 || *v > notifySummaryMaxRunesCap {
			return nil, fmt.Errorf("summary limit must be between 0 and %d characters (0 = no truncation)", notifySummaryMaxRunesCap)
		}
		updates[db.NotifySummaryKey] = strconv.Itoa(*v)
	}
	if v := p.NotifyAssetsMaxShown; v != nil {
		if *v < 0 || *v > notifyAssetsMaxShownCap {
			return nil, fmt.Errorf("asset limit must be between 0 and %d (0 = no truncation)", notifyAssetsMaxShownCap)
		}
		updates[db.NotifyAssetsKey] = strconv.Itoa(*v)
	}
	return updates, nil
}
