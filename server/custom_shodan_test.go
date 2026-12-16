package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestSanitizeShodanErrRedactsAPIKey(t *testing.T) {
	secret := "shodan+secret/key=12345"
	encoded := url.QueryEscape(secret)
	err := errors.New(`Get "https://api.shodan.io/api-info?key=` + encoded + `&foo=1": dial tcp: i/o timeout (` + secret + `)`)
	clean := sanitizeShodanErr(err, secret)
	if clean == nil {
		t.Fatal("expected non-nil error")
	}
	msg := clean.Error()
	if strings.Contains(msg, secret) || strings.Contains(msg, encoded) {
		t.Fatalf("API key leaked in sanitized error: %s", msg)
	}
	if !strings.Contains(msg, "key=REDACTED") {
		t.Fatalf("expected key=REDACTED marker in %s", msg)
	}
	// Also verifies query param redaction when apiKey argument is empty.
	qErr := errors.New(`Get "https://api.shodan.io/shodan/host/1.2.3.4?minify=true&key=abc123xyz": connection refused`)
	if got := sanitizeShodanErr(qErr, "").Error(); strings.Contains(got, "abc123xyz") || !strings.Contains(got, "key=REDACTED") {
		t.Fatalf("expected query param key redaction, got %s", got)
	}
}

func mockShodanServers(t *testing.T, expectedKey string) {
	t.Helper()
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("key"); got != expectedKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Invalid API key"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api-info":
			_, _ = w.Write([]byte(`{"plan":"dev","query_credits":120,"scan_credits":80,"monitored_ips":16,"https":true,"unlocked":true,"unlocked_left":99}`))
		case "/shodan/host/93.184.216.34":
			_, _ = w.Write([]byte(`{
				"ip_str":"93.184.216.34",
				"org":"Edgecast",
				"isp":"Verizon",
				"asn":"AS15133",
				"country_code":"US",
				"hostnames":["example.com"],
				"domains":["example.com"],
				"ports":[80,443],
				"tags":["cdn"],
				"vulns":{"CVE-2024-0001":{"cvss":7.5},"CVE-2023-9999":{"cvss":5.0}},
				"data":[{"ip_str":"93.184.216.34","port":443,"transport":"tcp","_shodan":{"module":"https"},"product":"nginx","version":"1.25.0","http":{"title":"Example Domain","status":200,"server":"ECS"},"ssl":{"cert":{"subject":{"CN":"example.com"}}},"data":"HTTP/1.1 200 OK"}]
			}`))
		case "/shodan/host/search":
			if r.URL.Query().Get("query") == "ratelimit" {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"Rate limit reached"}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"total":1,
				"matches":[{
					"ip_str":"198.51.100.10",
					"port":8443,
					"transport":"tcp",
					"hostnames":["api.example.org"],
					"domains":["example.org"],
					"org":"Example Cloud",
					"asn":"AS64500",
					"product":"nginx",
					"version":"1.24",
					"vulns":["CVE-2024-1234"],
					"_shodan":{"module":"https"},
					"http":{"title":"Admin Portal","status":200,"server":"nginx","components":{"React":{}}},
					"ssl":{"cert":{"subject":{"CN":"api.example.org"}}},
					"data":"HTTP/1.1 200 OK\r\nServer: nginx"
				}],
				"facets":{"port":[{"value":8443,"count":1}]}
			}`))
		case "/shodan/host/count":
			_, _ = w.Write([]byte(`{"total":42,"facets":{"org":[{"value":"Example Org","count":42}]}}`))
		case "/dns/domain/example.com":
			_, _ = w.Write([]byte(`{"domain":"example.com","tags":["dns"],"subdomains":["www","api"],"data":[{"subdomain":"api","type":"A","value":"93.184.216.34"}],"more":false}`))
		case "/dns/resolve":
			_, _ = w.Write([]byte(`{"example.com":"93.184.216.34"}`))
		case "/dns/reverse":
			_, _ = w.Write([]byte(`{"93.184.216.34":["example.com"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"No information available for that IP."}`))
		}
	}))
	idbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/93.184.216.34" {
			_, _ = w.Write([]byte(`{"ip":"93.184.216.34","ports":[80,443],"hostnames":["example.com"],"cpes":["cpe:/a:igor_sysoev:nginx"],"tags":["cdn"],"vulns":["CVE-2024-0001"]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"No information available"}`))
	}))

	oldAPI, oldIDB := shodanAPIBase, shodanInternetDBBase
	shodanAPIBase = apiSrv.URL
	shodanInternetDBBase = idbSrv.URL
	t.Cleanup(func() {
		shodanAPIBase = oldAPI
		shodanInternetDBBase = oldIDB
		apiSrv.Close()
		idbSrv.Close()
	})
}

func TestShodanClientEndpoints(t *testing.T) {
	const key = "shodan-valid-key"
	mockShodanServers(t, key)
	s := &Server{m: &Manager{shodanEnabled: true, shodanAPIKey: key}}
	ctx := context.Background()

	info, err := s.shodanFetchAPIInfo(ctx, key, nil)
	if err != nil || info.Plan != "dev" || info.QueryCredits != 120 {
		t.Fatalf("api-info failed: info=%+v err=%v", info, err)
	}

	host, err := s.shodanFetchHost(ctx, key, nil, "93.184.216.34", false, false)
	if err != nil || host.IP != "93.184.216.34" || len(host.Vulns) != 2 || len(host.Services) != 1 || !host.Services[0].IsHTTP {
		t.Fatalf("host failed: host=%+v err=%v", host, err)
	}

	if _, err := s.shodanFetchHost(ctx, key, nil, "not-an-ip", false, false); err == nil {
		t.Fatal("expected invalid IP error")
	}

	search, err := s.shodanFetchSearch(ctx, key, nil, "ssl:example.org", "port", 1, false)
	if err != nil || search.Total != 1 || len(search.Matches) != 1 || search.Matches[0].Title != "Admin Portal" {
		t.Fatalf("search failed: search=%+v err=%v", search, err)
	}
	if len(search.Facets["port"]) != 1 || search.Facets["port"][0].Value != "8443" {
		t.Fatalf("unexpected facet parsing: %+v", search.Facets)
	}

	if _, err := s.shodanFetchSearch(ctx, key, nil, "ratelimit", "", 1, false); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected 429 rate-limit error, got %v", err)
	}

	if _, err := s.shodanFetchAPIInfo(ctx, "wrong-key", nil); err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "wrong-key") {
		t.Fatalf("expected sanitized 401 error, got %v", err)
	}

	cnt, err := s.shodanFetchCount(ctx, key, nil, "port:443", "org")
	if err != nil || cnt.Total != 42 {
		t.Fatalf("count failed: %+v err=%v", cnt, err)
	}

	dom, err := s.shodanFetchDomain(ctx, key, nil, "Example.COM.", 1, false)
	if err != nil || dom.Domain != "example.com" || len(dom.Subdomains) != 2 {
		t.Fatalf("domain failed: %+v err=%v", dom, err)
	}

	res, err := s.shodanFetchDNSResolve(ctx, key, nil, []string{"example.com"})
	if err != nil || res["example.com"] != "93.184.216.34" {
		t.Fatalf("resolve failed: %+v err=%v", res, err)
	}

	rev, err := s.shodanFetchDNSReverse(ctx, key, nil, []string{"93.184.216.34"})
	if err != nil || rev["93.184.216.34"] == nil {
		t.Fatalf("reverse failed: %+v err=%v", rev, err)
	}

	idb, err := s.shodanFetchInternetDB(ctx, nil, "93.184.216.34")
	if err != nil || len(idb.Ports) != 2 || len(idb.CPEs) != 1 {
		t.Fatalf("internetdb failed: %+v err=%v", idb, err)
	}
}

func TestShodanToolActionsAndGating(t *testing.T) {
	const key = "tool-key-secret"
	mockShodanServers(t, key)

	sOff := &Server{m: &Manager{shodanEnabled: false, shodanAPIKey: key}}
	tlOff := sOff.toolShodanQuery()
	if res, err := tlOff.Call(t.Context(), json.RawMessage(`{"action":"api_info"}`), nil); err != nil || !res.IsError {
		t.Fatalf("expected disabled shodan_query to fail gracefully, got err=%v res=%s", err, res.Flatten())
	}

	sOn := &Server{m: &Manager{shodanEnabled: true, shodanAPIKey: key}}
	tl := sOn.toolShodanQuery()

	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{"api_info", `{"action":"api_info"}`, `"query_credits":120`},
		{"host", `{"action":"host","ip":"93.184.216.34"}`, `"Edgecast"`},
		{"search", `{"action":"search","query":"ssl:example.org"}`, `"Admin Portal"`},
		{"count", `{"action":"count","query":"port:443"}`, `"total":42`},
		{"domain", `{"action":"domain","domain":"example.com"}`, `"subdomains":["www","api"]`},
		{"resolve", `{"action":"resolve","hostnames":["example.com"]}`, `"93.184.216.34"`},
		{"reverse", `{"action":"reverse","ips":["93.184.216.34"]}`, `"example.com"`},
		{"internetdb", `{"action":"internetdb","ip":"93.184.216.34"}`, `"cpe:/a:igor_sysoev:nginx"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tl.Call(t.Context(), json.RawMessage(tc.in), nil)
			if err != nil || res.IsError {
				t.Fatalf("%s failed: err=%v res=%s", tc.name, err, res.Flatten())
			}
			if !strings.Contains(res.Flatten(), tc.want) {
				t.Fatalf("%s missing %q in %s", tc.name, tc.want, res.Flatten())
			}
		})
	}

	// Secret must never leak if upstream rejects or fails.
	sBadKey := &Server{m: &Manager{shodanEnabled: true, shodanAPIKey: "wrong-secret-xyz"}}
	res, err := sBadKey.toolShodanQuery().Call(t.Context(), json.RawMessage(`{"action":"api_info"}`), nil)
	if err != nil || !res.IsError || strings.Contains(res.Flatten(), "wrong-secret-xyz") {
		t.Fatalf("bad key error leaked or unexpected: err=%v res=%s", err, res.Flatten())
	}
}

func TestShodanTestEndpointAndProxyValidation(t *testing.T) {
	const key = "endpoint-test-key"
	mockShodanServers(t, key)

	jwtKey := []byte("0123456789abcdef0123456789abcdef")
	s := &Server{
		m: &Manager{
			shodanEnabled: true,
			shodanAPIKey:  key,
			shodanProxy:   "http://127.0.0.1:9", // unreachable proxy
		},
		jwtKey: jwtKey,
	}
	tok, err := signJWT(jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	postTest := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/settings/shodan/test", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	// Empty proxy explicitly sent in form tests direct connection even when stored proxy is unreachable.
	rec := postTest(`{"shodan_api_key":"__masked__","shodan_proxy":""}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) || !strings.Contains(rec.Body.String(), `"query_credits":120`) {
		t.Fatalf("expected test endpoint ok=true on cleared proxy override, got %d %s", rec.Code, rec.Body.String())
	}

	// Invalid proxy returns ok=false cleanly without leaking key.
	recBad := postTest(`{"shodan_api_key":"__masked__","shodan_proxy":"not a proxy"}`)
	if recBad.Code != 200 || !strings.Contains(recBad.Body.String(), `"ok":false`) || strings.Contains(recBad.Body.String(), key) {
		t.Fatalf("expected invalid proxy ok=false without key leak, got %d %s", recBad.Code, recBad.Body.String())
	}

	// Verify Shodan proxy validation rejects bad URL on PUT /api/settings before any DB call.
	putReq := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"shodan_proxy":"://bad"}`))
	putReq.Header.Set("Authorization", "Bearer "+tok)
	putRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(putRec, putReq)
	if putRec.Code != 400 {
		t.Fatalf("expected 400 for invalid shodan_proxy, got %d %s", putRec.Code, putRec.Body.String())
	}
}

func TestShodanSettingsAndSyncPG(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	_ = dsn

	const key = "pg-shodan-key"
	mockShodanServers(t, key)

	s, _, request := trafficEvidenceServer(t)
	pg := s.m.pg
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM settings WHERE key IN ('shodan_enabled','shodan_api_key','shodan_proxy')`)
		_, _ = pg.Exec(`DELETE FROM companies WHERE name='Shodan Co'`)
	})

	if resp := request("POST", "/api/sync/shodan/config", `{"api_key":"`+key+`","proxy":""}`); resp.Code != 200 {
		t.Fatalf("config failed: %d %s", resp.Code, resp.Body.String())
	} else if !strings.Contains(resp.Body.String(), `"enabled":true`) || !strings.Contains(resp.Body.String(), `"reachable":true`) || strings.Contains(resp.Body.String(), key) {
		t.Fatalf("unexpected status response (or leaked key): %s", resp.Body.String())
	}

	// Masked settings round-trip must preserve stored key and never echo plaintext.
	if resp := request("PUT", "/api/settings", `{"shodan_api_key":"__masked__","shodan_enabled":true}`); resp.Code != 200 {
		t.Fatalf("settings PUT failed: %d %s", resp.Code, resp.Body.String())
	} else if !strings.Contains(resp.Body.String(), `"shodan_key_set":true`) || strings.Contains(resp.Body.String(), key) {
		t.Fatalf("unexpected settings payload: %s", resp.Body.String())
	}

	if resp := request("POST", "/api/sync/shodan/sync", `{"query":"ssl:example.org","max_results":10,"create_company":true,"company_name":"Shodan Co"}`); resp.Code != 200 {
		t.Fatalf("shodan sync failed: %d %s", resp.Code, resp.Body.String())
	} else if !strings.Contains(resp.Body.String(), `"imported":1`) || !strings.Contains(resp.Body.String(), `"company":"Shodan Co"`) {
		t.Fatalf("unexpected shodan sync payload: %s", resp.Body.String())
	}
}

func TestShodanResponseTruncationRejected(t *testing.T) {
	oldMax := shodanMaxBodyBytes
	shodanMaxBodyBytes = 32
	t.Cleanup(func() { shodanMaxBodyBytes = oldMax })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"total":1,"matches":[{"data":"` + strings.Repeat("a", 256) + `"}]}`))
	}))
	defer srv.Close()

	s := &Server{m: &Manager{shodanEnabled: true, shodanAPIKey: "key"}}
	var out map[string]any
	err := s.shodanGetJSON(context.Background(), srv.URL, "/shodan/host/search", nil, "key", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "exceeded") || !strings.Contains(err.Error(), "minify=true") {
		t.Fatalf("expected clear truncation error mentioning minify=true, got %v", err)
	}
	if strings.Contains(err.Error(), "key\"") {
		t.Fatalf("API key leaked in truncation error: %v", err)
	}
}
