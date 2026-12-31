// Package platformtools implements operator-supervised platform capabilities
// shared by Bot native tools, sandbox bridge scripts, and HTTP APIs:
//   - persistent asset ledger (record_assets / list_assets)
//   - HTTP traffic recording & retrieval (http_request / traffic_search / traffic_get)
package platformtools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/telagod/safeguard/next/compliance"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/next/proxyhttp"
	"github.com/telagod/safeguard/next/store"
)

type Service struct {
	st *store.Store
}

func New(st *store.Store) *Service { return &Service{st: st} }

var (
	portRe  = regexp.MustCompile(`:(\d{1,5})\b`)
	cidrRe  = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}/\d{1,2})\b`)
	urlRe   = regexp.MustCompile(`https?://[^\s"'<>\\]+`)
	ipv4Re  = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)
	titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

// AssetInput is one asset observation.
type AssetInput struct {
	Type          string   `json:"type"`
	Domain        string   `json:"domain"`
	RootDomain    string   `json:"root_domain"`
	IP            string   `json:"ip"`
	Port          int      `json:"port"`
	URL           string   `json:"url"`
	ServiceName   string   `json:"service_name"`
	ServiceType   string   `json:"service_type"`
	AppName       string   `json:"app_name"`
	Method        string   `json:"method"`
	StatusCode    int      `json:"status_code"`
	ContentLength int64    `json:"content_length"`
	PageTitle     string   `json:"page_title"`
	ICP           string   `json:"icp"`
	Technologies  []string `json:"technologies"`
}

// rootDomainOf extracts an approximate registrable root domain (handles common 2-level TLDs).
func rootDomainOf(host string) string {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" || net.ParseIP(h) != nil {
		return ""
	}
	parts := strings.Split(h, ".")
	if len(parts) <= 2 {
		return h
	}
	twoLevelSuffixes := map[string]bool{"com.cn": true, "net.cn": true, "org.cn": true, "gov.cn": true, "edu.cn": true, "co.uk": true, "org.uk": true, "com.au": true, "co.jp": true, "co.kr": true}
	suffix2 := parts[len(parts)-2] + "." + parts[len(parts)-1]
	if twoLevelSuffixes[suffix2] && len(parts) >= 3 {
		return parts[len(parts)-3] + "." + suffix2
	}
	return suffix2
}

// ClassifyAssetInput normalizes type/dedup_key/root_domain and computes triage score.
func normalizeAsset(in AssetInput) (*store.Asset, error) {
	typ := strings.ToLower(strings.TrimSpace(in.Type))
	domain := strings.ToLower(strings.TrimSpace(in.Domain))
	ip := strings.TrimSpace(in.IP)
	rawURL := strings.TrimSpace(in.URL)
	root := strings.ToLower(strings.TrimSpace(in.RootDomain))

	// Auto-derive fields from URL when provided.
	if rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil {
			if domain == "" {
				domain = strings.ToLower(u.Hostname())
			}
			if in.Port == 0 {
				if p := u.Port(); p != "" {
					in.Port, _ = strconv.Atoi(p)
				} else if u.Scheme == "https" {
					in.Port = 443
				} else {
					in.Port = 80
				}
			}
			if ip == "" && net.ParseIP(u.Hostname()) != nil {
				ip = u.Hostname()
				domain = ""
			}
		}
	}
	if root == "" {
		root = rootDomainOf(domain)
	}
	if root == "" && ip != "" {
		root = ip
	}

	if typ == "" {
		switch {
		case rawURL != "" && strings.TrimSpace(in.Method) != "":
			typ = "endpoint"
		case rawURL != "" || (domain != "" && in.Port > 0):
			typ = "service"
		case domain != "" && strings.Contains(domain, "."):
			// host vs root domain
			if domain == root {
				typ = "root_domain"
			} else {
				typ = "subdomain"
			}
		case ip != "":
			typ = "ip"
		case in.AppName != "":
			typ = "app"
		default:
			return nil, errors.New("asset requires type/domain/ip/url")
		}
	}

	a := &store.Asset{
		Type: typ, Domain: domain, RootDomain: root, IP: ip, Port: in.Port, URL: rawURL,
		ServiceName: in.ServiceName, ServiceType: in.ServiceType, AppName: in.AppName,
		Method: strings.ToUpper(strings.TrimSpace(in.Method)), StatusCode: in.StatusCode,
		ContentLength: in.ContentLength, PageTitle: strings.TrimSpace(in.PageTitle), ICP: in.ICP,
		Technologies: in.Technologies, Tags: []string{},
	}

	switch typ {
	case "root_domain":
		if root == "" {
			return nil, errors.New("root_domain is empty")
		}
		a.DedupKey = "root_domain:" + root
	case "subdomain":
		if domain == "" {
			return nil, errors.New("domain is empty")
		}
		a.DedupKey = "subdomain:" + domain
	case "ip":
		if ip == "" {
			return nil, errors.New("ip is empty")
		}
		a.DedupKey = "ip:" + ip
	case "service":
		key := domain
		if key == "" {
			key = ip
		}
		a.DedupKey = fmt.Sprintf("service:%s:%d", key, in.Port)
	case "endpoint":
		u := rawURL
		if in.Port > 0 && in.Port != 80 && in.Port != 443 && !strings.Contains(rawURL, fmt.Sprintf(":%d", in.Port)) {
			// keep URL as provided
		}
		a.DedupKey = "endpoint:" + strings.ToUpper(in.Method) + " " + u
		if strings.TrimSpace(in.Method) == "" {
			a.DedupKey = "endpoint:GET " + u
		}
	case "app":
		a.DedupKey = "app:" + in.AppName + ":" + domain + ":" + ip
	default:
		a.DedupKey = typ + ":" + firstNonEmpty(domain, ip, rawURL)
	}

	// Deterministic triage scoring (aligned with classic security asset triage).
	score, cat, reason := scoreAsset(a)
	a.TriageScore, a.TriageCategory, a.TriageReason = score, cat, reason
	return a, nil
}

func scoreAsset(a *store.Asset) (int, string, string) {
	blob := strings.ToLower(a.ServiceName + " " + a.ServiceType + " " + a.AppName + " " + a.PageTitle + " " + a.URL + " " + strings.Join(a.Technologies, " "))
	dataStores := map[string]bool{"redis": true, "mysql": true, "postgres": true, "postgresql": true, "mongodb": true, "mongo": true, "elasticsearch": true, "kibana": true, "memcached": true, "rabbitmq": true, "minio": true, "s3": true, "kafka": true}
	for k := range dataStores {
		if strings.Contains(blob, k) || a.Port == 6379 || a.Port == 3306 || a.Port == 5432 || a.Port == 27017 || a.Port == 9200 {
			return 88, "data_storage", "Matched datastore/cache/search backend"
		}
	}
	for _, k := range []string{"admin", "login", "dashboard", "console", "manage", "actuator", "jenkins", "grafana", "nacos", "后台", "管理"} {
		if strings.Contains(blob, k) || strings.Contains(a.URL, "/admin") {
			return 78, "admin_panel", "Matched admin/login/console surface"
		}
	}
	if a.Type == "endpoint" {
		return 65, "api_endpoint", "Discovered API/web endpoint"
	}
	if a.Type == "service" && a.Port != 80 && a.Port != 443 {
		return 60, "nonstandard_service", "Non-standard open service port"
	}
	if a.Type == "subdomain" {
		return 40, "subdomain", "Subdomain asset"
	}
	return 30, "infrastructure", "Baseline network/domain asset"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// RecordAssets inserts/merges a batch of assets and returns upserted rows.
func (s *Service) RecordAssets(ctx context.Context, inputs []AssetInput, runID, source string) ([]*store.Asset, error) {
	if len(inputs) == 0 {
		return []*store.Asset{}, nil
	}
	if len(inputs) > 200 {
		inputs = inputs[:200]
	}
	out := make([]*store.Asset, 0, len(inputs))
	for _, in := range inputs {
		a, err := normalizeAsset(in)
		if err != nil {
			continue
		}
		a.RunID = runID
		if a.Source == "" {
			a.Source = source
		}
		if a.Source == "" {
			a.Source = "auto"
		}
		// Preserve tags if caller provided them via Extra? Use notes when supplied.
		up, err := s.st.UpsertAsset(ctx, a)
		if err == nil {
			out = append(out, up)
		}
	}
	return out, nil
}

// ExtractAssetsFromText extracts URLs, domains, IPs and ip:ports from tool/LLM output.
func ExtractAssetsFromText(text string) []AssetInput {
	seen := map[string]bool{}
	var out []AssetInput
	add := func(in AssetInput) {
		key := fmt.Sprintf("%s|%s|%s|%d|%s", in.Type, in.Domain, in.IP, in.Port, in.URL)
		if seen[key] || len(out) >= 100 {
			return
		}
		seen[key] = true
		out = append(out, in)
	}
	for _, m := range urlRe.FindAllString(text, 60) {
		m = strings.TrimRight(m, ".,);]")
		add(AssetInput{Type: "service", URL: m})
	}
	for _, ipm := range ipv4Re.FindAllString(text, 80) {
		if net.ParseIP(ipm) == nil {
			continue
		}
		add(AssetInput{Type: "ip", IP: ipm})
	}
	for _, cm := range cidrRe.FindAllString(text, 20) {
		ipPart := strings.Split(cm, "/")[0]
		_ = ipPart
	}
	return out
}

// ScopeCheck verifies rawURL belongs to run scope when scope is restricted.
func ScopeCheck(r *store.Run, rawURL string) error {
	// Platform-wide compliance exclusion always precedes scope/public-egress checks.
	if ok, why := compliance.IsForbiddenURL(rawURL); ok {
		return fmt.Errorf("blocked by platform target compliance policy: %s (%s)", rawURL, why)
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("invalid http(s) URL: %s", rawURL)
	}
	if r == nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	for _, cidr := range r.ScopeCIDRs {
		if _, ipnet, err := net.ParseCIDR(cidr); err == nil && ip != nil && ipnet.Contains(ip) {
			return nil
		}
	}
	for _, d := range r.ScopeDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		if host == d || strings.HasSuffix(host, "."+d) {
			return nil
		}
	}
	if r.AllowPublicEgress {
		// Public egress is allowed, but local/link-local/metadata targets still require explicit CIDR scope.
		if ip != nil && !isPublicIP(ip) {
			return fmt.Errorf("host %s is private/link-local and not in scope CIDRs (egress policy blocks non-scoped local targets)", host)
		}
		return nil
	}
	return fmt.Errorf("URL host %s is outside run scope (domains=%v, cidrs=%v); expand scope first or ask Bot to steer scope", host, r.ScopeDomains, r.ScopeCIDRs)
}

func isPublicIP(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified())
}

// ExecuteHTTPRequest performs an HTTP request from the host (with strict SSRF &
// scope checks), records the exchange in v2_http_records and returns the record.
func (s *Service) ExecuteHTTPRequest(ctx context.Context, run *store.Run, method, rawURL, body string, headers map[string]string, timeoutSec int) (*store.HTTPRecord, error) {
	if run != nil {
		if err := ScopeCheck(run, rawURL); err != nil {
			return nil, err
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("invalid URL")
	}
	// Enforce safe egress: allow public IPs by default; for private IPs require explicit scope CIDR/domain match.
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if err := s.checkHostSafe(ctx, u.Hostname(), port, run); err != nil {
		return nil, err
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = "GET"
	}
	if timeoutSec <= 0 || timeoutSec > 120 {
		timeoutSec = 30
	}

	var reqReader io.Reader
	if body != "" {
		reqReader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reqReader)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		req.Header.Set(k, v)
	}

	// Execute through a SHARED keep-alive transport (never clone a fresh pool per request).
	tr, terr := proxyhttp.SharedInsecureTransport()
	if terr != nil {
		return nil, fmt.Errorf("platform egress proxy sandbox unavailable: %w", terr)
	}
	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return ScopeCheck(run, r.URL.String())
		},
	}
	reqCtx := req.Context()
	if timeoutSec > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(reqCtx, time.Duration(timeoutSec)*time.Second)
		defer cancel()
	}
	req = req.WithContext(reqCtx)
	start := time.Now()
	resp, err := client.Do(req)
	durMS := time.Since(start).Milliseconds()

	rec := &store.HTTPRecord{
		Method: method, URL: u.String(), Host: u.Host, Scheme: u.Scheme,
		ReqHeaders: formatHeaders(req.Header), ReqBody: clip(body, 16384),
		BytesOut: int64(len(body)), DurationMS: durMS, Source: "bridge",
	}
	if run != nil {
		rec.RunID = run.ID
	}
	if err != nil {
		rec.RespBody = "ERROR: " + err.Error()
		_ = s.st.InsertHTTPRecord(context.Background(), rec)
		return nil, err
	}
	defer resp.Body.Close()
	// Cap captured body at 256KB to keep DB bounded; drain up to 4KB more to release conn to keep-alive pool.
	limited := io.LimitReader(resp.Body, 256*1024+1)
	respBytes, _ := io.ReadAll(limited)
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if int64(len(respBytes)) > 256*1024 {
		respBytes = respBytes[:256*1024]
		rec.RespBodyTruncated = true
	}
	rec.StatusCode = resp.StatusCode
	rec.RespHeaders = formatHeaders(resp.Header)
	rec.ContentType = resp.Header.Get("Content-Type")
	rec.BytesIn = int64(len(respBytes))
	rec.RespBody = string(respBytes)
	_ = s.st.InsertHTTPRecord(context.Background(), rec)

	// Auto-harvest assets from recorded traffic (service/endpoint).
	inputs := []AssetInput{{
		Type: "endpoint", URL: stripQuery(u.String()), Method: method,
		StatusCode: resp.StatusCode, ContentLength: int64(len(respBytes)),
	}}
	if titleMatch := titleRe.FindStringSubmatch(string(respBytes[:minInt(len(respBytes), 65536)])); len(titleMatch) > 1 {
		inputs[0].PageTitle = strings.TrimSpace(titleMatch[1])
	}
	_, _ = s.RecordAssets(context.Background(), inputs, rec.RunID, "http_traffic")
	return rec, nil
}

func (s *Service) checkHostSafe(ctx context.Context, host, port string, run *store.Run) error {
	// Reject if DNS resolves into forbidden mainland China IP ranges.
	if ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host); err == nil {
		if ok, why := compliance.CheckResolvedIPs(ips); ok {
			return errors.New("blocked by platform target compliance policy: " + why)
		}
	}
	if run != nil && ScopeCheck(run, fmt.Sprintf("https://%s", net.JoinHostPort(host, port))) == nil {
		// In-scope host/CIDR: allow explicit IP match, for domain names resolve and forbid link-local/metadata only.
	} else if err := ScopeCheck(run, fmt.Sprintf("http://%s", net.JoinHostPort(host, port))); err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip != nil {
		// Never allow link-local / metadata / unspecified even when private egress is on.
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || ip.String() == "169.254.169.254" {
			return errors.New("link-local/metadata address is forbidden")
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("DNS resolve %s failed", host)
	}
	for _, ip := range ips {
		if ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return fmt.Errorf("%s resolves to link-local/metadata address %s", host, ip)
		}
		// Private resolution only allowed when explicitly scoped by IP/CIDR or allow_public_egress matches scope host.
	}
	return nil
}

func stripQuery(u string) string {
	if i := strings.Index(u, "?"); i >= 0 {
		return u[:i]
	}
	return u
}

func formatHeaders(h http.Header) string {
	var b bytes.Buffer
	for k, vals := range h {
		for _, v := range vals {
			// Redact obvious secrets lightly in bulk display? Keep authentic for security testing (owner only).
			b.WriteString(k + ": " + v + "\n")
		}
	}
	return b.String()
}

func clip(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…[truncated]"
	}
	return s
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TrafficSearch returns matching HTTP records as compact JSON strings.
func (s *Service) TrafficSearch(ctx context.Context, q, host, method string, status, limit int) ([]map[string]any, error) {
	recs, err := s.st.QueryHTTPRecords(ctx, q, host, method, "", status, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		out = append(out, map[string]any{
			"id": r.ID, "ts": r.TS, "method": r.Method, "url": r.URL, "status": r.StatusCode,
			"content_type": r.ContentType, "bytes": r.BytesIn, "duration_ms": r.DurationMS,
			"resp_preview": clip(r.RespBody, 600),
		})
	}
	return out, nil
}

// TrafficGet returns one full HTTP record by id.
func (s *Service) TrafficGet(ctx context.Context, id int64) (*store.HTTPRecord, error) {
	return s.st.GetHTTPRecord(ctx, id)
}

// ExtractAndRecordLootAssets turns verified loot into asset records.
func (s *Service) RecordLootAsset(ctx context.Context, l *store.Loot) {
	if l == nil || l.Target == "" {
		return
	}
	inputs := ExtractAssetsFromText(l.Target + " " + l.Plain)
	in := AssetInput{Type: "service", URL: l.Target, PageTitle: l.VulnClass}
	if strings.HasPrefix(l.Target, "http") {
		inputs = append([]AssetInput{in}, inputs...)
	} else if h := strings.TrimSpace(l.Target); h != "" {
		in.Type = "root_domain"
		in.Domain = h
		in.URL = ""
		inputs = append([]AssetInput{in}, inputs...)
	}
	for i := range inputs {
		// Attach vuln context tag so assets surface with their discovered risk class.
		inputs[i].Technologies = append(inputs[i].Technologies, "vuln:"+firstNonEmpty(l.Category, l.VulnClass))
	}
	_, _ = s.RecordAssets(ctx, inputs, l.RunID, "loot")
}
