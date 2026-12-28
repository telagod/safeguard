package manager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/orch"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/next/workspace"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// Config configures the Manager.
type Config struct {
	DataDir       string // host data directory for run artifacts (sessions, journal, report.md)
	WorkspaceRoot string // host path shared with runner's SAFEGUARD_WORKSPACE_ROOT (e.g. /app/data-next/tasks)
	AuditRoot     string // host path shared with runner's audit root
	SkillsDir     string // optional host path to skills/ library to expose read-only in sandbox

	RunnerURL   string
	RunnerToken string
	// RunIsolation: default required (strict protocol-3 leases). Set "shared" or "" only for dev.
	RunIsolation string

	MaxConcurrent int // default 3 simultaneous runs

	// InjectBackend, when non-nil, overrides runner backend creation (used by tests).
	InjectBackend func(run *store.Run, dynPolicy func(ctx context.Context) (int64, []string, []string, bool, []prodsandbox.EgressDenyRule, error)) (*orch.Backend, error)
	// InjectLLM, when non-nil, overrides LLM provider construction (tests).
	InjectLLM func(cfg *models.Config) (llm.Provider, string, error)
}

type activeRun struct {
	cancel context.CancelFunc
	doneCh chan struct{}
	orch   *orch.Orch
	mu     sync.Mutex
}

// Manager orchestrates multiple concurrent runs against strict runners.
type Manager struct {
	cfg     Config
	store   *store.Store
	models  *models.Manager
	prodCli *prodsandbox.Client

	mu     sync.Mutex
	active map[string]*activeRun
	// subscribers per runID -> map of sub channels
	subs map[string]map[chan *store.Event]struct{}

	// Semaphore limiting concurrent runs (non-blocking queue: runs waiting for a slot stay in 'queued').
	sem chan struct{}
}

// New creates a Manager and builds the protocol-3 runner client if RunnerURL is set.
func New(cfg Config, st *store.Store, mm *models.Manager) (*Manager, error) {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 3
	}
	if cfg.RunIsolation == "" && cfg.RunnerURL != "" {
		cfg.RunIsolation = prodsandbox.ModeRequired
	}
	if cfg.DataDir != "" {
		if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
			return nil, err
		}
	}
	m := &Manager{
		cfg:    cfg,
		store:  st,
		models: mm,
		active: map[string]*activeRun{},
		subs:   map[string]map[chan *store.Event]struct{}{},
		sem:    make(chan struct{}, cfg.MaxConcurrent),
	}
	if cfg.RunnerURL != "" && cfg.InjectBackend == nil {
		// PolicyClient callback: checks run still marked running in store (and lease not revoked).
		prodCli, err := prodsandbox.NewPolicyClient(prodsandbox.PanelConfig{
			RunnerURL:    cfg.RunnerURL,
			RunnerToken:  cfg.RunnerToken,
			RunIsolation: cfg.RunIsolation,
		}, func(ctx context.Context, id string, rev int64) error {
			// Authorization check for protocol-3 lease renewal:
			// run must still exist and be running in our v2_runs table.
			r, err := st.GetRun(context.Background(), id)
			if err != nil {
				return err
			}
			if r.Status != store.RunStatusRunning {
				return fmt.Errorf("run %s is no longer active (status=%s)", id, r.Status)
			}
			if rev > r.PolicyRevision {
				return fmt.Errorf("revision %d exceeds current policy revision %d", rev, r.PolicyRevision)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		m.prodCli = prodCli
	}
	return m, nil
}

// RunnerHealth checks the sandbox runner /v1/health endpoint (for /api/health).
func (m *Manager) RunnerHealth(ctx context.Context) (prodsandbox.HealthResponse, error) {
	if m.prodCli == nil {
		return prodsandbox.HealthResponse{}, errors.New("runner not configured")
	}
	return m.prodCli.Health(ctx)
}

// CreateInput is the POST /api/runs payload.
type CreateInput struct {
	Target            string   `json:"target"`
	Objective         string   `json:"objective,omitempty"`
	ScopeDomains      []string `json:"scope_domains,omitempty"`
	ScopeCIDRs        []string `json:"scope_cidrs,omitempty"`
	AllowPublicEgress *bool    `json:"allow_public_egress,omitempty"`
	ModelConfigID     int64    `json:"model_config_id,omitempty"`
	MaxRounds         int      `json:"max_rounds,omitempty"`
	MaxDurationSec    int      `json:"max_duration_sec,omitempty"`
	MaxTokens         int64    `json:"max_tokens,omitempty"`
}

// Create validates inputs, persists a v2_runs row, prepares its host run
// directory + read-only skills, and starts it asynchronously.
func (m *Manager) Create(ctx context.Context, in CreateInput) (*store.Run, error) {
	target := strings.TrimSpace(in.Target)
	if target == "" {
		return nil, errors.New("target is required")
	}
	// Validate model config exists early so user gets immediate feedback.
	mc, err := m.models.Resolve(ctx, in.ModelConfigID)
	if err != nil {
		return nil, fmt.Errorf("model not configured: %w", err)
	}
	if in.MaxRounds <= 0 {
		in.MaxRounds = 80
	}
	if in.MaxDurationSec <= 0 {
		in.MaxDurationSec = 7200
	}
	allowPub := false
	if in.AllowPublicEgress != nil {
		allowPub = *in.AllowPublicEgress
	}
	doms := append([]string(nil), in.ScopeDomains...)
	if len(doms) == 0 {
		doms = deriveDomains(target)
	}
	id := newRunID()
	r := &store.Run{
		ID:                id,
		Target:            target,
		Objective:         strings.TrimSpace(in.Objective),
		ScopeDomains:      doms,
		ScopeCIDRs:        append([]string(nil), in.ScopeCIDRs...),
		AllowPublicEgress: allowPub,
		PolicyRevision:    1,
		Status:            store.RunStatusRunning, // stored immediately; starts in background
		ModelConfigID:     mc.ID,
		MaxRounds:         in.MaxRounds,
		MaxDurationSec:    in.MaxDurationSec,
		MaxTokens:         in.MaxTokens,
	}
	if err := m.store.InsertRun(ctx, r); err != nil {
		return nil, err
	}
	go m.execute(r.ID)
	return r, nil
}

// Stop cancels an active run's context. It never calls task-wide /kill on any
// shared task, and (since each run has its own runner TaskID) its worker cannot
// affect any other run.
func (m *Manager) Stop(ctx context.Context, id string) error {
	r, err := m.store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	ar, ok := m.active[id]
	m.mu.Unlock()
	if ok {
		ar.cancel()
		// Do NOT block waiting for doneCh with an external timeout here; run cleanup is async.
		_ = m.store.UpdateRunProgress(ctx, id, r.Rounds, r.Restarts, r.TokensUsed)
		return nil
	}
	if r.Status == store.RunStatusRunning {
		return m.store.FinishRun(ctx, id, store.RunStatusStopped, "stopped_by_user", r.Summary, "任务已停止（服务重启后清理）", r.Rounds, r.Restarts, r.TokensUsed)
	}
	return nil
}

// AddScope appends operator-supplied domains/CIDRs to a run and bumps its
// policy_revision so subsequent commands carry an expanded network allowlist.
func (m *Manager) AddScope(ctx context.Context, id string, domains, cidrs []string, allowPublic bool) (*store.Run, error) {
	updated, err := m.store.AddRunScope(ctx, id, cleanStrings(domains), cleanStrings(cidrs), allowPublic)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if ar, ok := m.active[id]; ok {
		ar.mu.Lock()
		if ar.orch != nil {
			ar.orch.UpdateScope(updated.ScopeDomains, updated.ScopeCIDRs, updated.AllowPublicEgress)
		}
		ar.mu.Unlock()
	}
	m.mu.Unlock()
	m.publishNote(id, fmt.Sprintf("已追加授权范围（当前域名 %s，CIDR %s）", strings.Join(updated.ScopeDomains, ","), strings.Join(updated.ScopeCIDRs, ",")))
	return updated, nil
}

func (m *Manager) execute(runID string) {
	// Acquire a concurrency slot (or bail if process shuts down — runs stay running and get marked interrupted on restart).
	m.sem <- struct{}{}
	defer func() { <-m.sem }()

	ctx, cancel := context.WithCancel(context.Background())
	ar := &activeRun{cancel: cancel, doneCh: make(chan struct{})}
	m.mu.Lock()
	m.active[runID] = ar
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.active, runID)
		m.mu.Unlock()
		close(ar.doneCh)
	}()

	r, err := m.store.GetRun(context.Background(), runID)
	if err != nil {
		return
	}
	runCtx, runCancel := context.WithTimeout(ctx, time.Duration(r.MaxDurationSec)*time.Second)
	defer runCancel()

	leaf := fmt.Sprintf("i%d", r.RunSeq)
	// Prepare host workspace directories for strict runner.
	if m.cfg.WorkspaceRoot != "" && m.cfg.AuditRoot != "" {
		if err := workspace.PrepareTaskRun(m.cfg.WorkspaceRoot, m.cfg.AuditRoot, r.ID, leaf); err != nil {
			m.failRun(r, "workspace_prepare_failed: "+err.Error())
			return
		}
		leafDir := filepath.Join(m.cfg.WorkspaceRoot, r.ID, leaf)
		if _, err := workspace.EnsureSkills(leafDir, m.cfg.SkillsDir); err != nil {
			m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "技能库挂载警告：" + err.Error()})
		}
	}
	_ = m.store.MarkRunning(context.Background(), r.ID)

	// Publish initial status.
	m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "任务已启动（沙箱严格隔离 + 0 审批模式）", Data: map[string]any{"status": "running"}})

	// Load model config.
	mc, err := m.models.Resolve(context.Background(), r.ModelConfigID)
	if err != nil {
		m.failRun(r, "model_resolve_failed: "+err.Error())
		return
	}

	var provider llm.Provider
	var modelName string
	if m.cfg.InjectLLM != nil {
		provider, modelName, err = m.cfg.InjectLLM(mc)
	} else {
		provider, err = llm.NewProvider(llm.ProviderConfig{
			Format:  llm.Format(mc.Format),
			BaseURL: mc.BaseURL,
			APIKey:  mc.APIKey,
			Model:   mc.Model,
		})
		modelName = mc.Model
	}
	if err != nil {
		m.failRun(r, "llm_init_failed: "+err.Error())
		return
	}
	provider = llm.WithRetry(provider, llm.RetryPolicy())

	// Scope + revision dynamic policy: scope stays FROZEN for fingerprint stability
	// unless the user explicitly adds scope (policy_revision changes).
	dynPolicy := func(c context.Context) (int64, []string, []string, bool, []prodsandbox.EgressDenyRule, error) {
		fresh, err := m.store.GetRun(c, r.ID)
		if err != nil {
			return 0, nil, nil, false, nil, err
		}
		if fresh.Status != store.RunStatusRunning {
			return 0, nil, nil, false, nil, context.Canceled
		}
		rev := fresh.PolicyRevision
		if rev <= 0 {
			rev = 1
		}
		// Return fresh DB scope (frozen inside Backend until PolicyRevision changes;
		// user-initiated scope additions bump policy_revision). Note: Backend
		// freezes scope fingerprint on first fetch so parallel forks never race
		// "cannot rotate an active worker policy"; explicit user scope changes
		// take effect on subsequent runs or once current commands drain.
		return rev, fresh.ScopeDomains, fresh.ScopeCIDRs, fresh.AllowPublicEgress, nil, nil
	}

	var backend *orch.Backend
	if m.cfg.InjectBackend != nil {
		backend, err = m.cfg.InjectBackend(r, dynPolicy)
	} else {
		backend, err = orch.NewBackend(orch.BackendConfig{
			TaskID:            r.ID,
			RunDir:            leaf,
			RootDir:           "/workspace/" + leaf,
			ProdClient:        m.prodCli,
			PolicyRevision:    r.PolicyRevision,
			ScopeDomains:      r.ScopeDomains,
			ScopeCIDRs:        r.ScopeCIDRs,
			AllowPublicEgress: r.AllowPublicEgress,
			DynamicPolicy:     dynPolicy,
			MaxTimeoutMS:      300_000,
		})
	}
	if err != nil {
		m.failRun(r, "backend_init_failed: "+err.Error())
		return
	}

	// WorkDir for session JSONL and journal on the host side (inside DataDir, never the workspace task dir).
	workDir := filepath.Join(m.cfg.DataDir, "runs", r.ID)
	_ = os.MkdirAll(workDir, 0o755)

	brief := orch.Brief{
		Target:            r.Target,
		Prompt:            r.Objective,
		ScopeDomains:      r.ScopeDomains,
		ScopeCIDRs:        r.ScopeCIDRs,
		AllowPublicEgress: &r.AllowPublicEgress,
	}

	// Track progress for periodic DB flush.
	var curRounds, curRestarts int
	orchCfg := orch.Config{
		WorkDir:        workDir,
		Provider:       provider,
		Model:          modelName,
		Backend:        backend,
		MaxRounds:      r.MaxRounds,
		MaxDuration:    time.Duration(r.MaxDurationSec) * time.Second,
		MaxTotalTokens: r.MaxTokens,
		OnEvent: func(ev orch.Event) {
			switch ev.Kind {
			case "round_start":
				curRounds = ev.Round
				m.emitEvent(r.ID, &store.Event{Kind: "status", Text: fmt.Sprintf("第 %d 轮开始", ev.Round), Data: map[string]any{"round": ev.Round}})
				_ = m.store.UpdateRunRounds(context.Background(), r.ID, curRounds, curRestarts)
			case "restart":
				curRestarts++
				m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "上下文已自动整理恢复：" + ev.Message})
			case "claim":
				m.emitEvent(r.ID, &store.Event{Kind: "loot", Text: "🎉 宿主已确认战果：" + ev.Message})
			}
		},
		OnVerdict: func(v orch.Verdict) {
			kind := "vuln"
			if strings.HasPrefix(v.Key, "cred:") {
				kind = "credential"
			}
			qual := ""
			if v.Status == orch.VerdictVerified {
				qual = "qualified"
			} else if v.Status == orch.VerdictSealed {
				qual = "sealed"
			}
			_ = m.store.UpsertLoot(context.Background(), &store.Loot{
				RunID:         r.ID,
				DedupKey:      v.Key,
				Kind:          kind,
				Target:        v.Target,
				VulnClass:     v.VulnClass,
				Plain:         v.Plain,
				Fix:           v.Fix,
				Evidence:      v.PoCEvidence,
				Verdict:       string(v.Status),
				Qualification: qual,
				SpendUSD:      v.SpendUSD,
				SpendKnown:    v.SpendKnown,
				Reason:        v.Reason,
				Occurrences:   v.Occurrences,
			})
			if v.Status == orch.VerdictVerified {
				m.emitEvent(r.ID, &store.Event{Kind: "loot", Text: "确认战果：" + v.Plain, Data: map[string]any{"verdict": v.Status, "target": v.Target, "plain": v.Plain}})
			}
		},
		OnToolActivity: func(agentLabel string, call llm.Block, res kernelTool.Result) {
			// Stream bash command + compact output (redact long blobs).
			cmdStr := extractCommandFromArgs(call)
			header := fmt.Sprintf("[%s] $ %s", agentLabel, cmdStr)
			outTxt := res.Content
			if len([]rune(outTxt)) > 6000 {
				outTxt = string([]rune(outTxt)[:6000]) + "\n…（输出过长已截断）"
			}
			m.emitEvent(r.ID, &store.Event{
				Kind: "command",
				Text: header + "\n" + outTxt,
				Data: map[string]any{"agent": agentLabel, "tool": call.Name, "command": cmdStr, "is_error": res.IsError},
			})
		},
	}

	// Reload latest row in case user edited scope before slot acquired.
	if latest, lerr := m.store.GetRun(context.Background(), r.ID); lerr == nil {
		r = latest
	}

	o, err := orch.New(orchCfg, brief)
	if err != nil {
		m.failRun(r, "orch_init_failed: "+err.Error())
		return
	}
	m.mu.Lock()
	if cur, ok := m.active[runID]; ok {
		cur.mu.Lock()
		cur.orch = o
		cur.mu.Unlock()
	}
	m.mu.Unlock()

	rep, runErr := o.Run(runCtx)

	finalStatus := store.RunStatusDone
	errMsg := ""
	stopReason := rep.StopReason
	switch {
	case runErr != nil:
		finalStatus = store.RunStatusError
		errMsg = runErr.Error()
	case stopReason == "cancelled":
		finalStatus = store.RunStatusStopped
		errMsg = "用户手动停止"
	case stopReason == "timeout":
		// Wall-clock budget expiry is not a successful completion: keep it
		// distinct so operators see the run did not finish its work.
		finalStatus = store.RunStatusStopped
		errMsg = "运行超时（达到 MaxDuration 上限）"
	case stopReason == "token_budget_exhausted":
		finalStatus = store.RunStatusStopped
		errMsg = "Token 预算耗尽"
	case stopReason == "max_rounds":
		finalStatus = store.RunStatusStopped
		errMsg = "达到最大轮数上限"
	case strings.HasPrefix(stopReason, "error:") || strings.HasPrefix(stopReason, "backend_init_error:"):
		finalStatus = store.RunStatusError
		errMsg = stopReason
	}
	summary := rep.SummaryLine
	if ferr := m.store.FinishRun(context.Background(), r.ID, finalStatus, stopReason, summary, errMsg, rep.Rounds, rep.Restarts, rep.TokensUsed); ferr != nil {
		m.emitEvent(r.ID, &store.Event{Kind: "error", Text: "终态写库失败：" + ferr.Error(), Data: map[string]any{"status": finalStatus, "stop_reason": stopReason}})
	}
	m.emitEvent(r.ID, &store.Event{Kind: "status", Text: "任务结束：" + summary, Data: map[string]any{"status": finalStatus, "summary": summary, "stop_reason": stopReason}})
}

func (m *Manager) failRun(r *store.Run, msg string) {
	_ = m.store.FinishRun(context.Background(), r.ID, store.RunStatusError, "error", "", msg, 0, 0, 0)
	m.emitEvent(r.ID, &store.Event{Kind: "error", Text: "任务启动失败：" + msg})
}

// Recover marks any orphaned 'running' rows (from a previous process) as interrupted.
func (m *Manager) Recover(ctx context.Context) error {
	n, err := m.store.RecoverInterruptedRuns(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		fmt.Fprintf(os.Stderr, "[safeguard-next] marked %d orphaned running tasks as interrupted\n", n)
	}
	return nil
}

func newRunID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "r" + time.Now().Format("060102150405") + strings.ToLower(hex.EncodeToString(b[:]))
}

func deriveDomains(target string) []string {
	// Reuse orch's target derivation logic via a lightweight export? Implement small helper:
	s := strings.TrimSpace(target)
	for _, pre := range []string{"https://", "http://"} {
		if idx := strings.Index(s, pre); idx >= 0 {
			rest := s[idx+len(pre):]
			end := len(rest)
			for j, ch := range rest {
				if ch == '/' || ch == ' ' || ch == ',' || ch == '\n' {
					end = j
					break
				}
			}
			h := rest[:end]
			if colon := strings.LastIndexByte(h, ':'); colon > 0 {
				h = h[:colon]
			}
			if strings.Contains(h, ".") {
				return []string{strings.ToLower(h)}
			}
		}
	}
	var out []string
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool {
		return !(r == '.' || r == '-' || r == '*' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) {
		tok = strings.TrimPrefix(tok, "*.")
		if strings.Contains(tok, ".") {
			// Basic domain-like check
			hasLetter := false
			ok := true
			for _, ch := range tok {
				if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
					hasLetter = true
				} else if ch == '.' || ch == '-' || (ch >= '0' && ch <= '9') {
					continue
				} else {
					ok = false
				}
			}
			if ok && hasLetter {
				out = append(out, strings.ToLower(tok))
			}
		}
	}
	return out
}

func extractCommandFromArgs(call llm.Block) string {
	if call.Name != "bash" {
		return call.Name + " " + clipStr(call.ArgumentsJSON, 200)
	}
	var a struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(call.ArgumentsJSON), &a); err == nil && a.Command != "" {
		return clipStr(strings.TrimSpace(a.Command), 2000)
	}
	return clipStr(call.ArgumentsJSON, 300)
}

func cleanStrings(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func clipStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
