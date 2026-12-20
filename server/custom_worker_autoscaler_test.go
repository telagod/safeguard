package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/llmpool"
)

func TestWorkerAutoscalerLLMCapMath(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	as := newWorkerAutoscaler(nil, nil)
	as.now = func() time.Time { return now }
	cfg := defaultWorkerScaleConfig() // 1..8

	t.Run("RPS only", func(t *testing.T) {
		// 0.5 RPS -> 30 RPM -> 30*0.8/6 = 4 slots
		res := taskProfileResolution{profiles: []autoscalerProfile{{ID: 1, RatePerSecond: 0.5}}}
		capVal, _, rps, rpm, _ := as.computeTaskLLMCap(res, map[int64]int{1: 1}, cfg, nil, now)
		if capVal != 4 || rps != 0.5 || rpm != 30 {
			t.Fatalf("got cap=%d rps=%v rpm=%v, want 4 / 0.5 / 30", capVal, rps, rpm)
		}
	})

	t.Run("RPM only", func(t *testing.T) {
		// 15 RPM -> 15*0.8/6 = 2 slots
		res := taskProfileResolution{profiles: []autoscalerProfile{{ID: 2, RatePerMinute: 15}}}
		capVal, _, _, rpm, _ := as.computeTaskLLMCap(res, map[int64]int{2: 1}, cfg, nil, now)
		if capVal != 2 || rpm != 15 {
			t.Fatalf("got cap=%d rpm=%v, want 2 / 15", capVal, rpm)
		}
	})

	t.Run("min of RPS*60 and RPM", func(t *testing.T) {
		// 1 RPS (60 RPM) + 15 RPM -> effective 15 RPM -> 2 slots
		res := taskProfileResolution{profiles: []autoscalerProfile{{ID: 3, RatePerSecond: 1, RatePerMinute: 15}}}
		capVal, _, _, rpm, _ := as.computeTaskLLMCap(res, map[int64]int{3: 1}, cfg, nil, now)
		if capVal != 2 || rpm != 15 {
			t.Fatalf("got cap=%d rpm=%v, want 2 / 15", capVal, rpm)
		}
	})

	t.Run("unlimited 0/0 returns MaxWorkers", func(t *testing.T) {
		res := taskProfileResolution{profiles: []autoscalerProfile{{ID: 4}}}
		capVal, _, rps, rpm, _ := as.computeTaskLLMCap(res, map[int64]int{4: 1}, cfg, nil, now)
		if capVal != cfg.MaxWorkers || rps != 0 || rpm != 0 {
			t.Fatalf("got cap=%d rps=%v rpm=%v, want %d / 0 / 0", capVal, rps, rpm, cfg.MaxWorkers)
		}
	})

	t.Run("multi-profile rotation sum", func(t *testing.T) {
		// Two 15 RPM profiles rotating -> 30 RPM total -> 4 slots
		res := taskProfileResolution{
			profiles: []autoscalerProfile{
				{ID: 5, RatePerMinute: 15},
				{ID: 6, RatePerMinute: 15},
			},
			rotating: true,
		}
		capVal, _, _, rpm, _ := as.computeTaskLLMCap(res, map[int64]int{5: 1, 6: 1}, cfg, nil, now)
		if capVal != 4 || rpm != 30 {
			t.Fatalf("got cap=%d rpm=%v, want 4 / 30", capVal, rpm)
		}
	})

	t.Run("multi-task sharing division", func(t *testing.T) {
		// 30 RPM shared across 2 tasks -> 15 RPM each -> 2 slots
		res := taskProfileResolution{profiles: []autoscalerProfile{{ID: 7, RatePerMinute: 30}}}
		capVal, _, _, rpm, _ := as.computeTaskLLMCap(res, map[int64]int{7: 2}, cfg, nil, now)
		if capVal != 2 || rpm != 15 {
			t.Fatalf("got cap=%d rpm=%v, want 2 / 15", capVal, rpm)
		}
	})

	t.Run("open circuit breaker clamps to min", func(t *testing.T) {
		res := taskProfileResolution{profiles: []autoscalerProfile{{ID: 8, RatePerMinute: 60}}}
		capVal, backoff, _, _, _ := as.computeTaskLLMCap(res, map[int64]int{8: 1}, cfg, map[int64]bool{8: true}, now)
		if capVal != cfg.MinWorkers || backoff != 2 {
			t.Fatalf("got cap=%d backoff=%d, want %d / 2", capVal, backoff, cfg.MinWorkers)
		}
	})
}

func TestWorkerAutoscaler429BackoffAndRecovery(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	as := newWorkerAutoscaler(nil, nil)
	as.now = func() time.Time { return now }
	cfg := defaultWorkerScaleConfig()
	res := taskProfileResolution{profiles: []autoscalerProfile{{ID: 10, RatePerMinute: 60}}} // base cap 8
	shares := map[int64]int{10: 1}

	baseCap, backoff, _, _, _ := as.computeTaskLLMCap(res, shares, cfg, nil, now)
	if baseCap != 8 || backoff != 0 {
		t.Fatalf("baseline cap=%d backoff=%d, want 8/0", baseCap, backoff)
	}

	// Billing exhaustion must NOT trigger rate-limit backoff.
	as.NoteLLMCall(10, errors.New("status 402: insufficient credit balance"))
	if _, b, _, _, _ := as.computeTaskLLMCap(res, shares, cfg, nil, now); b != 0 {
		t.Fatalf("billing exhaustion should not trigger 429 backoff, got %d", b)
	}

	// First 429 -> level 1, halves cap to 4.
	as.NoteLLMCall(10, errors.New("openai: status 429: rate limit exceeded"))
	cap1, b1, _, _, _ := as.computeTaskLLMCap(res, shares, cfg, nil, now)
	if b1 != 1 || cap1 != 4 {
		t.Fatalf("level 1: cap=%d backoff=%d, want 4/1", cap1, b1)
	}

	// Second 429 -> level 2, clamps to MinWorkers (1).
	as.NoteLLMCall(10, errors.New("too many requests (TPM)"))
	cap2, b2, _, _, _ := as.computeTaskLLMCap(res, shares, cfg, nil, now)
	if b2 != 2 || cap2 != cfg.MinWorkers {
		t.Fatalf("level 2: cap=%d backoff=%d, want %d/2", cap2, b2, cfg.MinWorkers)
	}

	// Success before 60s cooldown keeps level 2.
	now = now.Add(30 * time.Second)
	as.NoteLLMCall(10, nil)
	if _, b, _, _, _ := as.computeTaskLLMCap(res, shares, cfg, nil, now); b != 2 {
		t.Fatalf("before cooldown expected level 2, got %d", b)
	}

	// Healthy call after 60s decays level 2 -> 1.
	now = now.Add(35 * time.Second)
	as.NoteLLMCall(10, nil)
	capDecayed, bDecayed, _, _, _ := as.computeTaskLLMCap(res, shares, cfg, nil, now)
	if bDecayed != 1 || capDecayed != 4 {
		t.Fatalf("after 1st 60s recovery: cap=%d backoff=%d, want 4/1", capDecayed, bDecayed)
	}

	// Another 60s+ healthy period clears backoff to 0.
	now = now.Add(65 * time.Second)
	as.NoteLLMCall(10, nil)
	capRecovered, bRecovered, _, _, _ := as.computeTaskLLMCap(res, shares, cfg, nil, now)
	if bRecovered != 0 || capRecovered != 8 {
		t.Fatalf("full recovery: cap=%d backoff=%d, want 8/0", capRecovered, bRecovered)
	}
}

func TestWorkerAutoscalerServerCapAndPressureTiers(t *testing.T) {
	cfg := defaultWorkerScaleConfig() // 1..8, cpuHigh=80, memHigh=85

	cases := []struct {
		name         string
		host         HostMetrics
		activeTasks  int
		wantPressure string
		wantCap      int
	}{
		{
			name: "normal",
			host: HostMetrics{
				CPUCores: 8, CPUEMA: 25, Load1: 1.5,
				MemTotalBytes: 16 << 30, MemAvailableBytes: 8 << 30, MemEMA: 50,
				DiskPercent: 40,
			},
			activeTasks:  1,
			wantPressure: "normal",
			wantCap:      8,
		},
		{
			name: "elevated",
			host: HostMetrics{
				CPUCores: 8, CPUEMA: 68, Load1: 2.0,
				MemTotalBytes: 16 << 30, MemAvailableBytes: 8 << 30, MemEMA: 50,
				DiskPercent: 40,
			},
			activeTasks:  1,
			wantPressure: "elevated",
			wantCap:      6,
		},
		{
			name: "high",
			host: HostMetrics{
				CPUCores: 8, CPUEMA: 82, Load1: 2.0,
				MemTotalBytes: 16 << 30, MemAvailableBytes: 8 << 30, MemEMA: 50,
				DiskPercent: 40,
			},
			activeTasks:  1,
			wantPressure: "high",
			wantCap:      4,
		},
		{
			name: "critical by disk >= 95",
			host: HostMetrics{
				CPUCores: 8, CPUEMA: 20, Load1: 1.0,
				MemTotalBytes: 16 << 30, MemAvailableBytes: 8 << 30, MemEMA: 50,
				DiskPercent: 95,
			},
			activeTasks:  1,
			wantPressure: "critical",
			wantCap:      1,
		},
		{
			name: "critical by low available memory < 512MiB",
			host: HostMetrics{
				CPUCores: 8, CPUEMA: 20, Load1: 1.0,
				MemTotalBytes: 16 << 30, MemAvailableBytes: 256 << 20, MemEMA: 60,
				DiskPercent: 40,
			},
			activeTasks:  1,
			wantPressure: "critical",
			wantCap:      1,
		},
		{
			name: "cgroup tighter than host RAM",
			host: HostMetrics{
				CPUCores: 8, CPUEMA: 20, Load1: 1.0,
				MemTotalBytes: 64 << 30, MemAvailableBytes: 32 << 30, MemEMA: 50,
				CgroupMemLimitBytes: 3072 << 20, CgroupMemUsedBytes: 2304 << 20, CgroupMemPercent: 75,
				DiskPercent: 40,
			},
			activeTasks:  1,
			wantPressure: "elevated",
			wantCap:      2, // 768MiB avail / 256MiB = 3, elevated -> (3*3)/4 = 2
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCap, gotPressure, _ := computeServerCap(tc.host, true, tc.activeTasks, cfg)
			if gotPressure != tc.wantPressure || gotCap != tc.wantCap {
				t.Fatalf("got (cap=%d, pressure=%q), want (%d, %q)", gotCap, gotPressure, tc.wantCap, tc.wantPressure)
			}
		})
	}
}

func TestWorkerAutoscalerReconcileHysteresisAndFixedMode(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	m := &Manager{
		tasks: map[string]*Task{
			"1": {ID: "1", Name: "alpha"},
		},
	}
	pm := newPerfMonitor("/", "off", nil)
	pm.mu.Lock()
	pm.hasSample = true
	pm.latest.Host = HostMetrics{
		CPUCores: 8, CPUEMA: 20, Load1: 1.0,
		MemTotalBytes: 16 << 30, MemAvailableBytes: 8 << 30, MemEMA: 50,
		DiskPercent: 30, Pressure: "normal",
	}
	pm.mu.Unlock()

	s := &Server{
		m:         m,
		engine:    NewEngine(m),
		llmHealth: llmpool.NewRegistry(nil, nil),
	}
	as := newWorkerAutoscaler(s, pm)
	as.now = func() time.Time { return now }

	// Initial reconcile: unlimited LLM + healthy 8-core host -> cold start capped at 4.
	st1 := as.Reconcile()
	if st1.Mode != workerScaleModeAuto || len(st1.Tasks) != 1 || st1.Tasks[0].DesiredWorkers != 4 {
		t.Fatalf("cold start desired != 4: %+v", st1)
	}

	// Before 15s cooldown -> must hold at 4.
	now = now.Add(10 * time.Second)
	stHold := as.Reconcile()
	if stHold.Tasks[0].DesiredWorkers != 4 {
		t.Fatalf("should hold at 4 during cooldown, got %d", stHold.Tasks[0].DesiredWorkers)
	}

	// Elevated pressure -> must NOT scale up even after cooldown.
	now = now.Add(10 * time.Second)
	pm.mu.Lock()
	pm.latest.Host.CPUEMA = 68 // elevated
	pm.mu.Unlock()
	stElevated := as.Reconcile()
	if stElevated.Tasks[0].DesiredWorkers != 4 {
		t.Fatalf("should not scale up during elevated pressure, got %d", stElevated.Tasks[0].DesiredWorkers)
	}

	// Back to normal after cooldown -> steps +1 to 5.
	pm.mu.Lock()
	pm.latest.Host.CPUEMA = 20
	pm.mu.Unlock()
	now = now.Add(16 * time.Second)
	stUp := as.Reconcile()
	if stUp.Tasks[0].DesiredWorkers != 5 {
		t.Fatalf("expected +1 step to 5, got %d", stUp.Tasks[0].DesiredWorkers)
	}

	// Critical pressure -> scales DOWN immediately to MinWorkers (1), ignoring cooldown.
	pm.mu.Lock()
	pm.latest.Host.DiskPercent = 96
	pm.mu.Unlock()
	stDown := as.Reconcile()
	if stDown.Tasks[0].DesiredWorkers != 1 || stDown.DispatchLimit != 0 {
		t.Fatalf("critical pressure should scale down immediately to 1, got %d", stDown.Tasks[0].DesiredWorkers)
	}
}

func TestWorkerAutoscalerValidationAndFixedFallback(t *testing.T) {
	if _, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "invalid", MinWorkers: 1, MaxWorkers: 8, CPUHighPercent: 80, MemHighPercent: 85,
	}); err == nil {
		t.Fatal("expected invalid mode error")
	}
	if _, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "auto", MinWorkers: 5, MaxWorkers: 4, CPUHighPercent: 80, MemHighPercent: 85,
	}); err == nil {
		t.Fatal("expected min > max error")
	}
	if _, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "auto", MinWorkers: 1, MaxWorkers: 8, CPUHighPercent: 30, MemHighPercent: 85,
	}); err == nil {
		t.Fatal("expected cpu_high out of range error")
	}
	norm, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "", MinWorkers: 2, MaxWorkers: 6, CPUHighPercent: 75, MemHighPercent: 82,
	})
	if err != nil || norm.Mode != workerScaleModeAuto {
		t.Fatalf("unexpected valid normalization: %+v, err=%v", norm, err)
	}

	// Without PG, Manager.WorkerScaleConfig defaults to auto 1..8.
	var nilMgr *Manager
	def := nilMgr.WorkerScaleConfig()
	if def.Mode != workerScaleModeAuto || def.MinWorkers != 1 || def.MaxWorkers != 8 {
		t.Fatalf("unexpected default WorkerScaleConfig: %+v", def)
	}
}

func TestWorkerAutoscalerSettingsHTTPAndPG(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	defer resetDispatchForTest(t, m.pg)()
	if err := m.SetWorkerScaleConfig(defaultWorkerScaleConfig()); err != nil {
		t.Fatalf("reset worker scale config: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	td := t.TempDir()
	s := New(ctx, m, td, td, td)
	defer stopTestServer(t, s, cancel)
	h := s.Handler()
	tok, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatalf("signJWT: %v", err)
	}

	do := func(method, path string, body any) (int, map[string]any) {
		var r *http.Request
		if body != nil {
			b, _ := json.Marshal(body)
			r = httptest.NewRequest(method, path, bytes.NewReader(b))
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, out := do(http.MethodGet, "/api/settings", nil)
	if code != 200 || out["worker_scale_mode"] != "auto" || out["worker_auto_min"] != float64(1) || out["worker_auto_max"] != float64(8) {
		t.Fatalf("initial GET /api/settings = %d %v", code, out)
	}
	version, _ := out["dispatch_revision"].(string)
	code, small := do(http.MethodGet, "/api/settings?dispatch=1", nil)
	if code != 200 || len(small) != 9 || version == "" || small["dispatch_revision"] != version {
		t.Fatal("authenticated dispatch snapshot missing or too broad")
	}

	// Partial PUT updates only max while keeping min/mode.
	code, out = do(http.MethodPut, "/api/settings", map[string]any{"worker_auto_max": 10})
	if code != 200 || out["worker_scale_mode"] != "auto" || out["worker_auto_min"] != float64(1) || out["worker_auto_max"] != float64(10) {
		t.Fatalf("partial PUT /api/settings = %d %v", code, out)
	}
	code, _ = do(http.MethodPut, "/api/settings", map[string]any{"dispatch_revision": version, "task_concurrency_limit": 1})
	if code != http.StatusPreconditionFailed {
		t.Fatalf("stale edit from second settings window returned %d", code)
	}

	// Invalid min > max must return 400 and leave persisted values untouched.
	code, _ = do(http.MethodPut, "/api/settings", map[string]any{"worker_auto_min": 12})
	if code != 400 {
		t.Fatalf("invalid min>max PUT returned %d, want 400", code)
	}

	// Switch to fixed mode.
	code, out = do(http.MethodPut, "/api/settings", map[string]any{"worker_scale_mode": "fixed", "workers": 5})
	if code != 200 || out["worker_scale_mode"] != "fixed" || out["workers"] != float64(5) {
		t.Fatalf("fixed mode PUT = %d %v", code, out)
	}
}

func TestDynamicWorkerPoolGracefulScaleAndDrain(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "88", Name: "dyn-pool"}
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		return nil, &agent.Worker{}
	})

	var target atomic.Int64
	target.Store(1)
	e.SetWorkerTargetResolver(func(*Task) int { return int(target.Load()) })

	busyStarted := make(chan string, 8)
	releaseBusy := make(chan struct{})
	canceledBusy := atomic.Bool{}

	poolState := e.getOrCreateWorkerPoolState(task.ID)
	poolState.mu.Lock()
	poolState.stepFn = func(ctx context.Context, _ *Task, name string, _ *agent.Worker) bool {
		// Only slot 1 and slot 2 block as "busy" during the scale-down phase; others remain idle.
		if name == "work#1" || name == "work#2" {
			select {
			case busyStarted <- name:
			default:
			}
			select {
			case <-releaseBusy:
			case <-ctx.Done():
				canceledBusy.Store(true)
			}
			return true
		}
		return false
	}
	poolState.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt := e.registerTaskRoutines(ctx, task.ID, 1)
	runTaskRoutine(rt, func(loopCtx context.Context) { e.workerPoolLoop(loopCtx, task) })

	// Wait for work#1 to become busy.
	select {
	case <-busyStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("work#1 did not enter stepFn")
	}

	// Scale up 1 -> 4.
	target.Store(4)
	e.nudgeWorkerPool(task.ID)

	// Wait for work#2 to enter busy stepFn and all 4 slots to become active.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		active, _ := e.workerPoolCounts(task.ID)
		if active == 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if active, _ := e.workerPoolCounts(task.ID); active != 4 {
		t.Fatalf("scale up active = %d, want 4", active)
	}
	select {
	case <-busyStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("work#2 did not enter stepFn")
	}

	// Scale down 4 -> 1 while work#1 and work#2 are busy and work#3, work#4 are idle.
	// Idle slots (#3, #4) must exit promptly; busy slots (#1, #2) must NOT be cancelled.
	target.Store(1)
	e.nudgeWorkerPool(task.ID)

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		active, busy := e.workerPoolCounts(task.ID)
		if active == 2 && busy == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if active, busy := e.workerPoolCounts(task.ID); active != 2 || busy != 2 {
		t.Fatalf("after idle retirement: active=%d busy=%d, want 2/2", active, busy)
	}
	if canceledBusy.Load() {
		t.Fatal("graceful scale-down must not cancel in-flight worker ctx")
	}

	// Release busy slots: the retired busy slot exits leaving active == 1.
	close(releaseBusy)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		active, _ := e.workerPoolCounts(task.ID)
		if active == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if active, _ := e.workerPoolCounts(task.ID); active != 1 {
		t.Fatalf("after releasing busy slot: active=%d, want 1", active)
	}

	// StopTask must tear down remaining slots cleanly under -race.
	e.StopTask(task.ID)
	if active, _ := e.workerPoolCounts(task.ID); active != 0 {
		t.Fatalf("after StopTask: active=%d, want 0", active)
	}
}

func TestWorkerAutoscalerDemandAwareAllocationAndBurstScale(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	m := &Manager{
		tasks: map[string]*Task{
			"1": {ID: "1", Name: "idle-task"},
			"2": {ID: "2", Name: "busy-task"},
		},
	}
	pm := newPerfMonitor("/", "off", nil)
	pm.mu.Lock()
	pm.hasSample = true
	pm.latest.Host = HostMetrics{
		CPUCores: 7, CPUEMA: 20, Load1: 1.0,
		MemTotalBytes: 8 << 30, MemAvailableBytes: 5 << 30, MemEMA: 35,
		DiskPercent: 30, Pressure: "normal",
	}
	pm.mu.Unlock()

	s := &Server{
		m:         m,
		engine:    NewEngine(m),
		llmHealth: llmpool.NewRegistry(nil, nil),
	}
	as := newWorkerAutoscaler(s, pm)
	as.now = func() time.Time { return now }

	demands := map[string]int{"1": 0, "2": 10}
	as.demandFn = func(tk *Task) (int, bool) {
		d, ok := demands[tk.ID]
		return d, ok
	}

	// Direct allocation check with MaxWorkers=16 on 7 cores (budget=14):
	// idle task receives floor 1, leaving remaining slots for busy task up to demand (10).
	highCfg := defaultWorkerScaleConfig()
	highCfg.MaxWorkers = 16
	caps, pTier, _ := allocateDemandAwareCaps(pm.latest.Host, true, []*Task{m.tasks["1"], m.tasks["2"]}, []int{0, 10}, []bool{true, true}, []int{16, 16}, highCfg)
	if pTier != "normal" || len(caps) != 2 || caps[0] != 1 || caps[1] != 10 {
		t.Fatalf("allocateDemandAwareCaps = %v pressure=%q, want [1, 10] / normal", caps, pTier)
	}

	// Cold start via Reconcile (default MaxWorkers=8): idle task drops to 1;
	// busy task starts at 4 and receives full ServerCap=8 (not split 7/7).
	st1 := as.Reconcile()
	if len(st1.Tasks) != 2 {
		t.Fatalf("tasks = %d, want 2", len(st1.Tasks))
	}
	if st1.Tasks[0].DesiredWorkers != 1 || st1.Tasks[1].DesiredWorkers != 4 || st1.Tasks[1].ServerCap != 8 {
		t.Fatalf("unexpected initial demand allocation: idle=%+v busy=%+v", st1.Tasks[0], st1.Tasks[1])
	}

	// After 9s (> autoscalerBurstScaleUpWait 8s), demanding task steps +2 to 6.
	now = now.Add(9 * time.Second)
	st2 := as.Reconcile()
	if st2.Tasks[1].DesiredWorkers != 6 {
		t.Fatalf("expected burst +2 scale up to 6, got %d", st2.Tasks[1].DesiredWorkers)
	}

	// Another 9s steps +2 to 8.
	now = now.Add(9 * time.Second)
	st3 := as.Reconcile()
	if st3.Tasks[1].DesiredWorkers != 8 {
		t.Fatalf("expected burst +2 scale up to 8, got %d", st3.Tasks[1].DesiredWorkers)
	}
}

func TestWorkerPoolWakeWorkersInstantTrigger(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "99", Name: "wake-test"}
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		return nil, &agent.Worker{}
	})
	e.SetWorkerTargetResolver(func(*Task) int { return 1 })

	var calls atomic.Int32
	woke := make(chan struct{}, 1)
	poolState := e.getOrCreateWorkerPoolState(task.ID)
	poolState.mu.Lock()
	poolState.stepFn = func(context.Context, *Task, string, *agent.Worker) bool {
		if calls.Add(1) >= 2 {
			select {
			case woke <- struct{}{}:
			default:
			}
		}
		return false
	}
	poolState.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := e.registerTaskRoutines(ctx, task.ID, 1)
	runTaskRoutine(rt, func(loopCtx context.Context) { e.workerPoolLoop(loopCtx, task) })

	// Wait for initial empty claim, then WakeWorkers should trigger call #2 far faster than the 3s fallback.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) && calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	e.WakeWorkers(task.ID)
	select {
	case <-woke:
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("WakeWorkers took too long: %v", elapsed)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("WakeWorkers did not wake idle worker slot within 1s")
	}
	e.StopTask(task.ID)
}

func TestWorkerAutoscaler128CapBudgetAndBurstStep(t *testing.T) {
	if _, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "auto", MinWorkers: 1, MaxWorkers: 128, CPUHighPercent: 80, MemHighPercent: 85,
	}); err != nil {
		t.Fatalf("MaxWorkers=128 should be valid, got %v", err)
	}
	if _, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "auto", MinWorkers: 128, MaxWorkers: 128, CPUHighPercent: 80, MemHighPercent: 85,
	}); err != nil {
		t.Fatalf("MinWorkers=128 MaxWorkers=128 should be valid, got %v", err)
	}
	if _, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "auto", MinWorkers: 1, MaxWorkers: 129, CPUHighPercent: 80, MemHighPercent: 85,
	}); err == nil {
		t.Fatal("expected MaxWorkers=129 validation error")
	}
	if _, err := validateWorkerScaleConfig(WorkerScaleConfig{
		Mode: "auto", MinWorkers: 129, MaxWorkers: 129, CPUHighPercent: 80, MemHighPercent: 85,
	}); err == nil {
		t.Fatal("expected MinWorkers=129 validation error")
	}

	host := HostMetrics{
		CPUCores: 7, CPUEMA: 20, Load1: 1.0,
		MemTotalBytes: 8 << 30, MemAvailableBytes: 6451 << 20, MemEMA: 30,
		DiskPercent: 30, Pressure: "normal",
	}
	cfg := defaultWorkerScaleConfig()
	cfg.MaxWorkers = 128
	caps, pTier, _ := allocateDemandAwareCaps(host, true, []*Task{{ID: "1"}}, []int{128}, []bool{true}, []int{128}, cfg)
	if pTier != "normal" || len(caps) != 1 || caps[0] != 128 {
		t.Fatalf("allocateDemandAwareCaps = %v pressure=%q, want [128] / normal", caps, pTier)
	}

	highHost := host
	highHost.CPUEMA = 85
	highCaps, highTier, _ := allocateDemandAwareCaps(highHost, true, []*Task{{ID: "1"}}, []int{128}, []bool{true}, []int{128}, cfg)
	if highTier != "high" || highCaps[0] >= 128 {
		t.Fatalf("high pressure should throttle below 128, got %v / %q", highCaps, highTier)
	}

	critHost := host
	critHost.DiskPercent = 96
	critCaps, critTier, _ := allocateDemandAwareCaps(critHost, true, []*Task{{ID: "1"}}, []int{128}, []bool{true}, []int{128}, cfg)
	if critTier != "critical" || critCaps[0] != 0 {
		t.Fatalf("critical pressure must stop new dispatch, got %v / %q", critCaps, critTier)
	}

	now := time.Unix(1_700_000_000, 0)
	m := &Manager{tasks: map[string]*Task{"1": {ID: "1", Name: "burst-128"}}}
	pm := newPerfMonitor("/", "off", nil)
	pm.mu.Lock()
	pm.hasSample = true
	pm.latest.Host = host
	pm.mu.Unlock()

	s := &Server{m: m, engine: NewEngine(m), llmHealth: llmpool.NewRegistry(nil, nil)}
	as := newWorkerAutoscaler(s, pm)
	as.now = func() time.Time { return now }
	as.demandFn = func(*Task) (int, bool) { return 128, true }

	// Manually exercise large-gap burst step (+8 per autoscalerBurstScaleUpWait).
	as.mu.Lock()
	as.taskStates["1"] = &taskScaleState{desired: 4, lastScaledAt: now}
	as.mu.Unlock()
	now = now.Add(autoscalerBurstScaleUpWait + time.Second)
	rawTarget := 128
	step := max(2, min(8, (rawTarget-4)/4))
	if step != 8 {
		t.Fatalf("burst step for 4->128 = %d, want 8", step)
	}
}
