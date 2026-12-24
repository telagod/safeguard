package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
)

func sessionKeyForActivity(a db.Activity) string {
	if a.Worker == "mainagent" {
		seg := 0
		if a.MainSeg != nil {
			seg = *a.MainSeg
		}
		return fmt.Sprintf("main:%d", seg)
	}
	if a.Worker == "planner" {
		return "plan"
	}
	if a.NodeID != nil {
		return fmt.Sprintf("intent:%d", *a.NodeID)
	}
	return "system"
}

func (s *Server) taskSessionsSearch(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		writeJSON(w, 200, map[string]any{"items": []any{}, "next_cursor": 0})
		return
	}
	cursor := int64(atoiDefault(q.Get("cursor"), 0))
	limit := atoiDefault(q.Get("limit"), 20)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	roles := map[string]bool{}
	for _, role := range strings.Split(q.Get("roles"), ",") {
		if role = strings.TrimSpace(role); role != "" {
			roles[role] = true
		}
	}
	hits, err := t.Store.SearchActivity(query, nil, cursor, limit*3)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	type item struct {
		SessionKey string `json:"session_key"`
		db.ActivitySearchHit
	}
	out := make([]item, 0, limit)
	for _, h := range hits {
		key := sessionKeyForActivity(db.Activity{Worker: h.Worker, NodeID: h.NodeID, MainSeg: h.MainSeg})
		if len(roles) > 0 {
			role := "worker"
			if strings.HasPrefix(key, "main:") {
				role = "mainagent"
			} else if key == "plan" {
				role = "planner"
			} else if key == "system" {
				role = "system"
			}
			if !roles[role] {
				continue
			}
		}
		out = append(out, item{SessionKey: key, ActivitySearchHit: h})
		if len(out) >= limit {
			break
		}
	}
	next := int64(0)
	if len(out) == limit && len(out) > 0 {
		next = out[len(out)-1].ID
	}
	writeJSON(w, 200, map[string]any{"items": out, "next_cursor": next})
}

func (s *Server) taskSessionsExport(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	q := r.URL.Query()
	format := strings.TrimSpace(q.Get("format"))
	if format == "" {
		format = "md"
	}
	session := strings.TrimSpace(q.Get("session"))
	stamp := time.Now().Format("20060102-150405")
	if session == "" || session == "all" {
		items, err := t.Store.ActivityAllForExport(5000)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if format == "json" {
			grouped := map[string][]map[string]any{}
			for _, a := range items {
				key := sessionKeyForActivity(a)
				grouped[key] = append(grouped[key], map[string]any{
					"id": a.ID, "worker": a.Worker, "kind": a.Kind, "tool": a.Tool, "is_error": a.IsError,
					"summary": a.Summary, "detail": a.Detail, "created_at": a.CreatedAt,
				})
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%s-sessions-%s.json"`, t.ID, stamp))
			_ = json.NewEncoder(w).Encode(map[string]any{"task_id": t.ID, "sessions": grouped})
			return
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# Task #%s sessions\n\n", t.ID)
		fmt.Fprintf(&b, "- Description: %s\n- Goal: %s\n\n", t.Description, t.Goal)
		current := ""
		for _, a := range items {
			key := sessionKeyForActivity(a)
			if key != current {
				current = key
				fmt.Fprintf(&b, "\n## Session %s\n\n", key)
			}
			fmt.Fprintf(&b, "### %s · %s · %s\n\n%s\n\n", a.CreatedAt.Format(time.RFC3339), firstNonEmptyStr(a.Worker, "system"), firstNonEmptyStr(a.Kind, "step"), firstNonEmptyStr(a.Detail, a.Summary, "(empty)"))
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%s-sessions-%s.md"`, t.ID, stamp))
		_, _ = w.Write([]byte(b.String()))
		return
	}
	filter, ok := parseActivitySession(session)
	if !ok {
		writeErr(w, 400, "bad session")
		return
	}
	if filter.Main && filter.MainSeg == nil {
		seg, err := t.Store.CurrentMainSeg()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		filter.MainSeg = &seg
	}
	store, _, err := activitySessionStore(t, filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if store == nil {
		writeErr(w, 404, "session not found")
		return
	}
	items, _, err := store.ActivityPage(filter, 0, 5000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%s-%s-%s.json"`, t.ID, strings.ReplaceAll(session, ":", "-"), stamp))
		_ = json.NewEncoder(w).Encode(map[string]any{"task_id": t.ID, "session": session, "activities": activityDTOs(items)})
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Task #%s session %s\n\n", t.ID, session)
	for _, a := range items {
		fmt.Fprintf(&b, "### %s · %s · %s\n\n%s\n\n", a.CreatedAt.Format(time.RFC3339), firstNonEmptyStr(a.Worker, "system"), firstNonEmptyStr(a.Kind, "step"), firstNonEmptyStr(a.Detail, a.Summary, "(empty)"))
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%s-%s-%s.md"`, t.ID, strings.ReplaceAll(session, ":", "-"), stamp))
	_, _ = w.Write([]byte(b.String()))
}

// batchIntentControl applies pause/resume/cancel/rerun to several worker
// sessions of one task and returns per-intent receipts.
func (s *Server) batchIntentControl(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	var req struct {
		Action    string  `json:"action"`
		IntentIDs []int64 `json:"intent_ids"`
		Reason    string  `json:"reason"`
		Mode      string  `json:"mode"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "pause" && action != "resume" && action != "cancel" && action != "rerun" {
		writeErr(w, 400, "action must be pause|resume|cancel|rerun")
		return
	}
	if len(req.IntentIDs) == 0 || len(req.IntentIDs) > 500 {
		writeErr(w, 400, "intent_ids must contain 1-500 entries")
		return
	}
	type item struct {
		ID    int64  `json:"id"`
		OK    bool   `json:"ok"`
		State string `json:"state,omitempty"`
		Error string `json:"error,omitempty"`
	}
	items := make([]item, 0, len(req.IntentIDs))
	rerunCount := 0
	for _, iid := range req.IntentIDs {
		it := item{ID: iid}
		if iid <= 0 {
			it.Error = "bad intent id"
			items = append(items, it)
			continue
		}
		if action == "rerun" {
			node, err := t.Store.GetNode(iid)
			if err != nil || node == nil {
				it.Error = "intent not found"
				items = append(items, it)
				continue
			}
			reopened, err := t.Store.ReopenIntent(iid)
			if err != nil {
				it.Error = err.Error()
			} else if !reopened {
				it.Error = "intent is not rerunnable"
			} else {
				it.OK, it.State = true, "open"
				rerunCount++
			}
			items = append(items, it)
			continue
		}
		res, err := s.applyIntentControl(r.Context(), t, iid, action, req.Reason, req.Mode)
		if err != nil {
			it.Error = err.Error()
		} else {
			it.OK, it.State = true, res.State
		}
		items = append(items, it)
	}
	queued := false
	if rerunCount > 0 {
		var err error
		queued, err = s.admitTask(t, "resume")
		if err != nil {
			for i := range items {
				if items[i].OK && items[i].State == "open" {
					items[i].OK = false
					items[i].Error = "admission failed: " + err.Error()
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{"items": items, "queued": queued})
}

// buildMainSessionHandoff summarizes the previous main-agent segment so the
// new session starts with a compact brief instead of an empty context.
func (s *Server) buildMainSessionHandoff(ctx context.Context, t *Task, prevSeg int) (summary, suggested string) {
	filter := db.ActivitySessionFilter{Main: true, MainSeg: &prevSeg}
	items, _, err := t.Store.ActivityPage(filter, 0, 24)
	if err != nil || len(items) == 0 {
		return "", ""
	}
	var digest strings.Builder
	for _, a := range items {
		text := truncateBriefingStr(firstNonEmptyStr(a.Summary, a.Detail), 500)
		if text == "" {
			continue
		}
		fmt.Fprintf(&digest, "[%s|%s] %s\n", a.Kind, a.Worker, text)
	}
	if strings.TrimSpace(digest.String()) == "" {
		return "", ""
	}
	langName := lang.PromptName(s.aiLanguage())
	system := `You write a handoff brief when a Safeguard main-agent session is reset. Return ONLY JSON:
{"summary":"what was done, what is known, what is unresolved","suggested_prompt":"a ready-to-send message to continue the work"}
Write in ` + langName + `. Base it only on the transcript excerpt.`
	var parsed struct {
		Summary         string `json:"summary"`
		SuggestedPrompt string `json:"suggested_prompt"`
	}
	if _, err := s.aiCompleteJSON(ctx, nil, system, digest.String(), &parsed); err == nil && strings.TrimSpace(parsed.Summary) != "" {
		return parsed.Summary, parsed.SuggestedPrompt
	}
	// Deterministic fallback: last few non-empty summaries.
	lines := make([]string, 0, 4)
	for i := len(items) - 1; i >= 0 && len(lines) < 4; i-- {
		if text := truncateBriefingStr(firstNonEmptyStr(items[i].Summary, items[i].Detail), 200); text != "" {
			lines = append(lines, "- "+text)
		}
	}
	return "Previous session highlights:\n" + strings.Join(lines, "\n"), "Continue from the previous session and summarize the next steps."
}

func (s *Server) pgNewMainSessionHandoff(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	if s.engine.IsDeleting(t.ID) {
		writeErr(w, 409, "task is being deleted; cannot create a new session")
		return
	}
	prevSeg, _ := t.Store.CurrentMainSeg()
	summary, suggested := s.buildMainSessionHandoff(r.Context(), t, prevSeg)
	m, err := t.Store.NewMainSession()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if summary != "" {
		seg := m.Seq
		_, _ = t.Store.AppendActivity(db.Activity{
			Worker: "mainagent", Kind: "text",
			Summary: "Handoff from session #" + strconv.Itoa(prevSeg),
			Detail:  summary, MainSeg: &seg,
		})
	}
	writeJSON(w, 200, map[string]any{
		"seq": m.Seq, "created_at": rfc3339(m.CreatedAt), "current": m.Seq,
		"handoff": map[string]any{"from_segment": prevSeg, "summary": summary, "suggested_prompt": suggested},
	})
}
