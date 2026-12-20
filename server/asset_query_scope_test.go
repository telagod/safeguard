package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestAssetQueryScopeValidation(t *testing.T) {
	s := &Server{m: &Manager{}}
	routes := s.requirePerm(s.apiRoutes())
	for path, handler := range map[string]http.HandlerFunc{
		"/api/assets":            s.listAssets,
		"/api/assets/counts":     s.assetCounts,
		"/api/assets/categories": s.assetCategoriesHandler,
		"/api/assets/drift":      s.listAssetDriftHandler,
	} {
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?view=summary", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s returned HTTP %d", path, rec.Code)
		}
		for _, key := range []string{"company_id", "task_id"} {
			for _, raw := range []string{"", "0", "-1", "NaN", "%ZZ", "1.5", "9223372036854775808", "1&" + key + "=2"} {
				target := path + "?type=endpoint&" + key + "=" + raw
				rec := httptest.NewRecorder()
				handler(rec, httptest.NewRequest(http.MethodGet, target, nil))
				if rec.Code != http.StatusBadRequest {
					t.Errorf("%s returned HTTP %d", target, rec.Code)
				}
			}
		}
	}
	for _, query := range []string{"view=", "view=other", "view=summary&view=summary", "view=summary&company_id=1&task_id=%ZZ"} {
		rec := httptest.NewRecorder()
		s.assetCategoriesHandler(rec, httptest.NewRequest(http.MethodGet, "/api/assets/categories?"+query, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s returned HTTP %d", query, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	s.listAssetDriftHandler(rec, httptest.NewRequest(http.MethodGet, "/api/assets/drift?company_id=1&task_id=2", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unsupported drift task scope returned HTTP %d", rec.Code)
	}
	if q, err := parseAssetQuery("type=surface&q=a%26b"); err != nil || q.companyID != 0 || q.taskID != 0 || q.Get("q") != "a&b" {
		t.Fatalf("unscoped query changed: %+v, %v", q, err)
	}
}

func TestAssetQueryScopePG(t *testing.T) {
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
	prefix := fmt.Sprintf("scope%d", time.Now().UnixNano())
	company := func(suffix string) int64 {
		t.Helper()
		var id int64
		if err := pg.QueryRow("INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id", prefix+suffix).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM companies WHERE id=$1", id) })
		return id
	}
	task := func(suffix string) int64 {
		t.Helper()
		row, err := pg.CreateTaskWithOptions(prefix+suffix, prefix, db.TaskCreateOptions{Name: prefix + suffix})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pg.DeleteTask(row.ID) })
		return row.ID
	}
	a, b := company("a"), company("b")
	first, second := task("first"), task("second")
	host := prefix + ".test:8443"
	add := func(companyID, taskID int64, score int, status string) int64 {
		t.Helper()
		address := fmt.Sprintf("https://private-marker@%s/private-marker/%d/%d/%d?q=private-marker#private-marker",
			host, companyID, taskID, score)
		var id int64
		if err := pg.QueryRow(`INSERT INTO assets(type, company_id, task_ids, url, method, status_code,
			auth, params, extra, page_title, triage_category, triage_score, triage_status, triage_reason)
			VALUES ('endpoint',$1,ARRAY[$2::bigint],$3,'GET',200,
			ARRAY['{"description":"private-marker"}'::jsonb],ARRAY['{"name":"private-marker"}'::jsonb],
			'{"key":"private-marker"}','private-marker','admin_control',$4,$5,'private-marker') RETURNING id`,
			companyID, taskID, address, score, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM assets WHERE id=$1", id) })
		return id
	}
	best := add(a, first, 95, "processing")
	for _, score := range []int{90, 85, 84, 78, 71, 70, 69} {
		add(a, first, score, "unprocessed")
	}
	add(a, first, 99, "done")
	add(a, first, 100, "ignored")
	add(a, second, 99, "done")
	add(b, first, 100, "unprocessed")

	read := func(handler http.HandlerFunc, target string, out any) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned HTTP %d", target, rec.Code)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	scope := fmt.Sprintf("company_id=%d&task_id=%d", a, first)
	for _, tc := range []struct {
		query string
		total int
		count int
	}{
		{fmt.Sprintf("company_id=%d&type=endpoint", a), 11, 11},
		{fmt.Sprintf("task_id=%d&type=endpoint", first), 11, 11},
		{scope, 10, 10},
		{scope + "&type=endpoint", 10, 10},
		{scope + "&type=endpoint&limit=1&offset=10", 10, 0},
		{scope + "&type=surface", 10, 10},
		{scope + "&dsl=" + url.QueryEscape(fmt.Sprintf("company_id=%d OR company_id=%d", a, b)), 10, 10},
		{fmt.Sprintf("company_id=%d&task_id=%d", b, second), 0, 0},
	} {
		var page struct {
			Total  int        `json:"total"`
			Count  int        `json:"count"`
			Assets []db.Asset `json:"assets"`
		}
		read(s.listAssets, "/api/assets?"+tc.query, &page)
		if page.Total != tc.total || page.Count != tc.count || len(page.Assets) != tc.count {
			t.Errorf("%s returned total %d, page count %d, rows %d", tc.query, page.Total, page.Count, len(page.Assets))
		}
	}
	var counts map[string]int
	read(s.assetCounts, "/api/assets/counts?"+scope, &counts)
	var full db.AssetCategoriesOverview
	read(s.assetCategoriesHandler, "/api/assets/categories?"+scope, &full)
	if counts["endpoint"] != 10 || full.TotalAll != 10 || len(full.Categories) == 0 || len(full.HighPriorityAssets) != 7 {
		t.Fatal("counts and the original category response do not match the scoped list")
	}
	var drift struct {
		Events []db.AssetDriftEvent `json:"events"`
	}
	read(s.listAssetDriftHandler, fmt.Sprintf("/api/assets/drift?company_id=%d&unacknowledged_only=1&limit=2", a), &drift)
	if len(drift.Events) != 2 {
		t.Fatal("valid drift filters did not preserve the page size")
	}
	for _, event := range drift.Events {
		if event.CompanyID == nil || *event.CompanyID != a || event.Acknowledged {
			t.Fatal("drift event did not match the requested scope")
		}
	}
	summary := func(query string) db.AssetPrioritySummary {
		t.Helper()
		var out db.AssetPrioritySummary
		rec := read(s.assetCategoriesHandler, "/api/assets/categories?view=summary&"+query, &out)
		if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") || out.HighPriorityAssets == nil {
			t.Fatal("summary must not be cached and must include an array")
		}
		for _, private := range []string{"private-marker", `"auth"`, `"url"`, `"params"`, `"extra"`, `"page_title"`, `"triage_reason"`, `"task_ids"`} {
			if strings.Contains(rec.Body.String(), private) {
				t.Fatalf("summary included %q", private)
			}
		}
		return out
	}
	out := summary(scope)
	if out.TotalAll != 10 || out.HighPriorityCount != 7 || out.P0Count != 3 || out.P1Count != 4 || len(out.HighPriorityAssets) != 6 {
		t.Fatalf("unexpected workbench totals or preview length: %+v", out)
	}
	top := out.HighPriorityAssets[0]
	if top.ID != best || top.Target != host || top.PriorityTier != "P0" || top.StatusCode == nil || *top.StatusCode != 200 {
		t.Fatalf("unexpected top preview: %+v", top)
	}
	if byCompany := summary(fmt.Sprintf("company_id=%d", a)); byCompany.TotalAll != 11 || byCompany.HighPriorityCount != 7 {
		t.Fatal("workbench company scope included assets from another company")
	}
	if byTask := summary(fmt.Sprintf("task_id=%d", first)); byTask.TotalAll != 11 || byTask.HighPriorityCount != 8 {
		t.Fatal("task-only summary did not include both companies")
	}
	if empty := summary(fmt.Sprintf("company_id=%d&task_id=%d", a, second)); empty.TotalAll != 1 || empty.HighPriorityCount != 0 || len(empty.HighPriorityAssets) != 0 {
		t.Fatal("empty preview lost the scoped total or included settled assets")
	}
}
