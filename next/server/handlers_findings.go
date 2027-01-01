package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/next/findings"
	"github.com/telagod/safeguard/next/store"
)

var validSeverityValues = map[string]bool{"critical": true, "high": true, "medium": true, "low": true, "info": true}

func (s *Server) loadPolicy(r *http.Request) findings.Policy {
	return findings.LoadPolicy(r.Context(), s.Store)
}

func (s *Server) savePolicy(r *http.Request, p findings.Policy) error {
	if err := p.Normalize(); err != nil {
		return err
	}
	b, _ := json.Marshal(p)
	if err := s.Store.SetSetting(r.Context(), findings.SettingKey, json.RawMessage(b), ""); err != nil {
		return err
	}
	s.audit(r, "findings.policy_update", "severity_policy", "updated classification & severity rubric")
	return nil
}

func (s *Server) handleGetFindingsPolicy(w http.ResponseWriter, r *http.Request) {
	p := s.loadPolicy(r)
	writeJSON(w, 200, map[string]any{"policy": p, "presets": findings.Presets()})
}

func (s *Server) handlePutFindingsPolicy(w http.ResponseWriter, r *http.Request) {
	var p findings.Policy
	if err := decodeJSON(r, &p); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	if err := s.savePolicy(r, p); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"policy": s.loadPolicy(r)})
}

// handleApplyFindingsPreset saves a named preset and optionally reclassifies auto rows.
func (s *Server) handleApplyFindingsPreset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Preset        string `json:"preset"`
		ReclassifyAll bool   `json:"reclassify_all"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	p, ok := findings.Presets()[body.Preset]
	if !ok {
		writeErr(w, 400, "unknown preset (cvss | src)")
		return
	}
	if err := s.savePolicy(r, p); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if body.ReclassifyAll {
		s.reclassifyAutoLoot(r, p, true)
	}
	writeJSON(w, 200, map[string]any{"policy": s.loadPolicy(r)})
}

// reclassifyAutoLoot re-applies policy rules to non-manual loot rows.
func (s *Server) reclassifyAutoLoot(r *http.Request, p findings.Policy, includeExisting bool) int {
	ctx := r.Context()
	n, _ := s.Store.ClassifyUncategorizedLoot(ctx, 2000, func(l *store.Loot) (string, string, string) {
		cat, sev := p.Classify(l.Kind, l.VulnClass, l.Title, l.Plain, "")
		title := l.Title
		if title == "" {
			title = shortTitleFromPlain(l.Plain, l.VulnClass)
		}
		return cat, sev, title
	})
	if includeExisting {
		// Re-map non-manual rows whose policy rules may have changed.
		rows, err := s.Store.QueryLoot(ctx, store.LootFilter{Limit: 1000})
		if err == nil {
			for _, l := range rows {
				if l.SeveritySource == "manual" {
					continue
				}
				cat, sev := p.Classify(l.Kind, l.VulnClass, l.Title, l.Plain, l.Severity)
				_, _ = s.Store.ReclassifyLootAuto(ctx, l.ID, cat, sev, l.Title)
			}
		}
	}
	return n
}

func (s *Server) handleReclassifyFindings(w http.ResponseWriter, r *http.Request) {
	p := s.loadPolicy(r)
	n := s.reclassifyAutoLoot(r, p, true)
	writeJSON(w, 200, map[string]any{"ok": true, "processed": n})
}

type lootFacetsCacheEntry struct {
	at time.Time
	f  store.LootFacetCounts
}

var lootFacetsCache sync.Map // key string -> lootFacetsCacheEntry

func lootFilterFromQuery(q url.Values, defaultScope string) store.LootQueryFilter {
	f := store.LootQueryFilter{
		Scope:       q.Get("scope"),
		Verdict:     strings.TrimSpace(q.Get("verdict")),
		Severity:    strings.TrimSpace(q.Get("severity")),
		Category:    strings.TrimSpace(q.Get("category")),
		Kind:        strings.TrimSpace(q.Get("kind")),
		VulnClass:   strings.TrimSpace(q.Get("vuln_class")),
		Disposition: strings.TrimSpace(q.Get("disposition")),
		Target:      strings.TrimSpace(q.Get("target")),
		Q:           strings.TrimSpace(q.Get("q")),
		ManualOnly:  q.Get("manual") == "true" || q.Get("manual_only") == "true",
		HasPoC:      strings.TrimSpace(q.Get("has_poc")),
		HasSecret:   strings.TrimSpace(q.Get("has_secret")),
		Sort:        strings.TrimSpace(q.Get("sort")),
		Limit:       atoiSafe(q.Get("limit")),
		Offset:      atoiSafe(q.Get("offset")),
	}
	if f.Scope == "" {
		f.Scope = defaultScope
	}
	if f.Verdict == "all" {
		f.Verdict = "all"
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 200 {
		f.Limit = 200
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	if days := atoiSafe(q.Get("days")); days > 0 {
		f.UpdatedFrom = time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	}
	if from := strings.TrimSpace(q.Get("from")); from != "" {
		if t, err := time.Parse(time.RFC3339, from); err == nil {
			f.UpdatedFrom = t
		}
	}
	if to := strings.TrimSpace(q.Get("to")); to != "" {
		if t, err := time.Parse(time.RFC3339, to); err == nil {
			f.UpdatedTo = t
		}
	}
	return f
}

func (s *Server) handleListLoot(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// Legacy callers (bots, older clients) that explicitly set no page params get the old shape.
	f := lootFilterFromQuery(q, "vuln")
	items, total, err := s.Store.QueryLootSummaries(r.Context(), f)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []*store.LootSummary{}
	}
	facetsKey := strings.Join([]string{f.Scope, f.Verdict, f.Category, f.Kind, f.VulnClass, f.Disposition, f.Target, f.Q, f.HasPoC, f.HasSecret, map[bool]string{false: "0", true: "1"}[f.ManualOnly]}, "|")
	facets := s.cachedLootFacets(r, f, facetsKey)
	writeJSON(w, 200, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  f.Limit,
		"offset": f.Offset,
		"facets": facets,
		// backward-compatible alias used by dashboard KPI widgets
		"severity_counts": facets.Severity,
	})
}

func (s *Server) cachedLootFacets(r *http.Request, f store.LootQueryFilter, key string) store.LootFacetCounts {
	if v, ok := lootFacetsCache.Load(key); ok {
		e := v.(lootFacetsCacheEntry)
		if time.Since(e.at) < 10*time.Second {
			return e.f
		}
	}
	// Limit facet query input fields to non-empty scope/verdict/category so cache keys stay small.
	ff := store.LootQueryFilter{Scope: f.Scope, Verdict: f.Verdict, Category: f.Category, Kind: f.Kind, Disposition: f.Disposition, Target: f.Target, Q: f.Q}
	facets, err := s.Store.LootFacetCounts(r.Context(), ff)
	if err != nil {
		return store.LootFacetCounts{Severity: map[string]int64{}, Category: map[string]int64{}, Verdict: map[string]int64{}}
	}
	lootFacetsCache.Store(key, lootFacetsCacheEntry{at: time.Now(), f: *facets})
	return *facets
}

// handleGetLoot returns one full loot record (PoC, baseline, full evidence, secret).
func (s *Server) handleGetLoot(w http.ResponseWriter, r *http.Request) {
	id, err := parseInt64Safe(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid id")
		return
	}
	l, err := s.Store.GetLoot(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "loot not found")
		return
	}
	writeJSON(w, 200, l)
}

// handleBatchPatchLoot applies disposition/note/tags to a batch of loot IDs.
func (s *Server) handleBatchPatchLoot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs         []int64  `json:"ids"`
		Disposition string   `json:"disposition"`
		Note        string   `json:"note"`
		Tags        []string `json:"tags"`
	}
	if err := decodeJSON(r, &body); err != nil || len(body.IDs) == 0 {
		writeErr(w, 400, "ids are required")
		return
	}
	if len(body.IDs) > 500 {
		writeErr(w, 400, "at most 500 ids per batch")
		return
	}
	n, err := s.Store.BatchUpdateLootDisposition(r.Context(), body.IDs, body.Disposition, body.Note, body.Tags)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	lootFacetsCache.Range(func(k, _ any) bool { lootFacetsCache.Delete(k); return true })
	s.audit(r, "loot.batch_patch", fmtInt64(n), body.Disposition)
	writeJSON(w, 200, map[string]any{"ok": true, "updated": n})
}

// handleExportLoot streams a Markdown report of all matching findings (server-side,
// so pagination never truncates the exported report).
func (s *Server) handleExportLoot(w http.ResponseWriter, r *http.Request) {
	f := lootFilterFromQuery(r.URL.Query(), "vuln")
	f.Offset = 0
	rows, err := s.Store.QueryLootFilteredFull(r.Context(), f, 5000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	lines := []string{"# 漏洞发现汇总报告", "", fmt.Sprintf("- 导出时间：%s", time.Now().Format("2006-01-02 15:04:05")), fmt.Sprintf("- 记录数：%d", len(rows)), ""}
	for _, l := range rows {
		title := l.Title
		if title == "" {
			title = shortTitleFromPlain(l.Plain, l.VulnClass)
		}
		lines = append(lines, fmt.Sprintf("## [%s] %s", l.Severity, title))
		lines = append(lines, fmt.Sprintf("- 分类：%s", l.Category))
		lines = append(lines, fmt.Sprintf("- 目标：%s", l.Target))
		lines = append(lines, fmt.Sprintf("- 状态：%s / 处置：%s", l.Verdict, l.Disposition))
		lines = append(lines, "- 描述："+l.Plain)
		if l.Fix != "" {
			lines = append(lines, "- 修复建议："+l.Fix)
		}
		if l.Evidence != "" {
			lines = append(lines, "", "```", l.Evidence, "```")
		}
		if l.Secret != "" {
			lines = append(lines, "", "**凭据（明文）**：`"+strings.ReplaceAll(l.Secret, "`", "'")+"`")
		}
		lines = append(lines, "")
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"safeguard-findings-"+time.Now().Format("20060102")+".md\"")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(strings.Join(lines, "\n")))
}

func (s *Server) handlePatchLoot(w http.ResponseWriter, r *http.Request) {
	id, err := parseInt64Safe(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid id")
		return
	}
	var body struct {
		Disposition *string  `json:"disposition"`
		Note        *string  `json:"note"`
		Tags        []string `json:"tags"`
		Severity    string   `json:"severity"`
		Category    string   `json:"category"`
		Title       string   `json:"title"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	// Merge with current record so partial patches never wipe existing triage fields.
	cur, err := s.Store.GetLoot(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "loot not found")
		return
	}
	disp := cur.Disposition
	if body.Disposition != nil {
		disp = *body.Disposition
	}
	note := cur.Note
	if body.Note != nil {
		note = *body.Note
	}
	tags := body.Tags
	if tags == nil {
		tags = cur.Tags
	}
	l, err := s.Store.UpdateLootDisposition(r.Context(), id, disp, note, tags)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if body.Severity != "" {
		if !validSeverityValues[body.Severity] {
			writeErr(w, 400, "invalid severity (critical|high|medium|low|info)")
			return
		}
	}
	if body.Severity != "" || body.Category != "" || body.Title != "" {
		l, err = s.Store.UpdateLootClassification(r.Context(), id, body.Category, body.Severity, body.Title)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	s.audit(r, "loot.patch", fmtInt64(id), strings.Join([]string{l.Severity, l.Category}, " / "))
	writeJSON(w, 200, l)
}

func atoiSafe(s string) int                  { n, _ := strconv.Atoi(s); return n }
func parseInt64Safe(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) }
func fmtInt64(n int64) string                { return strconv.FormatInt(n, 10) }

func shortTitleFromPlain(plain, vulnClass string) string {
	p := strings.TrimSpace(plain)
	for _, sep := range []string{"。", "；", "\n", ". "} {
		if idx := strings.Index(p, sep); idx > 0 {
			p = p[:idx]
			break
		}
	}
	r := []rune(p)
	if len(r) > 48 {
		return string(r[:48]) + "…"
	}
	if p == "" {
		return vulnClass
	}
	return p
}
