package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
)

func (s *Server) listActionReportsHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	var taskID, findingID int64
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" {
		taskID, _ = strconv.ParseInt(raw, 10, 64)
	}
	if raw := strings.TrimSpace(q.Get("finding_id")); raw != "" {
		findingID, _ = strconv.ParseInt(raw, 10, 64)
	}
	status := strings.TrimSpace(q.Get("status"))
	riskLevel := strings.TrimSpace(q.Get("risk_level"))
	limit := atoiDefault(q.Get("limit"), 50)
	rows, err := pg.ListActionReportsFiltered(taskID, findingID, status, riskLevel, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	counts, _ := pg.ActionReportCounts(taskID)
	writeJSON(w, 200, map[string]any{"reports": rows, "count": len(rows), "counts": counts})
}

func (s *Server) getActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid report id")
		return
	}
	rep, err := pg.GetActionReport(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if rep == nil {
		writeErr(w, 404, "action report not found")
		return
	}
	writeJSON(w, 200, rep)
}

func (s *Server) createActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req db.ActionReport
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	created, err := pg.CreateActionReport(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, created)
}

func (s *Server) generateFindingActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	fid, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid finding id")
		return
	}
	var req struct {
		Audience string `json:"audience"`
		Language string `json:"language"`
	}
	_ = decode(w, r, &req)
	if raw := strings.TrimSpace(req.Language); raw != "" && !strings.EqualFold(raw, lang.Follow) {
		if _, ok := lang.ParseProcessLanguage(raw); !ok {
			writeErr(w, 400, "invalid language")
			return
		}
	}
	repLang := lang.ResolveOverride(req.Language, s.m.EffectiveReportLanguage())

	f, err := pg.GetFinding(fid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	var bindings []db.FindingTrafficBinding
	_ = pg.WithEvidenceTx(r.Context(), func(tx *sql.Tx) error {
		if ft, ferr := db.FindingTrafficTx(tx, fid); ferr == nil && ft != nil {
			bindings = ft.Bindings
		}
		return nil
	})
	var latestRun *db.VerificationRun
	if runs, rerr := pg.ListVerificationRuns(0, fid, "", 1); rerr == nil && len(runs) > 0 {
		latestRun = runs[0]
	}

	built := db.BuildActionReportFromFindingLang(f, bindings, latestRun, req.Audience, repLang)
	created, err := pg.CreateActionReport(built)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, created)
}

func (s *Server) generateLivingBriefingHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		TaskID     int64   `json:"task_id"`
		CompanyID  int64   `json:"company_id"`
		FindingIDs []int64 `json:"finding_ids"`
		Title      string  `json:"title"`
		Audience   string  `json:"audience"`
		Language   string  `json:"language"`
		UseLLM     *bool   `json:"use_llm"`
	}
	_ = decode(w, r, &req)
	if raw := strings.TrimSpace(req.Language); raw != "" && !strings.EqualFold(raw, lang.Follow) {
		if _, ok := lang.ParseProcessLanguage(raw); !ok {
			writeErr(w, 400, "invalid language")
			return
		}
	}
	repLang := lang.ResolveOverride(req.Language, s.m.EffectiveReportLanguage())
	useLLM := true
	if req.UseLLM != nil {
		useLLM = *req.UseLLM
	}
	rep, err := s.buildAndSaveLivingBriefing(r.Context(), pg, req.TaskID, req.CompanyID, req.FindingIDs, req.Title, req.Audience, repLang, useLLM)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, rep)
}

func (s *Server) patchActionReportStatusHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid report id")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	updated, err := pg.SetActionReportStatus(id, req.Status)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if updated == nil {
		writeErr(w, 404, "action report not found")
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) updateActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid report id")
		return
	}
	existing, err := pg.GetActionReport(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if existing == nil {
		writeErr(w, 404, "action report not found")
		return
	}
	var req db.ActionReport
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	req.ID = id
	if strings.TrimSpace(req.Title) == "" {
		req.Title = existing.Title
	}
	if strings.TrimSpace(req.Audience) == "" {
		req.Audience = existing.Audience
	}
	if strings.TrimSpace(req.Severity) == "" {
		req.Severity = existing.Severity
	}
	if strings.TrimSpace(req.BodyMD) == "" {
		req.BodyMD = existing.BodyMD
	}
	if strings.TrimSpace(req.Status) == "" {
		req.Status = existing.Status
	}
	updated, err := pg.UpdateActionReport(&req)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteActionReportHandler(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "invalid report id")
		return
	}
	if err := pg.DeleteActionReport(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
}

func livingBriefingSystemPrompt(langCode string) string {
	label := lang.PromptName(langCode)
	return `You are the "Safeguard Practical Loot & Plain-Language Briefing Officer". The user has just completed or retested a security assessment round, and you must report [Usable Loot + Plain-Language Conclusions] directly.
Strict rules:
1. Lead with usable loot! Put all retest-verified or high-confidence live/usable loot items into the loot_items array, sorted from highest to lowest exploitability value; do not pad loot_items with revoked/exhausted keys, invalid candidates, or pure negative conclusions.
2. Preserve EVERY character of plaintext credentials, API keys, tokens, username/password pairs, connection strings, injection parameters, and target URLs from the input evidence — NEVER mask, redact, or truncate them!
3. Be direct, practical, and non-repetitive (focus on outcomes rather than tool-by-tool process):
   - what_is_it: summarize asset coverage and live/limited loot counts
   - what_can_it_do: explain direct security/business impact and quota exposure
   - how_to_use: give actionable verification/retest commands or usage guidance
   - next_steps: give a prioritized actionable checklist
4. Write all natural-language text values (title, loot_items[].title, loot_items[].capability, loot_items[].verify_proof, what_is_it, what_can_it_do, how_to_use, next_steps) strictly in ` + label + `. Keep JSON keys, enum values (risk_level, kind, verify_status), URLs, secret_plain, and verify_cmd verbatim.
5. Return ONLY a single valid JSON object (no markdown fences or extra prose outside the JSON):
{"title":"...","risk_level":"critical|high|medium|low","loot_items":[{"finding_id":123,"kind":"api_key|credential|token|endpoint|database|admin_access","title":"short loot title","target":"endpoint or target","secret_plain":"full plaintext secret","capability":"what access or capability this grants","verify_cmd":"full verification command","verify_status":"retest_verified|limited_usable|observed_usable|unverified","verify_proof":"observed verification proof"}],"what_is_it":"...","what_can_it_do":"...","how_to_use":"...","next_steps":"..."}`
}

func (s *Server) buildAndSaveLivingBriefing(ctx context.Context, pg *db.DB, taskID, companyID int64, findingIDs []int64, customTitle, audience, langCode string, useLLM bool) (*db.ActionReport, error) {
	repLang := lang.ResolveOverride(langCode, s.m.EffectiveReportLanguage())
	in, err := pg.AssembleLivingBriefingInputsLang(taskID, companyID, findingIDs, customTitle, repLang)
	if err != nil {
		return nil, err
	}
	rep := db.BuildDeterministicLivingBriefingLang(in, audience, repLang)
	if useLLM {
		if prov, _, ok := s.globalProvider(); ok && prov != nil && len(in.Findings) > 0 {
			if synthesized := s.synthesizeBriefingWithLLM(ctx, prov, in, rep, repLang); synthesized != nil {
				rep = synthesized
			}
		}
	}
	return pg.UpsertLivingActionReportLang(rep, repLang)
}

func (s *Server) synthesizeBriefingWithLLM(ctx context.Context, realProv llm.Provider, in *db.BriefingInputs, det *db.ActionReport, langCode string) *db.ActionReport {
	if realProv == nil {
		return nil
	}
	payload := map[string]any{
		"default_title":   in.DefaultTitle,
		"task_goal":       in.TaskGoal,
		"audience":        det.Audience,
		"output_language": langCode,
		"risk_level":      det.RiskLevel,
		"asset_count":     len(in.Assets),
		"finding_count":   len(in.Findings),
		"det_loot":        det.LootItems,
	}
	var findingBriefs []map[string]any
	for i, f := range in.Findings {
		if i >= 20 {
			break
		}
		findingBriefs = append(findingBriefs, map[string]any{
			"id":             f.ID,
			"name":           f.Name,
			"vuln_class":     f.VulnClass,
			"severity":       f.Severity,
			"status":         f.Status,
			"funnel_verdict": f.FunnelVerdict,
			"value_tier":     f.ValueTier,
			"summary":        f.Summary,
			"evidence":       f.Evidence,
		})
	}
	payload["findings"] = findingBriefs
	reqBytes, _ := json.Marshal(payload)

	llmCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, err := streamCollectText(llmCtx, realProv, livingBriefingSystemPrompt(langCode), string(reqBytes), 4096)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, "{"); i >= 0 {
		if j := strings.LastIndex(raw, "}"); j > i {
			raw = raw[i : j+1]
		}
	}
	var parsed struct {
		Title       string                `json:"title"`
		RiskLevel   string                `json:"risk_level"`
		LootItems   []db.VerifiedLootItem `json:"loot_items"`
		WhatIsIt    string                `json:"what_is_it"`
		WhatCanItDo string                `json:"what_can_it_do"`
		HowToUse    string                `json:"how_to_use"`
		NextSteps   string                `json:"next_steps"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}

	out := *det
	out.GeneratedBy = "briefing-llm"
	if strings.TrimSpace(parsed.Title) != "" {
		out.Title = strings.TrimSpace(parsed.Title)
	}
	if rk := strings.ToLower(strings.TrimSpace(parsed.RiskLevel)); rk == "critical" || rk == "high" || rk == "medium" || rk == "low" {
		out.RiskLevel = rk
		out.Severity = rk
	}
	if len(parsed.LootItems) > 0 {
		detByFID := map[int64]db.VerifiedLootItem{}
		for _, dl := range det.LootItems {
			if dl.FindingID != nil {
				detByFID[*dl.FindingID] = dl
			}
		}
		for i := range parsed.LootItems {
			it := &parsed.LootItems[i]
			if it.FindingID != nil {
				if dl, ok := detByFID[*it.FindingID]; ok {
					if (strings.TrimSpace(it.SecretPlain) == "" || strings.Contains(it.SecretPlain, "****")) && dl.SecretPlain != "" {
						it.SecretPlain = dl.SecretPlain
					}
					if (strings.TrimSpace(it.VerifyCmd) == "" || strings.Contains(it.VerifyCmd, "****")) && dl.VerifyCmd != "" {
						it.VerifyCmd = dl.VerifyCmd
					}
					if it.Liveness == "" {
						it.Liveness = dl.Liveness
					}
					if it.ValueTier == "" {
						it.ValueTier = dl.ValueTier
					}
					if it.VerifierID == "" {
						it.VerifierID = dl.VerifierID
					}
					if len(it.SnapshotIDs) == 0 {
						it.SnapshotIDs = dl.SnapshotIDs
					}
				}
			}
		}
		out.LootItems = parsed.LootItems
	}
	if strings.TrimSpace(parsed.WhatIsIt) != "" {
		out.WhatIsIt = strings.TrimSpace(parsed.WhatIsIt)
	}
	if strings.TrimSpace(parsed.WhatCanItDo) != "" {
		out.WhatCanItDo = strings.TrimSpace(parsed.WhatCanItDo)
	}
	if strings.TrimSpace(parsed.HowToUse) != "" {
		out.HowToUse = strings.TrimSpace(parsed.HowToUse)
	}
	if strings.TrimSpace(parsed.NextSteps) != "" {
		out.NextSteps = strings.TrimSpace(parsed.NextSteps)
	}
	out.BodyMD = db.RenderLivingBriefingMarkdownLang(&out, langCode)
	return &out
}

// ---------- Host Agent Tools: generate_action_report & sync_task_briefing ----------

func (s *Server) toolGenerateActionReport() actool.CoreTool {
	desc := "Generate or update a Living Action Briefing summarizing verified plaintext loot items, risk level, verification commands, and plain-language impact/remediation."
	schema := objSchema(map[string]any{
		"task_id":    map[string]any{"type": "integer", "description": "Optional task ID to scope the briefing"},
		"company_id": map[string]any{"type": "integer", "description": "Optional company ID to scope the briefing"},
		"title":      strParam("Optional custom briefing title"),
		"audience":   strParam("Audience: bug_bounty | blue_team | executive (default bug_bounty)"),
		"language":   strParam("Optional output language override (follow, en, zh-CN, zh-TW, ja, ko, tr, fr, pt-BR, vi)"),
		"use_llm":    map[string]any{"type": "boolean", "description": "Whether to synthesize narrative sections with the active LLM (default true)"},
	})
	return wrTool("generate_action_report", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			TaskID    int64  `json:"task_id"`
			CompanyID int64  `json:"company_id"`
			Title     string `json:"title"`
			Audience  string `json:"audience"`
			Language  string `json:"language"`
			UseLLM    *bool  `json:"use_llm"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid input: " + err.Error()), nil
		}
		if rawLang := strings.TrimSpace(in.Language); rawLang != "" && !strings.EqualFold(rawLang, lang.Follow) {
			if _, ok := lang.ParseProcessLanguage(rawLang); !ok {
				return actool.Errorf("invalid language: " + rawLang), nil
			}
		}
		pg := s.m.PG()
		if pg == nil {
			return actool.Errorf("database unavailable"), nil
		}
		useLLM := true
		if in.UseLLM != nil {
			useLLM = *in.UseLLM
		}
		repLang := lang.ResolveOverride(in.Language, s.m.EffectiveReportLanguage())
		rep, err := s.buildAndSaveLivingBriefing(ctx, pg, in.TaskID, in.CompanyID, nil, in.Title, in.Audience, repLang, useLLM)
		if err != nil {
			return actool.Errorf("generate_action_report: " + err.Error()), nil
		}
		return jsonResult(rep)
	})
}

func (s *Server) toolSyncTaskBriefing() actool.CoreTool {
	desc := "Incrementally refresh/bump revision (vN -> vN+1) of an existing task's Living Action Briefing after new findings, loot, or retest verifications arrive."
	schema := objSchema(map[string]any{
		"task_id":  map[string]any{"type": "integer", "description": "Task ID whose briefing revision should be synchronized"},
		"language": strParam("Optional output language override (follow, en, zh-CN, zh-TW, ja, ko, tr, fr, pt-BR, vi)"),
	}, "task_id")
	return wrTool("sync_task_briefing", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			TaskID   int64  `json:"task_id"`
			Language string `json:"language"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || in.TaskID <= 0 {
			return actool.Errorf("task_id is required"), nil
		}
		if rawLang := strings.TrimSpace(in.Language); rawLang != "" && !strings.EqualFold(rawLang, lang.Follow) {
			if _, ok := lang.ParseProcessLanguage(rawLang); !ok {
				return actool.Errorf("invalid language: " + rawLang), nil
			}
		}
		pg := s.m.PG()
		if pg == nil {
			return actool.Errorf("database unavailable"), nil
		}
		repLang := lang.ResolveOverride(in.Language, s.m.EffectiveReportLanguage())
		rep, err := s.buildAndSaveLivingBriefing(ctx, pg, in.TaskID, 0, nil, "", "bug_bounty", repLang, false)
		if err != nil {
			return actool.Errorf("sync_task_briefing: " + err.Error()), nil
		}
		return jsonResult(rep)
	})
}
