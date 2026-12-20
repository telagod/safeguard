package server

import (
	"context"
	"errors"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/llmrec"
)

// WithDispatchLease binds admission to the process's original database session.
// The panel acquires this before startup recovery. In-memory tests have no lease.
func WithDispatchLease(lease *db.DispatchLease) Option {
	return func(s *Server) { s.engine.dispatchLease = lease }
}

func (e *Engine) dispatchAllowed() bool {
	return e.dispatchLease == nil || e.dispatchLease.Check() == nil
}

func (e *Engine) withDispatchCheck(ctx context.Context) context.Context {
	if e.dispatchLease == nil {
		return ctx
	}
	return agent.WithAdmissionCheck(ctx, e.dispatchAllowed)
}

// Only database writes for this one task serialize. Status, cancellation and
// usage callbacks do not wait for I/O. A cancelled work context must not
// cancel the write which accounts for the work it just interrupted.
type budgetCheckpoint struct {
	mu           sync.Mutex
	pg           *db.DB
	id, revision int64
	floor        agent.Spend
	trackCost    bool
	missingRate  sync.Once
	failed       bool
	onFailure    func()
}

const checkpointTimeout = 3 * time.Second

func (s *budgetCheckpoint) write(update func(context.Context) error) error {
	s.mu.Lock()
	if s.failed {
		s.mu.Unlock()
		return errBudgetUnknown
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
	defer cancel()
	if err := update(ctx); err != nil {
		if errors.Is(err, agent.ErrReservationInactive) {
			s.mu.Unlock()
			return err
		}
		s.failed = true
		s.mu.Unlock()
		log.Printf("[budget] task %d checkpoint not confirmed, dispatch blocked for review (last revision %d)", s.id, s.revision)
		s.onFailure()
		return errBudgetUnknown
	}
	s.revision++
	s.mu.Unlock()
	return nil
}

func (s *budgetCheckpoint) Reserve(held agent.Spend, final bool) error {
	return s.write(func(ctx context.Context) error {
		var floor *int64
		if s.trackCost {
			floor = &s.floor.CostMicros
		}
		err := s.pg.ReserveRunBudgetWithCost(ctx, s.id, s.revision, held.Tokens, held.Turns, s.floor.Tokens, s.floor.Turns, final, held.CostMicros, floor)
		// Ownership was rejected before the reservation statement ran.
		// Refuse new work but still settle already admitted calls.
		if errors.Is(err, db.ErrDispatchLost) {
			return errors.Join(agent.ErrReservationInactive, err)
		}
		// A pause can legitimately win just before the write. Only a
		// confirmed zero-row write and unchanged checkpoint can be ignored.
		if errors.Is(err, db.ErrRunBudgetConflict) {
			if current, checkErr := s.pg.LoadRunBudget(ctx, s.id); checkErr == nil && current.Revision == s.revision && !current.FinalPending {
				return agent.ErrReservationInactive
			}
		}
		return err
	})
}

func (s *budgetCheckpoint) Settle(held, actual, excess, stored agent.Spend) error {
	return s.write(func(ctx context.Context) error {
		return s.pg.SettleRunBudgetWithCost(ctx, s.id, s.revision, held.Tokens, held.Turns, actual.Tokens, actual.Turns, excess.Tokens, excess.Turns, stored.Tokens, stored.Turns,
			db.RunCostSettlement{Tracked: s.trackCost, Held: held.CostMicros, Actual: actual.CostMicros, Excess: excess.CostMicros, Detail: stored.CostMicros})
	})
}

// budgetAccount serializes restoration for one task. Failed reads publish an
// explicitly unavailable state, never a usable empty ledger. A short backoff
// prevents each idle worker from independently retrying a failed restore.
type budgetAccount struct {
	mu          sync.Mutex
	initialized bool
	retryAt     time.Time
	ledger      *agent.BudgetLedger
	reason      string
	prior       db.RunBudget
	pricing     *budgetCheckpoint
}

func (e *Engine) budgetFor(taskID string) *agent.BudgetLedger {
	v, _ := e.budgets.LoadOrStore(taskID, &budgetAccount{})
	account := v.(*budgetAccount)
	account.mu.Lock()
	defer account.mu.Unlock()
	if account.initialized && (account.retryAt.IsZero() || time.Now().Before(account.retryAt)) {
		return account.ledger
	}
	account.initialized = true
	account.retryAt = time.Time{}
	account.reason = ""
	account.prior = db.RunBudget{}
	account.pricing = nil
	l := agent.NewBudgetLedger(agent.BudgetsFromEnv())
	account.ledger = l
	if e.m == nil || (l == nil && e.m.pg == nil) {
		return l
	}
	var tokens, turns, costMicros int64
	var trackCost bool
	id, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || id <= 0 || e.m.pg == nil {
		err = errors.New("usage store unavailable")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
		defer cancel()
		account.prior, err = e.m.pg.LoadRunBudget(ctx, id)
		if err == nil && l == nil && (account.prior.Revision != 0 || e.dispatchLease != nil) {
			l = agent.NewAccountingLedger()
			account.ledger = l
		}
		b := account.prior
		tokens, turns, costMicros = b.SpentTokens, b.SpentTurns, b.SpentCostMicros
		// Once measured, cost stays in the checkpoint across policy changes.
		// Never revalue prior charges or use pruned rows to reduce other counters.
		trackCost = l != nil && (l.HasCostBudget() || b.CostTracked)
		if err == nil && l != nil && b.InFlight == 0 && !b.FinalPending {
			switch {
			case trackCost && !b.CostTracked:
				var retainedTokens, retainedTurns int64
				retainedTokens, retainedTurns, costMicros, err = e.m.pg.TaskLLMSpendWithCostContext(ctx, taskID)
				if b.Revision == 0 {
					tokens, turns = retainedTokens, retainedTurns
				}
			case b.Revision == 0:
				tokens, turns, err = e.m.pg.TaskLLMSpendContext(ctx, taskID)
			}
		}
	}
	b := account.prior
	// Policy changes, including disabling budgets, cannot waive a hold left
	// behind by an interrupted process. Do not auto-retry a known obligation.
	if err != nil || tokens < 0 || turns < 0 || costMicros < 0 || b.InFlight != 0 || b.FinalPending {
		if l == nil {
			l = &agent.BudgetLedger{}
			account.ledger = l
		}
		l.MarkUnavailable()
		switch {
		case b.InFlight != 0:
			account.reason = "reservation_unconfirmed"
		case b.FinalPending:
			account.reason = "final_settlement_unconfirmed"
		default:
			account.reason = "history_unavailable"
			account.retryAt = time.Now().Add(5 * time.Second)
		}
		log.Printf("[budget] task %s dispatch blocked (%s, checkpoint revision %d)", taskID, account.reason, b.Revision)
		return l
	}
	if l == nil {
		return nil
	}
	// Import retained usage only before the first checkpoint. Live details
	// thereafter are counted transactionally, independently of retention.
	floor := agent.Spend{Tokens: tokens, Turns: turns, CostMicros: costMicros}
	l.RestoreSpend(floor)
	checkpoint := &budgetCheckpoint{pg: e.m.pg, id: id, revision: b.Revision, floor: floor, trackCost: trackCost,
		onFailure: func() {
			l.MarkUnavailable()
			e.blockBudgetFailure(taskID, account)
		}}
	if trackCost {
		account.pricing = checkpoint
	}
	l.BindStore(checkpoint, agent.Spend{Tokens: b.ExcessTokens, Turns: b.ExcessTurns, CostMicros: b.ExcessCostMicros}, b.ExcessRuns)
	return l
}

type runMeter interface {
	Record(llm.Usage)
	RecordStored(llm.Usage)
	RecordWithCost(llm.Usage, int64)
	RecordStoredWithCost(llm.Usage, int64)
}

// Both planner and worker contexts also carry judge and compactor calls.
// The recorder supplies the actual profile for each call, including fallbacks.
func (e *Engine) withRunMeter(ctx context.Context, taskID string, m runMeter) context.Context {
	var checkpoint *budgetCheckpoint
	if v, ok := e.budgets.Load(taskID); ok {
		account := v.(*budgetAccount)
		account.mu.Lock()
		checkpoint = account.pricing
		account.mu.Unlock()
	}
	if checkpoint == nil {
		return llmrec.WithRunUsage(ctx, taskID, m.Record, m.RecordStored)
	}
	return llmrec.WithPricedRunUsage(ctx, taskID, func(profile string, u llm.Usage) int64 {
		cost := checkpoint.price(profile, u)
		m.RecordWithCost(u, cost)
		return cost
	}, m.RecordStoredWithCost)
}

func (s *budgetCheckpoint) price(profile string, u llm.Usage) int64 {
	// A cancelled call can still incur charges. Bound the independent lookup.
	ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
	defer cancel()
	cost, priced, err := s.pg.RunUsageCost(ctx, profile, int64(u.InputTokens), int64(u.OutputTokens), int64(u.CacheReadTokens), int64(u.CacheWriteTokens))
	if err != nil {
		// A failed lookup leaves the durable hold for review. Never settle an
		// unknown charge as if the operator had configured a free profile.
		_ = s.write(func(context.Context) error { return err })
		return 0
	}
	if !priced {
		s.missingRate.Do(func() {
			log.Printf("[budget] task %d has unpriced model usage, only tokens and turns counted for those calls", s.id)
		})
	}
	return cost
}

// A write failure during a live run must not leave it appearing to run or
// consuming a queue slot forever. Never pause a different run, a deleting
// task, a terminal task or a task which the operator already paused.
func (e *Engine) blockBudgetFailure(taskID string, account *budgetAccount) {
	e.m.taskStateMu.Lock()
	defer e.m.taskStateMu.Unlock()
	current, _ := e.budgets.Load(taskID)
	if current != account || e.IsDeleting(taskID) {
		return
	}
	if task, ok := e.m.Task(taskID); ok {
		state := task.lifecycleSnapshot()
		if state.Paused || state.Queued || isTerminalStatus(state.Status) {
			return
		}
	}
	e.paused.Store(taskID, true)
	e.cancelExec(taskID, errBudgetUnknown)
	// The old engine still needs its local barrier on handoff. Only the
	// current owner can publish a durable pause.
	if err := e.m.applyTaskPauseLocked(taskID, false); err != nil && !errors.Is(err, db.ErrDispatchLost) {
		log.Printf("[budget] task %s accounting blocked, persistent pause unconfirmed", taskID)
	}
}

func (e *Engine) budgetUnavailable(id string) bool {
	l := e.budgetFor(id)
	return l != nil && l.State().Unavailable
}

// budgetStop is the enforcement point of a planner round: it logs the remaining
// budget and, once no planner+worker cycle can be afforded any more, starts the
// forced wrap-up (exactly once: the settle sequence with the budget words) and
// reports that the normal round must not run. ctx is the planner loop's context.
func (e *Engine) budgetStop(ctx context.Context, t *Task) bool {
	l := e.budgetFor(t.ID)
	if l == nil {
		return false
	}
	st := l.State()
	if l.AccountingOnly() {
		return st.Unavailable
	}
	log.Printf("[budget] task %s planner round: %s", t.ID, st.Line())
	if st.Plan {
		return false
	}
	// Held capacity can return when a claim or running round finishes. Never
	// turn transient contention or missing history into a terminal decision.
	if st.Unavailable || (st.InFlight > 0 && !st.HardExhausted) {
		return true
	}
	if l.BeginBudgetSettlement() {
		log.Printf("[budget] task %s cannot afford another planner+worker cycle (planner estimate %d tokens / %d turns, worker estimate %d tokens / %d turns), forced wrap-up",
			t.ID, st.PlannerEstimate.Tokens, st.PlannerEstimate.Turns, st.Estimate.Tokens, st.Estimate.Turns)
		e.settleTask(ctx, t, true)
	}
	return true
}

// reservePlannerRound rechecks under the ledger lock immediately before the
// round. Deadline settlement draws from the same reserve as budget settlement,
// retaining its own deadline wording.
func (e *Engine) reservePlannerRound(ctx context.Context, t *Task, final, budgetWrapup bool) (context.Context, *agent.PlannerMeter, bool) {
	if ctx.Err() != nil || !e.dispatchAllowed() || !e.workerAdmission.planAllowed() {
		return ctx, nil, false
	}
	ctx = e.withDispatchCheck(ctx)
	l := e.budgetFor(t.ID)
	if l == nil {
		return ctx, nil, true
	}
	m := l.StartPlannerRound(final)
	if m == nil {
		return ctx, nil, false
	}
	if m.Persist() != nil || ctx.Err() != nil || !e.dispatchAllowed() || !e.workerAdmission.planAllowed() {
		m.Finish()
		return ctx, nil, false
	}
	var line string
	if !l.AccountingOnly() {
		line = l.State().Line()
	}
	ctx = agent.WithBudgetRound(ctx, agent.BudgetRound{Line: line, WrapUp: budgetWrapup, Meter: m})
	return e.withRunMeter(ctx, t.ID, m), m, true
}

func (e *Engine) budgetBlocksClaim(taskID string) bool {
	l := e.budgetFor(taskID)
	return l != nil && !l.State().Dispatch
}

func (e *Engine) budgetBlocksPlan(taskID string) bool {
	l := e.budgetFor(taskID)
	return l != nil && !l.State().Plan
}

// The previous run stays sealed until admission commits. Only the explicit
// timeout path may distinguish a time limit from an exhausted balance. Charge
// all known usage and preserve the reserve, even when the old run ended early.
func (e *Engine) budgetReadmissionError(taskID string, explicitTimeout bool) error {
	l := e.budgetFor(taskID)
	if l == nil {
		return nil
	}
	st := l.State()
	if st.Unavailable {
		return errBudgetUnknown
	}
	if st.InFlight != 0 {
		return errors.New("budget reservations are still outstanding")
	}
	if st.Plan {
		return nil
	}
	v, _ := e.settling.Load(taskID)
	marker, ok := v.(*settleMarker)
	if explicitTimeout && ok && marker.deadline && !st.HardExhausted && st.CanAffordPlan {
		return nil
	}
	return errors.New("run budget is exhausted")
}

func (e *Engine) budgetHardExhausted(taskID string) bool {
	l := e.budgetFor(taskID)
	if l == nil {
		return false
	}
	state := l.State()
	return state.Unavailable || state.HardExhausted
}

// reserveWorker is the common entry gate for pool and detached claims. The
// caller owns release even when it found nothing to claim or lost the CAS.
func (e *Engine) reserveWorker(ctx context.Context, taskID string) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	l := e.budgetFor(taskID)
	releaseHost, ok := e.workerAdmission.tryPermit()
	if !ok {
		return ctx, nil, errWorkerPressure
	}
	if !e.dispatchAllowed() {
		releaseHost()
		return ctx, nil, db.ErrDispatchLost
	}
	ctx = e.withDispatchCheck(ctx)
	var meter *agent.IntentMeter
	if l != nil {
		meter = l.StartIntent()
		if meter == nil {
			releaseHost()
			if l.State().Unavailable {
				return ctx, nil, errBudgetUnknown
			}
			return ctx, nil, agent.ErrTaskBudgetExhausted
		}
		if err := meter.Persist(); err != nil {
			meter.Finish()
			releaseHost()
			return ctx, nil, err
		}
		if ctx.Err() != nil || !e.dispatchAllowed() {
			meter.Finish()
			releaseHost()
			if err := ctx.Err(); err != nil {
				return ctx, nil, err
			}
			return ctx, nil, db.ErrDispatchLost
		}
		ctx = agent.WithIntentMeter(ctx, meter)
	}
	if !e.workerAdmission.permitStillFits() {
		meter.Finish()
		releaseHost()
		return ctx, nil, errWorkerPressure
	}
	return ctx, func() { meter.Finish(); releaseHost() }, nil
}

var errBudgetUnknown = errors.New("usage or reservation unconfirmed, dispatch blocked pending budget review")
var errWorkerPressure = errors.New("host worker capacity unavailable")

// Metrics report numeric counts only. A busy restore is not represented as zero
// usage, and collecting status never creates a ledger or triggers a DB read.
type taskBudgetStatus struct {
	Unavailable              bool   `json:"unavailable"`
	BlockedReason            string `json:"blocked_reason,omitempty"`
	InFlight                 int    `json:"in_flight"`
	SpentTokens              int64  `json:"spent_tokens"`
	SpentTurns               int64  `json:"spent_turns"`
	ReservedTokens           int64  `json:"reserved_tokens"`
	ReservedTurns            int64  `json:"reserved_turns"`
	AvailableTokens          *int64 `json:"available_tokens,omitempty"`
	AvailableTurns           *int64 `json:"available_turns,omitempty"`
	WrapupTokens             int64  `json:"wrapup_tokens"`
	WrapupTurns              int64  `json:"wrapup_turns"`
	EstimateExcessTokens     int64  `json:"estimate_excess_tokens"`
	EstimateExcessTurns      int64  `json:"estimate_excess_turns"`
	EstimateExceededRuns     int64  `json:"estimate_exceeded_runs"`
	OverBudgetTokens         int64  `json:"over_budget_tokens"`
	OverBudgetTurns          int64  `json:"over_budget_turns"`
	CostTracked              bool   `json:"cost_tracked,omitempty"`
	SpentCostMicros          int64  `json:"spent_cost_micros,omitempty"`
	ReservedCostMicros       int64  `json:"reserved_cost_micros,omitempty"`
	AvailableCostMicros      *int64 `json:"available_cost_micros,omitempty"`
	WrapupCostMicros         int64  `json:"wrapup_cost_micros,omitempty"`
	EstimateExcessCostMicros int64  `json:"estimate_excess_cost_micros,omitempty"`
	OverBudgetCostMicros     int64  `json:"over_budget_cost_micros,omitempty"`
}

func (e *Engine) budgetStatus(taskID string) *taskBudgetStatus {
	v, ok := e.budgets.Load(taskID)
	if !ok {
		return nil
	}
	account := v.(*budgetAccount)
	if !account.mu.TryLock() {
		return &taskBudgetStatus{Unavailable: true, BlockedReason: "history_loading"}
	}
	defer account.mu.Unlock()
	if account.ledger == nil {
		return nil
	}
	state := account.ledger.State()
	status := &taskBudgetStatus{InFlight: state.InFlight, CostTracked: account.pricing != nil || account.prior.CostTracked,
		SpentCostMicros: state.Spent.CostMicros, ReservedCostMicros: state.Reserved.CostMicros,
		EstimateExcessCostMicros: state.Excess.CostMicros, WrapupCostMicros: state.WrapupRemaining.CostMicros,
		SpentTokens: state.Spent.Tokens, SpentTurns: state.Spent.Turns,
		ReservedTokens: state.Reserved.Tokens, ReservedTurns: state.Reserved.Turns,
		EstimateExcessTokens: state.Excess.Tokens, EstimateExcessTurns: state.Excess.Turns, EstimateExceededRuns: state.ExcessRuns,
		WrapupTokens: state.WrapupRemaining.Tokens, WrapupTurns: state.WrapupRemaining.Turns}
	if state.Unavailable {
		status.Unavailable = true
		status.BlockedReason = account.reason
		if account.reason == "" {
			status.BlockedReason = "checkpoint_write_unconfirmed"
		} else {
			b := account.prior
			status.InFlight = int(b.InFlight)
			status.SpentCostMicros, status.ReservedCostMicros, status.EstimateExcessCostMicros = b.SpentCostMicros, b.ReservedCostMicros, b.ExcessCostMicros
			status.SpentTokens, status.SpentTurns = b.SpentTokens, b.SpentTurns
			status.ReservedTokens, status.ReservedTurns = b.ReservedTokens, b.ReservedTurns
			status.EstimateExcessTokens, status.EstimateExcessTurns, status.EstimateExceededRuns = b.ExcessTokens, b.ExcessTurns, b.ExcessRuns
		}
		return status
	}
	status.OverBudgetTokens = max(0, state.Spent.Tokens-state.Task.Tokens)
	status.OverBudgetTurns = max(0, state.Spent.Turns-state.Task.Turns)
	if state.Available.CostMicros != agent.Unlimited {
		status.AvailableCostMicros = &state.Available.CostMicros
		status.OverBudgetCostMicros = max(0, state.Spent.CostMicros-state.Task.CostMicros)
	}
	if state.Available.Tokens != agent.Unlimited {
		status.AvailableTokens = &state.Available.Tokens
	}
	if state.Available.Turns != agent.Unlimited {
		status.AvailableTurns = &state.Available.Turns
	}
	return status
}
