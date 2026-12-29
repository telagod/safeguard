package settings

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/telagod/safeguard/next/models"
)

type memStore struct {
	mu   sync.Mutex
	vals map[string][]byte
	encs map[string]string
}

func (m *memStore) GetSetting(_ context.Context, key string) ([]byte, string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.vals[key]
	return v, m.encs[key], ok, nil
}
func (m *memStore) SetSetting(_ context.Context, key string, value any, enc string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, _ := json.Marshal(value)
	m.vals[key] = b
	m.encs[key] = enc
	return nil
}

func newMgr(t *testing.T) (*Manager, *memStore) {
	t.Helper()
	box, err := models.NewSecretBox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := &memStore{vals: map[string][]byte{}, encs: map[string]string{}}
	return NewManager(st, box), st
}

func TestDefaultsAndPublicView(t *testing.T) {
	m, _ := newMgr(t)
	cur, err := m.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cur.Autoscale.MaxConcurrent != 32 || cur.Defaults.MaxRounds != 0 || cur.Defaults.MaxDurationSec != 0 || cur.Agents.AutonomyMode != "full_auto" || cur.Egress.Mode != "direct" || cur.Intel.WebSearch.Provider != "ddgs" {
		t.Fatalf("unexpected defaults: %+v", cur)
	}
	pv := m.Public(context.Background())
	if pv.Intel.Shodan.APIKeySet || pv.Egress.GlobalProxySet {
		t.Fatal("fresh settings should report no secrets set")
	}
}

func TestUpdatePersistsSecretsEncryptedAndMasks(t *testing.T) {
	m, st := newMgr(t)
	patch := json.RawMessage(`{"intel":{"shodan":{"enabled":true,"api_key":"shodan-secret-1234"},"fofa":{"enabled":false}}}`)
	if _, err := m.Update(context.Background(), patch); err != nil {
		t.Fatal(err)
	}
	// Public storage must not contain the raw secret.
	if strings.Contains(string(st.vals[keyPublic]), "shodan-secret-1234") {
		t.Fatal("public settings blob contains the shodan secret")
	}
	if st.encs[keySecrets] == "" || strings.Contains(st.encs[keySecrets], "shodan-secret-1234") {
		t.Fatal("secrets must be stored encrypted")
	}
	pv := m.Public(context.Background())
	if !pv.Intel.Shodan.APIKeySet || pv.Intel.Shodan.APIKeyHint != "…1234" {
		t.Fatalf("unexpected shodan public view: %+v", pv.Intel.Shodan)
	}
	// Reload from a fresh manager decrypts the key back.
	m2 := NewManager(st, m.box)
	cur2, err := m2.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cur2.Intel.Shodan.APIKey != "shodan-secret-1234" {
		t.Fatalf("secret not restored: %q", cur2.Intel.Shodan.APIKey)
	}
}

func TestSecretSentinelsKeepAndClear(t *testing.T) {
	m, _ := newMgr(t)
	if _, err := m.Update(context.Background(), json.RawMessage(`{"intel":{"shodan":{"enabled":true,"api_key":"sk-abc-9999"}}}`)); err != nil {
		t.Fatal(err)
	}
	cur := m.Current(context.Background())
	// Empty string keeps the stored value.
	fixed := ApplySecretSentinels(cur, json.RawMessage(`{"intel":{"shodan":{"enabled":true,"api_key":""}}}`))
	if _, err := m.Update(context.Background(), fixed); err != nil {
		t.Fatal(err)
	}
	if got := m.Current(context.Background()).Intel.Shodan.APIKey; got != "sk-abc-9999" {
		t.Fatalf("empty secret should keep stored value, got %q", got)
	}
	// __clear__ removes it.
	fixed = ApplySecretSentinels(m.Current(context.Background()), json.RawMessage(`{"intel":{"shodan":{"enabled":false,"api_key":"__clear__"}}}`))
	if _, err := m.Update(context.Background(), fixed); err != nil {
		t.Fatal(err)
	}
	if got := m.Current(context.Background()).Intel.Shodan.APIKey; got != "" {
		t.Fatalf("__clear__ should clear the secret, got %q", got)
	}
}

func TestValidation(t *testing.T) {
	s := Default()
	s.Egress.Mode = "bogus"
	if err := Validate(s); err == nil {
		t.Fatal("invalid egress mode should fail")
	}
	s = Default()
	s.Egress.Mode = "proxy"
	if err := Validate(s); err == nil {
		t.Fatal("proxy mode without global_proxy should fail")
	}
	s = Default()
	s.Intel.Shodan.Enabled = true
	if err := Validate(s); err == nil {
		t.Fatal("enabled shodan without key should fail")
	}
	s = Default()
	s = Default()
	s.Autoscale.MaxConcurrent = 0 // 0 = unlimited workers
	s.Defaults.MaxRounds = 0     // 0 = unlimited rounds
	if err := Validate(s); err != nil {
		t.Fatalf("zero limits (unlimited) should be valid: %v", err)
	}
	s.Agents.AutonomyMode = "supervised"
	if err := Validate(s); err == nil {
		t.Fatal("supervised mode must be rejected by full_auto platform policy")
	}
}

func TestPartialSectionMergeKeepsOtherFields(t *testing.T) {
	m, _ := newMgr(t)
	if _, err := m.Update(context.Background(), json.RawMessage(`{"autoscale":{"mode":"pressure_aware","pressure_cpu_high":70}}`)); err != nil {
		t.Fatal(err)
	}
	cur := m.Current(context.Background())
	if cur.Autoscale.Mode != "pressure_aware" || cur.Autoscale.PressureCPUHigh != 70 {
		t.Fatalf("patch not applied: %+v", cur.Autoscale)
	}
	if cur.Autoscale.MaxConcurrent != 32 || cur.Autoscale.PressureMemHigh != 85 {
		t.Fatalf("untouched autoscale fields were reset: %+v", cur.Autoscale)
	}
}
