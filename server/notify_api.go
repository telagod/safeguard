package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/notify"
)

// This file is the HTTP API for the notification delivery feature. All routes are
// mounted behind requireAuth (see Handler()), consistent with the other admin APIs.

// notifyChannelDTO is the external representation of a channel.
//
// Config is the **masked** configuration: credential fields are replaced with
// values prefixed by notify.MaskedPrefix. The frontend submitting a masked value
// back unchanged means "this field was not modified", and the server keeps the
// original value in the database accordingly (see notify.MergeConfig).
type notifyChannelDTO struct {
	ID         int64          `json:"id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Enabled    bool           `json:"enabled"`
	Mode       string         `json:"mode"`
	Config     map[string]any `json:"config"`
	Filter     notify.Filter  `json:"filter"`
	RatePerMin int            `json:"rate_per_min"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	// SecretKeys tells the frontend which fields are credentials, so it can render
	// password inputs and a "leave empty to keep unchanged" hint. Declared by the
	// channel itself (notify.Channel.SecretKeys); the frontend hardcodes no
	// channel-specific knowledge.
	PendingCount int64    `json:"pending_count"`
	HeldCount    int64    `json:"held_count"`
	SecretKeys   []string `json:"secret_keys"`
}

// notifyDeliveryDTO is the external representation of a delivery history entry.
type notifyDeliveryDTO struct {
	Unconfirmed    bool       `json:"unconfirmed"`
	ReviewRevision string     `json:"review_revision,omitempty"`
	ReviewDecision string     `json:"review_decision,omitempty"`
	ReviewActor    string     `json:"review_actor,omitempty"`
	ReviewReason   string     `json:"review_reason,omitempty"`
	ReviewedAt     *time.Time `json:"reviewed_at,omitempty"`
	ID             int64      `json:"id"`
	FindingID      int64      `json:"finding_id,string"`
	EventKind      string     `json:"event_kind"`
	ChannelID      int64      `json:"channel_id"`
	ChannelName    string     `json:"channel_name"`
	ChannelKind    string     `json:"channel_kind"`
	Held           bool       `json:"held"`
	State          string     `json:"state"`
	Attempts       int        `json:"attempts"`
	LastError      string     `json:"last_error"`
	BatchID        *int64     `json:"batch_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	SentAt         *time.Time `json:"sent_at,omitempty"`
	NextAttempt    time.Time  `json:"next_attempt_at"`
	// Message title digest, so the history list can show what this delivery is
	// about without expanding it.
	Title    string `json:"title"`
	Severity string `json:"severity"`
}

func toNotifyChannelDTO(ch *db.NotificationChannel) notifyChannelDTO {
	var cfg map[string]any
	if len(ch.Config) > 0 {
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	secrets := []string{}
	if c, ok := notify.Get(ch.Kind); ok {
		secrets = c.SecretKeys()
	}
	return notifyChannelDTO{
		ID:           ch.ID,
		Name:         ch.Name,
		Kind:         ch.Kind,
		Enabled:      ch.IsEnabled(),
		Mode:         ch.Mode,
		Config:       notify.MaskConfig(ch.Kind, cfg),
		Filter:       notify.ParseFilter(ch.Filter),
		RatePerMin:   ch.RatePerMin,
		CreatedAt:    ch.CreatedAt,
		UpdatedAt:    ch.UpdatedAt,
		SecretKeys:   secrets,
		PendingCount: ch.PendingCount,
		HeldCount:    ch.HeldCount,
	}
}

func toNotifyDeliveryDTO(dl *db.NotificationDelivery) notifyDeliveryDTO {
	var revision string
	if dl.Held && dl.ReviewedAt == nil {
		revision = strconv.FormatInt(dl.ClaimVersion, 10)
	}
	return notifyDeliveryDTO{
		Unconfirmed:    dl.Unconfirmed,
		ReviewRevision: revision,
		ReviewDecision: dl.ReviewDecision,
		ReviewActor:    dl.ReviewActor,
		ReviewReason:   dl.ReviewReason,
		ReviewedAt:     dl.ReviewedAt,
		ID:             dl.ID,
		Held:           dl.Held,
		FindingID:      dl.FindingID,
		EventKind:      dl.EventKind,
		ChannelID:      dl.ChannelID,
		ChannelName:    dl.ChannelName,
		ChannelKind:    dl.ChannelKind,
		State:          dl.State,
		Attempts:       dl.Attempts,
		LastError:      dl.LastError,
		BatchID:        dl.BatchID,
		CreatedAt:      dl.CreatedAt,
		SentAt:         dl.SentAt,
		NextAttempt:    dl.NextAttemptAt,
		Severity:       dl.HistorySeverity,
		Title:          dl.HistoryTitle,
	}
}

// notifyMeta returns the static metadata and global settings the notification
// page needs, all in one request, so the frontend does not have to fire three
// requests just to render a dropdown.
func (s *Server) notifyMeta(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	kinds := make([]map[string]any, 0, len(notify.Kinds()))
	for _, k := range notify.Kinds() {
		ch, _ := notify.Get(k)
		kinds = append(kinds, map[string]any{
			"kind":                 k,
			"default_rate_per_min": ch.DefaultRatePerMin(),
			"secret_keys":          ch.SecretKeys(),
		})
	}
	settings, err := pg.NotificationSettings(r.Context())
	if err != nil {
		writeErr(w, 500, "could not read notification settings")
		return
	}
	limits := notificationRenderLimits(settings)
	stats, err := pg.NotificationStatsSnapshot(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"kinds":               kinds,
		"enabled":             settings.Enabled,
		"public_base_url":     settings.BaseURL,
		"digest_interval_min": strconv.Itoa(notificationIntervalMinutes(settings)),
		"summary_max_runes":   limits.SummaryRunes,
		"assets_max_shown":    limits.AssetsShown,
		"settings_revision":   settings.Revision(),
		"defaults": map[string]any{
			"digest_interval_min": notifyDefaultDigestMinutes,
		},
		"stats": stats,
	})
}

func (s *Server) notifyListChannels(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	channels, err := pg.ListNotificationChannels(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := make([]notifyChannelDTO, 0, len(channels))
	for _, ch := range channels {
		out = append(out, toNotifyChannelDTO(ch))
	}
	writeJSON(w, 200, map[string]any{"channels": out})
}

// notifyChannelRequest is the request body for creating/updating a channel.
//
// All business fields are pointers, so that "not sent" can be told apart from
// "sent as zero value": under PATCH semantics, fields that were not sent must
// keep their original values in the database.
type notifyChannelRequest struct {
	Name       *string        `json:"name"`
	Kind       *string        `json:"kind"`
	Enabled    *bool          `json:"enabled"`
	Mode       *string        `json:"mode"`
	Config     map[string]any `json:"config"`
	Filter     *notify.Filter `json:"filter"`
	RatePerMin *int           `json:"rate_per_min"`
}

func decodeNotifyChannelRequest(w http.ResponseWriter, r *http.Request, current *db.NotificationChannel) (*notifyChannelRequest, error) {
	var req notifyChannelRequest
	if current != nil {
		// PATCH applies to nested filters too. Only explicit empty lists
		// may remove an existing task or asset restriction.
		var existing notify.Filter
		dec := json.NewDecoder(bytes.NewReader(current.Filter))
		dec.DisallowUnknownFields()
		if dec.Decode(&existing) == nil && !bytes.Equal(bytes.TrimSpace(current.Filter), []byte("null")) {
			req.Filter = &existing
		}
	}
	if err := decodeScopedRequest(w, r, &req); err != nil {
		return nil, errors.New("invalid notification request or ambiguous filter")
	}
	if req.Filter != nil {
		for _, ids := range [][]int64{req.Filter.TaskIDs, req.Filter.AssetIDs} {
			for _, id := range ids {
				if id <= 0 {
					return nil, errors.New("task and asset ids must be positive")
				}
			}
		}
	}
	return &req, nil
}

func (s *Server) notifyCreateChannel(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	req, err := decodeNotifyChannelRequest(w, r, nil)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Kind == nil || !notify.ValidKind(*req.Kind) {
		writeErr(w, 400, fmt.Sprintf("invalid channel type, available: %s", strings.Join(notify.Kinds(), " / ")))
		return
	}
	name := ""
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
	}
	if name == "" {
		writeErr(w, 400, "channel name is required")
		return
	}
	channel, _ := notify.Get(*req.Kind)
	if err := channel.Validate(req.Config); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ch := &db.NotificationChannel{
		Name:       name,
		Kind:       *req.Kind,
		Enabled:    req.Enabled,
		Mode:       db.NotifyModeRealtime,
		RatePerMin: channel.DefaultRatePerMin(),
	}
	if req.Mode != nil {
		if !db.ValidNotifyMode(*req.Mode) {
			writeErr(w, 400, "invalid delivery mode, available: realtime / digest")
			return
		}
		ch.Mode = *req.Mode
	}
	if req.RatePerMin != nil {
		// Use the explicitly given value as-is — including 0, which means
		// "no rate limit" and is a valid configuration.
		if *req.RatePerMin < 0 || *req.RatePerMin > 2147483647 {
			writeErr(w, 400, "rate limit must be between 0 and 2147483647")
			return
		}
		ch.RatePerMin = *req.RatePerMin
	}
	// Only apply the channel default when the field is absent. The default must be
	// decided here rather than in the db layer: only the request body can
	// distinguish "this field was not sent" from "explicitly sent 0", and the two
	// mean entirely different things (former = use default, latter = no rate
	// limit). If the db layer also treated 0 as unspecified, the no-rate-limit
	// configuration would be unreachable.
	if req.RatePerMin == nil {
		ch.RatePerMin = channel.DefaultRatePerMin()
	}
	if req.Filter != nil {
		// Validate restricted-value filter fields (e.g. min_severity) on write. See
		// notify.Filter.Validate for details: a typo in the threshold would
		// silently disable the filter into delivering everything, so it must be
		// blocked at the entry point.
		if err := req.Filter.Validate(); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		raw, _ := json.Marshal(req.Filter)
		ch.Filter = raw
	}
	rawCfg, _ := json.Marshal(req.Config)
	ch.Config = rawCfg

	id, err := pg.SaveNotificationChannel(r.Context(), ch)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"id": id})
}

func (s *Server) notifyUpdateChannel(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid channel id")
		return
	}
	current, err := pg.NotificationChannelByID(r.Context(), id)
	if err != nil {
		notifyChannelLookupErr(w, err)
		return
	}
	if !reviewedTimestamp(w, r, current.UpdatedAt) {
		return
	}
	req, err := decodeNotifyChannelRequest(w, r, current)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}

	// kind may be changed, but changing the type means the whole set of credential
	// fields is replaced and cannot be merged with the old config.
	kind := current.Kind
	if req.Kind != nil {
		if !notify.ValidKind(*req.Kind) {
			writeErr(w, 400, fmt.Sprintf("invalid channel type, available: %s", strings.Join(notify.Kinds(), " / ")))
			return
		}
		kind = *req.Kind
	}
	channel, _ := notify.Get(kind)

	var stored map[string]any
	if kind == current.Kind {
		if len(current.Config) > 0 {
			_ = json.Unmarshal(current.Config, &stored)
		}
	}
	if stored == nil {
		stored = map[string]any{}
	}
	// Use PrepareConfigUpdate rather than bare MergeConfig: when the destination address
	// changes, the operator must re-affirm the credential fields, otherwise
	// "change the address only, keep the credentials" would send the real
	// credentials from the database to the new address.
	merged, err := notify.PrepareConfigUpdate(kind, stored, req.Config)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := channel.Validate(merged); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rawCfg, _ := json.Marshal(merged)

	ch := &db.NotificationChannel{
		ID:         id,
		UpdatedAt:  current.UpdatedAt,
		Name:       current.Name,
		Kind:       kind,
		Enabled:    current.Enabled,
		Mode:       current.Mode,
		Config:     rawCfg,
		Filter:     current.Filter,
		RatePerMin: current.RatePerMin,
	}
	if req.Name != nil {
		if ch.Name = strings.TrimSpace(*req.Name); ch.Name == "" {
			writeErr(w, 400, "channel name must not be empty")
			return
		}
	}
	if req.Enabled != nil {
		ch.Enabled = req.Enabled
	}
	if req.Mode != nil {
		if !db.ValidNotifyMode(*req.Mode) {
			writeErr(w, 400, "invalid delivery mode, available: realtime / digest")
			return
		}
		ch.Mode = *req.Mode
	}
	if req.RatePerMin != nil {
		if *req.RatePerMin < 0 || *req.RatePerMin > 2147483647 {
			writeErr(w, 400, "rate limit must be between 0 and 2147483647")
			return
		}
		ch.RatePerMin = *req.RatePerMin
	}
	if req.Filter != nil {
		if err := req.Filter.Validate(); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		raw, _ := json.Marshal(req.Filter)
		ch.Filter = raw
	}

	// Saving changes and holding incompatible deliveries is atomic.
	if _, err := pg.SaveNotificationChannel(r.Context(), ch); err != nil {
		notifyReviewedChannelErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id})
}

func reviewedNotifyChannel(w http.ResponseWriter, r *http.Request, pg *db.DB) (int64, time.Time, bool) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid channel id")
		return 0, time.Time{}, false
	}
	version, err := pg.NotificationChannelVersion(r.Context(), id)
	if err != nil {
		notifyChannelLookupErr(w, err)
		return 0, time.Time{}, false
	}
	return id, version, reviewedTimestamp(w, r, version)
}

func (s *Server) notifyDeleteChannel(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, version, ok := reviewedNotifyChannel(w, r, pg)
	if !ok {
		return
	}
	if err := pg.DeleteNotificationChannel(r.Context(), id, version); err != nil {
		notifyReviewedChannelErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// notifyTestChannel sends synchronously to the reviewed configuration. Only
// the locked snapshot may reach the transport. Tests never enter the queue.
func (s *Server) notifyTestChannel(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, version, ok := reviewedNotifyChannel(w, r, pg)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), notifySendTimeout)
	defer cancel()
	start := time.Now()
	status := http.StatusBadRequest
	var testErr error
	err := pg.WithNotificationTestChannel(ctx, id, version, func(ch *db.NotificationChannel, settings db.NotificationSettings) {
		msg := notifyTestMessage(trimTrailingSlash(settings.BaseURL))
		limits := notificationRenderLimits(settings)
		msg.Limits = &limits
		channel, ok := notify.Get(ch.Kind)
		if !ok {
			testErr = fmt.Errorf("channel type %q is not registered", ch.Kind)
			return
		}
		var cfg map[string]any
		if json.Unmarshal(ch.Config, &cfg) != nil {
			testErr = errors.New("invalid channel configuration")
			return
		}
		if testErr = channel.Validate(cfg); testErr != nil {
			return
		}
		status = http.StatusBadGateway
		if testErr = ctx.Err(); testErr != nil {
			return
		}
		var delivered int
		delivered, testErr = channel.Send(ctx, cfg, msg)
		if testErr == nil && delivered != 1 {
			testErr = errors.New("test delivery could not be confirmed")
		}
	})
	if err != nil {
		notifyReviewedChannelErr(w, err)
		return
	}
	if testErr != nil {
		writeErr(w, status, testErr.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":         true,
		"latency_ms": time.Since(start).Milliseconds(),
	})
}

// notifyTestMessage builds the test message. Its content is deliberately
// recognizable as a test at a glance: recipients should not mistake it for a
// real weakness.
func notifyTestMessage(baseURL string) notify.Message {
	return notify.Message{
		Items: []notify.Item{{
			FindingID: 0,
			Name:      "Test message · channel configuration OK",
			VulnClass: "Connectivity test",
			Severity:  "low",
			Summary:   "This is a test message for an SAFEGUARD notification channel; receiving it means the channel is configured correctly.",
			Assets:    []string{"safeguard.example.com"},
			DetailURL: baseURL,
		}},
		HomeURL: baseURL,
	}
}

func (s *Server) notifyListDeliveries(w http.ResponseWriter, r *http.Request) {
	q, page, pageSize, ok := historyQuery(r, 1, "page_size", "pending_review", "state", "event_kind", "channel_id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid delivery filters or page (page starts at 1, page_size is 1 to 200)")
		return
	}
	if q.Has("pending_review") && q.Get("pending_review") != "true" && q.Get("pending_review") != "false" {
		writeErr(w, http.StatusBadRequest, "pending_review must be true or false")
		return
	}
	f := db.NotificationDeliveryFilter{PendingReview: q.Get("pending_review") == "true", State: q.Get("state"), EventKind: q.Get("event_kind")}
	if q.Has("channel_id") {
		id, err := strconv.ParseUint(q.Get("channel_id"), 10, 63)
		if err != nil || id == 0 {
			writeErr(w, http.StatusBadRequest, "channel_id must be a positive integer")
			return
		}
		f.ChannelID = int64(id)
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	items, total, err := pg.ListNotificationDeliveries(r.Context(), f, page, pageSize)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := make([]notifyDeliveryDTO, 0, len(items))
	for _, dl := range items {
		out = append(out, toNotifyDeliveryDTO(dl))
	}
	writeJSON(w, 200, map[string]any{"deliveries": out, "total": total, "page": page, "page_size": pageSize})
}

func (s *Server) notifyRetryDelivery(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid delivery id")
		return
	}
	if err := pg.RetryNotificationDelivery(r.Context(), id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// A channel that disappeared after the caller's initial review has also
// failed If-Match. Keep 404 for resources missing on the initial lookup.
func notifyReviewedChannelErr(w http.ResponseWriter, err error) {
	if errors.Is(err, db.ErrNotificationChannelChanged) || errors.Is(err, db.ErrNotificationChannelNotFound) {
		writeErr(w, http.StatusPreconditionFailed, db.ErrNotificationChannelChanged.Error())
		return
	}
	notifyChannelLookupErr(w, err)
}

func notifyChannelLookupErr(w http.ResponseWriter, err error) {
	if errors.Is(err, db.ErrNotificationChannelNotFound) {
		writeErr(w, 404, "notification channel does not exist")
		return
	}
	if errors.Is(err, db.ErrNotificationReviewRequired) || errors.Is(err, db.ErrNotificationChannelBusy) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeErr(w, 500, err.Error())
}

func (s *Server) notifyReviewDelivery(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "invalid delivery id")
		return
	}
	version, ok := reviewedVersion(w, r, 0)
	if !ok {
		return
	}
	var input struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || strings.TrimSpace(input.Reason) == "" || len(input.Reason) > 2000 || (input.Decision != "closed" && input.Decision != "received") {
		writeErr(w, 400, "specify closed or received and a review reason up to 2000 bytes")
		return
	}
	actor := s.approvalActor(r)
	if actor.Subject == "" {
		writeErr(w, 403, "review requires a signed-in administrator")
		return
	}
	err := pg.ReviewNotificationDelivery(r.Context(), id, version, input.Decision, input.Reason, actor.Subject)
	if errors.Is(err, db.ErrNotificationReviewChanged) {
		writeErr(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	if err != nil {
		writeErr(w, 500, "could not save delivery review")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
