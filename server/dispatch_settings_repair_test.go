package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

const repairPath = "/api/settings?dispatch=repair"

type dispatchRepairClient func(method, body string, tags ...string) *httptest.ResponseRecorder

func TestDispatchSettingsRepairConflictingBounds(t *testing.T) {
	for _, tc := range []struct {
		min, max         string
		wantMin, wantMax any
	}{
		{"129", "128", nil, nil},
		{"1", "0", nil, nil},
		{"bad", "2", nil, 2},
		{"2", "bad", 2, nil},
	} {
		view := inspectDispatchRepair(map[string]string{
			settingWorkerScaleMode: "AUTO", settingWorkerAutoMin: tc.min, settingWorkerAutoMax: tc.max,
			settingWorkerAutoCPUHigh: "77", settingWorkerAutoMemHigh: "81",
		}, true)
		if view.Fields[settingWorkerAutoMin] != tc.wantMin || view.Fields[settingWorkerAutoMax] != tc.wantMax ||
			view.Fields[settingWorkerScaleMode] != "auto" {
			t.Fatal("incorrect repair boundaries")
		}
	}
}

func dispatchRepairTestClient(t *testing.T, pg *db.DB) dispatchRepairClient {
	t.Helper()
	s := newAdmissionTestServer(&Manager{pg: pg}, nil)
	s.jwtKey = make([]byte, 32) // isolated in-memory signing key
	handler := s.Handler()
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, repairPath, nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("diagnostic without authentication returned %d", unauth.Code)
	}
	auth, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	return func(method, body string, tags ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, repairPath, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		for _, tag := range tags {
			req.Header.Add("If-Match", tag)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
}

func (do dispatchRepairClient) inspect(t *testing.T) dispatchRepairView {
	t.Helper()
	res := do("GET", "")
	var view dispatchRepairView
	var keys map[string]any
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &view) != nil ||
		json.Unmarshal(res.Body.Bytes(), &keys) != nil || len(keys) != 3 || len(view.Fields) != 8 ||
		!regexp.MustCompile("^[a-f0-9]{64}$").MatchString(view.Revision) ||
		strings.Contains(res.Body.String(), "synthetic-invalid") {
		t.Fatalf("invalid or unmasked diagnostic, status %d", res.Code)
	}
	invalid := make(map[string]bool)
	for _, key := range view.Invalid {
		if _, exists := view.Fields[key]; !exists || invalid[key] || view.Fields[key] != nil {
			t.Fatal("diagnostic invalid list is inconsistent")
		}
		invalid[key] = true
	}
	for k := range (dispatchSettings{}).fields() {
		if v, ok := view.Fields[k]; !ok || (v == nil) != invalid[k] {
			t.Fatal("diagnostic field missing or masked inconsistently", k)
		}
	}
	return view
}

func TestDispatchSettingsRepairMaskedAndBoundToStoredValues(t *testing.T) {
	pg, _ := lifecycleOwner(t)
	defer resetDispatchForTest(t, pg)()
	do := dispatchRepairTestClient(t, pg)
	if res := do("GET", ""); res.Code != 409 {
		t.Fatalf("healthy policy opened repair, got %d", res.Code)
	}
	if _, err := pg.Exec(`INSERT INTO settings(key,value) VALUES
 ('task_concurrency_limit',' 002 '),('workers','synthetic-invalid-one'),
 ('worker_scale_mode','synthetic-invalid-mode'),('worker_auto_min','10'),
 ('worker_auto_max','3'),('worker_auto_cpu_high',' 75 ')`); err != nil {
		t.Fatal(err)
	}
	before, legacy, err := pg.DispatchSettings(t.Context())
	if err != nil || !legacy {
		t.Fatal(err)
	}
	view := do.inspect(t)
	if len(view.Invalid) != 6 || view.Fields[settingConcurrencyLimit] != float64(2) ||
		view.Fields[settingWorkerAutoCPUHigh] != float64(75) {
		t.Fatal("valid fields lost or conflicting min/max left editable as normal")
	}
	tag := strconv.Quote(view.Revision)
	const good = `{"task_concurrency_enabled":true,"task_concurrency_limit":2,"workers":4,"worker_scale_mode":"fixed","worker_auto_min":2,"worker_auto_max":9,"worker_auto_cpu_high":75,"worker_auto_mem_high":86}`
	if res := do("PUT", good); res.Code != 428 {
		t.Fatalf("missing repair review status %d", res.Code)
	}
	for _, tags := range [][]string{{tag, tag}, {"*"}, {"W/" + tag}, {tag + "," + tag}, {view.Revision}, {strconv.Quote(strings.Repeat("0", 64))}} {
		if res := do("PUT", good, tags...); res.Code != 412 {
			t.Fatalf("invalid precondition status %d", res.Code)
		}
	}
	for _, body := range []string{
		`{}`, `null`, `[]`, good + `{}`, good + ` broken`,
		strings.Replace(good, `"workers":4,`, "", 1),
		strings.Replace(good, `"workers":4`, `"Workers":4`, 1),
		strings.Replace(good, `"workers":4`, `"workers":1,"workers":4`, 1),
		strings.Replace(good, `"workers":4`, `"workers":4,"dispatch_revision":"x"`, 1),
		strings.Replace(good, `"workers":4`, `"workers":4,"traffic_capture":false`, 1),
		strings.Replace(good, `"workers":4`, `"workers":"4"`, 1),
		strings.Replace(good, `"workers":4`, `"workers":null`, 1),
		strings.Replace(good, `"workers":4`, `"workers":4.5`, 1),
		strings.Replace(good, `"workers":4`, `"workers":129`, 1),
		strings.Replace(good, `"workers":4`, `"workers":9999999999999999999999999`, 1),
		strings.Replace(good, `"worker_auto_min":2`, `"worker_auto_min":12`, 1),
		strings.Replace(good, `"worker_auto_max":9`, `"worker_auto_max":null`, 1),
		strings.Replace(good, `"fixed"`, `""`, 1),
		strings.Replace(good, `true`, `"true"`, 1),
		strings.Replace(good, `"task_concurrency_limit":2`, `"task_concurrency_limit":1`, 1),
		strings.Replace(good, `"worker_auto_cpu_high":75`, `"worker_auto_cpu_high":80`, 1),
	} {
		if res := do("PUT", body, tag); res.Code != 400 || strings.Contains(res.Body.String(), "synthetic-invalid") {
			t.Fatalf("unreviewed field or malformed shape returned %d", res.Code)
		}
	}
	if after, legacy, err := pg.DispatchSettings(t.Context()); err != nil || !legacy || !maps.Equal(before, after) {
		t.Fatal("failed repair or read mutated raw legacy rows", err)
	}
	if err := pg.SetSetting(settingWorkers, "synthetic-invalid-two"); err != nil {
		t.Fatal(err)
	}
	changed := do.inspect(t)
	if changed.Revision == view.Revision || !maps.Equal(view.Fields, changed.Fields) || do("PUT", good, tag).Code != 412 {
		t.Fatal("masked source edit reused the original review")
	}
	if err := pg.SetSetting("dispatch_settings_version", "1"); err != nil {
		t.Fatal(err)
	}
	marked := do.inspect(t)
	if changed.Revision == marked.Revision || do("PUT", good, strconv.Quote(changed.Revision)).Code != 412 {
		t.Fatal("legacy state missing from version")
	}
	tag = strconv.Quote(marked.Revision)
	res := do("PUT", good, tag)
	var out map[string]any
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || len(out) != 9 || out["dispatch_revision"] == nil {
		t.Fatalf("wrong success payload, status %d", res.Code)
	}
	s := newAdmissionTestServer(&Manager{pg: pg}, nil)
	get := dispatchTestAPI(t, s, "GET", "/api/settings?dispatch=1", "", 200)
	if !maps.Equal(out, get) || do("GET", "").Code != 409 || do("PUT", good, tag).Code != 412 {
		t.Fatal("repair could be replayed or did not return the committed values")
	}
	raw, legacy, err := pg.DispatchSettings(t.Context())
	if err != nil || legacy || raw[settingConcurrencyLimit] != " 002 " || raw[settingWorkerAutoCPUHigh] != " 75 " {
		t.Fatal("valid stored values were rewritten", err)
	}
}

func TestDispatchSettingsRepairRaceDefaultsAndFencing(t *testing.T) {
	pg, lease := lifecycleOwner(t)
	defer resetDispatchForTest(t, pg)()
	pg.SetMaxOpenConns(6)
	if _, err := pg.Exec(`INSERT INTO settings(key,value) VALUES ('task_concurrency_enabled','false'),('task_concurrency_limit','-1')`); err != nil {
		t.Fatal(err)
	}
	first, second := dispatchRepairTestClient(t, pg), dispatchRepairTestClient(t, pg)
	view := first.inspect(t)
	if len(view.Invalid) != 1 || view.Invalid[0] != settingConcurrencyLimit ||
		view.Fields[settingWorkers] != float64(defaultWorkers) || view.Fields[settingWorkerScaleMode] != workerScaleModeAuto ||
		view.Fields[settingWorkerAutoMax] != float64(defaultWorkerAutoMax) || view.Fields[settingConcurrencyOn] != false {
		t.Fatal("absent groups or disabled cap misinterpreted")
	}
	tag := strconv.Quote(view.Revision)
	const format = `{"task_concurrency_enabled":false,"task_concurrency_limit":%d,"workers":3,"worker_scale_mode":"auto","worker_auto_min":1,"worker_auto_max":8,"worker_auto_cpu_high":80,"worker_auto_mem_high":85}`
	if res := first("PUT", strings.Replace(fmt.Sprintf(format, 3), `false`, `true`, 1), tag); res.Code != 400 {
		t.Fatal("repair allowed an edit to a valid switch")
	}
	start := make(chan struct{})
	results := make(chan int, 2)
	for i, do := range []dispatchRepairClient{first, second} {
		go func() {
			<-start
			results <- do("PUT", fmt.Sprintf(format, 3+i), tag).Code
		}()
	}
	close(start)
	if a, b := <-results, <-results; (a != 200 || b != 412) && (a != 412 || b != 200) {
		t.Fatalf("two repair windows returned %d and %d", a, b)
	}
	if values, legacy, err := pg.DispatchSettings(t.Context()); err != nil || legacy || len(values) != 8 || values[settingConcurrencyOn] != "false" {
		t.Fatal("legacy defaults not upgraded atomically", err)
	}
	if err := pg.SetSetting("dispatch_settings_version", "synthetic-invalid-format"); err != nil {
		t.Fatal(err)
	}
	if first("GET", "").Code != 503 || first("PUT", fmt.Sprintf(format, 4), tag).Code != 503 {
		t.Fatal("unsupported format exposed a repair")
	}
	if err := pg.SetSetting("dispatch_settings_version", "1"); err != nil {
		t.Fatal(err)
	}
	if err := pg.SetSetting(settingConcurrencyLimit, "0"); err != nil {
		t.Fatal(err)
	}
	tag = strconv.Quote(first.inspect(t).Revision)
	lease.Close()
	if first("PUT", fmt.Sprintf(format, 3), tag).Code != 503 {
		t.Fatal("lost owner accepted a repair")
	}
	if value, ok, err := pg.GetSetting(settingConcurrencyLimit); err != nil || !ok || value != "0" {
		t.Fatal("stale repair changed settings", err)
	}
}

func TestDispatchRepairDoesNotFallThroughToUnversionedSettings(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct{ method, query string }{
		{"GET", "dispatch=1&dispatch=repair"},
		{"GET", "dispatch="},
		{"PUT", "dispatch=1&dispatch=repair"},
		{"PUT", "dispatch=repair&dispatch=repair"},
		{"PUT", "dispatch=1"},
		{"PUT", "dispatch=%zz"},
		{"PUT", "dispatch=repai"},
		{"PUT", ""},
	} {
		req := httptest.NewRequest(tc.method, "/api/settings?"+tc.query, strings.NewReader(`{"workers":2}`))
		req.Header.Set("If-Match", `"reviewed"`)
		w := httptest.NewRecorder()
		if tc.method == "GET" {
			s.getSettings(w, req)
		} else {
			s.putSettings(w, req)
		}
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s ?%s: got %d", tc.method, tc.query, w.Code)
		}
	}
}
