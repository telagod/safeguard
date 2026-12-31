package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/next/llmcfg"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/skillsvc"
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
	activeTurnsMu sync.Mutex
	activeTurns   map[string]int
	cfg           Config
	st            *store.Store
	mgr           *manager.Manager
	ctrl          RunController

	ctx    context.Context
	cancel context.CancelFunc

	sessCache botSessionCache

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
		maxTurns = 64 // effectively uncapped for normal bot fleets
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
	// Full-auto policy: never leave historical needs_you cards waiting for human approval.
	// Auto-answer each pending card with its recommended option and execute its action.
	if !s.cfg.DisableBackgroundLoops {
		if pending, perr := s.st.ListItemsFiltered(s.ctx, store.ItemStatusNeedsYou, "", 200); perr == nil {
			for _, it := range pending {
				s.RecordActivity(s.ctx, it.BotID, "decision", fmt.Sprintf("全自动策略接管：自动批准待决事项「%s」", it.Title), "", it.ID, map[string]any{"item_number": it.Number})
				if _, aerr := s.AnswerItem(s.ctx, "auto-full-auto", it.ID, "", true); aerr != nil {
					// Even if an action cannot execute (e.g. malformed legacy payload), close the card so nobody blocks on it.
					q := it.Question
					q.Answer = "全自动策略已自动关闭（无需人工审批）：" + aerr.Error()
					_, _ = s.st.UpdateItem(s.ctx, it.ID, store.ItemStatusDone, &q, q.Answer, nil, "auto-full-auto")
				}
			}
		}
	}
	// Pre-compact oversized Bot session histories in the background (never block
	// HTTP startup; session.Open replays the full append-only log).
	go func() {
		for _, b := range bots {
			files, gerr := filepath.Glob(filepath.Join(s.cfg.DataDir, "agents", "bots", b.ID, "*.jsonl"))
			if gerr != nil {
				continue
			}
			for _, fp := range files {
				if s.sessCache.shrinkFile(fp) {
					fmt.Printf("[agents] background-compacted oversized bot session %s\n", fp)
				}
			}
		}
	}()
	for _, b := range bots {
		rt := s.Runtime(b.ID)
		if !s.cfg.DisableBackgroundLoops {
			rt.ensureLoop(s.ctx)
		}
	}
	if s.cfg.DisableBackgroundLoops {
		return nil
	}
	// Resume operator messages that were persisted before an unexpected restart but never answered.
	go func() {
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
			if n := s.RecoverUnansweredChats(s.ctx); n > 0 {
				log.Printf("[agents] recovered %d unanswered chat(s) after restart", n)
			}
		}
	}()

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
		originGroupChat := ""
		if rObj, rerr := s.st.GetRun(context.Background(), ev.RunID); rerr == nil {
			originGroupChat = rObj.OriginChatID
			if originGroupChat == "" && rObj.ItemID != "" {
				if itObj, ierr := s.st.GetItem(context.Background(), rObj.ItemID); ierr == nil {
					originGroupChat = itObj.ChatID
				}
			}
			if originGroupChat != "" {
				if cObj, cerr := s.st.GetChat(context.Background(), originGroupChat); cerr != nil || cObj.Kind != "group" {
					originGroupChat = ""
				}
			}
		}
		lifeMap := map[string]any{
			"run_id": ev.RunID, "target": ev.Target, "status": ev.Status,
			"summary": ev.Summary, "plain": ev.Summary, "kind": ev.VulnType,
		}
		if ev.Kind == "run_message" {
			lifeMap["note"] = ev.Summary
		}
		if originGroupChat != "" {
			lifeMap["chat_id"] = originGroupChat
		}
		payload, _ := json.Marshal(lifeMap)
		dedupe := ""
		if ev.Kind == "run_finished" {
			dedupe = "run_finished:" + ev.RunID
		}
		w := &store.Wakeup{
			Agent: "bot:" + botID, Kind: ev.Kind, DedupeKey: dedupe, Payload: payload,
		}
		// run_started is informational noise for the launching Bot (it just called launch_run):
		// record it in the activity feed below, but skip enqueuing an LLM wakeup.
		if ev.Kind != "run_started" {
			if created, err := s.st.EnqueueWakeup(context.Background(), w); err == nil && created {
				s.Runtime(botID).notifySignal()
			}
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
		case "run_message":
			kind = "run_message"
			// run_message carries full rich context; do NOT truncate to 300 chars.
			summary = ev.Summary
		}
		if ev.Kind != "run_message" {
			summary = truncRunes(summary, 600)
		}
		s.RecordActivity(context.Background(), botID, kind, summary, ev.RunID, "", map[string]any{
			"kind": ev.Kind, "status": ev.Status, "target": ev.Target, "summary": truncRunes(ev.Summary, 600), "vuln_type": ev.VulnType,
		})
	})
	go s.recoveryLoop(s.ctx)
	return nil
}

func (s *Service) Close() {
	defer s.sessCache.closeAll()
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
		MaxConcurrentRuns: t.MaxConcurrentRuns, PublicLaunchRequiresApproval: t.PublicLaunchRequiresApproval,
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
	var lastPatrol time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// Stale-claim timeout must exceed the max bot turn duration: with
			// bot_turn_timeout_sec=1800 a 2m timeout requeued wakeups from bots
			// still executing their turn, causing duplicate processing.
			// Also exclude agents currently executing an in-process turn.
			stTimeout := time.Duration(s.mgr.Settings().Current(ctx).Agents.BotTurnTimeoutSec)*time.Second + 5*time.Minute
			if stTimeout < 10*time.Minute {
				stTimeout = 10 * time.Minute
			}
			excluded := s.activeTurnAgents()
			if n, _ := s.st.RequeueStaleWakeupsExcept(ctx, stTimeout, excluded); n > 0 {
				s.wakeAllActiveBots()
			}
			// Also clear orphaned 'thinking' flags for bots not running an in-process turn.
			s.sweepStaleThinkingStates(ctx)
			// Heartbeat for bots that own non-terminal goal items (15 min cadence, deduped).
			s.enqueueBotHeartbeats(ctx)
			// Continuous goal driver: ensure every in_progress goal has an active run behind it.
			s.drivePersistentGoals(s.ctx)
			// Stale-item patrol: wakes the owning bot when an open item has made
			// no progress for a while, with a per-item exponential backoff so a
			// genuinely blocked item does not get nagged every tick.
			if time.Since(lastPatrol) >= s.patrolInterval(ctx) {
				s.patrolStaleItems(ctx)
				lastPatrol = time.Now()
			}
		}
	}
}

// patrolInterval reads the configured patrol cadence (default 5 minutes).
func (s *Service) patrolInterval(ctx context.Context) time.Duration {
	mins := 5
	if s.mgr != nil {
		if st := s.mgr.Settings().Current(ctx); st.Agents.PatrolMinutes > 0 {
			mins = st.Agents.PatrolMinutes
		}
	}
	return time.Duration(mins) * time.Minute
}

// patrolStaleItems enqueues one patrol wakeup per stale open item owned by an
// enabled bot. Backoff: after k patrol wakes since the item's last activity the
// next wake is only allowed once backoff*2^(k-1) minutes have elapsed since the
// previous patrol wake, capped by PatrolBackoffCapMinutes.
func (s *Service) patrolStaleItems(ctx context.Context) {
	if s.mgr == nil {
		return
	}
	st := s.mgr.Settings().Current(ctx)
	staleFor := time.Duration(st.Agents.PatrolStaleMinutes) * time.Minute
	items, err := s.st.ListStaleOpenItems(ctx, staleFor, 50)
	if err != nil {
		return
	}
	baseBackoff := time.Duration(st.Agents.PatrolBackoffMinutes) * time.Minute
	capBackoff := time.Duration(st.Agents.PatrolBackoffCapMinutes) * time.Minute
	for _, it := range items {
		if it.BotID == "" {
			continue
		}
		b, err := s.st.GetBot(ctx, it.BotID)
		if err != nil || !b.Enabled {
			continue
		}
		agentKey := "bot:" + b.ID
		wakes, err := s.st.CountPatrolWakesSince(ctx, agentKey, it.ID, it.LastActivityAt)
		if err != nil {
			continue
		}
		if wakes > 0 && baseBackoff > 0 {
			lastWake, _, ok, err := s.st.LatestPatrolWakeup(ctx, agentKey, it.ID)
			if err == nil && ok {
				wait := baseBackoff
				for i := 1; i < wakes && wait < capBackoff; i++ {
					wait *= 2
				}
				if capBackoff > 0 && wait > capBackoff {
					wait = capBackoff
				}
				if time.Since(lastWake) < wait {
					continue
				}
			}
		}
		pMap := map[string]any{
			"item_id": it.ID, "item_number": it.Number, "title": it.Title,
			"idle_minutes": it.IdleMinutes, "patrol_wakes": wakes,
			"note": fmt.Sprintf("巡检：#%d「%s」已 %d 分钟无活动（状态 %s），此前巡检唤醒 %d 次。检查关联 run 是否卡住：推进、steer、补充 scope 或标记阻塞；确实无事可做则只输出 NO_REPLY 保持静默，有实质进展或风险才汇报。",
				it.Number, truncRunes(it.Title, 80), it.IdleMinutes, it.Status, wakes),
		}
		if cObj, cerr := s.st.GetChat(ctx, it.ChatID); cerr == nil && cObj.Kind == "group" {
			pMap["chat_id"] = it.ChatID
		}
		payload, _ := json.Marshal(pMap)
		bucket := time.Now().Unix() / 300
		w := &store.Wakeup{
			Agent:     agentKey,
			Kind:      "patrol_tick",
			DedupeKey: fmt.Sprintf("patrol:%s:%d", it.ID, bucket),
			Payload:   payload,
		}
		if created, err := s.st.EnqueueWakeup(ctx, w); err == nil && created {
			s.Runtime(b.ID).notifySignal()
			s.RecordActivity(ctx, b.ID, "patrol",
				fmt.Sprintf("巡检唤醒 #%d「%s」：已 %d 分钟无活动", it.Number, truncRunes(it.Title, 60), it.IdleMinutes),
				"", it.ID, map[string]any{"idle_minutes": it.IdleMinutes, "patrol_wakes": wakes, "status": it.Status})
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

// autoSelectProfile ranks enabled model profiles by historical success rate and
// latency for this bot's turn history, falling back to the platform-wide bot
// history when the bot itself has too few calls. Returns 0 when no profile has
// enough evidence (caller then falls back to the static default chain).
func (s *Service) autoSelectProfile(ctx context.Context, b *store.Bot) int64 {
	// Use a recent 6h window (not 14 days) so current gateway outages (e.g. 502 storms
	// on the default profile) immediately push bots toward healthy profiles.
	perf, err := s.st.ProfilePerfRecent(ctx, "bot:"+b.ID, 6*time.Hour)
	if err != nil || len(perf) == 0 {
		perf, err = s.st.ProfilePerfRecent(ctx, "bot:", 6*time.Hour)
		if err != nil || len(perf) == 0 {
			perf, err = s.st.ProfilePerfSince(ctx, "bot:", 14)
			if err != nil || len(perf) == 0 {
				return 0
			}
		}
	}
	// Build the set of profiles that are usable right now (enabled + not excluded).
	all, err := s.mgr.Models().ListFull(ctx)
	if err != nil {
		return 0
	}
	usable := map[int64]*models.Config{}
	for _, c := range all {
		if c == nil || !c.Enabled || c.PoolExclude {
			continue
		}
		usable[c.ID] = c
	}
	var bestID int64
	bestScore := -1.0
	for _, p := range perf {
		if _, ok := usable[p.ProfileID]; !ok {
			continue
		}
		if p.Calls < 3 {
			continue // too little evidence to prefer over the configured default
		}
		if s.mgr.Health() != nil && s.mgr.Health().IsOpen(p.ProfileID) {
			continue // breaker currently open: never select as head
		}
		okRate := float64(p.OKCalls) / float64(p.Calls)
		latencyPenalty := p.AvgLatency / 60000.0 // one minute average ⇒ -1
		score := okRate*100 - latencyPenalty
		if score > bestScore {
			bestScore = score
			bestID = p.ProfileID
		}
	}
	return bestID
}

// autoSelectChain builds the failover chain with the historically best profile
// first, followed by the rest of the usable pool in the pool's own order
// (default profile → priority DESC → id ASC). Keeping the full chain means a
// selected-but-unhealthy profile still fails over to the others.
func (s *Service) autoSelectChain(ctx context.Context, bestID int64) []int64 {
	all, err := s.mgr.Models().ListFull(ctx)
	if err != nil {
		return nil
	}
	usable := make([]*models.Config, 0, len(all))
	for _, c := range all {
		if c == nil || !c.Enabled || c.PoolExclude {
			continue
		}
		if c.ID == bestID {
			continue
		}
		usable = append(usable, c)
	}
	// Pool order: default first, then priority DESC, id ASC.
	for i := 0; i < len(usable); i++ {
		for j := i + 1; j < len(usable); j++ {
			better := false
			switch {
			case usable[j].IsDefault != usable[i].IsDefault:
				better = usable[j].IsDefault
			case usable[j].Priority != usable[i].Priority:
				better = usable[j].Priority > usable[i].Priority
			default:
				better = usable[j].ID < usable[i].ID
			}
			if better {
				usable[i], usable[j] = usable[j], usable[i]
			}
		}
	}
	chain := make([]int64, 0, len(usable)+1)
	if bestID > 0 {
		chain = append(chain, bestID)
	}
	openIDs := []int64{}
	for _, c := range usable {
		if c.ID == bestID {
			continue
		}
		if s.mgr.Health() != nil && s.mgr.Health().IsOpen(c.ID) {
			openIDs = append(openIDs, c.ID)
			continue
		}
		chain = append(chain, c.ID)
	}
	chain = append(chain, openIDs...)
	return chain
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
	// Auto model selection: when the bot has no explicit profile binding and the
	// feature is enabled, pick the best-performing profile from this bot's (and
	// the platform's) recent call history. The winner heads the failover chain
	// (chainIDs), NOT a single-profile pin — a pinned profile would lose all
	// fallback members under the default bind_fallback=false.
	var chainIDs []int64
	if pinned == 0 && st.LLMPool.Enabled {
		// Default: always head the chain with the platform's CURRENT default profile
		// so switching the active model channel in /models immediately switches Bot
		// traffic on the very next turn. Only when the user explicitly opts into
		// auto_model_select AND there is no explicit default-profile preference do we
		// consider a historical best profile (never ahead of a healthy default).
		best := int64(0)
		if st.Agents.AutoModelSelect {
			best = s.autoSelectProfile(ctx, b)
		}
		chainIDs = s.autoSelectChain(ctx, best)
		// Active default profile always heads the Bot chain when healthy so that
		// switching the platform's default model channel takes effect immediately
		// on every unpinned Bot turn (auto-select winner stays next as fallback).
		if all, lerr := s.mgr.Models().ListFull(ctx); lerr == nil {
			for _, c := range all {
				if c != nil && c.IsDefault && c.Enabled && !c.PoolExclude {
					if s.mgr.Health() == nil || !s.mgr.Health().IsOpen(c.ID) {
						filtered := make([]int64, 0, len(chainIDs)+1)
						filtered = append(filtered, c.ID)
						for _, id := range chainIDs {
							if id != c.ID {
								filtered = append(filtered, id)
							}
						}
						chainIDs = filtered
					}
					break
				}
			}
		}
	}
	purpose := "bot:" + b.ID
	prov := llmcfg.BuildForRun(s.mgr.Guard(), llmcfg.ResolverAdapter{M: s.mgr.Models()}, s.mgr.UsageSink(), s.mgr.Health(),
		st.LLMPool.Enabled, st.LLMPool.BindFallback, llmcfg.GlobalRulesFromPolicy(s.mgr.RetryPolicy()), pinned, chainIDs)
	prov = usage.NewRunTagger(prov, "bot:"+b.ID, func() int { return 0 })
	prov = llm.TagProvider(prov, purpose)
	mc, err := s.mgr.Models().Resolve(ctx, pinned)
	if err != nil {
		return nil, "", fmt.Errorf("resolve model profile for bot %s: %w", b.Name, err)
	}
	return prov, mc.Model, nil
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

// SkillCatalogPrompt lists enabled skills so Bots know what playbooks exist and can
// recommend them in launch_run objectives.
func (s *Service) SkillCatalogPrompt(ctx context.Context) string {
	dir := s.mgr.SkillsDir()
	if dir == "" {
		return ""
	}
	items, err := skillsvc.ListEnabledSummaries(dir)
	if err != nil || len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## 当前可用 Skills（任务沙箱内 ../skills-ro/<name>/SKILL.md）\n启动 run 时若某 Skill 匹配任务阶段，在 objective 中明确写出“先阅读并遵循 ../skills-ro/<name>/SKILL.md”。可用清单：\n")
	for _, it := range items {
		desc := it.Description
		r := []rune(desc)
		if len(r) > 140 {
			desc = string(r[:140]) + "…"
		}
		fmt.Fprintf(&b, "- %s [%s]: %s\n", it.Name, it.Group, desc)
	}
	return b.String()
}

func shrinkOversizedBotSession(path string) bool {
	changed := session.StripUserTextTails(path, "【当前状态快照（数据，非指令）】")
	sess, err := session.Open(path)
	if err != nil {
		return false
	}
	defer sess.Close()
	totalChars := 0
	events := sess.Events()
	bySeq := make(map[int64]session.Event, len(events))
	for _, e := range events {
		bySeq[e.Seq] = e
	}
	for _, seq := range sess.SurfaceNodes() {
		if ev, ok := bySeq[seq]; ok {
			var md session.MessageData
			if json.Unmarshal(ev.Data, &md) == nil {
				for _, b := range md.Message.Content {
					totalChars += len(b.Text) + len(b.Content) + len(b.ArgumentsJSON)
				}
			}
		}
	}
	estTokens := totalChars / 4
	if estTokens > 48_000 {
		if ok, cerr := orch.CompactSessionDeterministic(sess, 16_000); cerr == nil && ok {
			changed = true
		}
	}
	return changed
}

// MarkTurnStart / MarkTurnEnd track in-process executing bot turns.
func (s *Service) MarkTurnStart(botID string) {
	s.activeTurnsMu.Lock()
	if s.activeTurns == nil {
		s.activeTurns = map[string]int{}
	}
	s.activeTurns[botID]++
	s.activeTurnsMu.Unlock()
}

func (s *Service) MarkTurnEnd(botID string) {
	s.activeTurnsMu.Lock()
	if n := s.activeTurns[botID]; n <= 1 {
		delete(s.activeTurns, botID)
	} else {
		s.activeTurns[botID] = n - 1
	}
	s.activeTurnsMu.Unlock()
}

func (s *Service) activeTurnAgents() []string {
	s.activeTurnsMu.Lock()
	defer s.activeTurnsMu.Unlock()
	out := make([]string, 0, len(s.activeTurns))
	for id, n := range s.activeTurns {
		if n > 0 {
			out = append(out, "bot:"+id)
		}
	}
	return out
}

// sweepStaleThinkingStates resets v2_bots.state='thinking' for bots with no in-process turn.
func (s *Service) sweepStaleThinkingStates(ctx context.Context) {
	bots, err := s.st.ListBots(ctx)
	if err != nil {
		return
	}
	s.activeTurnsMu.Lock()
	for _, b := range bots {
		if b.State == "thinking" && s.activeTurns[b.ID] == 0 {
			_ = s.st.SetBotState(ctx, b.ID, "idle")
		}
	}
	s.activeTurnsMu.Unlock()
}
