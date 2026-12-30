// Package brief turns raw, concatenated Bot objective instructions into a clean,
// human-readable structured briefing (BriefCard) for the UI, and strips stale
// false environment claims before prompts reach workers.
package brief

import (
	"regexp"
	"strings"
)

// Card is the structured briefing embedded on Run responses and run.brief.
type Card struct {
	Headline    string   `json:"headline"`
	Summary     string   `json:"summary,omitempty"`
	TargetHint  string   `json:"target_hint,omitempty"`
	Goals       []string `json:"goals"`
	KnownFacts  []string `json:"known_facts"`
	Constraints []string `json:"constraints"`
	Skills      []string `json:"skills"`
	Raw         string   `json:"raw"`
}

var (
	reSkillPath = regexp.MustCompile(`(?:skills-ro/)([a-zA-Z0-9_-]+)/SKILL\.md`)
	reSkillDash = regexp.MustCompile(`\.\./skills-ro/([a-zA-Z0-9_-]+)`)
	reBracketTag = regexp.MustCompile(`【[^】]{1,40}】`)
	reURLOrHost = regexp.MustCompile(`(?:https?://[^\s/，,。；;"'\)\]]+|\b(?:\d{1,3}\.){3}\d{1,3}:\d{2,5}\b|\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}(?::\d{2,5})?\b)`)
)

// staleToolClaimPatterns match historically wrong claims that helpers were absent
// (before ExtraHelpers sandbox deployment bug was fixed). Shown as stale / stripped for workers.
var staleToolClaimMarkers = []string{
	"没有 orch-platform", "没有orch-platform", "无 orch-platform", "orch-bin 下只有", "orch-bin 只有",
	"别去找、别等桥接目录", "别去找 orch", "找不到 orch-platform", "orch-platform 不存在",
}

// IsStaleFact reports whether a statement repeats a disproven environment limitation.
func IsStaleFact(s string) bool {
	l := strings.ToLower(s)
	// Only flag if it explicitly claims helpers are absent, not when saying they are present.
	if strings.Contains(l, "orch-cve") && strings.Contains(l, "已部署") {
		return false
	}
	for _, m := range staleToolClaimMarkers {
		if strings.Contains(l, m) {
			return true
		}
	}
	return false
}

// SanitizeForWorker cleans an objective string before passing it to an Orch run so
// outdated Bot-to-Bot notes ("helpers not in .orch-bin, don't look for them") do not
// sabotage new worker sessions. Appends verified current environment facts.
func SanitizeForWorker(raw string) string {
	s := raw
	// Remove explicit toxic instructions from historical bug windows.
	repl := []string{
		"且 ./.orch-bin 下只有 orch-check/orch-diff/orch-payload/orch-state，没有 orch-platform/orch-intel（别去找、别等桥接目录）", "",
		"./.orch-bin 下只有 orch-check/orch-diff/orch-payload/orch-state，没有 orch-platform/orch-intel（别去找、别等桥接目录）", "",
		"没有 orch-platform/orch-intel（别去找、别等桥接目录）", "",
		"（别去找、别等桥接目录）", "",
	}
	for i := 0; i+1 < len(repl); i += 2 {
		s = strings.ReplaceAll(s, repl[i], repl[i+1])
	}
	// Also drop any remaining line/sentence clause with stale helper-absent claims.
	if IsStaleFact(s) {
		var kept []string
		for _, seg := range splitClauses(s) {
			if !IsStaleFact(seg) {
				kept = append(kept, seg)
			}
		}
		if len(kept) > 0 {
			s = strings.Join(kept, "\n")
		}
	}
	s = strings.TrimSpace(s)
	return s + "\n\n【平台环境最新核实（覆盖旧日志中的过时描述）】沙箱 ./.orch-bin/ 现已正式部署并可执行：orch-platform（http 请求自动录制到流量库 / list_assets / record_assets）、orch-intel（web_search / shodan / fofa）和 orch-cve（精确 CVE 版本匹配 / poc 拉取源码自动落盘 pocs/）。请直接使用它们；凡旧笔记或本简报前文声称「沙箱没有 orch-platform / orch-intel、不要去调用」均为旧 bug 时期的错误结论，现已被平台彻底修复。"
}

// FromText builds an immediate, deterministic structured briefing without LLM
// latency — used on first paint and as fallback while LLM refinement runs in background.
func FromText(objective, target string) Card {
	raw := strings.TrimSpace(objective)
	c := Card{
		Raw:         raw,
		Goals:       []string{},
		KnownFacts:  []string{},
		Constraints: []string{},
		Skills:      []string{},
	}
	if raw == "" {
		c.Headline = target
		return c
	}
	// Extract Skills.
	seenSk := map[string]bool{}
	for _, re := range []*regexp.Regexp{reSkillPath, reSkillDash} {
		for _, m := range re.FindAllStringSubmatch(raw, -1) {
			name := strings.TrimSpace(m[1])
			if name != "" && !seenSk[name] {
				seenSk[name] = true
				c.Skills = append(c.Skills, name)
			}
		}
	}

	// First split into lines and bullet/numbered fragments.
	segments := splitClauses(raw)
	// Track context section: goals vs known_facts vs constraints
	section := "goals"
	var cleanAll []string
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		// Track section from leading or standalone 【...】 header
		headerIdx := strings.Index(seg, "【")
		if headerIdx >= 0 {
			if endIdx := strings.Index(seg[headerIdx:], "】"); endIdx >= 0 {
				hdr := seg[headerIdx : headerIdx+endIdx+len("】")]
				rest := strings.TrimSpace(seg[headerIdx+endIdx+len("】"):])
				rest = strings.TrimSpace(strings.TrimLeft(rest, "：:。；;"))
				switch {
				case containsAnyStr(hdr, "已知结论", "已确认结论", "已知情报", "已确认事实", "可用源", "已扫过"):
					section = "facts"
				case containsAnyStr(hdr, "硬约束", "范围与", "范围", "限制", "红线"):
					section = "constraints"
				default:
					section = "goals"
				}
				if rest == "" {
					continue // standalone section header
				}
				// If this header was a section tag (like 已确认结论 / 硬约束), strip the tag so content is clean;
				// if it is the first segment's mission tag (替代 run...), strip only 线X prefix.
				seg = rest
			}
		}
		// Drop leading "线A" / "线B-" internal code prefixes
		if strings.HasPrefix(seg, "线") {
			seg = stripLineCodePrefix(seg)
		}
		if IsStaleFact(seg) || isInternalScheduleNoise(seg) {
			continue
		}
		cleanAll = append(cleanAll, seg)
		switch classifyClause(seg, section) {
		case "constraints":
			c.Constraints = appendLimited(c.Constraints, cleanConstraint(seg), 8)
		case "facts":
			c.KnownFacts = appendLimited(c.KnownFacts, cleanFact(seg), 10)
		default:
			g := cleanGoal(seg)
			if strings.HasPrefix(g, "先读并遵循") || strings.HasPrefix(g, "先阅读") || (strings.Contains(g, "../skills-ro/") && strings.Count(g, "SKILL.md") >= 2 && len([]rune(g)) < 220) {
				continue // pure skill-reading instruction, skills chips already display this cleanly
			}
			c.Goals = appendLimited(c.Goals, g, 8)
		}
	}

	// Headline: prefer first clean goal, strip leading label tags like 线A【替代 run / 接续已得结果】：
	cleanHead := firstMeaningfulHeadline(segments)
	c.Headline = clipRunes(cleanHead, 64)
	if c.Headline == "" {
		c.Headline = target
	}
	// Deduplicate goals that are nearly identical to the headline.
	var filteredGoals []string
	headNorm := strings.TrimRight(c.Headline, "。…")
	for _, g := range c.Goals {
		gn := strings.TrimRight(g, "。…")
		if gn == headNorm || strings.HasPrefix(gn, headNorm) {
			continue
		}
		filteredGoals = append(filteredGoals, g)
	}
	c.Goals = filteredGoals
	// Target hint: prefer a concrete IP:port or host:port URL inside objective that differs from a generic platform domain.
	c.TargetHint = extractTargetHint(raw, target)
	// Summary: short join of headline plus first 1-2 sentences that add context (not identical to goals).
	if len(cleanAll) > 0 && c.Headline != target {
		c.Summary = clipRunes(cleanAll[0], 160)
		if c.Summary == c.Headline {
			c.Summary = ""
		}
	}
	return c
}

func classifyClause(seg, section string) string {
	l := seg
	if section == "constraints" {
		return "constraints"
	}
	if containsAnyStr(l, "严禁", "禁止", "不要", "不得", "不要再去", "不运行", "不做", "不装", "最多", "上限", "总数 ≤", "总数 ≤", "≤12", "只做", "不回显") {
		// Avoid classifying short known-dead-end facts as constraints when explicitly in facts section
		if section != "facts" || len([]rune(l)) < 40 {
			return "constraints"
		}
	}
	if section == "facts" {
		return "facts"
	}
	// Known-fact-like prefixes inside goals bucket
	if containsAnyStr(seg[:min(10, len(seg))], "已知命中", "已知源", "可用源", "正则：", "正则:") {
		return "facts"
	}
	return "goals"
}

func cleanGoal(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "- ")
	// remove bracket prefix tag if followed by main content
	if strings.HasPrefix(s, "【") && strings.Contains(s, "】") {
		_, rest, _ := strings.Cut(s, "】")
		if strings.TrimSpace(rest) != "" {
			s = strings.TrimSpace(rest)
		}
	}
	return clipRunes(s, 240)
}

func cleanConstraint(s string) string {
	s = cleanGoal(s)
	return s
}

func cleanFact(s string) string {
	// Compress regex-heavy facts into a readable summary instead of dumping 200 chars of regex.
	regexRun := strings.Count(s, "\\") + strings.Count(s, "{0,") + strings.Count(s, "[A-Z")
	if regexRun >= 3 {
		var names []string
		for _, kw := range []string{"Gemini", "Vertex", "service_account", "private_key", "client_email", "api-key", "x-goog-api-key"} {
			if strings.Contains(s, kw) {
				names = append(names, kw)
			}
		}
		label := strings.Join(names, " / ")
		if label == "" {
			label = "敏感凭据特征"
		}
		return "使用 python3 zipfile 解包 + rg/正则扫描 APK 内 " + label + " 等特征（完整正则见原始指令）"
	}
	return cleanGoal(s)
}

func isInternalScheduleNoise(s string) bool {
	// Bot-internal duplicate-run bookkeeping is irrelevant to understanding the task goal.
	l := s
	return (strings.Contains(l, "本 run 是唯一替代 run") || strings.Contains(l, "不要重复创建")) &&
		(strings.Contains(l, "run") || strings.Contains(l, "r26"))
}

func firstMeaningfulHeadline(segs []string) string {
	for _, s := range segs {
		t := stripLineCodePrefix(strings.TrimSpace(s))
		t = strings.TrimPrefix(t, "- ")
		if strings.HasPrefix(t, "【") && strings.Contains(t, "】") {
			_, rest, _ := strings.Cut(t, "】")
			if strings.TrimSpace(rest) != "" {
				t = strings.TrimSpace(rest)
			}
		}
		t = strings.TrimLeft(t, "：: ")
		if strings.HasPrefix(t, "先读并遵循") || strings.HasPrefix(t, "先阅读") {
			continue
		}
		if t != "" {
			// Cut at first Chinese period so headline never drags in "原 run xxx 已挂死" follow-on noise
			if i := strings.Index(t, "。"); i > 4 {
				t = t[:i]
			}
			if i := strings.Index(t, "原 run "); i > 0 {
				t = strings.TrimSpace(t[:i])
			}
			return strings.TrimRight(t, "。；; ")
		}
	}
	return ""
}

func stripLineCodePrefix(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "线") && len([]rune(s)) >= 2 {
		// match 线A / 线B- / 线A【...】：
		r := []rune(s)
		if len(r) > 1 && r[1] >= 'A' && r[1] <= 'Z' {
			s = strings.TrimSpace(string(r[2:]))
			s = strings.TrimLeft(s, "-—：: ")
			if strings.HasPrefix(s, "【") {
				if end := strings.Index(s, "】"); end >= 0 {
					s = strings.TrimSpace(s[end+len("】"):])
					s = strings.TrimLeft(s, "：: ")
				}
			}
		}
	}
	return s
}

func extractTargetHint(raw, target string) string {
	matches := reURLOrHost.FindAllString(raw, -1)
	var firstHostPort string
	ignore := map[string]bool{
		"github.com": true, "api.github.com": true, "raw.githubusercontent.com": true,
		"apkpure.com": true, "apkpure.net": true, "f-droid.org": true, "generativelanguage.googleapis.com": true,
		"127.0.0.1": true, "localhost": true,
	}
	for _, m := range matches {
		if strings.HasPrefix(m, "skills") || strings.Contains(m, "SKILL.md") {
			continue
		}
		// Skip hosts mentioned in negative/unreachable context ("apkpure.com ... 403", "deny")
		idxPos := strings.Index(raw, m)
		if idxPos >= 0 {
			window := raw[maxInt(0, idxPos-50):minInt(len(raw), idxPos+len(m)+50)]
			if strings.Contains(window, "403") || strings.Contains(window, "被 deny") || strings.Contains(window, "不要碰") || strings.Contains(window, "不可用") {
				continue
			}
		}
		hostPart := m
		if i := strings.Index(hostPart, "://"); i >= 0 {
			hostPart = hostPart[i+3:]
		}
		if i := strings.IndexByte(hostPart, '/'); i >= 0 {
			hostPart = hostPart[:i]
		}
		if ignore[hostPart] {
			continue
		}
		if strings.Contains(hostPart, ":") {
			return m
		}
		if firstHostPort == "" {
			firstHostPort = m
		}
	}
	if target != "" && !ignore[target] {
		return target
	}
	return firstHostPort
}

func splitClauses(raw string) []string {
	// Normalize explicit numbered lists and bracket headers onto new lines, plus bullet lines.
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, " - ", "\n- ")
	s = strings.ReplaceAll(s, "； - ", "\n- ")
	// Split BEFORE each 【header】 tag (keep tag glued to its following text).
	s = strings.ReplaceAll(s, " 【", "\n【")
	s = strings.ReplaceAll(s, "\n【", "\n【")
	// Numbered inline lists: 1) ... 2) ... (including right after a bracket header)
	for _, p := range []string{" 1)", " 2)", " 3)", " 4)", " 5)", " 6)", " 1.", " 2.", " 3.", " 4.", "】 1)", "】 2)"} {
		s = strings.ReplaceAll(s, p, "\n"+strings.TrimSpace(strings.TrimPrefix(p, "】")))
	}
	lines := strings.Split(s, "\n")
	var out []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		l = strings.TrimLeft(l, "-•·")
		l = strings.TrimSpace(l)
		// Strip leading ordinal markers cleanly ("1) ", "2. ", "① ")
		l = reLeadingOrdinal.ReplaceAllString(l, "")
		l = strings.TrimSpace(l)
		// Pure header line with nothing after 】 → skip (section context handled in caller)
		if strings.HasPrefix(l, "【") {
			if idx := strings.Index(l, "】"); idx >= 0 && strings.TrimSpace(l[idx+len("】"):]) == "" {
				out = append(out, l)
				continue
			}
		}
		if l == "" {
			continue
		}
		// Split long clauses at Chinese sentence/semicolon boundaries only (never inside regex brackets)
		if len([]rune(l)) > 200 {
			parts := splitLongClause(l)
			out = append(out, parts...)
		} else {
			out = append(out, l)
		}
	}
	return out
}

var reLeadingOrdinal = regexp.MustCompile(`^(\d{1,2}[\.\)、]\s*|[①-⑩]\s*)`)

func splitLongClause(l string) []string {
	// Prefer splitting on "。" or "；" followed by a space or Chinese char (not dots inside versions).
	var out []string
	var cur strings.Builder
	for _, r := range l {
		cur.WriteRune(r)
		if (r == '。' || r == '；') && len([]rune(cur.String())) >= 40 {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func appendLimited(dst []string, item string, max int) []string {
	item = strings.TrimSpace(item)
	if item == "" || len([]rune(item)) < 4 || len(dst) >= max {
		return dst
	}
	for _, e := range dst {
		if e == item {
			return dst
		}
	}
	return append(dst, item)
}

func containsAnyStr(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int { if a > b { return a }; return b }
func minInt(a, b int) int { if a < b { return a }; return b }
