package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/next/llmcfg"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/next/usage"
)

// RunController is the set of run-mutating operations in the platform.
// Implemented by *manager.Manager; only Facade and Bot run creation paths call it.
type RunController interface {
	Create(ctx context.Context, in manager.CreateInput) (*store.Run, error)
	Stop(ctx context.Context, id string) error
	Extend(ctx context.Context, id string, seconds int) (*store.Run, error)
	AddScope(ctx context.Context, id string, domains, cidrs []string, allowPublic bool) (*store.Run, error)
	UpdateDenyRules(ctx context.Context, id string, rules []store.EgressRule) (*store.Run, error)
	UpdateProfiles(ctx context.Context, id string, ids []int64, rotate bool) (*store.Run, error)
	DeleteRun(ctx context.Context, id string) error
	SteerRun(ctx context.Context, id, text string) error
}

// Config configures the multi-Bot subsystem.
type Config struct {
	DataDir string
	// InjectProvider overrides model provider resolution (tests / scripted LLMs).
	InjectProvider func(ctx context.Context, bot *store.Bot) (llm.Provider, string, error)
	// MaxConcurrentBotTurns limits how many different bots can be running LLM
	// turns concurrently (default 4). Each bot additionally serializes its own turns.
	MaxConcurrentBotTurns int
	// DisableBackgroundLoops prevents runtime wakeup loops from starting automatically.
	DisableBackgroundLoops bool
	// InjectProviderForRole overrides provider by role string ("bot:<id>").
	InjectProviderForRole func(ctx context.Context, role string) (llm.Provider, string, error)
}

// Service hosts all Bot runtimes, chats and wakeups.
type Service struct {
	cfg  Config
	st   *store.Store
	mgr  *manager.Manager
	ctrl RunController

	ctx    context.Context
	cancel context.CancelFunc

	mu            sync.Mutex
	runtimes      map[string]*BotRuntime // bot ID -> runtime
	chats         map[string]*chatState  // chat ID -> SSE subscribers
	globalTurnSem chan struct{}

	// DisableBackgroundLoops prevents runtime wakeup loops and recovery loops from
	// starting automatically (deterministic tests call drainOnce explicitly).
	DisableBackgroundLoops bool
	// InjectProviderForRole overrides provider by string role ("bot:<id>") (legacy tests).
	InjectProviderForRole func(ctx context.Context, role string) (llm.Provider, string, error)
}

// NewService constructs the multi-Bot service. Call Start to seed the Chief Bot
// and start background loops, and Close on shutdown.
func NewService(cfg Config, st *store.Store, mgr *manager.Manager) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	maxTurns := cfg.MaxConcurrentBotTurns
	if maxTurns <= 0 {
		maxTurns = 4
	}
	return &Service{
		cfg: cfg, st: st, mgr: mgr, ctrl: mgr,
		ctx: ctx, cancel: cancel,
		runtimes:      map[string]*BotRuntime{},
		chats:         map[string]*chatState{},
		globalTurnSem: make(chan struct{}, maxTurns),
	}
}

// SetRunController overrides the RunController (used by Facade/tests).
func (s *Service) SetRunController(rc RunController) { s.ctrl = rc }

// Start seeds the Chief Bot (migrating legacy supervisor chats/wakeups into it)
// and starts each enabled Bot's runtime loop plus crash recovery.
func (s *Service) Start(ctx context.Context) error {
	_ = ctx
	if _, err := s.EnsureChiefBot(s.ctx); err != nil {
		return err
	}
	_, _ = s.st.RequeueStaleWakeups(s.ctx, time.Second)
	bots, err := s.st.ListBots(s.ctx)
	if err != nil {
		return err
	}
	for _, b := range bots {
		rt := s.Runtime(b.ID)
		if !s.cfg.DisableBackgroundLoops {
			rt.ensureLoop(s.ctx)
		}
	}
	if s.cfg.DisableBackgroundLoops {
		return nil
	}
	// Wire Manager lifecycle events -> owning bot's wakeup queue (persisted, deduped).
	s.mgr.AddOnLifecycle(func(ev manager.LifecycleEvent) {
		botID := ""
		if r, err := s.st.GetRun(context.Background(), ev.RunID); err == nil {
			botID = r.BotID
		}
		if botID == "" {
			if chief, cerr := s.EnsureChiefBot(context.Background()); cerr == nil {
				botID = chief.ID
			}
		}
		if botID == "" {
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"run_id": ev.RunID, "target": ev.Target, "status": ev.Status,
			"summary": ev.Summary, "plain": ev.Summary, "kind": ev.VulnType,
		})
		dedupe := ""
		if ev.Kind == "run_finished" {
			dedupe = "run_finished:" + ev.RunID
		}
		w := &store.Wakeup{
			Agent: "bot:" + botID, Kind: ev.Kind, DedupeKey: dedupe, Payload: payload,
		}
		if created, err := s.st.EnqueueWakeup(context.Background(), w); err == nil && created {
			s.Runtime(botID).notifySignal()
		}
		// Observable activity feed: every lifecycle transition lands in v2_activities + SSE.
		kind := "run_event"
		summary := fmt.Sprintf("任务 %s：%s", ev.RunID, truncRunes(ev.Summary, 300))
		switch ev.Kind {
		case "run_finished":
			kind = "run_finished"
			summary = fmt.Sprintf("任务 %s 已结束（状态 %s）%s", ev.RunID, ev.Status, suffixIf(ev.Summary))
		case "run_loot":
			kind = "run_loot"
			summary = fmt.Sprintf("任务 %s 产出新战果：%s", ev.RunID, truncRunes(ev.Summary, 300))
		}
		s.RecordActivity(context.Background(), botID, kind, summary, ev.RunID, "", map[string]any{
			"kind": ev.Kind, "status": ev.Status, "target": ev.Target, "summary": truncRunes(ev.Summary, 600), "vuln_type": ev.VulnType,
		})
	})
	go s.recoveryLoop(s.ctx)
	return nil
}

func (s *Service) Close() {
	s.cancel()
}

// HomeChatID returns the Chief Bot's Home Chat ID (ensuring it exists).
func (s *Service) HomeChatID(ctx context.Context) (string, error) {
	c, err := s.ChiefHomeChat(ctx)
	if err != nil {
		return "", err
	}
	return c.ID, nil
}

// ChiefHomeChat returns the chief bot's home chat (preferring legacy home chat
// if it was assigned to the chief).
func (s *Service) ChiefHomeChat(ctx context.Context) (*store.Chat, error) {
	chief, err := s.EnsureChiefBot(ctx)
	if err != nil {
		return nil, err
	}
	return s.EnsureBotHomeChat(ctx, chief)
}

// EnsureChiefBot returns the singleton Chief Bot, creating and migrating on first run.
func (s *Service) EnsureChiefBot(ctx context.Context) (*store.Bot, error) {
	b, err := s.st.GetChiefBot(ctx)
	if err == nil {
		// Make sure home chat is linked and legacy supervisor wakeups belong to it.
		_, _ = s.EnsureBotHomeChat(ctx, b)
		return b, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	t, _ := store.BotTemplateByName("chief")
	b = &store.Bot{
		Name: "chief", Title: "总管 Bot", RoleTemplate: "chief", Soul: t.Soul,
		IsChief: true, Enabled: true, Autonomy: t.Autonomy,
		MaxConcurrentRuns: t.MaxConcurrentRuns, DailyTokenBudget: t.DailyTokenBudget,
		LaunchTokenCap: t.LaunchTokenCap, PublicLaunchRequiresApproval: t.PublicLaunchRequiresApproval,
		CreatedBy: "system",
	}
	if err := s.st.CreateBot(ctx, b); err != nil {
		if existing, gerr := s.st.GetChiefBot(ctx); gerr == nil {
			return existing, nil
		}
		return nil, err
	}
	// Reuse legacy home chat if present, else create a new home chat for chief.
	home, herr := s.st.EnsureHomeChatForBot(ctx, b.ID)
	if herr != nil {
		return nil, err
	}
	// If a legacy unowned home chat exists with history, claim it for the chief.
	legacy, lerr := s.st.EnsureHomeChat(ctx)
	if lerr == nil && legacy.ID != home.ID {
		msgs, _ := s.st.ListRecentChatMessages(ctx, legacy.ID, 1)
		if len(msgs) > 0 {
			_ = s.st.CloseChat(ctx, home.ID)
			_ = s.st.SetChatBot(ctx, legacy.ID, b.ID)
			home = legacy
		}
	}
	b.HomeChatID = home.ID
	_ = s.st.UpdateBot(ctx, b)
	_, _ = s.st.AssignWakeupAgent(ctx, "supervisor", "bot:"+b.ID)
	_ = s.st.AssignOrphanRunsToBot(ctx, b.ID)
	s.auditAgent(ctx, "system", "bot.chief_bootstrap", b.ID, "chief bot initialized and legacy supervisor state migrated")
	return b, nil
}

// EnsureBotHomeChat guarantees b has a valid home chat linked in home_chat_id.
func (s *Service) EnsureBotHomeChat(ctx context.Context, b *store.Bot) (*store.Chat, error) {
	if b.HomeChatID != "" {
		if c, err := s.st.GetChat(ctx, b.HomeChatID); err == nil && c.ClosedAt == nil {
			return c, nil
		}
	}
	hc, err := s.st.EnsureHomeChatForBot(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	if b.HomeChatID != hc.ID {
		b.HomeChatID = hc.ID
		_ = s.st.UpdateBot(ctx, b)
	}
	return hc, nil
}

// Runtime returns (creating and caching) the BotRuntime for botID.
func (s *Service) Runtime(botID string) *BotRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rt, ok := s.runtimes[botID]; ok {
		return rt
	}
	rt := newBotRuntime(s, botID)
	s.runtimes[botID] = rt
	rt.ensureLoop(s.ctx)
	return rt
}

// InvalidateRuntime drops cached runtime state after a Bot is deleted.
func (s *Service) InvalidateRuntime(botID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runtimes, botID)
}

func (s *Service) recoveryLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, _ := s.st.RequeueStaleWakeups(ctx, 2*time.Minute); n > 0 {
				s.wakeAllActiveBots()
			}
			// Heartbeat for bots that own non-terminal goal items (15 min cadence, deduped).
			s.enqueueBotHeartbeats(ctx)
		}
	}
}

func (s *Service) enqueueBotHeartbeats(ctx context.Context) {
	bots, err := s.st.ListBots(ctx)
	if err != nil {
		return
	}
	recent, _ := s.st.ListRecentWakeups(ctx, 100)
	bucket := time.Now().Unix() / 900
	for _, b := range bots {
		if !b.Enabled {
			continue
		}
		items, err := s.st.ListItemsByBot(ctx, b.ID, 20)
		if err != nil {
			continue
		}
		hasOpen := false
		for _, it := range items {
			if it.Status == store.ItemStatusInProgress || it.Status == store.ItemStatusPlanned || it.Status == store.ItemStatusWaiting {
				hasOpen = true
				break
			}
		}
		if !hasOpen {
			continue
		}
		agentKey := "bot:" + b.ID
		dup := false
		for _, w := range recent {
			if w.Agent == agentKey && w.Kind == "schedule_tick" && w.Status == store.WakeStatusPending {
				dup = true
				break
			}
		}
		if !dup {
			payload, _ := json.Marshal(map[string]any{"note": "定时检查你名下的进行中目标 Item 与关联 run 进展；卡住的可 steer、补充或交接，无事可做则简短记录不必打扰主人。"})
			w := &store.Wakeup{Agent: agentKey, Kind: "schedule_tick", DedupeKey: fmt.Sprintf("hb:%s:%d", b.ID, bucket), Payload: payload}
			if created, err := s.st.EnqueueWakeup(ctx, w); err == nil && created {
				s.Runtime(b.ID).notifySignal()
			}
		}
	}
}

func (s *Service) wakeAllActiveBots() {
	bots, err := s.st.ListBots(s.ctx)
	if err != nil {
		return
	}
	for _, b := range bots {
		s.Runtime(b.ID).notifySignal()
	}
}

// wakeBotIfEnabled signals a bot's runtime loop when enabled (and for requires_action mail only).
func (s *Service) wakeBotIfEnabled(botID string) {
	b, err := s.st.GetBot(context.Background(), botID)
	if err != nil || !b.Enabled {
		return
	}
	s.Runtime(b.ID).notifySignal()
}

// buildAgentProvider constructs a provider for botID with usage recording.
func (s *Service) buildAgentProvider(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
	if s.cfg.InjectProvider != nil {
		return s.cfg.InjectProvider(ctx, b)
	}
	if s.cfg.InjectProviderForRole != nil {
		return s.cfg.InjectProviderForRole(ctx, "bot:"+b.ID)
	}
	st := s.mgr.Settings().Current(ctx)
	pinned := b.ModelProfileID
	if pinned == 0 {
		if b.IsChief {
			pinned = st.Agents.SupervisorProfileID
		} else {
			pinned = st.Agents.ChatProfileID
		}
	}
	purpose := "bot:" + b.ID
	prov := llmcfg.BuildForRun(s.mgr.Guard(), llmcfg.ResolverAdapter{M: s.mgr.Models()}, s.mgr.UsageSink(), s.mgr.Health(),
		st.LLMPool.Enabled, st.LLMPool.BindFallback, llmcfg.GlobalRulesFromPolicy(s.mgr.RetryPolicy()), pinned, nil)
	prov = usage.NewRunTagger(prov, "bot:"+b.ID, func() int { return 0 })
	prov = llm.TagProvider(prov, purpose)
	mc, err := s.mgr.Models().Resolve(ctx, pinned)
	if err != nil {
		return nil, "", fmt.Errorf("resolve model profile for bot %s: %w", b.Name, err)
	}
	return prov, mc.Model, nil
}

func (s *Service) botDailyTokens(ctx context.Context, botID string) (int64, error) {
	return s.st.BotTokensToday(ctx, botID)
}

func (s *Service) auditAgent(ctx context.Context, actor, action, target, detail string) {
	_ = s.st.InsertAudit(context.Background(), actor, action, target, truncRunes(detail, 1000))
}

func registerAll(reg *kernelTool.Registry, tools []*kernelTool.Tool) error {
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			return err
		}
	}
	return nil
}

var errNoModel = errors.New("no model profile available: configure a model channel first")

func openOrCreateSession(path string) (*session.Session, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err == nil {
		return session.Open(path)
	}
	return session.Create("bot-"+filepath.Base(filepath.Dir(path))+"-"+strings.TrimSuffix(filepath.Base(path), ".jsonl"), "", path)
}

func (s *Service) botSessionPath(b *store.Bot, chatID string) string {
	// Per-chat session history so parallel topics for one bot stay clean, while
	// memory + dynamic state snapshot are injected every turn.
	dir := filepath.Join(s.cfg.DataDir, "agents", "bots", b.ID)
	return filepath.Join(dir, "chat_"+chatID+".jsonl")
}

func (s *Service) wakeSessionPath(b *store.Bot) string {
	return filepath.Join(s.cfg.DataDir, "agents", "bots", b.ID, "supervisor.jsonl")
}

func (s *Service) mgrModelProfileExists(ctx context.Context, id int64) error {
	if id == 0 {
		return nil
	}
	_, err := s.mgr.Models().Resolve(ctx, id)
	return err
}

var _ = models.ErrNotFound

// BotStatusView is the public status of one Bot.
type BotStatusView struct {
	State           string     `json:"state"`
	LastSummary     string     `json:"last_summary,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastTurnAt      *time.Time `json:"last_turn_at,omitempty"`
	TurnsTotal      int        `json:"turns_total"`
	PendingWakeups  int        `json:"pending_wakeups"`
	RecentDecisions []string   `json:"recent_decisions"`
}

func (s *Service) BotStatus(ctx context.Context, botID string) BotStatusView {
	out := BotStatusView{State: "idle", RecentDecisions: []string{}}
	if b, err := s.st.GetBot(ctx, botID); err == nil {
		out.State = b.State
		out.LastSummary = b.LastSummary
		out.LastError = b.LastError
		out.TurnsTotal = b.TurnsTotal
		if b.UpdatedAt.After(time.Now().Add(-time.Second)) || b.UpdatedAt.After(b.CreatedAt) {
			t := b.UpdatedAt
			out.LastTurnAt = &t
		}
	}
	if n, err := s.st.CountPendingWakeups(ctx, "bot:"+botID); err == nil {
		out.PendingWakeups = n
	}
	if rt := s.Runtime(botID); rt != nil {
		rt.stMu.RLock()
		out.RecentDecisions = append([]string{}, rt.lastDecisions...)
		rt.stMu.RUnlock()
	}
	return out
}

// ResolveOwnerBot resolves a bot ref for item ownership (defaults to Chief Bot).
func (s *Service) ResolveOwnerBot(ctx context.Context, ref string) (*store.Bot, error) {
	if strings.TrimSpace(ref) == "" {
		return s.EnsureChiefBot(ctx)
	}
	return s.st.GetBot(ctx, strings.TrimSpace(ref))
}

// InstructBot enqueues a high-priority operator instruction for a specific bot's wakeup loop.
func (s *Service) InstructBot(ctx context.Context, botID, actor, text string, runIDs []string) (*store.Wakeup, error) {
	b, err := s.st.GetBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("instruction text is required")
	}
	payload, _ := json.Marshal(map[string]any{"actor": OperatorActor(actor), "text": text, "run_ids": runIDs, "origin": "instruct"})
	w := &store.Wakeup{Agent: "bot:" + b.ID, Kind: "operator_instruction", Payload: payload}
	if _, err := s.st.EnqueueWakeup(ctx, w); err != nil {
		return nil, err
	}
	s.auditAgent(ctx, OperatorActor(actor), "bot.instruct", b.ID, text)
	s.wakeBotIfEnabled(b.ID)
	return w, nil
}

// NotifyBotEnabled kicks a bot's wakeup loop (used when a bot is re-enabled via HTTP).
func (s *Service) NotifyBotEnabled(botID string) {
	s.Runtime(botID).notifySignal()
}

func suffixIf(summary string) string {
	if summary == "" {
		return ""
	}
	return "：" + truncRunes(summary, 300)
}
