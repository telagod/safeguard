package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestSanitizeFofaErrRedactsCredentials(t *testing.T) {
	email := "sec@example.com"
	key := "fofa+secret/key=999"
	err := errors.New(`Get "https://fofa.info/api/v1/search/all?email=` + url.QueryEscape(email) + `&key=` + url.QueryEscape(key) + `": dial timeout`)
	clean := sanitizeQueryAuthErr(err, email, key)
	if clean == nil {
		t.Fatal("expected non-nil error")
	}
	msg := clean.Error()
	if strings.Contains(msg, key) || strings.Contains(msg, email) {
		t.Fatalf("credentials leaked in error: %s", msg)
	}
	if !strings.Contains(msg, "REDACTED") {
		t.Fatalf("expected REDACTED marker in %s", msg)
	}
}

func TestFofaSyncAndCollectionsEndpoints(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer pg.Close()

	const wantEmail = "ops@example.com"
	const wantKey = "fofa-test-key-123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("email") != wantEmail || r.URL.Query().Get("key") != wantKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":true,"errmsg":"unauthorized"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/info/my":
			_, _ = w.Write([]byte(`{"error":false,"email":"ops@example.com","isvip":true,"vip_level":2,"fofa_point":500}`))
		case "/api/v1/search/all":
			_, _ = w.Write([]byte(`{
				"error":false,
				"mode":"extended",
				"size":1,
				"results":[["https://portal.fofa-demo.example","198.51.100.10","443","https","fofa-demo.example","Demo Portal","nginx","ICP-12345"]]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origBase := fofaAPIBase
	fofaAPIBase = srv.URL
	defer func() { fofaAPIBase = origBase }()

	dir := t.TempDir()
	if err := pg.InitSecrets(dir); err != nil {
		t.Fatalf("InitSecrets: %v", err)
	}
	m := &Manager{pg: pg, dir: dir}
	s := &Server{m: m}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sync/fofa/config", s.syncFofaConfig)
	mux.HandleFunc("POST /api/settings/fofa/test", s.testFofa)
	mux.HandleFunc("POST /api/sync/fofa/preview", s.syncFofaPreview)
	mux.HandleFunc("POST /api/sync/fofa/sync", s.syncFofaRun)
	mux.HandleFunc("GET /api/collections", s.listCollections)
	mux.HandleFunc("GET /api/collections/{id}", s.getCollection)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := call("POST", "/api/sync/fofa/config", `{"enabled":true,"email":"ops@example.com","api_key":"fofa-test-key-123"}`); rec.Code != 200 {
		t.Fatalf("config code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := call("POST", "/api/settings/fofa/test", `{}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("test code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := call("POST", "/api/sync/fofa/preview", `{"query":"domain=\"fofa-demo.example\"","size":10}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Demo Portal"`) {
		t.Fatalf("preview code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec := call("POST", "/api/sync/fofa/sync", `{"query":"domain=\"fofa-demo.example\"","collection_name":"Fofa Demo Col"}`)
	if rec.Code != 200 {
		t.Fatalf("sync code=%d body=%s", rec.Code, rec.Body.String())
	}
	var syncResp struct {
		Collection struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Members int    `json:"members"`
		} `json:"collection"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode syncResp: %v", err)
	}
	if syncResp.Collection.ID <= 0 || syncResp.Collection.Members == 0 {
		t.Fatalf("expected non-empty collection from fofa sync, got %+v", syncResp.Collection)
	}
	if listRec := call("GET", "/api/collections", ""); listRec.Code != 200 || !strings.Contains(listRec.Body.String(), `"Fofa Demo Col"`) {
		t.Fatalf("list collections code=%d body=%s", listRec.Code, listRec.Body.String())
	}
}
