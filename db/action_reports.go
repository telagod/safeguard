package db

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/telagod/safeguard/lang"
	"github.com/telagod/safeguard/verifier"
)

type VerifiedLootItem struct {
	FindingID        *int64         `json:"finding_id,omitempty"`
	SourceFindingIDs []int64        `json:"source_finding_ids,omitempty"`
	Category         string         `json:"category,omitempty"`
	Provider         string         `json:"provider,omitempty"`
	Origin           string         `json:"origin,omitempty"`
	Kind             string         `json:"kind"`
	Title            string         `json:"title"`
	Target           string         `json:"target"`
	RelatedTargets   []string       `json:"related_targets,omitempty"`
	SecretPlain      string         `json:"secret_plain"`
	Capability       string         `json:"capability"`
	QuotaNote        string         `json:"quota_note,omitempty"`
	VerifyCmd        string         `json:"verify_cmd"`
	VerifyStatus     string         `json:"verify_status"`
	VerifyProof      string         `json:"verify_proof"`
	Liveness         string         `json:"liveness,omitempty"`
	ValueTier        string         `json:"value_tier,omitempty"`
	VerifierID       string         `json:"verifier_id,omitempty"`
	SnapshotIDs      []string       `json:"snapshot_ids,omitempty"`
	Valuation        map[string]any `json:"valuation,omitempty"`
}

type ActionReportRevision struct {
	Revision      int    `json:"revision"`
	Title         string `json:"title"`
	ChangeSummary string `json:"change_summary"`
	FindingCount  int    `json:"finding_count"`
	LootCount     int    `json:"loot_count"`
	UpdatedAt     string `json:"updated_at"`
}

type ActionReport struct {
	ID             int64                  `json:"id"`
	FindingID      *int64                 `json:"finding_id,omitempty"`
	TaskID         *int64                 `json:"task_id,omitempty"`
	Title          string                 `json:"title"`
	Audience       string                 `json:"audience"` // bug_bounty | blue_team | executive
	Severity       string                 `json:"severity"`
	ScopeKey       string                 `json:"scope_key"`
	ScopeStats     *BriefingScopeStats    `json:"scope_stats,omitempty"`
	RiskLevel      string                 `json:"risk_level"`
	AssetCount     int                    `json:"asset_count"`
	FindingCount   int                    `json:"finding_count"`
	AssetIDs       []int64                `json:"asset_ids"`
	LootItems      []VerifiedLootItem     `json:"loot_items"`
	WhatIsIt       string                 `json:"what_is_it"`
	WhatCanItDo    string                 `json:"what_can_it_do"`
	HowToUse       string                 `json:"how_to_use"`
	NextSteps      string                 `json:"next_steps"`
	GeneratedBy    string                 `json:"generated_by"`
	Revision       int                    `json:"revision"`
	ChangeSummary  string                 `json:"change_summary"`
	History        []ActionReportRevision `json:"history"`
	CVSSVector     string                 `json:"cvss_vector"`
	CVSSScore      float64                `json:"cvss_score"`
	ReproductionMD string                 `json:"reproduction_md"`
	ImpactMD       string                 `json:"impact_md"`
	RemediationMD  string                 `json:"remediation_md"`
	BodyMD         string                 `json:"body_md"`
	POESnapshotIDs []string               `json:"poe_snapshot_ids"`
	Status         string                 `json:"status"` // draft | final | unread | read | archived
	SynthesisNote  string                 `json:"synthesis_note,omitempty"`
	CreatedAt      time.Time              `json:"created_at"`
	UpdatedAt      time.Time              `json:"updated_at"`
}

func validReportAudience(a string) string {
	switch strings.ToLower(strings.TrimSpace(a)) {
	case "blue_team", "executive":
		return strings.ToLower(strings.TrimSpace(a))
	default:
		return "bug_bounty"
	}
}

func ValidActionReportStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "draft", "final", "unread", "read", "archived":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return ""
	}
}

func defaultCVSSForSeverity(sev, tier string) (string, float64) {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:N", 9.8
	case "high":
		if tier == "P0" {
			return "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:N", 9.1
		}
		return "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:L/A:N", 8.2
	case "medium":
		return "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:L/I:L/A:N", 5.4
	default:
		return "CVSS:3.1/AV:N/AC:H/PR:L/UI:R/S:U/C:L/I:N/A:N", 3.1
	}
}

// BuildActionReportFromFinding deterministically renders a structured POE-backed
// report tailored to audience (bug_bounty | blue_team | executive) in the current
// runtime report language.
func BuildActionReportFromFinding(f *DBFinding, bindings []FindingTrafficBinding, latestRun *VerificationRun, audience string) *ActionReport {
	return BuildActionReportFromFindingLang(f, bindings, latestRun, audience, "")
}

// BuildActionReportFromFindingLang deterministically renders a structured POE-backed
// report tailored to audience and localized to langCode (or runtime report language when empty/"follow").
func BuildActionReportFromFindingLang(f *DBFinding, bindings []FindingTrafficBinding, latestRun *VerificationRun, audience, langCode string) *ActionReport {
	d := actionReportDictFor(langCode)
	aud := validReportAudience(audience)
	title := strings.TrimSpace(f.Name)
	if title == "" {
		title = strings.TrimSpace(f.VulnClass)
	}
	if title == "" {
		title = fmt.Sprintf(d.FindingFallbackTitle, f.ID)
	}
	cvssVec, cvssScore := defaultCVSSForSeverity(f.Severity, f.ValueTier)

	reproMD, poeIDs := buildFindingReproMD(f.Summary, f.Evidence, bindings, latestRun, d, langCode)

	var impact strings.Builder
	switch aud {
	case "executive":
		fmt.Fprintf(&impact, d.ExecImpactFmt, strings.ToUpper(f.Severity), cvssScore, f.ValueTier)
	case "blue_team":
		fmt.Fprintf(&impact, d.BlueImpactFmt, strings.ToUpper(f.Severity), cvssVec, cvssScore)
	default:
		fmt.Fprintf(&impact, d.BountyImpactFmt, strings.ToUpper(f.Severity), cvssVec, cvssScore, f.PoELevel, f.Summary)
	}

	remediation := fmt.Sprintf(d.RemediationBaseFmt, f.ID)
	if aud == "blue_team" {
		remediation += d.RemediationBlueExtra
	}

	body := FormatFindingActionReportDocLang(title, aud, f.Severity, cvssScore, cvssVec, f.FunnelVerdict, reproMD, impact.String(), remediation, langCode)

	var runMap map[int64]*VerificationRun
	if latestRun != nil {
		runMap = map[int64]*VerificationRun{f.ID: latestRun}
	}
	bindMap := map[int64][]FindingTrafficBinding{f.ID: bindings}
	loot := ExtractDeterministicLootLang([]*DBFinding{f}, runMap, bindMap, langCode)

	fid := f.ID
	rep := &ActionReport{
		FindingID:      &fid,
		TaskID:         f.TaskID,
		Title:          title,
		Audience:       aud,
		Severity:       strings.ToLower(strings.TrimSpace(f.Severity)),
		ScopeKey:       fmt.Sprintf("finding:%d", fid),
		RiskLevel:      strings.ToLower(strings.TrimSpace(f.Severity)),
		AssetCount:     len(f.AssetIDs),
		FindingCount:   1,
		AssetIDs:       append([]int64(nil), f.AssetIDs...),
		LootItems:      loot,
		WhatIsIt:       f.Summary,
		WhatCanItDo:    impact.String(),
		HowToUse:       reproMD,
		NextSteps:      remediation,
		GeneratedBy:    "finding-auto",
		Revision:       1,
		ChangeSummary:  d.SingleChangeSummary,
		CVSSVector:     cvssVec,
		CVSSScore:      cvssScore,
		ReproductionMD: reproMD,
		ImpactMD:       impact.String(),
		RemediationMD:  remediation,
		BodyMD:         body,
		POESnapshotIDs: poeIDs,
		Status:         "final",
	}
	return rep
}

// BuildFindingReproMarkdownLang renders the Reproduction & POE Markdown section for a finding in langCode.
func BuildFindingReproMarkdownLang(summary, evidence string, bindings []FindingTrafficBinding, latestRun *VerificationRun, langCode string) (string, []string) {
	return buildFindingReproMD(summary, evidence, bindings, latestRun, actionReportDictFor(langCode), langCode)
}

func buildFindingReproMD(summary, evidence string, bindings []FindingTrafficBinding, latestRun *VerificationRun, d actionReportDict, langCode string) (string, []string) {
	var poeIDs []string
	var repro strings.Builder
	if summary != "" {
		repro.WriteString(d.FindingSummaryH3 + summary + "\n\n")
	}
	if evidence != "" {
		repro.WriteString(d.RawEvidenceH3 + "```\n" + evidence + "\n```\n\n")
	}
	if latestRun != nil {
		repro.WriteString(d.AutoVerifH3)
		fmt.Fprintf(&repro, d.AutoVerifLineFmt,
			latestRun.VerifierKey, latestRun.GateStage, latestRun.Verdict, latestRun.Liveness, latestRun.ValueTier,
			latestRun.RequestSummary, latestRun.ResponseStatus, localizeVerifyProof(latestRun.Reason, d, langCode))
	}
	if len(bindings) > 0 {
		repro.WriteString(d.POESnapshotsH3)
		for _, b := range bindings {
			poeIDs = append(poeIDs, b.SnapshotID)
			statusStr := fmt.Sprintf(d.SnapshotStatusLabel, b.Snapshot.Status)
			fmt.Fprintf(&repro, "- `%s` (%s): `%s %s` -> %s\n", b.SnapshotID, b.Role, b.Snapshot.Method, b.Snapshot.URL, statusStr)
		}
		repro.WriteString("\n")
	}
	return repro.String(), poeIDs
}

var (
	urlInTextRe        = regexp.MustCompile(`https?://[^\s"'` + "`" + `<>)]+`)
	deadWordRe         = regexp.MustCompile(`(?i)\bdead\b`)
	liveKeyConfirmedRe = regexp.MustCompile(`(?i)^live\s+(.+?)\s+confirmed$`)
)

func localizeVerifyProof(proof string, d actionReportDict, langCode string) string {
	trimmed := strings.TrimSpace(proof)
	if trimmed == "" {
		return ""
	}
	if strings.EqualFold(trimmed, "no proof traffic bound") {
		return d.NoProofTrafficBound
	}
	resolved := lang.ResolveOverride(langCode, lang.CurrentReport())
	if resolved != lang.EN && d.LiveKeyConfirmedFmt != "" {
		if m := liveKeyConfirmedRe.FindStringSubmatch(trimmed); len(m) == 2 {
			return fmt.Sprintf(d.LiveKeyConfirmedFmt, m[1])
		}
	}
	return trimmed
}

// IsNegativeConclusionFinding filters out informational/unconfirmed negative hypotheses,
// dead-key registers, and exploration checkpoints.
func IsNegativeConclusionFinding(f *DBFinding) bool {
	if f == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(f.Status), FindingConfirmed) ||
		strings.EqualFold(strings.TrimSpace(f.FunnelVerdict), "confirmed") ||
		strings.EqualFold(strings.TrimSpace(f.VerificationStatus), "verified") {
		return false
	}
	titleLower := strings.ToLower(strings.TrimSpace(f.Name))
	strongDeadMarkers := []string{
		"gemini-dead", "all dead", "maps-only", "firebase-only",
		"drain checkpoint", "sweep checkpoint", "checkpoint:",
		"no candidate", "enumeration complete", "all revoked",
		"dead key", "key dead", "confirmed dead", "0 live",
		"negative result", "surface proven clean",
		"credential-negative", "closed credential-negative", "fact-only verdict",
		"auto-blocked as leaked", "all live-verified dead", "all live-verified unusable",
		"one dead, one service-denied",
	}
	hay := strings.ToLower(f.Name + " " + f.Summary)
	for _, m := range strongDeadMarkers {
		if strings.Contains(hay, m) {
			return true
		}
	}
	if deadWordRe.MatchString(titleLower) &&
		!strings.Contains(titleLower, "live ") &&
		!strings.Contains(titleLower, "working ") &&
		!strings.Contains(titleLower, "unauthenticated") {
		return true
	}
	sev := strings.ToLower(strings.TrimSpace(f.Severity))
	if sev == "critical" || sev == "high" {
		return false
	}
	neg := []string{
		"全部失效", "攻击面不存在", "均需鉴权", "无泄露", "无明文", "仍空白", "无可用",
		"占位符模板", "非漏洞", "0 硬编码", "未发现明文", "台账闭合", "零付费层级", "均已失效", "无有效",
		"no leak", "placeholder", "not vulnerable",
	}
	for _, m := range neg {
		if strings.Contains(hay, m) {
			return true
		}
	}
	return false
}

// ScoreFindingForBriefing ranks active findings by proven exploitability & value tier.
func ScoreFindingForBriefing(f *DBFinding, run *VerificationRun) int {
	if f == nil {
		return -1000
	}
	switch strings.ToLower(strings.TrimSpace(f.Status)) {
	case "fixed", "false_positive", "ignored", "sealed":
		return -1000
	}
	if strings.EqualFold(strings.TrimSpace(f.Qualification), QualificationSealed) {
		return -1000
	}
	verdict := strings.ToLower(strings.TrimSpace(f.FunnelVerdict))
	if verdict == "rejected" || verdict == "false_positive" {
		return -1000
	}
	score := 0
	switch strings.ToLower(strings.TrimSpace(f.Severity)) {
	case "critical":
		score += 220
	case "high":
		score += 130
	case "medium":
		score += 50
	case "low":
		score += 15
	}
	liveness := ""
	if run != nil {
		liveness = strings.ToLower(strings.TrimSpace(run.Liveness))
	}
	tier := strings.ToUpper(strings.TrimSpace(f.ValueTier))
	if liveness == "live" || verdict == "confirmed" || f.VerificationStatus == "verified" {
		switch tier {
		case "P0":
			score += 1500
		case "P1":
			score += 1100
		case "P2":
			score += 700
		default:
			score += 400
		}
	} else if liveness == "limited" {
		switch tier {
		case "P0":
			score += 900
		case "P1":
			score += 650
		default:
			score += 300
		}
	}
	if strings.EqualFold(f.Status, "confirmed") {
		score += 300
	}
	if f.PoELevel >= 3 {
		score += 150
	}
	if IsNegativeConclusionFinding(f) {
		score -= 400
	}
	return score
}

// BriefingInputs aggregates verified findings, runs, traffic POE snapshots, and assets for Living Briefing synthesis.
type BriefingInputs struct {
	ScopeStats        *BriefingScopeStats
	SelectedFindingID *int64
	ScopeKey          string
	TaskID            *int64
	TaskTitle         string
	TaskGoal          string
	Assets            []*Asset
	Findings          []*DBFinding
	Runs              map[int64]*VerificationRun
	Bindings          map[int64][]FindingTrafficBinding
	RiskLevel         string
	DefaultTitle      string
}

func (d *DB) AssembleLivingBriefingInputs(taskID, companyID int64, findingIDs []int64, customTitle string) (*BriefingInputs, error) {
	return d.AssembleLivingBriefingInputsLang(taskID, companyID, findingIDs, customTitle, "")
}

func (d *DB) AssembleLivingBriefingInputsLang(taskID, companyID int64, findingIDs []int64, customTitle, langCode string) (*BriefingInputs, error) {
	dict := actionReportDictFor(langCode)
	in := &BriefingInputs{
		Runs:     map[int64]*VerificationRun{},
		Bindings: map[int64][]FindingTrafficBinding{},
	}
	switch {
	case taskID > 0:
		in.TaskID = &taskID
		in.ScopeKey = fmt.Sprintf("task:%d", taskID)
	case companyID > 0:
		in.ScopeKey = fmt.Sprintf("company:%d", companyID)
	default:
		in.ScopeKey = "global"
	}
	all, err := d.scopedBriefingFindings(in, taskID, companyID, findingIDs)
	if err != nil {
		return nil, err
	}

	assetIDSet := map[int64]bool{}
	var active []*DBFinding
	for _, f := range all {
		bindings, run, err := d.ActionReportEvidence(context.Background(), f)
		if err != nil {
			return nil, err
		}
		if run != nil {
			in.Runs[f.ID] = run
		}
		if len(bindings) > 0 {
			in.Bindings[f.ID] = bindings
		}
		for _, aid := range f.AssetIDs {
			if aid > 0 {
				assetIDSet[aid] = true
			}
		}
		active = append(active, f)
	}

	sort.SliceStable(active, func(i, j int) bool {
		si := ScoreFindingForBriefing(active[i], in.Runs[active[i].ID])
		sj := ScoreFindingForBriefing(active[j], in.Runs[active[j].ID])
		if si != sj {
			return si > sj
		}
		return active[i].ID > active[j].ID
	})
	in.Findings = active

	if len(assetIDSet) > 0 {
		ids := make([]int64, 0, len(assetIDSet))
		for id := range assetIDSet {
			ids = append(ids, id)
		}
		in.Assets, err = d.Assets().GetByIDs(ids)
		if err != nil {
			return nil, err
		}
		for _, asset := range in.Assets {
			if companyID > 0 && (asset.CompanyID == nil || *asset.CompanyID != companyID) {
				return nil, ErrBriefingScope
			}
		}
	} else if taskID > 0 && len(findingIDs) == 0 {
		in.Assets, err = d.Assets().QueryByTask(taskID, "service", 80, 0)
		if err != nil {
			return nil, err
		}
	}

	in.RiskLevel = maxRiskForFindings(active)
	if strings.TrimSpace(customTitle) != "" {
		in.DefaultTitle = strings.TrimSpace(customTitle)
	} else if in.TaskTitle != "" {
		in.DefaultTitle = fmt.Sprintf(dict.TaskBriefingTitleFmt, in.TaskTitle)
	} else if companyID > 0 {
		in.DefaultTitle = fmt.Sprintf(dict.CompanyBriefingTitleFmt, companyID)
	} else {
		in.DefaultTitle = dict.GlobalBriefingTitle
	}
	return in, nil
}

func maxRiskForFindings(findings []*DBFinding) string {
	rank := map[string]int{"critical": 4, "high": 3, "medium": 2, "low": 1, "info": 0}
	best := "low"
	bestScore := -1
	for _, f := range findings {
		sev := strings.ToLower(strings.TrimSpace(f.Severity))
		if r, ok := rank[sev]; ok && r > bestScore {
			bestScore = r
			best = sev
		}
	}
	if bestScore < 0 {
		return "low"
	}
	return best
}

// ActionReportEvidence enforces the same ownership and read checks for both
// single-finding reports and briefings before replacing any stored content.
func (d *DB) ActionReportEvidence(ctx context.Context, f *DBFinding) ([]FindingTrafficBinding, *VerificationRun, error) {
	runs, err := d.ListVerificationRuns(0, f.ID, "", 1)
	if err != nil {
		return nil, nil, err
	}
	var latest *VerificationRun
	if len(runs) > 0 {
		latest = runs[0]
		if tid := latest.TaskID; tid != nil && (f.TaskID == nil || *tid != *f.TaskID) {
			return nil, nil, ErrBriefingScope
		}
	}
	if f.TrafficCount == 0 {
		return nil, latest, nil
	}
	traffic, err := d.GetFindingTraffic(ctx, f.ID)
	if err != nil {
		return nil, nil, err
	}
	return traffic.Bindings, latest, nil
}

func ExtractDeterministicLoot(findings []*DBFinding, runs map[int64]*VerificationRun, bindings map[int64][]FindingTrafficBinding) []VerifiedLootItem {
	return ExtractDeterministicLootLang(findings, runs, bindings, "")
}

func ExtractDeterministicLootLang(findings []*DBFinding, runs map[int64]*VerificationRun, bindings map[int64][]FindingTrafficBinding, langCode string) []VerifiedLootItem {
	d := actionReportDictFor(langCode)
	items := []VerifiedLootItem{}
	// Deduplicate per-secret loot items across findings (same secret -> one item
	// referencing every source finding), matching the funnel's dedup semantics.
	indexBySHA := map[string]int{}
	merge := func(it VerifiedLootItem, sha string) {
		if sha == "" {
			items = append(items, it)
			return
		}
		idx, ok := indexBySHA[sha]
		if !ok {
			indexBySHA[sha] = len(items)
			items = append(items, it)
			return
		}
		ex := &items[idx]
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
		if livenessRank(it.Liveness) > livenessRank(ex.Liveness) ||
			(livenessRank(it.Liveness) == livenessRank(ex.Liveness) && valueTierRank(it.ValueTier) > valueTierRank(ex.ValueTier)) {
			*ex = it
		}
	}

	localizeProof := func(raw string, f *DBFinding) string {
		proof := localizeVerifyProof(raw, d, langCode)
		if proof == "" {
			proof = truncateStr(f.Evidence, 260)
		}
		if proof == "" {
			proof = truncateStr(f.Summary, 200)
		}
		return proof
	}

	for _, f := range findings {
		if f == nil || strings.EqualFold(strings.TrimSpace(f.FunnelVerdict), "rejected") {
			continue
		}
		if IsNegativeConclusionFinding(f) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(f.Status)) {
		case "false_positive", "ignored", "duplicate", "fixed", "sealed":
			continue
		}
		if strings.EqualFold(strings.TrimSpace(f.Qualification), QualificationSealed) {
			continue
		}
		run := runs[f.ID]
		bs := bindings[f.ID]
		funnelConfirmed := strings.EqualFold(f.FunnelVerdict, "confirmed") ||
			strings.EqualFold(f.VerificationStatus, "verified") ||
			strings.EqualFold(f.Status, FindingConfirmed)
		runConfirmed := run != nil && (strings.EqualFold(run.Verdict, "confirmed") ||
			strings.EqualFold(run.Liveness, "live") || strings.EqualFold(run.Liveness, "limited"))

		target := ""
		var snapIDs []string
		boundVerifyCmd := ""
		for _, b := range bs {
			snapIDs = append(snapIDs, b.SnapshotID)
			if target == "" && b.Snapshot.URL != "" {
				target = b.Snapshot.URL
			}
			if boundVerifyCmd == "" && b.Snapshot.URL != "" {
				m := strings.ToUpper(strings.TrimSpace(b.Snapshot.Method))
				if m == "" {
					m = "GET"
				}
				boundVerifyCmd = fmt.Sprintf("curl -isk -X %s %q", m, b.Snapshot.URL)
			}
		}
		if target == "" {
			if m := urlInTextRe.FindString(f.Evidence + " " + f.Summary); m != "" {
				target = m
			}
		}
		title := strings.TrimSpace(f.Name)
		if title == "" {
			title = strings.TrimSpace(f.VulnClass)
		}
		if title == "" {
			title = fmt.Sprintf(d.FindingFallbackTitle, f.ID)
		}
		rawText := strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence}, "\n")
		hayForClass := strings.ToLower(strings.Join([]string{rawText, target}, " "))
		secrets := verifier.ExtractAllSecrets(rawText)
		poeCount := len(bs)
		fid := f.ID

		if len(secrets) > 0 {
			verifiedSHA := ""
			if run != nil && run.Metadata != nil {
				verifiedSHA, _ = run.Metadata["verified_secret_sha16"].(string)
			}
			limit := min(12, len(secrets))
			for idx, sec := range secrets[:limit] {
				secCopy := sec
				sha := verifier.SecretSHA16(secCopy.Secret)
				matchedRun := run != nil && (len(secrets) == 1 ||
					(verifiedSHA != "" && verifiedSHA == sha) ||
					(verifiedSHA == "" && strings.EqualFold(run.Verdict, "rejected")) ||
					(verifiedSHA == "" && idx == 0))
				unprobedSibling := run != nil && len(secrets) > 1 && !matchedRun
				var runForItem *VerificationRun
				if matchedRun {
					runForItem = run
				}
				lv, tier, verifierKey := resolveLootLivenessAndTier(f, runForItem, unprobedSibling, poeCount)
				cat, prov, origin := ClassifyLootProviderAndCategoryDetailed(f, runForItem, &secCopy, target)
				vcmd := buildDeterministicVerifyCmd(prov, secCopy.Secret, target, trafficSummaryRow{URL: target})
				if boundVerifyCmd != "" && vcmd == "" {
					vcmd = boundVerifyCmd
				}
				billingTier, actualReq, actualResp, verifiedBy := fallbackFieldsFromRun(runForItem)
				metric := ""
				if runForItem != nil {
					metric = buildConciseMetric(f, runForItem, poeCount)
				}
				quotaNote := ""
				var valuation map[string]any
				verifyProof := strings.TrimSpace(f.VerificationNote)
				if runForItem != nil {
					if runForItem.Reason != "" {
						verifyProof = runForItem.Reason
					}
					if len(runForItem.Metadata) > 0 {
						valuation = runForItem.Metadata
						if q, ok := runForItem.Metadata["quota_note"].(string); ok {
							quotaNote = q
						}
					}
				}
				kv := lookupKeyVerification(f.IntelMeta, sha)
				if kv != nil {
					cat, prov, origin, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, verifiedBy, _ =
						applyKeyVerificationOverride(kv, cat, prov, origin, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, hayForClass)
					billingTier = sanitizeLootBillingTier(billingTier, origin)
					if strings.TrimSpace(kv.VerifierKey) != "" {
						verifierKey = strings.TrimSpace(kv.VerifierKey)
					}
					if kv.ModelsSummary != "" && quotaNote == "" {
						quotaNote = kv.ModelsSummary
					}
					if verifyProof == "" || verifyProof == "no proof traffic bound" {
						verifyProof = firstNonEmptyLootStr(kv.ActualResponse, kv.ActualRequest, verifyProof)
					}
				}
				// Funnel filter: briefings only report items that reached the usable
				// stage after deterministic classification/verification. Historical
				// POE alone on a pending/inconclusive finding is not enough.
				if lootStageForLiveness(lv) != "usable" {
					continue
				}
				// Official/cloud keys in briefings must be verified live or quota-limited;
				// observed-only (POE but no liveness verification) keys are not reported.
				if lv != "live" && lv != "limited" {
					continue
				}
				// Multi-level qualification gate: only a key proven live + callable
				// model + spend capacity > $5 counts as usable loot; everything else
				// is sealed and stays out of the briefing.
				runVerdict := ""
				if runForItem != nil {
					runVerdict = runForItem.Verdict
				}
				qual, qualReason, _, _, _, _, _ := effectiveLootQualification(
					f, runForItem, kv, lv, runVerdict, tier, cat, prov, origin, secCopy.SecretKind, poeCount > 0, poeCount,
				)
				if qual != "qualified" {
					continue
				}
				_ = qualReason
				// Official-key briefing separation: self-hosted gateway and agent
				// platform tokens (LiteLLM/New-API/One-API/Dify/Open WebUI/etc.) are
				// not reported as official vendor loot, and ambiguous tokens are not
				// promoted into briefings until classified.
				if origin == verifier.KeyOriginGateway || origin == verifier.KeyOriginAgentPlatform || origin == verifier.KeyOriginUnknown {
					continue
				}
				verifyStatus := "observed_usable"
				switch lv {
				case "live":
					verifyStatus = "retest_verified"
				case "limited":
					verifyStatus = "limited_usable"
				}
				if billingTier != "" && metric == "" {
					metric = billingTier
				}
				if quotaNote == "" {
					quotaNote = metric
				}
				if verifierKey == "" {
					verifierKey = verifiedBy
				}
				kind := "api_key"
				if origin == verifier.KeyOriginCloudIAM {
					kind = "token"
				}
				_ = actualReq
				_ = actualResp
				it := VerifiedLootItem{
					FindingID:        &fid,
					SourceFindingIDs: []int64{fid},
					Category:         cat,
					Provider:         prov,
					Origin:           origin,
					Kind:             kind,
					Title:            title,
					Target:           target,
					SecretPlain:      secCopy.Secret,
					Capability:       truncateStr(f.Summary, 240),
					QuotaNote:        quotaNote,
					VerifyCmd:        vcmd,
					VerifyStatus:     verifyStatus,
					VerifyProof:      localizeProof(verifyProof, f),
					Liveness:         lv,
					ValueTier:        tier,
					VerifierID:       verifierKey,
					SnapshotIDs:      snapIDs,
					Valuation:        valuation,
				}
				merge(it, sha)
			}
			continue
		}

		// No extracted secret: only funnel-usable non-key loot (verified/observed
		// exposure or confirmed finding with POE) reaches the briefing.
		lv, tier, verifierKey := resolveLootLivenessAndTier(f, run, false, poeCount)
		if lootStageForLiveness(lv) != "usable" {
			continue
		}
		if !funnelConfirmed && !runConfirmed {
			continue
		}
		cat, prov, origin := ClassifyLootProviderAndCategoryDetailed(f, run, nil, target)
		if origin == verifier.KeyOriginGateway || origin == verifier.KeyOriginAgentPlatform || origin == verifier.KeyOriginUnknown {
			continue
		}
		runVerdict := ""
		if run != nil {
			runVerdict = run.Verdict
		}
		qual, _, _, _, _, _, _ := effectiveLootQualification(
			f, run, nil, lv, runVerdict, tier, cat, prov, origin, "", poeCount > 0 || f.PoELevel >= 3, poeCount,
		)
		if qual != "qualified" {
			continue
		}
		verifyStatus := "observed_usable"
		switch lv {
		case "live":
			verifyStatus = "retest_verified"
		case "limited":
			verifyStatus = "limited_usable"
		}
		verifyProof := strings.TrimSpace(f.VerificationNote)
		quotaNote := ""
		var valuation map[string]any
		if run != nil {
			if run.Reason != "" {
				verifyProof = run.Reason
			}
			if run.ValueTier != "" {
				tier = run.ValueTier
			}
			if run.VerifierKey != "" {
				verifierKey = run.VerifierKey
			}
			if len(run.Metadata) > 0 {
				valuation = run.Metadata
				if q, ok := run.Metadata["quota_note"].(string); ok {
					quotaNote = q
				}
			}
		}
		vcmd := boundVerifyCmd
		if vcmd == "" && target != "" {
			vcmd = fmt.Sprintf("curl -isk %q", target)
		}
		kind := classifyLootKind(f, "")
		it := VerifiedLootItem{
			FindingID:        &fid,
			SourceFindingIDs: []int64{fid},
			Category:         cat,
			Provider:         prov,
			Origin:           origin,
			Kind:             kind,
			Title:            title,
			Target:           target,
			Capability:       truncateStr(f.Summary, 240),
			QuotaNote:        quotaNote,
			VerifyCmd:        vcmd,
			VerifyStatus:     verifyStatus,
			VerifyProof:      localizeProof(verifyProof, f),
			Liveness:         lv,
			ValueTier:        tier,
			VerifierID:       verifierKey,
			SnapshotIDs:      snapIDs,
			Valuation:        valuation,
		}
		items = append(items, it)
	}
	return items
}

func classifyLootKind(f *DBFinding, secretPlain string) string {
	hay := strings.ToLower(f.Name + " " + f.VulnClass + " " + f.Summary)
	switch {
	case secretPlain != "" || strings.Contains(hay, "api key") || strings.Contains(hay, "apikey") || strings.Contains(hay, "sk-"):
		return "api_key"
	case strings.Contains(hay, "password") || strings.Contains(hay, "credential") || strings.Contains(hay, "口令") || strings.Contains(hay, "密码"):
		return "credential"
	case strings.Contains(hay, "token") || strings.Contains(hay, "jwt") || strings.Contains(hay, "cookie") || strings.Contains(hay, "session"):
		return "token"
	case strings.Contains(hay, "admin") || strings.Contains(hay, "后台") || strings.Contains(hay, "控制台") || strings.Contains(hay, "rce"):
		return "admin_access"
	case strings.Contains(hay, "sql") || strings.Contains(hay, "redis") || strings.Contains(hay, "mongo") || strings.Contains(hay, "postgres") || strings.Contains(hay, "数据库"):
		return "database"
	default:
		return "endpoint"
	}
}

func truncateStr(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func BuildDeterministicLivingBriefing(in *BriefingInputs, audience string) *ActionReport {
	return BuildDeterministicLivingBriefingLang(in, audience, "")
}

func BuildDeterministicLivingBriefingLang(in *BriefingInputs, audience, langCode string) *ActionReport {
	loot := ExtractDeterministicLootLang(in.Findings, in.Runs, in.Bindings, langCode)
	return buildLivingBriefingWithLoot(in, audience, langCode, loot)
}

func buildLivingBriefingWithLoot(in *BriefingInputs, audience, langCode string, loot []VerifiedLootItem) *ActionReport {
	d := actionReportDictFor(langCode)
	liveCount, limitedCount, unverifiedCount := 0, 0, 0
	var snapSet = map[string]bool{}
	var snapIDs []string
	for _, it := range loot {
		switch it.VerifyStatus {
		case "retest_verified":
			liveCount++
		case "limited_usable":
			limitedCount++
		default:
			unverifiedCount++
		}
		for _, sid := range it.SnapshotIDs {
			if !snapSet[sid] {
				snapSet[sid] = true
				snapIDs = append(snapIDs, sid)
			}
		}
	}

	assetIDs := make([]int64, 0, len(in.Assets))
	highAssets := 0
	for _, a := range in.Assets {
		if a.ID > 0 {
			assetIDs = append(assetIDs, a.ID)
		}
		if a.TriageScore >= 70 {
			highAssets++
		}
	}
	// Asset membership matters to a revision, last-seen order does not.
	slices.Sort(assetIDs)

	whatIsIt := fmt.Sprintf(d.WhatIsItActiveFmt,
		len(in.Findings), len(in.Assets), highAssets, len(loot), liveCount, limitedCount, unverifiedCount)
	if len(loot) == 0 && len(in.Findings) == 0 {
		whatIsIt = fmt.Sprintf(d.WhatIsItEmptyFmt, len(in.Assets), highAssets)
	}

	whatCanItDo := d.WhatCanItDoDefault
	if in.RiskLevel == "critical" || in.RiskLevel == "high" {
		whatCanItDo = d.WhatCanItDoHigh
	}

	howToUse := d.HowToUseDefault
	if len(loot) > 0 && loot[0].VerifyCmd != "" {
		howToUse = fmt.Sprintf(d.HowToUseCmdFmt, loot[0].VerifyCmd)
	}

	nextSteps := d.NextStepsDefault
	if validReportAudience(audience) == "bug_bounty" {
		nextSteps = d.NextStepsBugBounty
	}

	cvssVec, cvssScore := defaultCVSSForSeverity(in.RiskLevel, "P0")
	var fidPtr *int64
	if len(in.Findings) == 1 && in.FindingIDOnly() {
		fid := in.Findings[0].ID
		fidPtr = &fid
	}
	rep := &ActionReport{
		FindingID:      fidPtr,
		TaskID:         in.TaskID,
		Title:          in.DefaultTitle,
		Audience:       validReportAudience(audience),
		Severity:       in.RiskLevel,
		ScopeKey:       in.ScopeKey,
		ScopeStats:     in.ScopeStats,
		RiskLevel:      in.RiskLevel,
		AssetCount:     len(in.Assets),
		FindingCount:   len(in.Findings),
		AssetIDs:       assetIDs,
		LootItems:      loot,
		WhatIsIt:       whatIsIt,
		WhatCanItDo:    whatCanItDo,
		HowToUse:       howToUse,
		NextSteps:      nextSteps,
		GeneratedBy:    "briefing-auto",
		Revision:       1,
		CVSSVector:     cvssVec,
		CVSSScore:      cvssScore,
		ReproductionMD: howToUse,
		ImpactMD:       whatCanItDo,
		RemediationMD:  nextSteps,
		POESnapshotIDs: snapIDs,
		Status:         "unread",
	}
	rep.BodyMD = RenderLivingBriefingMarkdownLang(rep, langCode)
	return rep
}

func (in *BriefingInputs) FindingIDOnly() bool {
	return in.SelectedFindingID != nil || strings.HasPrefix(in.ScopeKey, "finding:")
}

func RenderLivingBriefingMarkdown(r *ActionReport) string {
	return RenderLivingBriefingMarkdownLang(r, "")
}

func RenderLivingBriefingMarkdownLang(r *ActionReport, langCode string) string {
	d := actionReportDictFor(langCode)
	var b strings.Builder
	fmt.Fprintf(&b, d.BriefingHeaderFmt, r.Title, strings.ToUpper(r.RiskLevel), max(1, r.Revision))
	if r.ChangeSummary != "" {
		fmt.Fprintf(&b, d.ChangeSummaryQuoteFmt, r.ChangeSummary)
	}
	if len(r.LootItems) > 0 {
		b.WriteString(d.LootSectionH2)
		for idx, it := range r.LootItems {
			tier := it.ValueTier
			if tier != "" {
				tier = "[" + tier + "] "
			}
			fmt.Fprintf(&b, "### %d. %s[%s] %s\n", idx+1, tier, d.verifyStatusLabel(it.VerifyStatus), it.Title)
			if it.Target != "" {
				fmt.Fprintf(&b, d.LootTargetLineFmt, it.Target)
			}
			if it.QuotaNote != "" {
				fmt.Fprintf(&b, d.LootQuotaLineFmt, it.QuotaNote)
			}
			if it.SecretPlain != "" {
				fmt.Fprintf(&b, d.LootSecretLineFmt, it.SecretPlain)
			}
			if it.Capability != "" {
				fmt.Fprintf(&b, d.LootCapabilityLineFmt, it.Capability)
			}
			if it.VerifyProof != "" {
				fmt.Fprintf(&b, d.LootProofLineFmt, it.VerifyProof)
			}
			if it.VerifyCmd != "" {
				fmt.Fprintf(&b, d.LootVerifyCmdLineFmt, it.VerifyCmd)
			}
			b.WriteString("\n")
		}
	}
	fmt.Fprintf(&b, "## %s\n\n%s\n\n## %s\n\n%s\n\n", d.WhatIsItH2, r.WhatIsIt, d.WhatCanItDoH2, r.WhatCanItDo)
	if strings.TrimSpace(r.HowToUse) != "" {
		fmt.Fprintf(&b, "## %s\n\n%s\n\n", d.HowToUseH2, strings.TrimSpace(r.HowToUse))
	}
	fmt.Fprintf(&b, "## %s\n\n%s\n", d.NextStepsH2, r.NextSteps)
	return b.String()
}

const actionReportCols = `id, finding_id, task_id, title, audience, severity, cvss_vector, cvss_score::float8, reproduction_md, impact_md, remediation_md, body_md, poe_snapshot_ids, status, scope_key, risk_level, asset_count, finding_count, asset_ids, loot_items, what_is_it, what_can_it_do, how_to_use, next_steps, generated_by, revision, change_summary, history, created_at, updated_at, scope_stats`

func scanActionReport(sc interface{ Scan(...any) error }) (*ActionReport, error) {
	var r ActionReport
	var fid, tid sql.NullInt64
	var snapsRaw, assetIDsRaw, lootRaw, histRaw, statsRaw []byte
	if err := sc.Scan(
		&r.ID, &fid, &tid, &r.Title, &r.Audience, &r.Severity, &r.CVSSVector, &r.CVSSScore,
		&r.ReproductionMD, &r.ImpactMD, &r.RemediationMD, &r.BodyMD, &snapsRaw, &r.Status,
		&r.ScopeKey, &r.RiskLevel, &r.AssetCount, &r.FindingCount, &assetIDsRaw, &lootRaw,
		&r.WhatIsIt, &r.WhatCanItDo, &r.HowToUse, &r.NextSteps, &r.GeneratedBy, &r.Revision,
		&r.ChangeSummary, &histRaw, &r.CreatedAt, &r.UpdatedAt, &statsRaw,
	); err != nil {
		return nil, err
	}
	if len(statsRaw) > 0 {
		if err := json.Unmarshal(statsRaw, &r.ScopeStats); err != nil {
			return nil, err
		}
	}
	if fid.Valid {
		v := fid.Int64
		r.FindingID = &v
	}
	if tid.Valid {
		v := tid.Int64
		r.TaskID = &v
	}
	r.POESnapshotIDs = []string{}
	if len(snapsRaw) > 0 {
		_ = json.Unmarshal(snapsRaw, &r.POESnapshotIDs)
	}
	r.AssetIDs = []int64{}
	if len(assetIDsRaw) > 0 {
		_ = json.Unmarshal(assetIDsRaw, &r.AssetIDs)
	}
	r.LootItems = []VerifiedLootItem{}
	if len(lootRaw) > 0 {
		_ = json.Unmarshal(lootRaw, &r.LootItems)
	}
	r.History = []ActionReportRevision{}
	if len(histRaw) > 0 {
		_ = json.Unmarshal(histRaw, &r.History)
	}
	if strings.TrimSpace(r.RiskLevel) == "" {
		r.RiskLevel = r.Severity
	}
	if r.Revision <= 0 {
		r.Revision = 1
	}
	return &r, nil
}

func marshalJSONOrDefault(v any, fallback string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return fallback
	}
	return string(b)
}

// Apply the same defaults before comparing, inserting or updating a report.
func prepareActionReport(in *ActionReport, defaultStatus string) (*ActionReport, error) {
	if in == nil || strings.TrimSpace(in.Title) == "" {
		return nil, errors.New("title is required")
	}
	r := *in
	r.Title = strings.TrimSpace(r.Title)
	r.ScopeKey = strings.TrimSpace(r.ScopeKey)
	r.Audience = validReportAudience(r.Audience)
	r.Severity = strings.ToLower(strings.TrimSpace(r.Severity))
	r.Status = cmp.Or(ValidActionReportStatus(r.Status), defaultStatus)
	r.RiskLevel = cmp.Or(strings.ToLower(strings.TrimSpace(r.RiskLevel)), r.Severity, "medium")
	r.Revision = max(1, r.Revision)
	r.GeneratedBy = cmp.Or(strings.TrimSpace(r.GeneratedBy), "auto")
	return &r, nil
}

func (d *DB) CreateActionReport(in *ActionReport) (*ActionReport, error) {
	r, err := prepareActionReport(in, "draft")
	if err != nil {
		return nil, err
	}
	return insertActionReport(d, r)
}

func insertActionReport(d interface{ QueryRow(string, ...any) *sql.Row }, r *ActionReport) (*ActionReport, error) {
	row := d.QueryRow(`
INSERT INTO action_reports(
    finding_id, task_id, title, audience, severity, cvss_vector, cvss_score,
    reproduction_md, impact_md, remediation_md, body_md, poe_snapshot_ids, status,
    scope_key, risk_level, asset_count, finding_count, asset_ids, loot_items,
    what_is_it, what_can_it_do, how_to_use, next_steps, generated_by, revision, change_summary, history,scope_stats
) VALUES (
    $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13,
    $14,$15,$16,$17,$18::jsonb,$19::jsonb,$20,$21,$22,$23,$24,$25,$26,$27::jsonb,$28::jsonb
) RETURNING `+actionReportCols,
		r.FindingID, r.TaskID, r.Title, r.Audience, r.Severity, r.CVSSVector, r.CVSSScore,
		r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD, marshalJSONOrDefault(r.POESnapshotIDs, "[]"), r.Status,
		r.ScopeKey, r.RiskLevel, r.AssetCount, r.FindingCount,
		marshalJSONOrDefault(r.AssetIDs, "[]"), marshalJSONOrDefault(r.LootItems, "[]"),
		r.WhatIsIt, r.WhatCanItDo, r.HowToUse, r.NextSteps, r.GeneratedBy, r.Revision, r.ChangeSummary,
		marshalJSONOrDefault(r.History, "[]"), marshalJSONOrDefault(r.ScopeStats, "null"),
	)
	return scanActionReport(row)
}

// IsFindingReport distinguishes a single finding document from a briefing
// scoped to a selection of one finding. They have different Markdown formats.
func (r *ActionReport) IsFindingReport() bool {
	return r.GeneratedBy == "finding-auto" || r.GeneratedBy == "finding-llm"
}

// Compare the generated content at the stored revision. Refreshing a report
// must not by itself change its history, inbox status or modification time.
func (r ActionReport) matchesStoredReport(stored *ActionReport, langCode string) (bool, error) {
	r.ID, r.CreatedAt, r.UpdatedAt = stored.ID, stored.CreatedAt, stored.UpdatedAt
	r.Revision, r.ChangeSummary, r.History = stored.Revision, stored.ChangeSummary, stored.History
	r.Status, r.SynthesisNote = stored.Status, ""
	if !r.IsFindingReport() {
		r.BodyMD = RenderLivingBriefingMarkdownLang(&r, langCode)
	}
	// The database stores empty arrays for absent collections.
	if r.AssetIDs == nil {
		r.AssetIDs = []int64{}
	}
	if r.POESnapshotIDs == nil {
		r.POESnapshotIDs = []string{}
	}
	if r.LootItems == nil {
		r.LootItems = []VerifiedLootItem{}
	}
	candidate, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	previous, err := json.Marshal(stored)
	return bytes.Equal(candidate, previous), err
}

// UpsertLivingActionReport maintains one active report per scope and audience.
func (d *DB) UpsertLivingActionReport(r *ActionReport) (*ActionReport, error) {
	return d.UpsertLivingActionReportLang(r, "")
}

// UpsertLivingActionReportLang records a new revision only when content changes.
func (d *DB) UpsertLivingActionReportLang(in *ActionReport, langCode string) (*ActionReport, error) {
	r, err := prepareActionReport(in, "unread")
	if err != nil {
		return nil, err
	}
	dict := actionReportDictFor(langCode)
	if r.ScopeKey == "" {
		return nil, ErrBriefingScope
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Serialize first creation as well as updates, preserving distinct audiences.
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "action_report:"+r.ScopeKey+":"+r.Audience); err != nil {
		return nil, err
	}
	existing, err := scanActionReport(tx.QueryRow(`SELECT `+actionReportCols+` FROM action_reports
 WHERE scope_key=$1 AND audience=$2 AND status <> 'archived' ORDER BY id DESC LIMIT 1 FOR UPDATE`, r.ScopeKey, r.Audience))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if existing != nil {
		same, err := r.matchesStoredReport(existing, langCode)
		if err != nil {
			return nil, err
		}
		if same {
			return existing, tx.Commit()
		}
		prevRev := max(1, existing.Revision)
		nextRev := prevRev + 1
		deltaLoot := len(r.LootItems) - len(existing.LootItems)
		deltaSign := fmt.Sprintf("%+d", deltaLoot)
		if deltaLoot == 0 {
			deltaSign = dict.DeltaZeroLabel
		}
		r.Revision = nextRev
		r.ChangeSummary = fmt.Sprintf(dict.VNChangeSummaryFmt, nextRev, len(r.LootItems), deltaSign, r.FindingCount)
		hist := append([]ActionReportRevision(nil), existing.History...)
		hist = append(hist, ActionReportRevision{
			Revision:      prevRev,
			Title:         existing.Title,
			ChangeSummary: existing.ChangeSummary,
			FindingCount:  existing.FindingCount,
			LootCount:     len(existing.LootItems),
			UpdatedAt:     existing.UpdatedAt.UTC().Format(time.RFC3339),
		})
		if len(hist) > 20 {
			hist = hist[len(hist)-20:]
		}
		r.History = hist
		if r.IsFindingReport() {
			r.Status = "final"
		} else {
			r.Status = "unread"
			r.BodyMD = RenderLivingBriefingMarkdownLang(r, langCode)
		}

		row := tx.QueryRow(`
UPDATE action_reports SET
    finding_id=$2, task_id=$3, title=$4, audience=$5, severity=$6, cvss_vector=$7, cvss_score=$8,
    reproduction_md=$9, impact_md=$10, remediation_md=$11, body_md=$12, poe_snapshot_ids=$13::jsonb, status=$28,
    risk_level=$14, asset_count=$15, finding_count=$16, asset_ids=$17::jsonb, loot_items=$18::jsonb,
    what_is_it=$19, what_can_it_do=$20, how_to_use=$21, next_steps=$22, generated_by=$23,
    revision=$24, change_summary=$25, history=$26::jsonb,scope_stats=$27::jsonb
WHERE id=$1 RETURNING `+actionReportCols,
			existing.ID, r.FindingID, r.TaskID, r.Title, r.Audience, r.Severity, r.CVSSVector, r.CVSSScore,
			r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD, marshalJSONOrDefault(r.POESnapshotIDs, "[]"),
			r.RiskLevel, r.AssetCount, r.FindingCount, marshalJSONOrDefault(r.AssetIDs, "[]"), marshalJSONOrDefault(r.LootItems, "[]"),
			r.WhatIsIt, r.WhatCanItDo, r.HowToUse, r.NextSteps, r.GeneratedBy,
			r.Revision, r.ChangeSummary, marshalJSONOrDefault(r.History, "[]"), marshalJSONOrDefault(r.ScopeStats, "null"), r.Status,
		)
		saved, err := scanActionReport(row)
		if err != nil {
			return nil, err
		}
		return saved, tx.Commit()
	}
	r.Revision = 1
	if strings.TrimSpace(r.ChangeSummary) == "" {
		r.ChangeSummary = fmt.Sprintf(dict.V1ChangeSummaryFmt, len(r.LootItems), r.FindingCount)
	}
	if !r.IsFindingReport() {
		r.BodyMD = RenderLivingBriefingMarkdownLang(r, langCode)
	}
	saved, err := insertActionReport(tx, r)
	if err != nil {
		return nil, err
	}
	return saved, tx.Commit()
}

func (d *DB) ListActionReports(findingID int64, limit int) ([]*ActionReport, error) {
	return d.ListActionReportsFiltered(0, findingID, "", "", limit)
}

func (d *DB) ListActionReportsFiltered(taskID, findingID int64, status, riskLevel string, limit int) ([]*ActionReport, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT ` + actionReportCols + ` FROM action_reports WHERE 1=1`
	var args []any
	if taskID > 0 {
		args = append(args, taskID)
		q += fmt.Sprintf(` AND task_id=$%d`, len(args))
	}
	if findingID > 0 {
		args = append(args, findingID)
		q += fmt.Sprintf(` AND finding_id=$%d`, len(args))
	}
	if st := ValidActionReportStatus(status); st != "" {
		args = append(args, st)
		q += fmt.Sprintf(` AND status=$%d`, len(args))
	}
	if rk := strings.ToLower(strings.TrimSpace(riskLevel)); rk != "" {
		args = append(args, rk)
		q += fmt.Sprintf(` AND risk_level=$%d`, len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(` ORDER BY updated_at DESC, id DESC LIMIT $%d`, len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ActionReport{}
	for rows.Next() {
		r, err := scanActionReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) ActionReportCounts(taskID int64) (map[string]int, error) {
	where := ""
	var args []any
	if taskID > 0 {
		args = append(args, taskID)
		where = "WHERE task_id=$1"
	}
	counts := map[string]int{"total": 0, "unread": 0, "read": 0, "archived": 0}
	rows, err := d.Query(`SELECT status, COUNT(*) FROM action_reports `+where+` GROUP BY status`, args...)
	if err != nil {
		return counts, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return counts, err
		}
		counts["total"] += cnt
		switch st {
		case "unread":
			counts["unread"] += cnt
		case "archived":
			counts["archived"] += cnt
		default:
			counts["read"] += cnt
		}
	}
	return counts, rows.Err()
}

func (d *DB) SetActionReportStatus(id int64, status string) (*ActionReport, error) {
	st := ValidActionReportStatus(status)
	if st == "" {
		return nil, fmt.Errorf("invalid action report status %q", status)
	}
	row := d.QueryRow(`UPDATE action_reports SET status=$2 WHERE id=$1 RETURNING `+actionReportCols, id, st)
	r, err := scanActionReport(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func (d *DB) GetActionReport(id int64) (*ActionReport, error) {
	r, err := scanActionReport(d.QueryRow(`SELECT `+actionReportCols+` FROM action_reports WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// Detach a hand-edited document from automatic refresh. A status change or
// an unchanged save keeps the original scope and its update history.
func (d *DB) UpdateActionReport(r *ActionReport) (*ActionReport, error) {
	if r == nil || r.ID <= 0 {
		return nil, errors.New("invalid report id")
	}
	row := d.QueryRow(`
UPDATE action_reports SET title=$2, audience=$3, severity=$4, cvss_vector=$5, cvss_score=$6,
    reproduction_md=$7, impact_md=$8, remediation_md=$9, body_md=$10, status=$11,
    scope_key=CASE WHEN (title,audience,severity,cvss_vector,cvss_score,reproduction_md,impact_md,remediation_md,body_md)
        IS DISTINCT FROM ($2,$3,$4,$5,$6,$7,$8,$9,$10) THEN '' ELSE scope_key END
WHERE id=$1 RETURNING `+actionReportCols,
		r.ID, r.Title, validReportAudience(r.Audience), r.Severity, r.CVSSVector, r.CVSSScore,
		r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD, r.Status,
	)
	res, err := scanActionReport(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return res, err
}

func (d *DB) DeleteActionReport(id int64) error {
	_, err := d.Exec(`DELETE FROM action_reports WHERE id=$1`, id)
	return err
}
