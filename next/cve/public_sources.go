package cve

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/telagod/safeguard/next/proxyhttp"
	"strings"
	"sync"
	"time"
)

const maxRespBytes = 64 << 20

// GitHubAdvisory is a minimal GitHub Global Security Advisories record.
type GitHubAdvisory struct {
	GHSAID      string `json:"ghsa_id"`
	CVEID       string `json:"cve_id"`
	Summary     string `json:"summary"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
	PublishedAt string `json:"published_at"`
	HTMLURL     string `json:"html_url"`
	CVSS        struct {
		Score         float64 `json:"score"`
		VectorString  string  `json:"vector_string"`
	} `json:"cvss"`
	RawVulnerabilities []struct {
		Package struct {
			Ecosystem string `json:"ecosystem"`
			Name      string `json:"name"`
		} `json:"package"`
		VulnerableVersionRange string `json:"vulnerable_version_range"`
		FirstPatchedVersion    *string `json:"first_patched_version"`
	} `json:"vulnerabilities"`
	References []string `json:"references"`
	CWEs       []struct {
		CWEID string `json:"cwe_id"`
		Name  string `json:"name"`
	} `json:"cwes"`
}

// FetchGHSA queries api.github.com/advisories (unauthenticated public endpoint,
// rate-limited to 60 req/h per IP; engine caches results in PG).
var GitHubAdvisoriesBase = "https://api.github.com"

func FetchGHSA(ctx context.Context, client *http.Client, query, cveID string, perPage int) ([]GitHubAdvisory, error) {
	return FetchGHSAAt(ctx, client, GitHubAdvisoriesBase, query, cveID, perPage)
}

func FetchGHSAAt(ctx context.Context, client *http.Client, baseURL, query, cveID string, perPage int) ([]GitHubAdvisory, error) {
	if client == nil {
		client = proxyhttp.MustClient(20*time.Second)
	}
	if perPage <= 0 || perPage > 30 {
		perPage = 20
	}
	u := strings.TrimRight(baseURL, "/") + fmt.Sprintf("/advisories?type=reviewed&per_page=%d", perPage)
	if strings.TrimSpace(cveID) != "" {
		u += "&cve_id=" + strings.TrimSpace(cveID)
	} else if strings.TrimSpace(query) != "" {
		u += "&q=" + urlQueryEscape(strings.TrimSpace(query))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github advisories HTTP %d: %s", resp.StatusCode, clipText(string(data), 200))
	}
	var out []GitHubAdvisory
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func urlQueryEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else if c == ' ' {
			b.WriteByte('+')
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// KEVCatalog holds CISA Known Exploited Vulnerabilities (in-the-wild exploitation).
type KEVCatalog struct {
	mu        sync.RWMutex
	byCVE     map[string]map[string]any
	updatedAt time.Time
	sourceURL string
	client    *http.Client
}

func NewKEVCatalog(client *http.Client) *KEVCatalog {
	if client == nil {
		client = proxyhttp.MustClient(30*time.Second)
	}
	return &KEVCatalog{
		byCVE:     map[string]map[string]any{},
		sourceURL: "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json",
		client:    client,
	}
}

// Refresh downloads KEV feed if stale (>12h).
func (k *KEVCatalog) Refresh(ctx context.Context, force bool) error {
	k.mu.RLock()
	if !force && len(k.byCVE) > 0 && time.Since(k.updatedAt) < 12*time.Hour {
		k.mu.RUnlock()
		return nil
	}
	k.mu.RUnlock()

	k.mu.Lock()
	defer k.mu.Unlock()
	if !force && len(k.byCVE) > 0 && time.Since(k.updatedAt) < 12*time.Hour {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.sourceURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("cisa kev HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Vulnerabilities []map[string]any `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}
	m := make(map[string]map[string]any, len(payload.Vulnerabilities))
	for _, v := range payload.Vulnerabilities {
		if id, ok := v["cveID"].(string); ok && id != "" {
			m[strings.ToUpper(id)] = v
		}
	}
	k.byCVE = m
	k.updatedAt = time.Now()
	return nil
}

// Loaded reports whether KEV feed has been loaded into memory.
func (k *KEVCatalog) Loaded() bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return len(k.byCVE) > 0
}

// Peek returns KEV record from in-memory map without any network I/O.
func (k *KEVCatalog) Peek(cveID string) map[string]any {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.byCVE[strings.ToUpper(strings.TrimSpace(cveID))]
}

// Get returns the KEV record for a CVE (non-nil if actively exploited in the wild).
func (k *KEVCatalog) Get(ctx context.Context, cveID string) map[string]any {
	_ = k.Refresh(ctx, false)
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.byCVE[strings.ToUpper(strings.TrimSpace(cveID))]
}

var EPSSEndpoint = "https://api.first.org/data/v1/epss?cve="

// EPSSMap fetches EPSS scores from FIRST API (batched up to 50 CVEs per call, keyless).
func EPSSMap(ctx context.Context, client *http.Client, cveIDs []string) map[string]float64 {
	out := map[string]float64{}
	if client == nil {
		client = proxyhttp.MustClient(15*time.Second)
	}
	clean := make([]string, 0, len(cveIDs))
	seen := map[string]bool{}
	for _, id := range cveIDs {
		id = strings.ToUpper(strings.TrimSpace(id))
		if strings.HasPrefix(id, "CVE-") && !seen[id] {
			seen[id] = true
			clean = append(clean, id)
		}
	}
	for i := 0; i < len(clean); i += 40 {
		end := i + 40
		if end > len(clean) {
			end = len(clean)
		}
		u := EPSSEndpoint + strings.Join(clean[i:end], ",")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "safeguard-next-cve")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		var payload struct {
			Data []struct {
				CVE string `json:"cve"`
				EPSS string `json:"epss"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &payload) == nil {
			for _, row := range payload.Data {
				var f float64
				_, _ = fmt.Sscan(row.EPSS, &f)
				out[strings.ToUpper(row.CVE)] = f
			}
		}
	}
	return out
}

// ExploitDBEntry maps one Exploit-DB public CSV row.
type ExploitDBEntry struct {
	ID          string   `json:"id"`
	File        string   `json:"file"`
	Description string   `json:"description"`
	Date        string   `json:"date"`
	Author      string   `json:"author"`
	Type        string   `json:"type"` // remote, local, webapps, dos, hardware
	Platform    string   `json:"platform"`
	Verified    bool     `json:"verified"`
	CVEs        []string `json:"cves"`
}

// ExploitDBIndex maintains an in-memory CSV index from Exploit-DB official GitLab repo.
type ExploitDBIndex struct {
	mu        sync.RWMutex
	byCVE     map[string][]ExploitDBEntry
	all       []ExploitDBEntry
	updatedAt time.Time
	csvURL    string
	rawBase   string
	client    *http.Client
}

func NewExploitDBIndex(client *http.Client) *ExploitDBIndex {
	if client == nil {
		client = proxyhttp.MustClient(45*time.Second)
	}
	return &ExploitDBIndex{
		byCVE:   map[string][]ExploitDBEntry{},
		csvURL:  "https://gitlab.com/exploit-database/exploitdb/-/raw/main/files_exploits.csv",
		rawBase: "https://gitlab.com/exploit-database/exploitdb/-/raw/main/",
		client:  client,
	}
}

func (e *ExploitDBIndex) Refresh(ctx context.Context, force bool) error {
	e.mu.RLock()
	if !force && len(e.byCVE) > 0 && time.Since(e.updatedAt) < 24*time.Hour {
		e.mu.RUnlock()
		return nil
	}
	e.mu.RUnlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if !force && len(e.byCVE) > 0 && time.Since(e.updatedAt) < 24*time.Hour {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.csvURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("exploit-db csv HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	r := csv.NewReader(strings.NewReader(string(data)))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return fmt.Errorf("parse exploit-db csv: %w", err)
	}
	byCVE := map[string][]ExploitDBEntry{}
	var all []ExploitDBEntry
	for i, row := range rows {
		if i == 0 || len(row) < 13 {
			continue
		}
		ent := ExploitDBEntry{
			ID: row[0], File: row[1], Description: row[2], Date: row[3], Author: row[4],
			Type: row[5], Platform: row[6], Verified: row[10] == "1",
		}
		for _, code := range strings.Split(row[11], ";") {
			code = strings.TrimSpace(strings.ToUpper(code))
			if strings.HasPrefix(code, "CVE-") {
				ent.CVEs = append(ent.CVEs, code)
				byCVE[code] = append(byCVE[code], ent)
			}
		}
		all = append(all, ent)
	}
	e.byCVE = byCVE
	e.all = all
	e.updatedAt = time.Now()
	return nil
}

// Loaded reports whether Exploit-DB CSV index is in memory.
func (e *ExploitDBIndex) Loaded() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.byCVE) > 0
}

// PeekForCVE returns EDB entries from memory without network I/O.
func (e *ExploitDBIndex) PeekForCVE(cveID string) []ExploitDBEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.byCVE[strings.ToUpper(strings.TrimSpace(cveID))]
}

// ForCVE returns Exploit-DB PoC entries mapped to a CVE.
func (e *ExploitDBIndex) ForCVE(ctx context.Context, cveID string) []ExploitDBEntry {
	_ = e.Refresh(ctx, false)
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.byCVE[strings.ToUpper(strings.TrimSpace(cveID))]
}

// Search searches Exploit-DB descriptions by keywords (e.g. "litellm", "apache http server 2.4.49").
func (e *ExploitDBIndex) Search(ctx context.Context, query string, limit int) []ExploitDBEntry {
	_ = e.Refresh(ctx, false)
	e.mu.RLock()
	defer e.mu.RUnlock()
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	words := strings.Fields(strings.ToLower(query))
	var out []ExploitDBEntry
	for _, ent := range e.all {
		d := strings.ToLower(ent.Description)
		all := true
		for _, w := range words {
			if !strings.Contains(d, w) {
				all = false
				break
			}
		}
		if all {
			out = append(out, ent)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

// FetchPoC downloads the raw Exploit-DB PoC script by entry path (e.g. exploits/linux/remote/xxx.py).
func (e *ExploitDBIndex) FetchPoC(ctx context.Context, relPath string) (string, error) {
	relPath = strings.TrimSpace(relPath)
	if strings.Contains(relPath, "..") || strings.HasPrefix(relPath, "/") || !strings.HasPrefix(relPath, "exploits/") {
		return "", fmt.Errorf("invalid exploit path %q", relPath)
	}
	u := e.rawBase + relPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := e.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("exploit-db raw HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	return string(data), err
}

// NucleiTemplateEntry maps a CVE ID to its local nuclei template path and metadata.
type NucleiTemplateEntry struct {
	CVEID    string `json:"cve_id"`
	Name     string `json:"name"`
	Severity string `json:"severity"`
	CVSS     string `json:"cvss,omitempty"`
	FilePath string `json:"file_path"`
	Template string `json:"template,omitempty"` // yaml snippet if read from local templates dir
}

// FetchNucleiCVESIndex downloads projectdiscovery/nuclei-templates cves.json (NDJSON, ~2.2MB).
func FetchNucleiCVESIndex(ctx context.Context, client *http.Client, commit string) ([]NucleiTemplateEntry, error) {
	return FetchNucleiCVESIndexAt(ctx, client, "https://raw.githubusercontent.com/projectdiscovery/nuclei-templates", commit)
}

func FetchNucleiCVESIndexAt(ctx context.Context, client *http.Client, base, commit string) ([]NucleiTemplateEntry, error) {
	if client == nil {
		client = proxyhttp.MustClient(30*time.Second)
	}
	if commit == "" {
		commit = "79fb682760ab3d5b0e22afbb44709353cbebf023"
	}
	u := strings.TrimRight(base, "/") + "/" + commit + "/cves.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nuclei cves.json HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	var out []NucleiTemplateEntry
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec struct {
			ID    string `json:"ID"`
			File  string `json:"file_path"`
			Info  struct {
				Name     string `json:"Name"`
				Severity string `json:"Severity"`
				Cls      struct {
					CVSSScore string `json:"CVSSScore"`
				} `json:"Classification"`
			} `json:"Info"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.ID != "" {
			out = append(out, NucleiTemplateEntry{
				CVEID: strings.ToUpper(rec.ID), Name: rec.Info.Name, Severity: rec.Info.Severity,
				CVSS: rec.Info.Cls.CVSSScore, FilePath: rec.File,
			})
		}
	}
	return out, nil
}
