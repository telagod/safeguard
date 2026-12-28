// Package auth implements single-administrator authentication for the next
// platform: password hash (bcrypt) + JWT HS256 access tokens whose jti is
// backed by a v2_sessions row (revocable on logout / password change).
//
// First-run flow: when no password hash is stored, the server prints a one-time
// setup token to stderr; POST /api/auth/init with that token sets the password.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
)

const (
	keyHash    = "auth_password_hash"
	keyVersion = "auth_password_version"
	jwtTTL     = 7 * 24 * time.Hour
	minPassLen = 8
	maxPassLen = 72
)

// Store is the persistence interface (implemented by *store.Store).
type Store interface {
	GetSetting(ctx context.Context, key string) (value []byte, enc string, found bool, err error)
	SetSetting(ctx context.Context, key string, value any, enc string) error
	InsertSession(ctx context.Context, s *store.Session) error
	GetSession(ctx context.Context, jti string) (*store.Session, error)
	RevokeSession(ctx context.Context, jti string) error
	RevokeAllSessions(ctx context.Context) error
	CountActiveSessions(ctx context.Context) (int, error)
}

// Claims are the JWT claims for an admin session.
type Claims struct {
	jwt.RegisteredClaims
	Ver int64 `json:"ver"`
}

// Service is the auth service.
type Service struct {
	st  Store
	box *models.SecretBox
	key []byte

	mu         sync.Mutex
	setupToken string
	attempts   map[string][]time.Time // ip -> recent failed login times
}

// New builds the auth service, loading or creating the JWT signing key.
func New(st Store, box *models.SecretBox, dataDir string) (*Service, error) {
	key, err := loadOrCreateJWTKey(dataDir)
	if err != nil {
		return nil, err
	}
	return &Service{st: st, box: box, key: key, attempts: map[string][]time.Time{}}, nil
}

func loadOrCreateJWTKey(dataDir string) ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv("SAFEGUARD_NEXT_JWT_KEY")); raw != "" {
		sum := sha256.Sum256([]byte(raw))
		return sum[:], nil
	}
	if dataDir == "" {
		dataDir = "."
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dataDir, "jwt.key")
	if b, err := os.ReadFile(p); err == nil {
		dec, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if derr == nil && len(dec) >= 32 {
			return dec[:32], nil
		}
		return nil, errors.New("corrupt jwt.key file")
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
		return nil, err
	}
	_ = os.Chmod(p, 0o600)
	return k, nil
}

// SetupToken returns the active one-time setup token ("" when already initialised).
func (s *Service) SetupToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setupToken
}

// EnsureSetupToken generates and prints a setup token to stderr when no admin
// password is stored yet. Safe to call at startup.
func (s *Service) EnsureSetupToken(ctx context.Context) error {
	init, err := s.Initialized(ctx)
	if err != nil {
		return err
	}
	if init {
		return nil
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	tok := hex.EncodeToString(buf)
	s.mu.Lock()
	s.setupToken = tok
	s.mu.Unlock()
	fmt.Fprintf(os.Stderr, "[safeguard-next] no admin password is set. Setup token for POST /api/auth/init: %s\n", tok)
	return nil
}

func (s *Service) passwordHash(ctx context.Context) (string, error) {
	_, enc, found, err := s.st.GetSetting(ctx, keyHash)
	if err != nil {
		return "", err
	}
	if !found || enc == "" {
		return "", nil
	}
	plain, derr := s.box.Decrypt(enc)
	if derr != nil {
		return "", derr
	}
	return plain, nil
}

func (s *Service) passwordVersion(ctx context.Context) int64 {
	raw, _, found, err := s.st.GetSetting(ctx, keyVersion)
	if err != nil || !found {
		return 0
	}
	var v int64
	_ = json.Unmarshal(raw, &v)
	return v
}

// Initialized reports whether an admin password is configured.
func (s *Service) Initialized(ctx context.Context) (bool, error) {
	h, err := s.passwordHash(ctx)
	if err != nil {
		return false, err
	}
	return h != "", nil
}

// ValidatePassword checks the password policy.
func ValidatePassword(pw string) error {
	if len(pw) < minPassLen {
		return fmt.Errorf("password must be at least %d characters", minPassLen)
	}
	if len(pw) > maxPassLen {
		return fmt.Errorf("password must be at most %d bytes", maxPassLen)
	}
	return nil
}

// Init sets the first admin password. It requires the setup token and fails
// when a password is already set.
func (s *Service) Init(ctx context.Context, password, setupToken string) error {
	init, err := s.Initialized(ctx)
	if err != nil {
		return err
	}
	if init {
		return errors.New("password is already set")
	}
	s.mu.Lock()
	want := s.setupToken
	s.mu.Unlock()
	if want == "" || subtle.ConstantTimeCompare([]byte(want), []byte(strings.TrimSpace(setupToken))) != 1 {
		return errors.New("invalid setup token (it is printed on the server console at startup)")
	}
	if err := ValidatePassword(password); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	enc, err := s.box.Encrypt(string(hash))
	if err != nil {
		return err
	}
	if err := s.st.SetSetting(ctx, keyHash, json.RawMessage(`{}`), enc); err != nil {
		return err
	}
	s.mu.Lock()
	s.setupToken = ""
	s.mu.Unlock()
	return nil
}

// LoginInput carries login parameters.
type LoginInput struct {
	Username  string
	Password  string
	UserAgent string
	IP        string
}

// Login validates credentials and issues a JWT.
func (s *Service) Login(ctx context.Context, in LoginInput) (string, time.Time, error) {
	if !s.allowAttempt(in.IP) {
		return "", time.Time{}, errors.New("too many failed attempts; try again later")
	}
	hash, err := s.passwordHash(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	if hash == "" {
		return "", time.Time{}, errors.New("admin password is not initialized; open /setup first")
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		s.recordFailure(in.IP)
		return "", time.Time{}, errors.New("incorrect username or password")
	}
	s.clearFailures(in.IP)
	if u := strings.TrimSpace(in.Username); u != "" && !strings.EqualFold(u, "admin") && !strings.EqualFold(u, "safeguard") {
		return "", time.Time{}, errors.New("incorrect username or password")
	}
	return s.issue(ctx, in.UserAgent, in.IP)
}

func (s *Service) issue(ctx context.Context, ua, ip string) (string, time.Time, error) {
	jb := make([]byte, 16)
	if _, err := rand.Read(jb); err != nil {
		return "", time.Time{}, err
	}
	jti := hex.EncodeToString(jb)
	now := time.Now()
	exp := now.Add(jwtTTL)
	ver := s.passwordVersion(ctx)
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "admin",
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			Issuer:    "safeguard-next",
		},
		Ver: ver,
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(s.key)
	if err != nil {
		return "", time.Time{}, err
	}
	if err := s.st.InsertSession(ctx, &store.Session{JTI: jti, CreatedAt: now, ExpiresAt: exp, UserAgent: clip(ua, 200), IP: clip(ip, 64)}); err != nil {
		return "", time.Time{}, err
	}
	return signed, exp, nil
}

// Verify checks a bearer token and its session row. Returns the claims.
func (s *Service) Verify(ctx context.Context, token string) (*Claims, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("missing token")
	}
	var claims Claims
	parsed, err := jwt.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return s.key, nil
	}, jwt.WithIssuer("safeguard-next"), jwt.WithExpirationRequired())
	if err != nil || !parsed.Valid {
		return nil, errors.New("invalid or expired token")
	}
	if claims.ID == "" {
		return nil, errors.New("token has no session id")
	}
	sess, err := s.st.GetSession(ctx, claims.ID)
	if err != nil {
		return nil, errors.New("session not found")
	}
	if sess.RevokedAt != nil {
		return nil, errors.New("session revoked")
	}
	if time.Now().After(sess.ExpiresAt) {
		return nil, errors.New("session expired")
	}
	if claims.Ver != s.passwordVersion(ctx) {
		return nil, errors.New("session invalidated by password change")
	}
	return &claims, nil
}

// Logout revokes the given session.
func (s *Service) Logout(ctx context.Context, jti string) error {
	if jti == "" {
		return nil
	}
	return s.st.RevokeSession(ctx, jti)
}

// ChangePassword verifies the old password, stores the new one, revokes all
// sessions and returns a fresh token.
func (s *Service) ChangePassword(ctx context.Context, oldPass, newPass, ua, ip string) (string, time.Time, error) {
	hash, err := s.passwordHash(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(oldPass)) != nil {
		return "", time.Time{}, errors.New("current password is incorrect")
	}
	if err := ValidatePassword(newPass); err != nil {
		return "", time.Time{}, err
	}
	nh, err := bcrypt.GenerateFromPassword([]byte(newPass), bcrypt.DefaultCost)
	if err != nil {
		return "", time.Time{}, err
	}
	enc, err := s.box.Encrypt(string(nh))
	if err != nil {
		return "", time.Time{}, err
	}
	if err := s.st.SetSetting(ctx, keyHash, json.RawMessage(`{}`), enc); err != nil {
		return "", time.Time{}, err
	}
	ver := s.passwordVersion(ctx) + 1
	if err := s.st.SetSetting(ctx, keyVersion, ver, ""); err != nil {
		return "", time.Time{}, err
	}
	_ = s.st.RevokeAllSessions(ctx)
	return s.issue(ctx, ua, ip)
}

// ActiveSessions returns the count of non-revoked sessions.
func (s *Service) ActiveSessions(ctx context.Context) (int, error) {
	return s.st.CountActiveSessions(ctx)
}

// --- simple per-IP login rate limiting ---

const (
	loginWindow     = 5 * time.Minute
	loginMaxFailure = 10
)

func (s *Service) allowAttempt(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := time.Now().Add(-loginWindow)
	var recent []time.Time
	for _, t := range s.attempts[ip] {
		if t.After(cut) {
			recent = append(recent, t)
		}
	}
	s.attempts[ip] = recent
	return len(recent) < loginMaxFailure
}

func (s *Service) recordFailure(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts[ip] = append(s.attempts[ip], time.Now())
}

func (s *Service) clearFailures(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.attempts, ip)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

var _ Store = (*store.Store)(nil)
