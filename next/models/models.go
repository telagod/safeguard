// Package models manages LLM model configurations for the next-gen system.
// API keys are encrypted at rest with AES-GCM and never returned by public
// sanitised views or written to logs.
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

// Config is one stored model configuration (APIKey in plaintext only in memory
// inside the backend; Store never persists plaintext).
type Config struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Format    string    `json:"format"` // openai | anthropic
	BaseURL   string    `json:"base_url"`
	Model     string    `json:"model"`
	APIKey    string    `json:"-"` // never serialized to JSON responses
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
	encKey    string    // ciphertext as loaded from DB (never marshaled)
}

// SetEncKey is used by store implementations to attach loaded ciphertext.
func (c *Config) SetEncKey(enc string) { c.encKey = enc }

// EncKey returns the stored ciphertext.
func (c *Config) EncKey() string { return c.encKey }

// View is the API-safe view of Config (no secret).
type View struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Format    string    `json:"format"`
	BaseURL   string    `json:"base_url"`
	Model     string    `json:"model"`
	HasKey    bool      `json:"has_key"`
	KeyHint   string    `json:"key_hint,omitempty"` // e.g. "sk-...9f2a" (last 4 chars only)
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
}

func (c Config) View() View {
	v := View{ID: c.ID, Name: c.Name, Format: c.Format, BaseURL: c.BaseURL, Model: c.Model, HasKey: c.APIKey != "", IsDefault: c.IsDefault, CreatedAt: c.CreatedAt}
	if len(c.APIKey) >= 4 {
		v.KeyHint = "..." + c.APIKey[len(c.APIKey)-4:]
	}
	return v
}

// Input is what callers submit when creating/updating a model config.
type Input struct {
	Name      string `json:"name"`
	Format    string `json:"format"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKey    string `json:"api_key"`
	IsDefault bool   `json:"is_default"`
}

func (in *Input) normalize() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Format = strings.ToLower(strings.TrimSpace(in.Format))
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Model = strings.TrimSpace(in.Model)
	in.APIKey = strings.TrimSpace(in.APIKey)
	if in.Format == "" {
		in.Format = "openai"
	}
	if in.Format != "openai" && in.Format != "anthropic" {
		return fmt.Errorf("unsupported format %q (expected openai or anthropic)", in.Format)
	}
	if in.Name == "" || in.BaseURL == "" || in.Model == "" {
		return errors.New("name, base_url and model are required")
	}
	return nil
}

// SecretBox encrypts/decrypts model API keys using AES-256-GCM.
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
	out := gcm.Seal(nonce, nonce, []byte(plain), []byte("safeguard-next-model-key"))
	return base64.StdEncoding.EncodeToString(out), nil
}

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
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], []byte("safeguard-next-model-key"))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// Store is the DB backend interface for model configs (implemented by next/store).
type Store interface {
	InsertModel(ctx context.Context, m *Config, encKey string) error
	ListModels(ctx context.Context) ([]*Config, error)
	GetModel(ctx context.Context, id int64) (*Config, error)
	GetDefaultModel(ctx context.Context) (*Config, error)
	DeleteModel(ctx context.Context, id int64) error
	ClearDefaultModels(ctx context.Context, exceptID int64) error
	SetDefaultModel(ctx context.Context, id int64) error
}

// Manager combines Store + SecretBox.
type Manager struct {
	store Store
	box   *SecretBox
	mu    sync.Mutex
}

func NewManager(s Store, box *SecretBox) *Manager {
	return &Manager{store: s, box: box}
}

// Create inserts a new model configuration. If IsDefault, it becomes default.
func (m *Manager) Create(ctx context.Context, in Input) (*Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := in.normalize(); err != nil {
		return nil, err
	}
	enc, err := m.box.Encrypt(in.APIKey)
	if err != nil {
		return nil, err
	}
	c := &Config{Name: in.Name, Format: in.Format, BaseURL: in.BaseURL, Model: in.Model, APIKey: in.APIKey, IsDefault: in.IsDefault, CreatedAt: time.Now().UTC()}
	// First config ever defaults automatically so UI has zero mandatory steps.
	if list, _ := m.store.ListModels(ctx); len(list) == 0 {
		c.IsDefault = true
	}
	if err := m.store.InsertModel(ctx, c, enc); err != nil {
		return nil, err
	}
	if c.IsDefault {
		if err := m.store.ClearDefaultModels(ctx, c.ID); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// List returns sanitized views of all configs.
func (m *Manager) List(ctx context.Context) ([]View, error) {
	list, err := m.store.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(list))
	for _, c := range list {
		plain, err := m.box.Decrypt(c.encKey)
		if err == nil {
			cp := *c
			cp.APIKey = plain
			out = append(out, cp.View())
		} else {
			out = append(out, c.View())
		}
	}
	return out, nil
}

// Resolve returns the full model config (decrypted APIKey) for running a task.
// If id == 0, returns the default model (or the only/first one if no default).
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
	return &cp, nil
}

// SetDefault marks config id as default.
func (m *Manager) SetDefault(ctx context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.store.ClearDefaultModels(ctx, id); err != nil {
		return err
	}
	return m.store.SetDefaultModel(ctx, id)
}

// Delete removes a model config.
func (m *Manager) Delete(ctx context.Context, id int64) error {
	return m.store.DeleteModel(ctx, id)
}
