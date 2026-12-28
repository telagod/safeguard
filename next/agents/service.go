package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// RunController is the ONLY set of run-mutating operations in the platform.
// It is implemented by *manager.Manager and wrapped by Facade / Supervisor.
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

// Config configures the agent subsystem.
type Config struct {
	DataDir string // root data dir; session logs live under DataDir/agents/

	// InjectProvider lets tests substitute model providers for role ("chat" | "supervisor").
	InjectProvider func(ctx context.Context, role string) (llm.Provider, string, error)
}

// Service hosts the main conversational ChatService and the Supervisor.
type Service struct {
	cfg  Config
	st   *store.Store
	mgr  *manager.Manager
	ctrl RunController

	ctx    context.Context
	cancel context.CancelFunc

	chat       *ChatService
	supervisor *Supervisor

	// mu guards started state and chat idle tracking.
	mu      sync.Mutex
	started bool
	homeID  string
}

// NewService constructs the chat and supervisor services. Call Start to run
// the background loops, and Close on shutdown.
func NewService(cfg Config, st *store.Store, mgr *manager.Manager) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{cfg: cfg, st: st, mgr: mgr, ctrl: mgr, ctx: ctx, cancel: cancel}
	s.supervisor = newSupervisor(s)
	s.chat = newChatService(s)
	// Lifecycle events from runs feed the supervisor wakeup queue. Normal
	// progress does NOT wake the supervisor (Orca "status never wakes").
	mgr.AddOnLifecycle(func(ev manager.LifecycleEvent) {
		switch ev.Kind {
		case "run_finished":
			payload, _ := json.Marshal(map[string]any{
				"run_id": ev.RunID, "target": ev.Target, "status": ev.Status, "summary": truncRunes(ev.Summary, 800),
			})
			_ = st.EnqueueWakeup(context.Background(), &store.Wakeup{
				Agent: "supervisor", Kind: "run_finished", DedupeKey: fmt.Sprintf("run_finished:%s:%d", ev.RunID, time.Now().Unix()), Payload: payload,
			})
			s.supervisor.notifySignal()
		case "run_loot":
			payload, _ := json.Marshal(map[string]any{
				"run_id": ev.RunID, "target": ev.Target, "vuln_type": ev.VulnType, "summary": truncRunes(ev.Summary, 600),
			})
			_ = st.EnqueueWakeup(context.Background(), &store.Wakeup{
				Agent: "supervisor", Kind: "run_loot", DedupeKey: fmt.Sprintf("run_loot:%s:%s:%d", ev.RunID, ev.VulnType, time.Now().Unix()), Payload: payload,
			})
			s.supervisor.notifySignal()
		}
	})
	return s
}

// Start performs crash recovery of claimed wakeups and starts background loops.
func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return nil
	}
	s.started = true
	s.mu.Unlock()

	home, err := s.st.EnsureHomeChat(ctx)
	if err != nil {
		return fmt.Errorf("ensure home chat: %w", err)
	}
	s.mu.Lock()
	s.homeID = home.ID
	s.mu.Unlock()

	if _, err := s.st.RequeueStaleWakeups(ctx, 120*time.Second); err != nil {
		return fmt.Errorf("requeue wakeups: %w", err)
	}
	go s.supervisor.loop()
	go s.supervisor.recoveryLoop()
	return nil
}

// Close stops background loops and closes open agent sessions.
func (s *Service) Close() {
	s.cancel()
	s.chat.closeAll()
	s.supervisor.closeSession()
}

// HomeChatID returns the default Home Chat id (ensuring it exists).
func (s *Service) HomeChatID(ctx context.Context) (string, error) {
	home, err := s.st.EnsureHomeChat(ctx)
	if err != nil {
		return "", err
	}
	return home.ID, nil
}

// Chat returns the main conversational service.
func (s *Service) Chat() *ChatService { return s.chat }

// Supervisor returns the supervisor service.
func (s *Service) Supervisor() *Supervisor { return s.supervisor }

// buildAgentProvider constructs a profile-bound provider with usage recording
// and purpose tagging for chat / supervisor roles.
func (s *Service) buildAgentProvider(ctx context.Context, role string) (llm.Provider, string, error) {
	if s.cfg.InjectProvider != nil {
		return s.cfg.InjectProvider(ctx, role)
	}
	st := s.mgr.Settings().Current(ctx)
	pinned := st.Agents.ChatProfileID
	purpose := "chat:" + role
	if role == "supervisor" {
		pinned = st.Agents.SupervisorProfileID
		purpose = "supervisor"
	}
	prov := llmcfg.BuildForRun(s.mgr.Guard(), llmcfg.ResolverAdapter{M: s.mgr.Models()}, s.mgr.UsageSink(), s.mgr.Health(),
		st.LLMPool.Enabled, st.LLMPool.BindFallback, llmcfg.GlobalRulesFromPolicy(s.mgr.RetryPolicy()), pinned, nil)
	prov = usage.NewRunTagger(prov, "agent:"+role, func() int { return 0 })
	prov = llm.TagProvider(prov, purpose)
	mc, err := s.mgr.Models().Resolve(ctx, pinned)
	if err != nil {
		return nil, "", fmt.Errorf("resolve model profile for %s: %w", role, err)
	}
	return prov, mc.Model, nil
}

// agentDailyTokens sums tokens consumed by chat/supervisor roles today.
func (s *Service) agentDailyTokens(ctx context.Context) (int64, error) {
	// Approximate today's usage by summing today's rows via UsageTotalsSince(1)
	// would include runs, so use a dedicated query via ListRecentUsage bounded scan.
	rows, err := s.st.ListRecentUsage(ctx, 5000)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().UTC().Truncate(24 * time.Hour)
	var sum int64
	for _, u := range rows {
		if u.CreatedAt.Before(cutoff) {
			continue
		}
		if u.RunID == "agent:chat" || u.RunID == "agent:supervisor" || u.Purpose == "chat:chat" || u.Purpose == "supervisor" {
			sum += u.InputTokens + u.OutputTokens
		}
	}
	return sum, nil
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
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return session.Create("sess-"+filepath.Base(path), "", path)
	}
	return session.Open(path)
}

var _ = models.ErrNotFound
