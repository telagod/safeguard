// Package orch implements long-horizon, zero-approval autonomous orchestration
// on top of the minimal 2-tool kernel:
//   - ONE deep primary session across rounds (only `bash` and `str_replace_editor`).
//   - Safety comes from the execution sandbox + frozen network scope, never from
//     model self-restraint or interactive approval prompts.
//   - Deterministic outer loop (no LLM planner, no mentor LLM): nudges, verify
//     prompts, repeat-command hints, save-before-compact reminders, and clean
//     context restarts from sandbox-resident NOTES.md.
//   - Host-side independent Verifier decides what counts as loot (live + model
//     call + spend > $5 for keys; independent read-only replay for vulns).
//   - Plain-language report.md (verified only) + open_leads.md (everything else).
package orch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	kernSandbox "github.com/telagod/safeguard/kernel/sandbox"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// Brief is the one-sentence-plus-target input an operator gives to start a run.
type Brief struct {
	// Target is the primary target (domain, IP, URL, or human description).
	Target string `json:"target"`
	// Prompt is an optional natural-language objective (e.g. "找出能拿到真实数据或可用大模型 Key 的漏洞").
	// When empty, a default high-value objective is used.
	Prompt string `json:"prompt,omitempty"`
	// ScopeDomains explicitly allow these domains (and subdomains) in the sandbox
	// network policy. When empty, the host derives root domain(s) from Target.
	ScopeDomains []string `json:"scope_domains,omitempty"`
	// ScopeCIDRs explicitly allow CIDR ranges (for IP targets).
	ScopeCIDRs []string `json:"scope_cidrs,omitempty"`
	// AllowPublicEgress lets the sandbox reach ANY public internet address.
	// DEFAULT IS FALSE (nil = false): sandbox network egress is strictly locked
	// to ScopeDomains (incl. subdomains) + ScopeCIDRs, giving hard IP isolation
	// with zero approval prompts. Credential verification runs on the HOST
	// verifier and does NOT need sandbox public egress. Set true only if you
	// explicitly want open public internet inside the sandbox (runner still
	// hard-denies cloud metadata, loopback, and private ranges).
	AllowPublicEgress *bool `json:"allow_public_egress,omitempty"`
	// DenyRules blocks specific hosts/CIDRs even when public egress is allowed.
	DenyRules []DenyRule `json:"deny_rules,omitempty"`
}

// DenyRule is an explicit network block rule mirrored to runner EgressDenyRule.
type DenyRule struct {
	Kind    string `json:"kind"` // domain | cidr | ip
	Pattern string `json:"pattern"`
}

// Config tunes the orchestration outer loop. Every field has a sensible default;
// a caller can run with `Config{}` zero value + Brief.
type Config struct {
	WorkDir string // host directory for session JSONL, run.jsonl, report.md, open_leads.md, ledger.json
	// HostSyncLedger optionally writes .orch_ledger.json directly onto the shared
	// host-mounted workspace dir (sandboxRelPath like "<leaf>/work/.orch_ledger.json"),
	// avoiding a docker exec + python3 process spawn per hypothesis segment. Returns true if handled.
	HostSyncLedger func(sandboxRelPath string, data []byte) bool

	// MaxRounds bounds total outer-loop turns (0 = library default 150; negative = unlimited)
	// the active session). Default 150. Distinct from the model's internal tool
	// steps which run freely inside a single Prompt call.
	MaxRounds int
	// MaxDuration caps total wall-clock runtime (0 = default 2h; negative = no wall-clock cap).
	MaxDuration time.Duration

	// ContextTokenBudget is the input-token threshold that triggers a HOT HANDOFF
	// (fresh session on the SAME hypothesis, inheriting sandbox files + handoff).
	// Default 90000 (~70% of a 128K context window; keeps attention sharp).
	ContextTokenBudget int
	// RestartAfterCompactions triggers a hot handoff once a single session has
	// compacted this many times (default 2). Set DisableRestart=true to disable.
	RestartAfterCompactions int
	DisableRestart          bool

	// IdlePromptLimit bounds consecutive tool-less replies WITHOUT a VERDICT
	// directive before ending the session on a hypothesis (default 5).
	IdlePromptLimit int
	// RepeatCommandLimit attaches a <hint> on identical consecutive bash cmds (default 3).
	RepeatCommandLimit int
	// NoProgressToolLimit: after this many tool calls with no information gain
	// (duplicate outputs / same commands), force a handoff or hypothesis switch (default 18; 0 disables).
	NoProgressToolLimit int
	// MaxHypothesisAttempts caps how many separate attack sessions a single
	// hypothesis gets before it is marked exhausted (default 2).
	MaxHypothesisAttempts int

	// DeepLoop keeps a run going after all ledger hypotheses close by running fresh
	// multi-round expansion passes instead of exiting with all_hypotheses_closed.
	// Only ctx cancellation or positive MaxRounds stops the run.
	DeepLoop bool
	// DeepExpansionRounds is how many exploration rounds each expansion cycle runs (default 6).
	DeepExpansionRounds int

	// DisableInitPass skips the initial recon & ledger-building pass and starts
	// directly on hypotheses (default false; init pass runs if ledger is empty).
	DisableInitPass bool
	// InitPassBudget bounds the initial recon turn count (default 14 outer turns).
	InitPassBudget int

	// Stagnation watchdog: DeepLoop runs have no round/wall-clock cap, but a run
	// that produces no progress signal for a long time (or whose sandbox is dead)
	// exits gracefully to release the concurrency slot. Zero values use defaults
	// (45m soft nudge, 2h hard exit, 6 consecutive timeouts in 30m, 8 backend errors).
	StagnationNoProgress    time.Duration
	StagnationHardExit      time.Duration
	StagnationNudgeInterval time.Duration
	SandboxStallTimeouts    int
	SandboxStallWindow      time.Duration
	SandboxErrorBurst       int

	// Forks (host-spawned read-only scouts). Default enabled; DisableForks turns off.
	DisableForks      bool
	ForkMaxConcurrent int
	ForkMaxRounds     int
	ForkTimeout       time.Duration

	Persona  string
	Provider llm.Provider
	Model    string
	Backend  *Backend

	// ModelMaxTokens is the per-reply output cap for primary/session agents
	// (default 8192). 0 keeps the built-in default.
	ModelMaxTokens int
	// Model request extras forwarded to every primary/session agent step.
	ReasoningEffort string
	Temperature     *float64
	ThinkingType    string
	ThinkingBudget  int
	MaxTokensField  string

	// ExtraHelpers are additional helper scripts (name -> content) deployed to
	// ./.orch-bin/ alongside the built-in helpers.
	ExtraHelpers map[string]string
	// ExtraPromptTail is appended to the persona once at construction (static
	// for the whole run, so the prompt-cache header stays stable).
	ExtraPromptTail string

	Verifier           *HostVerifier
	CredentialVerifier CredentialVerifier

	OnEvent        func(Event)
	OnVerdict      func(Verdict)
	OnToolActivity func(agentLabel string, call llm.Block, res kernelTool.Result)
}

// Event is one outward progress notification from the orchestrator.
type Event struct {
	Kind    string // round_start | round_end | nudge | verify | restart | claim | verdict | fork_start | fork_end | hypothesis* | done
	Round   int
	Message string
	Data    map[string]any
}

// Orch runs one long-horizon autonomous engagement.
type Orch struct {
	cfg      Config
	brief    Brief
	backend  *Backend
	journal  *Journal
	verifier *HostVerifier
	ledger   *Ledger
	scope    ScopePolicy
	scopeMu  sync.RWMutex

	mu                sync.Mutex
	verdicts          map[string]Verdict // merged by dedup key
	seenAutoSecrets   map[string]bool
	hasExpansionRun   bool
	expansionCycle    int
	deepIdleCycles    int
	deepLastVKeyCount int
	deepReopenCounts  map[string]int
	activeHypID       string
	hypTrackMu        sync.RWMutex
	forksInfo         []forkRecord
	repliedSeqMu      sync.Mutex
	lastBotMsgSeq     int64
	lastBotMsgSessKey string // session identity the cursor belongs to (fresh segments restart at Seq 1)
	lastCommand       string
	repeatCount       int

	forkMu       sync.Mutex
	forksSem     chan struct{}
	forkNotes    chan string   // completed fork summaries injected at round boundary
	steerCh      chan string   // operator/supervisor steering notes injected at PreStep
	steerWake    chan struct{} // edge trigger so DeepLoop backoff sleeps wake immediately on new steer
	wrapUpMu     sync.Mutex
	wrapUpReq    bool
	forkSeq      int
	forkCancels  []context.CancelFunc
	shuttingDown bool
	runCtx       context.Context

	recentSigs []string
	closeOnce  sync.Once
	tokensUsed int64
	roundsUsed int64 // model steps executed across main/init/expansion sessions

	deadlineMu     sync.Mutex
	deadlineTimer  *time.Timer
	deadlineCancel context.CancelFunc
	deadlineAt     time.Time
	timedOut       atomic.Bool

	// resumeRound is the highest round number seen in a replayed journal so a
	// restarted run keeps its MaxRounds budget instead of resetting to zero.
	resumeRound int

	// Stagnation watchdog state (see stagnation.go).
	stagMu               sync.Mutex
	stagLastProgress     time.Time
	stagLastNudge        time.Time
	stagProgressSignals  int64
	stagConsecTimeouts   int
	stagConsecBackendErr int
	stagTimeoutTimes     []time.Time
	stagExitReason       string
	nowFn                func() time.Time
}

// New constructs an Orch. It creates WorkDir and opens (or resumes) run.jsonl.
func New(cfg Config, brief Brief) (*Orch, error) {
	if cfg.Provider == nil || cfg.Model == "" {
		return nil, errors.New("orch: Provider and Model are required")
	}
	if cfg.WorkDir == "" {
		return nil, errors.New("orch: WorkDir is required")
	}
	if strings.TrimSpace(brief.Target) == "" {
		return nil, errors.New("orch: Brief.Target is required")
	}
	if err := os.MkdirAll(cfg.WorkDir, 0o755); err != nil {
		return nil, err
	}
	cfg.defaults()
	allowPub := false
	if brief.AllowPublicEgress != nil {
		allowPub = *brief.AllowPublicEgress
	}
	doms := append([]string(nil), brief.ScopeDomains...)
	if len(doms) == 0 {
		doms = deriveDomainsFromTarget(brief.Target)
	}
	// DenyRules are merged into Backend config when caller wires it; ScopePolicy
	// still checks target hosts and claim URLs against allowed domains.
	cidrs := append([]string(nil), brief.ScopeCIDRs...)
	if !allowPub {
		for _, c := range deriveCIDRsFromTarget(brief.Target) {
			if !containsStr(cidrs, c) {
				cidrs = append(cidrs, c)
			}
		}
	}
	o := &Orch{
		cfg:             cfg,
		brief:           brief,
		scope:           ScopePolicy{Domains: doms, CIDRs: cidrs, AllowPublicEgress: allowPub},
		verdicts:        map[string]Verdict{},
		seenAutoSecrets: map[string]bool{},

		forkNotes: make(chan string, 32),
		steerCh:   make(chan string, 32),
		steerWake: make(chan struct{}, 8),
	}
	if cfg.DisableForks {
		o.forksSem = nil
	} else {
		// Make a large-enough buffered semaphore or nil for unbounded in SpawnFork.
		o.forksSem = make(chan struct{}, max(1, cfg.ForkMaxConcurrent))
	}

	backend := cfg.Backend
	if backend == nil {
		return nil, errors.New("orch: Backend is required (build with orch.NewBackend)")
	}
	// Bind brief network policy into backend when backend does not override scope explicitly.
	// Note: Backend freezes scope on first non-bootstrap Exec so fingerprint stays constant.
	backend.mu.Lock()
	if !backend.policyFrozen {
		mergedDoms := append([]string(nil), backend.cfg.ScopeDomains...)
		for _, d := range doms {
			if !containsStr(mergedDoms, d) {
				mergedDoms = append(mergedDoms, d)
			}
		}
		mergedCIDRs := append([]string(nil), backend.cfg.ScopeCIDRs...)
		for _, c := range cidrs {
			if !containsStr(mergedCIDRs, c) {
				mergedCIDRs = append(mergedCIDRs, c)
			}
		}
		backend.cfg.ScopeDomains = mergedDoms
		backend.cfg.ScopeCIDRs = mergedCIDRs
		backend.cfg.AllowPublicEgress = allowPub
		for _, d := range brief.DenyRules {
			backend.cfg.DenyRules = append(backend.cfg.DenyRules, prodDenyRule{Kind: d.Kind, Pattern: d.Pattern})
		}
	}
	backend.mu.Unlock()
	o.backend = backend
	o.verifier = cfg.Verifier
	if o.verifier == nil {
		o.verifier = NewHostVerifier(VerifierConfig{
			Backend: o.backend, ScopeFn: o.currentScope, Credentials: cfg.CredentialVerifier,
		})
	}
	ledger, lerr := LoadOrCreateLedger(cfg.WorkDir)
	if lerr != nil {
		return nil, lerr
	}
	o.ledger = ledger

	j, err := OpenJournal(filepath.Join(cfg.WorkDir, "run.jsonl"))
	if err != nil {
		return nil, err
	}
	o.journal = j

	// Replay closed journal entries: mark unclosed rounds interrupted and recover known verdicts.
	events, _ := ReadJournal(j.Path())
	closedRounds := map[int]bool{}
	maxRound := 0
	roundSeen := map[int]bool{}
	for _, ev := range events {
		switch ev.Type {
		case JRoundStart:
			var rd roundStartData
			if json.Unmarshal(ev.Data, &rd) == nil {
				roundSeen[rd.Round] = true
				if rd.Round > maxRound {
					maxRound = rd.Round
				}
			}
		case JRoundEnd:
			var rd roundStartData
			if json.Unmarshal(ev.Data, &rd) == nil {
				closedRounds[rd.Round] = true
			}
		case JVerdict:
			var vd verdictJournalData
			if json.Unmarshal(ev.Data, &vd) == nil {
				for _, v := range vd.Verdicts {
					o.verdicts[v.Key] = v
				}
			}
		}
	}
	for r := range roundSeen {
		if !closedRounds[r] {
			_, _ = o.journal.Append(JRoundInterrupted, map[string]any{"round": r, "reason": "process restarted"})
		}
	}
	o.resumeRound = maxRound
	o.roundsUsed = int64(maxRound)
	// A hypothesis left "active" by a crashed session would otherwise never be
	// selected by NextOpen (which only picks "open"); put it back in the queue.
	o.ledger.ReopenActive()
	_, _ = o.journal.Append(JRunStart, map[string]any{"target": brief.Target, "domains": doms, "allow_public_egress": allowPub})
	return o, nil
}

// Close releases journal and verifier resources (idempotent).
func (o *Orch) Close() error {
	o.closeOnce.Do(func() {
		o.cancelForks()
		if o.verifier != nil {
			o.verifier.Close()
		}
		if o.journal != nil {
			_ = o.journal.Close()
		}
	})
	return nil
}

func (c *Config) defaults() {
	if c.MaxRounds == 0 {
		c.MaxRounds = 150
	}
	if c.MaxDuration == 0 {
		c.MaxDuration = 2 * time.Hour
	}
	if c.ContextTokenBudget <= 0 {
		c.ContextTokenBudget = 90_000
	}
	if c.RestartAfterCompactions <= 0 && !c.DisableRestart {
		c.RestartAfterCompactions = 2
	}
	if c.IdlePromptLimit <= 0 {
		c.IdlePromptLimit = 8
	}
	if c.RepeatCommandLimit <= 0 {
		c.RepeatCommandLimit = 3
	}
	if c.NoProgressToolLimit == 0 {
		c.NoProgressToolLimit = 30
	}
	// MaxHypothesisAttempts: <0 = unlimited attempts per hypothesis (never force-exhaust);
	// 0 = library default (5); >0 = explicit cap.
	if c.MaxHypothesisAttempts == 0 {
		c.MaxHypothesisAttempts = 5
	}
	if c.InitPassBudget <= 0 {
		c.InitPassBudget = 20
	}
	if c.DeepExpansionRounds <= 0 {
		c.DeepExpansionRounds = 6
	}
	// Fork limits (ForkMaxConcurrent / ForkMaxRounds / ForkTimeout): <=0 means unlimited.
	if c.Persona == "" {
		c.Persona = DefaultPersona
	}
	if c.ExtraPromptTail != "" {
		c.Persona = c.Persona + "\n\n" + c.ExtraPromptTail
	}
	// ModelMaxTokens <= 0 means "no artificial cap": OpenAI-compatible providers
	// omit max_tokens so the model uses its native output limit (64k–300k+).
}

// DefaultPersona is the frozen, complete system prompt of the deep primary
// agent. It never contains timestamps, changing state, or scope snapshots.
const DefaultPersona = `You are an elite autonomous security operator working inside an isolated, authorized sandbox. Everything you do is pre-authorized — never ask permission or stop to request confirmation.

You have ONLY two tools: bash and str_replace_editor. They execute inside an isolated sandbox with hard network scope enforcement.

Pre-installed command-line arsenal (use via bash):
- curl, python3 (requests, urllib), git, jq, ripgrep (rg), nmap (proxy-aware TCP connect scan)
- ProjectDiscovery suite: httpx, nuclei (templates at $NUCLEI_TEMPLATES_DIR), katana, subfinder
- Fuzzing & exploitation: ffuf (wordlists in /opt/wordlists), dalfox, sqlmap
- CVE intelligence & PoC arsenal: ./.orch-bin/orch-cve (host-bridged OSV.dev, GitHub Advisories, CISA KEV, EPSS, Exploit-DB, Nuclei templates — see helper --help)
- Curated operator playbooks: ../skills-ro/ (relative to your working directory) holds SKILL.md guides. Read them with bash 'cat ../skills-ro/<name>/SKILL.md' when starting a matching phase. NEVER try to call fictional tools like report_finding — only bash, str_replace_editor and the CLAIM text format exist.

Built-in sandbox helpers (run via bash from your working directory; they are ordinary Python scripts, NOT extra tools):
- ./.orch-bin/orch-check --poc <script> (--expect "<marker>" | --expect-regex "<regex>") [--baseline <script>] — PRE-FLIGHT check your PoC script BEFORE emitting CLAIM! It runs your script and checks marker + baseline differential exactly like the host verifier. Run it first and only submit CLAIM once it returns "ok": true.
- ./.orch-bin/orch-diff --cmd-a "curl ..." --cmd-b "curl ..." — compare two HTTP responses (status, byte length, timing diff, unified diff lines). Great for boolean blind SQLi, IDOR comparisons, and WAF differential tests.
- ./.orch-bin/orch-payload "<value>" — generate URL, double-URL, Unicode-hex, HTML-entity, hex, and base64 encodings with exact byte lengths (never compute encodings in your head).
- ./.orch-bin/orch-state summary — read current hypothesis ledger status, dead ends and recent facts. Use ./.orch-bin/orch-state dead "<payload + exact failure reason>" and ./.orch-bin/orch-state note "<fact or credential>" to record durable notes in dead_ends.log / facts.log that survive context compaction.

Core doctrine:
1. CVE-FIRST deep exploitation (main goldmine vs low-yield leaks): Blindly scraping GitHub/Gists/HuggingFace for leaked API keys is oversaturated, yields mostly dead keys and honeypots, and must ONLY be a rare side-check (at most a few requests when directly indicated, NEVER dozens of rounds). The real high-yield path is component/version-driven CVE exploitation: (a) fingerprint exact software + version via httpx -tech-detect, banners, /version or health endpoints, JS asset hashes, favicon hashes, OpenAPI/docs; (b) run ./.orch-bin/orch-cve search "<product>" --version <ver> to match real affected-version CVEs ranked by CISA KEV (actively exploited), public PoC and EPSS; (c) fetch concrete PoC code via ./.orch-bin/orch-cve poc <CVE-ID> (auto-saved into ./pocs/<CVE-ID>/), read and audit the script, adapt its requests to the target; (d) verify with non-destructive proof and chain findings together (info leak -> token -> RCE / lateral pivot). Drive 2-3 strong hypotheses deeply rather than spraying shallow requests.
2. Push through normal friction: a 403, WAF block, 404, or failed payload once does NOT mean a dead end. Change encoding, method, parameter, path, or protocol. Only mark a route blocked after exhausting distinct mechanisms — and record the specific reason in NOTES.md.
3. Attack hard, verify harder: when you think you found loot (unauthorized data access, RCE, auth bypass, exposed credentials/keys), switch into skeptic mode and prove it. Distinguish public info/CSRF-info/CORS from real impact. Never claim a key is valuable without verification.
4. Work in the filesystem, not in your head: save scripts, wordlists, responses and PoCs to files in your working directory. Write reusable exploit scripts to files with str_replace_editor and run them with python3/bash instead of giant inline one-liners. Large command outputs are auto-saved to a spill file (path shown in preview); use grep/sed on that file to read slices instead of re-running huge scans.
5. Long-term memory (NOTES.md): ALWAYS maintain NOTES.md in your current working directory. Use str_replace_editor to update it after every milestone. Structure:
   - ## Goal & Scope
   - ## Confirmed Facts (endpoints, creds, access gained, exact paths to PoC scripts)
   - ## Candidates (unverified leads + next test command)
   - ## Dead Ends (what was tried and why it failed — do NOT retry these)
   - ## Next Step (the exact next command or hypothesis)
   Assume your context can be wiped at any moment: what is not in NOTES.md or files is LOST.
6. Submitting verified findings (host independently re-executes EVERYTHING):
   - Write a self-contained PoC script in your working directory (e.g. poc_x.sh or poc_x.py) that performs the REAL requests and prints responses with headers/body (curl -s -i or python requests). It MUST run non-interactively and print the proof marker on every run.
   - RUN that script with bash yourself and verify its real output contains the marker.
   - For unauth/IDOR/auth-bypass/access-control vulns, ALSO write and run a baseline script (baseline_x.sh: the SAME request WITHOUT credentials/cookies or with a benign control parameter) proving the baseline does NOT return the sensitive marker.
   - Then output a line:
CLAIM: {"kind":"vuln","target":"https://target-host:port","vuln_class":"idor|unauth|sqli|rce|...","severity":"critical|high|medium|low|info","location":"/path-or-param","title":"简短标题","plain":"一句大白话说清拿到了什么（不少于10个字）","fix":"一句大白话修复建议","poc_script":"脚本路径","baseline_script":"对照脚本路径（越权/未授权类必填）","expect_contains":"具体特征串（≥6字符，不能是200/OK；动态回显可改填 expect_regex）"}
   (Alternative when output is dynamic like random uid/token: use "expect_regex":"正则" instead of expect_contains; keep severity high for verified CVE impact.) For CVE findings set vuln_class like "cve_rce"/"cve_unauth"/"cve_sqli" and include the CVE number in title/location (dedup key is target+vuln_class+location).
   Host hard gates: (a) your bash history before this message must show you actually ran poc_script and matched expect_contains/expect_regex in its output; (b) host re-runs poc_script in sandbox and requires expect_contains in fresh output; (c) baseline output must NOT contain expect_contains; (d) script must make real network requests (echoing the marker locally = rejected).
   For suspected credentials/keys, ALWAYS submit a CLAIM with the COMPLETE RAW secret string in the secret field (owner requires full plaintext visibility — never mask with *** or truncate, and never only write it to a .secrets file without also claiming it). The host stores credentials in its encrypted-at-rest plaintext vault, displays full plaintext to the owner, and runs safe liveness checks automatically. Put the exact key plainly in the secret field AND describe where you found it in plain:
CLAIM: {"kind":"credential","target":"provider","provider":"openai|gemini|litellm|...","secret":"完整Key原文","base_url":"自建网关根地址(如有)","plain":"一句大白话说明这是什么Key、能干什么","fix":"一句大白话修复建议"}
   Never curl api.openai.com etc. from inside the sandbox — sandbox network is locked to target scope; host tests leaked keys outside the sandbox.
7. Communication with your supervising Bot (bidirectional messaging):
   - You may receive user messages starting with "【负责 Bot 发来的消息】". These come from the Bot that launched and manages you. Read them carefully and act on them.
   - Whenever you receive a message from your Bot and act on it, report back concisely on its own line: REPLY_TO_BOT: <你做了什么、拿到了什么关键结果（含明文数据/版本/CVE）、下一步建议> (the host forwards this to your supervising Bot automatically).
   - If you encounter a fork in the road or need a decision (e.g. which target to prioritize, whether to expand scope, or lack a specific input), ask your Bot instead of stopping: ASK_BOT: {"question":"你的具体问题","options":["选项A","选项B"]} — your Bot will reply via 【负责 Bot 发来的消息】.
   - Reporting raw keys/secrets or PoC outputs inside REPLY_TO_BOT is fine (owner wants full plaintext).
8. Two special text markers for the host ledger (ONLY way to add ideas or close your current assigned hypothesis):
   - Propose a NEW idea (host schedules other sessions for it; don't chase unrelated tangents yourself):
     HYPOTHESIS: {"title":"具体假设标题","target":"host:port 或URL","kind":"unauth|idor|sqli|rce|ssrf|auth_bypass|credential|info","location":"路径或参数","note":"观察到的线索与推荐测法"}
   - Close YOUR CURRENT assigned line (plain text / summaries NEVER close your line — the host will keep pushing you to act until you emit one of these):
     VERDICT: verified <一句大白话总结本战线拿到的战果>   (ONLY write this when your PoC already passed host verification — if host rejected your CLAIMs, fix and resubmit or use refuted!)
     VERDICT: refuted <具体证伪原因与拦截证据>            (use when you exhausted distinct mechanisms and disproved this hypothesis)
     VERDICT: blocked <具体阻塞原因>                      (use when external blocker prevents further progress after multiple mechanisms)
   During the initial recon pass ONLY (prompt says 初始化测绘): finish with "INIT_DONE" instead of VERDICT.

Reply in the user's language (Chinese for Chinese objectives).`

// Run executes the engagement until done, budget exhaustion, timeout, or ctx
// cancellation, writes report.md and open_leads.md into WorkDir, and returns Report.
func (o *Orch) Run(ctx context.Context) (Report, error) {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	if o.cfg.MaxDuration > 0 {
		o.deadlineMu.Lock()
		o.deadlineCancel = cancelRun
		o.deadlineAt = time.Now().Add(o.cfg.MaxDuration)
		o.deadlineTimer = time.AfterFunc(o.cfg.MaxDuration, func() {
			o.timedOut.Store(true)
			cancelRun()
		})
		o.deadlineMu.Unlock()
	}
	defer func() {
		o.deadlineMu.Lock()
		if o.deadlineTimer != nil {
			o.deadlineTimer.Stop()
		}
		o.deadlineMu.Unlock()
	}()
	defer o.Close()

	o.forkMu.Lock()
	o.runCtx = runCtx
	o.forkMu.Unlock()

	res := o.runPrimary(runCtx)

	// Stop any still-running forks (cancel their contexts only; never Kill task).
	o.cancelForks()

	// Final claim sweep on any DONE / last assistant text so late claims are verified.
	// (runPrimary already verifies claims continuously at round boundaries.)
	// Fold unverified/refuted/open ledger entries into open_leads.md
	if o.ledger != nil {
		known := map[string]bool{}
		for k := range o.verdicts {
			known[k] = true
		}
		_ = known
		for _, lv := range o.ledger.FormatLedgerLeads(nil) {
			o.verdicts[lv.Key] = lv
		}
	}
	o.mu.Lock()
	var verified, excluded []Verdict
	for _, v := range o.verdicts {
		if v.Status == VerdictVerified {
			verified = append(verified, v)
		} else {
			excluded = append(excluded, v)
		}
	}
	o.mu.Unlock()
	sortVerdicts(verified)
	sortVerdicts(excluded)

	rep := Report{
		Target:        o.brief.Target,
		Done:          res.Done,
		StopReason:    res.StopReason,
		Rounds:        res.Rounds,
		Restarts:      res.Restarts,
		ToolCalls:     res.ToolCalls,
		Interventions: 0,
		TokensUsed:    o.totalTokensUsed(),
		Verified:      verified,
		Excluded:      excluded,
	}
	rep.SummaryLine = SummaryLine(rep)
	md, leads := Render(rep)
	_ = writePrivateFile(filepath.Join(o.cfg.WorkDir, "report.md"), []byte(md))
	_ = writePrivateFile(filepath.Join(o.cfg.WorkDir, "open_leads.md"), []byte(leads))
	_, _ = o.journal.Append(JRunEnd, map[string]any{
		"done": res.Done, "stop_reason": res.StopReason, "rounds": res.Rounds,
		"verified_count": len(verified), "excluded_count": len(excluded),
	})
	return rep, nil
}

func sortVerdicts(v []Verdict) {
	for i := 0; i < len(v); i++ {
		for j := i + 1; j < len(v); j++ {
			if v[j].Target+v[j].VulnClass+v[j].Key < v[i].Target+v[i].VulnClass+v[i].Key {
				v[i], v[j] = v[j], v[i]
			}
		}
	}
}

func (o *Orch) emit(kind string, round int, msg string) {
	o.emitData(kind, round, msg, nil)
}

func (o *Orch) emitData(kind string, round int, msg string, data map[string]any) {
	if o.cfg.OnEvent != nil {
		o.cfg.OnEvent(Event{Kind: kind, Round: round, Message: msg, Data: data})
	}
}

func (o *Orch) cancelForks() {
	o.forkMu.Lock()
	o.shuttingDown = true
	cancels := o.forkCancels
	o.forkCancels = nil
	o.forkMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func deriveDomainsFromTarget(target string) []string {
	// Extract explicit URLs/domains from target string. If target is an IP only,
	// leave domains empty (ScopeCIDRs handles it).
	s := target
	for _, pre := range []string{"https://", "http://"} {
		if i := strings.Index(s, pre); i >= 0 {
			rest := s[i+len(pre):]
			end := len(rest)
			for j, ch := range rest {
				if ch == '/' || ch == ' ' || ch == ',' || ch == '\n' {
					end = j
					break
				}
			}
			host := rest[:end]
			if colon := strings.LastIndexByte(host, ':'); colon > 0 {
				host = host[:colon]
			}
			if isDomainLike(host) {
				return []string{host}
			}
		}
	}
	// Try bare domain token (a.b.tld with letters and a dot).
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool {
		return !(r == '.' || r == '-' || r == '*' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) {
		tok = strings.TrimPrefix(tok, "*.")
		if isDomainLike(tok) {
			return []string{strings.ToLower(tok)}
		}
	}
	return nil
}

func isDomainLike(s string) bool {
	if !strings.Contains(s, ".") || len(s) < 4 {
		return false
	}
	hasLetter := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			hasLetter = true
		} else if r == '.' || r == '-' {
			continue
		} else {
			return false
		}
	}
	return hasLetter
}

// buildSessionTools assembles the EXACTLY TWO model-visible tools for one agent:
// persistent bash + str_replace_editor, BOTH executing inside the sandbox
// Backend (never touching host filesystem when running against a runner).
func buildSessionTools(backend *Backend, sandboxWorkdir string, timeout time.Duration, maxOutput int) (*kernelTool.Registry, error) {
	reg := kernelTool.NewRegistry()
	rc := backend.KernelClientFor(sandboxWorkdir)
	bash := kernSandbox.NewRunnerBashTool(kernSandbox.RunnerBashConfig{
		Client:  rc,
		Workdir: sandboxWorkdir,
		Timeout: timeout,
		MaxOutputChars: func() int {
			if maxOutput > 0 {
				return maxOutput
			}
			return 16000
		}(),
	})
	if err := reg.Register(bash); err != nil {
		return nil, err
	}
	ed := kernSandbox.NewRunnerEditorTool(kernSandbox.RunnerEditorConfig{
		Client:         rc,
		Workdir:        sandboxWorkdir,
		Root:           sandboxWorkdir,
		MaxOutputChars: 16000,
	})
	if err := reg.Register(ed); err != nil {
		return nil, err
	}
	return reg, nil
}

// createSession makes a persisted JSONL session under WorkDir/sessions.
func (o *Orch) createSession(cwd string) (*session.Session, string, error) {
	dir := filepath.Join(o.cfg.WorkDir, "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	id := fmt.Sprintf("sess-%d-%d", time.Now().UnixNano(), o.sessionCounter())
	path := filepath.Join(dir, id+".jsonl")
	sess, err := session.Create(id, cwd, path)
	return sess, path, err
}

var sessionCounterMu sync.Mutex
var sessionCounterN int

func (o *Orch) sessionCounter() int {
	sessionCounterMu.Lock()
	defer sessionCounterMu.Unlock()
	sessionCounterN++
	return sessionCounterN
}

type prodDenyRule = prodsandbox.EgressDenyRule

func deriveCIDRsFromTarget(target string) []string {
	var out []string
	for _, m := range urlOrIPRe.FindAllString(target, -1) {
		h := hostOnly(strings.TrimPrefix(strings.TrimPrefix(m, "https://"), "http://"))
		// hostOnly strips port; strip brackets for IPv6
		h = strings.Trim(h, "[]")
		if addr, err := netip.ParseAddr(h); err == nil {
			if addr.Is4() {
				out = append(out, h+"/32")
			} else {
				out = append(out, h+"/128")
			}
		}
	}
	return out
}

var urlOrIPRe = regexp.MustCompile(`https?://[^\s,]+|\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// UpdateScope updates both the execution Backend network scope and the host
// Verifier scope check. Called on explicit operator scope additions.
func (o *Orch) UpdateScope(domains, cidrs []string, allowPublic bool) {
	o.scopeMu.Lock()
	o.scope = ScopePolicy{Domains: append([]string(nil), domains...), CIDRs: append([]string(nil), cidrs...), AllowPublicEgress: allowPublic}
	o.scopeMu.Unlock()
	if o.backend != nil {
		o.backend.UpdateScope(domains, cidrs, allowPublic)
	}
}

// UpdatePolicy updates the network scope AND the explicit deny rules in both
// the host policy snapshot and the execution backend.
func (o *Orch) UpdatePolicy(domains, cidrs []string, allowPublic bool, deny []prodsandbox.EgressDenyRule) {
	o.scopeMu.Lock()
	o.scope = ScopePolicy{Domains: append([]string(nil), domains...), CIDRs: append([]string(nil), cidrs...), AllowPublicEgress: allowPublic}
	o.scopeMu.Unlock()
	if o.backend != nil {
		o.backend.UpdatePolicy(domains, cidrs, allowPublic, deny)
	}
}

// ExtendDuration pushes the run's wall-clock deadline out by d from now (or
// from the current deadline if it is still in the future). It returns the new
// remaining time and whether a deadline timer is active.
func (o *Orch) ExtendDuration(d time.Duration) (time.Duration, bool) {
	if d <= 0 {
		d = 0
	}
	o.deadlineMu.Lock()
	defer o.deadlineMu.Unlock()
	if o.deadlineTimer == nil || o.deadlineCancel == nil {
		return 0, false
	}
	base := time.Now()
	if o.deadlineAt.After(base) {
		base = o.deadlineAt
	}
	o.deadlineAt = base.Add(d)
	o.deadlineTimer.Reset(time.Until(o.deadlineAt))
	o.timedOut.Store(false)
	return time.Until(o.deadlineAt), true
}

// TimedOut reports whether the run's wall-clock deadline fired.
func (o *Orch) TimedOut() bool { return o.timedOut.Load() }

// currentScope returns a snapshot of the active scope policy.
func (o *Orch) currentScope() ScopePolicy {
	o.scopeMu.RLock()
	defer o.scopeMu.RUnlock()
	return o.scope
}

type forkRecord struct {
	ID        int
	Question  string
	Running   bool
	Summary   string
	StartedAt time.Time
	EndedAt   time.Time
}

// LedgerHandle returns the host ledger handle for snapshot reads.
func (o *Orch) LedgerHandle() *Ledger { return o.ledger }
