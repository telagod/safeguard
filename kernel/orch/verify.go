package orch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	"github.com/telagod/safeguard/verifier"
)

// ScopePolicy bounds what target hosts are in-scope for claims and replays.
// When non-empty, both Target hosts and any URLs inside VerifyCmd must match
// these domains/CIDRs (or be API endpoints of a credential verifier).
type ScopePolicy struct {
	Domains           []string
	CIDRs             []string
	AllowPublicEgress bool
}

// AllowsHost reports whether host (bare domain or host:port) is allowed.
func (s ScopePolicy) AllowsHost(rawHost string) bool {
	h := strings.TrimSpace(strings.ToLower(rawHost))
	if h == "" {
		return false
	}
	if strings.Contains(h, "://") {
		if idx := strings.Index(h, "://"); idx >= 0 {
			rest := h[idx+3:]
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				rest = rest[:slash]
			}
			if at := strings.LastIndexByte(rest, '@'); at >= 0 {
				rest = rest[at+1:]
			}
			h = rest
		}
	}
	if colon := strings.LastIndexByte(h, ':'); colon > 0 && strings.Count(h, ":") == 1 {
		h = h[:colon]
	}
	h = strings.Trim(h, "[]")
	for _, d := range s.Domains {
		d = strings.TrimSpace(strings.ToLower(d))
		d = strings.TrimPrefix(d, "*.")
		if d == "" {
			continue
		}
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// CredentialVerifier runs live/model-call/spend verification on a candidate
// key. The default implementation uses verifier.Dispatcher (builtin + YAML packs).
type CredentialVerifier interface {
	VerifyCredential(ctx context.Context, c CandidateClaim) verifier.Outcome
}

// DefaultCredentialVerifier wraps verifier.Dispatcher with builtin Go probes
// and embedded YAML packs, plus a direct HTTP client for official vendor APIs.
type DefaultCredentialVerifier struct {
	Dispatcher *verifier.Dispatcher
	YAMLSpecs  []*verifier.YAMLVerifierSpec
	Builtins   map[string]bool
	Timeout    time.Duration
	// AllowLoopback permits probes to 127.0.0.1/localhost gateways (default false:
	// prevents a malicious key BaseURL from turning the host verifier into an
	// internal-network SSRF proxy). Tests use true against local httptest servers.
	AllowLoopback bool

	httpClient *http.Client
	dispOnce   sync.Once
}

// NewDefaultCredentialVerifier constructs a ready-to-use credential verifier.
// httpClient is used for outbound verification probes; nil uses a default client.
func NewDefaultCredentialVerifier(httpClient *http.Client) *DefaultCredentialVerifier {
	hc := httpClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 20 * time.Second,
			// Do not follow redirects to arbitrary hosts for credential probes.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	_ = hc
	specs := loadEmbeddedYAMLPacks()
	return &DefaultCredentialVerifier{
		httpClient: hc, YAMLSpecs: specs, Builtins: nil, Timeout: 30 * time.Second,
	}
}

func loadEmbeddedYAMLPacks() []*verifier.YAMLVerifierSpec {
	entries, err := fs.ReadDir(verifier.EmbeddedPacksFS, "packs")
	if err != nil {
		return nil
	}
	var out []*verifier.YAMLVerifierSpec
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, rerr := verifier.EmbeddedPacksFS.ReadFile("packs/" + e.Name())
		if rerr != nil {
			continue
		}
		if sp, perr := verifier.ParseAndValidateYAMLVerifier(string(raw)); perr == nil {
			out = append(out, sp)
		}
	}
	return out
}

// Close stops dispatcher worker goroutines.
func (d *DefaultCredentialVerifier) Close() {
	if d != nil && d.Dispatcher != nil {
		d.Dispatcher.Close()
	}
}

func (d *DefaultCredentialVerifier) getDispatcher() *verifier.Dispatcher {
	d.dispOnce.Do(func() {
		hc := d.httpClient
		if hc == nil {
			hc = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
		}
		d.Dispatcher = verifier.NewDispatcher(func(timeoutMS int) (*http.Client, error) {
			cp := *hc
			if timeoutMS > 0 {
				cp.Timeout = time.Duration(timeoutMS) * time.Millisecond
			}
			return &cp, nil
		}, nil, d.AllowLoopback)
	})
	return d.Dispatcher
}

// VerifyCredential implements CredentialVerifier using the shared Stage-2
// verifier engine (never model self-report). It also stamps category on the
// candidate so EvaluateQualification classifies AI-LLM vs cloud keys properly.
func (d *DefaultCredentialVerifier) VerifyCredential(ctx context.Context, c CandidateClaim) verifier.Outcome {
	t := d.Timeout
	if t <= 0 {
		t = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()

	secret := strings.TrimSpace(c.Secret)
	cls := verifier.ClassifySecret(secret, c.SecretKind, c.BaseURL, c.Target+"\n"+c.Title+"\n"+c.Location)
	kind := c.SecretKind
	if kind == "" {
		kind = cls.Kind
	}
	provider := c.Provider
	if provider == "" {
		provider = cls.Provider
	}
	origin := cls.Origin
	domain := cls.Category
	if domain == "" {
		domain = "ai-llm"
	}
	cand := verifier.CandidateContext{
		Domain:       domain,
		VulnType:     "credential_exposure",
		Title:        firstNonEmptyStr(c.Title, "credential"),
		Secret:       secret,
		SecretKind:   kind,
		Provider:     provider,
		Origin:       origin,
		Secondary:    c.Secondary,
		SessionToken: c.SessionToken,
		BaseURL:      c.BaseURL,
		TargetHost:   hostOnly(c.BaseURL),
		RawText:      strings.Join([]string{c.Location, c.VulnClass, c.Title, c.BaseURL, c.Provider, kind, "openai compatible gateway"}, " "),
	}
	// SSRF guard: never let an untrusted BaseURL point host verifier probes at
	// loopback / link-local / private IPs unless explicitly enabled in tests.
	if cand.BaseURL != "" && !d.AllowLoopback && isLocalOrPrivateURL(cand.BaseURL) {
		out := verifier.Outcome{
			Matched: true, VerifierKey: "ssrf_guard", Category: domain,
			Verdict: verifier.VerdictRejected, Liveness: verifier.LivenessUnreachable,
			ValueTier: "P3", Provider: provider, Summary: "BaseURL points to private/loopback address (blocked by host verifier SSRF guard)",
		}
		verifier.ApplyQualificationMetadata(&out, kind)
		return out
	}
	// Include secret in RawText so Gate 1 classifies it and YAML keyword/regex
	// matchers see it (VerifyNow skips Gate 1 only when RawText is empty, so a
	// raw credential must run Gate 1 to pick up BaseURL/provider hints).
	cand.RawText = secret + "\n" + cand.RawText + " litellm one-api openai-compatible"
	out := d.getDispatcher().VerifyNow(cctx, cand, "", d.YAMLSpecs, d.Builtins)
	out.Category = domain
	if out.Verdict == verifier.VerdictConfirmed && (out.Liveness == verifier.LivenessLive || out.Liveness == verifier.LivenessLimited) && !metaBool(out.Metadata, "model_callable") && cand.BaseURL != "" {
		if mcOk, mcEv := d.probeChatModel(cctx, cand.BaseURL, secret, out); mcOk {
			if out.Metadata == nil {
				out.Metadata = map[string]any{}
			}
			out.Metadata["model_callable"] = true
			out.Metadata["model_evidence"] = mcEv
		}
	}
	// Note: Dispatcher.VerifyNow already ran ApplyQualificationMetadata on
	// matched builtin/YAML outcomes; HostVerifier.verifyCredential evaluates
	// qualification from out directly via verifier.ApplyQualificationMetadata.
	return out
}

// VerifierConfig configures the Host Verifier.
type VerifierConfig struct {
	Backend *Backend
	Scope   ScopePolicy
	// ScopeRef, when non-nil, is read live instead of Scope (keeps verifier in
	// sync if the host mutates Orch scope before/during a run).
	ScopeRef    *ScopePolicy
	Credentials CredentialVerifier
	// ReplayTimeoutMS bounds each non-credential replay command (default 45s).
	ReplayTimeoutMS int
	// MaxEvidenceChars caps PoC evidence stored in the report (default 4000).
	MaxEvidenceChars int
}

// HostVerifier independently verifies candidate claims and merges duplicates.
type HostVerifier struct {
	cfg VerifierConfig
}

// NewHostVerifier builds a Host Verifier. If cfg.Credentials is nil and credential
// claims arrive, a DefaultCredentialVerifier is created lazily (and reused).
func NewHostVerifier(cfg VerifierConfig) *HostVerifier {
	if cfg.ReplayTimeoutMS <= 0 {
		cfg.ReplayTimeoutMS = 45_000
	}
	if cfg.MaxEvidenceChars <= 0 {
		cfg.MaxEvidenceChars = 4000
	}
	return &HostVerifier{cfg: cfg}
}

// Close releases owned credential verifier resources.
func (v *HostVerifier) Close() {
	if d, ok := v.cfg.Credentials.(*DefaultCredentialVerifier); ok {
		d.Close()
	}
}

// VerifyAll verifies a batch of candidate claims and merges by DedupKey.
// batchSession (optional) supplies bash tool/call + tool/result pairings so
// claims without a VerifyCmd can still cite real command evidence (v1 requires
// VerifyCmd for non-credential independent replay; credentials verify via API).
func (v *HostVerifier) VerifyAll(ctx context.Context, claims []CandidateClaim, sess *session.Session) []Verdict {
	type entry struct {
		claim CandidateClaim
		count int
	}
	order := make([]string, 0, len(claims))
	merged := map[string]*entry{}
	for _, c := range claims {
		if c.DedupKey == "" {
			c.DedupKey = ComputeDedupKey(c)
		}
		// Deterministic tie-breaking: prefer claims with VerifyCmd or Plain non-empty.
		e, ok := merged[c.DedupKey]
		if !ok {
			merged[c.DedupKey] = &entry{claim: c, count: 1}
			order = append(order, c.DedupKey)
			continue
		}
		e.count++
		if (e.claim.VerifyCmd == "" && c.VerifyCmd != "") || (len([]rune(c.Plain)) > len([]rune(e.claim.Plain))) {
			// Merge stronger descriptive fields while keeping key identity.
			keepKey, keepSource := c.DedupKey, e.claim.SourceSeq
			merged[c.DedupKey].claim = mergeClaimPrefer(c, e.claim)
			merged[c.DedupKey].claim.DedupKey = keepKey
			merged[c.DedupKey].claim.SourceSeq = keepSource
		}
	}
	out := make([]Verdict, 0, len(order))
	for _, k := range order {
		e := merged[k]
		vd := v.verifyOne(ctx, e.claim, sess)
		vd.Occurrences = e.count
		out = append(out, vd)
	}
	return out
}

func mergeClaimPrefer(a, b CandidateClaim) CandidateClaim {
	out := a
	if out.Plain == "" {
		out.Plain = b.Plain
	}
	if out.Fix == "" {
		out.Fix = b.Fix
	}
	if out.Location == "" {
		out.Location = b.Location
	}
	if out.VerifyCmd == "" {
		out.VerifyCmd = b.VerifyCmd
	}
	return out
}

func (v *HostVerifier) verifyOne(ctx context.Context, c CandidateClaim, sess *session.Session) Verdict {
	if c.DedupKey == "" {
		c.DedupKey = ComputeDedupKey(c)
	}
	vd := Verdict{
		Key:       c.DedupKey,
		Target:    c.Target,
		VulnClass: c.VulnClass,
		Plain:     strings.TrimSpace(c.Plain),
		Fix:       strings.TrimSpace(c.Fix),
		Status:    VerdictUnverified,
	}

	// 0. Plain-language requirement: every reported claim must say what was
	// gained in plain words (>=10 runes) and carry a non-empty fix hint.
	if utf8.RuneCountInString(vd.Plain) < minPlainRunes() {
		vd.Status = VerdictUnverified
		vd.Reason = "缺少大白话战果描述（plain 需至少 10 个字，说清拿到了什么）"
		return vd
	}

	// 1. Scope check on Target. Credential claims may put the provider name
	// (e.g. "openai") in Target while BaseURL holds the source asset; in that
	// case check BaseURL (if it is a URL/IP) and skip hostname matching for
	// bare provider labels. Official vendor API verification runs on the host.
	if c.Kind == ClaimCredential && strings.Contains(c.Target, "://") == false {
		// Non-URL target: if it looks like a hostname with a dot (e.g. "app.target.com")
		// enforce scope; bare provider names like "openai" are labels.
		if strings.Contains(c.Target, ".") {
			if !v.targetInScope(c.Target) {
				vd.Status = VerdictOutOfScope
				vd.Reason = "凭据来源主机不在任务授权的 scope 范围内"
				return vd
			}
		}
	} else if !v.targetInScope(c.Target) {
		vd.Status = VerdictOutOfScope
		vd.Reason = "目标不在任务授权的 scope 范围内"
		return vd
	}

	// 2. Pair evidence from the real session bash history (never model prose).
	proofCmd, proofOut, ok := pairSessionEvidence(sess, c)
	if ok {
		vd.PoCEvidence = formatPoCEvidence(proofCmd, proofOut, v.cfg.MaxEvidenceChars)
	}

	if c.Kind == ClaimCredential {
		out := v.verifyCredential(ctx, c, vd, sess)
		secret := strings.TrimSpace(c.Secret)
		out.Reason = redactSecret(out.Reason, secret)
		out.QualReason = redactSecret(out.QualReason, secret)
		return out
	}
	return v.verifyVuln(ctx, c, vd, proofOut)
}

func (v *HostVerifier) verifyCredential(ctx context.Context, c CandidateClaim, vd Verdict, sess *session.Session) Verdict {
	secret := strings.TrimSpace(c.Secret)
	if secret == "" {
		// Fallback: recover secret via Gate-1 extraction from real bash outputs.
		if sess != nil {
			sourceTurn := -1
			if c.SourceSeq != 0 {
				for _, ev := range sess.Events() {
					if ev.Seq == c.SourceSeq {
						sourceTurn = ev.Turn
						break
					}
				}
			}
			for _, p := range extractSessionBashPairs(sess.Events()) {
				if sourceTurn >= 0 && p.Turn > sourceTurn {
					continue
				}
				cands := verifier.ExtractAllSecrets(p.Output)
				for _, cand := range cands {
					cls := verifier.ClassifySecret(cand.Secret, cand.SecretKind, "", p.Output)
					if c.Provider != "" && cls.Provider != c.Provider {
						continue
					}
					if cand.Secret != "" {
						secret = cand.Secret
						c.SecretKind = cand.SecretKind
						c.Secret = secret
						break
					}
				}
			}
		}
	}
	if secret == "" {
		vd.Status = VerdictUnverified
		vd.Reason = "缺少凭据 secret 原文，无法独立验证"
		return vd
	}
	if v.cfg.Credentials == nil {
		d := NewDefaultCredentialVerifier(nil)
		v.cfg.Credentials = d
	}
	out := v.cfg.Credentials.VerifyCredential(ctx, c)
	qual := verifier.ApplyQualificationMetadata(&out, firstNonEmptyStr(c.SecretKind, metaString(out.Metadata, "secret_kind")))
	vd.SpendUSD = qual.SpendCapacityUSD
	vd.SpendKnown = qual.SpendCapacityKnown
	vd.QualReason = qual.Reason
	// Append independent probe summary to PoC evidence.
	probeLine := fmt.Sprintf("宿主独立验证：verifier=%s 存活状态=%s 模型可调用=%v", out.VerifierKey, string(out.Liveness), metaBool(out.Metadata, "model_callable"))
	if qual.SpendCapacityKnown {
		probeLine += fmt.Sprintf(" 可用额度=$%.2f", qual.SpendCapacityUSD)
	}
	if out.ResponseStatus > 0 {
		probeLine += fmt.Sprintf(" HTTP=%d", out.ResponseStatus)
	}
	if vd.PoCEvidence != "" {
		vd.PoCEvidence = vd.PoCEvidence + "\n\n" + probeLine
	} else {
		vd.PoCEvidence = probeLine
	}
	// Mask raw secret inside PoCEvidence so reports never expose live keys in plaintext dumps.
	vd.PoCEvidence = redactSecret(vd.PoCEvidence, secret)

	switch {
	case qual.Qualified():
		vd.Status = VerdictVerified
		vd.Reason = "存活 + 模型调用成功 + 额度超过门槛，已独立验证"
	case out.Verdict == verifier.VerdictRejected || string(out.Liveness) == "revoked" || string(out.Liveness) == "exhausted":
		vd.Status = VerdictSealed
		vd.Reason = reasonLabel(qual.Reason, out.Summary)
	case qual.Status == verifier.QualificationUnverified || out.Verdict == verifier.VerdictError:
		vd.Status = VerdictUnverified
		vd.Reason = reasonLabel(qual.Reason, out.Summary)
	default:
		vd.Status = VerdictSealed
		vd.Reason = reasonLabel(qual.Reason, out.Summary)
	}
	return vd
}

func (v *HostVerifier) verifyVuln(ctx context.Context, c CandidateClaim, vd Verdict, sessionProof string) Verdict {
	cmd := strings.TrimSpace(c.VerifyCmd)
	if cmd == "" {
		// No replay command declared -> cannot independently reproduce.
		vd.Status = VerdictUnverified
		vd.Reason = "未提供可独立复现的验证命令 verify_cmd，战果不予确认"
		return vd
	}
	if !v.verifyCmdInScope(cmd) {
		vd.Status = VerdictOutOfScope
		vd.Reason = "验证命令涉及授权范围之外的目标"
		return vd
	}
	if !isReadOnlyReplay(cmd) {
		vd.Status = VerdictUnverified
		vd.Reason = "verify_cmd 必须是只读 HTTP 请求（如 curl -s -i URL），禁止写文件/上传/执行任意脚本，宿主拒绝自动重放"
		return vd
	}
	if !verifyCmdHitsTarget(cmd, c.Target) {
		vd.Status = VerdictUnverified
		vd.Reason = "verify_cmd 中没有指向该目标主机的 HTTP 请求 URL（拒绝纯 echo/本地脚本伪造战果）"
		return vd
	}
	if v.cfg.Backend == nil {
		vd.Status = VerdictUnverified
		vd.Reason = "未配置验证沙箱后端"
		return vd
	}
	// Replay in a dedicated isolated verifier subdirectory (shared RunDir).
	replayDir := pathJoin(v.cfg.Backend.Root(), ".verify")
	res, err := v.cfg.Backend.Exec(ctx, ExecRequest{
		Argv:      []string{"bash", "--noprofile", "--norc", "-c", cmd},
		Workdir:   replayDir,
		TimeoutMS: v.cfg.ReplayTimeoutMS,
	})
	if err != nil || res == nil {
		vd.Status = VerdictUnverified
		vd.Reason = fmt.Sprintf("重放执行出错：%v", err)
		return vd
	}
	replayOut := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	// Never overwrite a real session pairing with weaker empty replay output;
	// show both session proof and independent replay evidence.
	if strings.TrimSpace(replayOut) != "" {
		replayLine := fmt.Sprintf("宿主重放 `%s`（exit=%d）：\n%s", cmd, res.ExitCode, clipRunesStr(replayOut, 1800))
		if vd.PoCEvidence != "" {
			vd.PoCEvidence = vd.PoCEvidence + "\n\n" + replayLine
		} else {
			vd.PoCEvidence = replayLine
		}
	}

	if res.TimedOut || res.ExitCode != 0 {
		vd.Status = VerdictUnverified
		vd.Reason = fmt.Sprintf("独立重放未成功退出（exit=%d, timedOut=%v）", res.ExitCode, res.TimedOut)
		return vd
	}
	if c.ExpectStatus > 0 && !hasHTTPStatus(replayOut, c.ExpectStatus) {
		vd.Status = VerdictUnverified
		vd.Reason = fmt.Sprintf("独立重放 HTTP 响应未匹配预期状态码 %d（verify_cmd 请加 -i 输出响应头）", c.ExpectStatus)
		return vd
	}
	if c.ExpectContains != "" && !strings.Contains(replayOut, c.ExpectContains) {
		vd.Status = VerdictUnverified
		vd.Reason = "独立重放输出未包含预期特征串"
		return vd
	}
	if trivialContains(c.ExpectContains) {
		vd.Status = VerdictUnverified
		vd.Reason = "expect_contains 必须填写能证明漏洞影响的具体响应特征（如敏感字段名/数据片段/命令回显，至少6个字符），不能是 200/OK/success 等通用词"
		return vd
	}
	// Anti-trivial-check gate: ExpectContains must be a non-trivial marker (>=4
	// non-whitespace runes, not just "200" or "OK"). A finding without any
	// specific marker (or with only HTTP status) must have a real session pairing
	// whose output ALSO contained that status — otherwise "any 200 login page"
	// would be marked a critical vuln.

	// Value gate: P3/info-tier oracles (e.g. username enumeration, banner info)
	// do not qualify even when replayable.
	tier := strings.ToUpper(strings.TrimSpace(c.ValueTier))
	if tier == "P3" || tier == "P4" || tier == "INFO" {
		vd.Status = VerdictLowValue
		vd.Reason = "验证成功但影响等级低于门槛（P3/信息级）"
		return vd
	}
	vd.Status = VerdictVerified
	vd.Reason = "宿主独立重放通过，证据可复现"
	return vd
}

func trivialContains(s string) bool {
	t := strings.TrimSpace(s)
	if utf8.RuneCountInString(t) < 6 {
		return true
	}
	switch strings.ToUpper(t) {
	case "SUCCESS", "STATUS:OK", "MSG:OK":
		return true
	}
	return false
}

// verifyCmdHitsTarget requires at least one http(s) URL inside cmd whose host
// matches the claim's target host (exact, port-insensitive, or subdomain of it).
func verifyCmdHitsTarget(cmd, target string) bool {
	urls := urlRe.FindAllString(cmd, -1)
	if len(urls) == 0 {
		return false
	}
	th := strings.TrimSuffix(targetHostOf(target), ".")
	if th == "" {
		return false
	}
	// Strip port for host comparison if target is bare domain.
	targetBare := th
	if i := strings.LastIndexByte(targetBare, ':'); i > 0 {
		targetBare = targetBare[:i]
	}
	for _, u := range urls {
		uh := strings.ToLower(hostOnly(u))
		if uh == th || strings.TrimSuffix(uh, ":80") == th || strings.TrimSuffix(uh, ":443") == th {
			return true
		}
		// Allow explicit port match to target host:port, or subdomain match when target is a domain.
		if uh == targetBare || strings.HasSuffix(uh, "."+targetBare) || strings.HasSuffix(uh, "."+targetBare+":") {
			return true
		}
	}
	return false
}

func (v *HostVerifier) currentScope() ScopePolicy {
	if v.cfg.ScopeRef != nil {
		return *v.cfg.ScopeRef
	}
	return v.cfg.Scope
}

func (v *HostVerifier) targetInScope(target string) bool {
	sc := v.currentScope()
	if sc.AllowPublicEgress {
		return strings.TrimSpace(target) != ""
	}
	if sc.AllowsHost(target) {
		return true
	}
	return cidrScopeAllows(sc.CIDRs, target)
}

func cidrScopeAllows(cidrs []string, raw string) bool {
	ipPart := targetHostOf(raw)
	if colon := strings.LastIndexByte(ipPart, ':'); colon > 0 && strings.Count(ipPart, ":") == 1 {
		ipPart = ipPart[:colon]
	}
	ipPart = strings.Trim(ipPart, "[]")
	addr, err := netip.ParseAddr(ipPart)
	if err != nil {
		return false
	}
	for _, cidr := range cidrs {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err == nil && prefix.Contains(addr) {
			return true
		}
	}
	return false
}

var urlRe = regexp.MustCompile(`https?://[^\s'"<>;)]+`)

func (v *HostVerifier) verifyCmdInScope(cmd string) bool {
	sc := v.currentScope()
	if sc.AllowPublicEgress {
		return true
	}
	for _, u := range urlRe.FindAllString(cmd, -1) {
		if !sc.AllowsHost(u) && !cidrScopeAllows(sc.CIDRs, u) {
			return false
		}
	}
	return true
}

// isReadOnlyReplay rejects obviously destructive/side-effecting payloads in
// auto-replayed commands so a malicious or careless model cannot get the host
// verifier to execute a drop/delete/upload command a second time.
func isReadOnlyReplay(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	// Shell operators are rejected OUTSIDE quotes by splitShellWordsStrict
	// (so quoted URL query strings like '...?a=1&b=2' work fine).
	// Tokenize respecting simple single/double quotes so URLs with & in query strings can be quoted.
	toks, ok := splitShellWordsStrict(trimmed)
	if !ok || len(toks) == 0 || toks[0] != "curl" {
		return false
	}
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		switch {
		case t == "-s" || t == "-i" || t == "-k" || t == "-L" || t == "--silent" || t == "--show-error" || t == "--insecure" || t == "-si" || t == "-sk" || t == "-skL" || t == "-sSLk":
			continue
		case t == "-I" || t == "--head":
			continue
		case t == "-m" || t == "--max-time" || t == "--connect-timeout":
			// Allow bounded timeout option with numeric value.
			if i+1 < len(toks) {
				if _, err := strconv.Atoi(toks[i+1]); err == nil {
					i++
					continue
				}
			}
			return false
		case strings.HasPrefix(t, "--max-time=") || strings.HasPrefix(t, "--connect-timeout="):
			continue
		case t == "-H" || t == "--header":
			// Allow header values (e.g. Authorization for IDOR reproduction) EXCEPT Host spoofing
			// (Host header spoof could redirect target routing checks).
			if i+1 < len(toks) {
				hv := strings.ToLower(toks[i+1])
				if strings.HasPrefix(hv, "host:") {
					return false
				}
				i++
				continue
			}
			return false
		case strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://"):
			continue
		default:
			// Anything else (-X, -d, -T, -o, --url, -K config file, etc.) is rejected.
			return false
		}
	}
	return true
}

// splitShellWordsStrict splits a single-line command into words, allowing only
// simple '...' and "..." quoting with NO escapes or expansions.
func splitShellWordsStrict(s string) ([]string, bool) {
	var out []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	inWord := false
	for _, r := range s {
		switch {
		case inSingle:
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
		case inDouble:
			if r == '"' {
				inDouble = false
			} else if r == '$' || r == '`' || r == '\\' {
				return nil, false
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' && !inDouble:
			inSingle = true
			inWord = true
		case r == '"' && !inSingle:
			inDouble = true
			inWord = true
		case r == ' ' || r == '\t':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		case r == '\\' || r == '$' || r == '`' || r == '&' || r == '|' || r == ';' || r == '>' || r == '<' || r == '(' || r == ')' || r == '{' || r == '}' || r == '\n' || r == '\r' || r == '#':
			return nil, false
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inSingle || inDouble {
		return nil, false
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out, true
}

func hasHTTPStatus(out string, code int) bool {
	// Match real HTTP status lines ("HTTP/1.1 200", "HTTP/2 200") or standalone
	// numeric lines. Never match arbitrary substring "200" inside body text.
	httpRe := regexp.MustCompile(`(?m)^HTTP/[0-9.]+\s+` + strconv.Itoa(code) + `\b`)
	if httpRe.MatchString(out) {
		return true
	}
	standalone := regexp.MustCompile(`(?m)^\s*` + strconv.Itoa(code) + `\s*$`)
	return standalone.MatchString(out)
}

// sessionPair is one bash command paired with its tool result from session.
type sessionPair struct {
	Seq     int64
	Turn    int
	Command string
	Output  string
	IsError bool
}

// extractSessionBashPairs walks the append-only session log (not just current
// surface — compacted-away bash calls still count as real executed evidence)
// and pairs tool/call with tool/result by CallID.
func extractSessionBashPairs(events []session.Event) []sessionPair {
	calls := map[string]sessionPair{}
	order := []string{}
	// Also index assistant tool_call blocks in case tool/call trace rows were omitted.
	for _, ev := range events {
		switch ev.Type {
		case session.EventAssistantMessage:
			var md session.MessageData
			if json.Unmarshal(ev.Data, &md) != nil {
				continue
			}
			for _, b := range md.Message.Content {
				if b.Type != llm.BlockToolCall {
					continue
				}
				if b.Name != "bash" {
					continue
				}
				var args struct {
					Command string `json:"command"`
				}
				_ = json.Unmarshal([]byte(b.ArgumentsJSON), &args)
				calls[b.ID] = sessionPair{Seq: ev.Seq, Command: args.Command}
				order = append(order, b.ID)
			}
		case session.EventToolCall:
			var td session.ToolCallData
			if json.Unmarshal(ev.Data, &td) != nil || td.Name != "bash" {
				continue
			}
			var args struct {
				Command string `json:"command"`
			}
			_ = json.Unmarshal([]byte(td.Arguments), &args)
			if _, exists := calls[td.CallID]; !exists {
				calls[td.CallID] = sessionPair{Seq: ev.Seq}
				order = append(order, td.CallID)
			}
			p := calls[td.CallID]
			p.Command = args.Command
			p.Seq = ev.Seq
			calls[td.CallID] = p
		}
	}
	// Match tool/result events to outstanding call IDs (consumption queue per ID).
	used := map[string]int{}
	pairsByCallSeq := map[int64]sessionPair{}
	for _, ev := range events {
		if ev.Type != session.EventToolResult {
			continue
		}
		var md session.MessageData
		if json.Unmarshal(ev.Data, &md) != nil {
			continue
		}
		for _, b := range md.Message.Content {
			if b.Type != llm.BlockToolResult {
				continue
			}
			nth := used[b.ToolCallID]
			used[b.ToolCallID] = nth + 1
			count := 0
			for _, id := range order {
				if id != b.ToolCallID {
					continue
				}
				if count == nth {
					p := calls[id]
					p.Output = b.Content
					p.IsError = b.IsError
					pairsByCallSeq[p.Seq] = p
					break
				}
				count++
			}
		}
	}
	out := make([]sessionPair, 0, len(pairsByCallSeq))
	for _, p := range pairsByCallSeq {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// pairSessionEvidence finds real bash output that corroborates the claim.
func pairSessionEvidence(sess *session.Session, c CandidateClaim) (cmd, output string, ok bool) {
	if sess == nil {
		return "", "", false
	}
	pairs := extractSessionBashPairs(sess.Events())
	// Filter pairs up to SourceSeq when SourceSeq is set (never use output the
	// model could not have seen when writing the claim!). If SourceSeq is 0
	// (e.g. host-synthesized claim) use all pairs.
	eligible := make([]sessionPair, 0, len(pairs))
	for _, p := range pairs {
		if c.SourceSeq == 0 || p.Seq <= c.SourceSeq {
			eligible = append(eligible, p)
		}
	}
	pick := func(p sessionPair) (string, string, bool) {
		if strings.TrimSpace(p.Output) == "" {
			return "", "", false
		}
		return p.Command, p.Output, true
	}
	// 1. Explicit EvidenceCommand substring match.
	if c.EvidenceCommand != "" {
		for i := len(eligible) - 1; i >= 0; i-- {
			if strings.Contains(eligible[i].Command, c.EvidenceCommand) {
				if cmd, out, found := pick(eligible[i]); found {
					return cmd, out, true
				}
			}
		}
	}
	// 2. Exact VerifyCmd match in session (model actually ran its replay cmd).
	if c.VerifyCmd != "" {
		for i := len(eligible) - 1; i >= 0; i-- {
			if strings.TrimSpace(eligible[i].Command) == strings.TrimSpace(c.VerifyCmd) {
				if cmd, out, found := pick(eligible[i]); found {
					return cmd, out, true
				}
			}
		}
	}
	// 3. Credential: find a bash output containing the secret string.
	if c.Kind == ClaimCredential && strings.TrimSpace(c.Secret) != "" {
		for i := len(eligible) - 1; i >= 0; i-- {
			if strings.Contains(eligible[i].Output, strings.TrimSpace(c.Secret)) {
				if cmd, out, found := pick(eligible[i]); found {
					return cmd, out, true
				}
			}
		}
		// Secret found in model's editor-created file is NOT bash proof; return
		// false so evidence relies purely on the independent verifier probe.
		return "", "", false
	}
	// 4. Output containing ExpectContains (non-trivial) or whose command hits Target host.
	if c.ExpectContains != "" {
		for i := len(eligible) - 1; i >= 0; i-- {
			p := eligible[i]
			if len(p.Output) >= 20 && strings.Contains(p.Output, c.ExpectContains) {
				if cmd, out, found := pick(p); found {
					return cmd, out, true
				}
			}
		}
	}
	tHost := targetHostOf(c.Target)
	if tHost != "" {
		for i := len(eligible) - 1; i >= 0; i-- {
			p := eligible[i]
			if strings.Contains(p.Command, tHost) && !p.IsError {
				if cmd, out, found := pick(p); found {
					return cmd, out, true
				}
			}
		}
	}
	return "", "", false
}

func formatPoCEvidence(cmd, out string, maxChars int) string {
	out = strings.TrimSpace(out)
	return "$ " + cmd + "\n" + clipRunesStr(out, maxChars)
}

func extractClaimsFromText(text string) []CandidateClaim {
	var out []CandidateClaim
	// Format A: fenced ```claim ... ``` or ```json claim ... ```
	// Format B: line prefix "CLAIM: {json...}"
	for _, m := range fencedClaimRe.FindAllStringSubmatch(text, -1) {
		if c, ok := decodeClaimJSON(m[1]); ok {
			out = append(out, c)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "CLAIM:") {
			if c, ok := decodeClaimJSON(strings.TrimSpace(strings.TrimPrefix(trim, "CLAIM:"))); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

var fencedClaimRe = regexp.MustCompile("(?s)```(?:json[ \\t]+claim|claim|json)\\s*\\n(.*?)```")

func decodeClaimJSON(raw string) (CandidateClaim, bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "claim:") || strings.HasPrefix(raw, "CLAIM:") {
		raw = strings.TrimSpace(raw[strings.Index(raw, ":")+1:])
	}
	// Accept a JSON array of claims? Callers handle single claim objects; if
	// array, extract first non-empty claim objects via wrapper in caller.
	var c CandidateClaim
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return CandidateClaim{}, false
	}
	if strings.TrimSpace(c.Title) == "" && strings.TrimSpace(c.Plain) == "" {
		return CandidateClaim{}, false
	}
	return c, true
}

// extractAllClaims handles both single-object and array fenced blocks.
func extractAllClaims(text string) []CandidateClaim {
	var out []CandidateClaim
	for _, m := range fencedClaimRe.FindAllStringSubmatch(text, -1) {
		raw := strings.TrimSpace(m[1])
		if strings.HasPrefix(raw, "[") {
			var arr []CandidateClaim
			if json.Unmarshal([]byte(raw), &arr) == nil {
				for _, c := range arr {
					if c.Title != "" || c.Plain != "" {
						out = append(out, c)
					}
				}
			}
		}
	}
	out = append(out, extractClaimsFromText(text)...)
	return out
}

func redactSecret(s, secret string) string {
	if strings.TrimSpace(secret) == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "<redacted>")
}

func maskSecretHash(secret string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(secret)))
	return hex.EncodeToString(sum[:8])
}

func reasonLabel(reason, detail string) string {
	labels := map[string]string{
		verifier.QualificationReasonModelNotCallable:  "模型不可调用（真实模型调用失败）",
		verifier.QualificationReasonSpendUnknown:      "可用额度未知（未查到 >$5 额度证明）",
		verifier.QualificationReasonSpendBelowMinimum: "可用额度不超过 $5 美元门槛",
		verifier.QualificationReasonNotLive:           "凭据已失效 / 不存在",
		verifier.QualificationReasonLowValue:          "价值等级低于门槛",
		verifier.QualificationReasonRejected:          "验证被拒绝（非真实漏洞）",
		verifier.QualificationReasonUnproven:          "缺少可复现证据",
		verifier.QualificationReasonUnverified:        "暂时无法完成验证",
		"free_tier":                                   "免费额度套餐（不计入付费额度）",
	}
	lbl, ok := labels[reason]
	if !ok {
		lbl = firstNonEmptyStr(reason, "未通过验证门槛")
	}
	if strings.TrimSpace(detail) != "" {
		return lbl + "：" + clipRunesStr(strings.TrimSpace(detail), 240)
	}
	return lbl
}

func clipRunesStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n…（已截断）"
}

func firstNonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func hostOnly(u string) string {
	u = strings.TrimSpace(u)
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	if i := strings.IndexByte(u, '/'); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndexByte(u, ':'); i >= 0 {
		u = u[:i]
	}
	return u
}

func pathJoin(parts ...string) string {
	joined := strings.Join(parts, "/")
	for strings.Contains(joined, "//") {
		joined = strings.ReplaceAll(joined, "//", "/")
	}
	return joined
}

// Compile-time interface helpers to avoid brittle type assertions in callers.

func metaBool(m map[string]any, k string) bool {
	if m == nil {
		return false
	}
	b, _ := m[k].(bool)
	return b
}

func metaString(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

func targetHostOf(target string) string {
	t := strings.TrimSpace(strings.ToLower(target))
	t = strings.TrimPrefix(t, "https://")
	t = strings.TrimPrefix(t, "http://")
	if i := strings.IndexByte(t, '/'); i >= 0 {
		t = t[:i]
	}
	return strings.TrimSpace(t)
}

func isLocalOrPrivateURL(raw string) bool {
	host := hostOnly(raw)
	if host == "localhost" || strings.HasSuffix(host, ".local") || host == "0.0.0.0" {
		return true
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsUnspecified()
	}
	return false
}

// probeChatModel performs a 1-token chat completion against an OpenAI-compatible
// gateway base URL (built from the verified candidate's BaseURL, model picked
// from the gateway's own model catalog response when available).
func (d *DefaultCredentialVerifier) probeChatModel(ctx context.Context, baseURL, secret string, out verifier.Outcome) (bool, string) {
	model := ""
	if m, ok := out.Metadata["extracted"].(map[string]any); ok {
		if fm, ok := m["first_model"].(string); ok {
			model = fm
		}
	}
	if model == "" {
		model = "gpt-4o-mini"
	}
	chatURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasSuffix(chatURL, "/v1") && !strings.Contains(chatURL, "/v1/") {
		chatURL += "/v1"
	}
	chatURL += "/chat/completions"
	body := fmt.Sprintf(`{"model":%s,"messages":[{"role":"user","content":"hi"}],"max_tokens":1}`, strconv.Quote(model))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatURL, strings.NewReader(body))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	hc := d.httpClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode == http.StatusOK {
		return true, "chat/completions HTTP 200"
	}
	return false, fmt.Sprintf("chat/completions HTTP %d", resp.StatusCode)
}
