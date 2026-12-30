package cve

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVersionComparisonAndRanges(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.40.0", "1.40.0", 0},
		{"1.40.0", "1.9.0", 1},
		{"v1.2.3", "1.2.3", 0},
		{"2.0-beta9", "2.0.0", -1},
		{"1.0-rc1", "1.0", -1},
		{"2.14.1", "2.15.0", -1},
		{"2.15.0", "2.14.99", 1},
	}
	for _, c := range cases {
		got := CompareVersions(c.a, c.b)
		if got != c.want {
			t.Errorf("CompareVersions(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}

	// Log4j complex branch: 2.13.0 -> <2.15.0, plus fixed in 2.12.2 branch
	r1 := VersionRange{Introduced: "2.13.0", Fixed: "2.15.0"}
	r2 := VersionRange{Introduced: "0", Fixed: "2.12.2"}
	if !VersionInRange("2.14.1", r1) {
		t.Fatal("2.14.1 must be affected by r1")
	}
	if VersionInRange("2.15.0", r1) {
		t.Fatal("2.15.0 (fixed) must NOT be affected")
	}
	if !VersionInRange("2.11.0", r2) || VersionInRange("2.12.2", r2) {
		t.Fatal("r2 introduced=0 fixed=2.12.2 mismatch")
	}
	if !MatchVersionSpec("1.40.0", ">=1.35.0, <1.41.2") {
		t.Fatal("spec >=1.35.0,<1.41.2 should match 1.40.0")
	}
	if MatchVersionSpec("1.41.2", ">=1.35.0, <1.41.2") {
		t.Fatal("spec should not match 1.41.2")
	}
}

func TestEventToRanges(t *testing.T) {
	r := eventsToRanges([]OSVEvent{
		{Introduced: "0"}, {Fixed: "1.2.0"},
		{Introduced: "1.3.0"}, {LastAffected: "1.3.5"},
	})
	if len(r) != 2 {
		t.Fatalf("expected 2 ranges, got %+v", r)
	}
	if !VersionInRange("1.1.0", r[0]) || VersionInRange("1.2.1", r[0]) {
		t.Fatalf("first range wrong: %+v", r[0])
	}
	if !VersionInRange("1.3.5", r[1]) || VersionInRange("1.3.6", r[1]) {
		t.Fatalf("last_affected inclusive range wrong: %+v", r[1])
	}
}

// TestEngineIntegrationWithMockPublicSources exercises Search + Detail + FetchPoC
// end-to-end against local HTTP mocks (no NVD anywhere).
func TestEngineIntegrationWithMockPublicSources(t *testing.T) {
	osvCalls := int64(0)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/query", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&osvCalls, 1)
		_, _ = w.Write([]byte(`{"vulns":[
		  {"id":"GHSA-test-0001-aaaa","aliases":["CVE-2025-10001"],"summary":"Litellm RCE via /test","published":"2025-01-02T00:00:00Z",
		   "affected":[{"package":{"name":"litellm","ecosystem":"PyPI"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"1.41.0"}]}]}],
		   "database_specific":{"cvss":{"score":9.8},"severity":"CRITICAL"}},
		  {"id":"GHSA-test-0002-bbbb","aliases":["CVE-2025-10002"],"summary":"Litellm fixed already","published":"2025-01-03T00:00:00Z",
		   "affected":[{"package":{"name":"litellm","ecosystem":"PyPI"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"1.50.0"},{"fixed":"1.51.0"}]}]}],
		   "database_specific":{"cvss":{"score":7.5},"severity":"HIGH"}}
		]}`))
	})
	mux.HandleFunc("/v1/vulns/CVE-2025-10001", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"GHSA-test-0001-aaaa","aliases":["CVE-2025-10001"],"summary":"Litellm RCE via /test",
		  "affected":[{"package":{"name":"litellm","ecosystem":"PyPI"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"1.41.0"}]}]}],
		  "database_specific":{"cvss":{"score":9.8},"severity":"CRITICAL"}}`))
	})
	mux.HandleFunc("/advisories", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cve_id") == "CVE-2025-10001" {
			_, _ = w.Write([]byte(`[{"ghsa_id":"GHSA-test-0001-aaaa","cve_id":"CVE-2025-10001","summary":"Litellm RCE via /test","severity":"critical","cvss":{"score":9.8},"html_url":"https://github.com/advisories/GHSA-test-0001-aaaa","vulnerabilities":[{"package":{"name":"litellm","ecosystem":"PyPI"},"vulnerable_version_range":"< 1.41.0","first_patched_version":"1.41.0"}]}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"ghsa_id":"GHSA-test-0001-aaaa","cve_id":"CVE-2025-10001","summary":"Litellm RCE via /test","severity":"critical","cvss":{"score":9.8},"html_url":"https://github.com/advisories/GHSA-test-0001-aaaa","vulnerabilities":[{"package":{"name":"litellm","ecosystem":"PyPI"},"vulnerable_version_range":"< 1.41.0"}]}]`))
	})
	mux.HandleFunc("/cve/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"containers":{"cna":{"title":"LiteLLM RCE","descriptions":[{"lang":"en","value":"A remote code execution flaw in LiteLLM"}],"affected":[{"vendor":"BerriAI","product":"LiteLLM","versions":[{"version":"0","status":"affected","lessThan":"1.41.0"}]}],"references":[{"url":"https://github.com/BerriAI/litellm/security/advisories/GHSA-test-0001-aaaa"}]}}}`))
	})
	mux.HandleFunc("/epss", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"cve":"CVE-2025-10001","epss":"0.9234"}]}`))
	})
	mux.HandleFunc("/kev.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"vulnerabilities":[{"cveID":"CVE-2025-10001","vendorProject":"BerriAI","product":"LiteLLM","vulnerabilityName":"Litellm RCE"}]}`))
	})
	mux.HandleFunc("/edb.csv", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("id,file,description,date_published,author,type,platform,port,date_added,date_updated,verified,codes,tags,aliases,screenshot_url,application_url,source_url\n" +
			"52345,exploits/linux/remote/52345.py,\"LiteLLM 1.40.0 - Remote Code Execution (PoC)\",2025-01-05,\"Tester\",webapps,linux,,2025-01-05,2025-01-05,1,CVE-2025-10001,,,,,\n"))
	})
	mux.HandleFunc("/exploits/linux/remote/52345.py", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("#!/usr/bin/env python3\nimport sys, urllib.request\nprint('EDB PoC fetched for', sys.argv[-1])\n"))
	})
	mux.HandleFunc("/tpl/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cves.json") {
			_, _ = w.Write([]byte("{\"ID\":\"CVE-2025-10001\",\"Info\":{\"Name\":\"LiteLLM RCE\",\"Severity\":\"critical\",\"Classification\":{\"CVSSScore\":\"9.8\"}},\"file_path\":\"http/cves/2025/CVE-2025-10001.yaml\"}\n"))
			return
		}
		if strings.HasSuffix(r.URL.Path, ".yaml") {
			_, _ = w.Write([]byte("id: CVE-2025-10001\ninfo:\n  name: LiteLLM RCE\nhttp:\n  - method: POST\n    path: [\"{{BaseURL}}/test\"]\n"))
			return
		}
		http.NotFound(w, r)
	})
/* func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"ID\":\"CVE-2025-10001\",\"Info\":{\"Name\":\"LiteLLM RCE\",\"Severity\":\"critical\",\"Classification\":{\"CVSSScore\":\"9.8\"}},\"file_path\":\"http/cves/2025/CVE-2025-10001.yaml\"}\n"))
	})
*/
	ts := httptest.NewServer(mux)
	defer ts.Close()

	e := NewEngine(nil, nil)
	// Disable netguard blocking 127.0.0.1? Engine uses plain http.Client (not netguard) for CVE sources; fine.
	e.osv.BaseURL = ts.URL
	e.cveBase = ts.URL + "/cve/"
	e.ghsaBase = ts.URL
	e.nucleiRawBase = ts.URL + "/tpl"
	kevC := NewKEVCatalog(ts.Client())
	kevC.sourceURL = ts.URL + "/kev.json"
	e.kev = kevC
	edbC := NewExploitDBIndex(ts.Client())
	edbC.csvURL = ts.URL + "/edb.csv"
	edbC.rawBase = ts.URL + "/"
	e.edb = edbC

	origEPSS := EPSSEndpoint
	EPSSEndpoint = ts.URL + "/epss?cve="
	defer func() { EPSSEndpoint = origEPSS }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Warm KEV/EDB/nuclei synchronously via test contexts so mock feed URLs are used.
	_ = e.kev.Refresh(ctx, true)
	_ = e.edb.Refresh(ctx, true)
	_, _ = e.nucleiIndexMap(ctx)

	// 1. Search with affected version 1.40.0: should find CVE-2025-10001 affected=true and exclude CVE-2025-10002 (>=1.50.0).
	res, err := e.Search(ctx, "litellm", "1.40.0", "PyPI", 10)
	if err != nil {
		t.Fatal(err)
	}
	foundAffected := false
	for _, r := range res {
		if r.CVEID == "CVE-2025-10002" {
			t.Fatalf("CVE-2025-10002 should NOT match version 1.40.0: %+v", r)
		}
		if r.CVEID == "CVE-2025-10001" {
			foundAffected = true
			if r.Affected == nil || !*r.Affected {
				t.Fatalf("expected affected=true: %+v", r)
			}
			if !r.KEV {
				t.Fatalf("expected KEV=true after warm refresh: %+v", r)
			}
		}
	}
	if !foundAffected {
		t.Fatalf("CVE-2025-10001 not found: %+v", res)
	}

	// Wait for background warm of KEV + EDB to finish (non-blocking design).
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if e.kev.Loaded() && e.edb.Loaded() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 2. Detail for CVE-2025-10001: ranges, nuclei, edb, epss, references.
	det, err := e.Detail(ctx, "CVE-2025-10001")
	if err != nil {
		t.Fatal(err)
	}
	if det.NucleiTemplate != "http/cves/2025/CVE-2025-10001.yaml" {
		t.Fatalf("nuclei template not attached: %+v", det)
	}
	if det.EPSSScore < 0.9 {
		t.Fatalf("epss not attached: %v", det.EPSSScore)
	}

	// 3. FetchPoC returns both nuclei YAML and Exploit-DB Python source.
	files, rec, err := e.FetchPoC(ctx, PoCRequest{CVEID: "CVE-2025-10001"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 2 {
		t.Fatalf("expected nuclei + edb poc files, got %d: %+v", len(files), files)
	}
	hasYAML, hasPy := false, false
	for _, f := range files {
		if f.Source == "nuclei" && strings.Contains(f.Content, "id: CVE-2025-10001") {
			hasYAML = true
		}
		if f.Source == "exploitdb" && strings.Contains(f.Content, "EDB PoC fetched") {
			hasPy = true
		}
	}
	if !hasYAML || !hasPy {
		t.Fatalf("poc contents missing: hasYAML=%v hasPy=%v %+v", hasYAML, hasPy, files)
	}
	if rec == nil || rec.CVEID != "CVE-2025-10001" {
		t.Fatalf("rec missing: %+v", rec)
	}
	fmt.Println("mocked engine integration OK")
}
