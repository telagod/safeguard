package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// Hierarchical run budgets (off by default). Levels: task -> intent (one worker
// run) -> planner round (counted inside the task). A child's effective budget is
// min(its own budget, the parent's remaining above the wrap-up reserve). When the
// task can no longer afford a worker, dispatch stops and the run settles through
// one forced wrap-up planner round (same pattern as the task-timeout endgame).
// Wall-clock stays in taskclock/endgame. Counting matches the llm_usage ledger:
// one turn per metered call (one row), tokens = input + output; norma's Usage
// already folds the cache buckets into InputTokens, so they are not added again.

// Unlimited is the cap of a dimension with no budget (env value 0 or unset).
const Unlimited int64 = math.MaxInt64

const (
	CostMicrosUnit               int64 = 1_000_000
	BudgetMarginMinCostMicros    int64 = 20_000
	BudgetMarginPercent                = 5      // wrap-up reserve = max(5% of the task budget, floor)
	BudgetMarginMinTokens              = 20_000 // token floor of the reserve
	BudgetMarginMinTurns               = 2      // turn floor of the reserve
	DefaultWorkerEstimateTokens        = 50_000 // one worker run, until a worker of this task finished
	DefaultWorkerEstimateTurns         = 10
	DefaultPlannerEstimateTokens       = 10_000 // one planner round, until a normal planner round finishes
	DefaultPlannerEstimateTurns        = 2
	BudgetWrapupMaxTurns               = 4 // upper bound on turns in a forced budget wrap-up planner round
)

// ErrTaskBudgetExhausted is returned by a planner provider when the task's
// lifetime spend has exceeded its configured budget plus wrap-up reserve.
var ErrTaskBudgetExhausted = errors.New("task run budget exhausted")

// Budget caps tokens, turns, and cost (in micro-units where 1,000,000 = 1.00);
// a dimension equal to Unlimited has no cap.
type Budget struct {
	Tokens     int64
	Turns      int64
	CostMicros int64
}

// Spend is what a level has consumed.
type Spend struct {
	Tokens     int64
	Turns      int64
	CostMicros int64
}

// NewBudget builds a token/turn budget from configured values: <=0 means Unlimited.
// CostMicros is set to Unlimited.
func NewBudget(tokens, turns int64) Budget { return NewBudgetWithCost(tokens, turns, 0) }

// NewBudgetWithCost builds a budget from configured values: <=0 means Unlimited.
func NewBudgetWithCost(tokens, turns, costMicros int64) Budget {
	return Budget{
		Tokens:     budgetCap(tokens),
		Turns:      budgetCap(turns),
		CostMicros: budgetCap(costMicros),
	}
}

func budgetCap(n int64) int64 {
	if n <= 0 {
		return Unlimited
	}
	return n
}

// EffectiveBudget is the hierarchical calculator: per dimension, a child never
// gets more than its parent has left.
func EffectiveBudget(own, parentRemaining Budget) Budget {
	return Budget{
		Tokens:     min(own.Tokens, parentRemaining.Tokens),
		Turns:      min(own.Turns, parentRemaining.Turns),
		CostMicros: min(own.CostMicros, parentRemaining.CostMicros),
	}
}

// Remaining is the budget left after s (never negative; Unlimited stays Unlimited).
func (b Budget) Remaining(s Spend) Budget {
	return Budget{
		Tokens:     left(b.Tokens, s.Tokens),
		Turns:      left(b.Turns, s.Turns),
		CostMicros: left(b.CostMicros, s.CostMicros),
	}
}

func left(capacity, spent int64) int64 {
	if capacity == Unlimited {
		return Unlimited
	}
	return max(capacity-spent, 0)
}

// WrapupMargin is the reserve kept for the forced wrap-up (0 when unlimited).
// For CostMicros, the reserve floor is clamped to at most half of a tiny task
// budget (and never above the budget itself) so small caps still leave room to run.
func WrapupMargin(task Budget) Budget {
	m := func(capacity, floor int64) int64 {
		if capacity == Unlimited {
			return 0
		}
		return max(capacity/100*BudgetMarginPercent+capacity%100*BudgetMarginPercent/100, floor)
	}
	return Budget{
		Tokens:     m(task.Tokens, BudgetMarginMinTokens),
		Turns:      m(task.Turns, BudgetMarginMinTurns),
		CostMicros: min(task.CostMicros/2, m(task.CostMicros, BudgetMarginMinCostMicros)),
	}
}

func addUsage(s Spend, u llm.Usage) Spend {
	tokens := s.Tokens
	for _, n := range []int64{int64(u.InputTokens), int64(u.OutputTokens)} {
		tokens += min(Unlimited-tokens, max(0, n))
	}
	return Spend{Tokens: tokens, Turns: s.Turns + min(Unlimited-s.Turns, int64(1)), CostMicros: s.CostMicros}
}

// parseCostMicros parses a positive decimal string (e.g. "5", "2.50", "0.05",
// "10.123456") into exact micro-units (1,000,000 = 1.00) using integer math.
// Empty, zero, negative, non-numeric, sub-micro (>6 non-zero fractional digits),
// or overflowing inputs return 0 (which maps to Unlimited).
func parseCostMicros(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	wholeStr, fracStr, hasDot := strings.Cut(s, ".")
	if hasDot && strings.Contains(fracStr, ".") {
		return 0
	}
	if wholeStr == "" && fracStr == "" {
		return 0
	}
	for i := 0; i < len(wholeStr); i++ {
		if wholeStr[i] < '0' || wholeStr[i] > '9' {
			return 0
		}
	}
	for i := 0; i < len(fracStr); i++ {
		if fracStr[i] < '0' || fracStr[i] > '9' {
			return 0
		}
	}
	fracStr = strings.TrimRight(fracStr, "0")
	if len(fracStr) > 6 {
		return 0
	}
	var whole int64
	if wholeStr != "" {
		if trimmed := strings.TrimLeft(wholeStr, "0"); trimmed != "" {
			v, err := strconv.ParseInt(trimmed, 10, 64)
			if err != nil {
				return 0
			}
			whole = v
		}
	}
	var frac int64
	if fracStr != "" {
		for len(fracStr) < 6 {
			fracStr += "0"
		}
		v, err := strconv.ParseInt(fracStr, 10, 64)
		if err != nil {
			return 0
		}
		frac = v
	}
	const maxWhole = (Unlimited - 1) / CostMicrosUnit
	if whole > maxWhole {
		return 0
	}
	scaled := whole * CostMicrosUnit
	if frac > (Unlimited-1)-scaled {
		return 0
	}
	total := scaled + frac
	if total <= 0 {
		return 0
	}
	return total
}

// FormatCostMicros formats micro-units (1,000,000 = 1.00) with at least two
// fractional digits and exact sub-cent digits when non-zero.
func FormatCostMicros(micros int64) string {
	sign := ""
	if micros < 0 {
		sign = "-"
		if micros == math.MinInt64 {
			return "-9223372036854.775808"
		}
		micros = -micros
	}
	whole := micros / CostMicrosUnit
	frac := micros % CostMicrosUnit
	fracStr := strings.TrimRight(fmt.Sprintf("%06d", frac), "0")
	if len(fracStr) < 2 {
		fracStr += strings.Repeat("0", 2-len(fracStr))
	}
	return fmt.Sprintf("%s%d.%s", sign, whole, fracStr)
}

// BudgetsFromEnv reads SAFEGUARD_TASK_BUDGET_{TOKENS,TURNS,COST} and
// SAFEGUARD_INTENT_BUDGET_{TOKENS,TURNS,COST} (with SAFEGUARD_TASK_BUDGET_USD and
// SAFEGUARD_INTENT_BUDGET_USD as fallback aliases when *_COST is unset).
// Unset, 0, or invalid = Unlimited.
func BudgetsFromEnv() (task, intent Budget) {
	env := func(k string) int64 {
		n, _ := strconv.ParseInt(strings.TrimSpace(os.Getenv(k)), 10, 64)
		return n
	}
	envCost := func(primary, alias string) int64 {
		v := strings.TrimSpace(os.Getenv(primary))
		if v == "" {
			v = strings.TrimSpace(os.Getenv(alias))
		}
		return parseCostMicros(v)
	}
	return NewBudgetWithCost(
			env("SAFEGUARD_TASK_BUDGET_TOKENS"),
			env("SAFEGUARD_TASK_BUDGET_TURNS"),
			envCost("SAFEGUARD_TASK_BUDGET_COST", "SAFEGUARD_TASK_BUDGET_USD"),
		),
		NewBudgetWithCost(
			env("SAFEGUARD_INTENT_BUDGET_TOKENS"),
			env("SAFEGUARD_INTENT_BUDGET_TURNS"),
			envCost("SAFEGUARD_INTENT_BUDGET_COST", "SAFEGUARD_INTENT_BUDGET_USD"),
		)
}

// ReservationStore checkpoints a hold before work starts and exchanges it for
// actual usage on completion. Implementations must serialize checkpoint writes.
type ReservationStore interface {
	Reserve(held Spend, final bool) error
	Settle(held, actual, excess, stored Spend) error
}

// ErrReservationInactive requires a confirmed no-op, such as a concurrent
// pause that won before the reservation. It must not mask a storage error.
var ErrReservationInactive = errors.New("task is no longer eligible for a budget reservation")

func sumSpend(a, b Spend) Spend {
	return Spend{
		Tokens:     a.Tokens + min(Unlimited-a.Tokens, b.Tokens),
		Turns:      a.Turns + min(Unlimited-a.Turns, b.Turns),
		CostMicros: a.CostMicros + min(Unlimited-a.CostMicros, b.CostMicros),
	}
}

// BudgetLedger meters one task. The checkpoint already includes historical
// usage imported at first admission. Moving averages are per process.
type BudgetLedger struct {
	task, intent              Budget
	mu                        sync.Mutex
	spent                     Spend // planner rounds + worker runs
	workerRuns                int64
	workerSpent               Spend
	plannerRuns               int64
	plannerSpent              Spend
	reserved                  Spend
	excess                    Spend
	excessRuns                int64
	store                     ReservationStore
	inFlight                  int
	unavailable, finalClaimed bool
	wrapup                    bool // the forced wrap-up has started
}

// BindStore initializes a new ledger before it is published to other callers.
func (l *BudgetLedger) BindStore(store ReservationStore, excess Spend, runs int64) {
	l.store, l.excess, l.excessRuns = store, excess, runs
}

// NewAccountingLedger continues recording an existing account when the
// operator disables the limits. No new cap or budget instruction is added.
func NewAccountingLedger() *BudgetLedger {
	return &BudgetLedger{task: NewBudget(0, 0), intent: NewBudget(0, 0)}
}

func (l *BudgetLedger) AccountingOnly() bool {
	return l.task == NewBudget(0, 0) && l.intent == NewBudget(0, 0)
}

// NewBudgetLedger returns nil when no budget is set: callers then change nothing.
func NewBudgetLedger(task, intent Budget) *BudgetLedger {
	if task == NewBudget(0, 0) && intent == NewBudget(0, 0) {
		return nil
	}
	return &BudgetLedger{task: task, intent: intent}
}

func (l *BudgetLedger) HasCostBudget() bool {
	return l != nil && (l.task.CostMicros != Unlimited || l.intent.CostMicros != Unlimited)
}

// RestoreSpend adds usage that was already recorded before this ledger existed.
// It only adds to the task total. Per-worker averages stay at the defaults
// until a worker finishes against this ledger, because llm_usage rows do not
// mark where one worker run ends and the next begins. A nil ledger (no budget
// configured) is a no-op.
func (l *BudgetLedger) RestoreSpend(spent Spend) {
	if l == nil || (spent == Spend{}) {
		return
	}
	l.mu.Lock()
	if spent.Tokens < 0 || spent.Turns < 0 || spent.CostMicros < 0 {
		l.unavailable = true
	} else {
		l.spent = sumSpend(l.spent, spent)
	}
	l.mu.Unlock()
}

// Record meters one task-level call (the planner's own rounds).
func (l *BudgetLedger) Record(u llm.Usage) { l.RecordWithCost(u, 0) }

func (l *BudgetLedger) RecordWithCost(u llm.Usage, costMicros int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.spent = sumSpend(addUsage(l.spent, u), Spend{CostMicros: max(0, costMicros)})
}

// BudgetState reports lifetime spend, outstanding reservations, remaining
// capacity after both, and the portion available above the shutdown reserve.
type BudgetState struct {
	Task, Remaining, Margin, Available, WrapupRemaining Budget
	Spent, Reserved, Estimate, PlannerEstimate          Spend
	Excess                                              Spend
	ExcessRuns                                          int64
	InFlight                                            int
	Unavailable                                         bool
	AtMargin, Dispatch, Plan, HardExhausted             bool
	CanAffordPlan                                       bool // balance only, never authority to dispatch
}

// MarkUnavailable records a failed restore. Callers may retry a fresh restore,
// but a zero-valued history must never be treated as a spending allowance.
func (l *BudgetLedger) MarkUnavailable() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.unavailable = true
}

func (l *BudgetLedger) State() BudgetState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stateLocked()
}

func (l *BudgetLedger) stateLocked() BudgetState {
	if l.unavailable {
		return BudgetState{Task: l.task, Unavailable: true, Spent: l.spent, Reserved: l.reserved,
			InFlight: l.inFlight, Excess: l.excess, ExcessRuns: l.excessRuns}
	}
	margin := WrapupMargin(l.task)
	rem := l.task.Remaining(l.spent).Remaining(l.reserved)
	available := rem.Remaining(Spend(margin))
	est := Spend{Tokens: DefaultWorkerEstimateTokens, Turns: DefaultWorkerEstimateTurns}
	if l.workerRuns > 0 {
		est = Spend{Tokens: max(1, l.workerSpent.Tokens/l.workerRuns), Turns: max(1, l.workerSpent.Turns/l.workerRuns), CostMicros: l.workerSpent.CostMicros / l.workerRuns}
	}
	est = Spend(EffectiveBudget(Budget(est), l.intent))
	planner := Spend{Tokens: DefaultPlannerEstimateTokens, Turns: DefaultPlannerEstimateTurns}
	if l.plannerRuns > 0 {
		planner = Spend{Tokens: max(1, l.plannerSpent.Tokens/l.plannerRuns), Turns: max(1, l.plannerSpent.Turns/l.plannerRuns), CostMicros: l.plannerSpent.CostMicros / l.plannerRuns}
	}
	// A cold meter has no cost estimate yet. It still needs a positive balance.
	fitsWorker := available.Tokens >= est.Tokens && available.Turns >= est.Turns &&
		available.CostMicros > 0 && available.CostMicros >= est.CostMicros
	extra := available.Remaining(est)
	fitsPlan := fitsWorker && extra.Tokens >= planner.Tokens && extra.Turns >= planner.Turns && extra.CostMicros >= planner.CostMicros
	hard := (l.task.Tokens != Unlimited && l.spent.Tokens >= l.task.Tokens && l.spent.Tokens-l.task.Tokens >= margin.Tokens) ||
		(l.task.Turns != Unlimited && l.spent.Turns >= l.task.Turns && l.spent.Turns-l.task.Turns >= margin.Turns) ||
		(l.task.CostMicros != Unlimited && l.spent.CostMicros >= l.task.CostMicros && l.spent.CostMicros-l.task.CostMicros >= margin.CostMicros)
	return BudgetState{Task: l.task, Remaining: rem, Margin: margin, Available: available,
		WrapupRemaining: EffectiveBudget(margin, rem), Spent: l.spent, Reserved: l.reserved, InFlight: l.inFlight,
		Excess: l.excess, ExcessRuns: l.excessRuns,
		Estimate: est, PlannerEstimate: planner, Dispatch: !l.wrapup && fitsWorker, Plan: !l.wrapup && fitsPlan,
		CanAffordPlan: fitsPlan,
		AtMargin:      available.Tokens == 0 || available.Turns == 0 || available.CostMicros == 0, HardExhausted: hard}
}

// Each meter owns only its reservation. Real usage replaces the reserved
// estimate as it arrives. Finish releases the unused portion exactly once.
type budgetReservation struct {
	l                          *BudgetLedger
	held, spent, stored        Spend
	original, estimate, excess Spend
	persisted                  bool
	finished                   bool
}

func (l *BudgetLedger) reserveLocked(estimate Spend) budgetReservation {
	full := estimate
	if l.task.Tokens == Unlimited {
		estimate.Tokens = 0
	}
	if l.task.Turns == Unlimited {
		estimate.Turns = 0
	}
	if l.task.CostMicros == Unlimited {
		estimate.CostMicros = 0
	}
	l.reserved.CostMicros += estimate.CostMicros
	l.reserved.Tokens += estimate.Tokens
	l.reserved.Turns += estimate.Turns
	l.inFlight++
	return budgetReservation{l: l, held: estimate, original: estimate, estimate: full}
}

// Persist runs exactly once at admission, before sharing the meter. No I/O
// occurs under the ledger mutex. A lost acknowledgement is not a refund.
func (r *budgetReservation) persist(final bool) error {
	if r.l.store == nil {
		return nil
	}
	if err := r.l.store.Reserve(r.original, final); err != nil {
		if !errors.Is(err, ErrReservationInactive) {
			r.l.MarkUnavailable()
		}
		return err
	}
	r.persisted = true
	return nil
}

func (r *budgetReservation) RecordWithCost(u llm.Usage, costMicros int64) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	r.chargeLocked(addUsage(Spend{CostMicros: max(costMicros, 0)}, u))
}

func (r *budgetReservation) chargeLocked(usage Spend) {
	r.l.spent = sumSpend(r.l.spent, usage)
	if r.finished {
		return
	}
	r.spent = sumSpend(r.spent, usage)
	// Count the amount beyond the estimate once, even across many retries.
	// A zero estimate denotes an unmetered dimension of a final round.
	var next Spend
	if r.estimate.Tokens > 0 {
		next.Tokens = max(0, r.spent.Tokens-r.estimate.Tokens)
	}
	if r.estimate.Turns > 0 {
		next.Turns = max(0, r.spent.Turns-r.estimate.Turns)
	}
	if r.estimate.CostMicros > 0 {
		next.CostMicros = max(0, r.spent.CostMicros-r.estimate.CostMicros)
	}
	if next != r.excess {
		if r.excess == (Spend{}) && r.l.excessRuns < Unlimited {
			r.l.excessRuns++
		}
		r.l.excess = sumSpend(r.l.excess, Spend{next.Tokens - r.excess.Tokens, next.Turns - r.excess.Turns, next.CostMicros - r.excess.CostMicros})
		r.excess = next
	}
	r.releaseLocked(Spend(EffectiveBudget(Budget(usage), Budget(r.held))))
}

func (r *budgetReservation) releaseLocked(part Spend) {
	r.held.CostMicros -= part.CostMicros
	r.l.reserved.CostMicros -= part.CostMicros
	r.held.Tokens -= part.Tokens
	r.held.Turns -= part.Turns
	r.l.reserved.Tokens -= part.Tokens
	r.l.reserved.Turns -= part.Turns
}

// RecordStored records a committed detail receipt, not additional usage.
func (r *budgetReservation) RecordStored(u llm.Usage) {
	r.RecordStoredWithCost(u, 0)
}

func (r *budgetReservation) RecordStoredWithCost(u llm.Usage, costMicros int64) {
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	if !r.finished {
		r.stored = sumSpend(addUsage(r.stored, u), Spend{CostMicros: max(0, costMicros)})
	}
}

// Preserve the reservation until the database acknowledges settlement. A
// failed write blocks new work and retains the hold for operator review.
func (r *budgetReservation) finish(worker, final bool) {
	l := r.l
	l.mu.Lock()
	if r.finished {
		l.mu.Unlock()
		return
	}
	r.finished = true
	if r.persisted {
		l.mu.Unlock()
		if err := l.store.Settle(r.original, r.spent, r.excess, r.stored); err != nil {
			l.MarkUnavailable()
			return
		}
		l.mu.Lock()
	}
	defer l.mu.Unlock()
	r.releaseLocked(r.held)
	l.inFlight--
	if r.spent.Turns == 0 || final {
		return
	}
	if worker {
		l.workerRuns++
		l.workerSpent = sumSpend(l.workerSpent, r.spent)
	} else {
		l.plannerRuns++
		l.plannerSpent = sumSpend(l.plannerSpent, r.spent)
	}
}

// Balance available to this meter, excluding every other outstanding hold.
func (r *budgetReservation) remainingLocked() Budget {
	if r.finished || r.l.unavailable {
		return Budget{}
	}
	others := Spend{r.l.reserved.Tokens - r.held.Tokens, r.l.reserved.Turns - r.held.Turns, r.l.reserved.CostMicros - r.held.CostMicros}
	return r.l.task.Remaining(r.l.spent).Remaining(others)
}

// BeginWrapup marks the forced wrap-up; true only for the first caller, so the
// wrap-up runs exactly once. Running workers see an exhausted budget from here on.
func (l *BudgetLedger) BeginWrapup() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.wrapup || l.unavailable {
		return false
	}
	l.wrapup = true
	return true
}

// BeginBudgetSettlement shares the reservation lock so a worker admitted
// after State() cannot be interrupted by an outdated decision.
func (l *BudgetLedger) BeginBudgetSettlement() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.stateLocked()
	if l.wrapup || st.Unavailable || st.Plan || (st.InFlight > 0 && !st.HardExhausted) {
		return false
	}
	l.wrapup = true
	return true
}

// Line is the one-line remaining budget shown to the planner and logged.
func (s BudgetState) Line() string {
	of := func(rem, capacity int64) string {
		if capacity == Unlimited {
			return "unlimited"
		}
		return fmt.Sprintf("%d of %d", rem, capacity)
	}
	if s.Unavailable {
		return "[Task budget] usage history unavailable, dispatch blocked"
	}
	line := fmt.Sprintf("[Task budget] remaining: tokens %s, turns %s (wrap-up reserve: %d tokens, %d turns, spent: %d tokens / %d turns, outstanding reservations: %d tokens / %d turns)",
		of(s.Remaining.Tokens, s.Task.Tokens), of(s.Remaining.Turns, s.Task.Turns), s.Margin.Tokens, s.Margin.Turns, s.Spent.Tokens, s.Spent.Turns, s.Reserved.Tokens, s.Reserved.Turns)
	if s.Task.CostMicros != Unlimited {
		line += fmt.Sprintf(", cost %s/%s (remaining %s, reserved %s, wrap-up %s)", FormatCostMicros(s.Spent.CostMicros), FormatCostMicros(s.Task.CostMicros), FormatCostMicros(s.Remaining.CostMicros), FormatCostMicros(s.Reserved.CostMicros), FormatCostMicros(s.Margin.CostMicros))
	}
	return line
}

// IntentMeter is admitted and reserved atomically with all other task meters.
type IntentMeter struct{ budgetReservation }

func (m *IntentMeter) Persist() error { return m.persist(false) }

// StartIntent returns nil on refusal. An unclaimed reservation must Finish
// too, to release capacity without adding a zero-cost sample to the estimate.
func (l *BudgetLedger) StartIntent() *IntentMeter {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.stateLocked()
	if !state.Dispatch {
		return nil
	}
	return &IntentMeter{l.reserveLocked(state.Estimate)}
}

func (m *IntentMeter) Record(u llm.Usage) {
	if m != nil {
		m.RecordWithCost(u, 0)
	}
}

func (m *IntentMeter) Remaining() Budget {
	if m == nil {
		return Budget{}
	}
	l := m.l
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.wrapup {
		return Budget{}
	}
	parent := m.remainingLocked().Remaining(Spend(WrapupMargin(l.task)))
	return EffectiveBudget(l.intent.Remaining(m.spent), parent)
}

func (m *IntentMeter) Exhausted() bool {
	r := m.Remaining()
	return r.Tokens == 0 || r.Turns == 0 || r.CostMicros == 0
}

func (m *IntentMeter) Finish() {
	if m == nil {
		return
	}
	m.finish(true, false)
}

type PlannerMeter struct {
	budgetReservation
	wrapup bool
}

func (m *PlannerMeter) Persist() error { return m.persist(m.wrapup) }

// StartPlannerRound rejects normal rounds whose cost would encroach on the
// dedicated reserve. A final round can draw that reserve at most once.
func (l *BudgetLedger) StartPlannerRound(wrapup bool) *PlannerMeter {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.stateLocked()
	estimate := state.PlannerEstimate
	if wrapup {
		if state.Unavailable || state.HardExhausted || l.finalClaimed || state.Remaining.Tokens == 0 || state.Remaining.Turns == 0 || state.Remaining.CostMicros == 0 {
			return nil
		}
		estimate = Spend(state.WrapupRemaining)
		l.wrapup, l.finalClaimed = true, true
	} else if !state.Plan {
		return nil
	}
	return &PlannerMeter{budgetReservation: l.reserveLocked(estimate), wrapup: wrapup}
}

func (m *PlannerMeter) Record(u llm.Usage) {
	if m != nil && m.l != nil {
		m.RecordWithCost(u, 0)
	}
}

func (m *PlannerMeter) Remaining() Budget {
	if m == nil || m.l == nil {
		return Budget{}
	}
	l := m.l
	l.mu.Lock()
	defer l.mu.Unlock()
	rem := m.remainingLocked()
	if m.wrapup {
		if l.task.Tokens != Unlimited {
			rem.Tokens = min(rem.Tokens, m.held.Tokens)
		}
		if l.task.Turns != Unlimited {
			rem.Turns = min(rem.Turns, m.held.Turns)
		}
		if l.task.CostMicros != Unlimited {
			rem.CostMicros = min(rem.CostMicros, m.held.CostMicros)
		}
		return rem
	}
	if l.wrapup {
		return Budget{}
	}
	return rem.Remaining(Spend(WrapupMargin(l.task)))
}

func (m *PlannerMeter) Exhausted() bool {
	r := m.Remaining()
	return r.Tokens == 0 || r.Turns == 0 || r.CostMicros == 0
}

func (m *PlannerMeter) HardExhausted() bool {
	if m == nil || m.l == nil {
		return false
	}
	state := m.l.State()
	return state.HardExhausted || state.Unavailable
}

func (m *PlannerMeter) Finish() {
	if m == nil || m.l == nil {
		return
	}
	m.finish(false, m.wrapup)
}

// BudgetWrapupBlocks reports whether a worker tool is refused once its budget is
// exhausted: all but the write-back tools, so the run records facts and stops.
func BudgetWrapupBlocks(tool string) bool {
	return tool != "record_fact" && tool != "insert_assets" && tool != "report_finding" && tool != "update_finding_report" && tool != "record_coverage"
}

// PlannerWrapupBlocks reports whether a tool is forbidden during a forced budget
// wrap-up planner round: no new intents, no goal/constraint mutations (which
// could revive the task), no scope changes, and no active probing or editing.
func PlannerWrapupBlocks(tool string) bool {
	switch tool {
	case "add_intent", "set_goals", "set_constraints",
		"add_task_scope", "add_company_scope",
		"Bash", "WebFetch", "web_search",
		"Write", "Edit", "MultiEdit",
		"shell_open", "shell_exec", "shell_write", "shell_read", "shell_close":
		return true
	default:
		return false
	}
}

// PlannerBudgetExhaustedBlocks reports whether a planner tool is refused once
// the round's budget is exhausted: only final goal judgment and finding
// write-back remain allowed.
func PlannerBudgetExhaustedBlocks(tool string) bool {
	return tool != "prove_goal" && tool != "goal_met" && tool != "report_finding" && tool != "update_finding_report"
}

// WorkerBudgetWrapup is returned in place of a refused tool call.
const WorkerBudgetWrapup = "[Budget reached] This intent's token/turn budget is used up; the tool call was not executed. Do not run any more commands or probes. Write back what you identified but have not persisted yet (insert_assets, record_fact, report_finding), then, in a single standalone sentence of plain text, summarize what you did and your key conclusions."

// PlannerBudgetWrapup is returned in place of a refused planner tool call when
// the task budget is exhausted or the forced wrap-up round forbids the tool.
const PlannerBudgetWrapup = "[Budget reached] This task's token/turn budget is used up; the tool call was not executed. Do not dispatch new intents, add goals, or run probes. Only call prove_goal or report_finding/update_finding_report if already proven by existing evidence, then finish with a single standalone sentence summarizing where the task stands."

const plannerBudgetWrapup = "**The task's token/turn budget is exhausted and the task is about to end** (a normal end, not an error). Based on the current facts and findings, make the final goal judgment: call prove_goal for goals proven met by evidence. **Do not generate any new intents** (they will not be executed). Then, in a single standalone sentence of plain text, summarize where the task stands."

// BudgetRound carries one planner round's budget on ctx (zero = no budget).
type BudgetRound struct {
	Line   string        // one-line remaining budget for the planner context
	WrapUp bool          // the forced wrap-up round
	Meter  *PlannerMeter // live per-round meter (nil when no budget is configured)
}

type budgetRoundKey struct{}
type intentMeterKey struct{}

// WithBudgetRound attaches a planner round's budget to ctx.
func WithBudgetRound(ctx context.Context, r BudgetRound) context.Context {
	return context.WithValue(ctx, budgetRoundKey{}, r)
}

func budgetRoundFrom(ctx context.Context) BudgetRound {
	r, _ := ctx.Value(budgetRoundKey{}).(BudgetRound)
	return r
}

// WithIntentMeter attaches a worker run's meter to ctx (turn clamp).
func WithIntentMeter(ctx context.Context, m *IntentMeter) context.Context {
	return context.WithValue(ctx, intentMeterKey{}, m)
}

// IntentBudgetMeter preserves an existing reservation when the engine derives
// a new execution context from the task cancellation tree.
func IntentBudgetMeter(ctx context.Context) *IntentMeter {
	m, _ := ctx.Value(intentMeterKey{}).(*IntentMeter)
	return m
}

type admissionCheckKey struct{}

// WithAdmissionCheck adds a live ownership check for the task's provider
// attempts, including retries made after a worker was initially admitted.
func WithAdmissionCheck(ctx context.Context, check func() bool) context.Context {
	return context.WithValue(ctx, admissionCheckKey{}, check)
}

// BudgetAllowsCall rechecks both physical attempts and retries before dispatch.
func BudgetAllowsCall(ctx context.Context) bool {
	if m := IntentBudgetMeter(ctx); m != nil && m.Exhausted() {
		return false
	}
	if m := budgetRoundFrom(ctx).Meter; m != nil && (m.Exhausted() || m.HardExhausted()) {
		return false
	}
	if check, ok := ctx.Value(admissionCheckKey{}).(func() bool); ok && !check() {
		return false
	}
	return true
}

// plannerBudgetBlock is the code-owned budget text appended to the planner's
// situational block (same pattern as the endgame words); empty without a budget.
func plannerBudgetBlock(ctx context.Context) string {
	r := budgetRoundFrom(ctx)
	s := ""
	if r.Line != "" {
		s += "\n\n" + r.Line
	}
	if r.WrapUp {
		s += "\n\n[Task budget wrap-up (special instruction for this round, overriding the normal planning flow above)]: " + plannerBudgetWrapup
	}
	return s
}

// plannerBudgetHooks enforces planner round budget rules in PreToolUse.
type plannerBudgetHooks struct {
	inner  harness.HookRunner
	meter  *PlannerMeter
	wrapup bool
}

func wrapPlannerBudgetHooks(hooks harness.HookRunner, r BudgetRound) harness.HookRunner {
	if r.Meter == nil && !r.WrapUp {
		return hooks
	}
	return plannerBudgetHooks{inner: hooks, meter: r.Meter, wrapup: r.WrapUp}
}

func (h plannerBudgetHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	if h.wrapup && PlannerWrapupBlocks(name) {
		return true, PlannerBudgetWrapup, nil
	}
	if h.meter != nil && PlannerBudgetExhaustedBlocks(name) && h.meter.Exhausted() {
		return true, PlannerBudgetWrapup, nil
	}
	if h.inner != nil {
		return h.inner.PreToolUse(ctx, name, input)
	}
	return false, "", nil
}

func (h plannerBudgetHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
}

func (h plannerBudgetHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	if h.inner != nil {
		return h.inner.Stop(ctx, messages)
	}
	return false, nil, ""
}

// turnCap is the planner's MaxTurns for this round: its own, clamped by the
// round's remaining turn budget (and tightly bounded on forced budget wrap-up).
func (p *Planner) turnCap(ctx context.Context) int {
	r := budgetRoundFrom(ctx)
	if r.Meter == nil {
		if r.WrapUp && (p.maxTurns <= 0 || BudgetWrapupMaxTurns < p.maxTurns) {
			return BudgetWrapupMaxTurns
		}
		return p.maxTurns
	}
	rem := r.Meter.Remaining()
	capTurns := rem.Turns
	if r.WrapUp {
		if capTurns == Unlimited {
			capTurns = BudgetWrapupMaxTurns
		} else {
			capTurns = min(capTurns, BudgetWrapupMaxTurns)
		}
		if rem.Tokens == 0 || rem.CostMicros == 0 {
			capTurns = min(capTurns, BudgetMarginMinTurns)
		}
	}
	if capTurns == Unlimited {
		return p.maxTurns
	}
	if c := int(max(capTurns, 1)); p.maxTurns <= 0 || c < p.maxTurns {
		return c
	}
	return p.maxTurns
}

// turnCap is the worker's MaxTurns for this run: its own, clamped by the
// intent's effective remaining turns (never 0, which harness reads as unlimited).
func (w *Worker) turnCap(ctx context.Context) int {
	m, _ := ctx.Value(intentMeterKey{}).(*IntentMeter)
	if m == nil {
		return w.maxTurns
	}
	rem := m.Remaining().Turns
	if rem == Unlimited {
		return w.maxTurns
	}
	if c := int(max(rem, 1)); w.maxTurns <= 0 || c < w.maxTurns {
		return c
	}
	return w.maxTurns
}
