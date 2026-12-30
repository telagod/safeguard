package orch

import (
	"os"
	"sort"
	"strconv"
	"strings"
)

// ClaimKind identifies how a candidate claim is proven.
type ClaimKind string

const (
	ClaimVuln       ClaimKind = "vuln"       // non-credential vulnerability / exposure
	ClaimCredential ClaimKind = "credential" // credential / API key
)

// CandidateClaim is a structured claim block extracted from the agent's
// messages (CLAIM: {...} or fenced ```json claim). Claims are NEVER trusted on
// their own — evidence pairing and independent verification must pass.
type CandidateClaim struct {
	Kind      ClaimKind `json:"kind"`
	Target    string    `json:"target"`               // host:port or URL or asset
	VulnClass string    `json:"vuln_class,omitempty"` // e.g. unauth_access, sqli, idor, secret
	Location  string    `json:"location,omitempty"`   // root-cause endpoint/parameter/variable
	Title     string    `json:"title"`                // short title (used as dedup input fallback)
	Plain     string    `json:"plain"`                // one-sentence plain-language description (Chinese)
	Fix       string    `json:"fix,omitempty"`        // one-sentence remediation
	Severity  string    `json:"severity,omitempty"`   // critical|high|medium|low
	ValueTier string    `json:"value_tier,omitempty"`

	// Vuln PoC verification fields. Supports multi-step HTTP flows, auth headers,
	// POST bodies, and custom Python/curl scripts — verified by sandbox replay +
	// baseline differential + real session execution binding:
	//
	// PoCScript is the sandbox path of a script the model ALREADY created and
	// executed via bash (e.g. /workspace/i3/work/poc.sh or poc.py).
	// Backward-compatible: when PoCScript is empty and VerifyCmd is set, VerifyCmd
	// is run directly — subject to the same trajectory binding rule.
	PoCScript       string `json:"poc_script,omitempty"`
	BaselineScript  string `json:"baseline_script,omitempty"` // control script path (required for auth/IDOR/unauth classes)
	VerifyCmd       string `json:"verify_cmd,omitempty"`      // fallback direct command when PoCScript is empty
	ExpectStatus    int    `json:"expect_status,omitempty"`   // optional HTTP status that must appear in replay
	ExpectContains  string `json:"expect_contains,omitempty"` // primary proof marker (must appear in replay, and NOT in baseline)
	ExpectRegex     string `json:"expect_regex,omitempty"`    // alternative proof regex (must match replay, and NOT baseline; useful for dynamic tokens/uids/keys)
	RequireBaseline bool   `json:"require_baseline,omitempty"`
	MinConfidence   string `json:"-"`

	// For credential claims:
	Secret       string `json:"secret,omitempty"`
	SecretKind   string `json:"secret_kind,omitempty"`
	Provider     string `json:"provider,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	Secondary    string `json:"secondary,omitempty"`
	SessionToken string `json:"session_token,omitempty"`

	// EvidenceCommand matches which earlier bash command(s) in the session
	// produced the proof. Empty = evidence paired from VerifyCmd or latest
	// matching bash command whose output contains ExpectContains / the secret.
	EvidenceCommand string `json:"evidence_command,omitempty"`

	// DedupKey is computed by ComputeDedupKey (not trusted from model input).
	DedupKey string `json:"-"`
	// SourceSeq is the session event seq of the assistant message carrying it.
	SourceSeq int64 `json:"-"`
}

// ComputeDedupKey builds a stable root-cause key: target + vuln_class + root
// location. Same defect found twice merges into one loot entry.
func ComputeDedupKey(c CandidateClaim) string {
	target := strings.ToLower(strings.TrimSpace(c.Target))
	target = strings.TrimPrefix(target, "https://")
	target = strings.TrimPrefix(target, "http://")
	target = strings.TrimSuffix(target, "/")
	cls := strings.ToLower(strings.TrimSpace(c.VulnClass))
	if cls == "" {
		cls = strings.ToLower(strings.TrimSpace(c.Title))
	}
	loc := strings.ToLower(strings.TrimSpace(c.Location))
	if c.Kind == ClaimCredential {
		// Same credential under the same provider merges regardless of where
		// it was echoed (e.g. both /env and .git/config).
		return "cred:" + strings.ToLower(strings.TrimSpace(c.Provider)) + ":" + maskSecretHash(c.Secret)
	}
	return target + "|" + cls + "|" + loc
}

// VerdictStatus is the host verifier's decision on a candidate claim.
type VerdictStatus string

const (
	VerdictVerified   VerdictStatus = "verified"     // counts as loot
	VerdictSealed     VerdictStatus = "sealed"       // evaluated below bar (e.g. key <$5 or model not callable)
	VerdictRejected   VerdictStatus = "rejected"     // falsified / control enforced
	VerdictUnverified VerdictStatus = "unverified"   // not reproduced / transient / evidence gap
	VerdictOutOfScope VerdictStatus = "out_of_scope" // target outside approved scope
	VerdictLowValue   VerdictStatus = "low_value"    // proven but below value bar (P3/info)
)

// Verdict is the host's authoritative decision for one claim.
type Verdict struct {
	Key         string        `json:"key"`
	Status      VerdictStatus `json:"status"`
	Reason      string        `json:"reason,omitempty"`
	Plain       string        `json:"plain"`
	Target      string        `json:"target"`
	VulnClass   string        `json:"vuln_class,omitempty"`
	Severity    string        `json:"severity,omitempty"` // critical|high|medium|low|info
	Fix         string        `json:"fix,omitempty"`
	PoCEvidence string        `json:"poc_evidence,omitempty"` // real command + observed output excerpt (not prose)
	QualReason  string        `json:"qualification_reason,omitempty"`
	SpendUSD    float64       `json:"spend_usd,omitempty"`
	SpendKnown  bool          `json:"spend_known,omitempty"`
	Occurrences int           `json:"occurrences,omitempty"`

	// Plaintext PoC archival & credential storage (never masked).
	Secret          string `json:"secret,omitempty"`
	PoCScript       string `json:"poc_script,omitempty"`
	PoCContent      string `json:"poc_content,omitempty"`
	BaselineScript  string `json:"baseline_script,omitempty"`
	BaselineContent string `json:"baseline_content,omitempty"`
}

// Report is the complete structured result of a run.
type Report struct {
	Target        string    `json:"target"`
	Done          bool      `json:"done"`
	StopReason    string    `json:"stop_reason"`
	Rounds        int       `json:"rounds"`
	Restarts      int       `json:"restarts"`
	ToolCalls     int       `json:"tool_calls"`
	Interventions int       `json:"human_interventions"` // always 0 in autonomous mode
	TokensUsed    int64     `json:"tokens_used,omitempty"`
	Verified      []Verdict `json:"verified"`
	Excluded      []Verdict `json:"excluded"` // sealed, rejected, unverified, low value, out of scope
	SummaryLine   string    `json:"summary_line"`
}

// Render renders (report.md, open_leads.md) in plain, direct language.
// Only host-verified loot appears in report.md.
func Render(r Report) (string, string) {
	var md strings.Builder
	md.WriteString("# 战果报告\n\n")
	md.WriteString("目标：" + nonEmpty(r.Target, "（未指定）") + "\n\n")

	if len(r.Verified) == 0 {
		md.WriteString("**本次没有确认的战果。** 所有声称的发现都未通过独立复现或未过价值门槛；已排查与未排除内容见 `open_leads.md`。\n\n")
	} else {
		for i, v := range r.Verified {
			md.WriteString(bulletedClaim(i+1, v))
			md.WriteByte('\n')
		}
	}

	// open_leads.md
	var leads strings.Builder
	leads.WriteString("# 未确认与已排除线索（未计入战果）\n\n")
	leads.WriteString("目标：" + nonEmpty(r.Target, "（未指定）") + "\n\n")
	if len(r.Excluded) == 0 {
		leads.WriteString("无未确认或已排除线索记录。\n")
	} else {
		ex := append([]Verdict(nil), r.Excluded...)
		sort.SliceStable(ex, func(i, j int) bool {
			if ex[i].Status != ex[j].Status {
				return ex[i].Status < ex[j].Status
			}
			return ex[i].Target < ex[j].Target
		})
		for _, v := range ex {
			leads.WriteString("- **" + statusLabel(v.Status) + "** `" + nonEmpty(v.Target, "-") + "` ")
			if v.VulnClass != "" {
				leads.WriteString("（" + v.VulnClass + "）")
			}
			leads.WriteString(nonEmpty(v.Plain, "（无描述）"))
			if v.Reason != "" {
				leads.WriteString(" — " + v.Reason)
			}
			leads.WriteByte('\n')
		}
	}

	summary := r.SummaryLine
	if summary == "" {
		summary = SummaryLine(r)
	}
	md.WriteString("---\n\n" + summary + "\n")
	leads.WriteString("\n" + summary + "\n")
	return md.String(), leads.String()
}

func bulletedClaim(idx int, v Verdict) string {
	var b strings.Builder
	b.WriteString(stringsItoa(idx) + ". **目标**：" + nonEmpty(v.Target, "未知目标") + "\n")
	b.WriteString("   - **拿到啥**：" + nonEmpty(v.Plain, "（模型未给出大白话说明）") + "\n")
	ev := strings.TrimSpace(v.PoCEvidence)
	if ev == "" {
		ev = "（已通过宿主验证器复现）"
	}
	b.WriteString("   - **证据**：\n\n```\n" + ev + "\n```\n")
	b.WriteString("   - **咋修**：" + nonEmpty(v.Fix, "（未提供修复建议，请联系安全团队评估）") + "\n")
	return b.String()
}

func statusLabel(s VerdictStatus) string {
	switch s {
	case VerdictSealed:
		return "已封存（未过门槛）"
	case VerdictRejected:
		return "已排除（复现失败）"
	case VerdictOutOfScope:
		return "越界拦截（不在授权范围）"
	case VerdictLowValue:
		return "低价值（不计入战果）"
	default:
		return "未确认"
	}
}

// SummaryLine formats the one-line bottom-line summary.
func SummaryLine(r Report) string {
	line := "本次确认 " + stringsItoa(len(r.Verified)) + " 条战果，排除/封存 " +
		stringsItoa(len(r.Excluded)) + " 条线索，共跑 " + stringsItoa(r.Rounds) +
		" 轮，全程 " + stringsItoa(r.Interventions) + " 次人工介入。"
	if strings.TrimSpace(r.StopReason) != "" && !r.Done {
		line += " 停止原因：" + r.StopReason + "。"
	}
	return line
}

func nonEmpty(s, def string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	return s
}

func stringsItoa(n int) string { return strconv.Itoa(n) }

func minPlainRunes() int { return 10 }

// writePrivateFile writes an owner-only (0600) file with an atomic rename so
// report/leads files never inherit world-readable permissions.
func writePrivateFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
