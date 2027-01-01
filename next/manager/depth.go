package manager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/store"
)

// ForkSnapshot is a scout fork tracked by a running engagement.
type ForkSnapshot struct {
	ID        int        `json:"id"`
	Question  string     `json:"question"`
	Status    string     `json:"status"` // running | done
	Summary   string     `json:"summary,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// HypothesisView mirrors kernel/orch.Hypothesis for API responses.
type HypothesisView = orch.Hypothesis

type DepthCounts struct {
	HypothesesTotal     int `json:"hypotheses_total"`
	HypothesesOpen      int `json:"hypotheses_open"`
	HypothesesActive    int `json:"hypotheses_active"`
	HypothesesVerified  int `json:"hypotheses_verified"`
	HypothesesRefuted   int `json:"hypotheses_refuted"`
	HypothesesExhausted int `json:"hypotheses_exhausted"`
	VerifiedLoot        int `json:"verified_loot"`
	DeadEnds            int `json:"dead_ends"`
	ForksRunning        int `json:"forks_running"`
	ForksDone           int `json:"forks_done"`
	CVEHypotheses       int `json:"cve_hypotheses"`
}

// RunDepth is returned by GET /api/runs/{id}/depth and embedded in cards.
type RunDepth struct {
	RunID                  string                `json:"run_id"`
	Status                 string                `json:"status"`
	Phase                  string                `json:"phase"` // queued | init | exploit | expansion | done
	ExpansionCycle         int                   `json:"expansion_cycle"`
	CurrentHypothesisID    string                `json:"current_hypothesis_id,omitempty"`
	CurrentHypothesis      string                `json:"current_hypothesis,omitempty"` // UI contract field: title
	CurrentHypothesisTitle string                `json:"current_hypothesis_title,omitempty"`
	IsCVEFocused           bool                  `json:"is_cve_focused"`
	QueueBlockedReason     string                `json:"queue_blocked_reason,omitempty"`
	MaxRounds              int                   `json:"max_rounds"`
	MaxDurationSec         int                   `json:"max_duration_sec"`
	Rounds                 int                   `json:"rounds"`
	TokensUsed             int64                 `json:"tokens_used"`
	Restarts               int                   `json:"restarts"`
	Counts                 DepthCounts           `json:"counts"`
	Hypotheses             []*HypothesisView     `json:"hypotheses"`
	DeadEnds               []string              `json:"dead_ends"`
	Forks                  []ForkSnapshot        `json:"forks"`
	Stagnation             *orch.StagnationState `json:"stagnation,omitempty"`
	UpdatedAt              time.Time             `json:"updated_at"`
}

// runDepthLive tracks per-run in-memory live depth telemetry fed by OnEvent.
type runDepthLive struct {
	mu             sync.RWMutex
	expansionCycle int
	activeHypID    string
	forks          map[int]*forkLive
}

type forkLive struct {
	question  string
	summary   string
	running   bool
	startedAt time.Time
	endedAt   time.Time
}

func (m *Manager) depthLiveFor(runID string) *runDepthLive {
	m.depthMu.Lock()
	defer m.depthMu.Unlock()
	if m.depthLive == nil {
		m.depthLive = map[string]*runDepthLive{}
	}
	dl := m.depthLive[runID]
	if dl == nil {
		dl = &runDepthLive{forks: map[int]*forkLive{}}
		m.depthLive[runID] = dl
	}
	return dl
}

func (dl *runDepthLive) onEvent(ev orch.Event) {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	switch ev.Kind {
	case "deep_cycle":
		if v, ok := ev.Data["cycle"].(int); ok {
			dl.expansionCycle = v
		} else {
			dl.expansionCycle++
		}
	case "hypothesis":
		dl.activeHypID, _ = ev.Data["hypothesis_id"].(string)
	case "hypothesis_done", "hypothesis_closed":
		dl.activeHypID = ""
	case "fork_start":
		if fid, ok := anyInt(ev.Data["fork_id"]); ok {
			dl.forks[fid] = &forkLive{question: ev.Message, running: true, startedAt: time.Now()}
		}
	case "fork_end":
		if fid, ok := anyInt(ev.Data["fork_id"]); ok {
			fl := dl.forks[fid]
			if fl == nil {
				fl = &forkLive{startedAt: time.Now()}
				dl.forks[fid] = fl
			}
			fl.running = false
			fl.summary = ev.Message
			fl.endedAt = time.Now()
		}
	}
}

func anyInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	}
	return 0, false
}

// IsCVEFocusedRun reports whether a run's target/objective is primarily CVE/component-version driven.
func IsCVEFocusedRun(r *store.Run) bool {
	if r == nil {
		return false
	}
	s := strings.ToLower(r.Target + " " + r.Objective)
	// Explicit hints of legacy secret/key hunting dominate even if CVE mentioned in passing.
	secretHeavy := strings.Contains(s, "硬编码") && strings.Contains(s, "key") ||
		strings.Contains(s, "vertex") && strings.Contains(s, "sa json") ||
		strings.Contains(s, "sa-json-hunt") || strings.Contains(s, "凭据判活") ||
		strings.Contains(s, "gemini/vertex 凭据狩猎") || strings.Contains(s, "apk 硬编码")
	if secretHeavy {
		return false
	}
	for _, kw := range []string{"cve", "版本", "version", "组件", "nuclei", "漏洞利用", "利用链", "vuln", "rce", "unauth", "sql注入", "认证绕过", "反序列化", "ssrf"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// RunDepthFor builds a complete depth snapshot for one run (live orch memory + ledger.json disk fallback).
func (m *Manager) RunDepthFor(ctx context.Context, r *store.Run) *RunDepth {
	out := &RunDepth{
		RunID: r.ID, Status: r.Status, Phase: "init", MaxRounds: r.MaxRounds, MaxDurationSec: r.MaxDurationSec,
		Rounds: r.Rounds, TokensUsed: r.TokensUsed, Restarts: r.Restarts, IsCVEFocused: IsCVEFocusedRun(r),
		Hypotheses: []*HypothesisView{}, DeadEnds: []string{}, Forks: []ForkSnapshot{}, UpdatedAt: time.Now(),
	}
	if r.Status == store.RunStatusQueued {
		out.Phase = "queued"
		out.QueueBlockedReason = m.QueueBlockedReason(ctx, r)
		return out
	}
	if r.Status != store.RunStatusRunning {
		out.Phase = "done"
	}

	// 1. Gather from live in-memory Orch if running in this process; fallback to ledger.json on disk.
	var hyps []*HypothesisView
	var deadEnds []string
	var activeID string
	var expansionCycle int
	var forks []ForkSnapshot
	liveFound := false

	m.mu.Lock()
	ar := m.active[r.ID]
	m.mu.Unlock()
	if ar != nil {
		if o := ar.orch.Load(); o != nil {
			liveFound = true
			ledger := o.LedgerHandle()
			if ledger != nil {
				rawHyps, rawDead := ledger.SnapshotAll()
				hyps = rawHyps
				deadEnds = rawDead
			}
			ss := o.StagnationSnapshot()
			out.Stagnation = &ss
			aid, cyc, fks := o.SnapshotRuntimeInfo()
			activeID = aid
			expansionCycle = cyc
			for _, f := range fks {
				fs := ForkSnapshot{ID: f.ID, Question: f.Question, Status: "done", Summary: f.Summary}
				if f.Running {
					fs.Status = "running"
				}
				st := f.StartedAt
				fs.StartedAt = &st
				if !f.EndedAt.IsZero() {
					et := f.EndedAt
					fs.EndedAt = &et
				}
				forks = append(forks, fs)
			}
		}
	}
	if !liveFound {
		// Read persisted ledger.json from host WorkDir.
		lr := loadLedgerFile(m.ledgerFilePath(r.ID))
		hyps = lr
		deadEnds = loadDeadEndsFromJournalOrFile(m.ledgerFilePath(r.ID))
		// Also merge any fork_start/fork_end or deep_cycle signals already persisted in v2_events.
		forks, expansionCycle, activeID = m.reconstructFromEvents(ctx, r.ID, hyps)
	}
	if forks == nil {
		forks = []ForkSnapshot{}
	}
	if deadEnds == nil {
		deadEnds = []string{}
	}
	// If run is done and no active ID from memory, clear active ID; keep hypotheses statuses.
	if r.Status != store.RunStatusRunning {
		activeID = ""
	}
	out.ExpansionCycle = expansionCycle
	out.CurrentHypothesisID = activeID

	// Sort hypotheses: active first, then priority desc, then updated_at desc.
	sort.Slice(hyps, func(i, j int) bool {
		ai, aj := hyps[i].Status == orch.HypActive, hyps[j].Status == orch.HypActive
		if ai != aj {
			return ai
		}
		if hyps[i].PriorityScore != hyps[j].PriorityScore {
			return hyps[i].PriorityScore > hyps[j].PriorityScore
		}
		return hyps[i].UpdatedAt.After(hyps[j].UpdatedAt)
	})
	out.Hypotheses = hyps

	for _, h := range hyps {
		out.Counts.HypothesesTotal++
		switch h.Status {
		case orch.HypOpen:
			out.Counts.HypothesesOpen++
		case orch.HypActive:
			out.Counts.HypothesesActive++
		case orch.HypVerified:
			out.Counts.HypothesesVerified++
		case orch.HypRefuted:
			out.Counts.HypothesesRefuted++
		case orch.HypExhausted:
			out.Counts.HypothesesExhausted++
		}
		if h.ID == activeID {
			out.CurrentHypothesis = h.Title
			out.CurrentHypothesisTitle = h.Title
		}
		kind := strings.ToLower(h.Kind)
		titleLow := strings.ToLower(h.Title)
		if kind == "cve" || strings.Contains(kind, "cve") || strings.Contains(titleLow, "cve-") {
			out.Counts.CVEHypothesesInc()
		}
	}
	for _, f := range forks {
		if f.Status == "running" {
			out.Counts.ForksRunning++
		} else {
			out.Counts.ForksDone++
		}
	}
	if out.Counts.ForksRunning == 0 && out.Counts.ForksDone == 0 {
		// fallback from persisted fork events
		out.Counts.ForksDone, out.Counts.ForksRunning = m.forkCountsFromEvents(ctx, r.ID)
	}
	out.Counts.DeadEnds = len(deadEnds)
	// Keep last 80 dead ends (most relevant recent).
	if len(deadEnds) > 80 {
		out.DeadEnds = deadEnds[len(deadEnds)-80:]
	} else {
		out.DeadEnds = deadEnds
	}
	if out.DeadEnds == nil {
		out.DeadEnds = []string{}
	}
	if verifiedCounts, err := m.store.CountVerifiedLootByRun(ctx, []string{r.ID}); err == nil {
		out.Counts.VerifiedLoot = verifiedCounts[r.ID]
	}

	// Phase classification
	if out.Phase != "done" {
		if activeID != "" {
			out.Phase = "exploit"
		} else if expansionCycle > 0 {
			out.Phase = "expansion"
		} else if out.Counts.HypothesesTotal > 0 {
			out.Phase = "exploit"
		} else {
			out.Phase = "init"
		}
	}
	return out
}

func (c *DepthCounts) CVEHypothesesInc() { c.CVEHypotheses += 1 }

func loadLedgerFile(path string) []*HypothesisView {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []*HypothesisView{}
	}
	var data struct {
		Hypotheses []*HypothesisView `json:"hypotheses"`
		DeadEnds   []string          `json:"dead_ends"`
	}
	if json.Unmarshal(raw, &data) != nil || data.Hypotheses == nil {
		return []*HypothesisView{}
	}
	return data.Hypotheses
}

func loadDeadEndsFromJournalOrFile(ledgerPath string) []string {
	raw, err := os.ReadFile(ledgerPath)
	if err != nil {
		return nil
	}
	var data struct {
		DeadEnds []string `json:"dead_ends"`
	}
	_ = json.Unmarshal(raw, &data)
	return data.DeadEnds
}

func (m *Manager) reconstructFromEvents(ctx context.Context, runID string, hyps []*HypothesisView) (forks []ForkSnapshot, cycle int, activeID string) {
	// Read up to latest 1500 events (only kinds needed, filtered in SQL for efficiency).
	evs, err := m.store.ListEventsByKindsSince(ctx, runID, 0, []string{"deep_cycle", "hypothesis", "hypothesis_done", "hypothesis_closed", "fork_start", "fork_end"}, 2000)
	if err != nil {
		return nil, 0, ""
	}
	fmap := map[int]*ForkSnapshot{}
	for _, e := range evs {
		switch e.Kind {
		case "deep_cycle":
			if e.Data != nil {
				if c, ok := anyInt(e.Data["cycle"]); ok {
					cycle = c
				}
			}
			if cycle == 0 {
				cycle++
			}
		case "hypothesis":
			if e.Data != nil {
				activeID, _ = e.Data["hypothesis_id"].(string)
			}
		case "hypothesis_done", "hypothesis_closed":
			activeID = ""
		case "fork_start", "fork_end":
			fid := 0
			if e.Data != nil {
				fid, _ = anyInt(e.Data["fork_id"])
			}
			if fid == 0 {
				fid = -int(e.Seq)
			}
			f := fmap[fid]
			if f == nil {
				f = &ForkSnapshot{ID: fid, Status: "running"}
				if e.Kind == "fork_start" {
					f.Question = e.Text
				}
				st := e.CreatedAt
				f.StartedAt = &st
				fmap[fid] = f
			}
			if e.Kind == "fork_end" {
				f.Status = "done"
				f.Summary = e.Text
				et := e.CreatedAt
				f.EndedAt = &et
			}
		}
	}
	for _, f := range fmap {
		forks = append(forks, *f)
	}
	sort.Slice(forks, func(i, j int) bool { return forks[i].ID > forks[j].ID })
	if len(forks) > 30 {
		forks = forks[:30]
	}
	return forks, cycle, activeID
}

func (m *Manager) forkCountsFromEvents(ctx context.Context, runID string) (done, running int) {
	forks, _, _ := m.reconstructFromEvents(ctx, runID, nil)
	for _, f := range forks {
		if f.Status == "done" {
			done++
		} else {
			running++
		}
	}
	return done, running
}

// QueueBlockedReason diagnoses why a queued run has not been admitted yet.
func (m *Manager) QueueBlockedReason(ctx context.Context, r *store.Run) string {
	if r == nil || r.Status != store.RunStatusQueued {
		return ""
	}
	m.mu.Lock()
	_, activeInMem := m.active[r.ID]
	m.mu.Unlock()
	if activeInMem {
		return ""
	}
	paused, reason, maxC, running := m.SchedulerState(ctx)
	if paused && reason != "" {
		return reason
	}
	s := m.settings.Current(ctx)
	maxCVal := maxC
	if maxCVal > 0 && running >= maxCVal {
		return "全局并发已满"
	}
	// Per-bot cap diagnosis
	if r.BotID != "" {
		if b, err := m.store.GetBot(ctx, r.BotID); err == nil && b.MaxConcurrentRuns > 0 {
			if n, cerr := m.store.CountBotActiveRuns(ctx, r.BotID); cerr == nil && n >= b.MaxConcurrentRuns {
				return "该 Bot 并发配额已满（运行中 " + itoa(int64(n)) + "/" + itoa(int64(b.MaxConcurrentRuns)) + "）"
			}
		}
	}
	if s.Autoscale.TargetLeaseEnabled && m.hasTargetLeaseConflict(ctx, r) {
		return "目标主机租约冲突（同目标已有任务在跑）"
	}
	_ = paused
	_ = maxC
	_ = running
	return "等待调度器分配沙箱槽位"
}

func (m *Manager) hasTargetLeaseConflict(ctx context.Context, cand *store.Run) bool {
	actives, _ := m.store.ListRunsByStatus(ctx, store.RunStatusRunning, 100)
	for _, ar := range actives {
		for _, k := range store.RunTargetKeys(cand) {
			for _, ak := range store.RunTargetKeys(ar) {
				if k == ak {
					return true
				}
			}
		}
	}
	return false
}

// RunCardDepth summarizes depth fields for the list endpoint without heavy work.
type RunCardDepth struct {
	HypTotal       int
	HypVerified    int
	HypActive      int
	HypOpen        int
	HypRefuted     int
	ExpansionCycle int
	CurrentHyp     string
	IsCVEFocused   bool
	QueueBlocked   string
}

// RunCardDepthsBatch computes lightweight list-card summaries:
//   - counts from the live in-memory ledger when the run is active in this
//     process, otherwise from a size/mtime-cached ledger.json summary (so a
//     polling /api/runs never re-reads and re-parses hundreds of files)
//   - queue reasons from one batched scheduler diagnosis
func (m *Manager) RunCardDepthsBatch(ctx context.Context, runs []*store.Run) map[string]RunCardDepth {
	out := map[string]RunCardDepth{}
	qReasons := m.BatchQueueBlockedReasons(ctx, runs)
	for _, r := range runs {
		cd := RunCardDepth{IsCVEFocused: IsCVEFocusedRun(r)}
		if r.Status == store.RunStatusRunning || r.Status == store.RunStatusDone {
			hyps, ok := m.liveLedgerHyps(r.ID)
			if !ok {
				hyps = m.ledgerSummaryDisk(r.ID)
			}
			cd.HypTotal = len(hyps)
			for _, h := range hyps {
				switch h.Status {
				case orch.HypVerified:
					cd.HypVerified++
				case orch.HypActive:
					cd.HypActive++
					if cd.CurrentHyp == "" {
						cd.CurrentHyp = h.Title
					}
				case orch.HypOpen:
					cd.HypOpen++
				case orch.HypRefuted:
					cd.HypRefuted++
				}
			}
		}
		cd.QueueBlocked = qReasons[r.ID]
		out[r.ID] = cd
	}
	return out
}

// liveLedgerHyps returns the in-memory ledger snapshot for runs executing in
// this process (no disk I/O, no parse).
func (m *Manager) liveLedgerHyps(runID string) ([]*orch.Hypothesis, bool) {
	m.mu.Lock()
	ar := m.active[runID]
	m.mu.Unlock()
	if ar == nil {
		return nil, false
	}
	o := ar.orch.Load()
	if o == nil {
		return nil, false
	}
	ledger := o.LedgerHandle()
	if ledger == nil {
		return []*orch.Hypothesis{}, true
	}
	rawHyps, _ := ledger.SnapshotAll()
	return rawHyps, true
}

type ledgerSummaryEntry struct {
	path  string
	size  int64
	mtime time.Time
	hyps  []*orch.Hypothesis
}

// ledgerSummaryDisk reads ledger.json hypotheses with a (path,size,mtime) cache.
// The slice is treated as read-only by callers.
func (m *Manager) ledgerSummaryDisk(runID string) []*orch.Hypothesis {
	var bestPath string
	var bestTime time.Time
	var bestSize int64
	for _, p := range m.ledgerCandidates(runID) {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			if bestPath == "" || st.ModTime().After(bestTime) {
				bestPath, bestTime, bestSize = p, st.ModTime(), st.Size()
			}
		}
	}
	if bestPath == "" {
		return nil
	}
	m.ledgerSumMu.Lock()
	if e, ok := m.ledgerSummary[runID]; ok && e.path == bestPath && e.size == bestSize && e.mtime.Equal(bestTime) {
		hyps := e.hyps
		m.ledgerSumMu.Unlock()
		return hyps
	}
	m.ledgerSumMu.Unlock()
	hyps, _ := m.readLedgerDisk(runID)
	if hyps == nil {
		hyps = []*orch.Hypothesis{}
	}
	m.ledgerSumMu.Lock()
	if m.ledgerSummary == nil {
		m.ledgerSummary = map[string]*ledgerSummaryEntry{}
	}
	m.ledgerSummary[runID] = &ledgerSummaryEntry{path: bestPath, size: bestSize, mtime: bestTime, hyps: hyps}
	m.ledgerSumMu.Unlock()
	return hyps
}

// BatchQueueBlockedReasons computes blocked reasons for all queued runs in one pass.
func (m *Manager) BatchQueueBlockedReasons(ctx context.Context, runs []*store.Run) map[string]string {
	out := map[string]string{}
	paused, reason, maxC, running := m.SchedulerState(ctx)
	s := m.settings.Current(ctx)
	botActive := map[string]int{}
	if rows, err := m.store.Pool().Query(ctx, `SELECT bot_id, count(*) FROM v2_runs WHERE status='running' AND bot_id<>'' GROUP BY bot_id`); err == nil {
		for rows.Next() {
			var bid string
			var n int
			if rows.Scan(&bid, &n) == nil {
				botActive[bid] = n
			}
		}
		rows.Close()
	}
	botMax := map[string]int{}
	lockedHosts := map[string]bool{}
	if s.Autoscale.TargetLeaseEnabled {
		if actives, err := m.store.ListRunsByStatus(ctx, store.RunStatusRunning, 100); err == nil {
			for _, ar := range actives {
				for _, k := range store.RunTargetKeys(ar) {
					lockedHosts[k] = true
				}
			}
		}
	}
	for _, r := range runs {
		if r.Status != store.RunStatusQueued {
			continue
		}
		switch {
		case paused && reason != "":
			out[r.ID] = reason
		case maxC > 0 && running >= maxC:
			out[r.ID] = "全局并发已满"
		case r.BotID != "" && func() bool {
			if _, ok := botMax[r.BotID]; !ok {
				if b, err := m.store.GetBot(ctx, r.BotID); err == nil {
					botMax[r.BotID] = b.MaxConcurrentRuns
				}
			}
			return botMax[r.BotID] > 0 && botActive[r.BotID] >= botMax[r.BotID]
		}():
			out[r.ID] = "该 Bot 并发配额已满"
		case s.Autoscale.TargetLeaseEnabled && func() bool {
			for _, k := range store.RunTargetKeys(r) {
				if lockedHosts[k] {
					return true
				}
			}
			return false
		}():
			out[r.ID] = "目标主机租约冲突"
		default:
			out[r.ID] = "排队等待调度槽位"
		}
	}
	return out
}

// ledgerCandidates lists possible on-disk ledger.json paths for a run regardless
// of whether DATA_DIR was configured as the parent or the artifacts dir itself.
func (m *Manager) ledgerCandidates(runID string) []string {
	var paths []string
	for _, base := range []string{m.cfg.DataDir, filepath.Join(m.cfg.DataDir, "artifacts"), filepath.Dir(m.cfg.DataDir)} {
		if base == "" {
			continue
		}
		p := filepath.Join(base, "runs", runID, "ledger.json")
		already := false
		for _, e := range paths {
			if e == p {
				already = true
				break
			}
		}
		if !already {
			paths = append(paths, p)
		}
	}
	return paths
}

func (m *Manager) ledgerFilePath(runID string) string {
	cands := m.ledgerCandidates(runID)
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			return p
		}
	}
	return cands[0]
}

func (m *Manager) readLedgerDisk(runID string) ([]*HypothesisView, []string) {
	// Prefer newest mtime among existing files (in case old runs left stale ones in another root).
	var bestPath string
	var bestTime time.Time
	for _, p := range m.ledgerCandidates(runID) {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			if bestPath == "" || st.ModTime().After(bestTime) {
				bestPath = p
				bestTime = st.ModTime()
			}
		}
	}
	if bestPath == "" {
		return []*HypothesisView{}, nil
	}
	raw, err := os.ReadFile(bestPath)
	if err != nil {
		return []*HypothesisView{}, nil
	}
	var data struct {
		Hypotheses []*HypothesisView `json:"hypotheses"`
		DeadEnds   []string          `json:"dead_ends"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return []*HypothesisView{}, nil
	}
	if data.Hypotheses == nil {
		data.Hypotheses = []*HypothesisView{}
	}
	return data.Hypotheses, data.DeadEnds
}
