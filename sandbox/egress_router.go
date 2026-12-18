package sandbox

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Shared egress router file and environment names. The shared router holds
// the upstream pool credentials; per-task egress sidecars only receive a
// task-scoped router URL (HMAC-derived token) and never the pool URLs.
const (
	EgressRouterPublicConfigFile     = "_router_public.json"
	EgressRouterPrivateConfigFile    = "_router_private.json"
	EnvEgressRouterURL               = "SAFEGUARD_EGRESS_ROUTER_URL"
	EnvEgressRouterPrivateURL        = "SAFEGUARD_EGRESS_ROUTER_PRIVATE_URL"
	EnvEgressRouterToken             = "SAFEGUARD_EGRESS_ROUTER_TOKEN"
	EnvEgressRouterAddr              = "SAFEGUARD_EGRESS_ROUTER_ADDR"
	EnvEgressRouterPrivateAddr       = "SAFEGUARD_EGRESS_ROUTER_PRIVATE_ADDR"
	EnvEgressRouterPublicConfig      = "SAFEGUARD_EGRESS_ROUTER_PUBLIC_CONFIG"
	EnvEgressRouterPrivateConfig     = "SAFEGUARD_EGRESS_ROUTER_PRIVATE_CONFIG"
	EnvEgressRouterHealthFile        = "SAFEGUARD_EGRESS_ROUTER_HEALTH_FILE"
	DefaultEgressRouterAddr          = ":8790"
	DefaultEgressRouterPrivateAddr   = ":8791"
	DefaultEgressRouterPublicConfig  = "/app/data/egress-audit/_router_public.json"
	DefaultEgressRouterPrivateConfig = "/app/data/egress-audit/_router_private.json"
	DefaultEgressRouterHealthFile    = "/app/data/egress-router/router-health.json"

	egressRouterTokenDomain = "safeguard-egress-router:"
)

// EgressRouterTaskToken derives the proxy password for one task from the
// runner/router shared secret. Different tasks cannot reuse each other's
// tokens; the router never receives proxy pool URLs from task sidecars.
func EgressRouterTaskToken(secret, taskID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(egressRouterTokenDomain))
	mac.Write([]byte(taskID))
	return hex.EncodeToString(mac.Sum(nil))
}

// ParseEgressRouterProxyAuth validates Proxy-Authorization: Basic taskID:token
// against the shared secret and returns the authenticated task ID.
func ParseEgressRouterProxyAuth(header, secret string) (string, bool) {
	header = strings.TrimSpace(header)
	const prefix = "Basic "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(prefix):]))
	if err != nil {
		return "", false
	}
	taskID, pass, ok := strings.Cut(string(raw), ":")
	if !ok || taskID == "" || pass == "" || secret == "" {
		return "", false
	}
	want := EgressRouterTaskToken(secret, taskID)
	if subtle.ConstantTimeCompare([]byte(pass), []byte(want)) != 1 {
		return "", false
	}
	return taskID, true
}

// EgressRouterProxyURL returns baseURL with task-scoped proxy credentials in
// userinfo. Error messages never quote the URL or token.
func EgressRouterProxyURL(baseURL, secret, taskID string) (string, error) {
	u, err := validateUpstreamProxyURL(baseURL)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(secret) == "" {
		return "", errors.New("egress router task id/secret is empty")
	}
	if strings.EqualFold(u.Scheme, "socks5") {
		return "", errors.New("egress router only supports http/https proxy URLs")
	}
	out := &url.URL{
		Scheme: u.Scheme,
		User:   url.UserPassword(taskID, EgressRouterTaskToken(secret, taskID)),
		Host:   u.Host,
	}
	return out.String(), nil
}

// EgressRouterHandler is the shared upstream routing service's proxy handler.
// It authenticates per-task tokens and forwards CONNECT/plain HTTP requests
// through Store (which applies target/session health and hedging). It never
// falls back to direct connections when Store is unavailable.
type EgressRouterHandler struct {
	Store  *UpstreamProxyStore
	Secret string
}

func (h *EgressRouterHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		writeEgressError(w, http.StatusServiceUnavailable, EgressErrorUpstreamBlocked, "egress router is not configured")
		return
	}
	if _, ok := ParseEgressRouterProxyAuth(r.Header.Get("Proxy-Authorization"), h.Secret); !ok {
		w.Header().Set("Proxy-Authenticate", `Basic realm="safeguard-egress-router"`)
		writeEgressError(w, http.StatusProxyAuthRequired, "proxy_auth_required", "proxy authentication required")
		return
	}
	if r.Method == http.MethodConnect {
		h.handleConnect(w, r)
		return
	}
	h.handlePlainHTTP(w, r)
}

func (h *EgressRouterHandler) handleConnect(w http.ResponseWriter, r *http.Request) {
	host, port, err := splitHostPortDefault(r.Host, 443)
	if err != nil || strings.TrimSpace(host) == "" {
		writeEgressError(w, http.StatusBadRequest, "", "bad CONNECT host")
		return
	}
	up, _, err := h.Store.DialThroughUpstreamMeta(r.Context(), net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		writeUpstreamHTTPError(w, err)
		return
	}
	defer up.Close()
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeEgressError(w, http.StatusInternalServerError, "", "hijacking unsupported")
		return
	}
	clientConn, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()
	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	_ = relayBidirectional(clientConn, buf, up)
}

func (h *EgressRouterHandler) handlePlainHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || r.URL.Host == "" {
		writeEgressError(w, http.StatusBadRequest, "", "absolute URL required for proxy")
		return
	}
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	outReq.Header.Del("Proxy-Connection")
	outReq.Header.Del("Proxy-Authorization")
	resp, _, err := h.Store.RoundTripPlainHTTPMeta(r.Context(), outReq)
	if err != nil {
		writeUpstreamHTTPError(w, err)
		return
	}
	defer resp.Body.Close()
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// WriteEgressRouterHealth atomically writes a sanitized passive-health
// snapshot readable by the panel (no proxy addresses or credentials).
func WriteEgressRouterHealth(path string, public, private *UpstreamProxyStore) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	snap := EgressRouterHealth{UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if public != nil {
		snap.Public = public.HealthSnapshot()
	}
	if private != nil {
		snap.Private = private.HealthSnapshot()
	}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("egress router health dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".router-health-*")
	if err != nil {
		return fmt.Errorf("egress router health temp: %w", err)
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}
