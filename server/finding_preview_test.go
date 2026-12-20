package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/telagod/safeguard/db"
)

const findingPreviewPath = "/api/exploration/findings?view=summary"

func TestFindingPreviewHTTP(t *testing.T) {
	s := &Server{m: &Manager{}}
	rec := httptest.NewRecorder()
	s.requirePerm(s.apiRoutes()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, findingPreviewPath, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated preview returned HTTP %d", rec.Code)
	}
	for _, extra := range []string{
		"company=", "company=0", "company=-1", "company=1.5", "company=%ZZ", "company=9223372036854775808",
		"company=1&company=2", "company=1;task=7", "view=summary", "view=other", "task=", "task_id=1",
		"task=7", "page=1", "limit=8", "q=private-marker", "sort=time", "company=1&status=pending",
	} {
		rec := httptest.NewRecorder()
		s.findings(rec, httptest.NewRequest(http.MethodGet, findingPreviewPath+"&"+extra, nil))
		if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "private-marker") {
			t.Errorf("invalid filters %q returned HTTP %d or reflected the query", extra, rec.Code)
		}
	}
	for _, extra := range []string{"", "&company=42"} {
		rec := httptest.NewRecorder()
		s.findings(rec, httptest.NewRequest(http.MethodGet, findingPreviewPath+extra, nil))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "finding preview unavailable") {
			t.Fatalf("unavailable preview returned HTTP %d", rec.Code)
		}
	}
}

func TestFindingPreviewPG(t *testing.T) {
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
	prefix := fmt.Sprintf("preview%d", time.Now().UnixNano())
	company := func(suffix string) int64 {
		t.Helper()
		var id int64
		if err := pg.QueryRow("INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id", prefix+suffix).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM companies WHERE id=$1", id) })
		return id
	}
	a, b := company("a"), company("b")
	long := strings.Repeat("界", 350) + "private-marker"
	task, err := pg.CreateTaskWithOptions(long, prefix, db.TaskCreateOptions{CompanyIDs: []int64{a}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.DeleteTask(task.ID) })
	asset := func(owner int64, suffix string) int64 {
		t.Helper()
		var id int64
		if err := pg.QueryRow(`INSERT INTO assets(type,domain,company_id)
			VALUES('root_domain',$1,$2) RETURNING id`, prefix+suffix+".test", owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM assets WHERE id=$1", id) })
		return id
	}
	first, other, gone := asset(a, "a"), asset(b, "b"), asset(b, "gone")
	if _, err := pg.Exec("DELETE FROM assets WHERE id=$1", gone); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	add := func(taskID int64, created time.Time, assets ...int64) int64 {
		t.Helper()
		id, err := pg.AddFinding(taskID, 0, long, long, "low", long, "private-marker", "private-marker", assets)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.DeleteFinding(id) })
		if _, err := pg.Exec(`UPDATE findings SET created_at=$2, verification_note='private-marker',
			report='private-marker', counterevidence='private-marker' WHERE id=$1`, id, created); err != nil {
			t.Fatal(err)
		}
		return id
	}
	inherited := add(task.ID, at)
	anchored := add(task.ID, at, other)
	shared := add(task.ID, at, first, other)
	deleted := add(task.ID, at, gone)
	unassigned := add(0, at, first)
	preview := func(owner int64) []findingPreviewDTO {
		t.Helper()
		rec := httptest.NewRecorder()
		s.findings(rec, httptest.NewRequest(http.MethodGet, findingPreviewPath+"&company="+i64s(owner), nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("unexpected preview status or cache policy: HTTP %d", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "private-marker") {
			t.Fatal("preview included private fields or unbounded text")
		}
		var page struct {
			Items []findingPreviewDTO `json:"items"`
		}
		decoder := json.NewDecoder(rec.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&page); err != nil || page.Items == nil {
			t.Fatalf("unexpected preview response: %v", err)
		}
		full, _, err := pg.ListFindingsPage(db.FindingFilter{Company: i64s(owner), Sort: "time"}, 1, 8)
		if err != nil || len(full) != len(page.Items) {
			t.Fatalf("preview and findings list disagree on scope: %v", err)
		}
		for i, row := range page.Items {
			if row.FindingID != i64s(full[i].ID) || row.TS != rfc3339(full[i].CreatedAt) {
				t.Fatal("preview order or timestamps differ from the findings list")
			}
		}
		return page.Items
	}
	own := preview(a)
	if len(own) != 4 || own[0].FindingID != i64s(unassigned) || own[1].FindingID != i64s(deleted) ||
		own[2].FindingID != i64s(shared) || own[3].FindingID != i64s(inherited) {
		t.Fatal("live assets must take precedence over task scope, with ties ordered by descending id")
	}
	if own[0].TaskID != "" || own[0].TaskDescription != "" {
		t.Fatal("unassigned finding inherited task metadata")
	}
	if row := own[1]; row.TaskID != i64s(task.ID) || row.Severity != "low" ||
		utf8.RuneCountInString(row.TaskDescription) != 120 || utf8.RuneCountInString(row.Name) != 160 ||
		utf8.RuneCountInString(row.VulnClass) != 100 || utf8.RuneCountInString(row.Summary) != 300 {
		t.Fatal("preview metadata or Unicode limits changed")
	}
	if rows := preview(b); len(rows) != 2 || rows[0].FindingID != i64s(shared) || rows[1].FindingID != i64s(anchored) {
		t.Fatal("unexpected findings for the second company")
	}
	if rows := preview(9223372036854775807); len(rows) != 0 {
		t.Fatal("unknown company returned findings")
	}
	newest := add(task.ID, at.Add(time.Minute))
	for range 9 {
		add(task.ID, at)
	}
	if rows := preview(a); len(rows) != 8 || rows[0].FindingID != i64s(newest) {
		t.Fatal("preview must keep the eight newest findings, ordered by creation time first")
	}
	rec := httptest.NewRecorder()
	s.findings(rec, httptest.NewRequest(http.MethodGet, "/api/exploration/findings?page=1&limit=1&company="+i64s(a), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"evidence":"private-marker"`) {
		t.Fatal("existing paginated findings response changed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec = httptest.NewRecorder()
	s.findings(rec, httptest.NewRequest(http.MethodGet, findingPreviewPath, nil).WithContext(ctx))
	if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "context canceled") {
		t.Fatal("canceled query did not return a generic unavailable response")
	}
}
