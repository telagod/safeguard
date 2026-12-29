package server

import (
	"strconv"
	"encoding/json"
	"net/http"
	"strings"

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
		Preset       string `json:"preset"`
		ReclassifyAll bool  `json:"reclassify_all"`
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

func (s *Server) handleListLoot(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := atoiSafe(q.Get("limit"))
	filter := store.LootFilter{
		Verdict:     strings.TrimSpace(q.Get("verdict")),
		Severity:    strings.TrimSpace(q.Get("severity")),
		Category:    strings.TrimSpace(q.Get("category")),
		Disposition: strings.TrimSpace(q.Get("disposition")),
		Q:           strings.TrimSpace(q.Get("q")),
		Limit:       limit,
	}
	// Default global view focuses on real findings (verified + unverified reviewable) but caller can pass verdict=all for everything.
	if q.Get("verdict") == "all" {
		filter.Verdict = ""
	}
	items, err := s.Store.QueryLoot(r.Context(), filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []*store.Loot{}
	}
	counts, _ := s.Store.LootSeverityCounts(r.Context())
	writeJSON(w, 200, map[string]any{"items": items, "severity_counts": counts})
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

func atoiSafe(s string) int { n, _ := strconv.Atoi(s); return n }
func parseInt64Safe(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) }
func fmtInt64(n int64) string { return strconv.FormatInt(n, 10) }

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
