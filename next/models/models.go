// Package models manages LLM model configurations (channels) for the next-gen
// system. API keys are encrypted at rest with AES-GCM and never returned by
// public sanitised views or written to logs.
package models

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Format values accepted for a model profile. "openai", "anthropic", "ollama"
// are fully supported; "openai-responses" and "bedrock-gateway" are stored and
// run over the OpenAI-compatible wire for now (see effectiveWireFormat).
const (
	FormatOpenAI          = "openai"
	FormatAnthropic       = "anthropic"
	FormatOpenAIResponses = "openai-responses"
	FormatOllama          = "ollama"
	FormatBedrockGateway  = "bedrock-gateway"
)

// ValidFormat reports whether f is an accepted profile format.
func ValidFormat(f string) bool {
	switch f {
	case FormatOpenAI, FormatAnthropic, FormatOpenAIResponses, FormatOllama, FormatBedrockGateway:
		return true
	}
	return false
}

// WireFormat maps a profile format to the wire protocol kernel/llm speaks.
func WireFormat(f string) string {
	switch f {
	case FormatAnthropic:
		return FormatAnthropic
	case FormatOpenAIResponses:
		return FormatOpenAIResponses
	default:
		return FormatOpenAI
	}
}

// DefaultOllamaBaseURL is used when an Ollama profile leaves base_url empty.
const DefaultOllamaBaseURL = "http://127.0.0.1:11434/v1"

// RetryRule is one per-layer retry setting. 0 = default, -1 = disable layer.
type RetryRule struct {
	Attempts   int `json:"attempts"`
	IntervalMS int `json:"interval_ms"`
}

// ErrorRule overrides behaviour for one HTTP status ("429" or "5xx").
type ErrorRule struct {
	Status      string `json:"status"`
	Action      string `json:"action"` // retry_same | failover | reject
	HardFailure bool   `json:"hard_failure,omitempty"`
}

// RetryOverride is a profile's retry configuration (all zero = follow global).
type RetryOverride struct {
	Connect    RetryRule   `json:"connect"`
	Empty      RetryRule   `json:"empty"`
	Stream     RetryRule   `json:"stream"`
	ErrorRules []ErrorRule `json:"error_rules,omitempty"`
}

// Config is one stored model configuration (APIKey in plaintext only in memory
// inside the backend; Store never persists plaintext).
type Config struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Format    string    `json:"format"`
	BaseURL   string    `json:"base_url"`
	Model     string    `json:"model"`
	APIKey    string    `json:"-"` // never serialized to JSON responses
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`

	// Routing / transport
	Proxy             string `json:"proxy,omitempty"`
	CustomHeadersEnc  string `json:"-"` // "Name: Value" lines, encrypted at rest
	CustomHeaders     string `json:"-"` // plaintext in memory only
	CustomHeadersSet  bool   `json:"custom_headers_set"`
	SessionHeaderMode string `json:"session_header_mode,omitempty"` // auto | custom | off
	SessionHeaderKey  string `json:"session_header_key,omitempty"`
	SessionRecovery   string `json:"session_recovery_mode,omitempty"` // auto | off
	PromptCacheKey    string `json:"prompt_cache_key_mode,omitempty"` // auto | session | off
	UserAgent         string `json:"user_agent,omitempty"`

	// Limits
	RatePerSecond  int      `json:"rate_per_second"`
	RatePerMinute  int      `json:"rate_per_minute"`
	ContextWindowK int      `json:"context_window_k"` // 0 = default 200K
	MaxTokens      int      `json:"max_tokens"`       // output cap per reply; 0 = not sent
	MaxTokensField string   `json:"max_tokens_field,omitempty"`
	Streaming      bool     `json:"streaming"`
	Temperature    *float64 `json:"temperature,omitempty"`

	// Thinking
	ThinkingType    string `json:"thinking_type,omitempty"`    // "" | disabled | enabled
	ReasoningEffort string `json:"reasoning_effort,omitempty"` // "" | low | medium | high | xhigh | max

	// Pricing (EUR per 1M tokens; 0 = not priced)
	PriceInputPerM      float64 `json:"price_input_per_m"`
	PriceOutputPerM     float64 `json:"price_output_per_m"`
	PriceCacheReadPerM  float64 `json:"price_cache_read_per_m"`
	PriceCacheWritePerM float64 `json:"price_cache_write_per_m"`

	// Pool
	Priority    int           `json:"priority"`
	PoolExclude bool          `json:"pool_exclude"`
	Enabled     bool          `json:"enabled"`
	Retry       RetryOverride `json:"retry"`
	RetryJSON   string        `json:"-"` // raw JSON as stored

	encKey string // ciphertext as loaded from DB (never marshaled)
}

// SetEncKey is used by store implementations to attach loaded ciphertext.
func (c *Config) SetEncKey(enc string) { c.encKey = enc }

// EncKey returns the stored ciphertext.
func (c *Config) EncKey() string { return c.encKey }

// ContextWindowTokens returns the effective context window in tokens
// (0 -> default 200K, capped at 1000K).
func (c *Config) ContextWindowTokens() int {
	k := c.ContextWindowK
	if k <= 0 {
		k = 200
	}
	if k > 1000 {
		k = 1000
	}
	return k * 1000
}

// NeedsAPIKey reports whether the profile requires an API key (everything
// except local Ollama).
func (c *Config) NeedsAPIKey() bool { return c.Format != FormatOllama }

// View is the API-safe view of Config (no secret).
type View struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Format    string    `json:"format"`
	BaseURL   string    `json:"base_url"`
	Model     string    `json:"model"`
	HasKey    bool      `json:"has_key"`
	KeyHint   string    `json:"key_hint,omitempty"` // e.g. "...9f2a" (last 4 chars only)
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`

	Proxy               string        `json:"proxy,omitempty"`
	ProxySet            bool          `json:"proxy_set"`
	CustomHeadersSet    bool          `json:"custom_headers_set"`
	SessionHeaderMode   string        `json:"session_header_mode,omitempty"`
	SessionHeaderKey    string        `json:"session_header_key,omitempty"`
	SessionRecovery     string        `json:"session_recovery_mode,omitempty"`
	PromptCacheKey      string        `json:"prompt_cache_key_mode,omitempty"`
	UserAgent           string        `json:"user_agent,omitempty"`
	RatePerSecond       int           `json:"rate_per_second"`
	RatePerMinute       int           `json:"rate_per_minute"`
	ContextWindowK      int           `json:"context_window_k"`
	MaxTokens           int           `json:"max_tokens"`
	MaxTokensField      string        `json:"max_tokens_field,omitempty"`
	Streaming           bool          `json:"streaming"`
	Temperature         *float64      `json:"temperature,omitempty"`
	ThinkingType        string        `json:"thinking_type,omitempty"`
	ReasoningEffort     string        `json:"reasoning_effort,omitempty"`
	PriceInputPerM      float64       `json:"price_input_per_m"`
	PriceOutputPerM     float64       `json:"price_output_per_m"`
	PriceCacheReadPerM  float64       `json:"price_cache_read_per_m"`
	PriceCacheWritePerM float64       `json:"price_cache_write_per_m"`
	Priority            int           `json:"priority"`
	PoolExclude         bool          `json:"pool_exclude"`
	Enabled             bool          `json:"enabled"`
	Retry               RetryOverride `json:"retry"`
}

func (c Config) View() View {
	v := View{
		ID: c.ID, Name: c.Name, Format: c.Format, BaseURL: c.BaseURL, Model: c.Model,
		HasKey: c.APIKey != "", IsDefault: c.IsDefault, CreatedAt: c.CreatedAt,
		Proxy: c.Proxy, ProxySet: c.Proxy != "", CustomHeadersSet: c.CustomHeadersSet,
		SessionHeaderMode: c.SessionHeaderMode, SessionHeaderKey: c.SessionHeaderKey,
		SessionRecovery: c.SessionRecovery, PromptCacheKey: c.PromptCacheKey, UserAgent: c.UserAgent,
		RatePerSecond: c.RatePerSecond, RatePerMinute: c.RatePerMinute,
		ContextWindowK: c.ContextWindowK, MaxTokens: c.MaxTokens, MaxTokensField: c.MaxTokensField,
		Streaming: c.Streaming, Temperature: c.Temperature,
		ThinkingType: c.ThinkingType, ReasoningEffort: c.ReasoningEffort,
		PriceInputPerM: c.PriceInputPerM, PriceOutputPerM: c.PriceOutputPerM,
		PriceCacheReadPerM: c.PriceCacheReadPerM, PriceCacheWritePerM: c.PriceCacheWritePerM,
		Priority: c.Priority, PoolExclude: c.PoolExclude, Enabled: c.Enabled, Retry: c.Retry,
	}
	if len(c.APIKey) >= 4 {
		v.KeyHint = "..." + c.APIKey[len(c.APIKey)-4:]
	}
	return v
}

// Input is what callers submit when creating/updating a model config.
type Input struct {
	ID        int64  `json:"id,omitempty"`
	Name      string `json:"name"`
	Format    string `json:"format"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKey    string `json:"api_key"`
	IsDefault bool   `json:"is_default"`

	Proxy               string         `json:"proxy,omitempty"`
	CustomHeaders       string         `json:"custom_headers,omitempty"`
	ClearCustomHeaders  bool           `json:"clear_custom_headers,omitempty"`
	SessionHeaderMode   string         `json:"session_header_mode,omitempty"`
	SessionHeaderKey    string         `json:"session_header_key,omitempty"`
	SessionRecovery     string         `json:"session_recovery_mode,omitempty"`
	PromptCacheKey      string         `json:"prompt_cache_key_mode,omitempty"`
	UserAgent           string         `json:"user_agent,omitempty"`
	RatePerSecond       int            `json:"rate_per_second"`
	RatePerMinute       int            `json:"rate_per_minute"`
	ContextWindowK      int            `json:"context_window_k"`
	MaxTokens           int            `json:"max_tokens"`
	MaxTokensField      string         `json:"max_tokens_field,omitempty"`
	Streaming           *bool          `json:"streaming,omitempty"`
	Temperature         *float64       `json:"temperature,omitempty"`
	ThinkingType        string         `json:"thinking_type,omitempty"`
	ReasoningEffort     string         `json:"reasoning_effort,omitempty"`
	PriceInputPerM      *float64       `json:"price_input_per_m,omitempty"`
	PriceOutputPerM     *float64       `json:"price_output_per_m,omitempty"`
	PriceCacheReadPerM  *float64       `json:"price_cache_read_per_m,omitempty"`
	PriceCacheWritePerM *float64       `json:"price_cache_write_per_m,omitempty"`
	Priority            int            `json:"priority"`
	PoolExclude         bool           `json:"pool_exclude"`
	Enabled             *bool          `json:"enabled,omitempty"`
	Retry               *RetryOverride `json:"retry,omitempty"`
}

func validEffort(v string) bool {
	switch v {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

func validThinking(v string) bool {
	switch v {
	case "", "disabled", "enabled":
		return true
	}
	return false
}

func validSessionHeaderMode(v string) bool {
	switch v {
	case "", "auto", "custom", "off":
		return true
	}
	return false
}

func validRecovery(v string) bool {
	return v == "" || v == "auto" || v == "off"
}

func validCacheKey(v string) bool {
	return v == "" || v == "auto" || v == "session" || v == "off"
}

// Normalize trims and validates an Input. It also fills format-specific
// defaults so callers (and the legacy /api/models shape) share one rule set.
// NeedsAPIKey reports whether an input for this format requires an API key.
func (in *Input) NeedsAPIKey() bool { return in.Format != FormatOllama }

func (in *Input) Normalize() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Format = strings.ToLower(strings.TrimSpace(in.Format))
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Model = strings.TrimSpace(in.Model)
	in.APIKey = strings.TrimSpace(in.APIKey)
	in.Proxy = strings.TrimSpace(in.Proxy)
	in.UserAgent = strings.TrimSpace(in.UserAgent)
	in.SessionHeaderKey = strings.TrimSpace(in.SessionHeaderKey)
	in.SessionHeaderMode = strings.ToLower(strings.TrimSpace(in.SessionHeaderMode))
	in.SessionRecovery = strings.ToLower(strings.TrimSpace(in.SessionRecovery))
	in.PromptCacheKey = strings.ToLower(strings.TrimSpace(in.PromptCacheKey))
	in.ThinkingType = strings.ToLower(strings.TrimSpace(in.ThinkingType))
	in.ReasoningEffort = strings.ToLower(strings.TrimSpace(in.ReasoningEffort))
	in.MaxTokensField = strings.ToLower(strings.TrimSpace(in.MaxTokensField))
	if in.Format == "" {
		in.Format = FormatOpenAI
	}
	if !ValidFormat(in.Format) {
		return fmt.Errorf("unsupported format %q (expected openai, anthropic, openai-responses, ollama or bedrock-gateway)", in.Format)
	}
	if in.Format == FormatOllama && in.BaseURL == "" {
		in.BaseURL = DefaultOllamaBaseURL
	}
	if in.Name == "" || in.Model == "" {
		return errors.New("name and model are required")
	}
	if in.Format == FormatBedrockGateway && in.BaseURL == "" {
		return errors.New("bedrock-gateway requires a base_url")
	}
	if in.BaseURL != "" && !strings.HasPrefix(in.BaseURL, "http://") && !strings.HasPrefix(in.BaseURL, "https://") {
		return errors.New("base_url must start with http:// or https://")
	}
	if in.RatePerSecond < 0 || in.RatePerMinute < 0 {
		return errors.New("rate limits must be >= 0")
	}
	if in.ContextWindowK < 0 || in.ContextWindowK > 1000 {
		return errors.New("context_window_k must be between 0 and 1000")
	}
	if in.MaxTokens < 0 {
		return errors.New("max_tokens must be >= 0")
	}
	if in.Temperature != nil && (*in.Temperature < 0 || *in.Temperature > 2) {
		return errors.New("temperature must be between 0 and 2")
	}
	if !validEffort(in.ReasoningEffort) {
		return fmt.Errorf("unsupported reasoning_effort %q", in.ReasoningEffort)
	}
	if !validThinking(in.ThinkingType) {
		return fmt.Errorf("unsupported thinking_type %q", in.ThinkingType)
	}
	if !validSessionHeaderMode(in.SessionHeaderMode) {
		return fmt.Errorf("unsupported session_header_mode %q", in.SessionHeaderMode)
	}
	if !validRecovery(in.SessionRecovery) {
		return fmt.Errorf("unsupported session_recovery_mode %q", in.SessionRecovery)
	}
	if !validCacheKey(in.PromptCacheKey) {
		return fmt.Errorf("unsupported prompt_cache_key_mode %q", in.PromptCacheKey)
	}
	if in.PromptCacheKey == "session" && in.Format == FormatAnthropic {
		return errors.New("prompt_cache_key_mode=session requires an OpenAI-compatible format")
	}
	if in.MaxTokensField != "" && in.MaxTokensField != "max_tokens" && in.MaxTokensField != "max_completion_tokens" {
		return fmt.Errorf("unsupported max_tokens_field %q", in.MaxTokensField)
	}
	if in.Format != FormatOpenAI && in.MaxTokensField != "" && in.MaxTokensField != "max_tokens" {
		in.MaxTokensField = ""
	}
	if in.MaxTokensField == "max_tokens" {
		in.MaxTokensField = ""
	}
	if in.SessionHeaderMode == "custom" && in.SessionHeaderKey == "" {
		return errors.New("session_header_key is required when session_header_mode is custom")
	}
	if in.SessionHeaderMode == "" {
		if in.SessionHeaderKey != "" {
			in.SessionHeaderMode = "custom"
		} else {
			in.SessionHeaderMode = "off"
		}
	}
	if in.SessionRecovery == "" {
		in.SessionRecovery = "off"
	}
	if in.PromptCacheKey == "" {
		in.PromptCacheKey = "off"
	}
	if in.Proxy != "" {
		low := strings.ToLower(in.Proxy)
		if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") &&
			!strings.HasPrefix(low, "socks5://") && !strings.HasPrefix(low, "socks5h://") {
			return errors.New("proxy must start with http://, https:// or socks5://")
		}
	}
	if in.Retry != nil {
		if err := ValidateRetryOverride(*in.Retry); err != nil {
			return err
		}
	}
	for _, p := range []*float64{in.PriceInputPerM, in.PriceOutputPerM, in.PriceCacheReadPerM, in.PriceCacheWritePerM} {
		if p != nil && *p < 0 {
			return errors.New("prices must be >= 0")
		}
	}
	in.CustomHeaders = strings.TrimSpace(in.CustomHeaders)
	if in.Format != FormatBedrockGateway && in.Format != FormatOpenAI && in.Format != FormatOpenAIResponses {
		// Custom gateway headers only make sense for OpenAI-family gateways.
		if in.CustomHeaders != "" {
			in.CustomHeaders = ""
		}
	}
	return nil
}

// ValidateRetryOverride checks a profile retry configuration.
func ValidateRetryOverride(r RetryOverride) error {
	for _, rule := range []RetryRule{r.Connect, r.Empty, r.Stream} {
		if rule.Attempts < -1 || rule.IntervalMS < 0 {
			return errors.New("retry attempts must be >= -1 and interval_ms >= 0")
		}
	}
	if len(r.ErrorRules) > 32 {
		return errors.New("at most 32 error rules are allowed")
	}
	seen := map[string]bool{}
	for _, er := range r.ErrorRules {
		st := strings.ToLower(strings.TrimSpace(er.Status))
		if len(st) == 3 && st[1:] == "xx" {
			if st[0] < '1' || st[0] > '5' {
				return fmt.Errorf("invalid error rule status family %q", er.Status)
			}
		} else if len(st) != 3 || st[0] < '1' || st[0] > '5' {
			return fmt.Errorf("invalid error rule status %q", er.Status)
		}
		if seen[st] {
			return fmt.Errorf("duplicate error rule for status %s", st)
		}
		seen[st] = true
		switch er.Action {
		case "retry_same", "failover", "reject":
		default:
			return fmt.Errorf("invalid error rule action %q", er.Action)
		}
		if st == "413" && er.Action != "reject" {
			return errors.New("HTTP 413 can only be set to reject")
		}
	}
	return nil
}

// RetryPolicy is the global retry configuration shared by all profiles. Its
// first three layers are defaults a profile may override; Breaker and Intent
// are process-level only.
type RetryPolicy struct {
	Connect    RetryRule   `json:"connect"`
	Empty      RetryRule   `json:"empty"`
	Stream     RetryRule   `json:"stream"`
	Breaker    RetryRule   `json:"breaker"`
	Intent     RetryRule   `json:"intent"`
	ErrorRules []ErrorRule `json:"error_rules,omitempty"`
}

// DefaultRetryPolicy returns the built-in defaults (all zero = defaults).
func DefaultRetryPolicy() RetryPolicy { return RetryPolicy{} }

// Validate checks the global retry policy.
func (p RetryPolicy) Validate() error {
	ov := RetryOverride{Connect: p.Connect, Empty: p.Empty, Stream: p.Stream, ErrorRules: p.ErrorRules}
	if err := ValidateRetryOverride(ov); err != nil {
		return err
	}
	for _, rule := range []RetryRule{p.Breaker, p.Intent} {
		if rule.Attempts < -1 || rule.IntervalMS < 0 {
			return errors.New("retry attempts must be >= -1 and interval_ms >= 0")
		}
	}
	return nil
}

// SecretBox encrypts/decrypts model API keys and other small secrets using
// AES-256-GCM.
type SecretBox struct {
	key [32]byte
}

// NewSecretBox loads or creates a master key from env SAFEGUARD_NEXT_MASTER_KEY
// or a 0600 file <dataDir>/master.key.
func NewSecretBox(dataDir string) (*SecretBox, error) {
	raw := strings.TrimSpace(os.Getenv("SAFEGUARD_NEXT_MASTER_KEY"))
	if raw != "" {
		return &SecretBox{key: sha256.Sum256([]byte(raw))}, nil
	}
	if dataDir == "" {
		return nil, errors.New("dataDir required to derive master key")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dataDir, "master.key")
	if b, err := os.ReadFile(p); err == nil {
		dec, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if derr == nil && len(dec) == 32 {
			var k [32]byte
			copy(k[:], dec)
			return &SecretBox{key: k}, nil
		}
		return nil, errors.New("corrupt master.key file")
	}
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return nil, err
	}
	enc := base64.StdEncoding.EncodeToString(k[:])
	if err := os.WriteFile(p, []byte(enc+"\n"), 0o600); err != nil {
		return nil, err
	}
	_ = os.Chmod(p, 0o600)
	return &SecretBox{key: k}, nil
}

var secretAAD = []byte("safeguard-next-model-key")

// Encrypt encrypts plain with AES-256-GCM. Empty stays empty.
func (b *SecretBox) Encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	block, err := aes.NewCipher(b.key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := gcm.Seal(nonce, nonce, []byte(plain), secretAAD)
	return base64.StdEncoding.EncodeToString(out), nil
}

// Decrypt decrypts a value produced by Encrypt.
func (b *SecretBox) Decrypt(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(b.key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], secretAAD)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// Store is the DB backend interface for model configs (implemented by next/store).
type Store interface {
	InsertModel(ctx context.Context, m *Config, encKey, encHeaders string) error
	ListModels(ctx context.Context) ([]*Config, error)
	GetModel(ctx context.Context, id int64) (*Config, error)
	GetDefaultModel(ctx context.Context) (*Config, error)
	DeleteModel(ctx context.Context, id int64) error
	ClearDefaultModels(ctx context.Context, exceptID int64) error
	SetDefaultModel(ctx context.Context, id int64) error
	UpdateModel(ctx context.Context, m *Config, encKey, encHeaders string) error
}

// Manager combines Store + SecretBox.
type Manager struct {
	store Store
	box   *SecretBox
	mu    sync.Mutex

	llCache   []*Config
	llCacheAt time.Time
}

// NewManager builds a Manager.
func NewManager(s Store, box *SecretBox) *Manager {
	return &Manager{store: s, box: box}
}

// Box exposes the SecretBox for other packages that store encrypted settings.
func (m *Manager) Box() *SecretBox { return m.box }

func applyInputToConfig(c *Config, in Input) {
	c.Name = in.Name
	c.Format = in.Format
	c.BaseURL = in.BaseURL
	c.Model = in.Model
	c.APIKey = in.APIKey
	c.Proxy = in.Proxy
	c.SessionHeaderMode = in.SessionHeaderMode
	c.SessionHeaderKey = in.SessionHeaderKey
	c.SessionRecovery = in.SessionRecovery
	c.PromptCacheKey = in.PromptCacheKey
	c.UserAgent = in.UserAgent
	c.RatePerSecond = in.RatePerSecond
	c.RatePerMinute = in.RatePerMinute
	c.ContextWindowK = in.ContextWindowK
	c.MaxTokens = in.MaxTokens
	c.MaxTokensField = in.MaxTokensField
	if in.Streaming != nil {
		c.Streaming = *in.Streaming
	} else {
		c.Streaming = true
	}
	c.Temperature = in.Temperature
	c.ThinkingType = in.ThinkingType
	c.ReasoningEffort = in.ReasoningEffort
	if in.PriceInputPerM != nil {
		c.PriceInputPerM = *in.PriceInputPerM
	}
	if in.PriceOutputPerM != nil {
		c.PriceOutputPerM = *in.PriceOutputPerM
	}
	if in.PriceCacheReadPerM != nil {
		c.PriceCacheReadPerM = *in.PriceCacheReadPerM
	}
	if in.PriceCacheWritePerM != nil {
		c.PriceCacheWritePerM = *in.PriceCacheWritePerM
	}
	c.Priority = in.Priority
	c.PoolExclude = in.PoolExclude
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	} else {
		c.Enabled = true
	}
	if in.Retry != nil {
		c.Retry = *in.Retry
		c.RetryJSON = ""
	}
}

// Create inserts a new model configuration. If IsDefault, it becomes default.
func (m *Manager) Create(ctx context.Context, in Input) (*Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := in.Normalize(); err != nil {
		return nil, err
	}
	enc, err := m.box.Encrypt(in.APIKey)
	if err != nil {
		return nil, err
	}
	encHeaders, err := m.box.Encrypt(in.CustomHeaders)
	if err != nil {
		return nil, err
	}
	c := &Config{IsDefault: in.IsDefault, CreatedAt: time.Now().UTC(), CustomHeadersSet: in.CustomHeaders != ""}
	applyInputToConfig(c, in)
	c.CustomHeaders = in.CustomHeaders
	// First config ever defaults automatically so UI has zero mandatory steps.
	if list, _ := m.store.ListModels(ctx); len(list) == 0 {
		c.IsDefault = true
	}
	if err := m.store.InsertModel(ctx, c, enc, encHeaders); err != nil {
		return nil, err
	}
	m.llCache = nil
	m.llCacheAt = time.Time{}

	if c.IsDefault {
		if err := m.store.ClearDefaultModels(ctx, c.ID); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// Update modifies an existing profile. Empty APIKey keeps the stored key only
// when the credential route (format, base_url, proxy) is unchanged; a changed
// route requires the key to be entered again.
func (m *Manager) Update(ctx context.Context, in Input) (*Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in.ID <= 0 {
		return nil, errors.New("profile id is required")
	}
	if err := in.Normalize(); err != nil {
		return nil, err
	}
	stored, err := m.store.GetModel(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	storedPlain, derr := m.box.Decrypt(stored.encKey)
	if derr != nil {
		storedPlain = ""
	}
	routeChanged := !sameRoute(in.Format, in.BaseURL, in.Proxy, stored.Format, stored.BaseURL, stored.Proxy)
	if in.APIKey == "" {
		if storedPlain == "" {
			if in.NeedsAPIKey() {
				return nil, errors.New("api_key is required")
			}
		} else if routeChanged {
			return nil, errors.New("endpoint, format or proxy changed: re-enter api_key for the new route")
		} else {
			in.APIKey = storedPlain
		}
	}
	storedHeaders := ""
	if stored.CustomHeadersEnc != "" {
		storedHeaders, _ = m.box.Decrypt(stored.CustomHeadersEnc)
	}
	headers := in.CustomHeaders
	if headers == "" && !in.ClearCustomHeaders {
		headers = storedHeaders
	}
	enc, err := m.box.Encrypt(in.APIKey)
	if err != nil {
		return nil, err
	}
	encHeaders, err := m.box.Encrypt(headers)
	if err != nil {
		return nil, err
	}
	c := *stored
	applyInputToConfig(&c, in)
	c.CustomHeaders = headers
	c.CustomHeadersSet = headers != ""
	if err := m.store.UpdateModel(ctx, &c, enc, encHeaders); err != nil {
		return nil, err
	}
	if in.IsDefault {
		_ = m.store.ClearDefaultModels(ctx, c.ID)
		_ = m.store.SetDefaultModel(ctx, c.ID)
		c.IsDefault = true
	}
	return &c, nil
}

func sameRoute(fmt1, base1, proxy1, fmt2, base2, proxy2 string) bool {
	return fmt1 == fmt2 && strings.TrimRight(base1, "/") == strings.TrimRight(base2, "/") && proxy1 == proxy2
}

// List returns sanitized views of all configs.
func (m *Manager) List(ctx context.Context) ([]View, error) {
	list, err := m.store.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(list))
	for _, c := range list {
		cp := *c
		if plain, derr := m.box.Decrypt(c.encKey); derr == nil {
			cp.APIKey = plain
		}
		out = append(out, cp.View())
	}
	return out, nil
}

// ListFull returns every config with decrypted keys and headers (server-side only).
func cloneConfigs(in []*Config) []*Config {
	out := make([]*Config, len(in))
	for i, c := range in {
		cp := *c
		out[i] = &cp
	}
	return out
}

func (m *Manager) ListFull(ctx context.Context) ([]*Config, error) {
	m.mu.Lock()
	if len(m.llCache) > 0 && time.Since(m.llCacheAt) < 4*time.Second {
		out := cloneConfigs(m.llCache)
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()
	list, err := m.store.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*Config, 0, len(list))
	for _, c := range list {
		cp := *c
		if plain, derr := m.box.Decrypt(c.encKey); derr == nil {
			cp.APIKey = plain
		}
		if c.CustomHeadersEnc != "" {
			if h, herr := m.box.Decrypt(c.CustomHeadersEnc); herr == nil {
				cp.CustomHeaders = h
			}
		}
		out = append(out, &cp)
	}
	m.mu.Lock()
	m.llCache = out
	m.llCacheAt = time.Now()
	m.mu.Unlock()
	return cloneConfigs(out), nil
}

// Resolve returns the full model config (decrypted APIKey and custom headers)
// for running a task. If id == 0, returns the default model (or the first one).
func (m *Manager) Resolve(ctx context.Context, id int64) (*Config, error) {
	var c *Config
	var err error
	if id > 0 {
		c, err = m.store.GetModel(ctx, id)
	} else {
		c, err = m.store.GetDefaultModel(ctx)
		if errors.Is(err, ErrNotFound) {
			list, lerr := m.store.ListModels(ctx)
			if lerr == nil && len(list) > 0 {
				c, err = list[0], nil
			}
		}
	}
	if err != nil {
		return nil, err
	}
	plain, err := m.box.Decrypt(c.encKey)
	if err != nil {
		return nil, err
	}
	cp := *c
	cp.APIKey = plain
	if c.CustomHeadersEnc != "" {
		if h, herr := m.box.Decrypt(c.CustomHeadersEnc); herr == nil {
			cp.CustomHeaders = h
		}
	}
	m.llCache = nil
	m.llCacheAt = time.Time{}
	return &cp, nil
}

// SetDefault marks config id as the active (default) profile.
func (m *Manager) SetDefault(ctx context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var oldDefaultID int64
	if prev, err := m.store.GetDefaultModel(ctx); err == nil && prev != nil {
		oldDefaultID = prev.ID
	}
	if err := m.store.ClearDefaultModels(ctx, id); err != nil {
		return err
	}
	err := m.store.SetDefaultModel(ctx, id)
	if err == nil && oldDefaultID != id {
		// Runs that were implicitly pinned to the previous default when created
		// must follow the new default immediately on their next LLM request.
		if u, ok := m.store.(interface {
			UnpinImplicitActiveRuns(context.Context, int64, int64) (int64, error)
		}); ok {
			_, _ = u.UnpinImplicitActiveRuns(ctx, oldDefaultID, id)
		}
	}
	if err == nil {
		m.llCache = nil
		m.llCacheAt = time.Time{}
	}
	return err
}

// Delete removes a model config. The active profile cannot be deleted (activate
// another one first), matching the main panel's rule.
func (m *Manager) Delete(ctx context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.store.GetModel(ctx, id)
	if err != nil {
		return err
	}
	if c.IsDefault {
		return errors.New("cannot delete the active profile; activate another profile first")
	}
	err = m.store.DeleteModel(ctx, id)
	if err == nil {
		m.llCache = nil
		m.llCacheAt = time.Time{}
	}
	return err
}
