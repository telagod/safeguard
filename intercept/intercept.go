// Package intercept implements the user-configurable tool-call interception layer.
// Rules are loaded from the database, cached in memory, and evaluated in priority
// order (highest first) on every PreToolUse event. Three actions are supported:
//
//   - allow: immediately permits the call, skipping lower-priority rules.
//   - deny:  blocks the call and returns a message to the model.
//   - ask:   blocks the call, creates an intercept_pending record, writes an
//     activity to the active conversation, then waits for the user to approve or
//     deny via the /api/intercept/pending/{id}/decide endpoint.
//
// The timeout behaviour is configurable at runtime via SetTimeoutConfig.
package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/config"
	"github.com/telagod/safeguard/db"
	shsyntax "mvdan.cc/sh/v3/syntax"
)

// ctxKey is the unexported context key type to avoid collisions.
type ctxKey int

// ConvIDKey stores the active conversation ID in a context.Context so the
// interceptor can associate "ask" pending records with the right conversation.
const ConvIDKey ctxKey = 0

// WithConvID returns a child context carrying convID.
func WithConvID(ctx context.Context, convID int64) context.Context {
	return context.WithValue(ctx, ConvIDKey, convID)
}

// ConvIDFromContext extracts the conversation ID (0 if absent).
func ConvIDFromContext(ctx context.Context) int64 {
	v, _ := ctx.Value(ConvIDKey).(int64)
	return v
}

// taskCtxKey is a separate unexported key type for task context values.
type taskCtxKey int

const (
	taskInfoCtxKey taskCtxKey = 1
	taskEmitCtxKey taskCtxKey = 2
)

type taskCtxInfo struct{ taskID, agentName string }

// WithTaskContext injects task metadata and an emit function into ctx so that
// HandleAsk can tag pending records and write intercept_request activities to
// the task's exploration stream (making them appear inline in session transcripts).
func WithTaskContext(ctx context.Context, taskID, agentName string, emit func(db.Activity)) context.Context {
	ctx = context.WithValue(ctx, taskInfoCtxKey, taskCtxInfo{taskID, agentName})
	// Rebinding a task without an emitter must not inherit the previous task's sink.
	return context.WithValue(ctx, taskEmitCtxKey, emit)
}

// TaskActivityEmitter returns the runtime's sink only when both independently
// attached task scopes name the same task and neither is a conversation.
func TaskActivityEmitter(ctx context.Context) func(db.Activity) {
	id, _ := taskInfoFromCtx(ctx)
	scope, ok := TargetScopeFromContext(ctx)
	n, err := strconv.ParseInt(id, 10, 64)
	if !ok || err != nil || n <= 0 || strconv.FormatInt(n, 10) != id || id != scope.TaskID ||
		scope.ConversationID != 0 || ConvIDFromContext(ctx) != 0 {
		return nil
	}
	return taskEmitFromCtx(ctx)
}

func taskInfoFromCtx(ctx context.Context) (taskID, agentName string) {
	if v, ok := ctx.Value(taskInfoCtxKey).(taskCtxInfo); ok {
		return v.taskID, v.agentName
	}
	return "", ""
}

func taskEmitFromCtx(ctx context.Context) func(db.Activity) {
	f, _ := ctx.Value(taskEmitCtxKey).(func(db.Activity))
	return f
}

// targetScopeCtxKey is a separate unexported key type for the target-gate scope.
type targetScopeCtxKey struct{}

// DefaultTargetWaitBound is how long a gated tool call may wait for a human
// decision on an unpinned destination before it fails with the request left open.
const DefaultTargetWaitBound = 300 * time.Second

// TargetScope is what an approval for an asset destination is bound to: one task
// (TaskID) or one conversation (ConversationID), never both. Enabled reports the
// scope's opt-in flag and is read on every gated call; nil means the gate is off.
// WaitBound caps the wait for a human decision; 0 means never wait.
// Interceptor is the one that owns the gate of this session, so that code
// holding only a context (an HTTP redirect callback) can reach it.
type TargetScope struct {
	TaskID         string
	ConversationID int64
	Enabled        func() bool
	WaitBound      time.Duration
	Interceptor    *Interceptor

	AssessmentIdentity config.AssessmentIdentity // operator-configured identity of this task only
}

// WithTargetScope returns a child context carrying the target-gate scope of the
// session that runs on it.
func WithTargetScope(ctx context.Context, s TargetScope) context.Context {
	return context.WithValue(ctx, targetScopeCtxKey{}, s)
}

// TargetScopeFromContext extracts the target-gate scope (ok is false if absent).
func TargetScopeFromContext(ctx context.Context) (s TargetScope, ok bool) {
	s, ok = ctx.Value(targetScopeCtxKey{}).(TargetScope)
	return s, ok
}

// compiledRule is an InterceptRule with the regex pre-compiled (nil for string rules)
// and the argv tokens pre-parsed (nil for non-argv rules). bad marks a deny or
// ask rule whose pattern does not compile: it matches every call, as a deny.
type compiledRule struct {
	db.InterceptRule
	re           *regexp.Regexp
	reNeedles    []string // sound necessary lowercase-ASCII disjunction: if non-empty, a match must contain at least one needle
	argv         []string
	bad          bool
	allowOK      bool
	configDigest string
}

// extractRegexNeedles derives a sound necessary condition from a Perl regex:
// if it returns a non-empty slice of lowercase ASCII strings, then any string
// matched by the regex is guaranteed to contain at least one of those needles
// when ASCII-lowercased. Returning nil means "unconstrained" (always run re).
//
// Soundness proof by structural induction on syntax.Regexp:
//   - OpLiteral (pure ASCII, no non-ASCII fold endpoints like 'k'/'s' under FoldCase):
//     every match must contain strings.ToLower(lit) (for FoldCase, only literals
//     whose runes cannot fold from non-ASCII are used, or we check ASCII-only
//     needles after full strings.ToLower). Since Go's strings.ToLower maps
//     Kelvin 'K'→'k' and long-s 'ſ'→'ſ' (wait: 'ſ' does NOT map to 's' under
//     strings.ToLower!), under FoldCase we skip literals containing 's' or 'k'
//     only if non-ASCII exists; even simpler, matchState only applies the
//     prefilter when the subject is pure ASCII (<0x80), where Unicode folding
//     cannot match any non-ASCII rune!
//   - OpCapture / OpPlus / OpRepeat(Min>=1): necessary condition of child holds.
//   - OpConcat: every child must match, so the most selective child's necessary
//     condition (fewest needles, breaking ties by longest min-needle) holds.
//   - OpAlternate: one branch must match, so the union of all branches' needle
//     sets holds (if every branch is constrained and total <= maxNeedles).
//   - All other ops return nil (unconstrained).
func extractRegexNeedles(pattern string) []string {
	ast, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil
	}
	return regexASTNeedles(ast.Simplify())
}

const maxPrefilterNeedles = 12

func regexASTNeedles(re *syntax.Regexp) []string {
	if re == nil {
		return nil
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return nil
		}
		buf := make([]byte, 0, len(re.Rune))
		for _, r := range re.Rune {
			if r >= 0x80 {
				return nil
			}
			c := byte(r)
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			buf = append(buf, c)
		}
		return []string{string(buf)}
	case syntax.OpCapture, syntax.OpPlus:
		if len(re.Sub) == 1 {
			return regexASTNeedles(re.Sub[0])
		}
	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return regexASTNeedles(re.Sub[0])
		}
	case syntax.OpConcat:
		var best []string
		bestScore := -1
		for _, sub := range re.Sub {
			ns := regexASTNeedles(sub)
			if len(ns) == 0 {
				continue
			}
			minLen := len(ns[0])
			for _, n := range ns[1:] {
				if len(n) < minLen {
					minLen = len(n)
				}
			}
			// Prefer single-needle filters first, then longer minimum needle length.
			score := minLen*100 - len(ns)*20
			if best == nil || score > bestScore {
				best = ns
				bestScore = score
			}
		}
		return best
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return nil
		}
		var union []string
		for _, sub := range re.Sub {
			ns := regexASTNeedles(sub)
			if len(ns) == 0 {
				return nil
			}
			for _, n := range ns {
				if !slices.Contains(union, n) {
					union = append(union, n)
					if len(union) > maxPrefilterNeedles {
						return nil
					}
				}
			}
		}
		return union
	}
	return nil
}

func asciiLower(s string) (lower string, isASCII bool) {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			return "", false
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return s, true
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b), true
}

func needlesMayMatch(lower string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func ruleConfigDigest(r db.InterceptRule) string {
	configJSON, _ := json.Marshal(r)
	return digestInput(configJSON)
}

// compileRule prepares a rule for matching. ok is false for a rule whose
// pattern does not compile; see loadLocked for what happens to it.
func compileRule(r db.InterceptRule) (compiledRule, bool) {
	cr := compiledRule{
		InterceptRule: r,
		configDigest:  ruleConfigDigest(r),
	}
	switch r.MatchType {
	case "regex":
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return cr, false
		}
		cr.re = re
		cr.reNeedles = extractRegexNeedles(r.Pattern)
	case "argv":
		tokens, err := ParseArgvPattern(r.Pattern)
		if err != nil {
			return cr, false
		}
		cr.argv = tokens
		cr.allowOK = r.Action == "allow" && CheckArgvAllow(tokens) == nil
	}
	return cr, true
}

// pendingManager tracks in-flight approval requests via per-waiter channels. A
// classic ask has one waiter; a destination request can have several (every call
// that names the same host waits on the same row).
type pendingManager struct {
	mu sync.Mutex
	ch map[int64][]chan bool
}

func newPendingManager() *pendingManager { return &pendingManager{ch: map[int64][]chan bool{}} }

// add registers one more waiter for id and returns its channel.
func (p *pendingManager) add(id int64) chan bool {
	ch := make(chan bool, 1)
	p.mu.Lock()
	p.ch[id] = append(p.ch[id], ch)
	p.mu.Unlock()
	return ch
}

// resolve wakes every waiter of id with the decision.
func (p *pendingManager) resolve(id int64, allowed bool) {
	p.mu.Lock()
	waiters := p.ch[id]
	delete(p.ch, id)
	p.mu.Unlock()
	for _, ch := range waiters {
		ch <- allowed
	}
}

// remove takes one waiter's channel out; the other waiters of id stay.
func (p *pendingManager) remove(id int64, ch chan bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	waiters := p.ch[id]
	for n, w := range waiters {
		if w == ch {
			waiters = append(waiters[:n:n], waiters[n+1:]...)
			break
		}
	}
	if len(waiters) == 0 {
		delete(p.ch, id)
		return
	}
	p.ch[id] = waiters
}

// Reviewer runs the LLM fallback judge for one tool call and returns its verdict
// as a Decision (Action ∈ allow|ask|deny; empty Action means the reply could not
// be parsed). It is injected by the server layer so the intercept package stays
// free of any llm dependency. profileID == 0 means "use the active/default profile".
type Reviewer func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error)

// Completer runs one model completion for the closed-question judge and returns
// the raw reply text and the profile it used. The reply is parsed and decided
// here, in code; the server layer only carries the text.
type Completer func(ctx context.Context, profileID int64, system, user string) (text string, usedProfileID int64, err error)

// Interceptor loads intercept rules from the database and evaluates them on
// tool calls. It is safe for concurrent use.
type Interceptor struct {
	db           *db.DB
	mu           sync.RWMutex
	cached       []compiledRule  // sorted by priority DESC; nil means not loaded yet
	enabledTools map[string]bool // nil means not loaded yet
	loadFailed   bool            // the last load failed; its error has been logged
	pending      *pendingManager
	reviewer     Reviewer  // nil = freeform LLM fallback judge not wired
	completer    Completer // nil = closed-question judge not wired
	// upstreamProxy reports whether destination traffic leaves through an upstream
	// egress proxy (nil = no). Injected by the server layer.
	upstreamProxy func() bool
	// toolProxy reports whether one tool's own configuration routes its traffic
	// through a proxy (nil = no). Injected by the server layer.
	toolProxy func(string) bool
	// derivedExempt lists the endpoints of the platform's own services (nil =
	// none). Injected by the server layer. See SetDerivedExemptions.
	derivedExempt      func() []string
	taskProxyEndpoints func(int64) []string
	// targets is what the target gate reads and writes; resolve resolves the
	// names it checks. firstUse holds the exemptions and pin versions whose first
	// use this process has logged.
	targets              targetStore
	resolve              *resolveCache
	firstUse             sync.Map
	judgeCache           *judgeAllowCache
	judgeGeneration      uint64
	publicEgressOverride func() bool
	// dial is the base dialer of PinnedDialer: every connection it lets through
	// is opened here. See SetBaseDialer.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func judgeConfigDigest(cfg JudgeConfig) string {
	// Closed mode uses a fixed questionnaire with the operator policy as
	// data. Its audit must identify the questionnaire actually used.
	var raw []byte
	if cfg.Mode == JudgeModeFreeform {
		cfg.Prompt = EffectiveJudgePrompt(cfg.Prompt)
		raw, _ = json.Marshal(cfg)
	} else {
		raw, _ = json.Marshal(struct {
			JudgeConfig
			Questionnaire string
		}{cfg, ClosedJudgePrompt})
	}
	return digestInput(raw)
}

// SetUpstreamProxyCheck installs the function that reports whether an upstream
// egress proxy is configured. Behind one the proxy chooses the address it
// connects to, so a tool call checked while it is set uses its pins by name
// only. A connection PinnedDialer opens itself is never name-only.
func (i *Interceptor) SetUpstreamProxyCheck(f func() bool) {
	i.mu.Lock()
	i.upstreamProxy = f
	i.mu.Unlock()
}

// SetToolProxyCheck installs the function that reports whether a tool sends its
// own traffic through a proxy. The proxy then chooses the address it connects
// to, so the check of that call uses its pins by name only (a connection
// PinnedDialer opens itself never is). Passing nil disables it.
func (i *Interceptor) SetToolProxyCheck(f func(string) bool) {
	i.mu.Lock()
	i.toolProxy = f
	i.mu.Unlock()
}

// SetReviewer installs the LLM fallback judge callback. Passing nil disables it.
func (i *Interceptor) SetReviewer(r Reviewer) {
	i.mu.Lock()
	i.reviewer = r
	i.invalidateJudgeCacheLocked()
	i.mu.Unlock()
}

// SetCompleter installs the closed-question judge callback. Passing nil disables it.
func (i *Interceptor) SetCompleter(c Completer) {
	i.mu.Lock()
	i.completer = c
	i.invalidateJudgeCacheLocked()
	i.mu.Unlock()
}

// defaultEnabledTools is the hard-coded set of tools that enter the intercept
// rule system when no intercept_enabled_tools setting has been saved.
var defaultEnabledTools = []string{
	"Bash", "WebFetch", "web_search",
	"shell_open", "shell_send",
	"Write", "Edit", "MultiEdit",
	// ExecuteExtraTool dispatches MCP and deferred tools, and Monitor starts a
	// background command; both execute third-party or shell commands, so they
	// belong in the default gate with the rest.
	"ExecuteExtraTool", "Monitor",
}

// New creates an Interceptor backed by d. The rule cache is lazy-loaded on
// first use.
func New(d *db.DB) *Interceptor {
	return &Interceptor{db: d, pending: newPendingManager(), judgeCache: &judgeAllowCache{},
		targets: dbTargetStore{d}, resolve: newResolveCache(systemResolver{}), dial: baseDial}
}

// Invalidate clears the in-memory rule cache and the enabled-tools cache.
// The next call to Match or IsToolEnabled will reload from the database.
// Call this after any CRUD operation on rules or tool config.
func (i *Interceptor) Invalidate() {
	i.mu.Lock()
	i.cached = nil
	i.enabledTools = nil
	i.invalidateJudgeCacheLocked()
	i.mu.Unlock()
}

// loadLocked reads the rules and the enabled-tools setting. It installs both or,
// when either read fails, neither: the callers then fail closed (IsToolEnabled
// answers true, the matchers deny). The error is logged once per outage.
func (i *Interceptor) loadLocked() error {
	rules, err := i.db.ListInterceptRules()
	var val string
	var ok bool
	if err == nil {
		val, ok, err = i.db.GetSetting("intercept_enabled_tools")
	}
	if err != nil {
		if !i.loadFailed {
			i.loadFailed = true
			slog.Error("[intercept] the rule store cannot be read; every tool call is denied until it can", "err", err)
		}
		return err
	}
	i.loadFailed = false
	var out []compiledRule
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		cr, ok := compileRule(r)
		if !ok {
			if r.Action != "deny" && r.Action != "ask" {
				continue // an allow rule with a bad pattern allows nothing
			}
			// A deny or ask rule that cannot be evaluated must not fail open.
			cr.bad, cr.Action = true, "deny"
			cr.Message = "intercept rule [" + r.Name + "] has a pattern that does not compile; calls are blocked until the rule is fixed or disabled"
			cr.configDigest = ruleConfigDigest(cr.InterceptRule)
		}
		out = append(out, cr)
	}
	i.cached = out

	// Enabled-tools set from settings, falling back to hard-coded defaults.
	i.enabledTools = enabledToolsFromSetting(val, ok)
	return nil
}

// storeUnreadableDecision is what the matchers answer when the rules cannot be
// loaded: a deny, so that a call is never let through unchecked.
func storeUnreadableDecision() Decision {
	return Decision{Action: "deny", Message: "the intercept rules could not be loaded, so the call cannot be checked; it is blocked until the rule store is readable again"}
}

// enabledToolsFromSetting maps the stored intercept_enabled_tools value to the
// gate's set. A malformed value must not silently disable the gate, so it falls
// back to the same defaults as an unset setting.
func enabledToolsFromSetting(val string, ok bool) map[string]bool {
	m := make(map[string]bool, len(defaultEnabledTools))
	for _, n := range defaultEnabledTools {
		m[n] = true
	}
	if !ok {
		return m
	}
	var names []string
	if json.Unmarshal([]byte(val), &names) != nil {
		return m
	}
	m = make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

func (i *Interceptor) rules() ([]compiledRule, error) {
	i.mu.RLock()
	if i.cached != nil {
		out := i.cached
		i.mu.RUnlock()
		return out, nil
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cached != nil {
		return i.cached, nil
	}
	if err := i.loadLocked(); err != nil {
		return nil, err
	}
	return i.cached, nil
}

// IsToolEnabled returns true if the named tool is in the intercept-enabled set
// (i.e. it should enter the rule-matching path). Uses the same double-check lock
// pattern as rules(). When the set cannot be loaded it answers true for every
// tool, so the call reaches the rule path, where Match denies it.
func (i *Interceptor) IsToolEnabled(name string) bool {
	i.mu.RLock()
	if i.enabledTools != nil {
		v := i.enabledTools[name]
		i.mu.RUnlock()
		return v
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.enabledTools == nil {
		if err := i.loadLocked(); err != nil {
			return true
		}
	}
	return i.enabledTools[name]
}

// GetEnabledTools returns the ordered list of tool names that are currently
// configured to enter the intercept rule system. When the setting has never been
// saved the hard-coded default list is returned.
func (i *Interceptor) GetEnabledTools() ([]string, error) {
	val, ok, err := i.db.GetSetting("intercept_enabled_tools")
	if err != nil {
		return nil, err
	}
	if !ok {
		out := make([]string, len(defaultEnabledTools))
		copy(out, defaultEnabledTools)
		return out, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(val), &names); err != nil {
		return nil, fmt.Errorf("intercept_enabled_tools is not valid JSON: %w", err)
	}
	return names, nil
}

// SetEnabledTools persists the list of tool names that should enter the intercept
// rule system, then invalidates the cache so the next call picks up the new list.
func (i *Interceptor) SetEnabledTools(tools []string) error {
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	if err := i.db.SetSetting("intercept_enabled_tools", string(b)); err != nil {
		return err
	}
	i.Invalidate()
	return nil
}

// Decision is the outcome of a successful rule match.
type Decision struct {
	ModelInput       json.RawMessage
	ModelInputDigest string
	ModelFallback    bool
	RuleName         string
	ConfigDigest     string
	ProfileID        int64
	Action           string // "allow" | "deny" | "ask"
	Message          string
	RuleID           int64
	TimeoutEnabled   bool
	TimeoutSeconds   int
	TimeoutAction    string           // "deny" | "allow"
	JudgeAnswers     []db.JudgeAnswer // closed-mode judge answers, stored in the audit
}

// --- LLM fallback judge ---

// Judge settings keys (stored in the settings KV table). See docs §3.
const (
	settingJudgeEnabled                 = "llm_judge_enabled"
	settingJudgeProfileID               = "llm_judge_profile_id"
	settingJudgePrompt                  = "llm_judge_prompt"
	settingJudgeTimeoutSecs             = "llm_judge_timeout_seconds"
	settingJudgeFailAction              = "llm_judge_fail_action"
	settingJudgeAskTimeoutSecs          = "llm_judge_ask_timeout_seconds"
	settingJudgeAskTimeoutAction        = "llm_judge_ask_timeout_action"
	settingJudgeMode                    = "llm_judge_mode"
	settingJudgeScopeReview             = "llm_judge_scope_review"
	settingWorkerPublicEgressNoApproval = "worker_public_egress_no_approval"
	envWorkerPublicEgressNoApproval     = "SAFEGUARD_WORKER_PUBLIC_EGRESS_NO_APPROVAL"
)

// WorkerPublicEgressEnvDisabled reports whether the process environment explicitly
// disables worker public egress no-approval mode as an operator/CI kill-switch.
func WorkerPublicEgressEnvDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envWorkerPublicEgressNoApproval))) {
	case "0", "false", "no", "off":
		return true
	default:
		return false
	}
}

// Judge modes: closed asks the code-owned questions and decides in code;
// freeform is the original allow/ask/deny prompt.
const (
	JudgeModeClosed   = "closed"
	JudgeModeFreeform = "freeform"
)

// Judge default values. A judge that fails never allows by default: an invalid
// reply or a failed call goes to a human.
const (
	defaultJudgeTimeoutSecs      = 15
	defaultJudgeFailAction       = "ask"
	defaultJudgeAskTimeoutSecs   = 300
	defaultJudgeAskTimeoutAction = "deny"
)

// JudgeConfig is the resolved LLM-fallback-judge configuration. Prompt is always
// non-empty (falls back to DefaultJudgePrompt).
type JudgeConfig struct {
	Enabled                      bool   `json:"enabled"`
	Mode                         string `json:"mode"`       // closed|freeform
	ProfileID                    int64  `json:"profile_id"` // 0 = follow active/default
	Prompt                       string `json:"prompt"`
	TimeoutSeconds               int    `json:"timeout_seconds"`
	FailAction                   string `json:"fail_action"` // allow|ask|deny
	AskTimeoutSeconds            int    `json:"ask_timeout_seconds"`
	AskTimeoutAction             string `json:"ask_timeout_action"` // allow|deny
	ScopeReviewEnabled           bool   `json:"scope_review_enabled"`
	WorkerPublicEgressNoApproval bool   `json:"worker_public_egress_no_approval"`
}

// IsWorkerPublicEgressNoApproval reports whether sandboxed workers are allowed
// to access public targets and declare public task scopes without operator popups.
func (i *Interceptor) IsWorkerPublicEgressNoApproval() bool {
	if WorkerPublicEgressEnvDisabled() || i == nil {
		return false
	}
	if i.publicEgressOverride != nil {
		return i.publicEgressOverride()
	}
	if i.db == nil {
		return false
	}
	v, ok, err := i.db.GetSettingCached(settingWorkerPublicEgressNoApproval, 2*time.Second)
	if err != nil || !ok {
		return false
	}
	return v == "true" || v == "1"
}

// Judge runs the LLM fallback judge for a tool call that matched no rule. It
// returns (Decision, true) when the judge produced a terminal verdict, or
// (Decision{}, false) when the fallback is disabled or not wired (caller then
// keeps the current behavior: allow). In closed mode (the default) the decision
// is code-owned and every failure is ask (see judgeClosed). In freeform mode a
// model error or an unparseable reply falls back to the configured FailAction.
// Ask verdicts carry the human-approval timeout so the existing HandleAsk
// consumes them unchanged.
func (i *Interceptor) Judge(ctx context.Context, tool string, arguments json.RawMessage) (Decision, bool) {
	i.mu.RLock()
	rv, cp, cache, generation := i.reviewer, i.completer, i.judgeCache, i.judgeGeneration
	i.mu.RUnlock()
	cfg, err := i.getJudgeConfigContext(ctx, true)
	if err != nil {
		if errors.Is(err, ErrInvalidJudgeConfig) {
			return Decision{Action: "deny", ModelFallback: true, Message: JudgeReason("deny", "invalid review configuration")}, true
		}
		return Decision{Action: "deny", ModelFallback: true, Message: JudgeReason("deny", "review settings unavailable")}, true
	}
	changed := Decision{Action: "deny", ModelFallback: true, Message: JudgeReason("deny", "review policy changed during evaluation, retry the call")}
	if generation != i.JudgeGeneration() {
		return changed, true
	}
	out, ok := judgeWithCache(ctx, cache, cfg, rv, cp, tool, arguments)
	if generation != i.JudgeGeneration() {
		return changed, true
	}
	if out.Action == "allow" && ctx.Err() != nil {
		return cancelledJudge(cfg, out), true
	}
	return out, ok
}

func cancelledJudge(cfg JudgeConfig, out Decision) Decision {
	return finishJudge(cfg, Decision{ProfileID: out.ProfileID, Action: "ask", ModelFallback: true, Message: "ask review_cancelled"}, out.ModelInput)
}

// JudgeWithConfig evaluates a single call against a resolved policy, without
// reading settings or reusing an approval. Live task execution uses Judge to
// additionally guard changes to the configured policy during a review.
func JudgeWithConfig(ctx context.Context, cfg JudgeConfig, rv Reviewer, cp Completer, tool string, arguments json.RawMessage) (Decision, bool) {
	return judgeWithCache(ctx, nil, cfg, rv, cp, tool, arguments)
}

func judgeWithCache(ctx context.Context, cache *judgeAllowCache, cfg JudgeConfig, rv Reviewer, cp Completer, tool string, arguments json.RawMessage) (Decision, bool) {
	if !cfg.Enabled {
		return Decision{}, false
	}
	if cfg.validateBounds() != nil {
		return Decision{Action: "deny", ModelFallback: true, Message: JudgeReason("deny", "invalid review configuration")}, true
	}
	closed := cfg.Mode != JudgeModeFreeform
	if !closed && rv == nil {
		return Decision{}, false
	}
	policy := cfg.Prompt
	if !closed {
		cfg.Prompt = EffectiveJudgePrompt(policy)
	}
	fallback := func(reason string) (Decision, bool) {
		return finishJudge(cfg, Decision{Action: "ask", ModelFallback: true, Message: reason}, nil), true
	}
	var policyData *ReviewPolicy
	if closed {
		policyData = operatorPolicy(policy)
		if policyData != nil && policyData.Truncated {
			// Even when another preflight check fails, an incomplete policy
			// must never produce an approval by default or timeout.
			out, _ := fallback("ask operator_policy_over_cap: manual confirmation required")
			out.TimeoutAction = "deny"
			return out, true
		}
	}
	if ctx.Err() != nil {
		return fallback("ask review_cancelled")
	}
	// This check must precede every shortcut, even when the excess bytes
	// are just whitespace around a previously approved JSON object.
	if closed && len(arguments) > JudgeArgumentCap {
		return fallback(fmt.Sprintf("ask arguments_over_cap: %d bytes exceed the %d-byte judge cap, manual confirmation required", len(arguments), JudgeArgumentCap))
	}
	if closed && cp == nil {
		return fallback("ask judge_not_wired: the closed-question judge is enabled but has no model wired")
	}
	input, err := BuildReviewInput(ctx, tool, arguments)
	if err != nil {
		return fallback("ask review_context_incomplete: " + err.Error())
	}
	// Even a routine workspace operation can be prohibited by a custom
	// policy. Check the raw setting before adding model instructions.
	if IsRuntimeEgress(ctx) && usesDefaultJudgePrompt(policy) && ctx.Err() == nil {
		if ok, reason := isRoutineSandboxWorkspaceBash(tool, input.Arguments); ok && ctx.Err() == nil {
			return Decision{Action: "allow", RuleName: "sandbox-workspace", ConfigDigest: judgeConfigDigest(cfg), Message: JudgeReason("allow", reason)}, true
		}
	}
	if closed {
		input.Version = closedReviewVersion
		input.OperatorPolicy = policyData
	}
	modelInput, err := json.Marshal(input)
	if err != nil {
		return fallback("ask review_context_incomplete: cannot encode review input")
	}
	var key judgeAllowKey
	if cache != nil {
		var eligible bool
		key, eligible = judgeCacheKey(ctx, cfg, input, modelInput)
		if !eligible {
			cache = nil
		} else if hit, ok := cache.get(key, time.Now()); ok && ctx.Err() == nil {
			hit.ModelInput = modelInput
			return hit, true
		}
	}
	if ctx.Err() != nil {
		return fallback("ask review_cancelled")
	}
	cctx := ctx
	if cfg.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	var out Decision
	if closed {
		out = judgeClosed(cctx, cp, cfg.ProfileID, modelInput)
	} else {
		out, err = rv(cctx, cfg.ProfileID, cfg.Prompt, input)
		if err == nil {
			err = cctx.Err()
		}
		if err != nil {
			out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "model review failed, applying failure policy: " + err.Error()}
		}
		switch out.Action {
		case "allow", "ask", "deny":
		default:
			out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "model output unparsable, applying failure policy"}
		}
	}
	if ctx.Err() != nil {
		out = Decision{ProfileID: out.ProfileID, Action: "ask", ModelFallback: true, Message: "ask review_cancelled"}
	}
	// An approval inconsistent with a literal removal needs a human. Preserve
	// the original answers in the audit and never publish this as a cache hit.
	if closed && out.Action == "allow" && removesMatchedText(input.Tool, input.Arguments) {
		out.Action, out.ModelFallback = "ask", true
		out.Message = "ask inconsistent_review: removal of matched content requires manual confirmation"
		out = finishJudge(cfg, out, modelInput)
		out.TimeoutAction = "deny"
		return out, true
	}
	out = finishJudge(cfg, out, modelInput)
	if cache != nil && cctx.Err() == nil {
		cache.put(cctx, key, out, time.Now())
	}
	if out.Action == "allow" && (ctx.Err() != nil || (!out.ModelFallback && cctx.Err() != nil)) {
		return cancelledJudge(cfg, out), true
	}
	return out, true
}

func finishJudge(cfg JudgeConfig, out Decision, modelInput []byte) Decision {
	// A model verdict never carries a rule; keep RuleID 0 (→ NULL) for history.
	out.RuleID = 0
	if len(modelInput) > 0 {
		out.ModelInput = modelInput
		out.ModelInputDigest = digestInput(modelInput)
	}
	if out.ProfileID != 0 {
		cfg.ProfileID = out.ProfileID
	}
	out.ProfileID = cfg.ProfileID
	out.ConfigDigest = judgeConfigDigest(cfg)
	out.Message = JudgeReason(out.Action, out.Message)
	if out.Action == "ask" {
		out.TimeoutEnabled = true
		out.TimeoutSeconds = cfg.AskTimeoutSeconds
		out.TimeoutAction = cfg.AskTimeoutAction
	}
	return out
}

// JudgeReason is the reason stored for a judge verdict: the model's message, or
// a label for the action when it gave none, carrying db.ModelReasonPrefix so
// the db readers record decision_source='model'.
func JudgeReason(action, message string) string {
	if message == "" {
		return db.ModelReasonPrefix + " " + judgeActionLabel(action)
	}
	if !strings.HasPrefix(message, db.ModelReasonPrefix) {
		return db.ModelReasonPrefix + " " + message
	}
	return message
}

func judgeActionLabel(action string) string {
	switch action {
	case "allow":
		return "allow"
	case "deny":
		return "block"
	case "ask":
		return "escalated to manual approval"
	default:
		return action
	}
}

// matchState caches per-call derived views of a tool invocation (raw string
// subject, parsed Bash AST, decoded Bash JSON input, and argv allow prefix) so
// evaluating N rules parses and decodes the call at most once.
type matchState struct {
	toolName    string
	input       []byte
	rawReady    bool
	rawInput    string
	rawLowerOK  bool
	rawLower    string
	toolLowerOK bool
	toolLower   string
	toolReady   bool
	bashReady   bool
	bashFile    *shsyntax.File
	bashCmd     string
	bashOK      bool
	decReady    bool
	decInput    string
	decLowerOK  bool
	decLower    string
	decOK       bool
	prefixReady bool
	prefix      []string
	prefixOK    bool
}

func (m *matchState) rawSubject() (string, string, bool) {
	if !m.rawReady {
		m.rawInput = string(m.input)
		m.rawLower, m.rawLowerOK = asciiLower(m.rawInput)
		m.rawReady = true
	}
	return m.rawInput, m.rawLower, m.rawLowerOK
}

func (m *matchState) toolSubject() (string, string, bool) {
	if !m.toolReady {
		m.toolLower, m.toolLowerOK = asciiLower(m.toolName)
		m.toolReady = true
	}
	return m.toolName, m.toolLower, m.toolLowerOK
}

func (m *matchState) bashAST() (*shsyntax.File, bool) {
	if !m.bashReady {
		m.bashReady = true
		if m.toolName == "Bash" {
			m.bashFile, m.bashCmd, m.bashOK = parseBashCommand(m.input)
		}
	}
	return m.bashFile, m.bashOK
}

func (m *matchState) decodedInput() (string, string, bool, bool) {
	if !m.decReady {
		m.decReady = true
		if f, ok := m.bashAST(); ok {
			m.decInput, m.decOK = bashDecodedInputFromAST(m.input, f)
			if m.decOK {
				m.decLower, m.decLowerOK = asciiLower(m.decInput)
			}
		}
	}
	return m.decInput, m.decLower, m.decLowerOK, m.decOK
}

func (m *matchState) argvAllowPrefix() ([]string, bool) {
	if !m.prefixReady {
		m.prefixReady = true
		if _, ok := m.bashAST(); ok {
			if p, err := ArgvPrefix(m.bashCmd); err == nil {
				m.prefix, m.prefixOK = p, true
			}
		}
	}
	return m.prefix, m.prefixOK
}

// Match evaluates the rule list (priority DESC) against a tool call.
// Returns (Decision, true) for the first matching enabled rule, or
// (Decision{}, false) if no rule matches. When the rules cannot be loaded it
// returns a deny.
//
// A deny or ask argv rule that may match (argvPossible) asks, see
// possibleArgvDecision; a later rule that matches still decides when it
// denies, since a deny is stricter than that ask.
func (i *Interceptor) Match(toolName string, input []byte) (Decision, bool) {
	rules, err := i.rules()
	if err != nil {
		return storeUnreadableDecision(), true
	}
	ms := matchState{toolName: toolName, input: input}
	var possible *Decision
	for idx := range rules {
		r := rules[idx]
		m := ruleMatchState(r, &ms)
		if m == argvPossible && possible == nil {
			d := possibleArgvDecision(r)
			possible = &d
		}
		if m == argvMatched && (possible == nil || r.Action == "deny") {
			return persistenceDecision(r), true
		}
	}
	if possible != nil {
		return *possible, true
	}
	return Decision{}, false
}

// possibleArgvDecision answers a deny or ask argv rule that may match: a part
// of the command that may run the rule's program is only known when it runs.
// An ask rule asks as configured. A deny rule asks too, and its approval
// times out to deny: denying would also refuse every ordinary command whose
// program is a variable or that pipes a download into a shell, with no way
// for an operator to let one through, while the ask still runs nothing
// without an operator's approval.
func possibleArgvDecision(r compiledRule) Decision {
	d := persistenceDecision(r)
	if r.Action == "deny" {
		d.Action = "ask"
		d.TimeoutAction = "deny"
	}
	d.Message = "intercept rule [" + r.Name + "] may match this command: part of it is only known when it runs, manual approval required"
	return d
}

// ruleMatchState is ruleMatchesState, keeping apart a deny or ask argv rule
// that may match from one that matches.
func ruleMatchState(r compiledRule, ms *matchState) argvMatch {
	if !r.bad && r.MatchType == "argv" && (r.Action == "deny" || r.Action == "ask") {
		if r.MatchTarget != "tool_input" {
			return argvNoMatch
		}
		f, ok := ms.bashAST()
		if !ok {
			return argvNoMatch
		}
		return argvCompoundMatchFile(r.argv, f)
	}
	if ruleMatchesState(r, ms) {
		return argvMatched
	}
	return argvNoMatch
}

// builtinRulePrefix marks the rules seeded by the platform (db.seedDefaultInterceptRules
// and its v2/v3 migrations).
const builtinRulePrefix = "[built-in]"

// MatchBuiltin is Match restricted to the built-in deny rules: the enabled rules
// whose name starts with "[built-in]" and whose action is deny, on the tools that
// enter the rule system. It returns the first match in priority order. User rules,
// allow and ask rules, and the judge are not consulted. The planner and the main
// agent use it (#124, F11). An interceptor without a database and without loaded
// rules matches nothing. When the rules cannot be loaded it returns a deny.
func (i *Interceptor) MatchBuiltin(toolName string, input []byte) (Decision, bool) {
	i.mu.RLock()
	loaded := i.cached != nil
	i.mu.RUnlock()
	if !loaded && i.db == nil {
		return Decision{}, false
	}
	if !i.IsToolEnabled(toolName) {
		return Decision{}, false
	}
	rules, err := i.rules()
	if err != nil {
		return storeUnreadableDecision(), true
	}
	ms := matchState{toolName: toolName, input: input}
	for idx := range rules {
		r := rules[idx]
		if r.Action != "deny" || !strings.HasPrefix(r.Name, builtinRulePrefix) || !ruleMatchesState(r, &ms) {
			continue
		}
		d := persistenceDecision(r)
		d.TimeoutEnabled, d.TimeoutSeconds, d.TimeoutAction = false, 0, ""
		return d, true
	}
	return Decision{}, false
}

// SetRulesForTest installs rules (in priority order) as the loaded rule set, with
// the default intercept-enabled tools, on an interceptor that may have no
// database. It is a test seam for the guard package, which cannot reach the
// unexported cache; production code loads the rules from the database.
func (i *Interceptor) SetRulesForTest(rules []db.InterceptRule) {
	out := []compiledRule{}
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		cr, ok := compileRule(r)
		if !ok {
			panic("SetRulesForTest: bad pattern " + r.Pattern)
		}
		out = append(out, cr)
	}
	tools := make(map[string]bool, len(defaultEnabledTools))
	for _, n := range defaultEnabledTools {
		tools[n] = true
	}
	i.mu.Lock()
	i.cached, i.enabledTools = out, tools
	i.mu.Unlock()
}

func ruleMatchesState(r compiledRule, ms *matchState) bool {
	if r.bad {
		return true
	}
	if r.MatchType == "argv" {
		// Bash only, on the parsed command; match_target is always tool_input.
		// Allow rules stay strictly limited to a single simple command with
		// exact derived prefix and denylist enforcement. Deny and ask rules
		// walk every call in a compound Bash command, stripping known wrappers
		// and recursing into eval / shell -c bodies. One that may match
		// counts as a match here; Match asks for it instead (ruleMatchState).
		if r.Action == "allow" {
			if !r.allowOK || r.MatchTarget != "tool_input" {
				return false
			}
			prefix, ok := ms.argvAllowPrefix()
			return ok && slices.Equal(prefix, r.argv)
		}
		if r.Action == "deny" || r.Action == "ask" {
			if r.MatchTarget != "tool_input" {
				return false
			}
			f, ok := ms.bashAST()
			return ok && argvCompoundMatchFile(r.argv, f) != argvNoMatch
		}
		return false
	}
	var subject, lower string
	var lowerOK bool
	switch r.MatchTarget {
	case "tool_name":
		subject, lower, lowerOK = ms.toolSubject()
	case "tool_input":
		subject, lower, lowerOK = ms.rawSubject()
	default:
		return false
	}
	if textRuleMatchesFast(r, subject, lower, lowerOK) {
		return true
	}
	// Bash runs a command only after it removes quotes and backslashes and
	// decodes $'...', so r\m -rf runs rm -rf. A deny or ask rule also meets
	// the command decoded that way; an allow rule meets the text as written
	// only, so decoding never widens what it allows.
	if r.MatchTarget != "tool_input" || (r.Action != "deny" && r.Action != "ask") {
		return false
	}
	decoded, decLower, decLowerOK, ok := ms.decodedInput()
	return ok && textRuleMatchesFast(r, decoded, decLower, decLowerOK)
}

// textRuleMatchesFast checks the sound ASCII needle prefilter before running RE2.
func textRuleMatchesFast(r compiledRule, subject, lower string, lowerOK bool) bool {
	if r.MatchType == "regex" {
		if r.re == nil {
			return false
		}
		if lowerOK && len(r.reNeedles) > 0 && !needlesMayMatch(lower, r.reNeedles) {
			return false
		}
		return r.re.MatchString(subject)
	}
	return strings.Contains(subject, r.Pattern)
}

func defaultMessage(action, name string) string {
	switch action {
	case "deny":
		return "intercept rule [" + name + "] forbids executing this tool"
	case "ask":
		return "intercept rule [" + name + "] requires user approval, please wait"
	default:
		return ""
	}
}

// Log records an allow/deny rule or model decision into intercept_pending as an ALREADY-decided
// row (status = "allowed" | "denied"), for observability. Unlike HandleAsk it does NOT
// block and needs no user action — it makes explicit review decisions visible on the history
// page (GET /api/intercept/history) and the task's intercept list. Best-effort: a DB
// error is swallowed so logging never changes the tool call's outcome. The pending list
// (status='pending') is unaffected, so it still shows only asks awaiting a decision.
func (i *Interceptor) Log(ctx context.Context, convID int64, dec Decision, toolName string, input []byte, status string) {
	if i.db == nil {
		return // no store to record into (SetRulesForTest)
	}
	taskID, agentName := taskInfoFromCtx(ctx)
	audit := auditFor(ctx, dec, input, status)
	id, err := i.db.CreateDecidedIntercept(dec.RuleID, convID, taskID, agentName, toolName, input, status, dec.Message, audit)
	if err == nil {
		i.bindResult(ctx, id, audit)
	}
}

func approvalTimeout(dec Decision) time.Duration {
	secs := dec.TimeoutSeconds
	if !ValidApprovalTimeout(secs) {
		return 0
	}
	if secs == 0 {
		secs = 60
	}
	return time.Duration(secs) * time.Second
}

const approvalPollInterval = 2 * time.Second

// HandleAsk creates a pending approval record and blocks until the user decides
// (via /api/intercept/pending/{id}/decide) or the per-rule timeout elapses.
// Returns true if the user approved.
//
// convID == 0 means no active conversation (background assessment task). The
// pending record is still created (conversation_id = NULL) so the approvals
// page shows it and the sidebar badge lights up. The worker thread blocks just
// like in a chat session — the user must visit the approvals page to unblock it.
func (i *Interceptor) HandleAsk(ctx context.Context, convID int64, dec Decision, toolName string, input []byte) bool {
	ruleID := dec.RuleID
	taskID, agentName := taskInfoFromCtx(ctx)
	taskEmit := taskEmitFromCtx(ctx)

	audit := auditFor(ctx, dec, input, "pending")
	audit.TimeoutEnabled = &dec.TimeoutEnabled
	if dec.TimeoutEnabled {
		duration := approvalTimeout(dec)
		if duration <= 0 {
			return false // an invalid deadline must never trigger timeout approval
		}
		deadline := time.Now().UTC().Add(duration)
		audit.ExpiresAt = &deadline
		audit.TimeoutAction = "deny"
		if dec.TimeoutAction == "allow" {
			audit.TimeoutAction = "allow"
		}
	}
	pendingID, err := i.db.CreateInterceptPending(ruleID, convID, taskID, agentName, toolName, input, dec.Message, audit)
	if err != nil {
		return false
	}

	i.bindResult(ctx, pendingID, audit)
	ch := i.pending.add(pendingID)
	defer i.pending.remove(pendingID, ch)
	// A decision can commit before registration or on a different process.
	// The row also changes on cleanup, which has no in-process channel.
	cancelled := func() bool {
		_, _ = i.db.ResolveIntercept(pendingID, "denied", "deny", "work cancelled", "system")
		_ = i.db.CompleteIntercept(pendingID, audit.RunID, audit.ToolUseID, "not_executed", "work cancelled before execution", false)
		return false
	}
	if ctx.Err() != nil {
		return cancelled()
	}
	if settled, allowed, err := i.db.InterceptOutcome(pendingID); err == nil && settled {
		if ctx.Err() != nil {
			return cancelled()
		}
		return allowed
	}

	detail, _ := json.Marshal(map[string]any{
		"pending_id": pendingID,
		"tool":       toolName,
		"input":      json.RawMessage(input),
	})
	activity := db.Activity{
		Kind:    "intercept_request",
		Summary: fmt.Sprintf("tool %s requests approval (#%d)", toolName, pendingID),
		Detail:  string(detail),
	}

	if convID != 0 {
		// Chat session: write inline card to the conversation stream.
		_, _ = i.db.AppendConvActivity(convID, activity)
	} else if taskEmit != nil {
		// Task worker: emit to the exploration activity stream so it appears
		// inline in the session transcript (the emit fn stamps NodeID + Worker).
		taskEmit(activity)
	}

	var timeout <-chan time.Time
	if audit.ExpiresAt != nil {
		timer := time.NewTimer(time.Until(*audit.ExpiresAt))
		defer timer.Stop()
		timeout = timer.C
	}
	poll := time.NewTicker(approvalPollInterval)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return cancelled()
		case <-ch:
		case <-poll.C:
		case <-timeout:
			if ctx.Err() != nil {
				return cancelled()
			}
			settled, err := i.db.ResolveIntercept(pendingID, "timeout", audit.TimeoutAction, "approval timed out, applying timeout policy", "system")
			if err != nil {
				return false
			}
			if settled {
				if ctx.Err() != nil {
					return cancelled()
				}
				return audit.TimeoutAction == "allow"
			}
		}
		// Never infer success from a wakeup. The database decides a timeout
		// racing a click, a stale sweep, cancellation or another process.
		if ctx.Err() != nil {
			return cancelled()
		}
		settled, allowed, err := i.db.InterceptOutcome(pendingID)
		if err == nil && settled {
			if ctx.Err() != nil {
				return cancelled()
			}
			return allowed
		}
	}
}

var ErrAlreadyDecided = errors.New("approval already decided or does not exist; please refresh the list")

// ErrTargetAddressBlocked reports an approval of a request raised by name whose
// name resolved, on approval, to an address an asset block rule refuses. Nothing
// is pinned and the request is closed as denied by the system; the error wraps
// ErrAlreadyDecided, as a click the system turned into a denial does.
var ErrTargetAddressBlocked = errors.New("the approved name resolves to an address an asset block rule refuses")

// Decide resolves a pending request. Called by the HTTP decide endpoint.
// approver (subject of the session token) and remoteAddr identify the human
// behind the decision; they are recorded in the row's audit. On a destination
// request "allowed" also pins the addresses the request displayed (for a name
// requested without addresses, the addresses it resolves to on approval), and
// both values go to the pin: a human decision is the only thing that creates a
// pin.
func (i *Interceptor) Decide(pendingID int64, allowed bool, approver, remoteAddr string) error {
	return i.DecideReviewed(pendingID, allowed, approver, remoteAddr, "")
}

// DecideReviewed binds a UI decision to its review. Legacy callers still use
// the row version observed at the start of this request.
func (i *Interceptor) DecideReviewed(pendingID int64, allowed bool, approver, remoteAddr, revision string) error {
	return i.DecideReviewedAs(pendingID, allowed, db.ApprovalActor{Subject: approver, RemoteAddr: remoteAddr}, revision)
}

func (i *Interceptor) DecideReviewedAs(pendingID int64, allowed bool, actor db.ApprovalActor, revision string) error {
	current, err := i.db.GetInterceptPending(pendingID)
	if err != nil {
		return err
	}
	if current == nil || current.Status != "pending" {
		return ErrAlreadyDecided
	}
	if revision != "" && current.ReviewRevision != revision {
		return fmt.Errorf("%w: the reviewed request changed", ErrAlreadyDecided)
	}
	if current.ExpiresAt != nil && !time.Now().Before(*current.ExpiresAt) {
		return fmt.Errorf("%w: the request expired", ErrAlreadyDecided)
	}
	revision = current.ReviewRevision
	status := "denied"
	if allowed {
		status = "allowed"
	}
	action, reason := "deny", "user rejected execution"
	if allowed {
		action, reason = "allow", "user approved execution"
	}
	targetKey, err := i.db.TargetRequestKey(pendingID)
	if err != nil {
		return err
	}
	var resolved bool
	if targetKey != "" {
		var addrs *db.TargetAddresses
		if allowed {
			if addrs, err = i.resolveApprovedName(pendingID); err != nil {
				return err
			}
		}
		_, resolved, err = i.db.ResolveReviewedTargetAs(pendingID, allowed, actor, addrs, revision)
	} else {
		resolved, err = i.db.ResolveReviewedInterceptAs(pendingID, status, action, reason, "human", actor, revision)
	}
	if errors.Is(err, db.ErrTargetGateDisabled) {
		// The click was turned into a system denial (no pin, no approver):
		// report it as already decided, with the reason, and never as a success.
		i.pending.resolve(pendingID, false)
		return fmt.Errorf("%w: %w", ErrAlreadyDecided, err)
	}
	if err != nil {
		return err
	}
	if !resolved {
		return ErrAlreadyDecided
	}
	i.pending.resolve(pendingID, allowed)
	return nil
}

// resolveApprovedName resolves the name of a destination request the gate raised by
// name only, now that a human approved it, and returns the addresses to pin.
// It returns nil for any other request: those pin the addresses they display.
// A name that does not resolve is refused like a request without addresses,
// and the request stays open.
func (i *Interceptor) resolveApprovedName(pendingID int64) (*db.TargetAddresses, error) {
	detail, err := i.db.GetInterceptDetail(pendingID)
	if err != nil || detail == nil || detail.Audit == nil || len(detail.Audit.Targets) != 1 {
		return nil, err
	}
	t := detail.Audit.Targets[0]
	if t.Kind != TargetDomain || len(t.ResolvedIPs) != 0 {
		return nil, nil
	}
	res, err := i.resolve.lookup(context.Background(), t.Host, true)
	if err != nil {
		return nil, fmt.Errorf("%w: %s did not resolve after the approval (%v)", db.ErrTargetPinEmpty, t.Host, err)
	}
	// The addresses meet the asset block rules before anything is pinned, as
	// the gate matches every address it resolves. One blocked address refuses
	// the whole approval: a pin never holds a blocked address, and a partial
	// pin would cover a name that still answers it. A block is final in the
	// gate (it opens no request), so the request is closed as denied by the
	// system instead of left open for an approval that can never pin.
	ref, err := detailScope(detail)
	if err != nil {
		return nil, err
	}
	rules, err := i.targets.BlockRules(ref)
	if err != nil {
		return nil, fmt.Errorf("the asset rules could not be read: %w", err)
	}
	ct := &checkedTarget{Target: Target{Kind: t.Kind, Host: t.Host, Port: t.Port}, ips: res.ips}
	if rule, hit := blockRule(rules, ct); hit {
		reason := fmt.Sprintf("%s resolved on approval to %s, and an asset rule blocks it, so nothing was pinned. %s",
			ct.Target, strings.Join(res.ips, ", "), rule.Reason())
		if _, err := i.settleTargetRequest(pendingID, "denied", reason); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w: %s", ErrAlreadyDecided, ErrTargetAddressBlocked, reason)
	}
	return &db.TargetAddresses{IPs: res.ips, Resolver: i.resolve.name(), ResolvedAt: res.at}, nil
}

// detailScope is the scope of a destination request row.
func detailScope(d *db.InterceptDetail) (db.TargetScopeRef, error) {
	if d.TaskID != nil {
		id, err := strconv.ParseInt(*d.TaskID, 10, 64)
		if err != nil {
			return db.TargetScopeRef{}, fmt.Errorf("destination request %d: task id %q: %w", d.ID, *d.TaskID, err)
		}
		return db.TargetScopeRef{TaskID: id}, nil
	}
	if d.ConversationID != nil {
		return db.TargetScopeRef{ConversationID: *d.ConversationID}, nil
	}
	return db.TargetScopeRef{}, fmt.Errorf("destination request %d names no scope", d.ID)
}
