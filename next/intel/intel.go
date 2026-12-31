// Package intel implements host-side external intelligence lookups used by the
// agent through the orch-intel helper (file-bridge broker) and by the settings
// page's "test" buttons: web search (DuckDuckGo / Brave / Tavily / Keenable),
// Shodan and FOFA.
//
// Credentials never leave the host: requests are made by this package, results
// are plain data, and error messages are scrubbed of keys.
package intel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	normatool "github.com/Autumn-27/norma/tool"

	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/settings"
)

// Result is one normalized lookup hit.
type Result struct {
	Provider string `json:"provider"`
	Title    string `json:"title,omitempty"`
	URL      string `json:"url,omitempty"`
	Snippet  string `json:"snippet,omitempty"`
	Host     string `json:"host,omitempty"`
	IP       string `json:"ip,omitempty"`
	Port     string `json:"port,omitempty"`
	Banner   string `json:"banner,omitempty"`
}

// Service performs intelligence lookups with the current settings.
type Service struct {
	guard *netguard.Guard
	cfg   func() settings.Settings

	overrideMu sync.RWMutex
	override   *settings.Settings
}

func (s *Service) current() settings.Settings {
	s.overrideMu.RLock()
	ov := s.override
	s.overrideMu.RUnlock()
	if ov != nil {
		return *ov
	}
	return s.cfg()
}

// New builds a Service reading settings through cfg.
func New(guard *netguard.Guard, cfg func() settings.Settings) *Service {
	if guard == nil {
		guard = netguard.New()
	}
	return &Service{guard: guard, cfg: cfg}
}

const maxBodyBytes = 8 << 20

func (s *Service) httpClient(proxy string, timeout time.Duration) (*http.Client, error) {
	if strings.TrimSpace(proxy) != "" {
		pu, err := s.guard.ValidateProxyURL(context.Background(), proxy)
		if err != nil {
			return nil, fmt.Errorf("proxy: %w", err)
		}
		return s.guard.HTTPClientViaProxy(timeout, pu), nil
	}
	return s.guard.HTTPClient(timeout), nil
}

var intelTTLCache = struct {
	mu     sync.Mutex
	items  map[string]intelCacheEntry
	flight map[string]chan struct{}
}{items: map[string]intelCacheEntry{}, flight: map[string]chan struct{}{}}

type intelCacheEntry struct {
	res []Result
	exp time.Time
}

func intelCached(key string, ttl time.Duration, fn func() ([]Result, error)) ([]Result, error) {
	now := time.Now()
	intelTTLCache.mu.Lock()
	if e, ok := intelTTLCache.items[key]; ok && now.Before(e.exp) {
		out := append([]Result(nil), e.res...)
		intelTTLCache.mu.Unlock()
		return out, nil
	}
	if ch, running := intelTTLCache.flight[key]; running {
		intelTTLCache.mu.Unlock()
		<-ch
		intelTTLCache.mu.Lock()
		if e, ok := intelTTLCache.items[key]; ok && time.Now().Before(e.exp) {
			out := append([]Result(nil), e.res...)
			intelTTLCache.mu.Unlock()
			return out, nil
		}
		// Previous flight failed: run once ourselves without infinite recursion.
		intelTTLCache.flight[key] = make(chan struct{})
		fch := intelTTLCache.flight[key]
		intelTTLCache.mu.Unlock()
		res, err := fn()
		intelTTLCache.mu.Lock()
		if err == nil && len(res) > 0 {
			intelTTLCache.items[key] = intelCacheEntry{res: res, exp: time.Now().Add(ttl)}
		}
		close(fch)
		delete(intelTTLCache.flight, key)
		intelTTLCache.mu.Unlock()
		return res, err
	}
	ch := make(chan struct{})
	intelTTLCache.flight[key] = ch
	intelTTLCache.mu.Unlock()

	res, err := fn()
	intelTTLCache.mu.Lock()
	if err == nil && len(res) > 0 {
		// Opportunistic cap to keep memory bounded.
		if len(intelTTLCache.items) > 2048 {
			for k, v := range intelTTLCache.items {
				if time.Now().After(v.exp) {
					delete(intelTTLCache.items, k)
				}
			}
		}
		intelTTLCache.items[key] = intelCacheEntry{res: res, exp: now.Add(ttl)}
	}
	close(ch)
	delete(intelTTLCache.flight, key)
	intelTTLCache.mu.Unlock()
	return res, err
}

func (s *Service) WebSearch(ctx context.Context, query string, limit int) ([]Result, error) {
	return intelCached(fmt.Sprintf("web|%s|%d", strings.ToLower(strings.TrimSpace(query)), limit), 15*time.Minute, func() ([]Result, error) {
		return s.webSearchUncached(ctx, query, limit)
	})
}

func (s *Service) ShodanSearch(ctx context.Context, query string, page int) ([]Result, error) {
	return intelCached(fmt.Sprintf("shsearch|%s|%d", strings.ToLower(strings.TrimSpace(query)), page), 15*time.Minute, func() ([]Result, error) {
		return s.shodanSearchUncached(ctx, query, page)
	})
}

func (s *Service) ShodanHost(ctx context.Context, ip string) ([]Result, error) {
	return intelCached("shhost|"+strings.TrimSpace(ip), 15*time.Minute, func() ([]Result, error) {
		return s.shodanHostUncached(ctx, ip)
	})
}

func (s *Service) FofaSearch(ctx context.Context, query string, size int) ([]Result, error) {
	return intelCached(fmt.Sprintf("fofa|%s|%d", strings.TrimSpace(query), size), 15*time.Minute, func() ([]Result, error) {
		return s.fofaSearchUncached(ctx, query, size)
	})
}

// --- Web search ---

// WebSearch runs a web search with the configured provider.
func (s *Service) webSearchUncached(ctx context.Context, query string, limit int) ([]Result, error) {
	cfg := s.current().Intel.WebSearch
	if !cfg.Enabled {
		return nil, errors.New("web search is disabled in settings")
	}
	if limit <= 0 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("query is required")
	}
	// The norma WebSearchProbe builds its own client; validate the proxy host
	// with the guard first so a proxy pointing at a metadata IP is rejected.
	if strings.TrimSpace(cfg.Proxy) != "" {
		if _, err := s.guard.ValidateProxyURL(ctx, cfg.Proxy); err != nil {
			return nil, fmt.Errorf("proxy: %w", err)
		}
	}
	ncfg := normatool.WebSearchConfig{
		Backend:        cfg.Provider,
		BraveAPIKey:    cfg.BraveKey,
		TavilyAPIKey:   cfg.TavilyKey,
		KeenableAPIKey: cfg.KeenableKey,
		KeenableTitle:  cfg.KeenableTitle,
		Proxy:          cfg.Proxy,
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	hits, err := normatool.WebSearchProbe(cctx, ncfg, query, limit)
	if err != nil {
		return nil, scrubErr(err, cfg.BraveKey, cfg.TavilyKey, cfg.KeenableKey)
	}
	out := make([]Result, 0, len(hits))
	for _, h := range hits {
		out = append(out, Result{Provider: "web_search", Title: h.Title, URL: h.URL, Snippet: h.Description})
	}
	return out, nil
}

// --- Shodan ---

// ShodanEndpoint can be overridden in tests.
var ShodanEndpoint = "https://api.shodan.io"
var ShodanInternetDBEndpoint = "https://internetdb.shodan.io"

var reKeyParam = regexp.MustCompile(`(?i)([?&]key=)[^&\s"]+`)

func scrubErr(err error, keys ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, k, "***")
		msg = strings.ReplaceAll(msg, url.QueryEscape(k), "***")
	}
	msg = reKeyParam.ReplaceAllString(msg, "${1}***")
	return errors.New(msg)
}

func (s *Service) getJSON(ctx context.Context, client *http.Client, u string, out any, keys ...string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return scrubErr(err, keys...)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "safeguard-next")
	resp, err := client.Do(req)
	if err != nil {
		return scrubErr(err, keys...)
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if rerr != nil {
		return scrubErr(rerr, keys...)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return scrubErr(fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg), keys...)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return scrubErr(fmt.Errorf("decode response: %w", err), keys...)
	}
	return nil
}

// ShodanSearch searches Shodan hosts.
func (s *Service) shodanSearchUncached(ctx context.Context, query string, page int) ([]Result, error) {
	cfg := s.current().Intel.Shodan
	if !cfg.Enabled {
		return nil, errors.New("shodan is disabled in settings")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("shodan API key is not set")
	}
	if page <= 0 {
		page = 1
	}
	client, err := s.httpClient(cfg.Proxy, 45*time.Second)
	if err != nil {
		return nil, err
	}
	u := fmt.Sprintf("%s/shodan/host/search?key=%s&query=%s&page=%d", ShodanEndpoint, url.QueryEscape(cfg.APIKey), url.QueryEscape(query), page)
	var payload struct {
		Matches []struct {
			IPStr     string   `json:"ip_str"`
			Port      int      `json:"port"`
			Hostnames []string `json:"hostnames"`
			Product   string   `json:"product"`
			Org       string   `json:"org"`
			Data      string   `json:"data"`
			Title     string   `json:"title"`
		} `json:"matches"`
		Total int `json:"total"`
	}
	if err := s.getJSON(ctx, client, u, &payload, cfg.APIKey); err != nil {
		return nil, err
	}
	out := make([]Result, 0, len(payload.Matches))
	for _, m := range payload.Matches {
		host := ""
		if len(m.Hostnames) > 0 {
			host = m.Hostnames[0]
		}
		banner := strings.TrimSpace(m.Data)
		if r := []rune(banner); len(r) > 400 {
			banner = string(r[:400]) + "…"
		}
		title := m.Title
		if title == "" {
			title = m.Product
		}
		if title == "" {
			title = m.IPStr
		}
		out = append(out, Result{Provider: "shodan", Title: title, Snippet: banner, IP: m.IPStr, Port: fmt.Sprint(m.Port), Host: host,
			URL: fmt.Sprintf("https://www.shodan.io/host/%s", m.IPStr)})
	}
	return out, nil
}

// ShodanHost fetches one host's details.
func (s *Service) shodanHostUncached(ctx context.Context, ip string) ([]Result, error) {
	cfg := s.current().Intel.Shodan
	if !cfg.Enabled {
		return nil, errors.New("shodan is disabled in settings")
	}
	client, err := s.httpClient(cfg.Proxy, 45*time.Second)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.APIKey) != "" {
		var payload struct {
			IPStr     string   `json:"ip_str"`
			Hostnames []string `json:"hostnames"`
			Ports     []int    `json:"ports"`
			Org       string   `json:"org"`
			OS        string   `json:"os"`
		}
		u := fmt.Sprintf("%s/shodan/host/%s?key=%s", ShodanEndpoint, url.PathEscape(ip), url.QueryEscape(cfg.APIKey))
		if err := s.getJSON(ctx, client, u, &payload, cfg.APIKey); err != nil {
			return nil, err
		}
		ports := make([]string, 0, len(payload.Ports))
		for _, p := range payload.Ports {
			ports = append(ports, fmt.Sprint(p))
		}
		return []Result{{Provider: "shodan", Title: payload.IPStr, IP: payload.IPStr, Host: strings.Join(payload.Hostnames, ","),
			Port: strings.Join(ports, ","), Snippet: strings.TrimSpace(payload.Org + " " + payload.OS),
			URL: fmt.Sprintf("https://www.shodan.io/host/%s", payload.IPStr)}}, nil
	}
	// No key: InternetDB (keyless).
	var payload struct {
		IP        string   `json:"ip"`
		Ports     []int    `json:"ports"`
		Hostnames []string `json:"hostnames"`
		Tags      []string `json:"tags"`
		Cpes      []string `json:"cpes"`
		Vulns     []string `json:"vulns"`
	}
	u := fmt.Sprintf("%s/%s", ShodanInternetDBEndpoint, url.PathEscape(ip))
	if err := s.getJSON(ctx, client, u, &payload); err != nil {
		return nil, err
	}
	ports := make([]string, 0, len(payload.Ports))
	for _, p := range payload.Ports {
		ports = append(ports, fmt.Sprint(p))
	}
	return []Result{{Provider: "shodan-internetdb", Title: payload.IP, IP: payload.IP, Port: strings.Join(ports, ","),
		Host: strings.Join(payload.Hostnames, ","), Snippet: strings.Join(payload.Tags, " ") + " vulns:" + strings.Join(payload.Vulns, ",")}}, nil
}

// ShodanInfo tests the key and returns the plan/credits summary.
func (s *Service) ShodanInfo(ctx context.Context) (string, error) {
	cfg := s.current().Intel.Shodan
	if cfg.APIKey == "" {
		return "", errors.New("shodan API key is not set")
	}
	client, err := s.httpClient(cfg.Proxy, 20*time.Second)
	if err != nil {
		return "", err
	}
	var payload struct {
		Plan         string `json:"plan"`
		QueryCredits int    `json:"query_credits"`
		ScanCredits  int    `json:"scan_credits"`
	}
	u := fmt.Sprintf("%s/api-info?key=%s", ShodanEndpoint, url.QueryEscape(cfg.APIKey))
	if err := s.getJSON(ctx, client, u, &payload, cfg.APIKey); err != nil {
		return "", err
	}
	return fmt.Sprintf("plan=%s query_credits=%d scan_credits=%d", payload.Plan, payload.QueryCredits, payload.ScanCredits), nil
}

// --- FOFA ---

// FofaEndpoint can be overridden in tests.
var FofaEndpoint = "https://fofa.info"

// FofaSearch runs a FOFA query.
func (s *Service) fofaSearchUncached(ctx context.Context, query string, size int) ([]Result, error) {
	cfg := s.current().Intel.Fofa
	if !cfg.Enabled {
		return nil, errors.New("fofa is disabled in settings")
	}
	if cfg.Email == "" || cfg.APIKey == "" {
		return nil, errors.New("fofa email/API key is not set")
	}
	if size <= 0 {
		size = 10
	}
	if size > 50 {
		size = 50
	}
	client, err := s.httpClient(cfg.Proxy, 45*time.Second)
	if err != nil {
		return nil, err
	}
	u := fmt.Sprintf("%s/api/v1/search/all?email=%s&key=%s&qbase64=%s&size=%d&fields=host,ip,port,protocol,title,server",
		FofaEndpoint, url.QueryEscape(cfg.Email), url.QueryEscape(cfg.APIKey),
		url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(query))), size)
	var payload struct {
		Error   bool    `json:"error"`
		ErrMsg  string  `json:"errmsg"`
		Results [][]any `json:"results"`
	}
	if err := s.getJSON(ctx, client, u, &payload, cfg.APIKey); err != nil {
		return nil, err
	}
	if payload.Error {
		return nil, scrubErr(errors.New("fofa: "+payload.ErrMsg), cfg.APIKey)
	}
	out := make([]Result, 0, len(payload.Results))
	for _, row := range payload.Results {
		str := func(i int) string {
			if i < len(row) && row[i] != nil {
				return strings.TrimSpace(fmt.Sprint(row[i]))
			}
			return ""
		}
		out = append(out, Result{Provider: "fofa", Host: str(0), IP: str(1), Port: str(2), Title: str(4), Snippet: strings.TrimSpace(str(3) + " " + str(5)), URL: str(0)})
	}
	return out, nil
}

// FofaInfo tests the credentials.
func (s *Service) FofaInfo(ctx context.Context) (string, error) {
	cfg := s.current().Intel.Fofa
	if cfg.Email == "" || cfg.APIKey == "" {
		return "", errors.New("fofa email/API key is not set")
	}
	client, err := s.httpClient(cfg.Proxy, 20*time.Second)
	if err != nil {
		return "", err
	}
	u := fmt.Sprintf("%s/api/v1/info/my?email=%s&key=%s", FofaEndpoint, url.QueryEscape(cfg.Email), url.QueryEscape(cfg.APIKey))
	var payload struct {
		Error    bool   `json:"error"`
		ErrMsg   string `json:"errmsg"`
		Username string `json:"username"`
		VipLevel int    `json:"vip_level"`
	}
	if err := s.getJSON(ctx, client, u, &payload, cfg.APIKey); err != nil {
		return "", err
	}
	if payload.Error {
		return "", scrubErr(errors.New("fofa: "+payload.ErrMsg), cfg.APIKey)
	}
	return fmt.Sprintf("user=%s vip_level=%d", payload.Username, payload.VipLevel), nil
}

// TestProvider runs a lightweight connectivity check for one provider using a
// candidate settings snapshot (does not persist).
func (s *Service) TestProvider(ctx context.Context, provider string, candidate settings.Settings) (string, error) {
	s.overrideMu.Lock()
	s.override = &candidate
	s.overrideMu.Unlock()
	defer func() {
		s.overrideMu.Lock()
		s.override = nil
		s.overrideMu.Unlock()
	}()
	switch provider {
	case "web_search":
		res, err := s.WebSearch(ctx, "safeguard test", 1)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("web search ok: %d result(s)", len(res)), nil
	case "shodan":
		return s.ShodanInfo(ctx)
	case "fofa":
		return s.FofaInfo(ctx)
	}
	return "", fmt.Errorf("unknown provider %q", provider)
}

// Execute runs one intel command (used by the file-bridge broker).
// cmd is one of: "web_search <q>", "shodan search <q>", "shodan host <ip>",
// "shodan info", "fofa <q>".
func (s *Service) Execute(ctx context.Context, cmd string) (string, error) {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return "", errors.New("usage: web_search <q> | shodan search <q> | shodan host <ip> | shodan info | fofa <q>")
	}
	var (
		res []Result
		err error
	)
	switch fields[0] {
	case "web_search", "search":
		q := strings.Join(fields[1:], " ")
		if strings.TrimSpace(q) == "" {
			return "", errors.New("usage: web_search <q>")
		}
		res, err = s.WebSearch(ctx, q, 8)
	case "shodan":
		if len(fields) < 2 {
			return "", errors.New("usage: shodan search <q> | shodan host <ip> | shodan info")
		}
		switch fields[1] {
		case "search":
			q := strings.Join(fields[2:], " ")
			if strings.TrimSpace(q) == "" {
				return "", errors.New("usage: shodan search <q>")
			}
			res, err = s.ShodanSearch(ctx, q, 1)
		case "host":
			if len(fields) < 3 {
				return "", errors.New("usage: shodan host <ip>")
			}
			res, err = s.ShodanHost(ctx, fields[2])
		case "info":
			var info string
			info, err = s.ShodanInfo(ctx)
			if err != nil {
				return "", err
			}
			return info, nil
		default:
			return "", fmt.Errorf("unknown shodan subcommand %q", fields[1])
		}
	case "fofa":
		q := strings.Join(fields[1:], " ")
		if strings.TrimSpace(q) == "" {
			return "", errors.New("usage: fofa '<query>'")
		}
		res, err = s.FofaSearch(ctx, q, 10)
	default:
		return "", fmt.Errorf("unknown intel command %q", fields[0])
	}
	if err != nil {
		return "", err
	}
	if res == nil {
		res = []Result{}
	}
	b, _ := json.Marshal(res)
	return string(b), nil
}
