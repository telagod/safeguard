package models

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type memStore struct {
	mu    sync.Mutex
	items map[int64]*Config
	next  int64
}

func newMemStore() *memStore { return &memStore{items: map[int64]*Config{}, next: 1} }

func (s *memStore) InsertModel(ctx context.Context, m *Config, enc, encHeaders string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m.ID = s.next
	s.next++
	cp := *m
	cp.SetEncKey(enc)
	cp.CustomHeadersEnc = encHeaders
	s.items[m.ID] = &cp
	return nil
}

func (s *memStore) UpdateModel(ctx context.Context, m *Config, enc, encHeaders string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *m
	cp.SetEncKey(enc)
	cp.CustomHeadersEnc = encHeaders
	s.items[m.ID] = &cp
	return nil
}
func (s *memStore) ListModels(ctx context.Context) ([]*Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Config
	for i := int64(1); i < s.next; i++ {
		if c, ok := s.items[i]; ok {
			out = append(out, c)
		}
	}
	return out, nil
}
func (s *memStore) GetModel(ctx context.Context, id int64) (*Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.items[id]
	if !ok {
		return nil, ErrNotFound
	}
	return c, nil
}
func (s *memStore) GetDefaultModel(ctx context.Context) (*Config, error) {
	list, _ := s.ListModels(ctx)
	for _, c := range list {
		if c.IsDefault {
			return c, nil
		}
	}
	return nil, ErrNotFound
}
func (s *memStore) DeleteModel(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, id)
	return nil
}
func (s *memStore) ClearDefaultModels(ctx context.Context, except int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.items {
		if id != except {
			c.IsDefault = false
		}
	}
	return nil
}
func (s *memStore) SetDefaultModel(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[id].IsDefault = true
	return nil
}

func TestModelKeyEncryptionAndDefaultResolution(t *testing.T) {
	dir := t.TempDir()
	box, err := NewSecretBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Reload box from same master.key -> can decrypt
	box2, err := NewSecretBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := newMemStore()
	mgr := NewManager(st, box)
	_, err = mgr.Create(context.Background(), Input{
		Name: "m1", Format: "openai", BaseURL: "https://api.example.com/v1", Model: "gpt-x", APIKey: "sk-plain-abcdefgh",
	})
	if err != nil {
		t.Fatal(err)
	}
	// First model must auto-default
	v, _ := st.GetDefaultModel(context.Background())
	if v == nil || v.ID != 1 {
		t.Fatal("first model was not auto-marked default")
	}
	if strings.Contains(v.EncKey(), "sk-plain") {
		t.Fatal("plaintext key found in stored ciphertext!")
	}
	resolved, err := mgr.Resolve(context.Background(), 0)
	if err != nil || resolved.APIKey != "sk-plain-abcdefgh" {
		t.Fatalf("Resolve failed: %+v err=%v", resolved, err)
	}
	// box2 decrypts too
	p, err := box2.Decrypt(v.EncKey())
	if err != nil || p != "sk-plain-abcdefgh" {
		t.Fatal("cross-instance master.key decryption failed")
	}
	// Add second model as default -> first loses default
	_, err = mgr.Create(context.Background(), Input{
		Name: "m2", Format: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-x", APIKey: "sk-ant-999", IsDefault: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := mgr.Resolve(context.Background(), 0)
	if err != nil || r2.ID != 2 || r2.APIKey != "sk-ant-999" {
		t.Fatalf("default resolution did not switch to m2: %+v err=%v", r2, err)
	}
	_, err = mgr.Resolve(context.Background(), 999)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
