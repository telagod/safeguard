package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
	"github.com/telagod/safeguard/llmrec"
)

// aiCompleteJSON calls the configured LLM with a strict-JSON system prompt and
// decodes the first JSON object in the reply into out.
func (s *Server) aiCompleteJSON(ctx context.Context, profileID *int64, system, user string, out any) (string, error) {
	raw, model, err := s.aiCompleteText(ctx, profileID, system, user)
	if err != nil {
		return "", err
	}
	obj, ok := extractJSONObject(raw)
	if !ok {
		return model, errors.New("model reply did not contain a JSON object")
	}
	if err := json.Unmarshal([]byte(obj), out); err != nil {
		return model, fmt.Errorf("decode model JSON: %w", err)
	}
	return model, nil
}

func (s *Server) aiCompleteText(ctx context.Context, profileID *int64, system, user string) (string, string, error) {
	var prov llm.Provider
	var cfg agent.Config
	var ok bool
	if profileID != nil && *profileID > 0 {
		prov, cfg, ok = s.providerForProfile(*profileID)
	}
	if !ok {
		prov, cfg, ok = s.globalProvider()
	}
	if !ok || prov == nil {
		return "", "", errors.New("LLM provider unavailable")
	}
	ctx = llmrec.WithDefaultWorker(ctx, "conversation_ai")
	raw, err := completeBriefingLLM(ctx, prov, cfg, system, user)
	return raw, cfg.Model, err
}

func (s *Server) aiLanguage() string {
	if s.m == nil {
		return "en"
	}
	return s.m.EffectiveReportLanguage()
}

// ---------- AI conversation triage (Tidy Up) ----------

func (s *Server) pgConversationTriagePropose(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Filter       json.RawMessage `json:"filter"`
		MaxItems     int             `json:"max_items"`
		LLMProfileID *int64          `json:"llm_profile_id"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.MaxItems <= 0 {
		req.MaxItems = 100
	}
	if req.MaxItems > 300 {
		req.MaxItems = 300
	}
	var f db.ConversationFilter
	if len(req.Filter) > 0 {
		if err := json.Unmarshal(req.Filter, &f); err != nil {
			writeErr(w, 400, "invalid filter: "+err.Error())
			return
		}
	}
	if f.View == "" {
		f.View = "active"
	}
	ids, err := pg.ListConversationIDs(f, req.MaxItems)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if len(ids) == 0 {
		writeErr(w, 400, "no conversations matched the triage filter")
		return
	}
	run, err := pg.CreateConversationTriageRun("", req.LLMProfileID, req.Filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	_ = pg.UpdateConversationTriageRun(run.ID, "running", len(ids), 0, "")
	go s.runConversationTriage(run.ID, ids, req.LLMProfileID)
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) runConversationTriage(runID int64, ids []int64, profileID *int64) {
	pg := s.m.pg
	langName := lang.PromptName(s.aiLanguage())
	system := `You are the conversation librarian for Safeguard, an authorized security assessment platform. Review each conversation digest and propose safe, reversible cleanup actions.

Allowed actions:
- archive: stale, duplicate, or dead-end thread with no ongoing value
- rename: cryptic or duplicate title; provide a concise specific title
- pin: active, important investigation worth keeping at the top
- unpin: no longer needs to be pinned
- tag: add 1-3 short topical tags
- keep: no change needed

Never propose delete or purge. Keep active, running, or finding-linked threads. Return ONLY a single JSON object:
{"proposals":[{"conversation_id":123,"action":"archive|rename|pin|unpin|tag|keep","title":"","tags":[],"reason":"","confidence":"high|medium|low"}]}
Write natural-language fields (title, tags, reason) in ` + langName + `. Emit one proposal per conversation_id in the input; never invent ids.`
	processed := 0
	for start := 0; start < len(ids); start += 20 {
		end := min(len(ids), start+20)
		batchIDs := ids[start:end]
		convs, err := pg.GetConversationsByIDs(batchIDs)
		if err != nil {
			_ = pg.UpdateConversationTriageRun(runID, "failed", len(ids), processed, err.Error())
			return
		}
		digests := make([]map[string]any, 0, len(convs))
		for _, c := range convs {
			lastSteps, _ := pg.ConversationActivitiesForExport(c.ID, 3)
			steps := make([]string, 0, len(lastSteps))
			for _, a := range lastSteps {
				steps = append(steps, truncateBriefingStr(firstNonEmptyStr(a.Summary, a.Detail), 240))
			}
			digests = append(digests, map[string]any{
				"conversation_id": c.ID,
				"title":           c.Title,
				"agent":           c.AgentKey,
				"last_activity":   c.LastActivityAt,
				"turns":           c.TurnCount,
				"errors":          c.ErrorCount,
				"cost_micros":     c.CostMicros,
				"outcome":         c.Outcome,
				"preview":         truncateBriefingStr(c.LastMessagePreview, 240),
				"finding_id":      c.FindingID,
				"task_id":         c.TaskID,
				"recent_steps":    steps,
			})
		}
		payload, _ := json.Marshal(map[string]any{"conversations": digests})
		var parsed struct {
			Proposals []struct {
				ConversationID int64    `json:"conversation_id"`
				Action         string   `json:"action"`
				Title          string   `json:"title"`
				Tags           []string `json:"tags"`
				Reason         string   `json:"reason"`
				Confidence     string   `json:"confidence"`
			} `json:"proposals"`
		}
		model, err := s.aiCompleteJSON(context.Background(), profileID, system, string(payload), &parsed)
		if err != nil {
			log.Printf("[triage %d] batch %d: %v", runID, start, err)
			_ = pg.UpdateConversationTriageRun(runID, "failed", len(ids), processed, err.Error())
			return
		}
		if model != "" {
			_ = pg.UpdateConversationTriageRun(runID, "running", len(ids), processed, "")
		}
		allowed := map[int64]bool{}
		for _, id := range batchIDs {
			allowed[id] = true
		}
		items := make([]db.ConversationTriageItem, 0, len(parsed.Proposals))
		for _, p := range parsed.Proposals {
			if !allowed[p.ConversationID] {
				continue
			}
			action := strings.ToLower(strings.TrimSpace(p.Action))
			switch action {
			case "archive", "rename", "pin", "unpin", "tag", "keep":
			default:
				continue
			}
			payloadMap := map[string]any{}
			if action == "rename" {
				title := strings.TrimSpace(p.Title)
				if title == "" || len([]rune(title)) > maxConversationTitleRunes {
					continue
				}
				payloadMap["title"] = title
			}
			if action == "tag" {
				tags := make([]string, 0, len(p.Tags))
				for _, tag := range p.Tags {
					if t := strings.TrimSpace(tag); t != "" {
						tags = append(tags, t)
					}
				}
				if len(tags) == 0 {
					continue
				}
				payloadMap["tags"] = tags
			}
			rawPayload, _ := json.Marshal(payloadMap)
			conf := strings.ToLower(strings.TrimSpace(p.Confidence))
			if conf != "high" && conf != "medium" && conf != "low" {
				conf = "medium"
			}
			items = append(items, db.ConversationTriageItem{
				ConversationID: p.ConversationID,
				Action:         action,
				Payload:        rawPayload,
				Reason:         truncateBriefingStr(p.Reason, 300),
				Confidence:     conf,
			})
		}
		if err := pg.AddConversationTriageItems(runID, items); err != nil {
			_ = pg.UpdateConversationTriageRun(runID, "failed", len(ids), processed, err.Error())
			return
		}
		processed += len(batchIDs)
		_ = pg.UpdateConversationTriageRun(runID, "running", len(ids), processed, "")
	}
	_ = pg.UpdateConversationTriageRun(runID, "completed", len(ids), processed, "")
}

func (s *Server) pgConversationTriageGet(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad triage run id")
		return
	}
	run, err := pg.GetConversationTriageRun(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if run == nil {
		writeErr(w, 404, "triage run not found")
		return
	}
	items, err := pg.ListConversationTriageItems(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"run": run, "items": items})
}

func (s *Server) pgConversationTriageApply(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad triage run id")
		return
	}
	var req struct {
		ItemIDs  []int64 `json:"item_ids"`
		ApplyAll bool    `json:"apply_all"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	items, err := pg.ListConversationTriageItems(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	selected := map[int64]bool{}
	for _, itemID := range req.ItemIDs {
		selected[itemID] = true
	}
	applied := 0
	results := []map[string]any{}
	for _, it := range items {
		if it.AppliedAt != nil {
			continue
		}
		if !req.ApplyAll && !selected[it.ID] {
			continue
		}
		if !it.Accepted {
			continue
		}
		var applyErr error
		switch it.Action {
		case "archive":
			_, applyErr = pg.ArchiveConversations([]int64{it.ConversationID}, true)
		case "pin":
			_, applyErr = pg.PinConversations([]int64{it.ConversationID}, true)
		case "unpin":
			_, applyErr = pg.PinConversations([]int64{it.ConversationID}, false)
		case "rename":
			var payload struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal(it.Payload, &payload)
			if strings.TrimSpace(payload.Title) == "" {
				applyErr = errors.New("missing title")
			} else {
				_, applyErr = pg.UpdateConversation(it.ConversationID, db.ConversationPatch{Title: &payload.Title, TitleSource: strPtr("ai")})
			}
		case "tag":
			var payload struct {
				Tags []string `json:"tags"`
			}
			_ = json.Unmarshal(it.Payload, &payload)
			if c, err := pg.GetConversation(it.ConversationID); err != nil || c == nil {
				applyErr = errors.New("conversation not found")
			} else {
				applyErr = pg.SetConversationTags(it.ConversationID, mergeTags(c.OutcomeTags, nil, payload.Tags, nil))
			}
		case "keep":
			applyErr = nil
		}
		row := map[string]any{"id": it.ID, "conversation_id": it.ConversationID, "action": it.Action}
		if applyErr != nil {
			row["ok"] = false
			row["error"] = applyErr.Error()
		} else {
			row["ok"] = true
			applied++
			_ = pg.MarkConversationTriageItemApplied(it.ID)
		}
		results = append(results, row)
	}
	writeJSON(w, 200, map[string]any{"applied": applied, "results": results})
}

func strPtr(s string) *string { return &s }

// ---------- Resume recap ----------

func (s *Server) pgConversationRecap(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Refresh bool `json:"refresh"`
	}
	_ = decode(w, r, &req)
	if !req.Refresh {
		if cached, err := pg.GetConversationRecap(c.ID); err == nil && cached != nil && cached.ActivityCursor >= c.LastActivityID {
			writeJSON(w, 200, cached)
			return
		}
	}
	digest, cursor, err := s.conversationDigest(r.Context(), c.ID, 24)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	langName := lang.PromptName(s.aiLanguage())
	system := `You summarize a security investigation chat so an operator can resume it later. Return ONLY a single JSON object:
{"summary":"3-4 sentences on what was investigated and concluded","next_step":"one concrete next action","suggested_prompt":"a ready-to-send follow-up message","open_questions":"unresolved questions, or empty"}
Write in ` + langName + `. Base the summary only on the transcript; do not invent facts.`
	recap := &db.ConversationRecap{ConversationID: c.ID, ActivityCursor: cursor}
	var parsed struct {
		Summary         string `json:"summary"`
		NextStep        string `json:"next_step"`
		SuggestedPrompt string `json:"suggested_prompt"`
		OpenQuestions   string `json:"open_questions"`
	}
	model, err := s.aiCompleteJSON(r.Context(), c.LLMProfileID, system, "Conversation title: "+c.Title+"\n\n"+digest, &parsed)
	if err != nil {
		// Deterministic fallback so the Continue view still works without an LLM.
		recap.Summary = firstNonEmptyStr(c.OutcomeSummary, truncateBriefingStr(c.LastMessagePreview, 300), "No summary available yet.")
		recap.NextStep = "Continue the investigation from the last step."
		recap.SuggestedPrompt = "Continue where we left off and summarize the next steps."
		recap.OpenQuestions = ""
		recap.Model = "fallback"
	} else {
		recap.Summary = parsed.Summary
		recap.NextStep = parsed.NextStep
		recap.SuggestedPrompt = parsed.SuggestedPrompt
		recap.OpenQuestions = parsed.OpenQuestions
		recap.Model = model
	}
	if err := pg.UpsertConversationRecap(recap); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	recap.CreatedAt = time.Now()
	writeJSON(w, 200, recap)
}

// ---------- Ask across conversations ----------

func (s *Server) pgConversationAsk(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Question string `json:"question"`
		Agent    string `json:"agent"`
		Limit    int    `json:"limit"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	question := strings.TrimSpace(req.Question)
	if question == "" {
		writeErr(w, 400, "question is required")
		return
	}
	if req.Limit <= 0 || req.Limit > 12 {
		req.Limit = 8
	}
	hits := []db.ConversationSearchHit{}
	seen := map[int64]bool{}
	addHits := func(term string) {
		items, err := pg.SearchConversations(term, req.Agent, nil, nil, 0, req.Limit)
		if err != nil {
			return
		}
		for _, h := range items {
			if !seen[h.ActivityID] {
				seen[h.ActivityID] = true
				hits = append(hits, h)
			}
		}
	}
	addHits(question)
	if len(hits) < req.Limit {
		for _, kw := range askKeywords(question) {
			addHits(kw)
			if len(hits) >= req.Limit*2 {
				break
			}
		}
	}
	if len(hits) > req.Limit {
		hits = hits[:req.Limit]
	}
	type citation struct {
		ConversationID int64  `json:"conversation_id"`
		ActivityID     int64  `json:"activity_id"`
		Title          string `json:"title"`
		Snippet        string `json:"snippet"`
	}
	citations := make([]citation, 0, len(hits))
	for _, h := range hits {
		citations = append(citations, citation{ConversationID: h.ConversationID, ActivityID: h.ActivityID, Title: h.Title, Snippet: h.Snippet})
	}
	if len(hits) == 0 {
		writeJSON(w, 200, map[string]any{"answer": "No relevant conversations were found for that question.", "citations": []citation{}, "used_count": 0})
		return
	}
	var ctxBuilder strings.Builder
	for i, h := range hits {
		fmt.Fprintf(&ctxBuilder, "[%d] conversation_id=%d activity_id=%d title=%q\n%s\n\n", i+1, h.ConversationID, h.ActivityID, h.Title, h.Snippet)
	}
	langName := lang.PromptName(s.aiLanguage())
	system := `You answer questions using ONLY the provided conversation excerpts from Safeguard, an authorized security assessment platform.
Cite every claim as [conv:<conversation_id>#<activity_id>] using ids from the excerpts. If the excerpts do not contain the answer, say so explicitly.
Return ONLY a single JSON object: {"answer":"...","citations":[{"conversation_id":123,"activity_id":456}]}
Write the answer in ` + langName + `.`
	var parsed struct {
		Answer    string `json:"answer"`
		Citations []struct {
			ConversationID int64 `json:"conversation_id"`
			ActivityID     int64 `json:"activity_id"`
		} `json:"citations"`
	}
	_, err := s.aiCompleteJSON(r.Context(), nil, system, "Question: "+question+"\n\nExcerpts:\n"+ctxBuilder.String(), &parsed)
	if err != nil || strings.TrimSpace(parsed.Answer) == "" {
		// Extractive fallback: list the matching snippets with citations.
		var b strings.Builder
		b.WriteString("Relevant prior conversations:\n")
		for _, h := range hits {
			fmt.Fprintf(&b, "- [conv:%d#%d] %s — %s\n", h.ConversationID, h.ActivityID, firstNonEmptyStr(h.Title, "Untitled"), h.Snippet)
		}
		writeJSON(w, 200, map[string]any{"answer": b.String(), "citations": citations, "used_count": len(hits), "fallback": true})
		return
	}
	writeJSON(w, 200, map[string]any{"answer": parsed.Answer, "citations": citations, "used_count": len(hits)})
}

func askKeywords(question string) []string {
	fields := strings.FieldsFunc(question, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r < 0x4e00
	})
	out := []string{}
	seen := map[string]bool{}
	for _, f := range fields {
		f = strings.ToLower(strings.TrimSpace(f))
		if len([]rune(f)) < 2 || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
		if len(out) >= 6 {
			break
		}
	}
	return out
}

// ---------- Promote conversation to task / memory ----------

func (s *Server) pgConversationTaskDraft(w http.ResponseWriter, r *http.Request) {
	_, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	digest, _, err := s.conversationDigest(r.Context(), c.ID, 40)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	langName := lang.PromptName(s.aiLanguage())
	system := `You draft a Safeguard security assessment task from a chat transcript. Return ONLY a single JSON object:
{"name":"short task name","description":"what is being tested and why","goal":"concrete measurable goal","scope_hints":["domains/IPs/URLs mentioned"],"company_ids":[],"notes":"caveats or assumptions"}
Write in ` + langName + `. Do not invent targets that are not mentioned in the transcript.`
	var draft struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Goal        string   `json:"goal"`
		ScopeHints  []string `json:"scope_hints"`
		CompanyIDs  []int64  `json:"company_ids"`
		Notes       string   `json:"notes"`
	}
	model, err := s.aiCompleteJSON(r.Context(), c.LLMProfileID, system, "Conversation title: "+c.Title+"\n\n"+digest, &draft)
	if err != nil {
		draft.Name = c.Title
		draft.Description = firstNonEmptyStr(c.LastMessagePreview, c.Title)
		draft.Goal = fmt.Sprintf("Continue and validate the investigation from conversation #%d", c.ID)
		draft.Notes = "Draft generated without an LLM; review before creating."
		model = "fallback"
	}
	writeJSON(w, 200, map[string]any{"draft": draft, "model": model, "source_conversation_id": c.ID})
}

func (s *Server) pgConversationPromote(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Kind      string `json:"kind"` // memory | task
		Title     string `json:"title"`
		Content   string `json:"content"`
		Category  string `json:"category"`
		CompanyID *int64 `json:"company_id"`
		TaskID    *int64 `json:"task_id"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Kind)) {
	case "task":
		if req.TaskID == nil || *req.TaskID <= 0 {
			writeErr(w, 400, "task_id is required; create the task with source_conversation_id to link it")
			return
		}
		if err := pg.LinkConversationTask(c.ID, *req.TaskID); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"linked": true, "task_id": *req.TaskID})
	case "memory":
		title := strings.TrimSpace(req.Title)
		content := strings.TrimSpace(req.Content)
		if title == "" || content == "" {
			digest, _, err := s.conversationDigest(r.Context(), c.ID, 24)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			langName := lang.PromptName(s.aiLanguage())
			system := `Extract one reusable lesson or technique from this security investigation chat. Return ONLY JSON:
{"title":"short title","content":"reusable knowledge in 2-5 sentences","category":"technique|target|payload|lesson|tool|other"}
Write in ` + langName + `.`
			var parsed struct {
				Title    string `json:"title"`
				Content  string `json:"content"`
				Category string `json:"category"`
			}
			if _, err := s.aiCompleteJSON(r.Context(), c.LLMProfileID, system, digest, &parsed); err == nil {
				if title == "" {
					title = parsed.Title
				}
				if content == "" {
					content = parsed.Content
				}
				if req.Category == "" {
					req.Category = parsed.Category
				}
			}
			if title == "" {
				title = firstNonEmptyStr(c.Title, fmt.Sprintf("Conversation #%d", c.ID))
			}
			if content == "" {
				content = firstNonEmptyStr(c.OutcomeSummary, c.LastMessagePreview, title)
			}
		}
		mem, err := pg.UpsertTaskMemory(db.TaskMemoryInput{
			CompanyID:            req.CompanyID,
			Category:             req.Category,
			Title:                title,
			Content:              content,
			SourceConversationID: &c.ID,
			Confidence:           "observed",
			CreatedBy:            "conversation",
		})
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"memory": mem})
	default:
		writeErr(w, 400, "kind must be task or memory")
	}
}

// ---------- Natural-language batch plan ----------

func randomToken() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

func (s *Server) operationsPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Utterance string          `json:"utterance"`
		Context   json.RawMessage `json:"context"`
		ProfileID *int64          `json:"llm_profile_id"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	utterance := strings.TrimSpace(req.Utterance)
	if utterance == "" {
		writeErr(w, 400, "utterance is required")
		return
	}
	langName := lang.PromptName(s.aiLanguage())
	system := `You translate an operator's natural-language batch request into a structured Safeguard batch plan.

Entities and allowed actions:
- tasks: pause, resume, archive, delete, category, pin, unpin, set_llm_profile
- findings: status, report_state, severity, delete, restore, retest, verify
- assets: delete, triage
- conversations: archive, unarchive, trash, restore, purge, pin, unpin, tag, untag, outcome, profile, target_gate
- intents: pause, resume, cancel, rerun

Filter fields:
- tasks: status, category_id, company_id, query, pinned, queued
- findings: severity, status, report_state, verification_status, funnel_verdict, task_id, query, company, include_deleted
- assets: company_id, task_id, type, query
- conversations: view (active|archived|trash|pinned|unread|needs_attention), q, agent, outcome, tag, linked
- intents: state (params.task_id is required)

Return ONLY a single JSON object:
{"entity":"...","action":"...","filter":{...},"params":{...},"explanation":"...","risk":"low|medium|high"}
Never invent actions outside the allowlist. Prefer archive/trash over purge/delete. Write explanation in ` + langName + `.`
	contextText := ""
	if len(req.Context) > 0 {
		contextText = "\n\nContext: " + string(req.Context)
	}
	var plan struct {
		Entity      string          `json:"entity"`
		Action      string          `json:"action"`
		Filter      json.RawMessage `json:"filter"`
		Params      map[string]any  `json:"params"`
		Explanation string          `json:"explanation"`
		Risk        string          `json:"risk"`
	}
	model, err := s.aiCompleteJSON(r.Context(), req.ProfileID, system, "Request: "+utterance+contextText, &plan)
	if err != nil {
		writeErr(w, 503, "could not plan the request: "+err.Error())
		return
	}
	plan.Entity = strings.ToLower(strings.TrimSpace(plan.Entity))
	plan.Action = strings.ToLower(strings.TrimSpace(plan.Action))
	def, ok := s.operationDef(plan.Entity, plan.Action)
	if !ok {
		writeErr(w, 400, fmt.Sprintf("the model proposed an unsupported operation %s.%s", plan.Entity, plan.Action))
		return
	}
	if plan.Params == nil {
		plan.Params = map[string]any{}
	}
	scope := operationScope{Mode: "filter", Filter: plan.Filter}
	preview, err := s.buildOperationPreview(r.Context(), operationRequest{Entity: plan.Entity, Action: plan.Action, Scope: scope, Params: plan.Params})
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	risk := strings.ToLower(strings.TrimSpace(plan.Risk))
	if risk != "low" && risk != "medium" && risk != "high" {
		risk = def.Risk
	}
	token := randomToken()
	bp, err := s.m.pg.CreateBatchPlan(&db.BatchPlan{
		Actor:          s.approver(r),
		Utterance:      utterance,
		Entity:         plan.Entity,
		Action:         plan.Action,
		Filter:         plan.Filter,
		Params:         jsonRaw(plan.Params),
		Explanation:    plan.Explanation,
		Risk:           risk,
		EstimatedCount: preview.Matched,
		Token:          token,
		ExpiresAt:      time.Now().Add(10 * time.Minute),
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"plan":        bp,
		"preview":     preview,
		"token":       token,
		"model":       model,
		"entity":      plan.Entity,
		"action":      plan.Action,
		"explanation": plan.Explanation,
		"risk":        risk,
	})
}

func (s *Server) operationsExecute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlanToken      string `json:"plan_token"`
		IdempotencyKey string `json:"idempotency_key"`
		Force          bool   `json:"force"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(req.PlanToken) == "" {
		writeErr(w, 400, "plan_token is required")
		return
	}
	plan, err := s.m.pg.GetBatchPlanByToken(strings.TrimSpace(req.PlanToken))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if plan == nil {
		writeErr(w, 404, "plan not found")
		return
	}
	if plan.UsedAt != nil {
		writeErr(w, 409, "plan was already executed")
		return
	}
	if time.Now().After(plan.ExpiresAt) {
		writeErr(w, 409, "plan has expired; ask again")
		return
	}
	var params map[string]any
	_ = json.Unmarshal(plan.Params, &params)
	scope := operationScope{Mode: "filter", Filter: plan.Filter}
	targets, err := s.resolveOperationTargets(r.Context(), plan.Entity, scope, params)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !req.Force && len(targets) != plan.EstimatedCount {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "plan_stale", "estimated_count": plan.EstimatedCount, "matched": len(targets),
		})
		return
	}
	op, err := s.createOperation(r.Context(), s.approver(r), operationRequest{
		Entity: plan.Entity, Action: plan.Action, Scope: scope, Params: params, IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	_ = s.m.pg.MarkBatchPlanUsed(plan.ID)
	writeJSON(w, http.StatusAccepted, map[string]any{"operation": op})
}
