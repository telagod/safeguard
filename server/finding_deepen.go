package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/verifier"
)

type deepenPlaybookSpec struct {
	Key           string
	Title         string
	GoalHint      string
	StopCondition string
	Steps         []string
}

var deepenPlaybooks = map[string]deepenPlaybookSpec{
	"boundary": {
		Key:           "boundary",
		Title:         "Boundary, Config & Permission Mapping",
		GoalHint:      "Map exact permission boundaries, accessible endpoints/roles, runtime configs/DBs, quota/rate limits, and read-vs-write capabilities.",
		StopCondition: "Stop once capability boundaries (models/roles/endpoints/DB schemas/quotas) are empirically confirmed and recorded via update_finding_intel.",
		Steps: []string{
			"Load deep-penetration skill if applicable; verify current liveness and enumerate accessible scopes, roles, models, config keys, or DB schemas using read-only checks.",
			"Establish whether admin, cross-tenant, write, billing, or bounded sample data read operations succeed without destructive side effects.",
			"Call update_finding_intel with verified liveness, quota_or_permissions, verify_cmd, and secret_plain (and persist harvested secrets via save_task_credential).",
		},
	},
	"escalate": {
		Key:           "escalate",
		Title:         "Deep Post-Exploit, Priv-Esc & Impact Maximization",
		GoalHint:      "Chain or escalate the weakness into higher privilege, interactive shell/getshell, DB/config secret dump, container/K8s/IAM escalation, or BOLA/BFLA admin takeover.",
		StopCondition: "Stop after confirming highest-achievable safe proof of escalation (exact UID/role/sample denominator) or ruling out escalation paths deterministically.",
		Steps: []string{
			"Inspect the finding capsule and bound HTTP traffic to extract session tokens, parameters, or internal host references; load post-exploit-getshell / deep-penetration / business-logic-exploit as matched.",
			"Stabilize PTY shell via shell_open/shell_send where RCE/SSH applies, triage container/host/K8s/IAM priv-esc read-only, or test BOLA/BFLA/JWT/TOCTOU chaining across vertical & horizontal boundaries.",
			"Record confirmed escalation findings via report_finding, save newly extracted credentials via save_task_credential, and upgrade the seed finding severity/value_tier via update_finding_intel.",
		},
	},
	"lateral": {
		Key:           "lateral",
		Title:         "Cross-Surface Lateral Pivot & Blast Radius",
		GoalHint:      "Identify sibling hosts, SANs, subdomains, Kubernetes/Docker/CI/registry services, or APIs where the confirmed credential or vulnerability applies.",
		StopCondition: "Stop once sibling targets sharing this credential/vulnerability are enumerated, tested with low noise, and emitted via emit_lead + update_finding_intel.",
		Steps: []string{
			"Load lateral-movement skill; inspect issuer, TLS SANs, project/org IDs, configs, domains, cookies, or internal endpoints inside the finding capsule.",
			"Conduct targeted low-noise checks against sibling subdomains, ports, cloud APIs, or internal services using the mounted capability_handle.",
			"Store related_resources on update_finding_intel, persist reusable credentials via save_task_credential, and emit_lead for newly unlocked sibling surfaces.",
		},
	},
	"crystallize": {
		Key:           "crystallize",
		Title:         "Deterministic PoC & Evidence Crystallization",
		GoalHint:      "Build a minimal deterministic curl/python/PTY reproduction command, measure impact denominator, and bind verifiable HTTP proof traffic.",
		StopCondition: "Stop as soon as a clean, deterministic reproduction command + measured impact + POE traffic + update_finding_intel record are stored.",
		Steps: []string{
			"Re-execute the vulnerability with a minimal single-request curl or python snippet routed through the proxy (or minimal shell verification).",
			"Confirm the live response and exact impact denominator without placeholder output.",
			"Bind proof traffic if needed and persist verify_cmd + liveness + supplementary_evidence via update_finding_intel.",
		},
	},
}

func normalizeDeepenPlaybook(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "boundary", "escalate", "lateral", "crystallize":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func DeepenPlaybookDescription(playbook string, finding *db.DBFinding) string {
	pbKey := normalizeDeepenPlaybook(playbook)
	if pbKey == "" {
		return ""
	}
	spec := deepenPlaybooks[pbKey]
	target := fmt.Sprintf("finding #%d", finding.ID)
	if finding != nil {
		label := strings.TrimSpace(finding.Name)
		if label == "" {
			label = finding.VulnClass
		}
		if label != "" {
			target = fmt.Sprintf("finding #%d (%s / %s)", finding.ID, finding.VulnClass, label)
		}
	}
	return fmt.Sprintf("[%s] %s — %s", spec.Key, target, spec.GoalHint)
}

func mapGate1SecretKind(secretKind string) string {
	k := strings.ToLower(strings.TrimSpace(secretKind))
	switch {
	case strings.Contains(k, "service_account"), strings.Contains(k, "gcp_iam"):
		return "sa_json"
	case strings.Contains(k, "private_key"), strings.Contains(k, "ssh"):
		return "ssh_key"
	case strings.Contains(k, "jwt"):
		return "jwt"
	case strings.Contains(k, "cookie"):
		return "cookie"
	default:
		return "api_key"
	}
}

func handleLivenessFromFinding(f *db.DBFinding) string {
	if f == nil {
		return "unverified"
	}
	if metaL, _ := f.IntelMeta["liveness"].(string); strings.TrimSpace(metaL) != "" {
		return db.ValidCapabilityLiveness(metaL)
	}
	switch strings.ToLower(strings.TrimSpace(f.FunnelVerdict)) {
	case "confirmed":
		return "verified_live"
	case "rejected":
		return "revoked"
	}
	if strings.EqualFold(strings.TrimSpace(f.VerificationStatus), "verified") {
		return "observed_usable"
	}
	return "unverified"
}

func truncCapsuleRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// BuildFindingContextCapsule assembles a focused, self-contained intelligence packet
// around a single finding (including assets, bounded POE HTTP samples, latest verification run,
// reusable CapabilityHandles, and deep-dive playbook instructions) so any Worker can dive deep
// into that weakness regardless of whether the origin task is live, archived, or deleted.
func (s *Server) BuildFindingContextCapsule(ctx context.Context, findingID int64, playbook, customInstruction string) (map[string]any, *db.DBFinding, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, nil, fmt.Errorf("database unavailable")
	}
	finding, err := s.m.pg.GetFinding(findingID)
	if err != nil {
		return nil, nil, err
	}
	if finding == nil {
		return nil, nil, db.ErrFindingNotFound
	}

	var assetsOut []map[string]any
	if len(finding.AssetIDs) > 0 && s.m.Assets() != nil {
		if assets, aerr := s.m.Assets().GetByIDs(finding.AssetIDs); aerr == nil {
			for _, a := range assets {
				item := map[string]any{
					"id":              a.ID,
					"type":            a.Type,
					"triage_category": a.TriageCategory,
					"triage_score":    a.TriageScore,
				}
				if a.URL != "" {
					item["url"] = a.URL
				}
				if a.Domain != "" {
					item["domain"] = a.Domain
				}
				if a.IP != "" {
					item["ip"] = a.IP
				}
				if a.Port != nil && *a.Port > 0 {
					item["port"] = *a.Port
				}
				if a.StatusCode != nil {
					item["status_code"] = *a.StatusCode
				}
				if len(a.Technologies) > 0 {
					item["technologies"] = a.Technologies
				}
				assetsOut = append(assetsOut, item)
			}
		}
	}

	var trafficSamples []map[string]any
	if ft, ferr := s.m.pg.GetFindingTraffic(ctx, findingID); ferr == nil && ft != nil {
		for i, b := range ft.Bindings {
			if i >= 3 {
				break
			}
			trafficSamples = append(trafficSamples, map[string]any{
				"snapshot_id": b.SnapshotID,
				"role":        b.Role,
				"method":      b.Snapshot.Method,
				"url":         b.Snapshot.URL,
				"status":      b.Snapshot.Status,
				"req_head":    truncCapsuleRunes(b.Snapshot.ReqHead, 700),
				"resp_head":   truncCapsuleRunes(b.Snapshot.RespHead, 700),
			})
		}
	}

	var latestVerification map[string]any
	if runs, rerr := s.m.pg.ListVerificationRuns(0, findingID, "", 1); rerr == nil && len(runs) > 0 {
		r := runs[0]
		latestVerification = map[string]any{
			"id":           r.ID,
			"verifier_key": r.VerifierKey,
			"gate_stage":   r.GateStage,
			"verdict":      r.Verdict,
			"liveness":     r.Liveness,
			"value_tier":   r.ValueTier,
			"reason":       r.Reason,
			"metadata":     r.Metadata,
		}
	}

	handles, _ := s.m.pg.ListCapabilityHandlesByFinding(findingID)
	targetURL := s.resolveFindingTargetURL(finding)
	var taskID int64
	if finding.TaskID != nil {
		taskID = *finding.TaskID
	}
	var firstAssetID int64
	if len(finding.AssetIDs) > 0 {
		firstAssetID = finding.AssetIDs[0]
	}
	dec := verifier.EvaluateGate1(finding.ID, taskID, firstAssetID, finding.VulnClass, finding.Name, finding.Summary, finding.Evidence, targetURL)
	if len(handles) == 0 && dec.Pass && strings.TrimSpace(dec.Context.Secret) != "" &&
		!strings.EqualFold(strings.TrimSpace(finding.Qualification), db.QualificationSealed) &&
		!strings.EqualFold(strings.TrimSpace(finding.Status), db.FindingSealed) {
		var tidPtr *int64
		if taskID > 0 {
			var alive int
			if qerr := s.m.pg.QueryRow(`SELECT count(*) FROM tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&alive); qerr == nil && alive > 0 {
				tid := taskID
				tidPtr = &tid
			}
		}
		caps := map[string]any{"secret_kind": dec.Context.SecretKind}
		if latestVerification != nil {
			if m, ok := latestVerification["metadata"].(map[string]any); ok && len(m) > 0 {
				caps["verification_metadata"] = m
			}
		}
		if upserted, uerr := s.m.pg.UpsertCapabilityHandle(db.CapabilityHandleInput{
			TaskID:          tidPtr,
			SourceFindingID: &finding.ID,
			Kind:            mapGate1SecretKind(dec.Context.SecretKind),
			Label:           firstNonEmptyStr(finding.Name, finding.VulnClass, fmt.Sprintf("finding #%d secret", finding.ID)),
			TargetScope:     firstNonEmptyStr(targetURL, dec.Context.BaseURL, dec.Context.TargetHost),
			SecretPlain:     dec.Context.Secret,
			Capabilities:    caps,
			Liveness:        handleLivenessFromFinding(finding),
		}); uerr == nil && upserted != nil {
			handles = []*db.CapabilityHandle{upserted}
		}
	}

	handleSummaries := make([]map[string]any, 0, len(handles))
	for _, h := range handles {
		handleSummaries = append(handleSummaries, map[string]any{
			"id":            h.ID,
			"kind":          h.Kind,
			"label":         h.Label,
			"target_scope":  h.TargetScope,
			"liveness":      h.Liveness,
			"secret_plain":  h.SecretPlain,
			"secret_masked": h.SecretMasked,
			"capabilities":  h.Capabilities,
		})
	}

	fCat := strings.TrimSpace(finding.FindingCategory)
	if fCat == "" {
		fCat = db.DeriveFindingCategory(finding.VulnClass, finding.Name, finding.Summary)
	}
	capsule := map[string]any{
		"finding_id":           finding.ID,
		"vulnclass":            finding.VulnClass,
		"finding_category":     fCat,
		"name":                 finding.Name,
		"severity":             finding.Severity,
		"value_tier":           finding.ValueTier,
		"verification_status":  finding.VerificationStatus,
		"funnel_verdict":       finding.FunnelVerdict,
		"qualification":        finding.Qualification,
		"qualification_reason": finding.QualificationReason,
		"occurrence_count":     finding.OccurrenceCount,
		"sources":              finding.Sources,
		"summary":              truncCapsuleRunes(finding.Summary, 1600),
		"evidence":             truncCapsuleRunes(finding.Evidence, 4000),
	}
	if targetURL != "" {
		capsule["target_url"] = targetURL
	}
	if len(assetsOut) > 0 {
		capsule["assets"] = assetsOut
	}
	if len(trafficSamples) > 0 {
		capsule["traffic_samples"] = trafficSamples
	}
	if latestVerification != nil {
		capsule["latest_verification"] = latestVerification
	}
	if len(handleSummaries) > 0 {
		capsule["capability_handles"] = handleSummaries
	}
	// Loot/briefing keys aggregated under this finding — gives any linked chat
	// or deep dive the full key picture (stage, liveness, tier, proof), not
	// just the focused key the operator happened to click.
	var lootKeys []map[string]any
	if resp, lerr := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{FindingID: finding.ID, Stage: "all"}); lerr == nil && resp != nil {
		s.overlayLootQueueState(resp.Items)
		lootKeys = make([]map[string]any, 0, len(resp.Items))
		const maxVerboseLootKeys = 3
		for i := range resp.Items {
			entry := lootFunnelItemSummary(&resp.Items[i], true)
			// When a finding holds many keys, keep bulky response/cmd/plain fields only
			// on the first few entries; remaining keys stay compact and can be read via list_loot.
			if len(resp.Items) > 5 && i >= maxVerboseLootKeys {
				delete(entry, "actual_response")
				delete(entry, "verify_cmd")
			}
			lootKeys = append(lootKeys, entry)
		}
		if len(lootKeys) > 0 {
			capsule["loot_keys"] = lootKeys
		}
	}
	// Deduplicate intel_meta["key_verifications"] once structured loot_keys already
	// surfaces per-key verification state cleanly.
	if len(finding.IntelMeta) > 0 {
		if len(lootKeys) > 0 {
			metaCopy := make(map[string]any, len(finding.IntelMeta))
			for k, v := range finding.IntelMeta {
				if k == "key_verifications" {
					continue
				}
				metaCopy[k] = v
			}
			if len(metaCopy) > 0 {
				capsule["intel_meta"] = metaCopy
			}
		} else {
			capsule["intel_meta"] = finding.IntelMeta
		}
	}
	if pbKey := normalizeDeepenPlaybook(playbook); pbKey != "" {
		spec := deepenPlaybooks[pbKey]
		capsule["playbook"] = spec.Key
		capsule["playbook_title"] = spec.Title
		capsule["playbook_steps"] = spec.Steps
		capsule["stop_condition"] = spec.StopCondition
	}
	if strings.TrimSpace(customInstruction) != "" {
		capsule["operator_instruction"] = strings.TrimSpace(customInstruction)
	}
	return capsule, finding, nil
}

// launchStandaloneDeepenTask spawns a dedicated engagement_mode="deepen" task seeded with
// a single finding's full ContextCapsule and priority-10 worker intent, completely independent
// of whether the originating task or graph node is still alive.
func (s *Server) launchStandaloneDeepenTask(ctx context.Context, finding *db.DBFinding, playbook, description string, capsule map[string]any) (*Task, int64, string, bool, error) {
	if s == nil || s.m == nil || s.m.pg == nil || finding == nil {
		return nil, 0, "", false, fmt.Errorf("server unavailable")
	}

	pbKey := normalizeDeepenPlaybook(playbook)
	if pbKey == "" {
		pbKey = "escalate"
	}
	spec := deepenPlaybooks[pbKey]

	var catID *int64
	if cats, err := s.m.pg.EnsureBuiltinTaskCategories(); err == nil {
		for _, c := range cats {
			if c.Name == "单漏洞专项纵深利用" {
				id := c.ID
				catID = &id
				break
			}
		}
	}

	var sourceTaskIDs []int64
	var companyIDs []int64
	companySeen := map[int64]bool{}
	if finding.TaskID != nil && *finding.TaskID > 0 {
		var alive int
		if err := s.m.pg.QueryRow(`SELECT count(*) FROM tasks WHERE id=$1 AND deleted_at IS NULL`, *finding.TaskID).Scan(&alive); err == nil && alive > 0 {
			sourceTaskIDs = append(sourceTaskIDs, *finding.TaskID)
		}
		if orig, ok := s.m.Task(i64s(*finding.TaskID)); ok && orig != nil {
			for _, cid := range orig.lifecycleSnapshot().CompanyIDs {
				if cid > 0 && !companySeen[cid] {
					companySeen[cid] = true
					companyIDs = append(companyIDs, cid)
				}
			}
		}
	}
	var assets []*db.Asset
	if len(finding.AssetIDs) > 0 && s.m.Assets() != nil {
		assets, _ = s.m.Assets().GetByIDs(finding.AssetIDs)
		for _, a := range assets {
			if a.CompanyID != nil && *a.CompanyID > 0 && !companySeen[*a.CompanyID] {
				companySeen[*a.CompanyID] = true
				companyIDs = append(companyIDs, *a.CompanyID)
			}
		}
	}

	label := firstNonEmptyStr(finding.Name, finding.VulnClass, fmt.Sprintf("Finding #%d", finding.ID))
	taskName := fmt.Sprintf("[深挖 #%d] %s", finding.ID, truncCapsuleRunes(label, 60))
	taskDesc := fmt.Sprintf("Targeted single-finding deep dive on finding #%d (%s / %s).\nInstruction: %s", finding.ID, firstNonEmptyStr(finding.VulnClass, "weakness"), pbKey, description)
	taskGoal := fmt.Sprintf("Deeply verify and maximize impact of finding #%d (%s) using playbook %q. %s Update intelligence via update_finding_intel, record new breakthroughs via report_finding/emit_lead, then stop.",
		finding.ID, firstNonEmptyStr(finding.VulnClass, "weakness"), pbKey, spec.GoalHint)

	newTask, err := s.m.CreateTaskWithOptions(taskDesc, taskGoal, db.TaskCreateOptions{
		Name:                taskName,
		CategoryID:          catID,
		SourceTaskIDs:       sourceTaskIDs,
		CompanyIDs:          companyIDs,
		CompanyScopeByAgent: true,
		EngagementMode:      db.ModeDeepen,
		SeedFindingIDs:      []int64{finding.ID},
	})
	if err != nil {
		return nil, 0, "", false, err
	}
	newTaskID, _ := strconv.ParseInt(newTask.ID, 10, 64)

	rollback := func(cause error) (*Task, int64, string, bool, error) {
		if _, delErr := s.m.DeleteTask(newTask.ID, DeleteTaskOptions{DeleteFiles: true}); delErr != nil {
			cause = fmt.Errorf("%w (cleanup task %s failed: %v)", cause, newTask.ID, delErr)
		}
		return nil, 0, "", false, cause
	}

	if len(finding.AssetIDs) > 0 && s.m.Assets() != nil {
		_, _ = s.m.Assets().AttachAssetsToTask(newTaskID, finding.AssetIDs, fmt.Sprintf("deep-dive seed finding #%d", finding.ID))
	}

	// Derived URLs and asset associations are not operator grants. Do not
	// promote data in a finding into network access for this separate task.

	// Collect reusable handles bound to the finding and attach them to the standalone intent.
	handles, _ := s.m.pg.ListCapabilityHandlesByFinding(finding.ID)
	handleIDs := make([]int64, 0, len(handles))
	for _, h := range handles {
		handleIDs = append(handleIDs, h.ID)
	}

	originFact, _ := newTask.Store.OriginFactID()
	goalID, gerr := newTask.Store.AddNode(db.KindGoal, map[string]any{
		"text":      taskGoal,
		"vulnclass": db.CanonicalVulnClassOrLower(finding.VulnClass),
	}, 0, "open", "system", nil)
	if gerr != nil {
		return rollback(gerr)
	}
	if originFact > 0 {
		_ = newTask.Store.Link(originFact, db.RelSpawns, goalID)
	}

	intentPayload := map[string]any{
		"summary":           description,
		"vulnclass":         db.CanonicalVulnClassOrLower(finding.VulnClass),
		"playbook":          pbKey,
		"hypothesis":        firstNonEmptyStr(description, spec.GoalHint),
		"stop_condition":    spec.StopCondition,
		"source_finding_id": finding.ID,
		"finding_capsule":   capsule,
	}
	if len(handleIDs) > 0 {
		intentPayload["handle_ids"] = handleIDs
	}
	intentID, ierr := newTask.Store.AddIntent(intentPayload, 10, finding.AssetIDs, "human")
	if ierr != nil {
		return rollback(ierr)
	}
	if originFact > 0 {
		_ = newTask.Store.Link(originFact, db.RelDerivedFrom, intentID)
	}
	audit := db.Activity{
		Worker:  "system",
		Kind:    "text",
		Summary: fmt.Sprintf("launched standalone deep-dive task #%s (playbook=%s) for finding #%d", newTask.ID, pbKey, finding.ID),
		Detail:  description,
	}

	queued, err := s.admitTask(newTask, "resume")
	if err != nil {
		return rollback(err)
	}
	s.engine.emitActivity(newTask, audit)
	s.engine.touch(newTask.ID)

	state := "open"
	if current, serr := newTask.Store.GetNode(intentID); serr == nil && current != nil {
		state = current.State
	}
	return newTask, intentID, state, queued, nil
}

// onFindingIntelUpdated reacts to update_finding_intel writes from workers/mainagent:
// wakes the owning task planner and schedules an incremental briefing sync for P0/P1 findings.
func (s *Server) onFindingIntelUpdated(taskID, findingID int64) {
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
	if effTaskID > 0 {
		if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
			t.Notify()
		}
		if strings.EqualFold(f.ValueTier, "P0") || strings.EqualFold(f.ValueTier, "P1") {
			s.scheduleAutoBriefingSync(effTaskID)
		}
	}
}

// scheduleAutoBriefingSync coalesces high-value finding updates over a 15-second debounce
// before refreshing the task's living action report.
func (s *Server) scheduleAutoBriefingSync(taskID int64) {
	if s == nil || s.m == nil || s.m.pg == nil || taskID <= 0 {
		return
	}
	s.briefingSyncMu.Lock()
	if s.briefingSyncPending == nil {
		s.briefingSyncPending = make(map[int64]bool)
	}
	if s.briefingSyncPending[taskID] {
		s.briefingSyncMu.Unlock()
		return
	}
	s.briefingSyncPending[taskID] = true
	s.briefingSyncMu.Unlock()

	go func() {
		ctx := s.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		s.briefingSyncMu.Lock()
		delete(s.briefingSyncPending, taskID)
		s.briefingSyncMu.Unlock()

		syncCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if _, err := s.refreshBriefingLocally(syncCtx, taskID); err != nil {
			log.Printf("[briefing-sync] task=%d auto-sync warning: %v", taskID, err)
		}
	}()
}

// Automatic refresh is local. A previous one-shot report request cannot
// authorize future transfers or a provider selected later.
func (s *Server) refreshBriefingLocally(ctx context.Context, taskID int64) (*db.ActionReport, error) {
	if taskID <= 0 {
		return nil, db.ErrBriefingScope
	}
	return s.buildAndSaveLivingBriefing(ctx, s.m.pg, taskID, 0, nil, "", "bug_bounty", s.m.EffectiveReportLanguage(), false)
}

// onHighValueAssetsDiscovered converts newly discovered or triaged P0/P1 assets (triage_score >= 78)
// into structured EV-scored exploration_leads and wakes active matching tasks' planners.
func (s *Server) onHighValueAssetsDiscovered(taskID, companyID int64, assetIDs []int64) {
	if s == nil || s.m == nil || s.m.pg == nil || s.m.Assets() == nil {
		return
	}
	var candidates []*db.Asset
	if len(assetIDs) > 0 {
		assets, err := s.m.Assets().GetByIDs(assetIDs)
		if err != nil || len(assets) == 0 {
			return
		}
		for _, a := range assets {
			if a.TriageScore >= 78 && a.TriageStatus != "done" && a.TriageStatus != "ignored" {
				candidates = append(candidates, a)
			}
		}
	} else if companyID > 0 {
		assets, _, err := s.m.pg.QueryAssetsBySurface(db.SurfaceAssetFilter{
			CompanyID:    companyID,
			TriageStatus: "unprocessed",
			Priority:     "high",
			Limit:        25,
		})
		if err != nil {
			return
		}
		for _, a := range assets {
			if a.TriageScore >= 78 {
				candidates = append(candidates, a)
			}
		}
	}
	if len(candidates) == 0 {
		return
	}

	var targets []*Task
	if taskID > 0 {
		if t, ok := s.m.Task(i64s(taskID)); ok && t != nil && !isTerminalStatus(s.resolvedTaskStatus(t)) {
			targets = []*Task{t}
		}
	} else {
		for _, t := range s.m.List() {
			if t == nil || isTerminalStatus(s.resolvedTaskStatus(t)) {
				continue
			}
			lc := t.lifecycleSnapshot()
			if len(lc.CompanyIDs) == 0 {
				continue
			}
			for _, cid := range lc.CompanyIDs {
				if companyID == 0 || cid == companyID {
					targets = append(targets, t)
					break
				}
			}
		}
	}

	// The list filter includes unapproved links. Only verified grants
	// authorize moving records between tasks.
	scopeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, t := range targets {
		tid, err := strconv.ParseInt(t.ID, 10, 64)
		if err != nil || tid <= 0 {
			continue
		}
		var allowedCompanies map[int64]bool
		if taskID <= 0 {
			allowedCompanies = s.m.approvedCompanyLabels(scopeCtx, tid, t.lifecycleSnapshot().CompanyIDs)
			if len(allowedCompanies) == 0 || (companyID != 0 && !allowedCompanies[companyID]) {
				continue
			}
		}
		emitted := 0
		for _, a := range candidates {
			if taskID <= 0 && (a.CompanyID == nil || !allowedCompanies[*a.CompanyID] || (companyID != 0 && *a.CompanyID != companyID)) {
				continue
			}
			targetURL := firstNonEmptyStr(a.URL, a.Domain, a.IP)
			aid := a.ID
			vc := db.DeriveCanonicalVulnClass(a.TriageCategory, a.PageTitle, strings.Join(a.Technologies, " "))
			if vc == "" || vc == db.VulnInfoDisclosure {
				if a.TriageCategory == db.TriageAILLM {
					vc = db.VulnAIEndpointExposure
				} else if a.TriageCategory == db.TriageAdminControl || a.TriageCategory == db.TriageDataStorage {
					vc = db.VulnUnauthAccess
				}
			}
			hyp := fmt.Sprintf("High-value %s surface (%s score=%d): %s", a.TriageCategory, db.PriorityTierForScore(a.TriageScore), a.TriageScore, firstNonEmptyStr(a.TriageReason, targetURL))
			if _, ierr := s.m.pg.InsertExplorationLead(db.ExplorationLeadInput{
				TaskID:          tid,
				AssetID:         &aid,
				TargetURL:       targetURL,
				SurfaceCategory: a.TriageCategory,
				VulnClass:       vc,
				Hypothesis:      hyp,
				EVScore:         a.TriageScore,
			}); ierr == nil {
				emitted++
			}
		}
		if emitted > 0 {
			t.Notify()
		}
	}
}

func (s *Server) taskBlackboardHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	task, ok := s.m.Task(r.PathValue("id"))
	if !ok || task == nil {
		writeErr(w, 404, "task not found")
		return
	}
	tid, _ := parseTaskID(task.ID)
	handles, err := s.m.pg.ListCapabilityHandles(tid, true)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if handles == nil {
		handles = []*db.CapabilityHandle{}
	}
	leads, err := s.m.pg.ListExplorationLeads(tid, "", 50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if leads == nil {
		leads = []*db.ExplorationLead{}
	}
	deadEnds, err := s.m.pg.ListDeadEnds(tid, false, 50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if deadEnds == nil {
		deadEnds = []*db.DeadEnd{}
	}
	var surface map[string]any
	if s.m.Assets() != nil {
		surface, _ = s.m.Assets().TaskAttackSurfaceSummary(tid, 12)
	}
	writeJSON(w, 200, map[string]any{
		"task_id":            task.ID,
		"engagement_mode":    task.EngagementMode,
		"seed_finding_ids":   task.SeedFindingIDs,
		"capability_handles": handles,
		"leads":              leads,
		"dead_ends":          deadEnds,
		"attack_surface":     surface,
	})
}

func (s *Server) ensureTaskCategoryPresetsHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	items, err := s.m.pg.EnsureBuiltinTaskCategories()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []*db.TaskCategory{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// Helper for unused encoding/json compile sanity if needed elsewhere; keeps imports clean.
var _ = json.Valid
