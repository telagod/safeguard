// Package notify sends run notifications (run finished, new verified loot)
// through the zero-dependency notify channel adapters (DingTalk, Feishu, WeCom,
// generic webhook, Telegram, email, Slack). Channel configs are encrypted at
// rest; the API returns masked secrets.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/notify"
)

// Store is the persistence interface.
type Store interface {
	InsertNotifyChannel(ctx context.Context, ch *store.NotifyChannel) error
	ListNotifyChannels(ctx context.Context) ([]*store.NotifyChannel, error)
	GetNotifyChannel(ctx context.Context, id int64) (*store.NotifyChannel, error)
	UpdateNotifyChannel(ctx context.Context, ch *store.NotifyChannel) error
	DeleteNotifyChannel(ctx context.Context, id int64) error
	InsertNotifyDelivery(ctx context.Context, d *store.NotifyDelivery) error
	ListNotifyDeliveries(ctx context.Context, channelID int64, limit int) ([]store.NotifyDelivery, error)
	NotifyStatsNow(ctx context.Context) (store.NotifyStats, error)
}

// Filter limits which events a channel receives.
type Filter struct {
	Events     []string `json:"events,omitempty"`      // run_done | loot_verified; empty = both
	MinVerdict string   `json:"min_verdict,omitempty"` // reserved
}

// Input is the API payload for creating/updating a channel.
type Input struct {
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Config     map[string]any `json:"config"`
	Mode       string         `json:"mode"` // realtime | digest
	Enabled    bool           `json:"enabled"`
	RatePerMin int            `json:"rate_per_min"`
	Filter     Filter         `json:"filter"`
}

// View is the API view of a channel (secret fields masked).
type View struct {
	ID         int64          `json:"id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Config     map[string]any `json:"config"`
	Mode       string         `json:"mode"`
	Enabled    bool           `json:"enabled"`
	RatePerMin int            `json:"rate_per_min"`
	Filter     Filter         `json:"filter"`
	Revision   string         `json:"revision"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

// KindMeta describes one channel kind for the settings UI.
type KindMeta struct {
	Kind              string   `json:"kind"`
	Label             string   `json:"label"`
	SecretKeys        []string `json:"secret_keys"`
	DestinationKeys   []string `json:"destination_keys"`
	DefaultRatePerMin int      `json:"default_rate_per_min"`
}

// Service manages channels and sends notifications.
type Service struct {
	st  Store
	box *models.SecretBox
	// configured returns settings + a delivery callback; injected by server.
	enabled func() bool
	baseURL func() string

	mu sync.Mutex
}

// New builds a Service.
func New(st Store, box *models.SecretBox, enabled func() bool, baseURL func() string) *Service {
	return &Service{st: st, box: box, enabled: enabled, baseURL: baseURL}
}

var kindLabels = map[string]string{
	"dingtalk": "DingTalk",
	"feishu":   "Feishu",
	"wecom":    "WeCom",
	"webhook":  "Generic Webhook",
	"telegram": "Telegram",
	"email":    "Email",
	"slack":    "Slack",
}

// Meta returns metadata for all channel kinds.
func Meta() []KindMeta {
	out := make([]KindMeta, 0, len(kindLabels))
	for _, k := range notify.Kinds() {
		ch, ok := notify.Get(k)
		if !ok {
			continue
		}
		out = append(out, KindMeta{Kind: k, Label: kindLabels[k], SecretKeys: ch.SecretKeys(),
			DestinationKeys: ch.DestinationKeys(), DefaultRatePerMin: ch.DefaultRatePerMin()})
	}
	return out
}

func (s *Service) toView(c *store.NotifyChannel) View {
	cfg := map[string]any{}
	if c.ConfigEnc != "" {
		if plain, err := s.box.Decrypt(c.ConfigEnc); err == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &cfg)
		}
	}
	// Mask secret keys.
	if ch, ok := notify.Get(c.Kind); ok {
		for _, k := range ch.SecretKeys() {
			if v, ok := cfg[k]; ok {
				if str, isStr := v.(string); isStr && str != "" {
					cfg[k] = notify.MaskedValue(str)
				}
			}
		}
	}
	var f Filter
	_ = json.Unmarshal(c.FilterJSON, &f)
	return View{ID: c.ID, Name: c.Name, Kind: c.Kind, Config: cfg, Mode: c.Mode, Enabled: c.Enabled,
		RatePerMin: c.RatePerMin, Filter: f, Revision: c.Revision, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
}

// List returns all channels.
func (s *Service) List(ctx context.Context) ([]View, error) {
	cs, err := s.st.ListNotifyChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(cs))
	for _, c := range cs {
		out = append(out, s.toView(c))
	}
	return out, nil
}

func validateInput(in Input) error {
	if strings.TrimSpace(in.Name) == "" {
		return errors.New("channel name is required")
	}
	if !notify.ValidKind(in.Kind) {
		return fmt.Errorf("unknown channel kind %q", in.Kind)
	}
	if in.Mode == "" {
		in.Mode = "realtime"
	}
	if in.Mode != "realtime" && in.Mode != "digest" {
		return errors.New("mode must be realtime or digest")
	}
	if in.RatePerMin < 0 {
		return errors.New("rate_per_min must be >= 0")
	}
	if in.Config == nil {
		in.Config = map[string]any{}
	}
	ch, _ := notify.Get(in.Kind)
	if err := ch.Validate(in.Config); err != nil {
		return err
	}
	return nil
}

// Create adds a channel.
func (s *Service) Create(ctx context.Context, in Input) (View, error) {
	if err := validateInput(in); err != nil {
		return View{}, err
	}
	cfgJSON, _ := json.Marshal(in.Config)
	enc, err := s.box.Encrypt(string(cfgJSON))
	if err != nil {
		return View{}, err
	}
	fj, _ := json.Marshal(in.Filter)
	c := &store.NotifyChannel{Name: strings.TrimSpace(in.Name), Kind: in.Kind, ConfigEnc: enc, Mode: in.Mode,
		Enabled: in.Enabled, RatePerMin: in.RatePerMin, FilterJSON: fj}
	if err := s.st.InsertNotifyChannel(ctx, c); err != nil {
		return View{}, err
	}
	return s.toView(c), nil
}

// Update edits a channel. Masked secret values from the GET are kept as stored.
func (s *Service) Update(ctx context.Context, id int64, in Input) (View, error) {
	c, err := s.st.GetNotifyChannel(ctx, id)
	if err != nil {
		return View{}, err
	}
	if err := validateInput(in); err != nil {
		return View{}, err
	}
	// PrepareConfigUpdate: merge masked secrets and detect destination changes.
	storedCfg := map[string]any{}
	if plain, derr := s.box.Decrypt(c.ConfigEnc); derr == nil && plain != "" {
		_ = json.Unmarshal([]byte(plain), &storedCfg)
	}
	merged, err := notify.PrepareConfigUpdate(c.Kind, storedCfg, in.Config)
	if err != nil {
		var ec *notify.ErrDestinationChangedWithoutCredentials
		if errors.As(err, &ec) {
			return View{}, fmt.Errorf("%s", err.Error())
		}
		return View{}, err
	}
	// Final validation on the merged config.
	chm, _ := notify.Get(c.Kind)
	if err := chm.Validate(merged); err != nil {
		return View{}, err
	}
	cfgJSON, _ := json.Marshal(merged)
	enc, err := s.box.Encrypt(string(cfgJSON))
	if err != nil {
		return View{}, err
	}
	fj, _ := json.Marshal(in.Filter)
	c.Name = strings.TrimSpace(in.Name)
	c.ConfigEnc = enc
	c.Mode = in.Mode
	c.Enabled = in.Enabled
	c.RatePerMin = in.RatePerMin
	c.FilterJSON = fj
	if err := s.st.UpdateNotifyChannel(ctx, c); err != nil {
		return View{}, err
	}
	return s.toView(c), nil
}

// Delete removes a channel.
func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.st.DeleteNotifyChannel(ctx, id)
}

func (s *Service) plainConfig(c *store.NotifyChannel) (map[string]any, error) {
	cfg := map[string]any{}
	if c.ConfigEnc != "" {
		plain, err := s.box.Decrypt(c.ConfigEnc)
		if err != nil {
			return nil, err
		}
		if plain != "" {
			if err := json.Unmarshal([]byte(plain), &cfg); err != nil {
				return nil, err
			}
		}
	}
	return cfg, nil
}

// SendTest sends a test message to the channel and records the delivery.
func (s *Service) SendTest(ctx context.Context, id int64) (int64, error) {
	c, err := s.st.GetNotifyChannel(ctx, id)
	if err != nil {
		return 0, err
	}
	cfg, err := s.plainConfig(c)
	if err != nil {
		return 0, err
	}
	chm, ok := notify.Get(c.Kind)
	if !ok {
		return 0, fmt.Errorf("unknown kind %q", c.Kind)
	}
	msg := notify.Message{Items: []notify.Item{{Name: "SAFEGUARD test message", VulnClass: "test", Severity: "low",
		Summary: "This is a test notification from safeguard-next."}}, HomeURL: s.baseURL()}
	start := time.Now()
	_, err = chm.Send(ctx, cfg, msg)
	lat := time.Since(start).Milliseconds()
	d := &store.NotifyDelivery{ChannelID: c.ID, Kind: "test", Title: "test message", Status: "sent", Attempts: 1}
	if err != nil {
		d.Status = "failed"
		d.LastError = err.Error()
		_ = s.st.InsertNotifyDelivery(ctx, d)
		return lat, err
	}
	now := time.Now()
	d.SentAt = &now
	_ = s.st.InsertNotifyDelivery(ctx, d)
	return lat, nil
}

// Event is one notification to fan out.
type Event struct {
	Kind    string // run_done | loot_verified
	RunID   string
	Title   string
	Summary string
	Detail  string
}

func (s *Service) filterAllows(c *store.NotifyChannel, ev Event) bool {
	var f Filter
	_ = json.Unmarshal(c.FilterJSON, &f)
	if len(f.Events) == 0 {
		return true
	}
	for _, e := range f.Events {
		if e == ev.Kind {
			return true
		}
	}
	return false
}

// Emit sends one event to all enabled channels that accept it (asynchronously,
// bounded by a short timeout per channel) and records deliveries.
func (s *Service) Emit(ctx context.Context, ev Event) {
	if s.enabled != nil && !s.enabled() {
		return
	}
	channels, err := s.st.ListNotifyChannels(ctx)
	if err != nil {
		return
	}
	for _, c := range channels {
		if !c.Enabled || !s.filterAllows(c, ev) {
			continue
		}
		go s.deliver(ctx, c, ev)
	}
}

func (s *Service) deliver(ctx context.Context, c *store.NotifyChannel, ev Event) {
	cfg, err := s.plainConfig(c)
	if err != nil {
		return
	}
	chm, ok := notify.Get(c.Kind)
	if !ok {
		return
	}
	d := &store.NotifyDelivery{ChannelID: c.ID, RunID: ev.RunID, Kind: ev.Kind, Title: ev.Title, Summary: ev.Summary, Status: "pending", Attempts: 1}
	msg := notify.Message{Items: []notify.Item{{Name: ev.Title, VulnClass: ev.Kind, Severity: "medium", Summary: ev.Summary, DetailURL: s.baseURL()}}, HomeURL: s.baseURL()}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := chm.Send(cctx, cfg, msg); err != nil {
		d.Status = "failed"
		d.LastError = err.Error()
		_ = s.st.InsertNotifyDelivery(context.Background(), d)
		return
	}
	d.Status = "sent"
	now := time.Now()
	d.SentAt = &now
	_ = s.st.InsertNotifyDelivery(context.Background(), d)
}

// Deliveries lists recent deliveries.
func (s *Service) Deliveries(ctx context.Context, channelID int64, limit int) ([]store.NotifyDelivery, error) {
	return s.st.ListNotifyDeliveries(ctx, channelID, limit)
}

// Stats returns counters for the page.
func (s *Service) Stats(ctx context.Context) (store.NotifyStats, error) {
	return s.st.NotifyStatsNow(ctx)
}

// HandlerOptions helper: not used but kept for http import stability.
var _ = http.MethodPost
