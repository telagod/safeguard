package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Asset is a persistent recon asset (domain, IP, service, endpoint, app) shared
// across runs and Bots.
type Asset struct {
	ID             int64           `json:"id"`
	Type           string          `json:"type"`
	DedupKey       string          `json:"dedup_key"`
	Domain         string          `json:"domain,omitempty"`
	RootDomain     string          `json:"root_domain,omitempty"`
	IP             string          `json:"ip,omitempty"`
	Port           int             `json:"port,omitempty"`
	URL            string          `json:"url,omitempty"`
	ServiceName    string          `json:"service_name,omitempty"`
	ServiceType    string          `json:"service_type,omitempty"`
	AppName        string          `json:"app_name,omitempty"`
	Method         string          `json:"method,omitempty"`
	StatusCode     int             `json:"status_code,omitempty"`
	ContentLength  int64           `json:"content_length,omitempty"`
	PageTitle      string          `json:"page_title,omitempty"`
	ICP            string          `json:"icp,omitempty"`
	Technologies   []string        `json:"technologies"`
	OpenPorts      json.RawMessage `json:"open_ports,omitempty"`
	Extra          json.RawMessage `json:"extra,omitempty"`
	TriageCategory string          `json:"triage_category,omitempty"`
	TriageScore    int             `json:"triage_score"`
	TriageReason   string          `json:"triage_reason,omitempty"`
	TriageStatus   string          `json:"triage_status,omitempty"`
	Notes          string          `json:"notes,omitempty"`
	Tags           []string        `json:"tags"`
	RunID          string          `json:"run_id,omitempty"`
	Source         string          `json:"source"`
	LegacyID       int64           `json:"legacy_id,omitempty"`
	FirstSeen      time.Time       `json:"first_seen"`
	LastSeen       time.Time       `json:"last_seen"`
}

// HTTPRecord is one recorded HTTP request/response exchange.
type HTTPRecord struct {
	ID                int64     `json:"id"`
	RunID             string    `json:"run_id,omitempty"`
	TS                time.Time `json:"ts"`
	Method            string    `json:"method"`
	URL               string    `json:"url"`
	Host              string    `json:"host"`
	Scheme            string    `json:"scheme"`
	StatusCode        int       `json:"status_code"`
	ReqHeaders        string    `json:"req_headers,omitempty"`
	ReqBody           string    `json:"req_body,omitempty"`
	RespHeaders       string    `json:"resp_headers,omitempty"`
	RespBody          string    `json:"resp_body,omitempty"`
	RespBodyTruncated bool      `json:"resp_body_truncated"`
	ContentType       string    `json:"content_type,omitempty"`
	BytesOut          int64     `json:"bytes_out"`
	BytesIn           int64     `json:"bytes_in"`
	DurationMS        int64     `json:"duration_ms"`
	Source            string    `json:"source"`
}

func (s *Store) migrateAssetsAndTraffic(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS v2_assets (
            id BIGSERIAL PRIMARY KEY,
            type TEXT NOT NULL,
            dedup_key TEXT NOT NULL UNIQUE,
            domain TEXT NOT NULL DEFAULT '',
            root_domain TEXT NOT NULL DEFAULT '',
            ip TEXT NOT NULL DEFAULT '',
            port INT NOT NULL DEFAULT 0,
            url TEXT NOT NULL DEFAULT '',
            service_name TEXT NOT NULL DEFAULT '',
            service_type TEXT NOT NULL DEFAULT '',
            app_name TEXT NOT NULL DEFAULT '',
            method TEXT NOT NULL DEFAULT '',
            status_code INT NOT NULL DEFAULT 0,
            content_length BIGINT NOT NULL DEFAULT 0,
            page_title TEXT NOT NULL DEFAULT '',
            icp TEXT NOT NULL DEFAULT '',
            technologies JSONB NOT NULL DEFAULT '[]'::jsonb,
            open_ports JSONB NOT NULL DEFAULT '[]'::jsonb,
            extra JSONB NOT NULL DEFAULT '{}'::jsonb,
            triage_category TEXT NOT NULL DEFAULT '',
            triage_score INT NOT NULL DEFAULT 0,
            triage_reason TEXT NOT NULL DEFAULT '',
            triage_status TEXT NOT NULL DEFAULT '',
            notes TEXT NOT NULL DEFAULT '',
            tags JSONB NOT NULL DEFAULT '[]'::jsonb,
            run_id TEXT NOT NULL DEFAULT '',
            source TEXT NOT NULL DEFAULT 'auto',
            legacy_id BIGINT NOT NULL DEFAULT 0,
            first_seen TIMESTAMPTZ NOT NULL DEFAULT now(),
            last_seen TIMESTAMPTZ NOT NULL DEFAULT now(),
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )`,
		`CREATE INDEX IF NOT EXISTS v2_assets_type_idx ON v2_assets(type)`,
		`CREATE INDEX IF NOT EXISTS v2_assets_root_idx ON v2_assets(root_domain)`,
		`CREATE INDEX IF NOT EXISTS v2_assets_ip_idx ON v2_assets(ip)`,
		`CREATE INDEX IF NOT EXISTS v2_assets_lastseen_idx ON v2_assets(last_seen DESC)`,
		`CREATE TABLE IF NOT EXISTS v2_http_records (
            id BIGSERIAL PRIMARY KEY,
            run_id TEXT NOT NULL DEFAULT '',
            ts TIMESTAMPTZ NOT NULL DEFAULT now(),
            method TEXT NOT NULL,
            url TEXT NOT NULL,
            host TEXT NOT NULL,
            scheme TEXT NOT NULL DEFAULT 'http',
            status_code INT NOT NULL DEFAULT 0,
            req_headers TEXT NOT NULL DEFAULT '',
            req_body TEXT NOT NULL DEFAULT '',
            resp_headers TEXT NOT NULL DEFAULT '',
            resp_body TEXT NOT NULL DEFAULT '',
            resp_body_truncated BOOLEAN NOT NULL DEFAULT FALSE,
            content_type TEXT NOT NULL DEFAULT '',
            bytes_out BIGINT NOT NULL DEFAULT 0,
            bytes_in BIGINT NOT NULL DEFAULT 0,
            duration_ms BIGINT NOT NULL DEFAULT 0,
            source TEXT NOT NULL DEFAULT 'bridge'
        )`,
		`CREATE INDEX IF NOT EXISTS v2_http_run_idx ON v2_http_records(run_id, id DESC)`,
		`CREATE INDEX IF NOT EXISTS v2_http_host_idx ON v2_http_records(host)`,
		`CREATE INDEX IF NOT EXISTS v2_http_ts_idx ON v2_http_records(ts DESC)`,
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

const assetCols = `id, type, dedup_key, domain, root_domain, ip, port, url, service_name, service_type, app_name, method, status_code, content_length, page_title, icp, technologies, open_ports, extra, triage_category, triage_score, triage_reason, triage_status, notes, tags, run_id, source, legacy_id, first_seen, last_seen`

func scanAsset(row interface{ Scan(...any) error }) (*Asset, error) {
	var a Asset
	var tech, tags []byte
	if err := row.Scan(&a.ID, &a.Type, &a.DedupKey, &a.Domain, &a.RootDomain, &a.IP, &a.Port, &a.URL,
		&a.ServiceName, &a.ServiceType, &a.AppName, &a.Method, &a.StatusCode, &a.ContentLength, &a.PageTitle, &a.ICP,
		&tech, &a.OpenPorts, &a.Extra, &a.TriageCategory, &a.TriageScore, &a.TriageReason, &a.TriageStatus,
		&a.Notes, &tags, &a.RunID, &a.Source, &a.LegacyID, &a.FirstSeen, &a.LastSeen); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(tech, &a.Technologies)
	_ = json.Unmarshal(tags, &a.Tags)
	return &a, nil
}

// UpsertAsset inserts or merges an asset by dedup_key. Fields not supplied by
// the incoming observation keep their previous non-empty values.
func (s *Store) UpsertAsset(ctx context.Context, a *Asset) (*Asset, error) {
	if a.DedupKey == "" {
		return nil, errors.New("dedup_key required")
	}
	tech, _ := json.Marshal(nonNilStrings(a.Technologies))
	tags, _ := json.Marshal(nonNilStrings(a.Tags))
	openPorts := a.OpenPorts
	if len(openPorts) == 0 {
		openPorts = json.RawMessage(`[]`)
	}
	extra := a.Extra
	if len(extra) == 0 {
		extra = json.RawMessage(`{}`)
	}
	src := a.Source
	if src == "" {
		src = "auto"
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_assets
        (type, dedup_key, domain, root_domain, ip, port, url, service_name, service_type, app_name, method, status_code, content_length, page_title, icp, technologies, open_ports, extra, triage_category, triage_score, triage_reason, triage_status, notes, tags, run_id, source, legacy_id, first_seen, last_seen, updated_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,COALESCE(NULLIF($28::timestamptz,'-infinity'::timestamptz),now()),now(),now())
        ON CONFLICT (dedup_key) DO UPDATE SET
            type = EXCLUDED.type,
            domain = CASE WHEN EXCLUDED.domain <> '' THEN EXCLUDED.domain ELSE v2_assets.domain END,
            root_domain = CASE WHEN EXCLUDED.root_domain <> '' THEN EXCLUDED.root_domain ELSE v2_assets.root_domain END,
            ip = CASE WHEN EXCLUDED.ip <> '' THEN EXCLUDED.ip ELSE v2_assets.ip END,
            port = CASE WHEN EXCLUDED.port > 0 THEN EXCLUDED.port ELSE v2_assets.port END,
            url = CASE WHEN EXCLUDED.url <> '' THEN EXCLUDED.url ELSE v2_assets.url END,
            service_name = CASE WHEN EXCLUDED.service_name <> '' THEN EXCLUDED.service_name ELSE v2_assets.service_name END,
            service_type = CASE WHEN EXCLUDED.service_type <> '' THEN EXCLUDED.service_type ELSE v2_assets.service_type END,
            app_name = CASE WHEN EXCLUDED.app_name <> '' THEN EXCLUDED.app_name ELSE v2_assets.app_name END,
            method = CASE WHEN EXCLUDED.method <> '' THEN EXCLUDED.method ELSE v2_assets.method END,
            status_code = CASE WHEN EXCLUDED.status_code > 0 THEN EXCLUDED.status_code ELSE v2_assets.status_code END,
            content_length = CASE WHEN EXCLUDED.content_length > 0 THEN EXCLUDED.content_length ELSE v2_assets.content_length END,
            page_title = CASE WHEN EXCLUDED.page_title <> '' THEN EXCLUDED.page_title ELSE v2_assets.page_title END,
            icp = CASE WHEN EXCLUDED.icp <> '' THEN EXCLUDED.icp ELSE v2_assets.icp END,
            technologies = CASE WHEN EXCLUDED.technologies <> '[]'::jsonb THEN EXCLUDED.technologies ELSE v2_assets.technologies END,
            open_ports = CASE WHEN EXCLUDED.open_ports <> '[]'::jsonb THEN EXCLUDED.open_ports ELSE v2_assets.open_ports END,
            triage_category = CASE WHEN EXCLUDED.triage_category <> '' AND v2_assets.triage_category = '' THEN EXCLUDED.triage_category ELSE v2_assets.triage_category END,
            triage_score = CASE WHEN EXCLUDED.triage_score > v2_assets.triage_score THEN EXCLUDED.triage_score ELSE v2_assets.triage_score END,
            triage_reason = CASE WHEN EXCLUDED.triage_reason <> '' AND v2_assets.triage_reason = '' THEN EXCLUDED.triage_reason ELSE v2_assets.triage_reason END,
            run_id = CASE WHEN EXCLUDED.run_id <> '' THEN EXCLUDED.run_id ELSE v2_assets.run_id END,
            last_seen = now(), updated_at = now()`,
		a.Type, a.DedupKey, a.Domain, a.RootDomain, a.IP, a.Port, a.URL, a.ServiceName, a.ServiceType, a.AppName,
		a.Method, a.StatusCode, a.ContentLength, a.PageTitle, a.ICP, tech, openPorts, extra, a.TriageCategory,
		a.TriageScore, a.TriageReason, a.TriageStatus, a.Notes, tags, a.RunID, src, a.LegacyID, a.FirstSeen.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	return scanAsset(s.pool.QueryRow(ctx, `SELECT `+assetCols+` FROM v2_assets WHERE dedup_key=$1`, a.DedupKey))
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// AssetFilter filters asset queries.
type AssetFilter struct {
	Type           string
	Q              string
	TriageCategory string
	TriageStatus   string
	MinScore       int
	RootDomain     string
	Limit          int
	Offset         int
}

func (s *Store) QueryAssets(ctx context.Context, f AssetFilter) ([]*Asset, int64, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	where := `($1='' OR type=$1)
          AND ($2='' OR domain ILIKE '%'||$2||'%' OR root_domain ILIKE '%'||$2||'%' OR ip ILIKE '%'||$2||'%' OR url ILIKE '%'||$2||'%' OR page_title ILIKE '%'||$2||'%' OR app_name ILIKE '%'||$2||'%' OR notes ILIKE '%'||$2||'%')
          AND ($3='' OR triage_category=$3)
          AND ($4=0 OR triage_score >= $4)
          AND ($5='' OR root_domain=$5)
          AND ($6='' OR triage_status=$6)`
	var total int64
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM v2_assets WHERE `+where, f.Type, f.Q, f.TriageCategory, f.MinScore, f.RootDomain, f.TriageStatus).Scan(&total)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+assetCols+` FROM v2_assets WHERE `+where+` ORDER BY triage_score DESC, last_seen DESC LIMIT $7 OFFSET $8`,
		f.Type, f.Q, f.TriageCategory, f.MinScore, f.RootDomain, f.TriageStatus, f.Limit, maxInt(0, f.Offset))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*Asset{}
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

func (s *Store) GetAsset(ctx context.Context, id int64) (*Asset, error) {
	return scanAsset(s.pool.QueryRow(ctx, `SELECT `+assetCols+` FROM v2_assets WHERE id=$1`, id))
}

func (s *Store) UpdateAssetMeta(ctx context.Context, id int64, notes, triageStatus string, tags []string) (*Asset, error) {
	cur, err := s.GetAsset(ctx, id)
	if err != nil {
		return nil, err
	}
	if notes == "" {
		notes = cur.Notes
	}
	if triageStatus == "" {
		triageStatus = cur.TriageStatus
	}
	if tags == nil {
		tags = cur.Tags
	}
	tb, _ := json.Marshal(nonNilStrings(tags))
	if _, err := s.pool.Exec(ctx, `UPDATE v2_assets SET notes=$2, triage_status=$3, tags=$4, updated_at=now() WHERE id=$1`, id, notes, triageStatus, tb); err != nil {
		return nil, err
	}
	return s.GetAsset(ctx, id)
}

func (s *Store) DeleteAsset(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM v2_assets WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) AssetCountsByType(ctx context.Context) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT type, count(*) FROM v2_assets GROUP BY type`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, nil
}

const httpRecCols = `id, run_id, ts, method, url, host, scheme, status_code, req_headers, req_body, resp_headers, resp_body, resp_body_truncated, content_type, bytes_out, bytes_in, duration_ms, source`

func scanHTTPRec(row interface{ Scan(...any) error }) (*HTTPRecord, error) {
	var r HTTPRecord
	if err := row.Scan(&r.ID, &r.RunID, &r.TS, &r.Method, &r.URL, &r.Host, &r.Scheme, &r.StatusCode,
		&r.ReqHeaders, &r.ReqBody, &r.RespHeaders, &r.RespBody, &r.RespBodyTruncated, &r.ContentType,
		&r.BytesOut, &r.BytesIn, &r.DurationMS, &r.Source); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &r, nil
}

func (s *Store) InsertHTTPRecord(ctx context.Context, r *HTTPRecord) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO v2_http_records
        (run_id, method, url, host, scheme, status_code, req_headers, req_body, resp_headers, resp_body, resp_body_truncated, content_type, bytes_out, bytes_in, duration_ms, source)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		r.RunID, r.Method, r.URL, r.Host, r.Scheme, r.StatusCode, r.ReqHeaders, r.ReqBody,
		r.RespHeaders, r.RespBody, r.RespBodyTruncated, r.ContentType, r.BytesOut, r.BytesIn, r.DurationMS, r.Source)
	return err
}

func (s *Store) QueryHTTPRecords(ctx context.Context, q, host, method, runID string, minStatus, limit int) ([]*HTTPRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// List returns metadata + first 4KB of response body; full body via GetHTTPRecord.
	rows, err := s.pool.Query(ctx, `SELECT id, run_id, ts, method, url, host, scheme, status_code, '', '', resp_headers, left(resp_body, 4096), resp_body_truncated, content_type, bytes_out, bytes_in, duration_ms, source
        FROM v2_http_records
        WHERE ($1='' OR url ILIKE '%'||$1||'%' OR host ILIKE '%'||$1||'%' OR left(resp_body, 8192) ILIKE '%'||$1||'%')
          AND ($2='' OR host ILIKE '%'||$2||'%')
          AND ($3='' OR method=$3)
          AND ($4='' OR run_id=$4)
          AND ($5=0 OR status_code=$5)
        ORDER BY id DESC LIMIT $6`, q, host, method, runID, minStatus, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*HTTPRecord{}
	for rows.Next() {
		r, err := scanHTTPRec(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetHTTPRecord(ctx context.Context, id int64) (*HTTPRecord, error) {
	return scanHTTPRec(s.pool.QueryRow(ctx, `SELECT `+httpRecCols+` FROM v2_http_records WHERE id=$1`, id))
}
