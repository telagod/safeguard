package db

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/telagod/safeguard/verifier"
)

// ReconcileBriefingLootItems re-classifies and filters stored briefing loot items
// with the same origin/funnel rules used for live briefings:
//   - official vendor keys and verified cloud/infra loot are kept;
//   - self-hosted gateway / agent-platform keys, ambiguous tokens, unverified and
//     revoked/exhausted items are dropped;
//   - categories, providers and origins are normalized; duplicates are merged.
func ReconcileBriefingLootItems(items []VerifiedLootItem, langCode string) []VerifiedLootItem {
	out := make([]VerifiedLootItem, 0, len(items))
	seen := map[string]int{}
	for _, it := range items {
		status := strings.ToLower(strings.TrimSpace(it.VerifyStatus))
		lv := strings.ToLower(strings.TrimSpace(it.Liveness))
		if lv == "" {
			switch status {
			case "retest_verified", "verified", "live":
				lv = "live"
			case "limited_usable", "limited":
				lv = "limited"
			case "observed_usable", "observed":
				lv = "observed"
			case "invalid", "revoked":
				lv = "revoked"
			}
		}
		// Briefings only report funnel-usable loot.
		if lv != "live" && lv != "limited" && lv != "observed" {
			continue
		}
		if status == "unverified" || status == "invalid" {
			continue
		}
		secret := strings.TrimSpace(it.SecretPlain)
		if strings.Contains(secret, "****") || strings.Contains(secret, "••") {
			continue
		}
		hay := strings.ToLower(strings.Join([]string{it.Title, it.Capability, it.Target, it.QuotaNote, it.Provider, it.VerifyProof}, " "))
		var cat, prov, origin string
		if secret != "" {
			if lv != "live" && lv != "limited" {
				continue
			}
			sec := &verifier.SecretCandidate{Secret: secret}
			f := &DBFinding{
				Name:            it.Title,
				FindingCategory: it.Category,
				Summary:         it.Capability,
				Evidence:        secret,
				ValueTier:       it.ValueTier,
			}
			cat, prov, origin = ClassifyLootProviderAndCategoryDetailed(f, nil, sec, it.Target)
			if origin != verifier.KeyOriginOfficial && origin != verifier.KeyOriginCloudIAM {
				continue
			}
			// Keep the legacy/funnel category for cloud IAM credentials consistent.
		} else {
			// Non-secret loot (verified exposures / infrastructure) only survives
			// when it was explicitly verified live/limited; old observed only items
			// without findings are dropped to avoid stale noise.
			if lv == "observed" && status == "" {
				continue
			}
			if c, p, o := NormalizeLootProviderDetailed(it.Provider, it.VerifierID, "", hay); p != "" {
				cat, prov, origin = c, p, o
			} else {
				cat, prov, origin = it.Category, strings.ToLower(strings.TrimSpace(it.Provider)), strings.TrimSpace(it.Origin)
			}
			if origin == verifier.KeyOriginGateway || origin == verifier.KeyOriginAgentPlatform {
				continue
			}
			// Non-secret item without any origin still belongs to the stored
			// verified group (e.g. infra/auth findings); keep its category.
			if !ValidFindingCategory(cat) {
				continue
			}
		}
		cat, prov, origin = normalizeLootOriginCategory(cat, prov, origin, hay)
		if secret != "" && (origin == verifier.KeyOriginGateway || origin == verifier.KeyOriginAgentPlatform || origin == verifier.KeyOriginUnknown || prov == "" || prov == "other_llm") {
			continue
		}
		it.Category = cat
		it.Provider = prov
		it.Origin = origin
		it.Liveness = lv
		if strings.TrimSpace(it.ValueTier) == "" {
			switch lv {
			case "live":
				it.ValueTier = "P1"
			case "limited":
				it.ValueTier = "P2"
			default:
				it.ValueTier = "P2"
			}
		} else {
			it.ValueTier = strings.ToUpper(strings.TrimSpace(it.ValueTier))
		}
		switch lv {
		case "live":
			it.VerifyStatus = "retest_verified"
		case "limited":
			it.VerifyStatus = "limited_usable"
		case "observed":
			it.VerifyStatus = "observed_usable"
		}
		// Clean noisy billing/quota notes carried in old items.
		if it.QuotaNote != "" {
			if cleaned := sanitizeLootBillingTier(it.QuotaNote, origin); cleaned != "" {
				it.QuotaNote = cleaned
			} else if strings.Contains(strings.ToLower(it.QuotaNote), "无计费") || strings.Contains(strings.ToLower(it.QuotaNote), "未知") || strings.Contains(strings.ToLower(it.QuotaNote), "无鉴权") {
				it.QuotaNote = ""
			}
		}
		if it.Origin == verifier.KeyOriginGateway || it.Origin == verifier.KeyOriginAgentPlatform {
			it.QuotaNote = ""
		}

		key := secret
		if key == "" {
			key = "surf:" + cat + ":" + prov + ":" + strings.TrimSpace(it.Target)
		}
		if idx, exists := seen[key]; exists {
			ex := &out[idx]
			if it.FindingID != nil {
				dup := false
				for _, id := range ex.SourceFindingIDs {
					if id == *it.FindingID {
						dup = true
						break
					}
				}
				if !dup {
					ex.SourceFindingIDs = append(ex.SourceFindingIDs, *it.FindingID)
				}
			}
			for _, sid := range it.SnapshotIDs {
				if !containsString(ex.SnapshotIDs, sid) {
					ex.SnapshotIDs = append(ex.SnapshotIDs, sid)
				}
			}
			if livenessRank(lv) > livenessRank(ex.Liveness) ||
				(livenessRank(lv) == livenessRank(ex.Liveness) && valueTierRank(it.ValueTier) > valueTierRank(ex.ValueTier)) {
				ids := append([]int64(nil), ex.SourceFindingIDs...)
				snaps := append([]string(nil), ex.SnapshotIDs...)
				*ex = it
				ex.SourceFindingIDs = ids
				ex.SnapshotIDs = snaps
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, it)
	}
	return out
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ReorganizeStoredActionReport refreshes a stored briefing whose source scope
// (task/company/finding) no longer exists, reconciling loot items against the
// new origin/funnel rules and regenerating the localized Briefing body/statistics.
func ReorganizeStoredActionReport(rep *ActionReport, langCode string) *ActionReport {
	if rep == nil {
		return nil
	}
	d := actionReportDictFor(langCode)
	out := *rep
	out.LootItems = ReconcileBriefingLootItems(rep.LootItems, langCode)
	liveCount, limitedCount, unverifiedCount := 0, 0, 0
	snapSet := map[string]bool{}
	var snapIDs []string
	for _, sid := range rep.POESnapshotIDs {
		if sid != "" && !snapSet[sid] {
			snapSet[sid] = true
			snapIDs = append(snapIDs, sid)
		}
	}
	for _, it := range out.LootItems {
		switch it.VerifyStatus {
		case "retest_verified":
			liveCount++
		case "limited_usable":
			limitedCount++
		default:
			unverifiedCount++
		}
		for _, sid := range it.SnapshotIDs {
			if sid != "" && !snapSet[sid] {
				snapSet[sid] = true
				snapIDs = append(snapIDs, sid)
			}
		}
	}
	out.POESnapshotIDs = snapIDs
	if out.FindingCount == 0 && len(out.LootItems) == 0 {
		out.WhatIsIt = fmt.Sprintf(d.WhatIsItEmptyFmt, out.AssetCount, 0)
	} else {
		out.WhatIsIt = fmt.Sprintf(d.WhatIsItActiveFmt,
			out.FindingCount, out.AssetCount, 0, len(out.LootItems), liveCount, limitedCount, unverifiedCount)
	}
	out.BodyMD = RenderLivingBriefingMarkdownLang(&out, langCode)
	return &out
}

// SaveReorganizedActionReport persists a reorganized briefing in place (keeping
// its id, revision and status) for scopes that cannot be rebuilt from findings.
func (d *DB) SaveReorganizedActionReport(r *ActionReport) error {
	if d == nil || d.DB == nil || r == nil || r.ID <= 0 {
		return fmt.Errorf("invalid action report")
	}
	lootJSON, _ := json.Marshal(r.LootItems)
	poeJSON, _ := json.Marshal(r.POESnapshotIDs)
	assetJSON, _ := json.Marshal(r.AssetIDs)
	_, err := d.Exec(`
UPDATE action_reports SET
    title=$2, audience=$3, severity=$4, cvss_vector=$5, cvss_score=$6,
    reproduction_md=$7, impact_md=$8, remediation_md=$9, body_md=$10,
    poe_snapshot_ids=$11::jsonb, status=$12, scope_key=$13, risk_level=$14,
    asset_count=$15, finding_count=$16, asset_ids=$17::jsonb, loot_items=$18::jsonb,
    what_is_it=$19, what_can_it_do=$20, how_to_use=$21, next_steps=$22,
    generated_by=$23, change_summary=$24, updated_at=now()
WHERE id=$1`,
		r.ID, strings.TrimSpace(r.Title), validReportAudience(r.Audience), strings.ToLower(strings.TrimSpace(r.Severity)),
		r.CVSSVector, r.CVSSScore, r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD,
		string(poeJSON), r.Status, strings.TrimSpace(r.ScopeKey), strings.ToLower(strings.TrimSpace(r.RiskLevel)),
		r.AssetCount, r.FindingCount, string(assetJSON), string(lootJSON),
		r.WhatIsIt, r.WhatCanItDo, r.HowToUse, r.NextSteps, r.GeneratedBy, r.ChangeSummary,
	)
	return err
}
