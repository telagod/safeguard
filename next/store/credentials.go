package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Credential is a plaintext-stored (encrypted at rest in PG via SecretBox) credential record.
// Secret field is always returned to callers as full plaintext — never masked.
type Credential struct {
	ID            int64      `json:"id"`
	Secret        string     `json:"secret"`
	Kind          string     `json:"kind"`
	Provider      string     `json:"provider"`
	BaseURL       string     `json:"base_url,omitempty"`
	SourceURL     string     `json:"source_url,omitempty"`
	SourcePath    string     `json:"source_path,omitempty"`
	RunID         string     `json:"run_id,omitempty"`
	ItemID        string     `json:"item_id,omitempty"`
	BotID         string     `json:"bot_id,omitempty"`
	SourceKind    string     `json:"source_kind"`  // claim | auto_bash | sandbox_file | notes | manual | loot
	Status        string     `json:"status"`       // coarse bucket: live | invalid | unverified | error
	StatusClass   string     `json:"status_class"` // fine-grained reason class (see ClassifyCredentialStatus)
	HTTPStatus    int        `json:"http_status"`  // last probe HTTP status code (0 = network/transport)
	StatusDetail  string     `json:"status_detail,omitempty"`
	Category      string     `json:"category"`                // llm_key | cloud_iam | oauth_identity | dev_platform | app_saas | other
	IdentityHint  string     `json:"identity_hint,omitempty"` // client_email·project / masked tail fingerprint for collapsed row
	ModelCallable bool       `json:"model_callable,omitempty"`
	SpendUSD      float64    `json:"spend_usd,omitempty"`
	SpendKnown    bool       `json:"spend_known,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	// internal storage columns
	secretEnc string
	secretFp  string
}

// CredentialFilter for listing credentials.
type CredentialFilter struct {
	Status      string
	StatusClass string
	Group       string // available | pending | dead
	Category    string
	Provider    string // optional provider filter (e.g. aistudio, openai, google_oauth)
	HTTPStatus  int
	Query       string // non-secret metadata SQL filter (legacy)
	Search      string // case-insensitive search across secret plaintext AND metadata
	Limit       int
	Offset      int
}

func credentialFingerprint(secret string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(secret)))
	return hex.EncodeToString(h[:])[:24]
}

func (s *Store) migrateCredentialVault(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS v2_credentials (
            id BIGSERIAL PRIMARY KEY,
            secret_fp TEXT NOT NULL UNIQUE,
            secret_enc TEXT NOT NULL,
            kind TEXT NOT NULL DEFAULT '',
            provider TEXT NOT NULL DEFAULT '',
            base_url TEXT NOT NULL DEFAULT '',
            source_url TEXT NOT NULL DEFAULT '',
            source_path TEXT NOT NULL DEFAULT '',
            run_id TEXT NOT NULL DEFAULT '',
            item_id TEXT NOT NULL DEFAULT '',
            bot_id TEXT NOT NULL DEFAULT '',
            source_kind TEXT NOT NULL DEFAULT 'claim',
            status TEXT NOT NULL DEFAULT 'unverified',
            status_detail TEXT NOT NULL DEFAULT '',
            model_callable BOOLEAN NOT NULL DEFAULT FALSE,
            spend_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
            spend_known BOOLEAN NOT NULL DEFAULT FALSE,
            last_checked_at TIMESTAMPTZ,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS idx_v2_credentials_status ON v2_credentials (status, updated_at DESC)`,
		// L0 PoC plaintext archival directly inside v2_loot (survives run deletion).
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS poc_content TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS baseline_content TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_loot ADD COLUMN IF NOT EXISTS secret_enc TEXT NOT NULL DEFAULT ''`,
		// Remove ON DELETE CASCADE on v2_loot so deleting a run row NEVER deletes its verified findings!
		`ALTER TABLE v2_loot DROP CONSTRAINT IF EXISTS v2_loot_run_id_fkey`,
		`ALTER TABLE v2_credentials ADD COLUMN IF NOT EXISTS status_class TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_credentials ADD COLUMN IF NOT EXISTS http_status INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX IF NOT EXISTS idx_v2_credentials_class ON v2_credentials (status_class)`,
		`ALTER TABLE v2_credentials ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE v2_credentials ADD COLUMN IF NOT EXISTS identity_hint TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_v2_credentials_category ON v2_credentials (category)`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpsertCredential(ctx context.Context, c *Credential, encryptFn func(string) string) (*Credential, error) {
	c.Secret = strings.TrimSpace(c.Secret)
	if c.Secret == "" || encryptFn == nil {
		return nil, errors.New("secret and encrypt function are required")
	}
	enc := encryptFn(c.Secret)
	fp := credentialFingerprint(c.Secret)
	if c.SourceKind == "" {
		c.SourceKind = "claim"
	}
	if c.Status == "" {
		c.Status = "unverified"
	}
	cat := DeriveCredentialCategory(c.Provider, c.Kind)
	hint := CredentialIdentityHint(c.Secret, c.Provider, c.Kind)
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_credentials
        (secret_fp, secret_enc, kind, provider, base_url, source_url, source_path, run_id, item_id, bot_id, source_kind, status, category, identity_hint, created_at, updated_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,now(),now())
        ON CONFLICT (secret_fp) DO UPDATE SET
            kind = CASE WHEN EXCLUDED.kind <> '' THEN EXCLUDED.kind ELSE v2_credentials.kind END,
            provider = CASE WHEN EXCLUDED.provider <> '' THEN EXCLUDED.provider ELSE v2_credentials.provider END,
            base_url = CASE WHEN EXCLUDED.base_url <> '' THEN EXCLUDED.base_url ELSE v2_credentials.base_url END,
            source_url = CASE WHEN EXCLUDED.source_url <> '' AND v2_credentials.source_url = '' THEN EXCLUDED.source_url ELSE v2_credentials.source_url END,
            source_path = CASE WHEN EXCLUDED.source_path <> '' AND v2_credentials.source_path = '' THEN EXCLUDED.source_path ELSE v2_credentials.source_path END,
            run_id = CASE WHEN EXCLUDED.run_id <> '' AND v2_credentials.run_id = '' THEN EXCLUDED.run_id ELSE v2_credentials.run_id END,
            item_id = CASE WHEN EXCLUDED.item_id <> '' AND v2_credentials.item_id = '' THEN EXCLUDED.item_id ELSE v2_credentials.item_id END,
            bot_id = CASE WHEN EXCLUDED.bot_id <> '' AND v2_credentials.bot_id = '' THEN EXCLUDED.bot_id ELSE v2_credentials.bot_id END,
            category = EXCLUDED.category,
            identity_hint = CASE WHEN EXCLUDED.identity_hint <> '' THEN EXCLUDED.identity_hint ELSE v2_credentials.identity_hint END,
            updated_at = now()`,
		fp, enc, c.Kind, c.Provider, c.BaseURL, c.SourceURL, c.SourcePath, c.RunID, c.ItemID, c.BotID, c.SourceKind, c.Status, cat, hint)
	if err != nil {
		return nil, err
	}
	return s.GetCredentialByFingerprint(ctx, fp, nil)
}

func scanCred(row interface{ Scan(...any) error }, decryptFn func(string) string) (*Credential, error) {
	var c Credential
	var checked *time.Time
	err := row.Scan(&c.ID, &c.secretFp, &c.secretEnc, &c.Kind, &c.Provider, &c.BaseURL, &c.SourceURL, &c.SourcePath,
		&c.RunID, &c.ItemID, &c.BotID, &c.SourceKind, &c.Status, &c.StatusDetail, &c.ModelCallable, &c.SpendUSD, &c.SpendKnown,
		&checked, &c.CreatedAt, &c.UpdatedAt, &c.StatusClass, &c.HTTPStatus, &c.Category, &c.IdentityHint)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if decryptFn != nil {
		c.Secret = decryptFn(c.secretEnc)
	}
	c.LastCheckedAt = checked
	if c.StatusClass == "" {
		c.StatusClass, c.HTTPStatus = InferStatusClass(c.Status, c.StatusDetail)
	}
	if c.Category == "" {
		c.Category = DeriveCredentialCategory(c.Provider, c.Kind)
	}
	if c.IdentityHint == "" {
		c.IdentityHint = CredentialIdentityHint(c.Secret, c.Provider, c.Kind)
	}
	return &c, nil
}

const credCols = `id, secret_fp, secret_enc, kind, provider, base_url, source_url, source_path, run_id, item_id, bot_id, source_kind, status, status_detail, model_callable, spend_usd, spend_known, last_checked_at, created_at, updated_at, status_class, http_status, category, identity_hint`

func (s *Store) GetCredentialByFingerprint(ctx context.Context, fp string, decryptFn func(string) string) (*Credential, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+credCols+` FROM v2_credentials WHERE secret_fp=$1`, fp)
	return scanCred(row, decryptFn)
}

func (s *Store) GetCredential(ctx context.Context, id int64, decryptFn func(string) string) (*Credential, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+credCols+` FROM v2_credentials WHERE id=$1`, id)
	return scanCred(row, decryptFn)
}

func (s *Store) ListCredentials(ctx context.Context, f CredentialFilter, decryptFn func(string) string) ([]*Credential, error) {
	items, _, _, err := s.ListCredentialsFiltered(ctx, f, decryptFn)
	return items, err
}

// ListCredentialsFiltered queries credentials with pagination and returns the
// filtered total plus full-vault status counts (so the UI never caps at 300).
func (s *Store) ListCredentialsFiltered(ctx context.Context, f CredentialFilter, decryptFn func(string) string) ([]*Credential, int, map[string]int, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 2000
	}
	if limit > 50000 {
		limit = 50000
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	conds := []string{"1=1"}
	args := []any{}
	if f.StatusClass != "" && f.StatusClass != "all" {
		args = append(args, f.StatusClass)
		conds = append(conds, `status_class=$`+itoaSQL(len(args)))
	}
	if f.Status != "" && f.Status != "all" {
		args = append(args, f.Status)
		conds = append(conds, `status=$`+itoaSQL(len(args)))
	}
	if f.Category != "" && f.Category != "all" {
		args = append(args, f.Category)
		conds = append(conds, `category=$`+itoaSQL(len(args)))
	}
	if f.Provider != "" && f.Provider != "all" {
		args = append(args, f.Provider)
		conds = append(conds, `provider=$`+itoaSQL(len(args)))
	}
	if f.HTTPStatus > 0 {
		args = append(args, f.HTTPStatus)
		conds = append(conds, `http_status=$`+itoaSQL(len(args)))
	}
	if classes := ClassesForGroup(f.Group); len(classes) > 0 {
		quoted := make([]string, len(classes))
		for i, c := range classes {
			quoted[i] = `'` + c + `'`
		}
		conds = append(conds, `status_class IN (`+strings.Join(quoted, ",")+`)`)
	}
	// Free-text query (`Search`) may match the decrypted secret plaintext, so it
	// is applied post-decryption below instead of restricting SQL by ciphertext.
	where := strings.Join(conds, " AND ")
	if strings.TrimSpace(f.Search) != "" {
		return s.listCredentialsSearch(ctx, f, strings.ToLower(strings.TrimSpace(f.Search)), where, args, limit, offset, decryptFn)
	}
	var total int
	countArgs := append([]any(nil), args...)
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM v2_credentials WHERE `+where, countArgs...).Scan(&total); err != nil {
		return nil, 0, nil, err
	}
	args = append(args, limit, offset)
	q := `SELECT ` + credCols + ` FROM v2_credentials WHERE ` + where +
		` ORDER BY CASE status_class WHEN 'live_callable' THEN 0 WHEN 'live' THEN 1 WHEN 'region_blocked' THEN 2 WHEN 'rate_limited' THEN 3 WHEN 'quota_limited' THEN 4 WHEN 'permission_403' THEN 5 WHEN 'unverified' THEN 6 WHEN 'revoked' THEN 8 WHEN 'oauth_revoked' THEN 8 WHEN 'malformed_secret' THEN 10 WHEN 'unsupported_verifier' THEN 11 ELSE 7 END, updated_at DESC LIMIT $` +
		itoaSQL(len(args)-1) + ` OFFSET $` + itoaSQL(len(args))
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows.Close()
	var out []*Credential
	for rows.Next() {
		c, err := scanCred(rows, decryptFn)
		if err == nil {
			out = append(out, c)
		}
	}
	counts, _ := s.CountCredentialsByStatus(ctx)
	return out, total, counts, nil
}

// ListCredentialsNeedingProbe returns credentials with status unverified or error older than given minutes.
func (s *Store) ListCredentialsNeedingProbe(ctx context.Context, minAgeMinutes int, limit int) ([]*Credential, error) {
	if minAgeMinutes < 0 {
		minAgeMinutes = 0
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	// Never re-probe permanently unverifiable / dead classes (they keep coarse
	// status='unverified' or 'error' but will never flip); transient network
	// errors get a 6h cooldown instead of being hammered every janitor tick.
	rows, err := s.pool.Query(ctx, `SELECT `+credCols+` FROM v2_credentials
        WHERE status IN ('unverified', 'error')
          AND status_class NOT IN ('revoked','oauth_revoked','billing_depleted','malformed_secret','incomplete_pair','unsupported_verifier','proxy_blocked')
          AND (status_class <> 'network_error' OR last_checked_at IS NULL OR last_checked_at < now() - interval '6 hours')
          AND (last_checked_at IS NULL OR last_checked_at < now() - make_interval(mins => $1))
        ORDER BY last_checked_at ASC NULLS FIRST LIMIT $2`, minAgeMinutes, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Credential
	for rows.Next() {
		c, err := scanCred(rows, nil)
		if err == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Store) UpdateCredentialProbeResult(ctx context.Context, id int64, status, detail string, modelCallable bool, spendUSD float64, spendKnown bool) error {
	cls, httpStatus := InferStatusClass(status, detail)
	coarse, _ := CoarseFromClass(cls)
	if cls == ClassLiveCallable {
		modelCallable = true
	} else {
		modelCallable = false
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET
        status=$2, status_class=$3, http_status=$4, status_detail=$5, model_callable=$6, spend_usd=$7, spend_known=$8, last_checked_at=now(), updated_at=now()
        WHERE id=$1`, id, coarse, cls, httpStatus, detail, modelCallable, spendUSD, spendKnown)
	return err
}

// UpdateCredentialProvider corrects a credential's provider/kind after adaptive
// verification determined the actual surface (e.g. AQ. key bound to AI Studio
// rather than Vertex Express).
func (s *Store) UpdateCredentialProvider(ctx context.Context, id int64, provider, kind string) error {
	if strings.TrimSpace(provider) == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET provider=$2, kind=CASE WHEN $3 <> '' THEN $3 ELSE kind END, updated_at=now() WHERE id=$1`, id, provider, strings.TrimSpace(kind))
	return err
}

func (s *Store) DeleteCredential(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM v2_credentials WHERE id=$1`, id)
	return err
}

func (s *Store) CountCredentialsByStatus(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM v2_credentials GROUP BY status`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if rows.Scan(&st, &n) == nil {
			out[st] = n
		}
	}
	return out, nil
}

// UpdateLootArchival stores permanent L0 PoC script plaintext / secret into v2_loot.
func (s *Store) UpdateLootArchival(ctx context.Context, runID, dedupKey, poc, baseline, secretEnc string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_loot SET
        poc_content = CASE WHEN $3 <> '' THEN $3 ELSE poc_content END,
        baseline_content = CASE WHEN $4 <> '' THEN $4 ELSE baseline_content END,
        secret_enc = CASE WHEN $5 <> '' THEN $5 ELSE secret_enc END,
        updated_at = now()
        WHERE run_id=$1 AND dedup_key=$2`, runID, dedupKey, poc, baseline, secretEnc)
	return err
}

func itoaSQL(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ResetCredentialStatusForReprobe marks a credential unverified so the probe
// janitor re-checks it promptly on the correct provider surface.
func (s *Store) ResetCredentialStatusForReprobe(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET status='unverified', status_class='unverified', http_status=0, model_callable=false, status_detail='', last_checked_at=NULL WHERE id=$1`, id)
	return err
}

// StatusCountsByClass returns counts grouped by fine-grained status_class.
func (s *Store) StatusCountsByClass(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	rows, err := s.pool.Query(ctx, `SELECT status_class, count(*) FROM v2_credentials WHERE status_class <> '' GROUP BY status_class`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if rows.Scan(&k, &n) == nil {
			out[k] = n
		}
	}
	return out, nil
}

// SetCredentialClassAndStatus updates coarse + fine status and HTTP status code.
func (s *Store) SetCredentialClassAndStatus(ctx context.Context, id int64, status, class string, httpStatus int, detail string, modelCallable bool, spendUSD float64, spendKnown bool) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET
        status=$2, status_class=$3, http_status=$4, status_detail=$5, model_callable=$6, spend_usd=$7, spend_known=$8, last_checked_at=now(), updated_at=now()
        WHERE id=$1`, id, status, class, httpStatus, detail, modelCallable, spendUSD, spendKnown)
	return err
}

// BackfillStatusClasses classifies legacy rows that have empty status_class from
// their existing status/status_detail (idempotent, runs in batches).
func (s *Store) BackfillStatusClasses(ctx context.Context) int {
	rows, err := s.pool.Query(ctx, `SELECT id, status, status_detail FROM v2_credentials WHERE status_class = '' LIMIT 10000`)
	if err != nil {
		return 0
	}
	type item struct {
		id     int64
		st     string
		detail string
	}
	var items []item
	for rows.Next() {
		var it item
		if rows.Scan(&it.id, &it.st, &it.detail) == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	updated := 0
	for _, it := range items {
		cls, code := InferStatusClass(it.st, it.detail)
		newCoarse, _ := CoarseFromClass(cls)
		_, uerr := s.pool.Exec(ctx, `UPDATE v2_credentials SET status=$2, status_class=$3, http_status=$4 WHERE id=$1 AND status_class=''`, it.id, newCoarse, cls, code)
		if uerr == nil {
			updated++
		}
	}
	return updated
}

// listCredentialsSearch filters by plaintext secret (and metadata) in a single
// streaming pass, keeping exact `total` and SQL-identical ordering, then returns
// only the requested [offset, offset+limit) page (decrypting only those rows).
func (s *Store) listCredentialsSearch(ctx context.Context, f CredentialFilter, needle, where string, args []any, limit, offset int, decryptFn func(string) string) ([]*Credential, int, map[string]int, error) {
	q := `SELECT ` + credCols + ` FROM v2_credentials WHERE ` + where +
		` ORDER BY CASE status_class WHEN 'live_callable' THEN 0 WHEN 'live' THEN 1 WHEN 'region_blocked' THEN 2 WHEN 'rate_limited' THEN 3 WHEN 'quota_limited' THEN 4 WHEN 'permission_403' THEN 5 WHEN 'unverified' THEN 6 WHEN 'revoked' THEN 8 WHEN 'oauth_revoked' THEN 8 WHEN 'malformed_secret' THEN 10 WHEN 'unsupported_verifier' THEN 11 ELSE 7 END, updated_at DESC`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows.Close()
	// Keep only matched lightweight IDs + positions so we do not retain 4098
	// decrypted secrets in memory; re-fetch just the page's secrets below.
	type ref struct{ id int64 }
	matched := []ref{}
	for rows.Next() {
		c, err := scanCred(rows, decryptFn)
		if err != nil {
			continue
		}
		if strings.Contains(strings.ToLower(c.Secret), needle) ||
			strings.Contains(strings.ToLower(c.Provider), needle) ||
			strings.Contains(strings.ToLower(c.Kind), needle) ||
			strings.Contains(strings.ToLower(c.SourcePath), needle) ||
			strings.Contains(strings.ToLower(c.SourceURL), needle) ||
			strings.Contains(strings.ToLower(c.BaseURL), needle) ||
			strings.Contains(strings.ToLower(c.StatusDetail), needle) ||
			strings.Contains(strings.ToLower(c.IdentityHint), needle) {
			matched = append(matched, ref{id: c.ID})
		}
	}
	total := len(matched)
	if offset >= total {
		counts, _ := s.CountCredentialsByStatus(ctx)
		return []*Credential{}, total, counts, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	ids := make([]int64, 0, end-offset)
	for _, m := range matched[offset:end] {
		ids = append(ids, m.id)
	}
	// Batch fetch the page rows (decrypt at most `limit` rows).
	rows2, err := s.pool.Query(ctx, `SELECT `+credCols+` FROM v2_credentials WHERE id = ANY($1) ORDER BY CASE status WHEN 'live' THEN 0 WHEN 'unverified' THEN 1 ELSE 2 END, updated_at DESC`, ids)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows2.Close()
	byID := make(map[int64]*Credential, len(ids))
	for rows2.Next() {
		if c, err := scanCred(rows2, decryptFn); err == nil {
			byID[c.ID] = c
		}
	}
	out := make([]*Credential, 0, len(ids))
	for _, id := range ids {
		if c, ok := byID[id]; ok {
			out = append(out, c)
		}
	}
	counts, _ := s.CountCredentialsByStatus(ctx)
	return out, total, counts, nil
}

// CategoryCounts returns full-vault counts grouped by category.
func (s *Store) CategoryCounts(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	rows, err := s.pool.Query(ctx, `SELECT category, count(*) FROM v2_credentials WHERE category <> '' GROUP BY category`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if rows.Scan(&k, &n) == nil {
			out[k] = n
		}
	}
	return out, nil
}

// GroupCounts derives full-vault counts for the three UI groups from classCounts.
func GroupCounts(classCounts map[string]int) map[string]int {
	out := map[string]int{CredGroupAvailable: 0, CredGroupPending: 0, CredGroupDead: 0}
	for cls, n := range classCounts {
		out[GroupForClass(cls)] += n
	}
	return out
}

// UpdateCredentialHints updates derived display-only metadata (category, identity hint).
func (s *Store) UpdateCredentialHints(ctx context.Context, id int64, category, hint string) error {
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET category=$2, identity_hint=$3 WHERE id=$1`, id, category, hint)
	return err
}

// ListAllCredentialsForBackfill loads every credential row (decrypted via callback)
// in batches of 1000 using keyset pagination so 4000+ rows are read efficiently.
func (s *Store) ListAllCredentialsForBackfill(ctx context.Context, decryptFn func(string) string) ([]*Credential, error) {
	out := make([]*Credential, 0, 8192)
	var lastID int64
	for {
		rows, err := s.pool.Query(ctx, `SELECT `+credCols+` FROM v2_credentials WHERE id > $1 ORDER BY id ASC LIMIT 1000`, lastID)
		if err != nil {
			return nil, err
		}
		n := 0
		for rows.Next() {
			c, err := scanCred(rows, decryptFn)
			if err == nil && c != nil {
				out = append(out, c)
				lastID = c.ID
				n++
			}
		}
		rows.Close()
		if n == 0 {
			break
		}
	}
	return out, nil
}

// ApplyBackfillRow persists local re-classification results without touching
// last_checked_at or secret material.
func (s *Store) ApplyBackfillRow(ctx context.Context, id int64, kind, provider, category, hint, coarse, class string, httpStatus int, modelCallable bool) error {
	if category == "" {
		category = DeriveCredentialCategory(provider, kind)
	}
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET
        kind=$2, provider=$3, category=$4, identity_hint=$5, status=$6, status_class=$7, http_status=$8, model_callable=$9
        WHERE id=$1`, id, kind, provider, category, hint, coarse, class, httpStatus, modelCallable && class == ClassLiveCallable)
	return err
}

// PruneNoiseCredentials deletes credential rows that are inherently useless noise:
//   - ephemeral Google OAuth access tokens (ya29.*, expire in ~1h) and revoked OAuth tokens
//   - malformed / truncated secrets and incomplete key pairs (no verifier can ever use them)
//   - generic placeholder rows (provider='credential' / 'openai_compatible') that no
//     Stage-2 verifier pack can check (unsupported_verifier)
//
// Real revoked keys (AI Studio / OpenAI / GitHub etc.) are kept as dedup tombstones so
// the janitor does not re-probe the same dead secret; they are collapsed in the UI dead group.
func (s *Store) PruneNoiseCredentials(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM v2_credentials
        WHERE status_class IN ('oauth_revoked','malformed_secret','incomplete_pair')
           OR kind = 'google_access_token'
           OR (provider IN ('credential','openai_compatible') AND status_class = 'unsupported_verifier')`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// CredentialCategoryCountsForProvider returns category counts limited to one provider.
func (s *Store) CredentialCategoryCountsForProvider(ctx context.Context, provider string) (map[string]int, error) {
	out := map[string]int{}
	rows, err := s.pool.Query(ctx, `SELECT category, count(*) FROM v2_credentials WHERE provider=$1 GROUP BY 1`, provider)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if rows.Scan(&k, &n) == nil {
			out[k] = n
		}
	}
	return out, nil
}

// CredentialProviderCounts returns full-vault counts grouped by provider.
func (s *Store) CredentialProviderCounts(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	rows, err := s.pool.Query(ctx, `SELECT provider, count(*) FROM v2_credentials WHERE provider <> '' GROUP BY 1 ORDER BY 2 DESC`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if rows.Scan(&k, &n) == nil {
			out[k] = n
		}
	}
	return out, nil
}
