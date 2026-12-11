package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

type VerifiedLootItem struct {
	FindingID        *int64         `json:"finding_id,omitempty"`
	SourceFindingIDs []int64        `json:"source_finding_ids,omitempty"`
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
// report tailored to audience (bug_bounty | blue_team | executive).
func BuildActionReportFromFinding(f *DBFinding, bindings []FindingTrafficBinding, latestRun *VerificationRun, audience string) *ActionReport {
	aud := validReportAudience(audience)
	title := strings.TrimSpace(f.Name)
	if title == "" {
		title = strings.TrimSpace(f.VulnClass)
	}
	if title == "" {
		title = fmt.Sprintf("Finding #%d", f.ID)
	}
	cvssVec, cvssScore := defaultCVSSForSeverity(f.Severity, f.ValueTier)

	var poeIDs []string
	var repro strings.Builder
	if f.Summary != "" {
		repro.WriteString("### Summary\n\n" + f.Summary + "\n\n")
	}
	if f.Evidence != "" {
		repro.WriteString("### Raw Evidence\n\n```\n" + f.Evidence + "\n```\n\n")
	}
	if latestRun != nil {
		fmt.Fprintf(&repro, "### Automated Verification (V2 Funnel)\n\n- **Verifier**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **Request**: `%s`\n- **Response Status**: `%d`\n- **Outcome**: %s\n\n",
			latestRun.VerifierKey, latestRun.GateStage, latestRun.Verdict, latestRun.Liveness, latestRun.ValueTier,
			latestRun.RequestSummary, latestRun.ResponseStatus, latestRun.Reason)
	}
	if len(bindings) > 0 {
		repro.WriteString("### Proof-of-Execution (POE) Traffic Snapshots\n\n")
		for _, b := range bindings {
			poeIDs = append(poeIDs, b.SnapshotID)
			fmt.Fprintf(&repro, "- `%s` (%s): `%s %s` -> HTTP %d\n", b.SnapshotID, b.Role, b.Snapshot.Method, b.Snapshot.URL, b.Snapshot.Status)
		}
		repro.WriteString("\n")
	}

	var impact strings.Builder
	switch aud {
	case "executive":
		fmt.Fprintf(&impact, "Severity **%s** (CVSS %.1f, Tier %s). Confirmed exposure risks direct unauthorized access, credential/quota abuse, or data exfiltration across internet-facing infrastructure.", strings.ToUpper(f.Severity), cvssScore, f.ValueTier)
	case "blue_team":
		fmt.Fprintf(&impact, "SOC/Blue-Team triage priority **%s** (CVSS `%s`, %.1f). Search WAF, API gateway, and provider audit logs for anomalous calls matching bound POE endpoints above and rotate impacted secrets immediately.", strings.ToUpper(f.Severity), cvssVec, cvssScore)
	default:
		fmt.Fprintf(&impact, "**Severity**: %s (`%s`, score %.1f) · **PoE Level**: %d\n\n%s", strings.ToUpper(f.Severity), cvssVec, cvssScore, f.PoELevel, f.Summary)
	}

	remediation := "- Restrict network access / enforce strong authentication and authorization checks at the boundary.\n- Rotate and revoke any exposed credentials or tokens immediately and audit downstream provider logs.\n- Re-run verification via the SAFEGUARD V2 Funnel (`POST /api/findings/" + fmt.Sprintf("%d", f.ID) + "/verify`) to confirm remediation."
	if aud == "blue_team" {
		remediation += "\n- Add SIEM detection rules for the offending request signatures and verify no persistence backdoors remain."
	}

	body := fmt.Sprintf("# %s\n\n- **Audience**: %s\n- **Severity**: %s (%.1f `%s`)\n- **Funnel Verdict**: %s\n\n## Reproduction & POE\n\n%s## Impact\n\n%s\n\n## Remediation\n\n%s\n",
		title, aud, strings.ToUpper(f.Severity), cvssScore, cvssVec, f.FunnelVerdict, repro.String(), impact.String(), remediation)

	var runMap map[int64]*VerificationRun
	if latestRun != nil {
		runMap = map[int64]*VerificationRun{f.ID: latestRun}
	}
	bindMap := map[int64][]FindingTrafficBinding{f.ID: bindings}
	loot := ExtractDeterministicLoot([]*DBFinding{f}, runMap, bindMap)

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
		HowToUse:       repro.String(),
		NextSteps:      remediation,
		GeneratedBy:    "finding-auto",
		Revision:       1,
		ChangeSummary:  "v1 · 基于单漏洞 POE 证据生成",
		CVSSVector:     cvssVec,
		CVSSScore:      cvssScore,
		ReproductionMD: repro.String(),
		ImpactMD:       impact.String(),
		RemediationMD:  remediation,
		BodyMD:         body,
		POESnapshotIDs: poeIDs,
		Status:         "final",
	}
	return rep
}

var (
	secretTokenRe = regexp.MustCompile(`(?i)\b(sk-[A-Za-z0-9_-]{16,}|gh[ps]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AIza[0-9A-Za-z_-]{20,}|AKIA[0-9A-Z]{16}|glpat-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{16,})\b`)
	urlInTextRe   = regexp.MustCompile(`https?://[^\s"'` + "`" + `<>)]+`)
)

// IsNegativeConclusionFinding filters out informational negative hypotheses ("全部失效", "无泄露", etc.).
func IsNegativeConclusionFinding(f *DBFinding) bool {
	if f == nil {
		return false
	}
	sev := strings.ToLower(strings.TrimSpace(f.Severity))
	if sev != "info" && sev != "low" {
		return false
	}
	hay := strings.ToLower(f.Name + " " + f.Summary)
	neg := []string{
		"全部失效", "攻击面不存在", "均需鉴权", "无泄露", "无明文", "仍空白", "无可用",
		"占位符模板", "非漏洞", "0 硬编码", "未发现明文", "no leak", "placeholder", "not vulnerable",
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
	case "fixed", "false_positive", "ignored":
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
	ScopeKey   string
	TaskID     *int64
	TaskTitle  string
	TaskGoal   string
	Assets     []*Asset
	Findings   []*DBFinding
	Runs       map[int64]*VerificationRun
	Bindings   map[int64][]FindingTrafficBinding
	RiskLevel  string
	DefaultTitle string
}

func (d *DB) AssembleLivingBriefingInputs(taskID, companyID int64, findingIDs []int64, customTitle string) (*BriefingInputs, error) {
	in := &BriefingInputs{
		Runs:     map[int64]*VerificationRun{},
		Bindings: map[int64][]FindingTrafficBinding{},
	}
	switch {
	case len(findingIDs) == 1 && findingIDs[0] > 0:
		in.ScopeKey = fmt.Sprintf("finding:%d", findingIDs[0])
	case taskID > 0:
		tid := taskID
		in.TaskID = &tid
		in.ScopeKey = fmt.Sprintf("task:%d", taskID)
		if t, err := d.GetTask(taskID); err == nil && t != nil {
			in.TaskTitle = strings.TrimSpace(t.Name)
			if in.TaskTitle == "" {
				in.TaskTitle = strings.TrimSpace(t.Description)
			}
			in.TaskGoal = strings.TrimSpace(t.Goal)
		}
	case companyID > 0:
		in.ScopeKey = fmt.Sprintf("company:%d", companyID)
	default:
		in.ScopeKey = "global"
	}

	var all []*DBFinding
	var err error
	if len(findingIDs) > 0 {
		for _, fid := range findingIDs {
			if fid <= 0 {
				continue
			}
			f, ferr := d.GetFinding(fid)
			if ferr == nil && f != nil {
				all = append(all, f)
			}
		}
	} else {
		flt := FindingFilter{Sort: "severity"}
		if taskID > 0 {
			flt.TaskID = fmt.Sprintf("%d", taskID)
		}
		if companyID > 0 {
			flt.Company = fmt.Sprintf("%d", companyID)
		}
		all, err = d.ListFindingsFiltered(flt, 300)
		if err != nil {
			return nil, err
		}
	}

	if runs, rerr := d.ListVerificationRuns(taskID, 0, "", 300); rerr == nil {
		for _, r := range runs {
			if r.FindingID != nil {
				if _, exists := in.Runs[*r.FindingID]; !exists {
					in.Runs[*r.FindingID] = r
				}
			}
		}
	}

	assetIDSet := map[int64]bool{}
	var active []*DBFinding
	for _, f := range all {
		st := strings.ToLower(strings.TrimSpace(f.Status))
		if st == "false_positive" || st == "ignored" || st == "fixed" {
			continue
		}
		if strings.EqualFold(f.FunnelVerdict, "rejected") {
			continue
		}
		if r := in.Runs[f.ID]; r == nil {
			if singleRuns, srerr := d.ListVerificationRuns(0, f.ID, "", 1); srerr == nil && len(singleRuns) > 0 {
				in.Runs[f.ID] = singleRuns[0]
			}
		}
		if ft, ferr := FindingTrafficForRead(d, f.ID); ferr == nil && ft != nil && len(ft.Bindings) > 0 {
			in.Bindings[f.ID] = ft.Bindings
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
		if assets, aerr := d.Assets().GetByIDs(ids); aerr == nil {
			in.Assets = assets
		}
	} else if taskID > 0 {
		if assets, aerr := d.Assets().QueryByTask(taskID, "service", 80, 0); aerr == nil {
			in.Assets = assets
		}
	}

	in.RiskLevel = maxRiskForFindings(active)
	if strings.TrimSpace(customTitle) != "" {
		in.DefaultTitle = strings.TrimSpace(customTitle)
	} else if in.TaskTitle != "" {
		in.DefaultTitle = in.TaskTitle + " · 战利品与行动简报"
	} else if companyID > 0 {
		in.DefaultTitle = fmt.Sprintf("公司 #%d 攻击面战果简报", companyID)
	} else {
		in.DefaultTitle = "全局可用战利品与实战简报"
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

func FindingTrafficForRead(d *DB, findingID int64) (*FindingTraffic, error) {
	var out *FindingTraffic
	err := d.WithEvidenceTx(context.Background(), func(tx *sql.Tx) error {
		ft, ferr := FindingTrafficTx(tx, findingID)
		out = ft
		return ferr
	})
	return out, err
}

func ExtractDeterministicLoot(findings []*DBFinding, runs map[int64]*VerificationRun, bindings map[int64][]FindingTrafficBinding) []VerifiedLootItem {
	items := []VerifiedLootItem{}
	for _, f := range findings {
		if IsNegativeConclusionFinding(f) {
			continue
		}
		run := runs[f.ID]
		bs := bindings[f.ID]

		target := ""
		var snapIDs []string
		verifyCmd := ""
		for _, b := range bs {
			snapIDs = append(snapIDs, b.SnapshotID)
			if target == "" && b.Snapshot.URL != "" {
				target = b.Snapshot.URL
			}
			if verifyCmd == "" && b.Snapshot.URL != "" {
				m := strings.ToUpper(strings.TrimSpace(b.Snapshot.Method))
				if m == "" {
					m = "GET"
				}
				verifyCmd = fmt.Sprintf("curl -isk -X %s %q", m, b.Snapshot.URL)
			}
		}
		if target == "" {
			if m := urlInTextRe.FindString(f.Evidence + " " + f.Summary); m != "" {
				target = m
			}
		}
		secretPlain := ""
		if m := secretTokenRe.FindString(f.Evidence + "\n" + f.Summary); m != "" {
			secretPlain = m
		}
		kind := classifyLootKind(f, secretPlain)
		liveness := ""
		tier := strings.ToUpper(strings.TrimSpace(f.ValueTier))
		verifierKey := f.VerifierKey
		verifyStatus := "observed_usable"
		verifyProof := strings.TrimSpace(f.VerificationNote)
		quotaNote := ""
		var valuation map[string]any

		if run != nil {
			liveness = run.Liveness
			if run.ValueTier != "" {
				tier = run.ValueTier
			}
			if run.VerifierKey != "" {
				verifierKey = run.VerifierKey
			}
			if run.Reason != "" {
				verifyProof = run.Reason
			}
			if len(run.Metadata) > 0 {
				valuation = run.Metadata
				if q, ok := run.Metadata["quota_note"].(string); ok {
					quotaNote = q
				}
			}
			switch strings.ToLower(run.Liveness) {
			case "live":
				verifyStatus = "retest_verified"
			case "limited":
				verifyStatus = "limited_usable"
			case "revoked", "exhausted":
				verifyStatus = "invalid"
			}
		} else if f.VerificationStatus == "verified" || strings.EqualFold(f.FunnelVerdict, "confirmed") {
			verifyStatus = "retest_verified"
		} else if f.Status == "pending" && f.PoELevel == 0 && len(bs) == 0 {
			verifyStatus = "unverified"
		}

		// Only surface findings that are confirmed/live, have POE traffic, or hold concrete credentials/high-severity impact.
		if verifyStatus == "unverified" && secretPlain == "" && strings.ToLower(f.Severity) != "critical" && strings.ToLower(f.Severity) != "high" {
			continue
		}

		if verifyCmd == "" && target != "" {
			verifyCmd = fmt.Sprintf("curl -isk %q", target)
		}
		if verifyProof == "" {
			verifyProof = truncateStr(f.Evidence, 260)
		}
		if verifyProof == "" {
			verifyProof = truncateStr(f.Summary, 200)
		}
		title := strings.TrimSpace(f.Name)
		if title == "" {
			title = strings.TrimSpace(f.VulnClass)
		}
		if title == "" {
			title = fmt.Sprintf("Finding #%d", f.ID)
		}
		fid := f.ID
		items = append(items, VerifiedLootItem{
			FindingID:        &fid,
			SourceFindingIDs: []int64{fid},
			Kind:             kind,
			Title:            title,
			Target:           target,
			SecretPlain:      secretPlain,
			Capability:       truncateStr(f.Summary, 240),
			QuotaNote:        quotaNote,
			VerifyCmd:        verifyCmd,
			VerifyStatus:     verifyStatus,
			VerifyProof:      verifyProof,
			Liveness:         liveness,
			ValueTier:        tier,
			VerifierID:       verifierKey,
			SnapshotIDs:      snapIDs,
			Valuation:        valuation,
		})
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
	loot := ExtractDeterministicLoot(in.Findings, in.Runs, in.Bindings)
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

	whatIsIt := fmt.Sprintf("本次共分析 **%d** 项活跃安全发现（覆盖 **%d** 个资产，其中高危攻击面资产 **%d** 个），共沉淀 **%d** 条高价值可利用战利品（已实测活性可用 **%d** 条、配额受限 **%d** 条、待复测/观察可用 **%d** 条）。",
		len(in.Findings), len(in.Assets), highAssets, len(loot), liveCount, limitedCount, unverifiedCount)
	if len(loot) == 0 && len(in.Findings) == 0 {
		whatIsIt = fmt.Sprintf("当前范围内共追踪 **%d** 个资产（高优先级 **%d** 个），暂未产生待汇报的活跃漏洞或已验证可用战利品。", len(in.Assets), highAssets)
	}

	whatCanItDo := "已沉淀的明文凭证、管理入口或接口暴露可直接用于验证权限边界与下游依赖访问范围；请优先核对 P0/P1 实测活体条目。"
	if in.RiskLevel == "critical" || in.RiskLevel == "high" {
		whatCanItDo = "存在高风险可直接利用条目，可能造成未授权后台访问、云/模型 API 配额滥用或核心业务数据读取。"
	}

	howToUse := "可直接使用上方每条战利品卡片中的「验证/复测命令」进行一键复现，或点击关联漏洞跳转详情页触发 V2 漏斗重新验活。"
	if len(loot) > 0 && loot[0].VerifyCmd != "" {
		howToUse = fmt.Sprintf("优先执行最高优先级验证命令确认当前可用性，随后按 POE 抓包快照逐项加固：\n```bash\n%s\n```", loot[0].VerifyCmd)
	}

	nextSteps := "1. 对实测可用（live / retest_verified）的 Key、Token 与弱口令立即执行吊销与轮换。\n2. 针对 P0/P1 高优先暴露面资产（AI/运维后台/数据存储/认证入口）在「资产 -> 攻击面分类」中逐项排查并关闭公网暴露。\n3. 加固后点击单漏洞「Verify now」或「刷新简报版本」对比整改成效。"
	if validReportAudience(audience) == "bug_bounty" {
		nextSteps = "1. 使用各战利品卡片中的完整明文 PoC 命令附带 POE 快照提交报告。\n2. 若需进一步深化横向利用或复验，可在「漏洞详情」直接触发 V2 漏斗验活或派生专项核验任务。"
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
	rep.BodyMD = RenderLivingBriefingMarkdown(rep)
	return rep
}

func (in *BriefingInputs) FindingIDOnly() bool {
	return strings.HasPrefix(in.ScopeKey, "finding:")
}

func RenderLivingBriefingMarkdown(r *ActionReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s（风险：%s · v%d）\n\n", r.Title, strings.ToUpper(r.RiskLevel), max(1, r.Revision))
	if r.ChangeSummary != "" {
		fmt.Fprintf(&b, "> 变更摘要：%s\n\n", r.ChangeSummary)
	}
	if len(r.LootItems) > 0 {
		b.WriteString("## 可用战利品（明文直出）\n\n")
		for idx, it := range r.LootItems {
			tier := it.ValueTier
			if tier != "" {
				tier = "[" + tier + "] "
			}
			fmt.Fprintf(&b, "### %d. %s[%s] %s\n", idx+1, tier, it.VerifyStatus, it.Title)
			if it.Target != "" {
				fmt.Fprintf(&b, "- **目标**: `%s`\n", it.Target)
			}
			if it.QuotaNote != "" {
				fmt.Fprintf(&b, "- **配额/价值**: %s\n", it.QuotaNote)
			}
			if it.SecretPlain != "" {
				fmt.Fprintf(&b, "- **明文凭据**:\n```text\n%s\n```\n", it.SecretPlain)
			}
			if it.Capability != "" {
				fmt.Fprintf(&b, "- **能力与说明**: %s\n", it.Capability)
			}
			if it.VerifyProof != "" {
				fmt.Fprintf(&b, "- **实测证据**: %s\n", it.VerifyProof)
			}
			if it.VerifyCmd != "" {
				fmt.Fprintf(&b, "- **验证命令**:\n```bash\n%s\n```\n", it.VerifyCmd)
			}
			b.WriteString("\n")
		}
	}
	fmt.Fprintf(&b, "## 这是什么\n\n%s\n\n## 能做什么\n\n%s\n\n", r.WhatIsIt, r.WhatCanItDo)
	if strings.TrimSpace(r.HowToUse) != "" {
		fmt.Fprintf(&b, "## 怎么验证与使用\n\n%s\n\n", strings.TrimSpace(r.HowToUse))
	}
	fmt.Fprintf(&b, "## 下一步建议\n\n%s\n", r.NextSteps)
	return b.String()
}

const actionReportCols = `id, finding_id, task_id, title, audience, severity, cvss_vector, cvss_score::float8, reproduction_md, impact_md, remediation_md, body_md, poe_snapshot_ids, status, scope_key, risk_level, asset_count, finding_count, asset_ids, loot_items, what_is_it, what_can_it_do, how_to_use, next_steps, generated_by, revision, change_summary, history, created_at, updated_at`

func scanActionReport(sc interface{ Scan(...any) error }) (*ActionReport, error) {
	var r ActionReport
	var fid, tid sql.NullInt64
	var snapsRaw, assetIDsRaw, lootRaw, histRaw []byte
	if err := sc.Scan(
		&r.ID, &fid, &tid, &r.Title, &r.Audience, &r.Severity, &r.CVSSVector, &r.CVSSScore,
		&r.ReproductionMD, &r.ImpactMD, &r.RemediationMD, &r.BodyMD, &snapsRaw, &r.Status,
		&r.ScopeKey, &r.RiskLevel, &r.AssetCount, &r.FindingCount, &assetIDsRaw, &lootRaw,
		&r.WhatIsIt, &r.WhatCanItDo, &r.HowToUse, &r.NextSteps, &r.GeneratedBy, &r.Revision,
		&r.ChangeSummary, &histRaw, &r.CreatedAt, &r.UpdatedAt,
	); err != nil {
		return nil, err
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

func (d *DB) CreateActionReport(r *ActionReport) (*ActionReport, error) {
	if r == nil || strings.TrimSpace(r.Title) == "" {
		return nil, errors.New("title is required")
	}
	st := ValidActionReportStatus(r.Status)
	if st == "" {
		st = "draft"
	}
	risk := strings.ToLower(strings.TrimSpace(r.RiskLevel))
	if risk == "" {
		risk = strings.ToLower(strings.TrimSpace(r.Severity))
	}
	if risk == "" {
		risk = "medium"
	}
	rev := r.Revision
	if rev <= 0 {
		rev = 1
	}
	genBy := strings.TrimSpace(r.GeneratedBy)
	if genBy == "" {
		genBy = "auto"
	}
	row := d.QueryRow(`
INSERT INTO action_reports(
    finding_id, task_id, title, audience, severity, cvss_vector, cvss_score,
    reproduction_md, impact_md, remediation_md, body_md, poe_snapshot_ids, status,
    scope_key, risk_level, asset_count, finding_count, asset_ids, loot_items,
    what_is_it, what_can_it_do, how_to_use, next_steps, generated_by, revision, change_summary, history
) VALUES (
    $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13,
    $14,$15,$16,$17,$18::jsonb,$19::jsonb,$20,$21,$22,$23,$24,$25,$26,$27::jsonb
) RETURNING `+actionReportCols,
		r.FindingID, r.TaskID, strings.TrimSpace(r.Title), validReportAudience(r.Audience),
		strings.ToLower(strings.TrimSpace(r.Severity)), r.CVSSVector, r.CVSSScore,
		r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD, marshalJSONOrDefault(r.POESnapshotIDs, "[]"), st,
		strings.TrimSpace(r.ScopeKey), risk, r.AssetCount, r.FindingCount,
		marshalJSONOrDefault(r.AssetIDs, "[]"), marshalJSONOrDefault(r.LootItems, "[]"),
		r.WhatIsIt, r.WhatCanItDo, r.HowToUse, r.NextSteps, genBy, rev, r.ChangeSummary,
		marshalJSONOrDefault(r.History, "[]"),
	)
	return scanActionReport(row)
}

// UpsertLivingActionReport creates v1 or bumps an active non-archived briefing on the same scope_key to v+1.
func (d *DB) UpsertLivingActionReport(r *ActionReport) (*ActionReport, error) {
	if r == nil || strings.TrimSpace(r.Title) == "" {
		return nil, errors.New("title is required")
	}
	scope := strings.TrimSpace(r.ScopeKey)
	if scope != "" {
		existing, err := scanActionReport(d.QueryRow(`SELECT `+actionReportCols+` FROM action_reports WHERE scope_key=$1 AND status <> 'archived' ORDER BY id DESC LIMIT 1`, scope))
		if err == nil && existing != nil {
			prevRev := max(1, existing.Revision)
			nextRev := prevRev + 1
			deltaLoot := len(r.LootItems) - len(existing.LootItems)
			deltaSign := fmt.Sprintf("%+d", deltaLoot)
			if deltaLoot == 0 {
				deltaSign = "无增减"
			}
			r.Revision = nextRev
			r.ChangeSummary = fmt.Sprintf("v%d · 战利品 %d 项（较上版 %s），活跃发现 %d 项", nextRev, len(r.LootItems), deltaSign, r.FindingCount)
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
			r.Status = "unread"
			r.BodyMD = RenderLivingBriefingMarkdown(r)

			row := d.QueryRow(`
UPDATE action_reports SET
    finding_id=$2, task_id=$3, title=$4, audience=$5, severity=$6, cvss_vector=$7, cvss_score=$8,
    reproduction_md=$9, impact_md=$10, remediation_md=$11, body_md=$12, poe_snapshot_ids=$13::jsonb, status='unread',
    risk_level=$14, asset_count=$15, finding_count=$16, asset_ids=$17::jsonb, loot_items=$18::jsonb,
    what_is_it=$19, what_can_it_do=$20, how_to_use=$21, next_steps=$22, generated_by=$23,
    revision=$24, change_summary=$25, history=$26::jsonb
WHERE id=$1 RETURNING `+actionReportCols,
				existing.ID, r.FindingID, r.TaskID, strings.TrimSpace(r.Title), validReportAudience(r.Audience),
				strings.ToLower(strings.TrimSpace(r.Severity)), r.CVSSVector, r.CVSSScore,
				r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD, marshalJSONOrDefault(r.POESnapshotIDs, "[]"),
				r.RiskLevel, r.AssetCount, r.FindingCount, marshalJSONOrDefault(r.AssetIDs, "[]"), marshalJSONOrDefault(r.LootItems, "[]"),
				r.WhatIsIt, r.WhatCanItDo, r.HowToUse, r.NextSteps, r.GeneratedBy,
				r.Revision, r.ChangeSummary, marshalJSONOrDefault(r.History, "[]"),
			)
			return scanActionReport(row)
		}
	}
	r.Revision = 1
	if strings.TrimSpace(r.ChangeSummary) == "" {
		r.ChangeSummary = fmt.Sprintf("v1 · 首次生成简报（战利品 %d 项，活跃发现 %d 项）", len(r.LootItems), r.FindingCount)
	}
	if ValidActionReportStatus(r.Status) == "" {
		r.Status = "unread"
	}
	r.BodyMD = RenderLivingBriefingMarkdown(r)
	return d.CreateActionReport(r)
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

func (d *DB) UpdateActionReport(r *ActionReport) (*ActionReport, error) {
	if r == nil || r.ID <= 0 {
		return nil, errors.New("invalid report id")
	}
	row := d.QueryRow(`
UPDATE action_reports SET title=$2, audience=$3, severity=$4, cvss_vector=$5, cvss_score=$6,
    reproduction_md=$7, impact_md=$8, remediation_md=$9, body_md=$10, status=$11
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
