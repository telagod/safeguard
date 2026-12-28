package auth

import (
	"context"
	"testing"
	"time"

	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
)

type memAuthStore struct {
	settings map[string][]byte
	encs     map[string]string
	sessions map[string]*store.Session
}

func newMemAuthStore() *memAuthStore {
	return &memAuthStore{settings: map[string][]byte{}, encs: map[string]string{}, sessions: map[string]*store.Session{}}
}

func (m *memAuthStore) GetSetting(_ context.Context, key string) ([]byte, string, bool, error) {
	v, ok := m.settings[key]
	return v, m.encs[key], ok, nil
}
func (m *memAuthStore) SetSetting(_ context.Context, key string, value any, enc string) error {
	m.settings[key] = []byte("{}")
	m.encs[key] = enc
	return nil
}
func (m *memAuthStore) InsertSession(_ context.Context, s *store.Session) error {
	m.sessions[s.JTI] = s
	return nil
}
func (m *memAuthStore) GetSession(_ context.Context, jti string) (*store.Session, error) {
	s, ok := m.sessions[jti]
	if !ok {
		return nil, store.ErrNotFound
	}
	return s, nil
}
func (m *memAuthStore) RevokeSession(_ context.Context, jti string) error {
	if s, ok := m.sessions[jti]; ok {
		now := time.Now()
		s.RevokedAt = &now
	}
	return nil
}
func (m *memAuthStore) RevokeAllSessions(_ context.Context) error {
	now := time.Now()
	for _, s := range m.sessions {
		s.RevokedAt = &now
	}
	return nil
}
func (m *memAuthStore) CountActiveSessions(_ context.Context) (int, error) {
	n := 0
	for _, s := range m.sessions {
		if s.RevokedAt == nil && s.ExpiresAt.After(time.Now()) {
			n++
		}
	}
	return n, nil
}

func newSvc(t *testing.T) (*Service, *memAuthStore) {
	t.Helper()
	box, err := models.NewSecretBox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := newMemAuthStore()
	svc, err := New(st, box, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func TestInitLoginVerifyLogoutFlow(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	if init, _ := svc.Initialized(ctx); init {
		t.Fatal("fresh service should not be initialized")
	}
	if err := svc.EnsureSetupToken(ctx); err != nil {
		t.Fatal(err)
	}
	tok := svc.SetupToken()
	if tok == "" {
		t.Fatal("setup token not generated")
	}
	if err := svc.Init(ctx, "short", tok); err == nil {
		t.Fatal("short password should be rejected")
	}
	if err := svc.Init(ctx, "correct-horse", "wrong-token"); err == nil {
		t.Fatal("wrong setup token should be rejected")
	}
	if err := svc.Init(ctx, "correct-horse", tok); err != nil {
		t.Fatalf("init failed: %v", err)
	}
	if err := svc.Init(ctx, "another-password", tok); err == nil {
		t.Fatal("second init should fail")
	}
	if _, _, err := svc.Login(ctx, LoginInput{Username: "admin", Password: "nope", IP: "1.1.1.1"}); err == nil {
		t.Fatal("wrong password should fail")
	}
	jwtTok, _, err := svc.Login(ctx, LoginInput{Username: "admin", Password: "correct-horse", IP: "1.1.1.1", UserAgent: "test"})
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	claims, err := svc.Verify(ctx, jwtTok)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if claims.Subject != "admin" {
		t.Fatalf("unexpected subject %q", claims.Subject)
	}
	if _, err := svc.Verify(ctx, "garbage"); err == nil {
		t.Fatal("garbage token should fail")
	}
	if err := svc.Logout(ctx, claims.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, jwtTok); err == nil {
		t.Fatal("revoked token should fail")
	}
}

func TestChangePasswordInvalidatesOldTokens(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	_ = svc.EnsureSetupToken(ctx)
	if err := svc.Init(ctx, "initial-pass", svc.SetupToken()); err != nil {
		t.Fatal(err)
	}
	oldTok, _, err := svc.Login(ctx, LoginInput{Username: "admin", Password: "initial-pass", IP: "1.1.1.1"})
	if err != nil {
		t.Fatal(err)
	}
	newTok, _, err := svc.ChangePassword(ctx, "initial-pass", "brand-new-pass", "ua", "1.1.1.1")
	if err != nil {
		t.Fatalf("change password failed: %v", err)
	}
	if _, err := svc.Verify(ctx, oldTok); err == nil {
		t.Fatal("old token should be invalid after password change")
	}
	if _, err := svc.Verify(ctx, newTok); err != nil {
		t.Fatalf("new token should verify: %v", err)
	}
}

func TestLoginRateLimit(t *testing.T) {
	svc, _ := newSvc(t)
	ctx := context.Background()
	_ = svc.EnsureSetupToken(ctx)
	if err := svc.Init(ctx, "initial-pass", svc.SetupToken()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < loginMaxFailure; i++ {
		_, _, _ = svc.Login(ctx, LoginInput{Username: "admin", Password: "bad", IP: "9.9.9.9"})
	}
	if _, _, err := svc.Login(ctx, LoginInput{Username: "admin", Password: "initial-pass", IP: "9.9.9.9"}); err == nil {
		t.Fatal("expected rate limit after repeated failures")
	}
	if _, _, err := svc.Login(ctx, LoginInput{Username: "admin", Password: "initial-pass", IP: "8.8.8.8"}); err != nil {
		t.Fatalf("other IP should still log in: %v", err)
	}
}
