package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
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
	// Only the managed generator may assign a living report's update key.
	req.ScopeKey = ""
	req.ScopeStats = nil
	if req.FindingID != nil {
		f, err := pg.GetFinding(*req.FindingID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if f == nil || (req.TaskID != nil && (f.TaskID == nil || *f.TaskID != *req.TaskID)) {
			writeErr(w, 400, db.ErrBriefingScope.Error())
			return
		}
		req.TaskID = f.TaskID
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
		UseLLM   *bool  `json:"use_llm"`
	}
	if err := decodeScopedRequest(w, r, &req); err != nil || !validBriefingAudience(req.Audience) {
		writeErr(w, 400, "invalid report request")
		return
	}
	if raw := strings.TrimSpace(req.Language); raw != "" && !strings.EqualFold(raw, lang.Follow) {
		if _, ok := lang.ParseProcessLanguage(raw); !ok {
			writeErr(w, 400, "invalid language")
			return
		}
	}
	repLang := lang.ResolveOverride(req.Language, s.m.EffectiveReportLanguage())
	// A global provider is a separate recipient of the selected plaintext.
	useLLM := req.UseLLM != nil && *req.UseLLM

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
	var synthNote string
	if useLLM && repLang != lang.EN {
		if prov, cfg, ok := s.globalProvider(); ok && prov != nil {
			genCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 120*time.Second)
			defer cancel()
			if synth, serr := s.synthesizeFindingActionReportWithLLM(genCtx, prov, cfg, f, bindings, latestRun, built, repLang); serr != nil {
				log.Printf("[action-report] LLM localization failed (finding=%d lang=%s): %v", fid, repLang, serr)
				synthNote = "LLM localization fallback (deterministic template): " + truncateBriefingStr(serr.Error(), 180)
			} else if synth != nil {
				built = synth
			}
		}
	}
	created, err := pg.CreateActionReport(built)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if synthNote != "" {
		created.SynthesisNote = synthNote
	}
	writeJSON(w, 201, created)
}

func validBriefingAudience(a string) bool {
	switch strings.ToLower(strings.TrimSpace(a)) {
	case "", "bug_bounty", "blue_team", "executive":
		return true
	}
	return false
}

// A partially decoded request must never silently widen a report or a
// notification filter. Reject ambiguous object keys before typed decoding.
func validateScopeFields(raw []byte, top bool) error {
	invalid := errors.New("invalid or ambiguous scope")
	dec := json.NewDecoder(bytes.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return invalid
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return invalid
		}
		name, ok := key.(string)
		if !ok || seen[name] || name != strings.ToLower(name) {
			return invalid
		}
		seen[name] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil || string(value) == "null" {
			return invalid
		}
		if top && ((name == "task_id" || name == "company_id") && string(value) == "0" ||
			name == "filter" && validateScopeFields(value, false) != nil) {
			return invalid
		}
	}
	return nil
}

func decodeScopedRequest(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("missing request body")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, decodeMaxBytes))
	if err != nil {
		return err
	}
	return decodeScopedBytes(raw, dst)
}

func decodeScopedBytes(raw []byte, dst any) error {
	if len(raw) > decodeMaxBytes {
		return errors.New("report input is too large")
	}
	if err := validateScopeFields(raw, true); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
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
		Global     bool    `json:"global"`
		Title      string  `json:"title"`
		Audience   string  `json:"audience"`
		Language   string  `json:"language"`
		UseLLM     *bool   `json:"use_llm"`
	}
	if err := decodeScopedRequest(w, r, &req); err != nil || !validBriefingAudience(req.Audience) ||
		req.Global != (req.TaskID == 0 && req.CompanyID == 0 && req.FindingIDs == nil) {
		writeErr(w, 400, "specify a task, company, finding selection or explicit global scope")
		return
	}
	if raw := strings.TrimSpace(req.Language); raw != "" && !strings.EqualFold(raw, lang.Follow) {
		if _, ok := lang.ParseProcessLanguage(raw); !ok {
			writeErr(w, 400, "invalid language")
			return
		}
	}
	repLang := lang.ResolveOverride(req.Language, s.m.EffectiveReportLanguage())
	useLLM := false
	if req.UseLLM != nil {
		useLLM = *req.UseLLM
	}
	genCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 240*time.Second)
	defer cancel()
	rep, err := s.buildAndSaveLivingBriefing(genCtx, pg, req.TaskID, req.CompanyID, req.FindingIDs, req.Title, req.Audience, repLang, useLLM)
	if errors.Is(err, db.ErrBriefingScope) {
		writeErr(w, 400, err.Error())
		return
	}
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
	if existing.ScopeKey != "" && req.Audience != existing.Audience {
		writeErr(w, 400, "generate a separate report for a different audience")
		return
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
1. Lead with funnel-verified official loot ONLY. The input det_loot already passed classification/verification; keep exactly those loot items (never add items, never include self-hosted gateway / agent-platform keys such as LiteLLM, One-API, New-API, Dify, Open WebUI, Ollama, vLLM, Flowise, n8n, Langflow, AgentGoat, or other relay/agent platforms), revoked/exhausted keys, dead candidates, invalid candidates, or pure negative conclusions.
2. Official vendor keys (OpenAI/Anthropic/Gemini/Vertex/Azure OpenAI/Bedrock/OpenRouter/DeepSeek/Groq/xAI/HuggingFace/DashScope/Mistral/Cohere/Together/Perplexity) are the highest priority. Preserve their origin field and provider/category exactly from det_loot.
3. Preserve EVERY character of plaintext credentials, API keys, tokens, username/password pairs, connection strings, injection parameters, and target URLs from the input evidence — NEVER mask, redact, or truncate them!
4. Billing tier must come only from observed evidence (balance/credits/quota/rate-limit/metadata); never invent or guess a paid/free tier. Leave quota_note empty when unknown.
5. Be direct, practical, and non-repetitive (focus on outcomes rather than tool-by-tool process):
   - what_is_it: summarize asset coverage and live/limited official loot counts
   - what_can_it_do: explain direct security/business impact and quota exposure
   - how_to_use: give actionable verification/retest commands or usage guidance
   - next_steps: give a prioritized actionable checklist
6. Write ALL natural-language text values (title, loot_items[].title, loot_items[].capability, loot_items[].quota_note, loot_items[].verify_proof, what_is_it, what_can_it_do, how_to_use, next_steps) strictly in ` + label + `. Even when the input findings, default_title, or det_loot are written in English or another language, you MUST translate and rewrite every natural-language description, capability explanation, and proof summary into ` + label + ` — never copy untranslated English prose when the target language is not English. Keep JSON keys, enum values (risk_level, kind, verify_status, origin), target URLs, secret_plain, and verify_cmd verbatim.
7. Return ONLY a single valid JSON object (no markdown fences, no thinking tags, and no extra prose outside the JSON):
{"title":"...","risk_level":"critical|high|medium|low","loot_items":[{"finding_id":123,"kind":"api_key|credential|token|endpoint|database|admin_access","origin":"official|cloud_iam|gateway|agent_platform|unknown","category":"ai_llm_keys","provider":"openai","title":"short loot title","target":"endpoint or target","secret_plain":"full plaintext secret","capability":"what access or capability this grants","verify_cmd":"full verification command","verify_status":"retest_verified|limited_usable|observed_usable","verify_proof":"observed verification proof"}],"what_is_it":"...","what_can_it_do":"...","how_to_use":"...","next_steps":"..."}`
}

func findingActionReportSystemPrompt(langCode string) string {
	label := lang.PromptName(langCode)
	return `You are a senior security report localizer and editor for Safeguard. Translate and adapt the structured single-finding POE action report fields into ` + label + `.
Strict rules:
1. Write title, summary, impact, and remediation strictly in ` + label + `, even when the input finding fields are in English or another language.
2. Tailor focus and tone to the specified audience (bug_bounty, blue_team, or executive).
3. Keep ALL technical artifacts strictly verbatim: plaintext credentials/API keys/tokens, target URLs, HTTP endpoints/parameters, curl/PoC verification commands, CVE/CWE IDs, CVSS vector/score, and traffic snapshot IDs. Never mask or truncate secrets.
4. Return ONLY a single valid JSON object (no markdown fences, no thinking tags, and no extra prose outside the JSON):
{"title":"...","summary":"...","impact":"...","remediation":"..."}`
}

var thinkBlockRe = regexp.MustCompile(`(?is)<think>.*?</think>`)

func truncateBriefingStr(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func stripMarkdownFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		rest := s[nl+1:]
		if end := strings.LastIndex(rest, "```"); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
		return strings.TrimSpace(rest)
	}
	return s
}

func extractJSONObject(raw string) (string, bool) {
	cleaned := thinkBlockRe.ReplaceAllString(raw, "")
	if idx := strings.LastIndex(strings.ToLower(cleaned), "</think>"); idx >= 0 {
		cleaned = cleaned[idx+len("</think>"):]
	}
	cleaned = stripMarkdownFence(cleaned)

	if json.Valid([]byte(cleaned)) && strings.HasPrefix(cleaned, "{") {
		return cleaned, true
	}
	best := ""
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(cleaned[i:]))
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			continue
		}
		end := int(dec.InputOffset())
		if end > 0 && i+end <= len(cleaned) {
			cand := strings.TrimSpace(cleaned[i : i+end])
			if json.Valid([]byte(cand)) && len(cand) > len(best) {
				best = cand
			}
		}
	}
	if best != "" {
		return best, true
	}
	return "", false
}

func isMaxTokensParamErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "max_tokens") || strings.Contains(msg, "max_output_tokens") || strings.Contains(msg, "max_completion_tokens")
}

func isThinkingParamErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "thinking") || strings.Contains(msg, "reasoning")
}

func isThinkingBetweenToolsErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "between_tools") && strings.Contains(msg, "thinking")
}

func completeBriefingLLM(ctx context.Context, prov llm.Provider, cfg agent.Config, system, user string) (string, error) {
	if prov == nil {
		return "", fmt.Errorf("llm provider unavailable")
	}
	maxTok := 16384
	if cfg.MaxTokens > 0 {
		maxTok = min(cfg.MaxTokens, 32768)
	}
	thinking := "disabled"
	if cfg.Format == llm.FormatAnthropic || cfg.Format == agent.FormatBedrockGateway {
		thinking = ""
	}
	// Stream defaults true on zero-valued Config only if explicitly configured; respect cfg.Stream
	// and handle both Complete and Stream cleanly. Never force Temperature because OpenAI Responses /
	// reasoning endpoints reject temperature alongside reasoning settings.
	runOnce := func(tok int, th string) (string, string, error) {
		req := llm.CompletionRequest{
			System:    []string{system},
			Messages:  []llm.Message{llm.UserText(user)},
			MaxTokens: tok,
			Thinking:  th,
		}
		if cfg.Format != "" && !cfg.Stream {
			msg, stop, _, err := prov.Complete(ctx, req)
			return msg.Text(), stop, err
		}
		acc := llm.NewAccumulator()
		for ev, err := range prov.Stream(ctx, req) {
			if err != nil {
				return "", "", err
			}
			acc.Add(ev)
		}
		return acc.Message().Text(), acc.StopReason, nil
	}

	text, stop, err := runOnce(maxTok, thinking)
	if err != nil && isThinkingBetweenToolsErr(err) {
		thinking = "between_tools"
		text, stop, err = runOnce(maxTok, thinking)
	} else if err != nil && thinking == "disabled" && isThinkingParamErr(err) {
		thinking = ""
		text, stop, err = runOnce(maxTok, thinking)
	}
	if err != nil && isMaxTokensParamErr(err) {
		for _, fallbackTok := range []int{8192, 4096} {
			if maxTok > fallbackTok {
				maxTok = fallbackTok
				text, stop, err = runOnce(maxTok, thinking)
				if err == nil || !isMaxTokensParamErr(err) {
					break
				}
			}
		}
	}
	if err == nil && (stop == "max_tokens" || stop == "length") {
		escalated := 64000
		if cfg.MaxTokens > 0 && cfg.MaxTokens < escalated {
			escalated = cfg.MaxTokens
		}
		if escalated > maxTok {
			text, stop, err = runOnce(escalated, thinking)
		}
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("empty text response from model (stop=%s)", stop)
	}
	return text, nil
}

func (s *Server) buildAndSaveLivingBriefing(ctx context.Context, pg *db.DB, taskID, companyID int64, findingIDs []int64, customTitle, audience, langCode string, useLLM bool) (*db.ActionReport, error) {
	repLang := lang.ResolveOverride(langCode, s.m.EffectiveReportLanguage())
	in, err := pg.AssembleLivingBriefingInputsLang(taskID, companyID, findingIDs, customTitle, repLang)
	if err != nil {
		return nil, err
	}
	detRep := db.BuildDeterministicLivingBriefingLang(in, audience, repLang)
	rep := detRep
	var synthNote string
	// AI-curated cards are the authoritative briefing loot: only cards the AI
	// judged confirmed/limited enter. When none exist yet and an LLM is
	// available, curate the scope first; otherwise keep the deterministic
	// fallback.
	if len(in.Findings) > 0 {
		cards, cerr := pg.BriefingCardsForScope(taskID, companyID, findingIDs)
		if cerr != nil {
			log.Printf("[briefing] load curated cards failed (scope=%s): %v", in.ScopeKey, cerr)
		}
		if len(cards) == 0 && useLLM {
			if prov, _, ok := s.globalProvider(); ok && prov != nil {
				if _, _, cerr := s.curateBriefingCardsSync(ctx, pg, taskID, companyID, findingIDs, repLang, 12, nil); cerr != nil {
					log.Printf("[briefing] AI curation failed (scope=%s): %v", in.ScopeKey, cerr)
					synthNote = "AI curation fallback (deterministic extraction): " + truncateBriefingStr(cerr.Error(), 180)
				} else if cards, cerr = pg.BriefingCardsForScope(taskID, companyID, findingIDs); cerr != nil {
					log.Printf("[briefing] reload curated cards failed (scope=%s): %v", in.ScopeKey, cerr)
				}
			}
		}
		if len(cards) > 0 {
			cardRep := db.BuildLivingBriefingWithLootLang(in, audience, repLang, db.BriefingCardsToLootItems(cards))
			cardRep.POESnapshotIDs = detRep.POESnapshotIDs
			rep = cardRep
		}
	}
	if useLLM && len(in.Findings) > 0 {
		if prov, cfg, ok := s.globalProvider(); ok && prov != nil {
			synthesized, serr := s.synthesizeBriefingWithLLM(ctx, prov, cfg, in, rep, repLang)
			if serr != nil {
				log.Printf("[briefing] LLM synthesis failed (scope=%s lang=%s): %v", in.ScopeKey, repLang, serr)
				synthNote = "LLM synthesis fallback (deterministic summary): " + truncateBriefingStr(serr.Error(), 180)
			} else if synthesized != nil {
				rep = synthesized
			}
		}
	}
	saved, err := pg.UpsertLivingActionReportLang(rep, repLang)
	if err != nil {
		return nil, err
	}
	if synthNote != "" {
		saved.SynthesisNote = synthNote
	}
	return saved, nil
}

func buildBriefingLLMPayload(in *db.BriefingInputs, det *db.ActionReport, langCode string, maxLoot, maxFindings, maxTextRunes int) []byte {
	compactLoot := make([]db.VerifiedLootItem, 0, min(len(det.LootItems), maxLoot))
	for i, it := range det.LootItems {
		if i >= maxLoot {
			break
		}
		cp := it
		cp.Capability = truncateBriefingStr(it.Capability, maxTextRunes)
		cp.VerifyProof = truncateBriefingStr(it.VerifyProof, maxTextRunes)
		cp.QuotaNote = truncateBriefingStr(it.QuotaNote, 180)
		compactLoot = append(compactLoot, cp)
	}
	var findingBriefs []map[string]any
	for _, f := range in.Findings {
		if db.IsNegativeConclusionFinding(f) {
			continue
		}
		if len(findingBriefs) >= maxFindings {
			break
		}
		findingBriefs = append(findingBriefs, map[string]any{
			"id":               f.ID,
			"name":             f.Name,
			"vuln_class":       f.VulnClass,
			"finding_category": f.FindingCategory,
			"severity":         f.Severity,
			"status":           f.Status,
			"funnel_verdict":   f.FunnelVerdict,
			"value_tier":       f.ValueTier,
			"summary":          truncateBriefingStr(f.Summary, maxTextRunes),
			"evidence":         truncateBriefingStr(f.Evidence, maxTextRunes),
		})
	}
	payload := map[string]any{
		"default_title":       in.DefaultTitle,
		"task_goal":           truncateBriefingStr(in.TaskGoal, 600),
		"audience":            det.Audience,
		"output_language":     langCode,
		"risk_level":          det.RiskLevel,
		"asset_count":         len(in.Assets),
		"finding_count":       len(findingBriefs),
		"total_loot_count":    len(det.LootItems),
		"total_finding_count": len(in.Findings),
		"det_loot":            compactLoot,
		"findings":            findingBriefs,
	}
	b, _ := json.Marshal(payload)
	return b
}

// mergeBriefingLootWithDeterministic keeps the briefing loot list strictly
// funnel-filtered: every deterministic (verified, official, non-gateway) loot
// item is preserved, while LLM output can only localize its prose fields. Items
// invented by the model or belonging to unverified/gateway keys are dropped.
func mergeBriefingLootWithDeterministic(items []db.VerifiedLootItem, detLoot []db.VerifiedLootItem) []db.VerifiedLootItem {
	out := make([]db.VerifiedLootItem, 0, len(detLoot))
	for _, dl := range detLoot {
		it := dl
		var match *db.VerifiedLootItem
		for i := range items {
			li := &items[i]
			if sec := strings.TrimSpace(dl.SecretPlain); sec != "" && strings.TrimSpace(li.SecretPlain) == sec {
				match = li
				break
			}
			if dl.FindingID != nil && li.FindingID != nil && *li.FindingID == *dl.FindingID &&
				(strings.TrimSpace(li.Target) == "" || strings.TrimSpace(dl.Target) == "" || strings.TrimSpace(li.Target) == strings.TrimSpace(dl.Target)) {
				match = li
				break
			}
			if tgt := strings.TrimSpace(dl.Target); tgt != "" && strings.TrimSpace(li.Target) == tgt {
				match = li
				break
			}
		}
		if match != nil {
			if v := strings.TrimSpace(match.Title); v != "" {
				it.Title = v
			}
			if v := strings.TrimSpace(match.Capability); v != "" {
				it.Capability = v
			}
			if v := strings.TrimSpace(match.QuotaNote); v != "" {
				it.QuotaNote = v
			}
			if v := strings.TrimSpace(match.VerifyProof); v != "" {
				it.VerifyProof = v
			}
			if v := strings.TrimSpace(match.VerifyCmd); v != "" && !strings.Contains(v, "****") {
				it.VerifyCmd = v
			}
		}
		out = append(out, it)
	}
	return out
}

func (s *Server) synthesizeBriefingWithLLM(ctx context.Context, realProv llm.Provider, cfg agent.Config, in *db.BriefingInputs, det *db.ActionReport, langCode string) (*db.ActionReport, error) {
	if realProv == nil {
		return nil, fmt.Errorf("llm provider unavailable")
	}
	sysPrompt := livingBriefingSystemPrompt(langCode)
	attempts := []struct {
		maxLoot     int
		maxFindings int
		maxRunes    int
	}{
		{20, 15, 450},
		{8, 8, 260},
	}

	var parsed struct {
		Title       string                 `json:"title"`
		RiskLevel   string                 `json:"risk_level"`
		LootItems   *[]db.VerifiedLootItem `json:"loot_items"`
		WhatIsIt    string                 `json:"what_is_it"`
		WhatCanItDo string                 `json:"what_can_it_do"`
		HowToUse    string                 `json:"how_to_use"`
		NextSteps   string                 `json:"next_steps"`
	}
	var lastErr error
	succeeded := false
	for _, att := range attempts {
		reqBytes := buildBriefingLLMPayload(in, det, langCode, att.maxLoot, att.maxFindings, att.maxRunes)
		raw, err := completeBriefingLLM(ctx, realProv, cfg, sysPrompt, string(reqBytes))
		if err != nil {
			lastErr = err
			continue
		}
		jsonStr, ok := extractJSONObject(raw)
		if !ok {
			lastErr = fmt.Errorf("model reply did not contain a valid JSON object")
			continue
		}
		parsed = struct {
			Title       string                 `json:"title"`
			RiskLevel   string                 `json:"risk_level"`
			LootItems   *[]db.VerifiedLootItem `json:"loot_items"`
			WhatIsIt    string                 `json:"what_is_it"`
			WhatCanItDo string                 `json:"what_can_it_do"`
			HowToUse    string                 `json:"how_to_use"`
			NextSteps   string                 `json:"next_steps"`
		}{}
		if err := json.Unmarshal([]byte(jsonStr), &parsed); err != nil {
			lastErr = fmt.Errorf("unmarshal briefing JSON: %w", err)
			continue
		}
		succeeded = true
		break
	}
	if !succeeded {
		return nil, lastErr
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
	if parsed.LootItems != nil {
		out.LootItems = mergeBriefingLootWithDeterministic(*parsed.LootItems, det.LootItems)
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
	return &out, nil
}

func (s *Server) synthesizeFindingActionReportWithLLM(
	ctx context.Context,
	realProv llm.Provider,
	cfg agent.Config,
	f *db.DBFinding,
	bindings []db.FindingTrafficBinding,
	latestRun *db.VerificationRun,
	det *db.ActionReport,
	langCode string,
) (*db.ActionReport, error) {
	if realProv == nil || f == nil || det == nil {
		return nil, fmt.Errorf("invalid synthesis inputs")
	}
	payload := map[string]any{
		"output_language": langCode,
		"audience":        det.Audience,
		"finding": map[string]any{
			"id":                f.ID,
			"vuln_class":        f.VulnClass,
			"title":             det.Title,
			"severity":          det.Severity,
			"cvss_score":        det.CVSSScore,
			"cvss_vector":       det.CVSSVector,
			"funnel_verdict":    f.FunnelVerdict,
			"verification_note": f.VerificationNote,
			"summary":           truncateBriefingStr(f.Summary, 1500),
			"evidence":          truncateBriefingStr(f.Evidence, 1500),
		},
		"draft": map[string]any{
			"impact":      det.ImpactMD,
			"remediation": det.RemediationMD,
		},
	}
	reqBytes, _ := json.Marshal(payload)
	raw, err := completeBriefingLLM(ctx, realProv, cfg, findingActionReportSystemPrompt(langCode), string(reqBytes))
	if err != nil {
		return nil, err
	}
	jsonStr, ok := extractJSONObject(raw)
	if !ok {
		return nil, fmt.Errorf("model reply did not contain a valid JSON object")
	}
	var parsed struct {
		Title       string `json:"title"`
		Summary     string `json:"summary"`
		Impact      string `json:"impact"`
		Remediation string `json:"remediation"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal finding report JSON: %w", err)
	}

	out := *det
	out.GeneratedBy = "finding-llm"
	if strings.TrimSpace(parsed.Title) != "" {
		out.Title = strings.TrimSpace(parsed.Title)
	}
	summary := f.Summary
	if strings.TrimSpace(parsed.Summary) != "" {
		summary = strings.TrimSpace(parsed.Summary)
		out.WhatIsIt = summary
	}
	reproMD, _ := db.BuildFindingReproMarkdownLang(summary, f.Evidence, bindings, latestRun, langCode)
	out.ReproductionMD = reproMD
	out.HowToUse = reproMD
	if strings.TrimSpace(parsed.Impact) != "" {
		out.ImpactMD = strings.TrimSpace(parsed.Impact)
		out.WhatCanItDo = out.ImpactMD
	}
	if strings.TrimSpace(parsed.Remediation) != "" {
		out.RemediationMD = strings.TrimSpace(parsed.Remediation)
		out.NextSteps = out.RemediationMD
	}
	if len(det.LootItems) > 0 {
		out.LootItems = append([]db.VerifiedLootItem(nil), det.LootItems...)
		out.LootItems[0].Title = out.Title
		if out.WhatIsIt != "" {
			out.LootItems[0].Capability = out.WhatIsIt
		}
	}
	out.BodyMD = db.FormatFindingActionReportDocLang(
		out.Title, out.Audience, out.Severity, out.CVSSScore, out.CVSSVector,
		f.FunnelVerdict, out.ReproductionMD, out.ImpactMD, out.RemediationMD, langCode,
	)
	return &out, nil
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
		"use_llm":    map[string]any{"type": "boolean", "description": "Only false is accepted. Model processing requires a separate operator request."},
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
		if err := decodeScopedBytes(raw, &in); err != nil {
			return actool.Errorf("invalid report input"), nil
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
		if (in.TaskID <= 0 && in.CompanyID <= 0) || !validBriefingAudience(in.Audience) {
			return actool.Errorf("a task or company and a valid audience are required"), nil
		}
		if in.UseLLM != nil && *in.UseLLM {
			return actool.Errorf("model processing of report content requires an operator request"), nil
		}
		repLang := lang.ResolveOverride(in.Language, s.m.EffectiveReportLanguage())
		rep, err := s.buildAndSaveLivingBriefing(ctx, pg, in.TaskID, in.CompanyID, nil, in.Title, in.Audience, repLang, false)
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
