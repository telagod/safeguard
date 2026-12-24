package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
)

func (t *ToolSet) pgDB() *db.DB {
	if t == nil {
		return nil
	}
	if t.ts != nil {
		if d := t.ts.DB(); d != nil {
			return d
		}
	}
	if t.as != nil {
		if d := t.as.DB(); d != nil {
			return d
		}
	}
	return nil
}

// SetOnFindingIntelUpdated registers a server-side callback invoked after update_finding_intel persists.
func (t *ToolSet) SetOnFindingIntelUpdated(fn func(taskID, findingID int64)) {
	if t != nil {
		t.onFindingIntelUpdated = fn
	}
}

func (t *ToolSet) emitLead() actool.CoreTool {
	return writeTool(
		"emit_lead",
		"Record a newly discovered high-value cross-surface lead or follow-up hypothesis onto the task's structured exploration_leads queue so the planner can schedule it cleanly without you digressing from your assigned intent.",
		obj(map[string]any{
			"asset_id":         idp("optional destination asset id"),
			"target_url":       str("optional concrete URL, host:port, or endpoint for this lead"),
			"surface_category": str("optional 9-category surface key: ai_llm|admin_control|data_storage|identity_auth|devops_ci_cloud|api_graphql|iot_mobile|general_web|edge_static"),
			"finding_category": str("optional 8-category finding key: ai_llm_keys|ai_llm_endpoints|cloud_iam_vcs|auth_rce_takeover|data_infra_unauth|web_api_vulns|secrets_config_leak|network_other"),
			"vulnclass":        str("optional canonical weakness key (e.g. ai_key_leak, ssrf, auth_bypass, unauth_access)"),
			"hypothesis":       str("required concrete hypothesis describing what to verify and why it matters"),
			"ev_score":         intp("optional expected-value score 1-100 (default 70; >=85 for P0 AI/Admin/RCE breakthroughs)"),
			"unlock_handle_id": idp("optional capability_handle id that unlocks testing this lead"),
		}, "hypothesis"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			d := t.pgDB()
			if d == nil || t.taskID <= 0 {
				return actool.Errorf("emit_lead requires a task context"), nil
			}
			var a struct {
				AssetID         json.RawMessage `json:"asset_id"`
				TargetURL       string          `json:"target_url"`
				SurfaceCategory string          `json:"surface_category"`
				FindingCategory string          `json:"finding_category"`
				VulnClass       string          `json:"vulnclass"`
				Hypothesis      string          `json:"hypothesis"`
				EVScore         int             `json:"ev_score"`
				UnlockHandleID  json.RawMessage `json:"unlock_handle_id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			if strings.TrimSpace(a.Hypothesis) == "" {
				return actool.Errorf("hypothesis is required"), nil
			}
			var assetPtr *int64
			if aid := pid(a.AssetID); aid > 0 {
				assetPtr = &aid
			}
			var unlockPtr *int64
			if hid := pid(a.UnlockHandleID); hid > 0 {
				unlockPtr = &hid
			}
			var srcIntentPtr *int64
			if t.ownerNode > 0 {
				srcIntentPtr = &t.ownerNode
			}
			lead, err := d.InsertExplorationLead(db.ExplorationLeadInput{
				TaskID:          t.taskID,
				AssetID:         assetPtr,
				TargetURL:       a.TargetURL,
				SurfaceCategory: a.SurfaceCategory,
				FindingCategory: a.FindingCategory,
				VulnClass:       a.VulnClass,
				Hypothesis:      a.Hypothesis,
				EVScore:         a.EVScore,
				UnlockHandleID:  unlockPtr,
				SourceIntentID:  srcIntentPtr,
			})
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if t.notify != nil {
				t.notify()
			}
			return jsonResult(map[string]any{
				"lead_id":  lead.ID,
				"ev_score": lead.EVScore,
				"state":    lead.State,
			})
		},
	)
}

func (t *ToolSet) submitIntentHandoff() actool.CoreTool {
	return writeTool(
		"submit_intent_handoff",
		"Submit a compact (<400 tokens) structured handoff card for the current worker intent before finishing. Replaces verbose prose recaps and automatically updates the surface circuit breaker on dead_end/clean outcomes.",
		obj(map[string]any{
			"outcome":          map[string]any{"type": "string", "enum": []string{"breakthrough", "lead_found", "dead_end", "clean", "blocked_egress"}, "description": "final outcome of this intent"},
			"summary_1line":    str("concise one-sentence outcome summary (max 280 chars)"),
			"finding_ids":      map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "optional finding IDs produced"},
			"handle_ids":       map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "optional capability handle IDs registered or used"},
			"lead_ids":         map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "optional exploration lead IDs emitted"},
			"surface_tested":   str("optional URL/host[:port] tested (used for dead_end/clean circuit breaker)"),
			"vulnclass_tested": str("optional canonical weakness class tested"),
			"blocker_kind":     map[string]any{"type": "string", "enum": []string{"dead_key", "waf", "gate_constant", "clean_verified", "zero_signal"}, "description": "optional blocker reason when outcome is dead_end or clean"},
			"blocker_detail":   str("optional concise proof or blocker reason"),
		}, "outcome", "summary_1line"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.ts == nil || t.ownerNode <= 0 {
				return actool.Errorf("submit_intent_handoff requires an active worker intent context"), nil
			}
			var a struct {
				Outcome         string            `json:"outcome"`
				Summary1Line    string            `json:"summary_1line"`
				FindingIDs      []json.RawMessage `json:"finding_ids"`
				HandleIDs       []json.RawMessage `json:"handle_ids"`
				LeadIDs         []json.RawMessage `json:"lead_ids"`
				SurfaceTested   string            `json:"surface_tested"`
				VulnClassTested string            `json:"vulnclass_tested"`
				BlockerKind     string            `json:"blocker_kind"`
				BlockerDetail   string            `json:"blocker_detail"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			outcome := strings.ToLower(strings.TrimSpace(a.Outcome))
			switch outcome {
			case "breakthrough", "lead_found", "dead_end", "clean", "blocked_egress":
			default:
				return actool.Errorf("outcome must be one of breakthrough, lead_found, dead_end, clean, blocked_egress"), nil
			}
			sum := strings.Join(strings.Fields(strings.TrimSpace(a.Summary1Line)), " ")
			if sum == "" {
				return actool.Errorf("summary_1line is required"), nil
			}
			if utf8.RuneCountInString(sum) > 280 {
				r := []rune(sum)
				sum = string(r[:280])
			}
			handoff := map[string]any{
				"outcome":       outcome,
				"summary_1line": sum,
				"finding_ids":   pidList(a.FindingIDs),
				"handle_ids":    pidList(a.HandleIDs),
				"lead_ids":      pidList(a.LeadIDs),
			}
			if st := strings.TrimSpace(a.SurfaceTested); st != "" {
				handoff["surface_tested"] = st
			}
			if vc := strings.TrimSpace(a.VulnClassTested); vc != "" {
				handoff["vulnclass_tested"] = db.CanonicalVulnClassOrLower(vc)
			}
			if bk := strings.TrimSpace(a.BlockerKind); bk != "" {
				handoff["blocker_kind"] = db.ValidBlockerKind(bk)
			}
			if bd := strings.TrimSpace(a.BlockerDetail); bd != "" {
				handoff["blocker_detail"] = bd
			}
			if err := t.ts.MergeNodePayload(t.ownerNode, map[string]any{"handoff": handoff}); err != nil {
				return actool.Errorf("persist handoff: " + err.Error()), nil
			}

			var cooledOff bool
			if d := t.pgDB(); d != nil && t.taskID > 0 && (outcome == "dead_end" || outcome == "clean") {
				surface := strings.TrimSpace(a.SurfaceTested)
				if surface == "" && t.as != nil {
					if intentNode, err := t.ts.GetNode(t.ownerNode); err == nil && intentNode != nil {
						if ids := intentAssetIDs(intentNode); len(ids) > 0 {
							if assets, err := t.as.GetByIDs(ids); err == nil {
								for _, as := range assets {
									if as.URL != "" {
										surface = as.URL
										break
									}
									if as.Domain != "" {
										surface = as.Domain
										break
									}
									if as.IP != "" {
										surface = as.IP
										break
									}
								}
							}
						}
					}
				}
				if surface != "" {
					bk := strings.TrimSpace(a.BlockerKind)
					if bk == "" {
						if outcome == "clean" {
							bk = "clean_verified"
						} else {
							bk = "zero_signal"
						}
					}
					if de, derr := d.RecordDeadEndStrike(t.taskID, surface, a.VulnClassTested, bk, fmt.Sprintf("intent #%d", t.ownerNode), a.BlockerDetail); derr == nil && de != nil {
						cooledOff = de.CooledOff
					}
				}
			}

			return jsonResult(map[string]any{
				"recorded":   true,
				"intent_id":  t.ownerNode,
				"outcome":    outcome,
				"cooled_off": cooledOff,
			})
		},
	)
}

func (t *ToolSet) updateFindingIntel() actool.CoreTool {
	return writeTool(
		"update_finding_intel",
		"Persist deep-dive intelligence back onto an existing standalone finding (liveness, quota/permissions, lateral resources, verification command, severity upgrade, and optional reusable capability handle).",
		obj(map[string]any{
			"finding_id":             idp("standalone findings.id (integer)"),
			"liveness":               map[string]any{"type": "string", "enum": []string{"verified_live", "quota_limited", "observed_usable", "revoked"}, "description": "optional verified liveness state"},
			"value_tier":             map[string]any{"type": "string", "enum": []string{"P0", "P1", "P2", "P3"}, "description": "optional assessed impact tier"},
			"severity":               map[string]any{"type": "string", "enum": []string{"critical", "high", "medium", "low"}, "description": "optional upgraded severity"},
			"quota_or_permissions":   str("optional exact quota, accessible models, org/project, or privilege boundary"),
			"billing_tier":           str("optional paid/billing tier observed (e.g. Pay-as-you-go Tier 2, Credits $42.50, Free Tier)"),
			"actual_concurrency":     str("optional measured safe concurrency & rate-limit headers (e.g. 5/5 OK · 240ms (RPM=500))"),
			"actual_request":         str("optional exact HTTP request method, endpoint, and status executed during verification"),
			"related_resources":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "optional related repos, buckets, hosts, or accounts discovered"},
			"verify_cmd":             str("optional deterministic curl/python verification one-liner"),
			"secret_plain":           str("optional confirmed usable credential/token to register as a reusable CapabilityHandle"),
			"handle_kind":            map[string]any{"type": "string", "enum": []string{"api_key", "cookie", "jwt", "sa_json", "ssrf_primitive", "ssh_key", "session", "other"}, "description": "capability handle kind when registering a handle"},
			"target_scope":           str("optional domain/provider/service scope for the capability handle"),
			"supplementary_evidence": str("optional verified command output or PoC proof to append to the finding"),
		}, "finding_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			d := t.pgDB()
			if d == nil {
				return actool.Errorf("update_finding_intel requires a database context"), nil
			}
			var a struct {
				FindingID             json.RawMessage `json:"finding_id"`
				Liveness              string          `json:"liveness"`
				ValueTier             string          `json:"value_tier"`
				Severity              string          `json:"severity"`
				QuotaOrPermissions    string          `json:"quota_or_permissions"`
				BillingTier           string          `json:"billing_tier"`
				ActualConcurrency     string          `json:"actual_concurrency"`
				ActualRequest         string          `json:"actual_request"`
				RelatedResources      []string        `json:"related_resources"`
				VerifyCmd             string          `json:"verify_cmd"`
				SecretPlain           string          `json:"secret_plain"`
				HandleKind            string          `json:"handle_kind"`
				TargetScope           string          `json:"target_scope"`
				SupplementaryEvidence string          `json:"supplementary_evidence"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			fid := pid(a.FindingID)
			if fid <= 0 {
				return actool.Errorf("finding_id must be a positive integer"), nil
			}
			updated, err := d.UpdateFindingIntel(fid, db.FindingIntelPatch{
				Liveness:              a.Liveness,
				ValueTier:             a.ValueTier,
				Severity:              a.Severity,
				QuotaOrPermissions:    a.QuotaOrPermissions,
				BillingTier:           a.BillingTier,
				ActualConcurrency:     a.ActualConcurrency,
				ActualRequest:         a.ActualRequest,
				RelatedResources:      a.RelatedResources,
				VerifyCmd:             a.VerifyCmd,
				SupplementaryEvidence: a.SupplementaryEvidence,
			})
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var handleID int64
			live := strings.ToLower(strings.TrimSpace(a.Liveness))
			if strings.TrimSpace(a.SecretPlain) != "" || live == "verified_live" || live == "quota_limited" {
				var tidPtr *int64
				if t.taskID > 0 {
					tid := t.taskID
					tidPtr = &tid
				} else if updated.TaskID != nil && *updated.TaskID > 0 {
					tid := *updated.TaskID
					tidPtr = &tid
				}
				caps := map[string]any{}
				if q := strings.TrimSpace(a.QuotaOrPermissions); q != "" {
					caps["quota_or_permissions"] = q
				}
				if c := strings.TrimSpace(a.VerifyCmd); c != "" {
					caps["verify_cmd"] = c
				}
				if len(a.RelatedResources) > 0 {
					caps["related_resources"] = a.RelatedResources
				}
				livenessVal := live
				if livenessVal == "" {
					livenessVal = "observed_usable"
				}
				h, herr := d.UpsertCapabilityHandle(db.CapabilityHandleInput{
					TaskID:          tidPtr,
					SourceFindingID: &fid,
					Kind:            a.HandleKind,
					Label:           updated.Name,
					TargetScope:     a.TargetScope,
					SecretPlain:     a.SecretPlain,
					Capabilities:    caps,
					Liveness:        livenessVal,
				})
				if herr == nil && h != nil {
					handleID = h.ID
				}
			}
			if t.onFindingIntelUpdated != nil {
				t.onFindingIntelUpdated(t.taskID, fid)
			}
			if t.notify != nil {
				t.notify()
			}
			return jsonResult(map[string]any{
				"updated":             true,
				"finding_id":          updated.ID,
				"severity":            updated.Severity,
				"value_tier":          updated.ValueTier,
				"verification_status": updated.VerificationStatus,
				"handle_id":           handleID,
			})
		},
	)
}

func extractCandidateURLs(text string) []string {
	matches := probeURLRe.FindAllString(text, 12)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		m = strings.TrimRight(m, `.,;:'")`)
		if m != "" {
			out = append(out, m)
		}
	}
	return out
}

func (t *ToolSet) populatePlannerV3Overview(out map[string]any) {
	d := t.pgDB()
	if d == nil || t.taskID <= 0 {
		return
	}
	if task, err := d.GetTask(t.taskID); err == nil && task != nil {
		out["engagement_mode"] = task.EngagementMode
		if len(task.SeedFindingIDs) > 0 {
			out["seed_finding_ids"] = task.SeedFindingIDs
		}
	}
	if t.as != nil {
		if surf, err := t.as.TaskAttackSurfaceSummary(t.taskID, 10); err == nil && surf != nil {
			out["attack_surface_ranked_summary"] = surf
		}
	}
	if leads, err := d.ListExplorationLeads(t.taskID, "open", 15); err == nil && len(leads) > 0 {
		out["open_leads"] = leads
	}
	if handles, err := d.ListCapabilityHandles(t.taskID, true); err == nil && len(handles) > 0 {
		summaries := make([]map[string]any, 0, len(handles))
		for _, h := range handles {
			summaries = append(summaries, map[string]any{
				"id":                h.ID,
				"kind":              h.Kind,
				"label":             h.Label,
				"target_scope":      h.TargetScope,
				"liveness":          h.Liveness,
				"secret_plain":      h.SecretPlain,
				"secret_masked":     h.SecretMasked,
				"capabilities":      h.Capabilities,
				"source_finding_id": h.SourceFindingID,
			})
		}
		out["capability_handles"] = summaries
	}
	if des, err := d.ListDeadEnds(t.taskID, true, 20); err == nil && len(des) > 0 {
		out["cooled_off_dead_ends"] = des
	}
}

// filterVisibleRecommendedSkills keeps only recommended skills that are enabled
// for the worker agent. Without a DB/agent context it passes the list through
// (unit tests and offline builders); when an agent is present, an unavailable
// recommendation is dropped rather than shown to the model.
func (t *ToolSet) filterVisibleRecommendedSkills(d *db.DB, skills []string) []string {
	if d == nil || len(skills) == 0 {
		return skills
	}
	a, err := d.GetAgentByKey("worker")
	if err != nil || a == nil {
		return skills
	}
	names, err := d.AgentSkillNames(a.ID)
	if err != nil {
		return skills
	}
	visible := make(map[string]bool, len(names))
	for _, n := range names {
		visible[n] = true
	}
	out := make([]string, 0, len(skills))
	for _, s := range skills {
		if visible[s] {
			out = append(out, s)
		}
	}
	return out
}

// renderFocusedWorkerMissionPacket builds the V3 slim mission packet for a worker,
// replacing the legacy global graph dump + "Digressing is good" prompt.
func (t *ToolSet) renderFocusedWorkerMissionPacket(ctx context.Context, intent *db.Node, env dataEnvelope) string {
	var b strings.Builder
	b.WriteString(env.intro())
	b.WriteString("\n\n[Focused Mission Packet (V3 Contract)]:\n")
	b.WriteString("Execute ONLY your assigned intent contract below. Do NOT digress onto unrelated targets or broad coverage sweeps.\n")
	b.WriteString("- If you discover a valuable out-of-scope clue or pivot opportunity, call emit_lead once and return to your current target.\n")
	b.WriteString("- Only report confirmed weaknesses via report_finding using one of the 23 canonical vulnclass keys (never report negative checks or process notes as findings).\n")
	b.WriteString("- Before finishing, call submit_intent_handoff with a concise 1-line structured outcome card.")

	var intentPayload map[string]any
	var intentAssetIDList []int64
	if intent != nil && len(intent.Payload) > 0 {
		_ = json.Unmarshal(intent.Payload, &intentPayload)
		intentAssetIDList = intentAssetIDs(intent)
	}

	contract := map[string]any{}
	if intentPayload != nil {
		for _, k := range []string{"hypothesis", "vulnclass", "stop_condition", "playbook", "source_finding_id"} {
			if v, ok := intentPayload[k]; ok && v != nil && v != "" {
				contract[k] = v
			}
		}
	}
	d := t.pgDB()
	if d != nil && t.taskID > 0 {
		if tk, err := d.GetTask(t.taskID); err == nil && tk != nil {
			contract["engagement_mode"] = tk.EngagementMode
		}
	}
	if len(contract) > 0 {
		raw, _ := json.Marshal(contract)
		b.WriteString("\n\n[Mission Contract]:\n")
		b.Write(raw)
	}

	seenHandles := map[int64]bool{}
	// Finding capsule (mounted during deepen mode / single-finding deep dive).
	if intentPayload != nil {
		if capObj, ok := intentPayload["finding_capsule"]; ok && capObj != nil {
			if capMap, ok := capObj.(map[string]any); ok {
				if hs, ok := capMap["capability_handles"].([]any); ok {
					for _, rawH := range hs {
						if hm, ok := rawH.(map[string]any); ok {
							if idFloat, ok := hm["id"].(float64); ok && idFloat > 0 {
								seenHandles[int64(idFloat)] = true
							}
						}
					}
				}
			}
			if capBytes, err := json.Marshal(capObj); err == nil {
				b.WriteString("\n\n[Deep-Dive Finding Context Capsule (read and verify/extend via update_finding_intel)]:\n")
				b.WriteString(env.wrap("finding_capsule", string(capBytes)))
			}
		}
	}

	// Resolve target hosts & triage categories for local filtering + skill routing.
	var targetHosts []string
	var triageCats []string
	if t.as != nil && len(intentAssetIDList) > 0 {
		if assets, err := t.as.GetByIDs(intentAssetIDList); err == nil {
			_ = t.as.PopulateAssetTriage(assets)
			for _, a := range assets {
				if a.URL != "" {
					targetHosts = append(targetHosts, a.URL)
				}
				if a.Domain != "" {
					targetHosts = append(targetHosts, a.Domain)
				}
				if a.IP != "" {
					targetHosts = append(targetHosts, a.IP)
				}
				cat := a.TriageCategory
				if cat == "" {
					cat, _, _ = db.ClassifyAssetSurface(a)
				}
				if cat != "" {
					triageCats = append(triageCats, cat)
				}
			}
		}
	}
	if sum, _ := intentPayload["summary"].(string); sum != "" {
		targetHosts = append(targetHosts, extractCandidateURLs(sum)...)
	}

	// Mounted CapabilityHandles: explicit handle_ids + live task handles matching scope.
	if d != nil {
		var explicitHandleIDs []int64
		if rawIDs, ok := intentPayload["handle_ids"].([]any); ok {
			for _, v := range rawIDs {
				if fv, ok := v.(float64); ok && fv > 0 {
					explicitHandleIDs = append(explicitHandleIDs, int64(fv))
				}
			}
		}
		var mounted []*db.CapabilityHandle
		if len(explicitHandleIDs) > 0 {
			if hs, err := d.GetCapabilityHandlesByIDs(explicitHandleIDs); err == nil {
				for _, h := range hs {
					seenHandles[h.ID] = true
					mounted = append(mounted, h)
				}
			}
		}
		if t.taskID > 0 {
			if hs, err := d.ListCapabilityHandles(t.taskID, true); err == nil {
				for _, h := range hs {
					if seenHandles[h.ID] || (h.Liveness != "verified_live" && h.Liveness != "quota_limited" && h.Liveness != "observed_usable") {
						continue
					}
					if len(mounted) >= 6 {
						break
					}
					seenHandles[h.ID] = true
					mounted = append(mounted, h)
				}
			}
		}
		if len(mounted) > 0 {
			hList := make([]map[string]any, 0, len(mounted))
			for _, h := range mounted {
				hList = append(hList, map[string]any{
					"id":                h.ID,
					"kind":              h.Kind,
					"label":             h.Label,
					"target_scope":      h.TargetScope,
					"liveness":          h.Liveness,
					"secret_plain":      h.SecretPlain,
					"capabilities":      h.Capabilities,
					"source_finding_id": h.SourceFindingID,
				})
			}
			if raw, err := json.Marshal(hList); err == nil {
				b.WriteString("\n\n[Mounted Capability Handles (usable credentials/primitives)]:\n")
				b.WriteString(env.wrap("capability_handles", string(raw)))
			}
		}

		// Target-local cooled-off DeadEnds.
		if t.taskID > 0 && len(targetHosts) > 0 {
			candKeys := db.SurfaceKeysForCandidates(targetHosts)
			candSet := map[string]bool{}
			for _, ck := range candKeys {
				candSet[ck] = true
			}
			if des, err := d.ListDeadEnds(t.taskID, true, 30); err == nil && len(des) > 0 {
				var localDE []*db.DeadEnd
				for _, de := range des {
					if candSet[de.SurfaceKey] {
						localDE = append(localDE, de)
					}
				}
				if len(localDE) > 0 {
					if raw, err := json.Marshal(localDE); err == nil {
						b.WriteString("\n\n[Target-Local Dead Ends (already cooled off — do NOT repeat unless testing with a new unlock handle)]:\n")
						b.WriteString(env.wrap("local_dead_ends", string(raw)))
					}
				}
			}
		}
	}

	// Target-local existing findings (dedup awareness without dumping global graph).
	var localFindings []map[string]any
	if d != nil && t.taskID > 0 {
		if fRows, ferr := d.ListFindingsFiltered(db.FindingFilter{TaskID: strconv.FormatInt(t.taskID, 10)}, 30); ferr == nil && len(fRows) > 0 {
			assetSet := map[int64]bool{}
			for _, id := range intentAssetIDList {
				assetSet[id] = true
			}
			for _, fr := range fRows {
				match := len(assetSet) == 0
				if !match && len(fr.AssetIDs) > 0 {
					for _, aid := range fr.AssetIDs {
						if assetSet[aid] {
							match = true
							break
						}
					}
				}
				if match {
					fm := map[string]any{
						"finding_id":       fr.ID,
						"finding_category": fr.FindingCategory,
						"vulnclass":        fr.VulnClass,
						"severity":         fr.Severity,
						"name":             fr.Name,
						"summary":          fr.Summary,
					}
					if fr.FunnelVerdict != "" {
						fm["funnel_verdict"] = fr.FunnelVerdict
					}
					if fr.ValueTier != "" {
						fm["value_tier"] = fr.ValueTier
					}
					if fr.VerificationStatus != "" {
						fm["verification_status"] = fr.VerificationStatus
					}
					localFindings = append(localFindings, fm)
					if len(localFindings) >= 8 {
						break
					}
				}
			}
		}
	} else if t.ts != nil {
		if vulnNodes, err := t.ts.ListByKind(db.KindFinding, 8); err == nil && len(vulnNodes) > 0 {
			for _, fn := range vulnNodes {
				var fp map[string]any
				_ = json.Unmarshal(fn.Payload, &fp)
				localFindings = append(localFindings, map[string]any{
					"node_id":   fn.ID,
					"vulnclass": fp["vulnclass"],
					"severity":  fp["severity"],
					"summary":   fp["summary"],
				})
			}
		}
	}
	if len(localFindings) > 0 {
		if raw, err := json.Marshal(localFindings); err == nil {
			b.WriteString("\n\n[Existing Target Findings (do not re-report duplicates)]:\n")
			b.WriteString(env.wrap("local_findings", string(raw)))
		}
	}

	// Domain skill routing hint — filtered to skills the worker can actually
	// invoke, so the prompt never advertises an invisible skill.
	vc, _ := contract["vulnclass"].(string)
	skills := db.RecommendedSkillsForContext(triageCats, "", vc)
	skills = t.filterVisibleRecommendedSkills(d, skills)
	if len(skills) > 0 {
		b.WriteString("\n\n[Recommended Domain Skills — load via Skill FIRST if applicable]: " + strings.Join(skills, ", "))
		b.WriteString("\nIf a listed skill matches this intent, call the Skill tool for it before running further probes (e.g. `Skill {\"name\": \"" + skills[0] + "\"}`).")
	}

	// Preserve task credentials visibility if configured.
	if creds := t.taskCredentialOverview(); creds != nil {
		if raw, err := json.Marshal(creds); err == nil {
			b.WriteString("\n\n[Task Credentials]:\n")
			b.WriteString(env.wrap("task_credentials", string(raw)))
		}
	}

	_ = ctx
	return b.String()
}

func plannerModeDirective(mode string, seedFindingIDs []int64) string {
	switch db.NormalizeEngagementMode(mode) {
	case db.ModeDeepen:
		var ids []string
		for _, id := range seedFindingIDs {
			ids = append(ids, strconv.FormatInt(id, 10))
		}
		return "\n\n[Engagement Mode = DEEPEN (Single-Finding Deep Exploitation)]:\n" +
			"- Seed finding IDs: [" + strings.Join(ids, ", ") + "]. Spend 100% of intents driving these exact findings through the 4 tactical stages: (1) boundary/quota/config mapping, (2) privilege escalation, DB/config read-through, interactive PTY shell (`shell_open`), or business-logic chaining, (3) cross-surface lateral discovery & sibling credential reuse, (4) deterministic PoC & traffic crystallization.\n" +
			"- Instruct workers to apply the matching skill (`deep-penetration`, `post-exploit-getshell`, `lateral-movement`, `business-logic-exploit`), mount `capability_handles` via `handle_ids` on `add_intent`, persist harvested secrets via `save_task_credential` + `emit_lead`, and write back via `update_finding_intel` + chained `report_finding`."
	case db.ModeAudit:
		return "\n\n[Engagement Mode = AUDIT (Attack-Surface Tiered Coverage)]:\n" +
			"- Drive entry points systematically from P0 -> P1 -> P2 -> P3 using attack_surface_ranked_summary and list_untested_assets (already ranked by triage_score DESC).\n" +
			"- Maintain clean canonical record_coverage entries using the 24 built-in risk_area keys."
	default:
		return "\n\n[Engagement Mode = HUNT (Goal & Expected-Value Driven)]:\n" +
			"- Rank every candidate intent by Expected Value EV = (GoalFit * SurfaceScore * NewSignal) / TurnCost. Prioritize open_leads (ev_score DESC) and P0/P1 entries from attack_surface_ranked_summary (ai_llm, admin_control, data_storage, identity_auth) BEFORE low-score static/edge domains.\n" +
			"- Do NOT require 5-part route_discovery wordlist exhaustion before closing trophy/credential/RCE goals. Once a verified finding or capability_handle satisfies the task goal, call prove_goal immediately and stop.\n" +
			"- Always pass structured fields on add_intent (vulnclass, hypothesis, stop_condition, and lead_id / handle_ids when applicable). Never re-dispatch onto cooled_off_dead_ends without an unlock handle."
	}
}
