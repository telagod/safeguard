package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
	"github.com/telagod/safeguard/verifier"
)

const briefingCuratorBatchSize = 6

// briefingCuratorSystemPrompt asks the model to act as the briefing editor:
// judge which findings are confirmed valid, classify them semantically, and
// write the card fields. Mechanical classification hints are input only.
func briefingCuratorSystemPrompt(langCode string) string {
	label := lang.PromptName(langCode)
	return `You are the senior briefing editor for Safeguard, an authorized security assessment platform. You review candidate findings and decide which results are confirmed valid and how they should be presented as briefing cards.

For each candidate finding, judge ONLY from the evidence actually present in the input (finding summary/evidence, latest verification run, traffic proof snapshots, extracted secrets). The mechanical hints in the input may be wrong; never copy them blindly.

Rules:
1. verdict:
   - "confirmed": the input contains direct, reproducible evidence that the result is real and currently valid (a live HTTP response, a verified credential, a confirmed unauthenticated data exposure, etc.).
   - "limited": real but constrained (quota-limited, partially verified, read-only metadata only, or strong but incomplete evidence).
   - "unverified": plausible but the input lacks direct proof (hypothesis, version match, scanner guess, or no verification result).
   - "rejected": noise, negative result, false positive, duplicate, or not a security result.
   Only "confirmed" and "limited" cards enter the briefing. Be strict: never promote a finding to confirmed without direct evidence in the input.
2. kind: one of credential | api_key | token | exposed_data | admin_access | service_exposure | vulnerability | info_leak | other.
3. category: one of ai_llm_keys | ai_llm_endpoints | cloud_iam_vcs | data_infra_unauth | secrets_config_leak | auth_rce_takeover | web_api_vulns | network_other when it clearly fits; otherwise empty.
4. provider: the canonical service/vendor/product name (e.g. elasticsearch, opensearch, redis, prometheus, jenkins, wso2, openai, kakaocloud, ...). Do not copy a wrong mechanical hint.
5. title: a concise, specific title in ` + label + ` (not the raw finding name or vulnclass).
6. what: one sentence explaining what this is.
7. capability: what an attacker can actually do / the real impact.
8. evidence: the strongest concrete proof from the input (quote the real response or verification result; never invent).
9. target: the clean URL or host of the affected endpoint, taken from the input only.
10. secret_plain: for a credential/key/token card, the exact secret copied verbatim from the input secrets; empty otherwise. Never invent or alter a secret.
11. verify_cmd: a single reproducible command using the real target/secret from the input; empty if not applicable.
12. value: high | medium | low — judge real-world impact and exploitability, not the severity label.
13. value_reason: one short sentence explaining the value level.
14. confidence: high | medium | low.
15. next_step: one concrete recommended action.
16. reason: why this verdict (especially for rejected/unverified).
Write all natural-language fields (title, what, capability, evidence, value_reason, next_step, reason) in ` + label + `. Keep secrets, URLs, commands, and HTTP status codes verbatim.
Return ONLY a single valid JSON object (no markdown fences, no thinking tags, no extra prose):
{"cards":[{"finding_id":123,"secret_sha16":"","verdict":"confirmed|limited|unverified|rejected","kind":"credential|api_key|token|exposed_data|admin_access|service_exposure|vulnerability|info_leak|other","category":"","provider":"","title":"","what":"","capability":"","evidence":"","target":"","secret_plain":"","verify_cmd":"","value":"high|medium|low","value_reason":"","confidence":"high|medium|low","next_step":"","reason":""}]}
Emit one card per candidate finding, or one card per distinct secret when a finding contains multiple secrets. Every card must include finding_id; never output a finding_id that is not in the input.`
}

func briefingTruncate(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func buildBriefingCurationPayload(cands []db.BriefingCurationCandidate, langCode string, maxTextRunes int) []byte {
	items := make([]map[string]any, 0, len(cands))
	for _, c := range cands {
		f := c.Finding
		if f == nil {
			continue
		}
		entry := map[string]any{
			"finding_id":          f.ID,
			"name":                briefingTruncate(f.Name, 300),
			"vuln_class":          f.VulnClass,
			"finding_category":    f.FindingCategory,
			"severity":            f.Severity,
			"status":              f.Status,
			"funnel_verdict":      f.FunnelVerdict,
			"verification_status": f.VerificationStatus,
			"verification_note":   briefingTruncate(f.VerificationNote, 400),
			"value_tier":          f.ValueTier,
			"summary":             briefingTruncate(f.Summary, maxTextRunes),
			"evidence":            briefingTruncate(f.Evidence, maxTextRunes),
			"poe_count":           c.POECount,
		}
		if len(c.Secrets) > 0 {
			secs := make([]map[string]any, 0, len(c.Secrets))
			for _, s := range c.Secrets {
				secs = append(secs, map[string]any{
					"secret_sha16": verifier.SecretSHA16(s),
					"secret":       s,
				})
			}
			entry["secrets"] = secs
		}
		if c.Run != nil {
			entry["latest_run"] = map[string]any{
				"verifier_key":     c.Run.VerifierKey,
				"verdict":          c.Run.Verdict,
				"liveness":         c.Run.Liveness,
				"value_tier":       c.Run.ValueTier,
				"provider":         c.Run.Provider,
				"reason":           briefingTruncate(c.Run.Reason, 500),
				"request_summary":  briefingTruncate(c.Run.RequestSummary, 400),
				"response_status":  c.Run.ResponseStatus,
				"response_excerpt": briefingTruncate(c.Run.ResponseExcerpt, 800),
			}
		}
		if len(c.Bindings) > 0 {
			bs := make([]map[string]any, 0, min(len(c.Bindings), 8))
			for i, b := range c.Bindings {
				if i >= 8 {
					break
				}
				bs = append(bs, map[string]any{
					"snapshot_id": b.SnapshotID,
					"role":        b.Role,
					"method":      b.Snapshot.Method,
					"url":         b.Snapshot.URL,
					"status":      b.Snapshot.Status,
				})
			}
			entry["traffic_bindings"] = bs
		}
		items = append(items, entry)
	}
	payload := map[string]any{
		"output_language": langCode,
		"candidates":      items,
	}
	b, _ := json.Marshal(payload)
	return b
}

// extractBriefingCardsJSON accepts either {"cards":[...]} or a bare array.
func extractBriefingCardsJSON(raw string) ([]byte, bool) {
	if obj, ok := extractJSONObject(raw); ok {
		var probe struct {
			Cards json.RawMessage `json:"cards"`
		}
		if json.Unmarshal([]byte(obj), &probe) == nil && len(probe.Cards) > 0 {
			var arr []json.RawMessage
			if json.Unmarshal(probe.Cards, &arr) == nil {
				return []byte(obj), true
			}
		}
	}
	cleaned := thinkBlockRe.ReplaceAllString(raw, "")
	if idx := strings.LastIndex(strings.ToLower(cleaned), "</think>"); idx >= 0 {
		cleaned = cleaned[idx+len("</think>"):]
	}
	cleaned = stripMarkdownFence(cleaned)
	start := strings.IndexByte(cleaned, '[')
	if start >= 0 {
		dec := json.NewDecoder(strings.NewReader(cleaned[start:]))
		var arr []json.RawMessage
		if err := dec.Decode(&arr); err == nil {
			end := int(dec.InputOffset())
			if end > 0 {
				wrapped, _ := json.Marshal(map[string]any{"cards": json.RawMessage(cleaned[start : start+end])})
				return wrapped, true
			}
		}
	}
	return nil, false
}

// cleanBriefingTarget rejects regex debris (CJK punctuation, spaces, prose).
func cleanBriefingTarget(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 2048 {
		return ""
	}
	for _, r := range s {
		if r > unicode.MaxASCII || unicode.IsSpace(r) || unicode.IsControl(r) {
			return ""
		}
	}
	if strings.ContainsAny(s, "，。；：（）【】《》\"'`<>") {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return s
	}
	// host[:port] or bare host / IP
	if strings.ContainsAny(s, "/?#") {
		return ""
	}
	if strings.Contains(s, ".") || strings.Contains(s, ":") {
		return s
	}
	return ""
}

func normalizeBriefingCard(card db.BriefingCard, cand db.BriefingCurationCandidate, model, langCode string) (db.BriefingCard, bool) {
	f := cand.Finding
	if f == nil || card.FindingID != f.ID {
		return db.BriefingCard{}, false
	}
	verdict := strings.ToLower(strings.TrimSpace(card.Verdict))
	if !db.ValidBriefingVerdict(verdict) {
		return db.BriefingCard{}, false
	}
	kind := strings.ToLower(strings.TrimSpace(card.Kind))
	if !db.ValidBriefingKind(kind) {
		kind = db.BriefingKindOther
	}
	value := strings.ToLower(strings.TrimSpace(card.Value))
	if !db.ValidBriefingLevel(value) {
		value = db.BriefingLevelLow
	}
	confidence := strings.ToLower(strings.TrimSpace(card.Confidence))
	if !db.ValidBriefingLevel(confidence) {
		confidence = db.BriefingLevelMedium
	}
	category := strings.TrimSpace(card.Category)
	if category != "" && !db.ValidFindingCategory(category) {
		category = ""
	}
	provider := strings.ToLower(strings.TrimSpace(card.Provider))
	if len([]rune(provider)) > 80 {
		provider = string([]rune(provider)[:80])
	}

	// Secrets must come from the candidate verbatim; never accept a hallucinated one.
	secret := strings.TrimSpace(card.SecretPlain)
	sha16 := strings.TrimSpace(card.SecretSHA16)
	matched := ""
	for _, s := range cand.Secrets {
		if secret != "" && s == secret {
			matched = s
			break
		}
		if sha16 != "" && verifier.SecretSHA16(s) == sha16 {
			matched = s
		}
	}
	if secret != "" && matched == "" {
		secret = ""
	}
	if matched != "" {
		secret = matched
		sha16 = verifier.SecretSHA16(matched)
	} else {
		sha16 = ""
	}

	target := cleanBriefingTarget(card.Target)
	if target == "" && cand.Run != nil {
		target = cleanBriefingTarget(cand.Run.RequestSummary)
	}
	if target == "" {
		// Fall back to the candidate's first bound traffic URL.
		for _, b := range cand.Bindings {
			if t := cleanBriefingTarget(b.Snapshot.URL); t != "" {
				target = t
				break
			}
		}
	}

	evidence := strings.TrimSpace(card.Evidence)
	if evidence == "" && cand.Run != nil {
		evidence = strings.TrimSpace(cand.Run.ResponseExcerpt)
		if evidence == "" {
			evidence = strings.TrimSpace(cand.Run.Reason)
		}
	}
	// Only confirmed/limited cards enter the briefing; require concrete proof.
	if (verdict == db.BriefingVerdictConfirmed || verdict == db.BriefingVerdictLimited) && evidence == "" {
		verdict = db.BriefingVerdictUnverified
	}

	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = strings.TrimSpace(f.Name)
	}
	if title == "" {
		title = fmt.Sprintf("Finding #%d", f.ID)
	}
	if len([]rune(title)) > 240 {
		title = string([]rune(title)[:240])
	}
	what := strings.TrimSpace(card.What)
	if what == "" {
		what = briefingTruncate(f.Summary, 300)
	}
	capability := strings.TrimSpace(card.Capability)
	if capability == "" {
		capability = briefingTruncate(f.Summary, 300)
	}
	verifyCmd := strings.TrimSpace(card.VerifyCmd)
	if i := strings.IndexByte(verifyCmd, '\n'); i >= 0 {
		verifyCmd = strings.TrimSpace(verifyCmd[:i])
	}
	dedupKey := "card:" + strconv.FormatInt(f.ID, 10) + ":" + firstNonEmptyStr(sha16, "default")
	out := db.BriefingCard{
		FindingID:        f.ID,
		DedupKey:         dedupKey,
		SecretSHA16:      sha16,
		Verdict:          verdict,
		Kind:             kind,
		Category:         category,
		Provider:         provider,
		Title:            title,
		What:             what,
		Capability:       capability,
		Evidence:         evidence,
		Target:           target,
		SecretPlain:      secret,
		VerifyCmd:        verifyCmd,
		Value:            value,
		ValueReason:      strings.TrimSpace(card.ValueReason),
		Confidence:       confidence,
		NextStep:         strings.TrimSpace(card.NextStep),
		Reason:           strings.TrimSpace(card.Reason),
		InputFingerprint: cand.Fingerprint,
		Model:            model,
		Language:         langCode,
	}
	return out, true
}

type briefingCardReply struct {
	FindingID   any    `json:"finding_id"`
	SecretSHA16 string `json:"secret_sha16"`
	Verdict     string `json:"verdict"`
	Kind        string `json:"kind"`
	Category    string `json:"category"`
	Provider    string `json:"provider"`
	Title       string `json:"title"`
	What        string `json:"what"`
	Capability  string `json:"capability"`
	Evidence    string `json:"evidence"`
	Target      string `json:"target"`
	SecretPlain string `json:"secret_plain"`
	VerifyCmd   string `json:"verify_cmd"`
	Value       string `json:"value"`
	ValueReason string `json:"value_reason"`
	Confidence  string `json:"confidence"`
	NextStep    string `json:"next_step"`
	Reason      string `json:"reason"`
}

func parseBriefingFindingID(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n
	default:
		return 0
	}
}

func (s *Server) synthesizeBriefingCardsWithLLM(ctx context.Context, prov llm.Provider, cfg agent.Config, cands []db.BriefingCurationCandidate, langCode string) ([]db.BriefingCard, error) {
	if prov == nil {
		return nil, fmt.Errorf("llm provider unavailable")
	}
	byID := make(map[int64]db.BriefingCurationCandidate, len(cands))
	for _, c := range cands {
		if c.Finding != nil {
			byID[c.Finding.ID] = c
		}
	}
	sysPrompt := briefingCuratorSystemPrompt(langCode)
	attempts := []int{1200, 600}
	var lastErr error
	for _, maxRunes := range attempts {
		payload := buildBriefingCurationPayload(cands, langCode, maxRunes)
		raw, err := completeBriefingLLM(ctx, prov, cfg, sysPrompt, string(payload))
		if err != nil {
			lastErr = err
			continue
		}
		jsonStr, ok := extractBriefingCardsJSON(raw)
		if !ok {
			lastErr = fmt.Errorf("model reply did not contain a valid cards JSON object")
			continue
		}
		var parsed struct {
			Cards []briefingCardReply `json:"cards"`
		}
		if err := json.Unmarshal([]byte(jsonStr), &parsed); err != nil {
			lastErr = fmt.Errorf("unmarshal briefing cards JSON: %w", err)
			continue
		}
		out := make([]db.BriefingCard, 0, len(parsed.Cards))
		seen := map[string]int{}
		for _, r := range parsed.Cards {
			fid := parseBriefingFindingID(r.FindingID)
			cand, ok := byID[fid]
			if !ok {
				continue
			}
			norm, ok := normalizeBriefingCard(db.BriefingCard{
				FindingID:   fid,
				SecretSHA16: r.SecretSHA16,
				Verdict:     r.Verdict,
				Kind:        r.Kind,
				Category:    r.Category,
				Provider:    r.Provider,
				Title:       r.Title,
				What:        r.What,
				Capability:  r.Capability,
				Evidence:    r.Evidence,
				Target:      r.Target,
				SecretPlain: r.SecretPlain,
				VerifyCmd:   r.VerifyCmd,
				Value:       r.Value,
				ValueReason: r.ValueReason,
				Confidence:  r.Confidence,
				NextStep:    r.NextStep,
				Reason:      r.Reason,
			}, cand, cfg.Model, langCode)
			if !ok {
				continue
			}
			if n := seen[norm.DedupKey]; n > 0 {
				norm.DedupKey = fmt.Sprintf("%s:%d", norm.DedupKey, n+1)
			}
			seen[norm.DedupKey]++
			out = append(out, norm)
		}
		if len(out) == 0 {
			lastErr = fmt.Errorf("model returned no valid briefing cards")
			continue
		}
		return out, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("briefing curation failed")
	}
	return nil, lastErr
}

// curateBriefingCardsSync runs the AI curator over pending candidates in scope.
// limit <= 0 processes every pending candidate until the context ends.
func (s *Server) curateBriefingCardsSync(ctx context.Context, pg *db.DB, taskID, companyID int64, findingIDs []int64, langCode string, limit int, progress func(curated, remaining int)) (curated int, remaining int, err error) {
	if s == nil || pg == nil {
		return 0, 0, errors.New("database unavailable")
	}
	prov, cfg, ok := s.globalProvider()
	if !ok || prov == nil {
		return 0, 0, errors.New("LLM provider unavailable")
	}
	if limit <= 0 {
		limit = 1 << 30
	}
	repLang := lang.ResolveOverride(langCode, s.m.EffectiveReportLanguage())
	processed := map[int64]bool{}
	for curated < limit {
		cands, cerr := pg.BriefingCurationCandidates(taskID, companyID, findingIDs, briefingCuratorBatchSize)
		if cerr != nil {
			return curated, 0, cerr
		}
		// Skip findings already processed in this run (e.g. a card rejected by
		// validation would otherwise be retried forever).
		filtered := cands[:0]
		for _, c := range cands {
			if c.Finding != nil && !processed[c.Finding.ID] {
				filtered = append(filtered, c)
			}
		}
		cands = filtered
		if len(cands) == 0 {
			break
		}
		for _, c := range cands {
			if c.Finding != nil {
				processed[c.Finding.ID] = true
			}
		}
		cards, serr := s.synthesizeBriefingCardsWithLLM(ctx, prov, cfg, cands, repLang)
		if serr != nil {
			return curated, len(cands), serr
		}
		if err := pg.UpsertBriefingCards(cards); err != nil {
			return curated, len(cands), err
		}
		curated += len(cards)
		if progress != nil {
			rem, _ := pg.CountBriefingCurationCandidates(taskID, companyID, findingIDs)
			progress(curated, rem)
		}
		if len(cands) < briefingCuratorBatchSize {
			break
		}
	}
	rem, _ := pg.CountBriefingCurationCandidates(taskID, companyID, findingIDs)
	return curated, rem, nil
}

// briefingCuratorQueue serializes background curation runs.
type briefingCuratorQueue struct {
	srv    *Server
	mu     sync.Mutex
	status db.BriefingCurationQueueStatus
	queued bool
	scope  briefingCurationScope
}

type briefingCurationScope struct {
	TaskID     int64
	CompanyID  int64
	FindingIDs []int64
	Limit      int
	Language   string
}

func newBriefingCuratorQueue(srv *Server) *briefingCuratorQueue {
	return &briefingCuratorQueue{srv: srv}
}

func (q *briefingCuratorQueue) Snapshot() db.BriefingCurationQueueStatus {
	if q == nil {
		return db.BriefingCurationQueueStatus{}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.status
}

func (q *briefingCuratorQueue) Enqueue(scope briefingCurationScope) db.BriefingCurationQueueStatus {
	if q == nil || q.srv == nil || q.srv.m == nil || q.srv.m.pg == nil {
		return db.BriefingCurationQueueStatus{LastError: "database unavailable"}
	}
	q.mu.Lock()
	if q.status.Running {
		q.queued = true
		q.scope = scope
		st := q.status
		q.mu.Unlock()
		return st
	}
	q.status = db.BriefingCurationQueueStatus{Running: true, StartedAt: time.Now().UTC().Format(time.RFC3339)}
	q.scope = scope
	q.mu.Unlock()
	q.srv.conversationWG.Add(1)
	go q.run(scope)
	return q.Snapshot()
}

func (q *briefingCuratorQueue) run(scope briefingCurationScope) {
	defer q.srv.conversationWG.Done()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		curated, remaining, err := q.srv.curateBriefingCardsSync(ctx, q.srv.m.pg, scope.TaskID, scope.CompanyID, scope.FindingIDs, scope.Language, scope.Limit, func(c, r int) {
			q.mu.Lock()
			q.status.Curated = c
			q.status.Remaining = r
			q.mu.Unlock()
		})
		cancel()
		q.mu.Lock()
		q.status.Curated = curated
		q.status.Remaining = remaining
		if err != nil {
			q.status.LastError = err.Error()
		}
		if !q.queued {
			q.status.Running = false
			q.status.FinishedAt = time.Now().UTC().Format(time.RFC3339)
			q.mu.Unlock()
			return
		}
		scope = q.scope
		q.queued = false
		q.status.LastError = ""
		q.mu.Unlock()
	}
}

func (s *Server) briefingCardsHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	q := r.URL.Query()
	var taskID, findingID int64
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" && raw != "all" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeErr(w, 400, "invalid task_id")
			return
		}
		taskID = v
	}
	if raw := strings.TrimSpace(q.Get("finding_id")); raw != "" && raw != "all" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeErr(w, 400, "invalid finding_id")
			return
		}
		findingID = v
	}
	resp, err := s.m.pg.ListBriefingCards(db.BriefingCardFilter{
		TaskID:          taskID,
		FindingID:       findingID,
		Kind:            strings.TrimSpace(q.Get("kind")),
		Value:           strings.TrimSpace(q.Get("value")),
		Verdict:         strings.TrimSpace(q.Get("verdict")),
		Query:           strings.TrimSpace(q.Get("q")),
		IncludeExcluded: strings.EqualFold(strings.TrimSpace(q.Get("include_excluded")), "true") || q.Get("include_excluded") == "1",
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if s.briefingCurator != nil {
		snap := s.briefingCurator.Snapshot()
		resp.Queue = &snap
	}
	pending, _ := s.m.pg.CountBriefingCurationCandidates(taskID, 0, nil)
	resp.Summary.PendingCuration = pending
	writeJSON(w, 200, resp)
}

func (s *Server) briefingCurateHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req struct {
		TaskID    int64  `json:"task_id"`
		FindingID int64  `json:"finding_id"`
		Limit     int    `json:"limit"`
		Language  string `json:"language"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if req.TaskID < 0 || req.FindingID < 0 {
		writeErr(w, 400, "invalid scope")
		return
	}
	if s.briefingCurator == nil {
		s.briefingCurator = newBriefingCuratorQueue(s)
	}
	scope := briefingCurationScope{TaskID: req.TaskID, Limit: req.Limit, Language: req.Language}
	if req.FindingID > 0 {
		scope.FindingIDs = []int64{req.FindingID}
		if scope.Limit <= 0 {
			scope.Limit = 1
		}
	}
	st := s.briefingCurator.Enqueue(scope)
	writeJSON(w, 202, map[string]any{"status": "queued", "queue": st})
}
