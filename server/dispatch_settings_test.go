package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

// Restore exactly the pre-test rows, including absent groups, the format
// marker and original timestamps. Call the returned function before Close.
func resetDispatchForTest(t *testing.T, pg *db.DB) func() {
	t.Helper()
	keys := []string{settingWorkers, settingWorkerScaleMode, settingWorkerAutoMin, settingWorkerAutoMax,
		settingWorkerAutoCPUHigh, settingWorkerAutoMemHigh, settingConcurrencyOn, settingConcurrencyLimit, "dispatch_settings_version"}
	var saved string
	if err := pg.QueryRow(`WITH removed AS (DELETE FROM settings WHERE key=ANY($1::text[]) RETURNING *)
 SELECT coalesce(json_agg(removed),'[]')::text FROM removed`, keys).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	return func() {
		tx, err := pg.Begin()
		if err != nil {
			t.Error(err)
			return
		}
		defer tx.Rollback()
		if _, err = tx.Exec(`DELETE FROM settings WHERE key=ANY($1::text[])`, keys); err == nil {
			_, err = tx.Exec(`INSERT INTO settings SELECT * FROM json_populate_recordset(NULL::settings,$1::json)`, saved)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			t.Error(err)
		}
	}
}

func dispatchTestAPI(t *testing.T, s *Server, method, path, body string, wantCode int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	res := httptest.NewRecorder()
	if method == http.MethodGet {
		s.getSettings(res, req)
	} else {
		s.putSettings(res, req)
	}
	var response map[string]any
	if res.Code != wantCode || json.Unmarshal(res.Body.Bytes(), &response) != nil {
		t.Fatalf("settings response %d, want %d and JSON", res.Code, wantCode)
	}
	return response
}

func TestDispatchSettingsRevisionPartialAndBounds(t *testing.T) {
	pg, _ := lifecycleOwner(t)
	defer resetDispatchForTest(t, pg)()
	m := &Manager{pg: pg}
	s := newAdmissionTestServer(m, nil)
	get := func() map[string]any {
		return dispatchTestAPI(t, s, http.MethodGet, "/api/settings?dispatch=1", "", 200)
	}
	put := func(body string, code int) map[string]any {
		return dispatchTestAPI(t, s, http.MethodPut, "/api/settings", body, code)
	}
	start := get()
	rev, _ := start["dispatch_revision"].(string)
	if len(start) != 9 || !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(rev) ||
		start[settingConcurrencyLimit] != float64(5) || start[settingConcurrencyOn] != false {
		t.Fatal("invalid or excessive dispatch payload")
	}
	for _, bad := range []string{
		`"workers":0`, `"workers":129`, `"workers":-1`, `"worker_scale_mode":""`,
		`"worker_auto_min":10,"worker_auto_max":9`, `"worker_auto_max":129`,
		`"worker_auto_cpu_high":39`, `"worker_auto_mem_high":99`,
		`"task_concurrency_limit":0`, `"task_concurrency_limit":-5`,
		`"task_concurrency_limit":2147483648`, `"task_concurrency_limit":99999999999999999999999`,
	} {
		put(`{"task_concurrency_enabled":true,`+bad+`}`, 400)
	}
	if get()["dispatch_revision"] != rev {
		t.Fatal("bad field partially committed another setting")
	}
	all := put(fmt.Sprintf(`{"dispatch_revision":%q,"workers":128,"worker_scale_mode":"fixed",
	"task_concurrency_enabled":true,"task_concurrency_limit":2147483647,
	"worker_auto_min":3,"worker_auto_max":128,"worker_auto_cpu_high":40,"worker_auto_mem_high":98}`, rev), 200)
	current := get()
	for k, v := range current {
		if all[k] != v {
			t.Fatalf("PUT and GET disagree on %s", k)
		}
	}
	if current["dispatch_revision"] == rev || current[settingConcurrencyLimit] != float64(maxConcurrencyLimit) {
		t.Fatal("combined save did not advance the reviewed settings")
	}
	for _, stale := range []string{fmt.Sprintf("%q", rev), `""`, `null`, `false`} {
		put(`{"dispatch_revision":`+stale+`,"workers":1}`, 412)
	}
	if get()["dispatch_revision"] != current["dispatch_revision"] {
		t.Fatal("stale reviewed version changed policy")
	}
	// Legacy partial PUTs merge with the current group. Turning off the task
	// gate keeps its previously reviewed limit for a later re-enable.
	put(`{"task_concurrency_enabled":false}`, 200)
	on, limit := m.ConcurrencyLimit()
	if on || limit != maxConcurrencyLimit || m.Workers() != maxWorkerLimitCap {
		t.Fatal("disable discarded the saved values")
	}
	if get()[settingConcurrencyLimit] != float64(maxConcurrencyLimit) {
		t.Fatal("disabled task limit not visible")
	}
	put(`{"task_concurrency_enabled":true}`, 200)
	if get()["dispatch_revision"] != current["dispatch_revision"] {
		t.Fatal("effective content was not restored")
	}
}

func TestDispatchSettingsLegacyIncompleteRecovery(t *testing.T) {
	pg, _ := lifecycleOwner(t)
	defer resetDispatchForTest(t, pg)()
	m := &Manager{pg: pg}
	s := newAdmissionTestServer(m, nil)
	if _, err := pg.Exec(`INSERT INTO settings(key,value) VALUES ('task_concurrency_limit','2'),('workers','7')`); err != nil {
		t.Fatal(err)
	}
	if on, limit := m.ConcurrencyLimit(); !on || limit != 0 {
		t.Fatal("missing legacy switch allowed unlimited admission")
	}
	if err := m.SetWorkers(3); err == nil {
		t.Fatal("unrelated edit guessed the missing task cap")
	}
	// An explicit repair supplies only the missing field. The original
	// custom limit and worker count remain unchanged.
	dispatchTestAPI(t, s, "PUT", "/api/settings", `{"task_concurrency_enabled":true}`, 200)
	if raw, legacy, err := pg.DispatchSettings(t.Context()); err != nil || legacy || len(raw) != 8 ||
		raw[settingConcurrencyLimit] != "2" || raw[settingWorkers] != "7" {
		t.Fatal("legacy rows not preserved on upgrade", err)
	}
	if _, err := pg.Exec(`DELETE FROM settings WHERE key='workers'`); err != nil {
		t.Fatal(err)
	}
	dispatchTestAPI(t, s, "GET", "/api/settings?dispatch=1", "", 503)
	if result := dispatchTestAPI(t, s, "GET", "/api/settings", "", 200); result["dispatch_revision"] != "" {
		t.Fatal("damaged policy advertised a valid review revision")
	}
	if err := m.SetWorkers(2); err != nil {
		t.Fatal(err)
	}
	if err := pg.SetSetting(settingWorkers, "129"); err != nil {
		t.Fatal(err)
	}
	if m.Workers() != 0 || m.WorkerScaleConfig().MaxWorkers != 0 {
		t.Fatal("oversized legacy fixed pool silently replaced by defaults")
	}
	if err := m.SetWorkers(6); err != nil {
		t.Fatal(err)
	}
	if cfg, err := m.dispatchSettings(t.Context()); err != nil || cfg.Workers != 6 || cfg.ConcurrencyLimit != 2 {
		t.Fatal("manual repair changed another field", err)
	}
}

func TestDispatchSettingsConcurrentPartialUpdatesAndReview(t *testing.T) {
	pg, _ := lifecycleOwner(t)
	pg.SetMaxOpenConns(6)
	defer resetDispatchForTest(t, pg)()
	// Independent managers have no shared mutex. The database must merge
	// first writes to absent groups and serialize reviewed edits.
	left, right := &Manager{pg: pg}, &Manager{pg: pg}
	both := func(first, second func() error) [2]error {
		var wg sync.WaitGroup
		ready := make(chan struct{})
		var results [2]error
		for i, fn := range []func() error{first, second} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-ready
				results[i] = fn()
			}()
		}
		close(ready)
		wg.Wait()
		return results
	}
	for _, err := range both(func() error { return left.SetWorkers(7) }, func() error { return right.SetConcurrency(true, 2) }) {
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := left.dispatchSettings(t.Context())
	if err != nil || cfg.Workers != 7 || !cfg.ConcurrencyEnabled || cfg.ConcurrencyLimit != 2 {
		t.Fatal("concurrent partial edit lost", err)
	}
	review, _ := json.Marshal(cfg.revision())
	cpu, mem := 71, 73
	results := both(func() error {
		return left.updateDispatchSettings(t.Context(), dispatchSettingsPatch{DispatchRevision: review, WorkerAutoCPUHigh: &cpu})
	}, func() error {
		return right.updateDispatchSettings(t.Context(), dispatchSettingsPatch{DispatchRevision: review, WorkerAutoMemHigh: &mem})
	})
	var conflicts, saved int
	for _, err := range results {
		if errors.Is(err, errDispatchSettingsChanged) {
			conflicts++
		} else if err == nil {
			saved++
		}
	}
	cfg, err = left.dispatchSettings(t.Context())
	if err != nil || conflicts != 1 || saved != 1 || (cfg.CPUHighPercent == cpu) == (cfg.MemHighPercent == mem) {
		t.Fatal("one reviewed edit must win and one must conflict")
	}
}

func TestDispatchSettingsFailureClosesExistingAdmissionGates(t *testing.T) {
	pg, _ := lifecycleOwner(t)
	defer resetDispatchForTest(t, pg)()
	m := &Manager{pg: pg}
	if err := m.SetConcurrency(true, 1); err != nil {
		t.Fatal(err)
	}
	s := newAdmissionTestServer(m, nil)
	now := time.Now()
	pm := &perfMonitor{hasSample: true}
	pm.latest.TimestampUnix = now.Unix()
	pm.latest.Host = HostMetrics{CPUCores: 2, MemTotalBytes: 8 << 30, MemAvailableBytes: 4 << 30}
	a := newWorkerAutoscaler(s, pm)
	a.now = func() time.Time { return now }
	release, ok := a.tryPermit()
	if !ok {
		t.Fatal("synthetic healthy gate unexpectedly closed")
	}
	defer release()
	previous := a.dispatchPolicy()
	if err := m.SetWorkers(1); err != nil {
		t.Fatal(err)
	}
	// Delay between a successful read and acquiring a.mu. A subsequent
	// committed policy must invalidate that snapshot before admission.
	a.mu.Lock()
	staleCapacity := a.dispatchLimitLocked(previous)
	a.mu.Unlock()
	if staleCapacity != 0 || !a.permitStillFits() {
		t.Fatal("stale snapshot authorized work or fresh policy stayed blocked")
	}
	if err := pg.SetSetting(settingWorkerAutoMax, "invalid"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.tryPermit(); ok || a.permitStillFits() || a.planAllowed() || a.TargetForTask(nil) != 0 {
		t.Fatal("previous policy reused after malformed read")
	}
	for _, status := range []AutoscalerStatus{a.Status(), a.Reconcile()} {
		if status.DispatchBlockReason != dispatchSettingsUnavailable || status.DispatchLimit != 0 || status.DispatchHeld != 1 {
			t.Fatal("settings failure invisible or lost existing permit")
		}
	}
	task := &Task{ID: "5", Status: "running", Queued: true, QueueMode: "resume"}
	m.tasks = map[string]*Task{task.ID: task}
	s.reconcileConcurrency()
	if !task.lifecycleSnapshot().Queued {
		t.Fatal("read failure released queued work")
	}
	if _, err := s.admitTask(task, "resume"); !errors.Is(err, errDispatchSettingsUnavailable) || !task.lifecycleSnapshot().Queued {
		t.Fatal("explicit admission used unreadable settings", err)
	}
	if err := m.SetWorkerScaleConfig(defaultWorkerScaleConfig()); err != nil {
		t.Fatal(err)
	}
	if !a.permitStillFits() || a.Status().DispatchBlockReason != "" {
		t.Fatal("repaired settings not re-read")
	}
}

func TestDispatchSettingsReadSnapshotAndCancellation(t *testing.T) {
	pg, _ := lifecycleOwner(t)
	defer resetDispatchForTest(t, pg)()
	m := &Manager{pg: pg}
	if err := m.SetWorkers(1); err != nil {
		t.Fatal(err)
	}
	// Occupy the only checkout so a real admission read remains in flight.
	held, err := pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback()
	ready := make(chan error, 1)
	base := pg.Stats().WaitCount
	go func() {
		_, err := m.dispatchSettings(context.Background())
		ready <- err
	}()
	start := time.Now()
	for pg.Stats().WaitCount == base {
		if time.Since(start) > time.Second {
			t.Fatal("admission did not request a fresh checkout")
		}
		time.Sleep(time.Millisecond)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.dispatchSettings(canceled); !errors.Is(err, errDispatchSettingsUnavailable) {
		t.Fatal("canceled request received an admission result", err)
	}
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-ready; err != nil {
		t.Fatal("canceled request poisoned concurrent admission", err)
	}

	pg.SetMaxOpenConns(4)
	var a, b dispatchSettingsPatch
	for dest, value := range map[*dispatchSettingsPatch]string{
		&a: `{"task_concurrency_enabled":true,"task_concurrency_limit":2,"workers":1,"worker_scale_mode":"fixed","worker_auto_min":1,"worker_auto_max":6,"worker_auto_cpu_high":71,"worker_auto_mem_high":75}`,
		&b: `{"task_concurrency_enabled":false,"task_concurrency_limit":7,"workers":3,"worker_scale_mode":"auto","worker_auto_min":3,"worker_auto_max":10,"worker_auto_cpu_high":84,"worker_auto_mem_high":92}`,
	} {
		if err := json.Unmarshal([]byte(value), dest); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for _, patch := range []dispatchSettingsPatch{a, b} {
		if err := m.updateDispatchSettings(t.Context(), patch); err != nil {
			t.Fatal(err)
		}
		cfg, err := m.dispatchSettings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		seen[cfg.revision()] = true
	}
	if len(seen) != 2 {
		t.Fatal("distinct policies share a revision")
	}
	go func() {
		for range 12 {
			for _, patch := range []dispatchSettingsPatch{a, b} {
				if err := m.updateDispatchSettings(t.Context(), patch); err != nil {
					ready <- err
					return
				}
			}
		}
		ready <- nil
	}()
	for range 36 {
		cfg, err := m.dispatchSettings(t.Context())
		if err != nil || !seen[cfg.revision()] {
			t.Error("read returned a partial or mixed settings snapshot", err)
			break
		}
	}
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
}

func TestDispatchSettingsStorageFailureIsNotUnlimited(t *testing.T) {
	healthy := &perfMonitor{hasSample: true}
	healthy.latest.TimestampUnix = time.Now().Unix()
	healthy.latest.Host = HostMetrics{CPUCores: 2, MemTotalBytes: 8 << 30, MemAvailableBytes: 4 << 30}
	missing := newWorkerAutoscaler(&Server{m: &Manager{}}, healthy)
	if _, ok := missing.tryPermit(); ok || missing.planAllowed() || missing.TargetForTask(nil) != 0 {
		t.Fatal("server with no database inherited standalone simulation defaults")
	}
	pg, lease := lifecycleOwner(t)
	m := &Manager{pg: pg}
	if _, err := m.dispatchSettings(t.Context()); err != nil {
		t.Fatal(err)
	}
	lease.Close()
	if err := pg.Close(); err != nil {
		t.Fatal(err)
	}
	if on, limit := m.ConcurrencyLimit(); !on || limit != 0 || m.Workers() != 0 {
		t.Fatal("connection failure reopened a previously read policy")
	}
	a := newWorkerAutoscaler(&Server{m: m}, nil)
	if _, ok := a.tryPermit(); ok || a.planAllowed() || a.Status().DispatchBlockReason != dispatchSettingsUnavailable {
		t.Fatal("connection failure used cached autoscaler settings")
	}
}
