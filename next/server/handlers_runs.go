package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/store"
)

func (s *Server) handleDeleteRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Manager.DeleteRun(r.Context(), id); err != nil {
		status := 400
		if errors.Is(err, store.ErrNotFound) {
			status = 404
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "run.delete", id, "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleExtendRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Seconds int `json:"seconds"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	run, err := s.Manager.Extend(r.Context(), id, body.Seconds)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "run.extend", id, fmt.Sprintf("+%ds", body.Seconds))
	writeJSON(w, 200, run)
}

func (s *Server) handleDenyRules(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Rules []store.EgressRule `json:"rules"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	run, err := s.Manager.UpdateDenyRules(r.Context(), id, body.Rules)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "run.deny_rules", id, fmt.Sprintf("%d rules", len(body.Rules)))
	writeJSON(w, 200, run)
}

func (s *Server) handleUpdateRunProfiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		ProfileIDs []int64 `json:"profile_ids"`
		Rotate     bool    `json:"rotate"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	run, err := s.Manager.UpdateProfiles(r.Context(), id, body.ProfileIDs, body.Rotate)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "run.profiles", id, fmt.Sprintf("%v", body.ProfileIDs))
	writeJSON(w, 200, run)
}

func (s *Server) handleRerun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	orig, err := s.Store.GetRun(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "run not found")
		return
	}
	ap := orig.AllowPublicEgress
	in := manager.CreateInput{
		Target: orig.Target, Objective: orig.Objective,
		ScopeDomains: orig.ScopeDomains, ScopeCIDRs: orig.ScopeCIDRs,
		AllowPublicEgress: &ap, ModelConfigID: orig.ModelConfigID,
		ProfileIDs: orig.ProfileIDs, Rotate: orig.Rotate, EnableIntel: orig.EnableIntel,
		DenyRules: orig.DenyRules,
		MaxRounds: orig.MaxRounds, MaxDurationSec: orig.MaxDurationSec, MaxTokens: orig.MaxTokens,
	}
	// Optional body overrides.
	var body struct {
		MaxRounds      *int   `json:"max_rounds"`
		MaxDurationSec *int   `json:"max_duration_sec"`
		MaxTokens      *int64 `json:"max_tokens"`
	}
	_ = decodeJSON(r, &body)
	if body.MaxRounds != nil && *body.MaxRounds > 0 {
		in.MaxRounds = *body.MaxRounds
	}
	if body.MaxDurationSec != nil && *body.MaxDurationSec > 0 {
		in.MaxDurationSec = *body.MaxDurationSec
	}
	if body.MaxTokens != nil && *body.MaxTokens >= 0 {
		in.MaxTokens = *body.MaxTokens
	}
	run, err := s.Manager.Create(r.Context(), in)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "run.rerun", run.ID, "from "+id)
	writeJSON(w, 201, run)
}

func (s *Server) handleRunEgress(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	evs, err := s.Store.ListEgressEvents(r.Context(), id, after, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if evs == nil {
		evs = []store.EgressEvent{}
	}
	writeJSON(w, 200, map[string]any{"items": evs})
}

func (s *Server) handleRunUsage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	tot, items, err := s.Store.UsageByRunDetail(r.Context(), id, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []store.LLMUsage{}
	}
	writeJSON(w, 200, map[string]any{"totals": tot, "items": items})
}

func (s *Server) handleListLoot(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, err := s.Store.ListAllLoot(r.Context(), strings.TrimSpace(q.Get("verdict")), strings.TrimSpace(q.Get("disposition")), strings.TrimSpace(q.Get("q")), limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []*store.Loot{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handlePatchLoot(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid id")
		return
	}
	var body struct {
		Disposition string   `json:"disposition"`
		Note        string   `json:"note"`
		Tags        []string `json:"tags"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	l, err := s.Store.UpdateLootDisposition(r.Context(), id, body.Disposition, body.Note, body.Tags)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, l)
}

// --- usage analytics ---

func (s *Server) handleUsageSummary(w http.ResponseWriter, r *http.Request) {
	days := 30
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v >= 1 && v <= 3650 {
		days = v
	}
	tot, err := s.Store.UsageTotalsSince(r.Context(), days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	byDay, err := s.Store.UsageByDay(r.Context(), days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if byDay == nil {
		byDay = []store.UsageSummary{}
	}
	writeJSON(w, 200, map[string]any{"totals": tot, "by_day": byDay})
}

func (s *Server) handleUsageByProfile(w http.ResponseWriter, r *http.Request) {
	days := 30
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v >= 1 {
		days = v
	}
	list, err := s.Store.UsageByProfile(r.Context(), days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []store.UsageSummary{}
	}
	writeJSON(w, 200, map[string]any{"items": list})
}

func (s *Server) handleUsageByRun(w http.ResponseWriter, r *http.Request) {
	days := 30
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v >= 1 {
		days = v
	}
	list, err := s.Store.UsageByRun(r.Context(), days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []store.UsageSummary{}
	}
	writeJSON(w, 200, map[string]any{"items": list})
}

func (s *Server) handleUsageRecent(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.Store.ListRecentUsage(r.Context(), limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []store.LLMUsage{}
	}
	writeJSON(w, 200, map[string]any{"items": list})
}

func (s *Server) handleUsageExport(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	list, err := s.Store.ListRecentUsage(r.Context(), limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="safeguard-usage.csv"`)
	var b strings.Builder
	b.WriteString("id,created_at,run_id,round,purpose,profile_id,profile_name,model,format,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,latency_ms,status,error_class\n")
	for _, u := range list {
		fmt.Fprintf(&b, "%d,%s,%s,%d,%s,%d,%s,%s,%s,%d,%d,%d,%d,%d,%s,%s\n",
			u.ID, u.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), csvEsc(u.RunID), u.Round, csvEsc(u.Purpose),
			u.ProfileID, csvEsc(u.ProfileName), csvEsc(u.Model), csvEsc(u.Format), u.InputTokens, u.OutputTokens,
			u.CacheReadTokens, u.CacheWriteTokens, u.LatencyMS, csvEsc(u.Status), csvEsc(u.ErrorClass))
	}
	_, _ = w.Write([]byte(b.String()))
}

func csvEsc(s string) string {
	if strings.ContainsAny(s, ",\"\n") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}
