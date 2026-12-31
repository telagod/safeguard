package orch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// HypothesisStatus is the lifecycle state of a single line of attack in the ledger.
type HypothesisStatus string

const (
	HypOpen      HypothesisStatus = "open"      // queued for an attack session
	HypActive    HypothesisStatus = "active"    // currently being worked on by a session
	HypVerified  HypothesisStatus = "verified"  // produced host-verified loot
	HypRefuted   HypothesisStatus = "refuted"   // disproven with concrete reason, closed
	HypExhausted HypothesisStatus = "exhausted" // tried MaxHypothesisAttempts times without proof, closed
)

// Hypothesis is one candidate attack line in the ledger. The model can propose
// new hypotheses via `HYPOTHESIS: {...}` in its messages, but ONLY the host
// mutates Status, Attempts and VerifiedKeys.
type Hypothesis struct {
	ID            string           `json:"id"`
	Title         string           `json:"title"`
	Target        string           `json:"target"`
	Kind          string           `json:"kind"` // rce, sqli, unauth, idor, ssrf, auth_bypass, credential, info, ...
	Location      string           `json:"location,omitempty"`
	PriorityScore int              `json:"priority_score"`
	Status        HypothesisStatus `json:"status"`
	Attempts      int              `json:"attempts"`
	BestSignal    string           `json:"best_signal,omitempty"`   // model's own summary of how close it got
	LastError     string           `json:"last_error,omitempty"`    // verifier rejection or handoff blocker
	VerifiedKeys  []string         `json:"verified_keys,omitempty"` // dedup keys of verified loot produced on this line
	Evidence      string           `json:"evidence,omitempty"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
}

// Ledger is the host-owned, dynamically growing attack ledger.
// Persisted atomically to <WorkDir>/ledger.json so crash recovery never loses
// discovered leads or dead-end reasons.
type Ledger struct {
	mu   sync.Mutex
	path string
	data LedgerData
}

// LedgerData is the serializable root of ledger.json.
type LedgerData struct {
	Hypotheses []*Hypothesis `json:"hypotheses"`
	// DeadEnds is a concise deduped list of "<title/target>: <why blocked>" strings
	// fed into handoff prompts so new sessions do not repeat disproven ideas.
	DeadEnds []string `json:"dead_ends,omitempty"`
}

// LoadOrCreateLedger opens or creates a ledger file under workDir.
// A corrupt existing ledger is preserved as ledger.json.corrupt.bak before a
// fresh ledger is created, so recovery never silently destroys prior leads.
func LoadOrCreateLedger(workDir string) (*Ledger, error) {
	l := &Ledger{path: filepath.Join(workDir, "ledger.json")}
	b, err := os.ReadFile(l.path)
	if err == nil {
		if uerr := json.Unmarshal(b, &l.data); uerr == nil {
			return l, nil
		}
		// Corrupt file: keep a backup copy for manual inspection.
		_ = os.WriteFile(l.path+".corrupt.bak", b, 0o600)
	}
	l.data.Hypotheses = nil
	if err := l.saveLocked(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Ledger) saveLocked() error {
	b, err := json.Marshal(l.data)
	if err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}

// AddHypothesis inserts a new hypothesis if its (target, kind, location) dedup key
// is not already present. Returns the hypothesis (existing or new) and whether
// it was newly added.
func (l *Ledger) AddHypothesis(title, target, kind, location, note string) (*Hypothesis, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	title = strings.TrimSpace(title)
	target = strings.TrimSpace(target)
	kind = strings.ToLower(strings.TrimSpace(kind))
	location = strings.TrimSpace(location)
	if title == "" {
		title = firstNonEmptyStr(kind, "general") + " on " + firstNonEmptyStr(location, target)
	}
	if kind == "" {
		kind = classifyKindFromText(title + " " + kind)
	}
	dk := hypDedupKey(target, kind, location)
	for _, h := range l.data.Hypotheses {
		if hypDedupKey(h.Target, h.Kind, h.Location) == dk {
			changed := false
			nt := strings.TrimSpace(note)
			if nt != "" && len(h.BestSignal) < 800 && !strings.Contains(h.BestSignal, nt) {
				h.BestSignal = strings.TrimSpace(h.BestSignal + " | " + nt)
				changed = true
			}
			if changed {
				h.UpdatedAt = time.Now().UTC()
				_ = l.saveLocked()
			}
			return h, false
		}
	}
	now := time.Now().UTC()
	h := &Hypothesis{
		ID:            fmt.Sprintf("h%03d", len(l.data.Hypotheses)+1),
		Title:         clipRunesStr(title, 160),
		Target:        clipRunesStr(target, 200),
		Kind:          kind,
		Location:      clipRunesStr(location, 200),
		PriorityScore: priorityForKind(kind),
		Status:        HypOpen,
		BestSignal:    clipRunesStr(strings.TrimSpace(note), 600),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	l.data.Hypotheses = append(l.data.Hypotheses, h)
	_ = l.saveLocked()
	return h, true
}

func hypDedupKey(target, kind, location string) string {
	t := strings.ToLower(strings.TrimSpace(target))
	t = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(t, "https://"), "http://"), "/")
	k := strings.ToLower(strings.TrimSpace(kind))
	loc := strings.ToLower(strings.TrimSpace(location))
	if loc == "" {
		return t + "|" + k
	}
	return t + "|" + k + "|" + loc
}

func priorityForKind(kind string) int {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "rce", "unauth", "sqli", "auth_bypass", "credential", "ssrf", "cve", "kev_cve":
		return 105
	case "idor", "bola", "file_read", "upload", "data":
		return 85
	case "xss", "ssti", "xxe", "traversal":
		return 70
	case "info", "recon":
		return 40
	default:
		return 60
	}
}

func classifyKindFromText(s string) string {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "cve-") || strings.Contains(l, "漏洞编号"):
		return "cve"
	case containsAny(l, "rce", "命令执行", "命令注入", "代码执行"):
		return "rce"
	case containsAny(l, "sqli", "sql注入", "sql 注入"):
		return "sqli"
	case containsAny(l, "ssrf", "服务端请求伪造"):
		return "ssrf"
	case containsAny(l, "key", "credential", "token", "密钥", "凭据", "泄露文件", ".env"):
		return "credential"
	case containsAny(l, "idor", "bola", "越权"):
		return "idor"
	case containsAny(l, "未授权", "unauth", "auth bypass", "认证绕过", "默认口令"):
		return "unauth"
	default:
		return "info"
	}
}

// ReopenActive returns hypotheses left "active" by a crashed session back to
// "open" so the scheduler can pick them up again after a restart.
func (l *Ledger) ReopenActive() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, h := range l.data.Hypotheses {
		if h.Status == HypActive {
			h.Status = HypOpen
			h.UpdatedAt = time.Now().UTC()
			n++
		}
	}
	if n > 0 {
		_ = l.saveLocked()
	}
	return n
}

// NextOpen selects the highest-priority open hypothesis. Among equal priority
// scores, fewer attempts and older created order win (deterministic).
func (l *Ledger) NextOpen(maxAttempts int) *Hypothesis {
	l.mu.Lock()
	defer l.mu.Unlock()
	var best *Hypothesis
	for _, h := range l.data.Hypotheses {
		if h.Status != HypOpen {
			continue
		}
		if maxAttempts > 0 && h.Attempts >= maxAttempts {
			continue
		}
		if best == nil || h.PriorityScore > best.PriorityScore ||
			(h.PriorityScore == best.PriorityScore && (h.Attempts < best.Attempts || (h.Attempts == best.Attempts && h.ID < best.ID))) {
			best = h
		}
	}
	return best
}

// Get returns a deep copy of hypothesis by ID.
func (l *Ledger) Get(id string) *Hypothesis {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.data.Hypotheses {
		if h.ID == id {
			cp := *h
			cp.VerifiedKeys = append([]string(nil), h.VerifiedKeys...)
			return &cp
		}
	}
	return nil
}

// Mutate updates mutable fields on a hypothesis safely and persists.
// IMPORTANT: fn must ONLY touch *Hypothesis fields and must NOT call Ledger methods (non-reentrant mutex).
func (l *Ledger) Mutate(id string, fn func(h *Hypothesis)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.data.Hypotheses {
		if h.ID == id {
			fn(h)
			h.UpdatedAt = time.Now().UTC()
			_ = l.saveLocked()
			return
		}
	}
}

// RecordDeadEnd appends a short human-readable dead-end reason to the ledger.
func (l *Ledger) RecordDeadEnd(entry string) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, d := range l.data.DeadEnds {
		if d == entry {
			return
		}
	}
	if len(l.data.DeadEnds) < 60 {
		l.data.DeadEnds = append(l.data.DeadEnds, clipRunesStr(entry, 300))
	}
	_ = l.saveLocked()
}

// Snapshot returns a copy of all hypotheses.
func (l *Ledger) Snapshot() ([]Hypothesis, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Hypothesis, len(l.data.Hypotheses))
	for i, h := range l.data.Hypotheses {
		out[i] = *h
		out[i].VerifiedKeys = append([]string(nil), h.VerifiedKeys...)
	}
	dead := append([]string(nil), l.data.DeadEnds...)
	return out, dead
}

// SummaryForPrompt builds a compact human/machine digest of what is already
// verified and what is disproven, for injecting into a fresh session's prompt.
func (l *Ledger) SummaryForPrompt() string {
	if l == nil {
		return "【战线账本快照】\n（账本尚未初始化）\n"
	}
	hyps, dead := l.Snapshot()
	var verified, open, refuted []string
	for _, h := range hyps {
		switch h.Status {
		case HypVerified:
			verified = append(verified, fmt.Sprintf("- %s [%s] %s (已在目标 %s 确认)", h.ID, h.Kind, h.Title, h.Target))
		case HypOpen:
			open = append(open, fmt.Sprintf("- %s [%s] %s (%s)", h.ID, h.Kind, h.Title, h.Target))
		case HypRefuted, HypExhausted:
			refuted = append(refuted, fmt.Sprintf("- %s: %s — %s", h.Title, h.Target, firstNonEmptyStr(h.LastError, "已证伪")))
		}
	}
	var sb strings.Builder
	sb.WriteString("【战线账本快照】\n")
	sb.WriteString(fmt.Sprintf("已验证战果战线 (%d 条，不要重复去打已确认的同一漏洞，重点顺藤摸瓜扩大战果或换未打路线)：\n%s\n", len(verified), emptyDash(verified)))
	sb.WriteString(fmt.Sprintf("已证伪/已打不通的路线 (%d 条，严禁无新理由重试)：\n%s\n", len(refuted)+len(dead), emptyDash(append(refuted, dead...))))
	return sb.String()
}

func emptyDash(lines []string) string {
	if len(lines) == 0 {
		return "（无）"
	}
	return strings.Join(lines, "\n")
}

// FormatLedgerLeads renders unclosed/open/refuted hypotheses as plain Verdict
// records for open_leads.md so the operator sees untried or blocked leads clearly.
func (l *Ledger) FormatLedgerLeads(knownKeys map[string]bool) []Verdict {
	hyps, _ := l.Snapshot()
	var out []Verdict
	for _, h := range hyps {
		if h.Status == HypVerified {
			continue // already in verified loot
		}
		status := VerdictUnverified
		reason := firstNonEmptyStr(h.LastError, firstNonEmptyStr(h.BestSignal, "尚未完成验证"))
		if h.Status == HypRefuted {
			reason = "已证伪/已排除：" + reason
		} else if h.Status == HypExhausted {
			reason = "已尝试 " + fmt.Sprint(h.Attempts) + " 次会话未打通，剩余未解问题：" + reason
		} else if h.Status == HypOpen {
			reason = "尚未轮到深入测试的候选方向：" + firstNonEmptyStr(h.BestSignal, h.Title)
		}
		out = append(out, Verdict{
			Key:       "ledger:" + h.ID,
			Status:    status,
			Target:    h.Target,
			VulnClass: h.Kind,
			Plain:     "候选方向：" + h.Title,
			Reason:    reason,
		})
	}
	_ = knownKeys
	return out
}

// --- Parsing model HYPOTHESIS / VERDICT markers ---

var fencedHypRe = regexp.MustCompile("(?s)```(?:json[ \\t]+hypothesis|hypothesis)\\s*\\n(.*?)```")

// hypothesisInput is the JSON shape accepted from `HYPOTHESIS: {...}` lines.
type hypothesisInput struct {
	Title    string `json:"title"`
	Target   string `json:"target"`
	Kind     string `json:"kind"`
	Location string `json:"location"`
	Note     string `json:"note"`
	Reason   string `json:"reason"` // alias for note
}

// ParseHypothesisMarkers extracts HYPOTHESIS proposals from assistant text.
func ParseHypothesisMarkers(text string) []hypothesisInput {
	var out []hypothesisInput
	// Fenced blocks first
	for _, m := range fencedHypRe.FindAllStringSubmatch(text, -1) {
		out = append(out, decodeHypList(m[1])...)
	}
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "HYPOTHESIS:") || strings.HasPrefix(trim, "HYPOTHESIS：") {
			raw := trim[strings.Index(trim, ":")+1:]
			raw = strings.TrimSpace(strings.TrimLeft(raw, "："))
			out = append(out, decodeHypList(raw)...)
		}
	}
	return out
}

func decodeHypList(raw string) []hypothesisInput {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var one hypothesisInput
	if strings.HasPrefix(raw, "{") {
		if err := json.Unmarshal([]byte(raw), &one); err == nil && (one.Title != "" || one.Target != "") {
			if one.Note == "" {
				one.Note = one.Reason
			}
			return []hypothesisInput{one}
		}
	}
	var many []hypothesisInput
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &many); err == nil {
			var ok []hypothesisInput
			for _, h := range many {
				if h.Title != "" || h.Target != "" {
					ok = append(ok, h)
				}
			}
			return ok
		}
	}
	return nil
}

// VerdictDirective is the model's explicit line-verdict marker.
type VerdictDirective struct {
	Kind   string // verified | refuted | blocked
	Reason string
}

// ParseVerdictDirective scans assistant text for a VERDICT: line or a DONE: line.
// Returns nil when the model is still working or just narrating plans (plain text
// never implicitly ends an attack line).
func ParseVerdictDirective(text string) *VerdictDirective {
	// Scan last ~30 non-empty lines first so earlier drafts don't false-trigger.
	lines := strings.Split(text, "\n")
	start := len(lines) - 40
	if start < 0 {
		start = 0
	}
	var result *VerdictDirective
	for i := start; i < len(lines); i++ {
		t := strings.TrimLeft(strings.TrimSpace(lines[i]), "*#> ")
		up := strings.ToUpper(t)
		if strings.HasPrefix(up, "VERDICT:") || strings.HasPrefix(up, "VERDICT：") {
			raw := strings.TrimSpace(t[strings.IndexAny(t, ":：")+1:])
			rawLow := strings.ToLower(raw)
			switch {
			case strings.HasPrefix(rawLow, "verified") || strings.Contains(raw, "已验证") || strings.Contains(raw, "确认"):
				result = &VerdictDirective{Kind: "verified", Reason: strings.TrimSpace(raw)}
			case strings.HasPrefix(rawLow, "refuted") || strings.Contains(raw, "证伪") || strings.Contains(raw, "排除"):
				result = &VerdictDirective{Kind: "refuted", Reason: strings.TrimSpace(raw)}
			case strings.HasPrefix(rawLow, "blocked") || strings.Contains(raw, "受阻") || strings.Contains(raw, "卡住"):
				result = &VerdictDirective{Kind: "blocked", Reason: strings.TrimSpace(raw)}
			}
		}
		// Backward-friendly: treat an explicit line-starting "DONE:" as a request
		// to close the current line as verified (subject to host verification!).
		if strings.HasPrefix(up, "DONE:") {
			result = &VerdictDirective{Kind: "verified", Reason: strings.TrimSpace(t[5:])}
		}
	}
	return result
}

// SnapshotAll returns deep copies of all hypotheses and dead-ends without mutating status.
func (l *Ledger) SnapshotAll() ([]*Hypothesis, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]*Hypothesis, 0, len(l.data.Hypotheses))
	for _, h := range l.data.Hypotheses {
		cp := *h
		if h.VerifiedKeys != nil {
			cp.VerifiedKeys = append([]string(nil), h.VerifiedKeys...)
		}
		out = append(out, &cp)
	}
	dead := append([]string(nil), l.data.DeadEnds...)
	return out, dead
}
