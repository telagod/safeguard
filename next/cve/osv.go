package cve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/telagod/safeguard/next/proxyhttp"
	"strings"
	"time"
)

// OSVSource queries the OSV.dev public API (no API key required).
type OSVSource struct {
	BaseURL string // default https://api.osv.dev
	Client  *http.Client
}

func NewOSVSource(client *http.Client) *OSVSource {
	if client == nil {
		client = proxyhttp.MustClient(20*time.Second)
	}
	return &OSVSource{BaseURL: "https://api.osv.dev", Client: client}
}

// OSVPackage is a package name + ecosystem (PyPI, npm, Maven, Go, crates.io, etc.).
type OSVPackage struct {
	Name      string `json:"name"`
	Ecosystem string `json:"ecosystem,omitempty"`
}

// OSVEvent is an introduced/fixed/last_affected limit event.
type OSVEvent struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
}

type OSVRange struct {
	Type   string     `json:"type"`
	Events []OSVEvent `json:"events"`
}

type OSVAffected struct {
	Package struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem"`
	} `json:"package"`
	Ranges           []OSVRange `json:"ranges"`
	Versions         []string   `json:"versions"`
	DatabaseSpecific struct {
		Source string `json:"source"`
	} `json:"database_specific"`
	EcosystemSpecific struct {
		Severity []struct {
			Score string `json:"score"`
		} `json:"severity"`
	} `json:"ecosystem_specific"`
}

// OSVVuln is a trimmed representation of an OSV vulnerability record.
type OSVVuln struct {
	ID           string       `json:"id"`
	Summary      string       `json:"summary"`
	Details      string       `json:"details"`
	Aliases      []string     `json:"aliases"`
	Published    string       `json:"published"`
	Modified     string       `json:"modified"`
	Affected     []OSVAffected `json:"affected"`
	Severity     []struct {
		Type  string `json:"type"`
		Score string `json:"score"`
	} `json:"severity"`
	References []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"references"`
	DatabaseSpecific struct {
		CVSS struct {
			Score float64 `json:"score"`
		} `json:"cvss"`
		Severity string `json:"severity"`
		GHSAID   string `json:"ghsa_id"`
	} `json:"database_specific"`
}

// CVEID returns the first CVE-YYYY-NNNN alias (or ID if it is already a CVE).
func (v *OSVVuln) CVEID() string {
	if strings.HasPrefix(strings.ToUpper(v.ID), "CVE-") {
		return strings.ToUpper(v.ID)
	}
	for _, a := range v.Aliases {
		if strings.HasPrefix(strings.ToUpper(a), "CVE-") {
			return strings.ToUpper(a)
		}
	}
	return ""
}

// GHSAID returns the GHSA identifier when present.
func (v *OSVVuln) GHSAID() string {
	if strings.HasPrefix(strings.ToUpper(v.ID), "GHSA-") {
		return strings.ToUpper(v.ID)
	}
	for _, a := range v.Aliases {
		if strings.HasPrefix(strings.ToUpper(a), "GHSA-") {
			return strings.ToUpper(a)
		}
	}
	if strings.HasPrefix(strings.ToUpper(v.DatabaseSpecific.GHSAID), "GHSA-") {
		return strings.ToUpper(v.DatabaseSpecific.GHSAID)
	}
	return ""
}

// RangesForPackage extracts VersionRanges for the given package name (and ecosystem if non-empty).
func (v *OSVVuln) RangesForPackage(pkg, eco string) ([]VersionRange, bool) {
	var out []VersionRange
	matchedPkg := false
	pkgLower := strings.ToLower(strings.TrimSpace(pkg))
	for _, a := range v.Affected {
		ecoMatch := eco == "" || strings.EqualFold(a.Package.Ecosystem, eco)
		nameMatch := pkg == "" || strings.EqualFold(a.Package.Name, pkg)
		// Also allow shorthand matching last path segment of Go/Maven package (e.g. log4j-core vs org.apache...:log4j-core)
		if !nameMatch && pkg != "" {
			ap := strings.ToLower(a.Package.Name)
			nameMatch = strings.HasSuffix(ap, ":"+pkgLower) || strings.HasSuffix(ap, "/"+pkgLower)
		}
		if !ecoMatch || !nameMatch {
			continue
		}
		matchedPkg = true
		for _, r := range a.Ranges {
			if r.Type == "SEMVER" || r.Type == "ECOSYSTEM" || r.Type == "" {
				out = append(out, eventsToRanges(r.Events)...)
			}
		}
		if len(a.Ranges) == 0 && len(a.Versions) > 0 {
			// No explicit range: represent each explicit version as exact range.
			for _, ver := range a.Versions {
				out = append(out, VersionRange{Introduced: ver, LastAffected: ver})
			}
		}
	}
	return out, matchedPkg
}

func eventsToRanges(events []OSVEvent) []VersionRange {
	var out []VersionRange
	cur := VersionRange{}
	open := false
	flush := func() {
		if open {
			out = append(out, cur)
		}
		cur = VersionRange{}
		open = false
	}
	for _, ev := range events {
		switch {
		case ev.Introduced != "":
			if open {
				flush()
			}
			cur.Introduced = ev.Introduced
			open = true
		case ev.Fixed != "":
			if !open {
				cur = VersionRange{Introduced: "0"}
				open = true
			}
			cur.Fixed = ev.Fixed
			flush()
		case ev.LastAffected != "":
			if !open {
				cur = VersionRange{Introduced: "0"}
				open = true
			}
			cur.LastAffected = ev.LastAffected
			flush()
		}
	}
	flush()
	return out
}

func (s *OSVSource) postQuery(ctx context.Context, body any, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL+"/v1/query", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("osv HTTP %d: %s", resp.StatusCode, clipText(string(data), 200))
	}
	return json.Unmarshal(data, out)
}

// QueryPackageAll fetches all known vulnerabilities affecting a package (all versions),
// so the caller can filter precisely by version using local range math.
func (s *OSVSource) QueryPackageAll(ctx context.Context, pkg OSVPackage) ([]OSVVuln, error) {
	p := struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem,omitempty"`
	}{Name: strings.TrimSpace(pkg.Name), Ecosystem: strings.TrimSpace(pkg.Ecosystem)}
	var res struct {
		Vulns []OSVVuln `json:"vulns"`
	}
	err := s.postQuery(ctx, map[string]any{"package": p}, &res)
	return res.Vulns, err
}

// QueryPackageVersion queries OSV for a specific package version (used for fast precise lookup).
func (s *OSVSource) QueryPackageVersion(ctx context.Context, pkg OSVPackage, version string) ([]OSVVuln, error) {
	p := struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem,omitempty"`
	}{Name: strings.TrimSpace(pkg.Name), Ecosystem: strings.TrimSpace(pkg.Ecosystem)}
	var res struct {
		Vulns []OSVVuln `json:"vulns"`
	}
	err := s.postQuery(ctx, map[string]any{"package": p, "version": NormalizeVersion(version)}, &res)
	return res.Vulns, err
}

// GetVuln fetches a single OSV record by OSV or CVE id.
func (s *OSVSource) GetVuln(ctx context.Context, id string) (*OSVVuln, error) {
	id = strings.TrimSpace(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.BaseURL+"/v1/vulns/"+id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "safeguard-next-cve")
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("osv HTTP %d for %s", resp.StatusCode, id)
	}
	var v OSVVuln
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
