// Package egressctl manages the upstream egress proxy pool and pushes the
// resolved upstream proxy configuration to safeguard-runner (runner-wide via
// PUT /v1/upstream-proxy), plus proxy-pool health checks through the SSRF guard.
package egressctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/telagod/safeguard/next/compliance"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/store"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// Store is the persistence interface (implemented by *store.Store).
type Store interface {
	ListProxyEntries(ctx context.Context) ([]*store.ProxyEntry, error)
	GetProxyEntry(ctx context.Context, id int64) (*store.ProxyEntry, error)
	InsertProxyEntry(ctx context.Context, e *store.ProxyEntry) error
	UpdateProxyEntry(ctx context.Context, e *store.ProxyEntry) error
	UpdateProxyEntryCheck(ctx context.Context, id int64, ok bool, errMsg string, latMS int64, ip string) error
	DeleteProxyEntry(ctx context.Context, id int64) error
}

// Runner is the subset of the runner client used to push upstream config.
type Runner interface {
	SetUpstreamProxy(ctx context.Context, cfg prodsandbox.UpstreamProxyConfig) error
}

// Controller owns the proxy pool and runner upstream configuration.
type Controller struct {
	st     Store
	box    *models.SecretBox
	guard  *netguard.Guard
	cfg    func() settings.Settings
	runner func() Runner

	mu          sync.Mutex
	lastPush    time.Time
	lastErr     string
	lastCfg     string
	platformDir string
}

// New builds a Controller. runner is a getter because the runner client is
// created during manager construction (may be nil in tests / local mode).
func New(st Store, box *models.SecretBox, guard *netguard.Guard, cfg func() settings.Settings, runner func() Runner) *Controller {
	return &Controller{st: st, box: box, guard: guard, cfg: cfg, runner: runner}
}

// SetPlatformPolicyDir configures the shared host directory mounted into the
// platform egress proxy sandbox. upstream proxy pool and compliance deny rules
// are written here on every Push so the platform sandbox never dials direct.
func (c *Controller) SetPlatformPolicyDir(dir string) {
	c.mu.Lock()
	c.platformDir = strings.TrimSpace(dir)
	c.mu.Unlock()
}

func (c *Controller) writePlatformPolicyFiles(cfg prodsandbox.UpstreamProxyConfig) {
	c.mu.Lock()
	dir := c.platformDir
	c.mu.Unlock()
	if dir == "" {
		return
	}
	// For platform egress sandbox we require proxy mode: if config is direct/blocked
	// with no proxies, write blocked (fail-closed), never direct.
	pcfg := cfg
	if len(pcfg.Proxies) == 0 {
		pcfg.Mode = prodsandbox.UpstreamProxyModeBlocked
		pcfg.Reason = "no enabled upstream proxy available for platform egress sandbox"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	ub, err := json.Marshal(pcfg)
	if err == nil {
		tmp := filepath.Join(dir, ".upstream-proxy.json.tmp")
		if os.WriteFile(tmp, ub, 0o644) == nil {
			_ = os.Rename(tmp, filepath.Join(dir, "upstream-proxy.json"))
		}
	}
	// Compliance deny rules (non-disableable mainland-China exclusions).
	rules := make([]map[string]string, 0)
	for _, r := range compliance.DenyRules() {
		rules = append(rules, map[string]string{"kind": r.Kind, "pattern": r.Pattern})
	}
	db, err := json.Marshal(rules)
	if err == nil {
		tmp := filepath.Join(dir, ".deny-rules.json.tmp")
		if os.WriteFile(tmp, db, 0o644) == nil {
			_ = os.Rename(tmp, filepath.Join(dir, "deny-rules.json"))
		}
	}
}

// MaskAddress returns a display hint for a proxy URL (host:port + masked creds).
func MaskAddress(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// ValidateAddress checks a proxy URL format.
func ValidateAddress(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid proxy URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("proxy URL must start with http://, https:// or socks5://")
	}
	if u.Host == "" {
		return errors.New("proxy URL has no host")
	}
	return nil
}

// Add inserts a new pool node.
func (c *Controller) Add(ctx context.Context, label, address string, enabled bool) (*store.ProxyEntry, error) {
	address = strings.TrimSpace(address)
	if err := ValidateAddress(address); err != nil {
		return nil, err
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = MaskAddress(address)
	}
	enc, err := c.box.Encrypt(address)
	if err != nil {
		return nil, err
	}
	e := &store.ProxyEntry{Label: label, AddressEnc: enc, AddressHint: MaskAddress(address), Enabled: enabled}
	if err := c.st.InsertProxyEntry(ctx, e); err != nil {
		return nil, err
	}
	c.Push(ctx)
	return e, nil
}

// Update edits label/address/enabled.
func (c *Controller) Update(ctx context.Context, id int64, label, address *string, enabled *bool) (*store.ProxyEntry, error) {
	e, err := c.st.GetProxyEntry(ctx, id)
	if err != nil {
		return nil, err
	}
	if label != nil {
		e.Label = strings.TrimSpace(*label)
	}
	if address != nil && strings.TrimSpace(*address) != "" {
		a := strings.TrimSpace(*address)
		if err := ValidateAddress(a); err != nil {
			return nil, err
		}
		enc, err := c.box.Encrypt(a)
		if err != nil {
			return nil, err
		}
		e.AddressEnc = enc
		e.AddressHint = MaskAddress(a)
		e.LastCheckOK = nil
		e.LastCheckError = ""
		e.EgressIP = ""
	}
	if enabled != nil {
		e.Enabled = *enabled
	}
	if err := c.st.UpdateProxyEntry(ctx, e); err != nil {
		return nil, err
	}
	c.Push(ctx)
	return e, nil
}

// Delete removes a pool node.
func (c *Controller) Delete(ctx context.Context, id int64) error {
	if err := c.st.DeleteProxyEntry(ctx, id); err != nil {
		return err
	}
	c.Push(ctx)
	return nil
}

// DecryptAddress returns the plaintext proxy URL of an entry.
func (c *Controller) DecryptAddress(e *store.ProxyEntry) string {
	if e == nil || e.AddressEnc == "" {
		return ""
	}
	plain, err := c.box.Decrypt(e.AddressEnc)
	if err != nil {
		return ""
	}
	return plain
}

// CheckResult is the outcome of one health check.
type CheckResult struct {
	ID        int64  `json:"id"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	EgressIP  string `json:"egress_ip,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Check proxies one request through the node and reports the egress IP.
func (c *Controller) Check(ctx context.Context, id int64) CheckResult {
	res := CheckResult{ID: id}
	e, err := c.st.GetProxyEntry(ctx, id)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	addr := c.DecryptAddress(e)
	pu, err := c.guard.ValidateProxyURL(ctx, addr)
	if err != nil {
		res.Error = err.Error()
		c.st.UpdateProxyEntryCheck(ctx, id, false, res.Error, 0, "")
		return res
	}
	client := c.guard.HTTPClientViaProxy(15*time.Second, pu)
	// Public IP echo endpoints (first success wins).
	endpoints := []string{"https://api.ipify.org?format=json", "https://ifconfig.me/ip"}
	start := time.Now()
	var lastErr error
	for _, ep := range endpoints {
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if rerr != nil {
			lastErr = rerr
			continue
		}
		req.Header.Set("User-Agent", "safeguard-next/1")
		resp, derr := client.Do(req)
		if derr != nil {
			lastErr = derr
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		ip := strings.TrimSpace(string(body))
		var js struct {
			IP string `json:"ip"`
		}
		if json.Unmarshal(body, &js) == nil && js.IP != "" {
			ip = js.IP
		}
		res.OK = true
		res.LatencyMS = time.Since(start).Milliseconds()
		res.EgressIP = ip
		res.Error = ""
		c.st.UpdateProxyEntryCheck(ctx, id, true, "", res.LatencyMS, ip)
		c.Push(ctx)
		return res
	}
	if lastErr == nil {
		lastErr = errors.New("check failed")
	}
	res.Error = lastErr.Error()
	c.st.UpdateProxyEntryCheck(ctx, id, false, res.Error, time.Since(start).Milliseconds(), "")
	c.Push(ctx)
	return res
}

// CurrentConfig builds the runner UpstreamProxyConfig from settings + pool.
func (c *Controller) CurrentConfig(ctx context.Context) (prodsandbox.UpstreamProxyConfig, error) {
	s := c.cfg()
	eg := s.Egress
	out := prodsandbox.UpstreamProxyConfig{RotateMode: eg.RotateMode}
	if eg.PrivateProxy != "" {
		out.PrivateProxies = []string{eg.PrivateProxy}
	}
	switch eg.Mode {
	case "blocked":
		out.Mode = prodsandbox.UpstreamProxyModeBlocked
		out.Reason = "egress blocked by settings"
		return out, nil
	case "direct":
		out.Mode = prodsandbox.UpstreamProxyModeDirect
		return out, nil
	case "proxy":
		if strings.TrimSpace(eg.GlobalProxy) == "" {
			return out, errors.New("egress mode=proxy requires global_proxy")
		}
		out.Mode = prodsandbox.UpstreamProxyModeProxy
		out.Proxies = []string{eg.GlobalProxy}
		return out, nil
	case "pool":
		entries, err := c.st.ListProxyEntries(ctx)
		if err != nil {
			return out, err
		}
		for _, e := range entries {
			if !e.Enabled {
				continue
			}
			if eg.SkipUnhealthy && e.LastCheckOK != nil && !*e.LastCheckOK {
				continue
			}
			addr := c.DecryptAddress(e)
			if addr == "" {
				continue
			}
			out.Proxies = append(out.Proxies, addr)
			out.ProxyIDs = append(out.ProxyIDs, fmt.Sprint(e.ID))
		}
		if len(out.Proxies) == 0 {
			out.Mode = prodsandbox.UpstreamProxyModeBlocked
			out.Reason = "no enabled healthy proxy pool entries"
			return out, nil
		}
		out.Mode = prodsandbox.UpstreamProxyModeProxy
		return out, nil
	}
	out.Mode = prodsandbox.UpstreamProxyModeDirect
	return out, nil
}

// Push computes the current upstream config and sends it to the runner.
// Returns the effective config (or an error). Safe to call when the runner is
// not configured (no-op).
func (c *Controller) Push(ctx context.Context) (prodsandbox.UpstreamProxyConfig, error) {
	cfg, err := c.CurrentConfig(ctx)
	// Always write platform sandbox policy files (even on error -> fail-closed
	// blocked config, never host direct) before returning any error.
	c.writePlatformPolicyFiles(cfg)
	if err != nil {
		return cfg, err
	}
	b, _ := json.Marshal(cfg)
	c.mu.Lock()
	same := string(b) == c.lastCfg
	c.mu.Unlock()
	var r Runner
	if c.runner != nil {
		r = c.runner()
	}
	if r == nil {
		return cfg, nil
	}
	if same {
		return cfg, nil
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := r.SetUpstreamProxy(pctx, cfg); err != nil {
		c.mu.Lock()
		c.lastErr = err.Error()
		c.mu.Unlock()
		return cfg, err
	}
	c.mu.Lock()
	c.lastCfg = string(b)
	c.lastPush = time.Now()
	c.lastErr = ""
	c.mu.Unlock()
	return cfg, nil
}

// Status reports the last push state for the API.
func (c *Controller) Status() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]any{"pushed": !c.lastPush.IsZero(), "last_error": c.lastErr}
	if !c.lastPush.IsZero() {
		out["last_push_at"] = c.lastPush.UTC().Format(time.RFC3339)
	}
	return out
}

// StartPusher periodically pushes configuration (proxy health / rotation).
func (c *Controller) StartPusher(ctx context.Context) {
	go func() {
		t := time.NewTicker(60 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = c.Push(ctx)
			}
		}
	}()
}
