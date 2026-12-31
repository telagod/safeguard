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
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_credentials
        (secret_fp, secret_enc, kind, provider, base_url, source_url, source_path, run_id, item_id, bot_id, source_kind, status, created_at, updated_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now(),now())
        ON CONFLICT (secret_fp) DO UPDATE SET
            kind = CASE WHEN EXCLUDED.kind <> '' THEN EXCLUDED.kind ELSE v2_credentials.kind END,
            provider = CASE WHEN EXCLUDED.provider <> '' THEN EXCLUDED.provider ELSE v2_credentials.provider END,
            base_url = CASE WHEN EXCLUDED.base_url <> '' THEN EXCLUDED.base_url ELSE v2_credentials.base_url END,
            source_url = CASE WHEN EXCLUDED.source_url <> '' AND v2_credentials.source_url = '' THEN EXCLUDED.source_url ELSE v2_credentials.source_url END,
            source_path = CASE WHEN EXCLUDED.source_path <> '' AND v2_credentials.source_path = '' THEN EXCLUDED.source_path ELSE v2_credentials.source_path END,
            run_id = CASE WHEN EXCLUDED.run_id <> '' AND v2_credentials.run_id = '' THEN EXCLUDED.run_id ELSE v2_credentials.run_id END,
            item_id = CASE WHEN EXCLUDED.item_id <> '' AND v2_credentials.item_id = '' THEN EXCLUDED.item_id ELSE v2_credentials.item_id END,
            bot_id = CASE WHEN EXCLUDED.bot_id <> '' AND v2_credentials.bot_id = '' THEN EXCLUDED.bot_id ELSE v2_credentials.bot_id END,
            updated_at = now()`,
		fp, enc, c.Kind, c.Provider, c.BaseURL, c.SourceURL, c.SourcePath, c.RunID, c.ItemID, c.BotID, c.SourceKind, c.Status)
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
		&checked, &c.CreatedAt, &c.UpdatedAt, &c.StatusClass, &c.HTTPStatus)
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
	return &c, nil
}

const credCols = `id, secret_fp, secret_enc, kind, provider, base_url, source_url, source_path, run_id, item_id, bot_id, source_kind, status, status_detail, model_callable, spend_usd, spend_known, last_checked_at, created_at, updated_at, status_class, http_status`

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
		` ORDER BY CASE status WHEN 'live' THEN 0 WHEN 'unverified' THEN 1 ELSE 2 END, updated_at DESC LIMIT $` +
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
	rows, err := s.pool.Query(ctx, `SELECT `+credCols+` FROM v2_credentials
        WHERE status IN ('unverified', 'error') AND (last_checked_at IS NULL OR last_checked_at < now() - make_interval(mins => $1))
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
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET
        status=$2, status_detail=$3, model_callable=$4, spend_usd=$5, spend_known=$6, last_checked_at=now(), updated_at=now()
        WHERE id=$1`, id, status, detail, modelCallable, spendUSD, spendKnown)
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
	_, err := s.pool.Exec(ctx, `UPDATE v2_credentials SET status='unverified', status_detail='', last_checked_at=NULL WHERE id=$1`, id)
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
		` ORDER BY CASE status WHEN 'live' THEN 0 WHEN 'unverified' THEN 1 ELSE 2 END, updated_at DESC`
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
			strings.Contains(strings.ToLower(c.StatusDetail), needle) {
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
