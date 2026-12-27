package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/evidence"
	"github.com/telagod/safeguard/verifier"
)

func (s *Server) initVerificationFunnel() {
	if s == nil || s.m == nil || s.m.pg == nil {
		return
	}
	if err := s.m.pg.SeedVerifiers(); err != nil {
		log.Printf("[funnel] seed verifiers: %v", err)
	}
	if s.verifierDispatcher != nil {
		return
	}
	s.verifierDispatcher = verifier.NewDispatcher(
		s.verifierHTTPClient,
		func() bool {
			return s.m != nil && s.m.IsProxyIsolationActive()
		},
		false,
	)
	// Bind shutdown to the exact service lifetime and dispatcher created
	// here. A delayed callback must never target a replacement instance.
	if s.ctx != nil {
		context.AfterFunc(s.ctx, s.verifierDispatcher.Close)
	}
}

func (s *Server) verifierHTTPClient(timeoutMS int) (*http.Client, error) {
	timeout := 10 * time.Second
	if timeoutMS > 0 {
		timeout = time.Duration(timeoutMS) * time.Millisecond
	}
	return s.outboundHTTPClient("", nil, timeout)
}

func (s *Server) loadEnabledVerifiers() ([]*verifier.YAMLVerifierSpec, map[string]bool) {
	builtins := make(map[string]bool)
	var yamlSpecs []*verifier.YAMLVerifierSpec
	if s == nil || s.m == nil || s.m.pg == nil {
		return yamlSpecs, builtins
	}
	rows, err := s.m.pg.ListVerifiers("", true)
	if err != nil {
		return yamlSpecs, builtins
	}
	for _, r := range rows {
		if r.Kind == "builtin" {
			builtins[r.Key] = true
			continue
		}
		if r.YAMLBody != "" {
			if sp, perr := verifier.ParseAndValidateYAMLVerifier(r.YAMLBody); perr == nil {
				yamlSpecs = append(yamlSpecs, sp)
			}
		}
	}
	return yamlSpecs, builtins
}

func (s *Server) resolveFindingTargetURL(f *db.DBFinding) string {
	if f == nil || s == nil || s.m == nil || s.m.pg == nil || len(f.AssetIDs) == 0 {
		return ""
	}
	assets, err := s.m.pg.Assets().GetByIDs(f.AssetIDs)
	if err != nil || len(assets) == 0 {
		return ""
	}
	for _, a := range assets {
		if u := strings.TrimSpace(a.URL); u != "" {
			return u
		}
	}
	for _, a := range assets {
		if h := strings.TrimSpace(a.Domain); h != "" {
			if a.Port != nil && *a.Port > 0 && *a.Port != 80 && *a.Port != 443 {
				return fmt.Sprintf("http://%s:%d", h, *a.Port)
			}
			if a.Port != nil && *a.Port == 443 {
				return "https://" + h
			}
			return "http://" + h
		}
		if ip := strings.TrimSpace(a.IP); ip != "" {
			if a.Port != nil && *a.Port > 0 {
				return fmt.Sprintf("http://%s:%d", ip, *a.Port)
			}
		}
	}
	return ""
}

func (s *Server) prepareFindingVerificationJob(findingID int64) (*db.DBFinding, int64, verifier.Gate1Decision, []*verifier.YAMLVerifierSpec, map[string]bool, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, 0, verifier.Gate1Decision{}, nil, nil, fmt.Errorf("database unavailable")
	}
	f, err := s.m.pg.GetFinding(findingID)
	if err != nil {
		return nil, 0, verifier.Gate1Decision{}, nil, nil, err
	}
	if f == nil {
		return nil, 0, verifier.Gate1Decision{}, nil, nil, db.ErrFindingNotFound
	}
	var taskID int64
	if f.TaskID != nil {
		taskID = *f.TaskID
	}
	var assetID int64
	if len(f.AssetIDs) > 0 {
		assetID = f.AssetIDs[0]
	}
	targetURL := s.resolveFindingTargetURL(f)
	dec := verifier.EvaluateGate1(f.ID, taskID, assetID, f.VulnClass, f.Name, f.Summary, f.Evidence, targetURL)
	yamlSpecs, enabledBuiltins := s.loadEnabledVerifiers()
	return f, taskID, dec, yamlSpecs, enabledBuiltins, nil
}

func gate1FailureOutcome(dec verifier.Gate1Decision) verifier.Outcome {
	verdict := verifier.VerdictRejected
	liveness := verifier.LivenessRevoked
	tier := "P3"
	if dec.Code == "insufficient_context" {
		verdict = verifier.VerdictInconclusive
		liveness = verifier.LivenessUnverified
		tier = "P2"
	}
	return verifier.Outcome{
		Matched:     true,
		VerifierKey: "gate1",
		Category:    dec.Context.Domain,
		GateStage:   1,
		Verdict:     verdict,
		Liveness:    liveness,
		ValueTier:   tier,
		Summary:     dec.Reason,
		Metadata:    map[string]any{"gate1_code": dec.Code},
	}
}

func (s *Server) bindSyntheticProof(findingID int64, out verifier.Outcome) string {
	if s == nil || s.m == nil || s.m.dir == "" || out.Verdict != verifier.VerdictConfirmed || out.Proof == nil {
		return ""
	}
	// Instantiate directly without OnFindingRecorded to avoid re-entering enqueue.
	st := evidence.New(s.m.pg, s.m.traffic, filepath.Join(s.m.dir, "evidence"))
	id, err := st.BindSyntheticProof(
		context.Background(),
		findingID,
		"verification",
		fmt.Sprintf("V2 verification (%s): %s", out.VerifierKey, out.Summary),
		"funnel:"+out.VerifierKey,
		out.Proof.URL,
		out.Proof.Method,
		out.Proof.ContentType,
		out.Proof.ReqHead,
		out.Proof.RespHead,
		out.Proof.Status,
		out.Proof.ReqBody,
		out.Proof.RespBody,
	)
	if err != nil {
		log.Printf("[funnel] bind synthetic proof finding=%d: %v", findingID, err)
		return ""
	}
	return id
}

func (s *Server) persistVerificationOutcome(findingID, taskID int64, out verifier.Outcome) (*db.VerificationRun, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	s.verifyPersistMu.Lock()
	snapID := s.bindSyntheticProof(findingID, out)
	run, err := s.m.pg.RecordVerificationOutcome(findingID, taskID, out, snapID)
	s.verifyPersistMu.Unlock()
	if err == nil && run != nil {
		s.onFunnelOutcomePersisted(findingID, taskID, out)
	}
	return run, err
}

type lootVerificationCandidate struct {
	ctx    verifier.CandidateContext
	cls    verifier.SecretClassification
	sha    string
	origin string
}

var gatewayURLRe = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)

// gatewayBaseURLFromText finds the most plausible self-hosted gateway endpoint
// in a finding body (private IP/custom port/gateway host markers) so gateway
// keys are verified against their actual endpoint rather than an official API.
func gatewayBaseURLFromText(rawText string) string {
	low := strings.ToLower(rawText)
	best := ""
	bestScore := -1
	for _, m := range gatewayURLRe.FindAllString(rawText, -1) {
		clean := strings.TrimRight(m, ".,;\"')]")
		u, err := url.Parse(clean)
		if err != nil || u.Host == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		score := 0
		for _, marker := range []string{"litellm", "new-api", "newapi", "one-api", "oneapi", "open-webui", "openwebui", "dify", "fastgpt", "langflow", "flowise", "n8n", "ollama", "vllm", "localai", "agentgoat"} {
			if strings.Contains(host, marker) {
				score += 5
			}
		}
		if host == "localhost" || host == "127.0.0.1" {
			score += 4
		} else if ip := net.ParseIP(host); ip != nil {
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
				score += 3
			} else {
				score += 2
			}
		}
		if strings.Contains(clean, ":4000") || strings.Contains(clean, ":11434") || strings.Contains(clean, ":3000") {
			score += 2
		}
		p := strings.ToLower(u.Path)
		if strings.Contains(p, "/v1") || strings.Contains(p, "/key/info") {
			score += 1
		}
		if strings.Contains(low, "litellm") && strings.Contains(low, host) {
			score += 1
		}
		if score > bestScore && score > 0 {
			bestScore = score
			best = u.Scheme + "://" + u.Host
		}
	}
	return best
}

func buildLootVerificationCandidates(f *db.DBFinding, dec verifier.Gate1Decision) []lootVerificationCandidate {
	if f == nil {
		return nil
	}
	type rawSecret struct {
		secret, kind, secondary, sessionToken, baseURL string
	}
	rawText := dec.Context.RawText
	if strings.TrimSpace(rawText) == "" {
		rawText = strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence}, "\n")
	}
	var raws []rawSecret
	seen := map[string]bool{}
	addRaw := func(secret, kind, secondary, sessionToken, baseURL string) {
		secret = strings.TrimSpace(secret)
		if secret == "" || seen[secret] || len(raws) >= 12 {
			return
		}
		seen[secret] = true
		raws = append(raws, rawSecret{secret: secret, kind: kind, secondary: secondary, sessionToken: sessionToken, baseURL: baseURL})
	}
	if strings.TrimSpace(dec.Context.Secret) != "" {
		addRaw(dec.Context.Secret, dec.Context.SecretKind, dec.Context.Secondary, dec.Context.SessionToken, "")
	}
	for _, ex := range dec.Context.ExtraSecrets {
		addRaw(ex.Secret, ex.SecretKind, ex.Secondary, ex.SessionToken, ex.BaseURL)
	}
	out := make([]lootVerificationCandidate, 0, len(raws))
	for _, raw := range raws {
		baseURL := strings.TrimSpace(raw.baseURL)
		if baseURL == "" {
			baseURL = strings.TrimSpace(dec.Context.BaseURL)
		}
		cls := verifier.ClassifySecret(raw.secret, raw.kind, baseURL, rawText)
		if cls.Origin == verifier.KeyOriginGateway || cls.Origin == verifier.KeyOriginAgentPlatform {
			if gw := gatewayBaseURLFromText(rawText); gw != "" {
				baseURL = gw
				recls := verifier.ClassifySecret(raw.secret, raw.kind, baseURL, rawText)
				if recls.Origin == verifier.KeyOriginGateway || recls.Origin == verifier.KeyOriginAgentPlatform {
					cls = recls
				}
			}
		}
		ctx := dec.Context
		ctx.Secret = raw.secret
		ctx.SecretKind = cls.Kind
		if ctx.SecretKind == "" {
			ctx.SecretKind = raw.kind
		}
		ctx.Provider = cls.Provider
		ctx.Origin = cls.Origin
		ctx.Secondary = raw.secondary
		ctx.SessionToken = raw.sessionToken
		ctx.BaseURL = baseURL
		ctx.ExtraSecrets = nil
		ctx.RawText = rawText
		out = append(out, lootVerificationCandidate{
			ctx:    ctx,
			cls:    cls,
			sha:    verifier.SecretSHA16(raw.secret),
			origin: cls.Origin,
		})
	}
	originRank := func(o string) int {
		switch o {
		case verifier.KeyOriginOfficial:
			return 0
		case verifier.KeyOriginCloudIAM:
			return 1
		case verifier.KeyOriginGateway:
			return 2
		case verifier.KeyOriginAgentPlatform:
			return 3
		case verifier.KeyOriginUnknown:
			return 4
		default:
			return 5
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return originRank(out[i].origin) < originRank(out[j].origin) })
	return out
}

// persistCandidateVerification records one per-key builtin verification result,
// preserving per-key funnel state across sibling keys and updating the briefing
// when an official key is confirmed live/limited.
func (s *Server) persistCandidateVerification(f *db.DBFinding, taskID int64, c lootVerificationCandidate, out verifier.Outcome) (*db.VerificationRun, error) {
	if s == nil || s.m == nil || s.m.pg == nil || f == nil {
		return nil, errors.New("database unavailable")
	}
	s.verifyPersistMu.Lock()
	snapID := s.bindSyntheticProof(f.ID, out)
	hay := strings.ToLower(strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence, c.ctx.BaseURL, out.RequestSummary}, " "))
	cat, prov, origin := db.ResolveLootVerificationClass(out.Provider, out.VerifierKey, c.cls.Kind, hay, c.cls.Origin, c.cls.Provider)
	lv := strings.ToLower(strings.TrimSpace(string(out.Liveness)))
	if lv == "" {
		switch out.Verdict {
		case verifier.VerdictConfirmed:
			lv = "live"
		case verifier.VerdictRejected:
			lv = "revoked"
		case verifier.VerdictError:
			lv = "unreachable"
		default:
			lv = "unverified"
		}
	}
	tier := strings.ToUpper(strings.TrimSpace(out.ValueTier))
	if tier == "" {
		switch lv {
		case "live":
			tier = "P1"
		case "limited":
			tier = "P2"
		case "revoked", "exhausted":
			tier = "P3"
		default:
			tier = "P2"
		}
	}
	billingTier := ""
	modelsSummary := ""
	actualConcurrency := ""
	spendUSD := 0.0
	spendKnown := false
	spendEvidence := ""
	modelCallable := false
	modelEvidence := ""
	if out.Metadata != nil {
		if bt, ok := out.Metadata["billing_tier"].(string); ok {
			billingTier = strings.TrimSpace(bt)
		}
		if q, ok := out.Metadata["quota_note"].(string); ok {
			modelsSummary = strings.TrimSpace(q)
		}
		if ac, ok := out.Metadata["actual_concurrency"].(string); ok {
			actualConcurrency = strings.TrimSpace(ac)
		}
		if modelsSummary == "" {
			if mc, ok := out.Metadata["model_count"].(float64); ok && mc > 0 {
				modelsSummary = fmt.Sprintf("%d models", int(mc))
			}
		}
		if v, ok := out.Metadata["spend_capacity_usd"].(float64); ok {
			spendUSD = v
		}
		if v, ok := out.Metadata["spend_capacity_known"].(bool); ok {
			spendKnown = v
		}
		if v, ok := out.Metadata["spend_evidence"].(string); ok {
			spendEvidence = strings.TrimSpace(v)
		}
		if v, ok := out.Metadata["model_callable"].(bool); ok {
			modelCallable = v
		}
		if v, ok := out.Metadata["model_evidence"].(string); ok {
			modelEvidence = strings.TrimSpace(v)
		}
	}
	rec := db.KeyVerificationRecord{
		KeyID:              c.sha,
		Provider:           prov,
		Category:           cat,
		Origin:             origin,
		Liveness:           lv,
		ValueTier:          tier,
		BillingTier:        billingTier,
		ActualConcurrency:  actualConcurrency,
		ActualRequest:      strings.TrimSpace(out.RequestSummary),
		ActualResponse:     strings.TrimSpace(out.ResponseExcerpt),
		ModelsSummary:      modelsSummary,
		VerifiedBy:         "builtin",
		VerifierKey:        strings.TrimSpace(out.VerifierKey),
		EvidenceSnapshotID: snapID,
		SpendCapacityUSD:   spendUSD,
		SpendCapacityKnown: spendKnown,
		SpendEvidence:      spendEvidence,
		ModelCallable:      modelCallable,
		ModelEvidence:      modelEvidence,
	}
	updated, run, err := s.m.pg.RecordLootKeyVerificationWithRun(f.ID, rec)
	s.verifyPersistMu.Unlock()
	if err != nil {
		return nil, err
	}
	if updated != nil {
		// Use the persisted per-key record so the callback branches on this
		// key's own qualification verdict, not a sibling key's finding-level one.
		if persisted := db.LookupKeyVerification(updated.IntelMeta, rec.KeyID); persisted != nil {
			rec = *persisted
		} else {
			rec.Qualification = updated.Qualification
			rec.QualificationReason = updated.QualificationReason
		}
		s.onCandidateOutcomePersisted(updated, taskID, c, out, rec)
	}
	return run, nil
}

func (s *Server) onCandidateOutcomePersisted(f *db.DBFinding, taskID int64, c lootVerificationCandidate, out verifier.Outcome, rec db.KeyVerificationRecord) {
	if s == nil || s.m == nil || s.m.pg == nil || f == nil {
		return
	}
	effTaskID := taskID
	if effTaskID <= 0 && f.TaskID != nil {
		effTaskID = *f.TaskID
	}
	targetURL := s.resolveFindingTargetURL(f)
	if strings.TrimSpace(targetURL) == "" {
		targetURL = c.ctx.BaseURL
	}
	lv := strings.ToLower(strings.TrimSpace(rec.Liveness))
	// Branch on this key's own qualification verdict: a finding with one
	// qualified key and one sealed sibling must not create a handle/lead for
	// the sealed key.
	keyQualification := strings.ToLower(strings.TrimSpace(rec.Qualification))
	qualified := keyQualification == verifier.QualificationQualified
	if keyQualification == "" {
		qualified = strings.EqualFold(strings.TrimSpace(f.Qualification), db.QualificationQualified)
	}
	if qualified && (lv == "live" || lv == "limited" || lv == "observed") {
		var handleIDPtr *int64
		if strings.TrimSpace(c.ctx.Secret) != "" || strings.TrimSpace(targetURL) != "" || strings.TrimSpace(c.ctx.BaseURL) != "" {
			var tidPtr *int64
			if effTaskID > 0 {
				tid := effTaskID
				tidPtr = &tid
			}
			handleLiveness := "verified_live"
			if lv == "limited" {
				handleLiveness = "quota_limited"
			} else if lv == "observed" {
				handleLiveness = "observed_usable"
			}
			caps := map[string]any{
				"verifier_key": out.VerifierKey,
				"value_tier":   rec.ValueTier,
				"provider":     rec.Provider,
				"origin":       rec.Origin,
			}
			if rec.BillingTier != "" {
				caps["billing_tier"] = rec.BillingTier
			}
			if rec.ModelsSummary != "" {
				caps["models_summary"] = rec.ModelsSummary
			}
			if rec.ActualConcurrency != "" {
				caps["actual_concurrency"] = rec.ActualConcurrency
			}
			if h, herr := s.m.pg.UpsertCapabilityHandle(db.CapabilityHandleInput{
				TaskID:          tidPtr,
				SourceFindingID: &f.ID,
				Kind:            "api_key",
				Label:           firstNonEmptyStr(f.Name, f.VulnClass, out.VerifierKey),
				TargetScope:     firstNonEmptyStr(c.ctx.BaseURL, targetURL, f.Name),
				SecretPlain:     c.ctx.Secret,
				Capabilities:    caps,
				Liveness:        handleLiveness,
			}); herr == nil && h != nil {
				hid := h.ID
				handleIDPtr = &hid
			}
		}
		if effTaskID > 0 {
			if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
				originLabel := rec.Origin
				if originLabel == "" {
					originLabel = verifier.KeyOriginOfficial
				}
				if mode := db.NormalizeEngagementMode(t.EngagementMode); mode == db.ModeHunt || mode == db.ModeDeepen {
					var assetPtr *int64
					if len(f.AssetIDs) > 0 && f.AssetIDs[0] > 0 {
						aid := f.AssetIDs[0]
						assetPtr = &aid
					}
					evScore := 92
					if strings.EqualFold(rec.ValueTier, "P0") {
						evScore = 96
					} else if rec.Origin == verifier.KeyOriginGateway || rec.Origin == verifier.KeyOriginAgentPlatform {
						evScore = 70
					}
					_, _ = s.m.pg.InsertExplorationLead(db.ExplorationLeadInput{
						TaskID:         effTaskID,
						AssetID:        assetPtr,
						TargetURL:      firstNonEmptyStr(c.ctx.BaseURL, targetURL, f.Name),
						VulnClass:      db.CanonicalVulnClassOrLower(f.VulnClass),
						Hypothesis:     fmt.Sprintf("Funnel confirmed %s key [%s/%s] on finding #%d: pivot to billing/admin APIs, upstream models, or sibling tenant surfaces", originLabel, rec.Provider, rec.ValueTier, f.ID),
						EVScore:        evScore,
						UnlockHandleID: handleIDPtr,
					})
				}
				t.NotifyFinding(0, fmt.Sprintf("[Funnel Confirmed %s · %s/%s] finding #%d (%s): %s", rec.ValueTier, originLabel, rec.Provider, f.ID, out.VerifierKey, out.Summary))
			}
			// Any live/limited official key immediately refreshes the task briefing.
			if rec.Origin == verifier.KeyOriginOfficial || rec.Origin == verifier.KeyOriginCloudIAM {
				s.scheduleAutoBriefingSync(effTaskID)
			}
			if strings.TrimSpace(f.Report) == "" && (s.lootVerify == nil || s.lootVerify.ActiveCountForFinding(f.ID) == 0) {
				s.triggerReporterForFinding(f.ID, effTaskID, "loot_verified")
			}
			s.onFindingIntelUpdated(effTaskID, f.ID)
		}
		return
	}
	if keyQualification == verifier.QualificationSealed && lv != "revoked" && lv != "exhausted" && effTaskID > 0 {
		sealReason := firstNonEmptyStr(rec.QualificationReason, f.QualificationReason)
		if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
			t.NotifyFinding(0, fmt.Sprintf("[Loot Sealed] finding #%d (%s/%s · %s): %s", f.ID, rec.Provider, rec.ValueTier, firstNonEmptyStr(sealReason, "below value bar"), firstNonEmptyStr(rec.BillingTier, rec.ActualRequest)))
		}
		// Sealed because observed spend/model evidence is missing: give the
		// deeper loot_verifier one chance to look for balance endpoints or a
		// real model probe before accepting the seal.
		if rec.VerifiedBy == "builtin" && retryableSealReason(sealReason) {
			s.maybeAutoEscalateLootVerifier(f, out)
		}
	}
	if f.FunnelVerdict == "rejected" && effTaskID > 0 {
		surface := firstNonEmptyStr(targetURL, c.ctx.BaseURL, f.Name)
		if surface != "" {
			_, _ = s.m.pg.RecordDeadEndStrike(effTaskID, surface, f.VulnClass, "funnel_rejected", out.Summary, "")
			_ = s.m.pg.DismissLeadsForSurface(effTaskID, surface, f.VulnClass)
		}
		if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
			t.Notify()
		}
	}
}

func (s *Server) onFunnelOutcomePersisted(findingID, taskID int64, out verifier.Outcome) {
	if s == nil || s.m == nil || s.m.pg == nil || findingID <= 0 {
		return
	}
	f, err := s.m.pg.GetFinding(findingID)
	if err != nil || f == nil {
		return
	}
	effTaskID := taskID
	if effTaskID <= 0 && f.TaskID != nil {
		effTaskID = *f.TaskID
	}
	targetURL := s.resolveFindingTargetURL(f)
	var firstAssetID int64
	if len(f.AssetIDs) > 0 {
		firstAssetID = f.AssetIDs[0]
	}

	qualifiedOutcome := strings.EqualFold(strings.TrimSpace(f.Qualification), db.QualificationQualified)
	sealedOutcome := strings.EqualFold(strings.TrimSpace(f.Qualification), db.QualificationSealed)
	switch {
	case out.Verdict == verifier.VerdictConfirmed && !qualifiedOutcome:
		// Live/reproducible but below the validation/value bar: preserve the
		// record as sealed and do not create handles, leads or briefings for it.
		if sealedOutcome && effTaskID > 0 {
			if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
				t.NotifyFinding(0, fmt.Sprintf("[Funnel Sealed] finding #%d (%s): %s", f.ID, out.VerifierKey, firstNonEmptyStr(f.QualificationReason, "below value bar")))
			}
		}
		// Continue to auto-escalation only when the item is still unqualified or
		// sealed for missing spend/model evidence so the agent verifier can look
		// for it before the seal is final.
		if !sealedOutcome || retryableSealReason(f.QualificationReason) {
			s.maybeAutoEscalateLootVerifier(f, out)
		}
		return

	case out.Verdict == verifier.VerdictConfirmed:
		dec := verifier.EvaluateGate1(f.ID, effTaskID, firstAssetID, f.VulnClass, f.Name, f.Summary, f.Evidence, targetURL)
		var handleIDPtr *int64
		if strings.TrimSpace(dec.Context.Secret) != "" || (out.VerifierKey != "" && (strings.TrimSpace(targetURL) != "" || strings.TrimSpace(dec.Context.BaseURL) != "")) {
			var tidPtr *int64
			if effTaskID > 0 {
				tid := effTaskID
				tidPtr = &tid
			}
			liveness := "verified_live"
			if out.Liveness == verifier.LivenessLimited {
				liveness = "quota_limited"
			}
			kind := "api_key"
			if dec.Context.SecretKind != "" {
				kind = mapGate1SecretKind(dec.Context.SecretKind)
			} else if f.VulnClass == db.VulnSSRF {
				kind = "ssrf_primitive"
			} else if f.VulnClass == db.VulnAuthBypass || f.VulnClass == db.VulnUnauthAccess {
				kind = "session"
			}
			caps := map[string]any{
				"verifier_key": out.VerifierKey,
				"value_tier":   out.ValueTier,
			}
			if out.Summary != "" {
				caps["summary"] = out.Summary
			}
			if len(out.Metadata) > 0 {
				caps["metadata"] = out.Metadata
			}
			if h, herr := s.m.pg.UpsertCapabilityHandle(db.CapabilityHandleInput{
				TaskID:          tidPtr,
				SourceFindingID: &f.ID,
				Kind:            kind,
				Label:           firstNonEmptyStr(f.Name, f.VulnClass, out.VerifierKey),
				TargetScope:     firstNonEmptyStr(targetURL, dec.Context.BaseURL, dec.Context.TargetHost),
				SecretPlain:     dec.Context.Secret,
				Capabilities:    caps,
				Liveness:        liveness,
			}); herr == nil && h != nil {
				hid := h.ID
				handleIDPtr = &hid
			}
		}
		if effTaskID > 0 {
			if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
				mode := db.NormalizeEngagementMode(t.EngagementMode)
				if mode == db.ModeHunt || mode == db.ModeDeepen {
					var assetPtr *int64
					if firstAssetID > 0 {
						aid := firstAssetID
						assetPtr = &aid
					}
					_, _ = s.m.pg.InsertExplorationLead(db.ExplorationLeadInput{
						TaskID:         effTaskID,
						AssetID:        assetPtr,
						TargetURL:      firstNonEmptyStr(targetURL, dec.Context.BaseURL, f.Name),
						VulnClass:      db.CanonicalVulnClassOrLower(f.VulnClass),
						Hypothesis:     fmt.Sprintf("Funnel confirmed finding #%d (%s): enumerate permission boundaries, lateral sibling surfaces, and deterministic PoC via update_finding_intel", f.ID, out.VerifierKey),
						EVScore:        92,
						UnlockHandleID: handleIDPtr,
					})
				}
				t.NotifyFinding(0, fmt.Sprintf("[Funnel Confirmed %s] finding #%d (%s): %s", out.ValueTier, f.ID, out.VerifierKey, out.Summary))
			}
			if strings.EqualFold(out.ValueTier, "P0") || strings.EqualFold(out.ValueTier, "P1") {
				s.scheduleAutoBriefingSync(effTaskID)
			}
		}

	case out.Verdict == verifier.VerdictRejected || out.Liveness == verifier.LivenessRevoked:
		if effTaskID > 0 {
			surface := firstNonEmptyStr(targetURL, f.Name, f.VulnClass)
			if surface != "" {
				_, _ = s.m.pg.RecordDeadEndStrike(effTaskID, surface, f.VulnClass, "funnel_rejected", out.Summary, "")
				_ = s.m.pg.DismissLeadsForSurface(effTaskID, surface, f.VulnClass)
			}
			if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
				t.Notify()
			}
		}
	}

	// Funnel-gated reporter & Stage-2 -> Stage-3 loot_verifier auto-escalation:
	// - Rejected findings NEVER wake loot_verifier or waste reporter tokens.
	// - Confirmed/Inconclusive findings with multiple or unprofiled secret/endpoint keys
	//   escalate to loot_verifier first; otherwise reporter writes immediately.
	if out.Verdict == verifier.VerdictRejected {
		return
	}
	escalated := s.maybeAutoEscalateLootVerifier(f, out)
	if escalated == 0 && (out.Verdict == verifier.VerdictConfirmed || out.Verdict == verifier.VerdictInconclusive) {
		reason := "funnel_confirmed"
		if out.Verdict == verifier.VerdictInconclusive {
			reason = "funnel_inconclusive"
		}
		s.triggerReporterForFinding(f.ID, effTaskID, reason)
	}
}

const maxAutoEscalateKeysPerFinding = 5

// retryableSealReason reports whether a sealed item failed for missing
// evidence that the deeper loot_verifier can still look for.
func retryableSealReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case verifier.QualificationReasonSpendUnknown, verifier.QualificationReasonModelNotCallable:
		return true
	}
	return false
}

func (s *Server) maybeAutoEscalateLootVerifier(f *db.DBFinding, out verifier.Outcome) int {
	if s == nil || s.m == nil || s.m.pg == nil || s.lootVerify == nil || f == nil || out.Verdict == verifier.VerdictRejected {
		return 0
	}
	if v, ok, _ := s.m.pg.GetSetting("auto_loot_verify_enabled"); ok {
		low := strings.ToLower(strings.TrimSpace(v))
		if low == "false" || low == "0" || low == "off" {
			return 0
		}
	}
	a, err := s.m.pg.GetAgentByKey(db.LootVerifierAgentKey)
	if err != nil || a == nil || !a.Enabled {
		return 0
	}
	if s.resolveChatAgent(&db.Conversation{AgentKey: a.Key}) == nil {
		return 0
	}
	resp, err := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{FindingID: f.ID, Stage: "all"})
	if err != nil || resp == nil || len(resp.Items) == 0 {
		return 0
	}

	isSecretOrEndpointCat := func(cat string) bool {
		return cat == db.FindingCatAILLMKeys || cat == db.FindingCatAILLMEndpoints || cat == db.FindingCatCloudIAMVCS
	}
	escalated := 0
	for i := range resp.Items {
		if escalated >= maxAutoEscalateKeysPerFinding {
			break
		}
		it := resp.Items[i]
		if it.VerifiedBy == "agent" {
			continue
		}
		// Self-hosted gateway and agent-platform tokens are never auto-escalated
		// into official-key verification sessions.
		if it.Origin == verifier.KeyOriginGateway || it.Origin == verifier.KeyOriginAgentPlatform {
			continue
		}
		shouldEscalate := false
		switch out.Verdict {
		case verifier.VerdictConfirmed:
			// Deterministic builtin verification already proved liveness for this
			// key; only escalate unverified/agent-less loot that still lacks proof
			// (a sealed item was already evaluated and stays sealed unless the
			// operator explicitly re-verifies it).
			if strings.EqualFold(it.Qualification, "sealed") && !retryableSealReason(it.QualificationReason) {
				continue
			}
			if it.VerifiedBy == "builtin" && (it.Liveness == "live" || it.Liveness == "limited") &&
				it.Qualification != "sealed" {
				continue
			}
			if isSecretOrEndpointCat(it.Category) && (it.Qualification != "qualified" || len(resp.Items) >= 2 || strings.TrimSpace(it.BillingTier) == "" || strings.TrimSpace(it.ActualConcurrency) == "") {
				shouldEscalate = true
			}
		case verifier.VerdictInconclusive:
			if it.Origin != verifier.KeyOriginUnknown && (strings.TrimSpace(it.SecretPlain) != "" || strings.TrimSpace(it.SecretSHA16) != "") {
				shouldEscalate = true
			}
		}
		if !shouldEscalate {
			continue
		}
		if _, _, qerr := s.lootVerify.Enqueue(it, f); qerr == nil {
			escalated++
		}
	}
	return escalated
}

func extractReportFindingIDs(toolOutput string) (findingID, nodeID int64) {
	raw := strings.TrimSpace(toolOutput)
	if raw == "" {
		return 0, 0
	}
	first := raw
	if nl := strings.IndexAny(raw, "\r\n"); nl >= 0 {
		first = raw[:nl]
	}
	if rest, ok := strings.CutPrefix(strings.TrimSpace(first), "finding recorded:"); ok {
		if nid, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil && nid > 0 {
			nodeID = nid
		}
	}
	if idx := strings.IndexByte(raw, '{'); idx >= 0 {
		var parsed struct {
			FindingID int64 `json:"finding_id"`
			NodeID    int64 `json:"finding_node_id"`
		}
		if err := json.Unmarshal([]byte(raw[idx:]), &parsed); err == nil {
			if parsed.FindingID > 0 {
				findingID = parsed.FindingID
			}
			if parsed.NodeID > 0 {
				nodeID = parsed.NodeID
			}
		}
	}
	return findingID, nodeID
}

func (s *Server) triggerReporterForFinding(findingID, taskID int64, triggerReason string) {
	s.triggerReporterForDelivery(findingID, taskID, triggerReason, nil)
}

func (s *Server) triggerReporterForDelivery(findingID, taskID int64, triggerReason string, receipt []int64) {
	// A declined report must not leave an audit record indefinitely open.
	// Once forwarded, the same IDs follow the ordinary transactional input.
	handedOff := false
	if len(receipt) > 0 && s != nil && s.m != nil && s.m.pg != nil {
		defer func() {
			if !handedOff {
				s.finishTrigger(triggeredRun{deliveryIDs: receipt}, "skipped", "report_not_admitted", 0)
			}
		}()
	}
	if s == nil || s.m == nil || s.m.pg == nil || s.chatAgentRef() == nil || findingID <= 0 {
		return
	}
	a, err := s.m.pg.GetAgentByKey(db.ReporterAgentKey)
	if err != nil || a == nil || !a.Enabled {
		return
	}
	triggers, err := s.m.pg.ListTriggersFor(db.ReporterAgentKey)
	if err != nil {
		return
	}
	var activeTrigger *db.AgentTrigger
	for _, tr := range triggers {
		if tr.Enabled && tr.OnToolCall && containsFold(tr.ToolNames, "report_finding") {
			activeTrigger = tr
			break
		}
	}
	if activeTrigger == nil {
		return
	}
	f, err := s.m.pg.GetFinding(findingID)
	if err != nil || f == nil {
		return
	}
	if strings.TrimSpace(f.Report) != "" || f.FunnelVerdict == "rejected" ||
		strings.EqualFold(strings.TrimSpace(f.Status), db.FindingSealed) ||
		strings.EqualFold(strings.TrimSpace(f.Qualification), db.QualificationSealed) {
		return
	}
	if convs, err := s.m.pg.ListFindingConversations(findingID, 50); err == nil {
		for _, c := range convs {
			if c.AgentKey == db.ReporterAgentKey {
				return
			}
		}
	}

	s.reporterTriggeredMu.Lock()
	if s.reporterTriggered == nil {
		s.reporterTriggered = map[int64]time.Time{}
	}
	if last, ok := s.reporterTriggered[findingID]; ok && time.Since(last) < 30*time.Minute {
		s.reporterTriggeredMu.Unlock()
		return
	}
	s.reporterTriggered[findingID] = time.Now()
	s.reporterTriggeredMu.Unlock()

	effTaskID := taskID
	if effTaskID <= 0 && f.TaskID != nil && *f.TaskID > 0 {
		effTaskID = *f.TaskID
	}
	var taskDesc, taskGoal string
	if effTaskID > 0 {
		if tk, terr := s.m.pg.GetTask(effTaskID); terr == nil && tk != nil {
			taskDesc = tk.Description
			taskGoal = tk.Goal
		}
	}
	var nodeID int64
	if f.NodeID != nil {
		nodeID = *f.NodeID
	}
	payload, _ := json.Marshal(map[string]any{
		"finding_id":          f.ID,
		"finding_node_id":     nodeID,
		"vulnclass":           f.VulnClass,
		"severity":            f.Severity,
		"name":                f.Name,
		"summary":             f.Summary,
		"funnel_verdict":      f.FunnelVerdict,
		"value_tier":          f.ValueTier,
		"verification_status": f.VerificationStatus,
		"trigger_reason":      triggerReason,
	})
	leadMsg := strings.TrimSpace(activeTrigger.ToolCallMessage)
	if leadMsg == "" {
		leadMsg = reporterToolCallMessage
	}
	msg := leadMsg + "\n\n[This run was triggered by verification funnel]" + agent.FrameTriggerData(
		fmt.Sprintf("Tool: report_finding\nOutput: finding recorded: %d\n%s", nodeID, string(payload)),
	)
	title := fmt.Sprintf("Report · finding#%d", f.ID)
	handedOff = true
	s.enqueueTriggeredRun(triggeredRun{agentKey: db.ReporterAgentKey, title: title, message: msg, taskID: effTaskID,
		findingID: f.ID, taskDesc: taskDesc, taskGoal: taskGoal, deliveryIDs: receipt})
}

func (s *Server) enqueueFindingVerification(findingID int64) {
	if s == nil || s.m == nil || s.m.pg == nil || findingID <= 0 {
		return
	}
	if s.verifierDispatcher == nil {
		s.initVerificationFunnel()
	}
	if s.verifierDispatcher == nil {
		return
	}
	go func() {
		f, taskID, dec, yamlSpecs, enabledBuiltins, err := s.prepareFindingVerificationJob(findingID)
		if err != nil {
			return
		}
		if !dec.Pass {
			_, _ = s.persistVerificationOutcome(f.ID, taskID, gate1FailureOutcome(dec))
			return
		}
		cands := buildLootVerificationCandidates(f, dec)
		if len(cands) == 0 {
			s.verifierDispatcher.EnqueueLive(verifier.Job{
				Candidate:  dec.Context,
				YAMLSpecs:  yamlSpecs,
				BuiltinMap: enabledBuiltins,
				OnCompleted: func(out verifier.Outcome) {
					_, _ = s.persistVerificationOutcome(f.ID, taskID, out)
				},
			})
			return
		}
		for _, c := range cands {
			c := c
			job := verifier.Job{
				Candidate:  c.ctx,
				YAMLSpecs:  yamlSpecs,
				BuiltinMap: enabledBuiltins,
				OnCompleted: func(out verifier.Outcome) {
					// Ambiguous unclassified tokens that match no verifier are not
					// written as funnel noise; classified official/gateway keys are
					// always recorded (including rejected/exhausted outcomes).
					if c.cls.Origin == verifier.KeyOriginUnknown && !out.Matched {
						return
					}
					_, _ = s.persistCandidateVerification(f, taskID, c, out)
				},
			}
			if s.verifierDispatcher.EnqueueLive(job) {
				continue
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				out := s.verifierDispatcher.VerifyNow(ctx, c.ctx, "", yamlSpecs, enabledBuiltins)
				if c.cls.Origin == verifier.KeyOriginUnknown && !out.Matched {
					return
				}
				_, _ = s.persistCandidateVerification(f, taskID, c, out)
			}()
		}
	}()
}

func verificationOutcomeRank(out verifier.Outcome) int {
	lr := 0
	switch strings.ToLower(string(out.Liveness)) {
	case "live":
		lr = 6
	case "limited":
		lr = 5
	case "observed":
		lr = 4
	case "unverified":
		lr = 3
	case "unreachable":
		lr = 2
	case "exhausted":
		lr = 1
	}
	tr := 0
	switch strings.ToLower(strings.TrimSpace(out.ValueTier)) {
	case "p0":
		tr = 4
	case "p1":
		tr = 3
	case "p2":
		tr = 2
	default:
		tr = 1
	}
	return lr*10 + tr
}

func (s *Server) verifyFindingByID(ctx context.Context, findingID int64, forceKey string) (*db.VerificationRun, *db.DBFinding, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, nil, errors.New("database unavailable")
	}
	if s.verifierDispatcher == nil {
		s.initVerificationFunnel()
	}
	f, taskID, dec, yamlSpecs, enabledBuiltins, err := s.prepareFindingVerificationJob(findingID)
	if err != nil {
		return nil, nil, err
	}
	forceKey = strings.TrimSpace(forceKey)
	if !dec.Pass && forceKey == "" {
		out := gate1FailureOutcome(dec)
		run, err := s.persistVerificationOutcome(f.ID, taskID, out)
		if err != nil {
			return nil, nil, err
		}
		updated, err := s.m.pg.GetFinding(findingID)
		if err != nil {
			return run, f, nil
		}
		return run, updated, nil
	}
	if forceKey == "" {
		if cands := buildLootVerificationCandidates(f, dec); len(cands) > 0 {
			var bestRun *db.VerificationRun
			bestRank := -1
			var lastErr error
			for _, c := range cands {
				out := s.verifierDispatcher.VerifyNow(ctx, c.ctx, "", yamlSpecs, enabledBuiltins)
				run, perr := s.persistCandidateVerification(f, taskID, c, out)
				if perr != nil {
					lastErr = perr
					continue
				}
				if run != nil {
					if r := verificationOutcomeRank(out); r > bestRank {
						bestRank = r
						bestRun = run
					}
				}
			}
			if bestRun != nil {
				updated, gerr := s.m.pg.GetFinding(findingID)
				if gerr != nil {
					return bestRun, f, nil
				}
				return bestRun, updated, nil
			}
			if lastErr != nil {
				return nil, nil, lastErr
			}
		}
	}
	out := s.verifierDispatcher.VerifyNow(ctx, dec.Context, forceKey, yamlSpecs, enabledBuiltins)
	run, err := s.persistVerificationOutcome(f.ID, taskID, out)
	if err != nil {
		return nil, nil, err
	}
	updated, err := s.m.pg.GetFinding(findingID)
	if err != nil {
		return run, f, nil
	}
	return run, updated, nil
}

// ---- HTTP Handlers ----

func (s *Server) funnelStatsHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var taskID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("task_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeErr(w, 400, "invalid task_id")
			return
		}
		taskID = v
	}
	st, err := s.m.pg.FunnelStats(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) funnelRunsHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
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
	verdict := strings.TrimSpace(q.Get("verdict"))
	limit := atoiDefault(q.Get("limit"), 100)
	runs, err := s.m.pg.ListVerificationRuns(taskID, findingID, verdict, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"runs": runs, "count": len(runs)})
}

func (s *Server) funnelSweepHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	if s.verifierDispatcher == nil {
		s.initVerificationFunnel()
	}
	var req struct {
		TaskID              int64 `json:"task_id"`
		IncludeInconclusive bool  `json:"include_inconclusive"`
		Limit               int   `json:"limit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Limit <= 0 {
		req.Limit = 100
	}
	ids, err := s.m.pg.ListSweepCandidateFindingIDs(req.TaskID, req.IncludeInconclusive, req.Limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	queued := 0
	for _, fid := range ids {
		f, taskID, dec, yamlSpecs, enabledBuiltins, perr := s.prepareFindingVerificationJob(fid)
		if perr != nil {
			continue
		}
		if !dec.Pass {
			_, _ = s.persistVerificationOutcome(f.ID, taskID, gate1FailureOutcome(dec))
			continue
		}
		idCopy := f.ID
		tidCopy := taskID
		if s.verifierDispatcher.EnqueueSweep(verifier.Job{
			Candidate:  dec.Context,
			YAMLSpecs:  yamlSpecs,
			BuiltinMap: enabledBuiltins,
			OnCompleted: func(out verifier.Outcome) {
				_, _ = s.persistVerificationOutcome(idCopy, tidCopy, out)
			},
		}) {
			queued++
		}
	}
	writeJSON(w, 202, map[string]any{"queued": queued, "candidates": len(ids)})
}

func (s *Server) verifyFindingHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid finding id")
		return
	}
	var req struct {
		VerifierKey string `json:"verifier_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	run, updated, err := s.verifyFindingByID(ctx, id, req.VerifierKey)
	if err != nil {
		if errors.Is(err, db.ErrFindingNotFound) {
			writeErr(w, 404, "finding not found")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	var fDTO *FindingDTO
	if updated != nil {
		assets := s.resolveFindingAssets([]*db.DBFinding{updated})
		d := findingFromDB(updated, assets)
		fDTO = &d
	}
	writeJSON(w, 200, map[string]any{"run": run, "finding": fDTO})
}

func (s *Server) listVerifiersHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	q := r.URL.Query()
	enabledOnly := strings.EqualFold(q.Get("enabled_only"), "true") || q.Get("enabled_only") == "1"
	rows, err := s.m.pg.ListVerifiers(q.Get("category"), enabledOnly)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"verifiers": rows, "count": len(rows)})
}

func (s *Server) saveVerifierHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Category    string `json:"category"`
		YAMLBody    string `json:"yaml_body"`
		Enabled     *bool  `json:"enabled"`
		TimeoutMS   int    `json:"timeout_ms"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(req.Key))
	}

	var existing *db.VerifierRow
	if key != "" {
		existing, _ = s.m.pg.GetVerifier(key)
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	} else if existing != nil {
		enabled = existing.Enabled
	}

	if existing != nil && existing.Builtin {
		row := &db.VerifierRow{
			Key:       existing.Key,
			Enabled:   enabled,
			TimeoutMS: req.TimeoutMS,
		}
		if row.TimeoutMS <= 0 {
			row.TimeoutMS = existing.TimeoutMS
		}
		if err := s.m.pg.SaveCustomVerifier(row); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		updated, _ := s.m.pg.GetVerifier(existing.Key)
		writeJSON(w, 200, updated)
		return
	}

	if strings.TrimSpace(req.YAMLBody) == "" {
		writeErr(w, 400, "yaml_body is required for custom YAML verifiers")
		return
	}
	spec, err := verifier.ParseAndValidateYAMLVerifier(req.YAMLBody)
	if err != nil {
		writeErr(w, 400, "invalid YAML verifier: "+err.Error())
		return
	}
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(spec.ID))
	}
	if key == "" {
		writeErr(w, 400, "verifier key is required")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = spec.Name
	}
	if name == "" {
		name = key
	}
	cat := strings.TrimSpace(req.Category)
	if cat == "" {
		cat = spec.Domain
	}
	if cat == "" {
		cat = "general"
	}
	desc := strings.TrimSpace(req.Description)
	if desc == "" {
		desc = spec.Description
	}
	row := &db.VerifierRow{
		Key:         key,
		Name:        name,
		Category:    cat,
		Kind:        "yaml",
		YAMLBody:    req.YAMLBody,
		Enabled:     enabled,
		TimeoutMS:   req.TimeoutMS,
		Description: desc,
	}
	if err := s.m.pg.SaveCustomVerifier(row); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	saved, _ := s.m.pg.GetVerifier(row.Key)
	if saved != nil {
		row = saved
	}
	status := 201
	if existing != nil || r.Method == http.MethodPut {
		status = 200
	}
	writeJSON(w, status, row)
}

func (s *Server) deleteVerifierHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	if key == "" {
		writeErr(w, 400, "verifier key required")
		return
	}
	if err := s.m.pg.DeleteCustomVerifier(key); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "key": key})
}

func (s *Server) testVerifierHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	if s.verifierDispatcher == nil {
		s.initVerificationFunnel()
	}
	key := strings.ToLower(strings.TrimSpace(r.PathValue("key")))
	var req struct {
		TargetURL    string `json:"target_url"`
		Secret       string `json:"secret"`
		Secondary    string `json:"secondary"`
		SessionToken string `json:"session_token"`
		VulnType     string `json:"vuln_type"`
		Title        string `json:"title"`
		Summary      string `json:"summary"`
		YAMLBody     string `json:"yaml_body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	yamlSpecs, enabledBuiltins := s.loadEnabledVerifiers()
	if strings.TrimSpace(req.YAMLBody) != "" {
		sp, err := verifier.ParseAndValidateYAMLVerifier(req.YAMLBody)
		if err != nil {
			writeErr(w, 400, "invalid YAML verifier: "+err.Error())
			return
		}
		yamlSpecs = append([]*verifier.YAMLVerifierSpec{sp}, yamlSpecs...)
		if key == "" || key == "draft" {
			key = sp.ID
		}
	}
	dec := verifier.EvaluateGate1(0, 0, 0, req.VulnType, firstNonEmptyStr(req.Title, "Dry-run verifier test"), req.Summary, req.Secret+"\n"+req.Secondary, req.TargetURL)
	cand := dec.Context
	if req.Secret != "" && cand.Secret == "" {
		cand.Secret = req.Secret
	}
	if req.Secondary != "" && cand.Secondary == "" {
		cand.Secondary = req.Secondary
	}
	if req.SessionToken != "" && cand.SessionToken == "" {
		cand.SessionToken = req.SessionToken
	}
	if req.TargetURL != "" && cand.BaseURL == "" {
		cand.BaseURL = strings.TrimRight(req.TargetURL, "/")
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out := s.verifierDispatcher.VerifyNow(ctx, cand, key, yamlSpecs, enabledBuiltins)
	writeJSON(w, 200, map[string]any{"outcome": out, "gate1": dec})
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ---------- Native Host Agent Tool: run_verifier ----------

func (s *Server) toolRunVerifier() actool.CoreTool {
	desc := "Run the V2 deterministic verification funnel against an existing finding_id (persisting POE traffic and funnel verdict) or perform a non-destructive dry-run against a candidate secret or URL."
	schema := objSchema(map[string]any{
		"finding_id":    map[string]any{"type": "integer", "description": "Existing finding ID to verify and update in PostgreSQL"},
		"verifier_key":  strParam("Optional verifier key override (e.g. openai_key, github_pat, aws_sts_identity, spring_actuator_env)"),
		"target_url":    strParam("Target URL for ad-hoc verification when finding_id is omitted"),
		"secret":        strParam("Candidate credential/token for ad-hoc secret liveness probe"),
		"secondary":     strParam("Optional secondary credential component (e.g. AWS SecretAccessKey or Alibaba AccessKeySecret)"),
		"session_token": strParam("Optional AWS STS session token (X-Amz-Security-Token) for temporary ASIA keys"),
		"summary":       strParam("Context summary for ad-hoc dry-run"),
	})
	return roTool("run_verifier", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			FindingID    int64  `json:"finding_id"`
			VerifierKey  string `json:"verifier_key"`
			TargetURL    string `json:"target_url"`
			Secret       string `json:"secret"`
			Secondary    string `json:"secondary"`
			SessionToken string `json:"session_token"`
			Summary      string `json:"summary"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		if s == nil || s.m == nil || s.m.pg == nil {
			return actool.Errorf("database unavailable"), nil
		}
		if s.verifierDispatcher == nil {
			s.initVerificationFunnel()
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()

		if in.FindingID > 0 {
			run, updated, err := s.verifyFindingByID(ctx, in.FindingID, in.VerifierKey)
			if err != nil {
				return actool.Errorf("verify finding: " + err.Error()), nil
			}
			var poe int
			var fv, vt string
			if updated != nil {
				poe = updated.PoELevel
				fv = updated.FunnelVerdict
				vt = updated.ValueTier
			}
			return jsonResult(map[string]any{
				"finding_id":     in.FindingID,
				"run":            run,
				"funnel_verdict": fv,
				"value_tier":     vt,
				"poe_level":      poe,
			})
		}

		if strings.TrimSpace(in.TargetURL) == "" && strings.TrimSpace(in.Secret) == "" {
			return actool.Errorf("either finding_id or target_url/secret must be supplied"), nil
		}
		yamlSpecs, enabledBuiltins := s.loadEnabledVerifiers()
		dec := verifier.EvaluateGate1(0, 0, 0, "", "Ad-hoc verification", firstNonEmptyStr(in.Summary, in.TargetURL), in.Secret+"\n"+in.Secondary, in.TargetURL)
		cand := dec.Context
		if in.Secret != "" && cand.Secret == "" {
			cand.Secret = in.Secret
		}
		if in.Secondary != "" && cand.Secondary == "" {
			cand.Secondary = in.Secondary
		}
		if in.SessionToken != "" && cand.SessionToken == "" {
			cand.SessionToken = in.SessionToken
		}
		if in.TargetURL != "" && cand.BaseURL == "" {
			cand.BaseURL = strings.TrimRight(in.TargetURL, "/")
		}
		if !dec.Pass && strings.TrimSpace(in.VerifierKey) == "" {
			return jsonResult(gate1FailureOutcome(dec))
		}
		out := s.verifierDispatcher.VerifyNow(ctx, cand, in.VerifierKey, yamlSpecs, enabledBuiltins)
		return jsonResult(out)
	})
}
