package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/telagod/safeguard/verifier"
)

// Briefing card verdicts. Only confirmed and limited cards enter the briefing;
// rejected and unverified cards are kept for audit and re-curation.
const (
	BriefingVerdictConfirmed  = "confirmed"
	BriefingVerdictLimited    = "limited"
	BriefingVerdictRejected   = "rejected"
	BriefingVerdictUnverified = "unverified"
)

// Briefing card kinds (AI-assigned semantic type, not a mechanical keyword map).
const (
	BriefingKindCredential      = "credential"
	BriefingKindAPIKey          = "api_key"
	BriefingKindToken           = "token"
	BriefingKindExposedData     = "exposed_data"
	BriefingKindAdminAccess     = "admin_access"
	BriefingKindServiceExposure = "service_exposure"
	BriefingKindVulnerability   = "vulnerability"
	BriefingKindInfoLeak        = "info_leak"
	BriefingKindOther           = "other"
)

// Briefing card value/confidence levels.
const (
	BriefingLevelHigh   = "high"
	BriefingLevelMedium = "medium"
	BriefingLevelLow    = "low"
)

// BriefingCard is one AI-curated result card. It is the authoritative briefing
// unit: the AI judged whether the finding is confirmed valid, what kind of
// result it is, what it means, its proof, and its value.
type BriefingCard struct {
	ID               int64     `json:"id"`
	FindingID        int64     `json:"finding_id"`
	DedupKey         string    `json:"dedup_key"`
	SecretSHA16      string    `json:"secret_sha16,omitempty"`
	Verdict          string    `json:"verdict"`
	Kind             string    `json:"kind"`
	Category         string    `json:"category,omitempty"`
	Provider         string    `json:"provider,omitempty"`
	Title            string    `json:"title"`
	What             string    `json:"what"`
	Capability       string    `json:"capability"`
	Evidence         string    `json:"evidence"`
	Target           string    `json:"target,omitempty"`
	SecretPlain      string    `json:"secret_plain,omitempty"`
	VerifyCmd        string    `json:"verify_cmd,omitempty"`
	Value            string    `json:"value"`
	ValueReason      string    `json:"value_reason,omitempty"`
	Confidence       string    `json:"confidence"`
	NextStep         string    `json:"next_step,omitempty"`
	Reason           string    `json:"reason,omitempty"`
	InputFingerprint string    `json:"input_fingerprint,omitempty"`
	Model            string    `json:"model,omitempty"`
	Language         string    `json:"language,omitempty"`
	CuratedAt        time.Time `json:"curated_at"`
	UpdatedAt        time.Time `json:"updated_at"`

	// Joined display fields.
	FindingName string `json:"finding_name,omitempty"`
	TaskID      *int64 `json:"task_id,omitempty"`
	TaskName    string `json:"task_name,omitempty"`
}

// BriefingCurationQueueStatus reports live progress of the AI curator.
type BriefingCurationQueueStatus struct {
	Running    bool   `json:"running"`
	Curated    int    `json:"curated"`
	Remaining  int    `json:"remaining"`
	LastError  string `json:"last_error,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type BriefingCardFilter struct {
	TaskID          int64
	FindingID       int64
	Kind            string
	Value           string
	Verdict         string
	Query           string
	IncludeExcluded bool
	Limit           int
}

type BriefingCardSummary struct {
	Confirmed       int            `json:"confirmed"`
	Limited         int            `json:"limited"`
	Rejected        int            `json:"rejected"`
	Unverified      int            `json:"unverified"`
	Total           int            `json:"total"`
	PendingCuration int            `json:"pending_curation"`
	ByKind          map[string]int `json:"by_kind"`
	ByValue         map[string]int `json:"by_value"`
}

type BriefingCardResponse struct {
	Summary BriefingCardSummary            `json:"summary"`
	Cards   []BriefingCard                 `json:"cards"`
	Queue   *BriefingCurationQueueStatus   `json:"queue,omitempty"`
}

// BriefingCurationCandidate is one finding plus the evidence the AI curator
// needs to judge it. Mechanical hints are included only as hints.
type BriefingCurationCandidate struct {
	Finding     *DBFinding
	Run         *VerificationRun
	Bindings    []FindingTrafficBinding
	POECount    int
	Secrets     []string
	Fingerprint string
}

func ValidBriefingVerdict(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case BriefingVerdictConfirmed, BriefingVerdictLimited, BriefingVerdictRejected, BriefingVerdictUnverified:
		return true
	}
	return false
}

func ValidBriefingKind(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case BriefingKindCredential, BriefingKindAPIKey, BriefingKindToken, BriefingKindExposedData,
		BriefingKindAdminAccess, BriefingKindServiceExposure, BriefingKindVulnerability,
		BriefingKindInfoLeak, BriefingKindOther:
		return true
	}
	return false
}

func ValidBriefingLevel(l string) bool {
	switch strings.ToLower(strings.TrimSpace(l)) {
	case BriefingLevelHigh, BriefingLevelMedium, BriefingLevelLow:
		return true
	}
	return false
}

// BriefingFindingFingerprint hashes the evidence the curator reads. A card is
// stale when the finding, its verification run, traffic bindings, or secrets
// change.
func BriefingFindingFingerprint(f *DBFinding, run *VerificationRun, poeCount int, secrets []string) string {
	h := sha256.New()
	write := func(s string) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	if f != nil {
		write(fmt.Sprintf("%d", f.ID))
		write(f.Name)
		write(f.VulnClass)
		write(f.FindingCategory)
		write(f.Severity)
		write(f.Summary)
		write(f.Evidence)
		write(f.Status)
		write(f.FunnelVerdict)
		write(f.VerificationStatus)
		write(f.VerificationNote)
		write(f.ValueTier)
		write(f.VerifierKey)
		if b, err := json.Marshal(f.IntelMeta); err == nil {
			write(string(b))
		}
	}
	write(fmt.Sprintf("%d", poeCount))
	if run != nil {
		write(run.VerifierKey)
		write(run.Verdict)
		write(run.Liveness)
		write(run.ValueTier)
		write(run.Provider)
		write(run.Reason)
		write(run.RequestSummary)
		write(fmt.Sprintf("%d", run.ResponseStatus))
		write(run.ResponseExcerpt)
		if b, err := json.Marshal(run.Metadata); err == nil {
			write(string(b))
		}
	}
	for _, s := range secrets {
		write(s)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// BriefingCurationCandidates returns findings in scope that have no card for
// their current evidence fingerprint, in briefing priority order.
func (d *DB) BriefingCurationCandidates(taskID, companyID int64, findingIDs []int64, limit int) ([]BriefingCurationCandidate, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	in := &BriefingInputs{}
	findings, err := d.scopedBriefingFindings(in, taskID, companyID, findingIDs)
	if err != nil {
		return nil, err
	}
	out := make([]BriefingCurationCandidate, 0, min(len(findings), limit))
	for _, f := range findings {
		if f == nil {
			continue
		}
		run := (*VerificationRun)(nil)
		if runs, rerr := d.ListVerificationRuns(0, f.ID, "", 1); rerr == nil && len(runs) > 0 {
			run = runs[0]
		}
		var bindings []FindingTrafficBinding
		if f.TrafficCount > 0 {
			if ft, ferr := FindingTrafficForRead(d, f.ID); ferr == nil && ft != nil {
				bindings = ft.Bindings
			}
		}
		poeCount := max(f.TrafficCount, len(bindings))
		rawText := strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence}, "\n")
		secrets := verifier.ExtractAllSecrets(rawText)
		if len(secrets) > 12 {
			secrets = secrets[:12]
		}
		secretVals := make([]string, 0, len(secrets))
		for _, s := range secrets {
			secretVals = append(secretVals, s.Secret)
		}
		fp := BriefingFindingFingerprint(f, run, poeCount, secretVals)
		var curated bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM briefing_cards WHERE finding_id=$1 AND input_fingerprint=$2)`, f.ID, fp).Scan(&curated); err != nil {
			return nil, err
		}
		if curated {
			continue
		}
		out = append(out, BriefingCurationCandidate{
			Finding:     f,
			Run:         run,
			Bindings:    bindings,
			POECount:    poeCount,
			Secrets:     secretVals,
			Fingerprint: fp,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// CountBriefingCurationCandidates counts findings in scope still awaiting AI
// curation for their current evidence.
func (d *DB) CountBriefingCurationCandidates(taskID, companyID int64, findingIDs []int64) (int, error) {
	cands, err := d.BriefingCurationCandidates(taskID, companyID, findingIDs, 200)
	if err != nil {
		return 0, err
	}
	return len(cands), nil
}

// UpsertBriefingCards stores the curator's verdicts. Cards are keyed by
// (finding_id, dedup_key); a re-curation replaces the previous card.
func (d *DB) UpsertBriefingCards(cards []BriefingCard) error {
	if len(cards) == 0 {
		return nil
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range cards {
		if c.FindingID <= 0 || strings.TrimSpace(c.DedupKey) == "" {
			continue
		}
		verdict := strings.ToLower(strings.TrimSpace(c.Verdict))
		if !ValidBriefingVerdict(verdict) {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(c.Kind))
		if !ValidBriefingKind(kind) {
			kind = BriefingKindOther
		}
		value := strings.ToLower(strings.TrimSpace(c.Value))
		if !ValidBriefingLevel(value) {
			value = BriefingLevelLow
		}
		confidence := strings.ToLower(strings.TrimSpace(c.Confidence))
		if !ValidBriefingLevel(confidence) {
			confidence = BriefingLevelMedium
		}
		if _, err := tx.Exec(`
INSERT INTO briefing_cards(
    finding_id, dedup_key, secret_sha16, verdict, kind, category, provider,
    title, what, capability, evidence, target, secret_plain, verify_cmd,
    value, value_reason, confidence, next_step, reason, input_fingerprint,
    model, language, curated_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,now(),now())
ON CONFLICT (finding_id, dedup_key) DO UPDATE SET
    secret_sha16=EXCLUDED.secret_sha16, verdict=EXCLUDED.verdict, kind=EXCLUDED.kind,
    category=EXCLUDED.category, provider=EXCLUDED.provider, title=EXCLUDED.title,
    what=EXCLUDED.what, capability=EXCLUDED.capability, evidence=EXCLUDED.evidence,
    target=EXCLUDED.target, secret_plain=EXCLUDED.secret_plain, verify_cmd=EXCLUDED.verify_cmd,
    value=EXCLUDED.value, value_reason=EXCLUDED.value_reason, confidence=EXCLUDED.confidence,
    next_step=EXCLUDED.next_step, reason=EXCLUDED.reason, input_fingerprint=EXCLUDED.input_fingerprint,
    model=EXCLUDED.model, language=EXCLUDED.language, curated_at=now(), updated_at=now()`,
			c.FindingID, strings.TrimSpace(c.DedupKey), strings.TrimSpace(c.SecretSHA16), verdict, kind,
			strings.TrimSpace(c.Category), strings.TrimSpace(c.Provider), strings.TrimSpace(c.Title),
			strings.TrimSpace(c.What), strings.TrimSpace(c.Capability), strings.TrimSpace(c.Evidence),
			strings.TrimSpace(c.Target), c.SecretPlain, strings.TrimSpace(c.VerifyCmd),
			value, strings.TrimSpace(c.ValueReason), confidence, strings.TrimSpace(c.NextStep),
			strings.TrimSpace(c.Reason), strings.TrimSpace(c.InputFingerprint),
			strings.TrimSpace(c.Model), strings.TrimSpace(c.Language),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const briefingCardCols = `c.id, c.finding_id, c.dedup_key, c.secret_sha16, c.verdict, c.kind,
 c.category, c.provider, c.title, c.what, c.capability, c.evidence, c.target,
 c.secret_plain, c.verify_cmd, c.value, c.value_reason, c.confidence, c.next_step,
 c.reason, c.input_fingerprint, c.model, c.language, c.curated_at, c.updated_at,
 COALESCE(NULLIF(f.name,''), f.vulnclass, ''), f.task_id, COALESCE(NULLIF(t.name,''), t.description, '')`

func scanBriefingCard(sc interface{ Scan(...any) error }) (*BriefingCard, error) {
	var c BriefingCard
	var taskID sql.NullInt64
	if err := sc.Scan(
		&c.ID, &c.FindingID, &c.DedupKey, &c.SecretSHA16, &c.Verdict, &c.Kind,
		&c.Category, &c.Provider, &c.Title, &c.What, &c.Capability, &c.Evidence, &c.Target,
		&c.SecretPlain, &c.VerifyCmd, &c.Value, &c.ValueReason, &c.Confidence, &c.NextStep,
		&c.Reason, &c.InputFingerprint, &c.Model, &c.Language, &c.CuratedAt, &c.UpdatedAt,
		&c.FindingName, &taskID, &c.TaskName,
	); err != nil {
		return nil, err
	}
	if taskID.Valid {
		v := taskID.Int64
		c.TaskID = &v
	}
	return &c, nil
}

// ListBriefingCards returns curated cards. By default only confirmed/limited
// cards are returned: only AI-confirmed valid results enter the briefing.
func (d *DB) ListBriefingCards(filter BriefingCardFilter) (*BriefingCardResponse, error) {
	if filter.Limit <= 0 || filter.Limit > 500 {
		filter.Limit = 200
	}
	where := []string{"1=1"}
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if filter.TaskID > 0 {
		add("f.task_id = $%d", filter.TaskID)
	}
	if filter.FindingID > 0 {
		add("c.finding_id = $%d", filter.FindingID)
	}
	if !filter.IncludeExcluded {
		if v := strings.ToLower(strings.TrimSpace(filter.Verdict)); v != "" && v != "all" {
			if ValidBriefingVerdict(v) {
				add("c.verdict = $%d", v)
			}
		} else {
			where = append(where, "c.verdict IN ('confirmed','limited')")
		}
	} else if v := strings.ToLower(strings.TrimSpace(filter.Verdict)); v != "" && v != "all" && ValidBriefingVerdict(v) {
		add("c.verdict = $%d", v)
	}
	if k := strings.ToLower(strings.TrimSpace(filter.Kind)); k != "" && k != "all" {
		add("c.kind = $%d", k)
	}
	if v := strings.ToLower(strings.TrimSpace(filter.Value)); v != "" && v != "all" {
		add("c.value = $%d", v)
	}
	if q := strings.ToLower(strings.TrimSpace(filter.Query)); q != "" {
		args = append(args, "%"+q+"%")
		n := len(args)
		where = append(where, fmt.Sprintf(`(lower(c.title) LIKE $%d OR lower(c.what) LIKE $%d OR lower(c.capability) LIKE $%d
 OR lower(c.evidence) LIKE $%d OR lower(c.target) LIKE $%d OR lower(c.provider) LIKE $%d
 OR lower(c.kind) LIKE $%d OR c.finding_id::text = $%d)`, n, n, n, n, n, n, n, len(args)))
	}
	query := `SELECT ` + briefingCardCols + `
 FROM briefing_cards c
 JOIN findings f ON f.id = c.finding_id
 LEFT JOIN tasks t ON t.id = f.task_id
 WHERE ` + strings.Join(where, " AND ") + `
 ORDER BY CASE c.verdict WHEN 'confirmed' THEN 0 WHEN 'limited' THEN 1 WHEN 'unverified' THEN 2 ELSE 3 END,
          CASE c.value WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END,
          CASE c.confidence WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END,
          c.updated_at DESC, c.id DESC
 LIMIT $` + fmt.Sprintf("%d", len(args)+1)
	args = append(args, filter.Limit)
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	resp := &BriefingCardResponse{Cards: []BriefingCard{}}
	for rows.Next() {
		c, err := scanBriefingCard(rows)
		if err != nil {
			return nil, err
		}
		resp.Cards = append(resp.Cards, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	summary, err := d.briefingCardSummary(filter.TaskID, filter.FindingID)
	if err != nil {
		return nil, err
	}
	resp.Summary = *summary
	return resp, nil
}

func (d *DB) briefingCardSummary(taskID, findingID int64) (*BriefingCardSummary, error) {
	out := &BriefingCardSummary{ByKind: map[string]int{}, ByValue: map[string]int{}}
	q := `SELECT c.verdict, c.kind, c.value, count(*)
 FROM briefing_cards c JOIN findings f ON f.id=c.finding_id WHERE 1=1`
	var args []any
	if taskID > 0 {
		args = append(args, taskID)
		q += fmt.Sprintf(" AND f.task_id=$%d", len(args))
	}
	if findingID > 0 {
		args = append(args, findingID)
		q += fmt.Sprintf(" AND c.finding_id=$%d", len(args))
	}
	q += " GROUP BY 1,2,3"
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var verdict, kind, value string
		var n int
		if err := rows.Scan(&verdict, &kind, &value, &n); err != nil {
			return nil, err
		}
		out.Total += n
		switch verdict {
		case BriefingVerdictConfirmed:
			out.Confirmed += n
		case BriefingVerdictLimited:
			out.Limited += n
		case BriefingVerdictRejected:
			out.Rejected += n
		case BriefingVerdictUnverified:
			out.Unverified += n
		}
		if verdict == BriefingVerdictConfirmed || verdict == BriefingVerdictLimited {
			out.ByKind[kind] += n
			out.ByValue[value] += n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// BriefingCardsForScope returns the confirmed/limited cards for a briefing
// scope, ordered for the report.
func (d *DB) BriefingCardsForScope(taskID, companyID int64, findingIDs []int64) ([]BriefingCard, error) {
	var out []BriefingCard
	if len(findingIDs) > 0 {
		rows, err := d.Query(`SELECT `+briefingCardCols+`
 FROM briefing_cards c JOIN findings f ON f.id=c.finding_id LEFT JOIN tasks t ON t.id=f.task_id
 WHERE c.finding_id=ANY($1::bigint[]) AND c.verdict IN ('confirmed','limited')
 ORDER BY CASE c.verdict WHEN 'confirmed' THEN 0 ELSE 1 END,
          CASE c.value WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END,
          c.updated_at DESC, c.id DESC`, findingIDs)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanBriefingCard(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, *c)
		}
		return out, rows.Err()
	}
	if taskID > 0 || companyID > 0 {
		// Resolve the scope's findings first so company filtering matches the
		// briefing scope rules.
		in := &BriefingInputs{}
		findings, err := d.scopedBriefingFindings(in, taskID, companyID, nil)
		if err != nil {
			return nil, err
		}
		ids := make([]int64, 0, len(findings))
		for _, f := range findings {
			if f != nil {
				ids = append(ids, f.ID)
			}
		}
		if len(ids) == 0 {
			return nil, nil
		}
		return d.BriefingCardsForScope(0, 0, ids)
	}
	rows, err := d.Query(`SELECT ` + briefingCardCols + `
 FROM briefing_cards c JOIN findings f ON f.id=c.finding_id LEFT JOIN tasks t ON t.id=f.task_id
 WHERE c.verdict IN ('confirmed','limited')
 ORDER BY CASE c.verdict WHEN 'confirmed' THEN 0 ELSE 1 END,
          CASE c.value WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END,
          c.updated_at DESC, c.id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanBriefingCard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// BriefingCardsToLootItems adapts curated cards to the briefing document's
// loot item shape. Only confirmed/limited cards are converted.
func BriefingCardsToLootItems(cards []BriefingCard) []VerifiedLootItem {
	out := make([]VerifiedLootItem, 0, len(cards))
	for _, c := range cards {
		if c.Verdict != BriefingVerdictConfirmed && c.Verdict != BriefingVerdictLimited {
			continue
		}
		fid := c.FindingID
		verifyStatus := "retest_verified"
		liveness := "live"
		if c.Verdict == BriefingVerdictLimited {
			verifyStatus = "limited_usable"
			liveness = "limited"
		}
		tier := "P2"
		switch c.Value {
		case BriefingLevelHigh:
			tier = "P0"
		case BriefingLevelMedium:
			tier = "P1"
		}
		out = append(out, VerifiedLootItem{
			FindingID:        &fid,
			SourceFindingIDs: []int64{fid},
			Category:         c.Category,
			Provider:         c.Provider,
			Origin:           "",
			Kind:             c.Kind,
			Title:            c.Title,
			Target:           c.Target,
			SecretPlain:      c.SecretPlain,
			Capability:       c.Capability,
			QuotaNote:        c.ValueReason,
			VerifyCmd:        c.VerifyCmd,
			VerifyStatus:     verifyStatus,
			VerifyProof:      c.Evidence,
			Liveness:         liveness,
			ValueTier:        tier,
			VerifierID:       c.Provider,
		})
	}
	return out
}

// BriefingCardCountForFinding returns how many cards exist for a finding.
func (d *DB) BriefingCardCountForFinding(findingID int64) (int, error) {
	var n int
	err := d.QueryRow(`SELECT count(*) FROM briefing_cards WHERE finding_id=$1`, findingID).Scan(&n)
	return n, err
}

// DeleteBriefingCardsForFinding removes all cards of a finding (used when a
// finding is deleted or its evidence is reset).
func (d *DB) DeleteBriefingCardsForFinding(findingID int64) error {
	_, err := d.Exec(`DELETE FROM briefing_cards WHERE finding_id=$1`, findingID)
	return err
}
