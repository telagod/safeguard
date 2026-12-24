package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
)

var fofaAPIBase = "https://fofa.info"

const (
	fofaFields        = "host,ip,port,protocol,domain,title,server,icp"
	fofaMaxResults    = 5000
	fofaPreviewMax    = 100
	fofaToolMax       = 50
	fofaDefaultPage   = 100
	fofaClientTimeout = 25 * time.Second
	fofaMaxBodyBytes  = 4 << 20
)

type fofaRow struct {
	Host     string `json:"host"`
	IP       string `json:"ip"`
	Port     string `json:"port"`
	Protocol string `json:"protocol"`
	Domain   string `json:"domain"`
	Title    string `json:"title"`
	Server   string `json:"server"`
	ICP      string `json:"icp,omitempty"`
}

type fofaSearchResp struct {
	Error   bool       `json:"error"`
	Errmsg  string     `json:"errmsg"`
	Mode    string     `json:"mode"`
	Size    int        `json:"size"`
	Results [][]string `json:"results"`
}

type fofaAccountInfo struct {
	Error     bool   `json:"error"`
	Errmsg    string `json:"errmsg"`
	Email     string `json:"email"`
	Username  string `json:"username"`
	IsVIP     bool   `json:"isvip"`
	VIPLevel  int    `json:"vip_level"`
	FCoin     int    `json:"fcoin"`
	FofaPoint int    `json:"fofa_point"`
}

func (s *Server) fofaHTTPClient(proxyOverride *string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = fofaClientTimeout
	}
	var storedProxy string
	if s != nil && s.m != nil {
		_, _, _, storedProxy = s.m.Fofa()
	}
	return s.outboundHTTPClient(storedProxy, proxyOverride, timeout)
}

func (s *Server) fofaGetJSON(ctx context.Context, email, key, path string, extra url.Values, proxyOverride *string, out any) error {
	cl, err := s.fofaHTTPClient(proxyOverride, fofaClientTimeout)
	if err != nil {
		return sanitizeQueryAuthErr(err, email, key)
	}
	q := url.Values{}
	if strings.TrimSpace(email) != "" {
		q.Set("email", strings.TrimSpace(email))
	}
	q.Set("key", strings.TrimSpace(key))
	for k, vs := range extra {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	u := fofaAPIBase + path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return sanitizeQueryAuthErr(err, email, key)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "safeguard-fofa/1.0")

	resp, err := cl.Do(req)
	if err != nil {
		return sanitizeQueryAuthErr(err, email, key)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, fofaMaxBodyBytes))
	if err != nil {
		return sanitizeQueryAuthErr(err, email, key)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("FOFA authentication failed (HTTP %d); check email and API key", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("FOFA API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode FOFA response: %w", err)
	}
	return nil
}

func (s *Server) fofaSearch(ctx context.Context, email, key, query string, size, page int, proxyOverride *string) (fofaSearchResp, error) {
	var out fofaSearchResp
	extra := url.Values{}
	extra.Set("qbase64", base64.StdEncoding.EncodeToString([]byte(query)))
	extra.Set("fields", fofaFields)
	extra.Set("size", strconv.Itoa(size))
	extra.Set("page", strconv.Itoa(page))
	if err := s.fofaGetJSON(ctx, email, key, "/api/v1/search/all", extra, proxyOverride, &out); err != nil {
		return out, err
	}
	if out.Error {
		msg := strings.TrimSpace(out.Errmsg)
		if msg == "" {
			msg = "FOFA query failed"
		}
		return out, errors.New(msg)
	}
	return out, nil
}

func (s *Server) fofaProbe(ctx context.Context, email, key string, proxyOverride *string) (*fofaAccountInfo, error) {
	var out fofaAccountInfo
	if err := s.fofaGetJSON(ctx, email, key, "/api/v1/info/my", url.Values{}, proxyOverride, &out); err != nil {
		return nil, err
	}
	if out.Error {
		msg := strings.TrimSpace(out.Errmsg)
		if msg == "" {
			msg = "FOFA credential check failed"
		}
		return nil, errors.New(msg)
	}
	return &out, nil
}

func rowToFofaRow(row []string) fofaRow {
	at := func(i int) string {
		if i < len(row) {
			return row[i]
		}
		return ""
	}
	return fofaRow{
		Host: at(0), IP: at(1), Port: at(2), Protocol: at(3),
		Domain: at(4), Title: at(5), Server: at(6), ICP: at(7),
	}
}

func (s *Server) fofaStatusPayload(ctx context.Context) map[string]any {
	enabled, email, key, proxy := s.m.Fofa()
	configured := strings.TrimSpace(key) != ""
	resp := map[string]any{
		"configured": configured,
		"enabled":    enabled,
		"reachable":  false,
		"email":      email,
		"api_key":    key,
		"proxy_set":  strings.TrimSpace(proxy) != "",
		"proxy":      proxy,
	}
	if configured {
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		info, err := s.fofaProbe(probeCtx, email, key, nil)
		if err != nil {
			resp["error"] = err.Error()
		} else {
			resp["reachable"] = true
			resp["vip_level"] = info.VIPLevel
			resp["isvip"] = info.IsVIP
			resp["fofa_point"] = info.FofaPoint
		}
	}
	return resp
}

// ---------- GET /api/sync/fofa/status ----------
func (s *Server) syncFofaStatus(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	writeJSON(w, 200, s.fofaStatusPayload(r.Context()))
}

// ---------- POST /api/sync/fofa/config (and /datasource alias) ----------
func (s *Server) syncFofaConfig(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	var req struct {
		Enabled *bool   `json:"enabled"`
		Email   *string `json:"email"`
		APIKey  *string `json:"api_key"`
		Key     *string `json:"key"`
		Proxy   *string `json:"proxy"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	apiKey := req.APIKey
	if apiKey == nil {
		apiKey = req.Key
	}
	apiKey = keepIfMasked(apiKey)
	proxy := keepIfMasked(req.Proxy)
	if proxy != nil && strings.TrimSpace(*proxy) != "" {
		if _, err := traffic.ValidateProxyURL(strings.TrimSpace(*proxy)); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	enabled, _, _, _ := s.m.Fofa()
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if err := s.m.SetFofa(enabled, req.Email, apiKey, proxy); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	_ = s.rebuildAgentsIfConfigured()
	writeJSON(w, 200, s.fofaStatusPayload(r.Context()))
}

// ---------- POST /api/settings/fofa/test ----------
func (s *Server) testFofa(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email  *string `json:"fofa_email"`
		APIKey string  `json:"fofa_api_key"`
		Key    string  `json:"key"`
		Proxy  *string `json:"fofa_proxy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, 400, err.Error())
		return
	}
	_, storedEmail, storedKey, _ := s.m.Fofa()
	email := strings.TrimSpace(storedEmail)
	if req.Email != nil {
		email = strings.TrimSpace(*req.Email)
	}
	apiKey := strings.TrimSpace(firstNonEmpty(req.APIKey, req.Key))
	if apiKey == "" || isMaskedSecret(apiKey) {
		apiKey = strings.TrimSpace(storedKey)
	}
	if apiKey == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "FOFA API key is not configured"})
		return
	}
	proxyOverride := keepIfMasked(req.Proxy)
	if proxyOverride != nil && strings.TrimSpace(*proxyOverride) != "" {
		if _, err := traffic.ValidateProxyURL(strings.TrimSpace(*proxyOverride)); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	info, err := s.fofaProbe(ctx, email, apiKey, proxyOverride)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":         true,
		"email":      firstNonEmpty(info.Email, email),
		"username":   info.Username,
		"isvip":      info.IsVIP,
		"vip_level":  info.VIPLevel,
		"fcoin":      info.FCoin,
		"fofa_point": info.FofaPoint,
	})
}

// ---------- POST /api/sync/fofa/preview (and /query alias) ----------
func (s *Server) syncFofaPreview(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	var body struct {
		Query string `json:"query"`
		Size  int    `json:"size"`
	}
	if err := decode(w, r, &body); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" {
		writeErr(w, 400, "query is required")
		return
	}
	_, email, key, _ := s.m.Fofa()
	if strings.TrimSpace(key) == "" {
		writeErr(w, 400, "FOFA API key is not configured")
		return
	}
	size := body.Size
	if size <= 0 || size > fofaPreviewMax {
		size = fofaPreviewMax
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	resp, err := s.fofaSearch(ctx, email, key, query, size, 1, nil)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	rows := make([]fofaRow, 0, len(resp.Results))
	for _, row := range resp.Results {
		rows = append(rows, rowToFofaRow(row))
	}
	writeJSON(w, 200, map[string]any{
		"total": resp.Size,
		"mode":  resp.Mode,
		"rows":  rows,
	})
}

// ---------- POST /api/sync/fofa/sync ----------
func (s *Server) syncFofaRun(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	as := s.assetStore()
	if as == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req struct {
		Query          string `json:"query"`
		Size           int    `json:"size"`
		CollectionName string `json:"collection_name"`
		SaveCollection *bool  `json:"save_collection"`
		PageSize       int    `json:"page_size"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeErr(w, 400, "query is required")
		return
	}
	_, email, key, _ := s.m.Fofa()
	if strings.TrimSpace(key) == "" {
		writeErr(w, 400, "FOFA API key is not configured")
		return
	}
	saveCollection := req.SaveCollection == nil || *req.SaveCollection
	name := strings.TrimSpace(req.CollectionName)
	if name == "" {
		name = query
	}
	target := req.Size
	if target <= 0 || target > fofaMaxResults {
		target = fofaMaxResults
	}
	pageSize := req.PageSize
	if pageSize <= 0 || pageSize > 500 {
		pageSize = fofaDefaultPage
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	synced := map[string]int{"service": 0, "ip": 0, "subdomain": 0, "domain": 0}
	var warnings, errs []string
	memberSet := map[int64]struct{}{}
	imported := 0
	fofaTotal := 0
	truncated := false

	for page := 1; imported < target; page++ {
		resp, err := s.fofaSearch(ctx, email, key, query, pageSize, page, nil)
		if err != nil {
			if page == 1 {
				writeErr(w, 502, err.Error())
				return
			}
			warnings = append(warnings, fmt.Sprintf("page %d aborted: %v", page, err))
			break
		}
		if page == 1 {
			fofaTotal = resp.Size
		}
		if len(resp.Results) == 0 {
			break
		}
		for _, row := range resp.Results {
			if imported >= target {
				truncated = true
				break
			}
			ids, e := fofaIngest(as, row, synced)
			if e != "" {
				errs = append(errs, e)
			}
			for _, id := range ids {
				memberSet[id] = struct{}{}
			}
			imported++
		}
		if len(resp.Results) < pageSize {
			break
		}
		if imported >= target {
			truncated = fofaTotal > imported
			break
		}
	}

	var collection map[string]any
	if saveCollection {
		memberIDs := make([]int64, 0, len(memberSet))
		for id := range memberSet {
			memberIDs = append(memberIDs, id)
		}
		if cid, err := s.m.pg.UpsertCollection(name, query, "fofa"); err != nil {
			errs = append(errs, "create collection failed: "+err.Error())
		} else {
			if err := s.m.pg.AddCollectionMembers(cid, memberIDs); err != nil {
				errs = append(errs, "add collection members failed: "+err.Error())
			}
			collection = map[string]any{"id": cid, "name": name, "members": len(memberIDs)}
		}
	}

	writeJSON(w, 200, map[string]any{
		"synced":     synced,
		"total":      fofaTotal,
		"imported":   imported,
		"truncated":  truncated,
		"collection": collection,
		"warnings":   warnings,
		"errors":     errs,
	})
}

func fofaIngest(as *db.AssetStore, row []string, synced map[string]int) (assetIDs []int64, errStr string) {
	if as == nil {
		return nil, ""
	}
	at := func(i int) string {
		if i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	host := at(0)
	ip := at(1)
	portStr := at(2)
	protocol := strings.ToLower(at(3))
	domain := at(4)
	title := at(5)
	icp := at(7)

	scheme, hostname, hostPort := splitFofaHost(host)
	if portStr == "" {
		portStr = hostPort
	}
	add := func(id int64) {
		if id > 0 {
			assetIDs = append(assetIDs, id)
		}
	}

	if net.ParseIP(ip) != nil {
		bound := domain
		if bound == "" {
			bound = hostname
		}
		var boundList []string
		if bound != "" && net.ParseIP(bound) == nil {
			boundList = []string{bound}
		}
		if id, err := as.UpsertIP(db.UpsertIPReq{IP: ip, BoundDomains: boundList}); err == nil {
			synced["ip"]++
			add(id)
		} else {
			errStr = "IP " + ip + ": " + err.Error()
		}
	}

	if domain != "" && net.ParseIP(domain) == nil {
		if id, err := as.UpsertRootDomain(db.UpsertRootDomainReq{Domain: domain, ICP: icp}); err == nil {
			synced["domain"]++
			add(id)
		}
		if hostname != "" && hostname != domain && net.ParseIP(hostname) == nil {
			if id, err := as.UpsertSubdomain(db.UpsertSubdomainReq{Domain: hostname, ICP: icp}); err == nil {
				synced["subdomain"]++
				add(id)
			}
		}
	} else if hostname != "" && net.ParseIP(hostname) == nil && strings.Contains(hostname, ".") {
		if id, err := as.UpsertSubdomain(db.UpsertSubdomainReq{Domain: hostname, ICP: icp}); err == nil {
			synced["subdomain"]++
			add(id)
		}
	}

	isHTTP := protocol == "http" || protocol == "https" || scheme == "http" || scheme == "https"
	if isHTTP {
		if u := buildFofaURL(scheme, protocol, hostname, portStr); u != "" {
			if id, err := as.UpsertHTTPService(db.UpsertHTTPServiceReq{URL: u, PageTitle: title, IP: ip}); err == nil {
				synced["service"]++
				add(id)
			} else if errStr == "" {
				errStr = "HTTP service " + u + ": " + err.Error()
			}
		}
	} else if protocol != "" && portStr != "" {
		if port, perr := strconv.Atoi(portStr); perr == nil && port > 0 && port <= 65535 {
			d := domain
			if d == "" && net.ParseIP(hostname) == nil {
				d = hostname
			}
			if id, err := as.UpsertOtherService(db.UpsertOtherServiceReq{Domain: d, IP: ip, Port: port, ServiceName: protocol}); err == nil {
				synced["service"]++
				add(id)
			} else if errStr == "" {
				errStr = fmt.Sprintf("service %s:%d: %s", firstNonEmpty(ip, d), port, err.Error())
			}
		}
	}
	return assetIDs, errStr
}

func splitFofaHost(host string) (scheme, hostname, port string) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", "", ""
	}
	if strings.Contains(host, "://") {
		if u, err := url.Parse(host); err == nil {
			return strings.ToLower(u.Scheme), u.Hostname(), u.Port()
		}
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		return "", h, p
	}
	return "", host, ""
}

func buildFofaURL(scheme, protocol, hostname, port string) string {
	if hostname == "" {
		return ""
	}
	sc := scheme
	if sc == "" {
		sc = protocol
	}
	if sc != "http" && sc != "https" {
		if port == "443" {
			sc = "https"
		} else {
			sc = "http"
		}
	}
	hostPart := hostname
	if port != "" {
		defaultPort := (sc == "http" && port == "80") || (sc == "https" && port == "443")
		if !defaultPort {
			hostPart = net.JoinHostPort(hostname, port)
		}
	}
	return sc + "://" + hostPart
}

// ---------- Native Host Agent Tool: fofa_query ----------

func (s *Server) toolFofaQuery() actool.CoreTool {
	desc := "Query FOFA cyberspace search intelligence from the host side without exposing the API key to the sandbox. Supports search and account info actions, plus optional asset-graph ingestion."
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action":        strParam("FOFA action: 'search' | 'info' (account quota & VIP level)"),
			"query":         strParam("FOFA search query for 'search', e.g. domain=\"example.com\" or cert.subject=\"Example\""),
			"page":          map[string]any{"type": "integer", "description": "1-based page number (default 1)"},
			"size":          map[string]any{"type": "integer", "description": fmt.Sprintf("number of results to return (default 20, max %d)", fofaToolMax)},
			"ingest_assets": map[string]any{"type": "boolean", "description": "when true, persist returned services, IPs, and domains into the shared asset graph"},
		},
		"required": []string{"action"},
	}
	return roTool("fofa_query", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			Action       string `json:"action"`
			Query        string `json:"query"`
			Page         int    `json:"page"`
			Size         int    `json:"size"`
			IngestAssets bool   `json:"ingest_assets"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		enabled, email, apiKey, _ := s.m.Fofa()
		if !enabled || strings.TrimSpace(apiKey) == "" {
			return actool.Errorf("FOFA integration is not enabled or API key is not configured"), nil
		}
		as := s.assetStore()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "info", "api_info":
			info, err := s.fofaProbe(ctx, email, apiKey, nil)
			if err != nil {
				return actool.Errorf("fofa info: " + err.Error()), nil
			}
			return jsonResult(info)

		case "search":
			q := strings.TrimSpace(in.Query)
			if q == "" {
				return actool.Errorf("query is required for action 'search'"), nil
			}
			size := in.Size
			if size <= 0 || size > fofaToolMax {
				size = 20
			}
			page := max(in.Page, 1)
			resp, err := s.fofaSearch(ctx, email, apiKey, q, size, page, nil)
			if err != nil {
				return actool.Errorf("fofa search: " + err.Error()), nil
			}
			rows := make([]fofaRow, 0, len(resp.Results))
			for _, row := range resp.Results {
				rows = append(rows, rowToFofaRow(row))
			}
			payload := map[string]any{
				"total": resp.Size,
				"mode":  resp.Mode,
				"page":  page,
				"shown": len(rows),
				"rows":  rows,
			}
			if in.IngestAssets && as != nil {
				synced := map[string]int{"service": 0, "ip": 0, "subdomain": 0, "domain": 0}
				for _, row := range resp.Results {
					_, _ = fofaIngest(as, row, synced)
				}
				payload["ingested"] = synced
			}
			return jsonResult(payload)

		default:
			return actool.Errorf(fmt.Sprintf("unsupported fofa_query action %q (expected search or info)", in.Action)), nil
		}
	})
}
