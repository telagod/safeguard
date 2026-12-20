package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestNavigationSearchValidation(t *testing.T) {
	s := &Server{m: &Manager{}}
	const path = "/api/navigation/search?"
	rec := httptest.NewRecorder()
	s.requirePerm(s.apiRoutes()).ServeHTTP(rec, httptest.NewRequest("GET", path+"q=ok", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated search: HTTP %d", rec.Code)
	}
	for _, params := range []string{
		"", "q=+", "q=x", "q=ab&q=cd", "q=ab%00", "q=ab%ff", "q=" + strings.Repeat("字", 81),
		"q=ok&company=", "q=ok&company=0", "q=ok&company=-1", "q=ok&company=no",
		"q=ok&company=1&company=2", "q=ok&company=%XX",
	} {
		w := httptest.NewRecorder()
		s.navigationSearch(w, httptest.NewRequest("GET", path+params, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("invalid query %q returned %d", params, w.Code)
		}
	}
}

func TestNavigationSearchPG(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { pg.Close() })
	s := &Server{m: &Manager{pg: pg}}
	prefix := fmt.Sprintf("nav%d", time.Now().UnixNano())
	hidden := "hidden" + prefix
	company := func(name string) int64 {
		t.Helper()
		var id int64
		if err := pg.QueryRow("INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM companies WHERE id=$1", id) })
		return id
	}
	a, b := company(prefix+"a"), company(prefix+"b")
	task, err := pg.CreateTaskWithOptions(hidden, hidden, db.TaskCreateOptions{Name: prefix + "%_", CompanyIDs: []int64{a}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.DeleteTask(task.ID) })
	var assetID int64
	address := "https://" + prefix + ".test/" + hidden + "?value=" + hidden
	if err := pg.QueryRow(`INSERT INTO assets(type,url,method,company_id) VALUES('endpoint',$1,'GET',$2)
		RETURNING id`, address, b).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM assets WHERE id=$1", assetID) })
	// Search results, deep links and tab counters must use the same scope.
	for _, tc := range []struct {
		query    string
		status   int
		expected int
	}{
		{fmt.Sprintf("company_id=%d", a), 200, 0},
		{fmt.Sprintf("company_id=%d", b), 200, 1},
		{fmt.Sprintf("company_id=%d&task_id=%d", b, task.ID), 200, 0},
		{"company_id=oops", 400, 0},
		{"company_id=1&company_id=2", 400, 0},
		{"company_id=%zz", 400, 0},
	} {
		rec := httptest.NewRecorder()
		s.assetCounts(rec, httptest.NewRequest("GET", "/api/assets/counts?"+tc.query, nil))
		var counts map[string]int
		if rec.Code != tc.status || (tc.status == 200 && (json.Unmarshal(rec.Body.Bytes(), &counts) != nil || counts["endpoint"] != tc.expected)) {
			t.Fatalf("incorrect scope for %s (%d)", tc.query, rec.Code)
		}
	}
	addFinding := func(name string, assets []int64) int64 {
		t.Helper()
		id, err := pg.AddFinding(task.ID, 0, "test", name, "low", hidden, hidden, "test", assets)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.DeleteFinding(id) })
		return id
	}
	owned := addFinding(prefix+"linked", []int64{assetID})
	unlinked := addFinding(prefix+"unlinked", nil)
	search := func(q string, scope int64) map[string]navigationHit {
		t.Helper()
		params := url.Values{"q": []string{q}}
		if scope > 0 {
			params.Set("company", strconv.FormatInt(scope, 10))
		}
		w := httptest.NewRecorder()
		s.navigationSearch(w, httptest.NewRequest("GET", "/api/navigation/search?"+params.Encode(), nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("search returned HTTP %d: %s", w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), hidden) {
			t.Fatal("search leaked a private field")
		}
		var page struct {
			Items []navigationHit `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Items == nil {
			t.Fatalf("invalid results: %v", err)
		}
		hits := make(map[string]navigationHit)
		for _, item := range page.Items {
			hits[item.Kind+item.ID] = item
		}
		return hits
	}
	if all := search(strings.ToUpper(prefix), 0); len(all) != 4 {
		t.Fatalf("unscoped results: %+v", all)
	}
	if hits := search(prefix, a); len(hits) != 2 || hits[fmt.Sprint("task", task.ID)].Kind == "" || hits[fmt.Sprint("finding", unlinked)].Kind == "" {
		t.Fatalf("first company: %+v", hits)
	}
	if hits := search(prefix, b); len(hits) != 2 || hits[fmt.Sprint("asset", assetID)].AssetType != "endpoint" || hits[fmt.Sprint("finding", owned)].Kind == "" {
		t.Fatalf("second company: %+v", hits)
	}
	if len(search(hidden, 0)) != 0 || len(search(prefix+"%_", 0)) != 1 {
		t.Fatal("a private field matched or wildcard was interpreted")
	}
	for range 6 {
		addFinding(prefix, nil)
	}
	if hits := search(prefix, a); len(hits) != 5 {
		t.Fatalf("expected one task and four findings, got %+v", hits)
	}
	byID := search(fmt.Sprint("#", unlinked), a)
	if byID[fmt.Sprint("finding", unlinked)].Kind == "" {
		t.Fatal("exact ID lookup omitted an older match")
	}
	assets, err := pg.Assets().QueryDSLForCompany(fmt.Sprint("asset_id=", assetID), "endpoint", 0, a, 1, 0)
	if err != nil || len(assets) != 0 {
		t.Fatal("exact asset link escaped company scope", err)
	}
	assets, err = pg.Assets().QueryDSLForCompany(fmt.Sprint("asset_id=", assetID), "endpoint", 0, b, 1, 0)
	if err != nil || len(assets) != 1 || assets[0].ID != assetID {
		t.Fatal("exact asset link did not resolve", err)
	}
}
