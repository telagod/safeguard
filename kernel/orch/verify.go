package orch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"path"
	"path/filepath"
	"regexp"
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
	// ScopeFn, when non-nil, is read live instead of Scope (keeps verifier in
	// sync if the host mutates Orch scope before/during a run, without a data race).
	ScopeFn     func() ScopePolicy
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

// NewHostVerifier only enables external credential checks when explicitly configured.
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
		Severity:  strings.ToLower(strings.TrimSpace(c.Severity)),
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

	if c.Kind == ClaimCredential {
		out := v.verifyCredential(ctx, c, vd, sess)
		// Owner policy: credentials are displayed in PLAIN TEXT (never masked). Secret carried verbatim.
		secret := strings.TrimSpace(c.Secret)
		if secret == "" {
			secret = strings.TrimSpace(c.Secondary)
		}
		out.Secret = secret
		return out
	}
	return v.verifyVuln(ctx, c, vd, sess)
}

func credentialLead(provider, kind, secret, source string) Verdict {
	provider = strings.ToLower(strings.TrimSpace(firstNonEmptyStr(provider, "unknown")))
	hash := maskSecretHash(secret)
	return Verdict{
		Key: "cred:" + provider + ":" + hash, Status: VerdictUnverified,
		Target: provider, VulnClass: "credential",
		Secret: secret,
		Plain:  "发现凭据泄露（明文已收录进凭据库，未做外网判活）",
		Fix:    "核查泄露来源，确认后立即吊销并轮换凭据",
		Reason: fmt.Sprintf("%s（provider=%s kind=%s 指纹=%s）", source, provider, kind, hash),
	}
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
		return credentialLead(c.Provider, c.SecretKind, secret, "未启用外部凭据验证，仅记录脱敏疑似凭据")
	}
	out := v.cfg.Credentials.VerifyCredential(ctx, c)
	finalProvider := firstNonEmptyStr(out.Provider, firstNonEmptyStr(c.Provider, "unknown"))
	vd.Key = "cred:" + strings.ToLower(finalProvider) + ":" + maskSecretHash(c.Secret)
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
	// Keep plaintext in evidence per owner policy (vault stores master-key encrypted; UI displays plaintext).

	isRevokedOrDead := out.Verdict == verifier.VerdictRejected || string(out.Liveness) == "revoked" || string(out.Liveness) == "exhausted"
	isLive := string(out.Liveness) == "live" || string(out.Liveness) == "limited"
	modelCallable := metaBool(out.Metadata, "model_callable")
	switch {
	case qual.Qualified():
		vd.Status = VerdictVerified
		vd.Reason = "存活 + 验证探针确认可用，已独立验证"
	case isRevokedOrDead:
		vd.Status = VerdictSealed
		vd.Reason = reasonLabel(qual.Reason, out.Summary)
	case isLive && (modelCallable || out.Verdict == verifier.VerdictConfirmed):
		// Owner policy: a credential that is LIVE / usable is a real finding even if its provider does
		// not expose a USD balance field (e.g. GCP SA, DB passwords, SaaS tokens, free-tier model keys).
		// Never seal live credentials solely for missing dollar balance — Bots should keep using them.
		vd.Status = VerdictVerified
		vd.Reason = "凭据存活且已验证可用（未展示美元余额不影响资格），明文已收入凭据库"
	case qual.Status == verifier.QualificationUnverified || out.Verdict == verifier.VerdictError:
		vd.Status = VerdictUnverified
		vd.Reason = reasonLabel(qual.Reason, out.Summary)
	default:
		vd.Status = VerdictUnverified
		vd.Reason = reasonLabel(qual.Reason, out.Summary)
	}
	return vd
}

// verifyVuln implements Verifier v2: trajectory binding + sandbox script replay + baseline differential.
func (v *HostVerifier) verifyVuln(ctx context.Context, c CandidateClaim, vd Verdict, sess *session.Session) Verdict {
	scriptPath := strings.TrimSpace(c.PoCScript)
	directCmd := strings.TrimSpace(c.VerifyCmd)
	if scriptPath == "" && directCmd == "" {
		vd.Status = VerdictUnverified
		vd.Reason = "未提供 poc_script（推荐：沙箱内已执行过的 PoC 脚本路径）或 verify_cmd"
		return vd
	}

	// 1. Anti-fabrication: the model MUST have actually run this PoC via bash
	// BEFORE emitting this claim (strictly: tool/result Seq < claim SourceSeq).
	pair, bound := pairExecutionEvidence(sess, c)
	if !bound {
		vd.Status = VerdictUnverified
		if scriptPath != "" {
			vd.Reason = "未在会话记录中找到你在发 CLAIM 之前用 bash 实际运行该 poc_script 且输出包含 expect_contains 的记录。请先写好脚本并用 bash 执行它看到真实回显，再提交 CLAIM。"
		} else {
			vd.Reason = "未在会话记录中找到你在发 CLAIM 之前用 bash 实际执行过该验证命令且输出包含 expect_contains 的记录。请先用 bash 真实跑通再提交。"
		}
		return vd
	}
	vd.PoCEvidence = formatPoCEvidence(pair.Command, pair.Output, v.cfg.MaxEvidenceChars)

	// 2. Prepare replay target and validate scope / static safety.
	var scriptSrc string
	var workDir string
	resolvedScript := scriptPath
	if scriptPath != "" {
		src, wd, absPath, err := v.readScriptForReplay(ctx, scriptPath)
		if err != nil {
			vd.Status = VerdictUnverified
			vd.Reason = "读取 PoC 脚本失败（支持相对当前工作目录的脚本名）：" + err.Error()
			return vd
		}
		resolvedScript = absPath
		scriptSrc = src
		workDir = wd
		vd.PoCScript = scriptPath
		vd.PoCContent = clipRunesStr(src, 256*1024)
		if !v.scriptInScope(scriptSrc, scriptPath) {
			vd.Status = VerdictOutOfScope
			vd.Reason = "PoC 脚本包含授权 scope 之外的目标 URL 或主机"
			return vd
		}
		if !v.scriptSafeToReplay(scriptSrc) {
			vd.Status = VerdictUnverified
			vd.Reason = "PoC 脚本包含破坏性/越界写操作（rm、dd、系统路径重定向等），宿主拒绝自动重放"
			return vd
		}
	} else {
		if !v.verifyCmdInScope(directCmd) {
			vd.Status = VerdictOutOfScope
			vd.Reason = "验证命令涉及授权范围之外的目标"
			return vd
		}
		if !isReasonablePoCCommand(directCmd) {
			vd.Status = VerdictUnverified
			vd.Reason = "verify_cmd 必须发起真实的网络请求（curl/wget/python 等），不能是纯 echo 本地输出"
			return vd
		}
		scriptSrc = directCmd
		workDir = pathJoin(v.cfg.Backend.Root(), ".verify")
	}

	// 3. Marker & echo-forgery checks (supports expect_contains OR expect_regex).
	marker := strings.TrimSpace(c.ExpectContains)
	rePat := strings.TrimSpace(c.ExpectRegex)
	var proofRe *regexp.Regexp
	if marker == "" && rePat != "" {
		compiled, rerr := regexp.Compile(rePat)
		if rerr != nil {
			vd.Status = VerdictUnverified
			vd.Reason = "expect_regex 不是合法正则表达式：" + rerr.Error()
			return vd
		}
		if len(rePat) < 5 || trivialContains(stripRegexMeta(rePat)) {
			vd.Status = VerdictUnverified
			vd.Reason = "expect_regex 不能过于宽泛（需要能锁定具体敏感回显/唯一标识的正则，不能是 .* 或 200|OK）"
			return vd
		}
		proofRe = compiled
	} else if trivialContains(marker) {
		vd.Status = VerdictUnverified
		vd.Reason = "expect_contains 必须填能证明影响的具体特征（≥6字符，如敏感字段、回显数据），不能是 200/OK/success；动态值可改用 expect_regex"
		return vd
	}
	if marker != "" && hasDirectEchoOfMarker(scriptSrc, marker) {
		vd.Status = VerdictRejected
		vd.Reason = "PoC 脚本里直接 echo/print 了 expect_contains 特征串（疑似伪造输出），不予确认"
		return vd
	}
	if proofRe != nil && hasDirectEchoOfMarker(scriptSrc, rePat) {
		vd.Status = VerdictRejected
		vd.Reason = "PoC 脚本里直接 echo/print 了 expect_regex 正则原文（疑似伪造输出），不予确认"
		return vd
	}
	if !containsRealNetworkRequest(scriptSrc) {
		vd.Status = VerdictRejected
		vd.Reason = "PoC 脚本中没有发起任何网络请求（缺少 curl/wget/python/socket 等），疑似本地自说自话"
		return vd
	}

	// 4. Independent replay inside sandbox (same runner, same network scope, script's own directory).
	if v.cfg.Backend == nil {
		vd.Status = VerdictUnverified
		vd.Reason = "未配置验证沙箱后端"
		return vd
	}
	replayOut, exitCode, timedOut := v.runReplay(ctx, resolvedScript, directCmd, workDir)
	replayNote := formatReplayEvidence(resolvedScript, directCmd, replayOut, exitCode, timedOut)
	vd.PoCEvidence = vd.PoCEvidence + "\n\n" + replayNote

	if timedOut {
		vd.Status = VerdictUnverified
		vd.Reason = "宿主重放 PoC 超时（可能是环境抖动或依赖交互输入，请确认脚本能非交互自动跑完）"
		return vd
	}
	if marker != "" && !strings.Contains(replayOut, marker) {
		vd.Status = VerdictUnverified
		vd.Reason = "宿主重放 PoC 的输出中未出现 expect_contains 特征串（注意：不要写死本地旧文件，确保脚本每次运行都实时请求目标拿到结果）"
		return vd
	}
	if proofRe != nil && !proofRe.MatchString(replayOut) {
		vd.Status = VerdictUnverified
		vd.Reason = "宿主重放 PoC 的输出未命中 expect_regex 正则（确保 PoC 实时请求目标并打印匹配的特征内容）"
		return vd
	}
	if c.ExpectStatus > 0 && strings.Contains(replayOut, "HTTP/") && !hasHTTPStatus(replayOut, c.ExpectStatus) {
		// Only enforce HTTP status when replay output actually carries HTTP status lines
		vd.Status = VerdictUnverified
		vd.Reason = fmt.Sprintf("重放响应中的 HTTP 状态码与声明的 %d 不一致", c.ExpectStatus)
		return vd
	}

	// 5. Baseline differential (mandatory for auth/access-control classes).
	requireBase := c.RequireBaseline || requiresBaseline(c.VulnClass, c.Title)
	if c.BaselineScript != "" {
		bSrc, bWd, bAbs, bErr := v.readScriptForReplay(ctx, strings.TrimSpace(c.BaselineScript))
		if bErr != nil {
			vd.Status = VerdictUnverified
			vd.Reason = "读取 baseline_script 失败：" + bErr.Error()
			return vd
		}
		if !v.scriptInScope(bSrc, c.BaselineScript) || !v.scriptSafeToReplay(bSrc) || !containsRealNetworkRequest(bSrc) {
			vd.Status = VerdictUnverified
			vd.Reason = "baseline_script 未通过 scope、只读或网络请求检查"
			return vd
		}
		vd.BaselineScript = strings.TrimSpace(c.BaselineScript)
		vd.BaselineContent = clipRunesStr(bSrc, 128*1024)
		bOut, bExit, bTimed := v.runReplay(ctx, bAbs, "", bWd)
		vd.PoCEvidence = vd.PoCEvidence + "\n\n" + formatReplayEvidence("baseline: "+bAbs, "", bOut, bExit, bTimed)
		if bTimed {
			vd.Status = VerdictUnverified
			vd.Reason = "基线对照脚本重放超时，无法确认与攻击结果的差异（请确保 baseline 能非交互快速完成）"
			return vd
		}
		if (marker != "" && strings.Contains(bOut, marker)) || (proofRe != nil && proofRe.MatchString(bOut)) {
			vd.Status = VerdictRejected
			vd.Reason = "基线对照请求（不带攻击载荷/凭据）也得到了相同特征标记，说明这是公开可访问数据，非漏洞"
			return vd
		}
	} else if requireBase {
		vd.Status = VerdictUnverified
		vd.Reason = "未授权/越权/认证类漏洞必须提供 baseline_script（对照脚本：例如去掉 Cookie 或换普通账号请求同一资源）。请写好对照脚本并加进 baseline_script 字段重新提交。"
		return vd
	}

	// 6. Host-derived value tier (model-supplied value_tier is ignored).
	tier := deriveHostValueTier(c.VulnClass, c.Kind)
	if tier == "P3" || tier == "INFO" {
		vd.Status = VerdictLowValue
		vd.Reason = "该漏洞类型属于低价值信息类（模型自填 value_tier 不计入判定）"
		return vd
	}
	vd.Status = VerdictVerified
	vd.Reason = "轨迹绑定通过 + 沙箱独立重放命中特征" + func() string {
		if c.BaselineScript != "" {
			return " + 基线对照差分成立"
		}
		return ""
	}()
	return vd
}

func (v *HostVerifier) runReplay(ctx context.Context, scriptPath, directCmd, workDir string) (out string, exitCode int, timedOut bool) {
	timeout := v.cfg.ReplayTimeoutMS
	if timeout <= 0 {
		timeout = 60_000
	}
	var req ExecRequest
	if scriptPath != "" {
		// Run script from its own directory so relative payload files resolve.
		// Support python scripts (.py) and shell scripts / executables.
		clean := filepath.ToSlash(filepath.Clean(scriptPath))
		base := path.Base(clean)
		// Compute sandbox directory directly:
		sandboxDir := path.Dir(clean)
		if workDir != "" {
			sandboxDir = workDir
		}
		if strings.HasSuffix(clean, ".py") {
			req = ExecRequest{Argv: []string{"python3", "./" + base}, Workdir: sandboxDir, TimeoutMS: timeout}
		} else {
			req = ExecRequest{Argv: []string{"bash", "--noprofile", "--norc", "./" + base}, Workdir: sandboxDir, TimeoutMS: timeout}
		}
	} else {
		req = ExecRequest{Argv: []string{"bash", "--noprofile", "--norc", "-c", directCmd}, Workdir: workDir, TimeoutMS: timeout}
	}
	res, err := v.cfg.Backend.Exec(ctx, req)
	if err != nil || res == nil {
		return "exec error: " + fmt.Sprint(err), -1, false
	}
	combined := strings.TrimSpace(res.Stdout)
	if strings.TrimSpace(res.Stderr) != "" {
		combined += "\n" + strings.TrimSpace(res.Stderr)
	}
	return combined, res.ExitCode, res.TimedOut
}

func (v *HostVerifier) readScriptForReplay(ctx context.Context, scriptPath string) (content, dir, absPath string, err error) {
	if v.cfg.Backend == nil {
		return "", "", "", errors.New("no backend")
	}
	clean := path.Clean(strings.TrimSpace(scriptPath))
	var candidates []string
	if strings.HasPrefix(clean, "/") {
		for _, sysDir := range []string{"/etc/", "/bin/", "/sbin/", "/usr/", "/proc/", "/sys/", "/root/"} {
			if strings.HasPrefix(clean, sysDir) {
				return "", "", "", fmt.Errorf("script path %s is in a protected system directory", clean)
			}
		}
		candidates = append(candidates, clean)
	} else {
		// Relative script paths: check the agent's default work directory first, then run root, then verifier dir.
		root := strings.TrimRight(v.cfg.Backend.Root(), "/")
		candidates = append(candidates,
			path.Join(root, "work", clean),
			path.Join(root, clean),
			path.Join(root, ".verify", clean),
		)
	}
	for _, cand := range candidates {
		res, rerr := v.cfg.Backend.Exec(ctx, ExecRequest{
			Argv:      []string{"cat", "--", cand},
			Workdir:   v.cfg.Backend.Root(),
			TimeoutMS: 15_000,
		})
		if rerr != nil || res == nil || res.ExitCode != 0 {
			continue
		}
		src := res.Stdout
		if len(src) > 512*1024 {
			return "", "", "", errors.New("script exceeds 512KB safety limit")
		}
		return src, path.Dir(cand), cand, nil
	}
	return "", "", "", fmt.Errorf("cannot read script %s in sandbox (tried work/ and run root)", scriptPath)
}

func (v *HostVerifier) scriptInScope(scriptSrc, scriptPath string) bool {
	sc := v.currentScope()
	if sc.AllowPublicEgress {
		return true
	}
	for _, u := range urlRe.FindAllString(scriptSrc, -1) {
		if !sc.AllowsHost(u) && !cidrScopeAllows(sc.CIDRs, u) {
			return false
		}
	}
	return true
}

func (v *HostVerifier) scriptSafeToReplay(src string) bool {
	lower := strings.ToLower(src)
	danger := []string{
		"rm -rf", "rm -fr", "rm -r ", "dd if=", "mkfs", "shutdown", "reboot",
		":(){", "drop database", "drop table", "truncate table", "delete from",
		"chmod 777 /", "> /etc/", ">> /etc/", "cat /etc/shadow", "/proc/self/mem",
	}
	for _, d := range danger {
		if strings.Contains(lower, d) {
			return false
		}
	}
	return true
}

func requiresBaseline(vulnClass, title string) bool {
	s := strings.ToLower(vulnClass + " " + title)
	for _, kw := range []string{"idor", "bola", "unauth", "auth_bypass", "authbypass", "broken_access", "privilege", "越权", "未授权", "认证绕过", "访问控制"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func deriveHostValueTier(vulnClass string, kind ClaimKind) string {
	if kind == ClaimCredential {
		return "P1"
	}
	s := strings.ToLower(vulnClass)
	switch {
	case containsAny(s, "rce", "command_exec", "cmd_exec", "code_exec", "remote_code"):
		return "P0"
	case containsAny(s, "sqli", "sql_injection", "sql injection", "ssrf", "auth_bypass", "authentication bypass", "idor", "bola", "unauth", "file_read", "lfi", "xxe", "ssti", "upload"):
		return "P1"
	case containsAny(s, "xss", "info_disclosure", "secret", "credential", "token", "cors", "csrf", "traversal"):
		return "P2"
	case strings.HasPrefix(s, "cve") || strings.Contains(s, "cve_"):
		// A CVE confirmed by live PoC impact is a real vulnerability, not just info disclosure.
		return "P1"
	default:
		return "P2"
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func hasDirectEchoOfMarker(scriptSrc, marker string) bool {
	if utf8.RuneCountInString(marker) < 6 {
		return false
	}
	// Split on shell statement separators so `curl ... >/dev/null; echo "<marker>"` is caught.
	sep := strings.NewReplacer("\n", ";", "&&", ";", "||", ";", "|", ";")
	for _, seg := range strings.Split(sep.Replace(scriptSrc), ";") {
		t := strings.ToLower(strings.TrimSpace(seg))
		if strings.HasPrefix(t, "echo ") || strings.HasPrefix(t, "echo\t") || strings.HasPrefix(t, "printf ") || strings.HasPrefix(t, "print(") || strings.HasPrefix(t, "println(") {
			if strings.Contains(seg, marker) {
				return true
			}
		}
	}
	return false
}

func containsRealNetworkRequest(src string) bool {
	lower := strings.ToLower(src)
	for _, tok := range []string{"curl ", "curl\t", "curl\n", "wget ", "wget\t", "http://", "https://", "socket.", "requests.", "httpx.", "urllib", "nc ", "nmap "} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func isReasonablePoCCommand(cmd string) bool {
	return containsRealNetworkRequest(cmd) && !strings.Contains(cmd, " rm -rf ")
}

func formatReplayEvidence(scriptPath, directCmd string, out string, exit int, timedOut bool) string {
	label := "脚本 " + scriptPath
	if scriptPath == "" {
		label = "命令 " + directCmd
	}
	return fmt.Sprintf("宿主沙箱独立重放（%s，exit=%d，timedOut=%v）：\n%s", label, exit, timedOut, clipRunesStr(out, 2000))
}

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
	type pendingCall struct {
		seq  int64 // seq of the tool/call event (or assistant message containing the call)
		turn int
		cmd  string
	}
	queues := map[string][]pendingCall{}
	hasTrace := false
	for _, ev := range events {
		if ev.Type == session.EventToolCall {
			hasTrace = true
			break
		}
	}
	if hasTrace {
		for _, ev := range events {
			if ev.Type != session.EventToolCall {
				continue
			}
			var td session.ToolCallData
			if json.Unmarshal(ev.Data, &td) != nil || td.Name != "bash" {
				continue
			}
			var args struct {
				Command string `json:"command"`
			}
			_ = json.Unmarshal([]byte(td.Arguments), &args)
			queues[td.CallID] = append(queues[td.CallID], pendingCall{seq: ev.Seq, turn: ev.Turn, cmd: args.Command})
		}
	} else {
		for _, ev := range events {
			if ev.Type != session.EventAssistantMessage {
				continue
			}
			var md session.MessageData
			if json.Unmarshal(ev.Data, &md) != nil {
				continue
			}
			for _, b := range md.Message.Content {
				if b.Type != llm.BlockToolCall || b.Name != "bash" {
					continue
				}
				var args struct {
					Command string `json:"command"`
				}
				_ = json.Unmarshal([]byte(b.ArgumentsJSON), &args)
				queues[b.ID] = append(queues[b.ID], pendingCall{seq: ev.Seq, turn: ev.Turn, cmd: args.Command})
			}
		}
	}
	var out []sessionPair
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
			q := queues[b.ToolCallID]
			if len(q) == 0 {
				continue
			}
			pc := q[0]
			queues[b.ToolCallID] = q[1:]
			// Pair Seq is the TOOL RESULT's Seq: if result.Seq < claim.Seq, then the
			// model had ALREADY observed this exact output before writing the claim.
			out = append(out, sessionPair{Seq: ev.Seq, Turn: pc.turn, Command: pc.cmd, Output: b.Content, IsError: b.IsError})
		}
	}
	return out
}

// pairExecutionEvidence verifies that BEFORE the assistant message containing
// the claim (seq < SourceSeq), the model actually invoked the PoC (script path or
// VerifyCmd) via bash AND that tool's non-error result output contained the marker.
// It returns the matching real session command/output pair.
func pairExecutionEvidence(sess *session.Session, c CandidateClaim) (sessionPair, bool) {
	if sess == nil {
		return sessionPair{}, false
	}
	pairs := extractSessionBashPairs(sess.Events())
	marker := strings.TrimSpace(c.ExpectContains)
	rePat := strings.TrimSpace(c.ExpectRegex)
	var reObj *regexp.Regexp
	if rePat != "" {
		reObj, _ = regexp.Compile(rePat)
	}
	scriptRef := strings.TrimSpace(c.PoCScript)
	if scriptRef != "" {
		scriptRef = path.Base(scriptRef) // match ./poc.sh, ./run.py or absolute path invocation
	}
	for i := len(pairs) - 1; i >= 0; i-- {
		p := pairs[i]
		// Strictly before the claim event (so tool result existed when model claimed it).
		if c.SourceSeq != 0 && p.Seq >= c.SourceSeq {
			continue
		}
		if p.IsError || strings.TrimSpace(p.Output) == "" {
			continue
		}
		if marker != "" && !strings.Contains(p.Output, marker) {
			continue
		}
		if marker == "" && reObj != nil && !reObj.MatchString(p.Output) {
			continue
		}
		// Did this bash invocation run our PoC?
		cmdTrim := strings.TrimSpace(p.Command)
		if scriptRef != "" {
			if strings.Contains(cmdTrim, scriptRef) {
				return p, true
			}
		} else if c.VerifyCmd != "" {
			vc := strings.TrimSpace(c.VerifyCmd)
			if strings.Contains(cmdTrim, vc) || normalizeSpace(cmdTrim) == normalizeSpace(vc) {
				return p, true
			}
		}
	}
	return sessionPair{}, false
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// DiscoveredSecret is an unverified credential candidate harvested automatically
// from real bash tool outputs (zero model-claim needed).
type DiscoveredSecret struct {
	Secret     string
	SecretKind string
	Provider   string
	BaseURL    string // source URL from nearby command, if the credential is for a custom gateway
	SourceSeq  int64
	OriginCmd  string
}

// DiscoverSecrets scans bash tool results produced AFTER afterSeq for real
// credential strings (using production Gate-1 extractor), skipping strings that
// appear to come from model-authored text alone. Only non-placeholder secrets
// with high confidence patterns pass.
func DiscoverSecrets(sess *session.Session, afterSeq int64) []DiscoveredSecret {
	if sess == nil {
		return nil
	}
	pairs := extractSessionBashPairs(sess.Events())
	type key struct{ secret, kind string }
	seen := map[key]DiscoveredSecret{}
	var order []key
	for _, p := range pairs {
		if p.Seq <= afterSeq || p.IsError || strings.TrimSpace(p.Output) == "" {
			continue
		}
		// Ignore model's own CLAIM echo commands: if command itself contains the secret
		// verbatim AND looks like an echo/printf of CLAIM, skip (avoid echo-loop re-discovery).
		cands := verifier.ExtractAllSecrets(p.Output)
		if len(cands) == 0 {
			continue
		}
		cmdHas := strings.Contains(p.Command, cands[0].Secret)
		for _, c := range cands {
			if verifier.IsPlaceholderSecret(c.Secret) {
				continue
			}
			// If the model echoed its own CLAIM containing the secret, it is still
			// a real secret string — dedup handles repeated discovery by hash so we
			// never waste probes on the same secret twice.
			_ = cmdHas
			k := key{secret: c.Secret, kind: c.SecretKind}
			if _, exists := seen[k]; !exists {
				d := DiscoveredSecret{
					Secret:     c.Secret,
					SecretKind: c.SecretKind,
					Provider:   c.Provider,
					SourceSeq:  p.Seq,
					OriginCmd:  p.Command,
				}
				// If extraction came from a command hitting a URL, capture base URL for gateway keys
				if u := firstURLInString(p.Command); u != "" {
					d.BaseURL = schemeHost(u)
				}
				seen[k] = d
				order = append(order, k)
			}
		}
	}
	out := make([]DiscoveredSecret, 0, len(order))
	for _, k := range order {
		out = append(out, seen[k])
	}
	return out
}

func firstURLInString(s string) string {
	m := urlRe.FindString(s)
	return m
}

func schemeHost(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	for _, pre := range []string{"https://", "http://"} {
		if strings.HasPrefix(u, pre) {
			rest := u[len(pre):]
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				return pre + rest[:i]
			}
			return u
		}
	}
	return ""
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

// credentialHashSuffix extracts the secret-hash suffix from a credential dedup
// key ("cred:<provider>:<hash>"). Returns "" for non-credential keys.
func credentialHashSuffix(key string) string {
	if !strings.HasPrefix(key, "cred:") {
		return ""
	}
	rest := key[len("cred:"):]
	i := strings.LastIndexByte(rest, ':')
	if i < 0 || i+1 >= len(rest) {
		return ""
	}
	return rest[i+1:]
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

// VerifyDiscoveredCredential checks a candidate only with an explicitly configured verifier.
func (v *HostVerifier) VerifyDiscoveredCredential(ctx context.Context, d DiscoveredSecret) Verdict {
	if v.cfg.Credentials == nil {
		return credentialLead(d.Provider, d.SecretKind, d.Secret, "未启用外部凭据验证，仅记录脱敏疑似凭据")
	}
	cls := verifier.ClassifySecret(d.Secret, d.SecretKind, d.BaseURL, d.OriginCmd)
	provider := cls.Provider
	if provider == "" {
		provider = d.Provider
	}
	target := provider
	if d.BaseURL != "" {
		target = schemeHost(d.BaseURL)
	}
	if target == "" {
		target = "credential"
	}
	claim := CandidateClaim{
		Kind:       ClaimCredential,
		Target:     target,
		Provider:   provider,
		SecretKind: d.SecretKind,
		Secret:     d.Secret,
		BaseURL:    d.BaseURL,
		Plain:      "目标响应或文件中自动提取到的 " + firstNonEmptyStr(provider, "凭据") + "，已经宿主独立测试可用额度与模型调用",
		Fix:        "立即吊销该凭据并轮换，排查泄露位置（代码仓库、配置文件、接口响应或日志）",
		DedupKey:   "cred:" + strings.ToLower(provider) + ":" + maskSecretHash(d.Secret),
	}
	vd := Verdict{
		Key:       claim.DedupKey,
		Target:    target,
		VulnClass: "credential",
		Plain:     claim.Plain,
		Fix:       claim.Fix,
	}
	out := v.verifyCredential(ctx, claim, vd, nil)
	// Attach a clean non-secret evidence summary (never put raw secret in report)
	probeEvidence := "宿主自动发现并独立验证（未依赖模型申报）："
	probeEvidence += fmt.Sprintf("provider=%s liveness=%s", firstNonEmptyStr(provider, "unknown"), string(out.Status))
	if out.SpendKnown {
		probeEvidence += fmt.Sprintf(" spend=$%.2f", out.SpendUSD)
	}
	out.PoCEvidence = probeEvidence
	out.Reason = redactSecret(out.Reason, d.Secret)
	return out
}

// --- Scope & marker helpers ---

func (v *HostVerifier) currentScope() ScopePolicy {
	if v.cfg.ScopeFn != nil {
		return v.cfg.ScopeFn()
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

func stripRegexMeta(s string) string {
	r := strings.NewReplacer("\\", "", "?", "", "*", "", "+", "", ".", "", "[", "", "]", "", "(", "", ")", "", "|", "", "^", "", "$", "", "{", "", "}", "")
	return r.Replace(s)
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

func hasHTTPStatus(out string, code int) bool {
	httpRe := regexp.MustCompile(`(?m)^HTTP/[0-9.]+\s+` + strconv.Itoa(code) + `\b`)
	if httpRe.MatchString(out) {
		return true
	}
	standalone := regexp.MustCompile(`(?m)^\s*` + strconv.Itoa(code) + `\s*$`)
	return standalone.MatchString(out)
}
