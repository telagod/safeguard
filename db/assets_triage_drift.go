package db

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	TriageAILLM         = "ai_llm"
	TriageAdminControl  = "admin_control"
	TriageDataStorage   = "data_storage"
	TriageIdentityAuth  = "identity_auth"
	TriageDevOpsCICloud = "devops_ci_cloud"
	TriageAPIGraphQL    = "api_graphql"
	TriageIoTMobile     = "iot_mobile"
	TriageGeneralWeb    = "general_web"
	TriageEdgeStatic    = "edge_static"
)

// OrderedTriageCategories defines display and priority ordering matching the attack-surface rail.
var OrderedTriageCategories = []string{
	TriageAILLM,
	TriageAdminControl,
	TriageDataStorage,
	TriageIdentityAuth,
	TriageDevOpsCICloud,
	TriageAPIGraphQL,
	TriageIoTMobile,
	TriageGeneralWeb,
	TriageEdgeStatic,
}

var triageAliases = map[string]string{
	TriageAILLM:         TriageAILLM,
	"ai":                TriageAILLM,
	"llm":               TriageAILLM,
	TriageAdminControl:  TriageAdminControl,
	"remote_admin":      TriageAdminControl,
	"admin":             TriageAdminControl,
	"ops":               TriageAdminControl,
	TriageDataStorage:   TriageDataStorage,
	"database_cache":    TriageDataStorage,
	"database":          TriageDataStorage,
	"db":                TriageDataStorage,
	"storage":           TriageDataStorage,
	TriageIdentityAuth:  TriageIdentityAuth,
	"identity":          TriageIdentityAuth,
	"auth":              TriageIdentityAuth,
	TriageDevOpsCICloud: TriageDevOpsCICloud,
	"cloud_supply":      TriageDevOpsCICloud,
	"cloud":             TriageDevOpsCICloud,
	"supply":            TriageDevOpsCICloud,
	"devops":            TriageDevOpsCICloud,
	TriageAPIGraphQL:    TriageAPIGraphQL,
	"api_service":       TriageAPIGraphQL,
	"api":               TriageAPIGraphQL,
	TriageIoTMobile:     TriageIoTMobile,
	"iot_mobile_client": TriageIoTMobile,
	"iot":               TriageIoTMobile,
	"mobile":            TriageIoTMobile,
	TriageGeneralWeb:    TriageGeneralWeb,
	"web_app":           TriageGeneralWeb,
	"webapp":            TriageGeneralWeb,
	"web":               TriageGeneralWeb,
	TriageEdgeStatic:    TriageEdgeStatic,
	"network_infra":     TriageEdgeStatic,
	"network":           TriageEdgeStatic,
	"infra":             TriageEdgeStatic,
}

func NormalizeTriageCategory(c string) string {
	return triageAliases[strings.TrimSpace(strings.ToLower(c))]
}

func ValidTriageCategory(c string) bool {
	return NormalizeTriageCategory(c) != ""
}

func ValidTriageStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "unprocessed", "pending", "new":
		return "unprocessed"
	case "processing", "running", "in_progress":
		return "processing"
	case "done", "completed", "processed":
		return "done"
	case "ignored", "skipped":
		return "ignored"
	default:
		return ""
	}
}

func PriorityTierForScore(score int) string {
	switch {
	case score >= 85:
		return "P0"
	case score >= 70:
		return "P1"
	case score >= 45:
		return "P2"
	default:
		return "P3"
	}
}

func CategoryBaseTier(cat string) string {
	switch NormalizeTriageCategory(cat) {
	case TriageAILLM, TriageAdminControl, TriageDataStorage, TriageIdentityAuth:
		return "P0"
	case TriageDevOpsCICloud, TriageAPIGraphQL, TriageIoTMobile:
		return "P1"
	case TriageGeneralWeb:
		return "P2"
	default:
		return "P3"
	}
}

func DefaultScoreForCategory(cat string) int {
	switch NormalizeTriageCategory(cat) {
	case TriageAILLM:
		return 95
	case TriageAdminControl:
		return 90
	case TriageDataStorage:
		return 88
	case TriageIdentityAuth:
		return 86
	case TriageDevOpsCICloud:
		return 78
	case TriageAPIGraphQL:
		return 74
	case TriageIoTMobile:
		return 64
	case TriageGeneralWeb:
		return 55
	case TriageEdgeStatic:
		return 38
	default:
		return 48
	}
}

type AssetDriftEvent struct {
	ID           int64     `json:"id"`
	AssetID      int64     `json:"asset_id"`
	CompanyID    *int64    `json:"company_id,omitempty"`
	DriftKind    string    `json:"drift_kind"`
	FieldName    string    `json:"field_name"`
	OldValue     string    `json:"old_value"`
	NewValue     string    `json:"new_value"`
	Severity     string    `json:"severity"`
	Acknowledged bool      `json:"acknowledged"`
	CreatedAt    time.Time `json:"created_at"`
}

// ClassifyAssetSurface deterministically scores an asset into one of 9 attack-surface categories.
func ClassifyAssetSurface(a *Asset) (category string, score int, reason string) {
	if a == nil {
		return TriageGeneralWeb, 45, "nil asset"
	}
	var parts []string
	parts = append(parts, a.URL, a.Domain, a.RootDomain, a.PageTitle, a.ServiceName, a.ServiceType, a.AppName, a.AppDescription, a.BundleID, a.Category)
	parts = append(parts, a.Technologies...)
	for _, op := range a.OpenPorts {
		if svc, ok := op["service"].(string); ok {
			parts = append(parts, svc)
		}
		if p, ok := op["port"].(float64); ok {
			parts = append(parts, strconv.Itoa(int(p)))
		}
	}
	if a.Port != nil {
		parts = append(parts, strconv.Itoa(*a.Port))
	}
	hay := strings.ToLower(strings.Join(parts, " "))

	rules := []struct {
		cat    string
		score  int
		reason string
		keys   []string
	}{
		{TriageAILLM, 95, "Matched AI/LLM inference or model gateway surface", []string{
			"ollama", "vllm", "litellm", "open-webui", "one-api", "new-api", "dify", "fastgpt",
			"gradio", "jupyter", "mlflow", "langserve", "triton", "comfyui", "huggingface", "openai", "11434", "chat/completions", "llm",
		}},
		{TriageAdminControl, 90, "Matched admin/ops/monitoring control plane", []string{
			"grafana", "prometheus", "kibana", "portainer", "rancher", "argocd", "harvester",
			"phpmyadmin", "pgadmin", "adminer", "webmin", "cockpit", "nacos", "weblogic", "shiro",
			"ruoyi", "jeecg", "bastion", "堡垒机", "后台", "管理", "控制台", "/admin", "/manage",
			"dashboard", "console", ":22", " 22", "ssh", ":3389", " 3389", "rdp", ":5900", "vnc", "2375", "2376", "6443", "10250",
		}},
		{TriageDataStorage, 88, "Matched datastore/cache/search backend", []string{
			"redis", "6379", "elasticsearch", "9200", "9300", "mongodb", "27017", "postgres", "5432",
			"mysql", "3306", "clickhouse", "minio", "kafka", "rabbitmq", "etcd", "memcached", "11211",
			"9000", "9001", "database", "ftp", "smb",
		}},
		{TriageIdentityAuth, 86, "Matched SSO/identity/authentication surface", []string{
			"keycloak", "okta", "authentik", "authelia", "oauth", "oidc", "saml", "adfs",
			"sso", "ldap", "cognito", "cas", "login", "/auth", "统一认证", "单点登录", "登录",
		}},
		{TriageDevOpsCICloud, 78, "Matched DevOps/CI-CD/cloud supply-chain surface", []string{
			"jenkins", "gitlab", "gitea", "harbor", "nexus", "artifactory", "vault", "consul",
			"nomad", "sonarqube", "airflow", "n8n", "kubelet", "kubernetes", "k8s", "docker",
			"terraform", "registry", "oss", "s3", "bucket", "ci/cd",
		}},
		{TriageAPIGraphQL, 74, "Matched API/Swagger/GraphQL/Actuator surface", []string{
			"swagger", "openapi", "api-docs", "graphql", "graphiql", "actuator", "/api", "/v1", "/v2", "grpc", "redoc", "spring",
		}},
		{TriageIoTMobile, 64, "Matched mobile/App/IoT/ICS protocol surface", []string{
			"mqtt", "1883", "8883", "rtsp", "554", "modbus", "502", "onvif", "hikvision", "dahua",
			"miniapp", "小程序", "android", "ios", ".apk", ".ipa",
		}},
		{TriageEdgeStatic, 28, "Matched static/CDN/parked/redirect edge", []string{
			"cdn", "static", "parked", "cloudflare", "akamai", "fastly", "301 moved", "404 not found",
		}},
	}
	for _, r := range rules {
		for _, k := range r.keys {
			if strings.Contains(hay, k) {
				return r.cat, r.score, fmt.Sprintf("%s (keyword=%q)", r.reason, k)
			}
		}
	}
	switch a.Type {
	case "endpoint":
		return TriageAPIGraphQL, 72, "Discovered API/HTTP endpoint asset"
	case "app":
		return TriageIoTMobile, 62, "Mobile/App/client bundle asset"
	case "root_domain", "subdomain", "ip":
		return TriageEdgeStatic, 38, fmt.Sprintf("Network/domain/IP infrastructure (%s)", a.Type)
	}
	if a.StatusCode != nil && *a.StatusCode >= 200 && *a.StatusCode < 400 {
		return TriageGeneralWeb, 56, "Reachable web/service asset"
	}
	return TriageGeneralWeb, 48, "Default web/service surface classification"
}

// PopulateAssetTriage attaches persisted triage columns to loaded Asset structs in one batch query.
func (s *AssetStore) PopulateAssetTriage(assets []*Asset) error {
	if s == nil || s.db == nil || len(assets) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(assets))
	byID := make(map[int64]*Asset, len(assets))
	for _, a := range assets {
		if a != nil && a.ID > 0 {
			ids = append(ids, a.ID)
			byID[a.ID] = a
		}
	}
	if len(ids) == 0 {
		return nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	rows, err := s.db.Query(`SELECT id, COALESCE(triage_category,''), triage_score, COALESCE(triage_reason,''), triage_override, COALESCE(triage_status,'unprocessed') FROM assets WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var cat, reason, status string
		var score int
		var ov bool
		if err := rows.Scan(&id, &cat, &score, &reason, &ov, &status); err != nil {
			return err
		}
		if a := byID[id]; a != nil {
			if norm := NormalizeTriageCategory(cat); norm != "" {
				cat = norm
			}
			a.TriageCategory = cat
			a.TriageScore = score
			a.TriageReason = reason
			a.TriageOverride = ov
			a.TriageStatus = status
			if cat != "" || score > 0 {
				a.PriorityTier = PriorityTierForScore(score)
			}
		}
	}
	return rows.Err()
}

func (s *AssetStore) autoTriageIfUnset(id int64) {
	if s == nil || id <= 0 {
		return
	}
	q := assetSelectCols + ` WHERE id = $1 AND triage_override = false`
	var rows *sql.Rows
	var err error
	if s.tx != nil {
		rows, err = s.tx.Query(q, id)
	} else if s.db != nil {
		rows, err = s.db.Query(q, id)
	} else {
		return
	}
	if err != nil {
		return
	}
	assets, err := scanAssets(rows)
	rows.Close()
	if err != nil || len(assets) == 0 {
		return
	}
	cat, score, reason := ClassifyAssetSurface(assets[0])
	uq := `UPDATE assets SET triage_category=$2, triage_score=$3, triage_reason=$4, triaged_at=now() WHERE id=$1 AND triage_override=false`
	if s.tx != nil {
		_, _ = s.tx.Exec(uq, id, cat, score, reason)
	} else if s.db != nil {
		_, _ = s.db.Exec(uq, id, cat, score, reason)
	}
}

// EnsureAssetsTriaged classifies all existing assets whose triage_category is empty.
func (d *DB) EnsureAssetsTriaged() (int, error) {
	total := 0
	for {
		rows, err := d.Query(assetSelectCols + ` WHERE COALESCE(triage_category,'') = '' ORDER BY id ASC LIMIT 500`)
		if err != nil {
			return total, err
		}
		assets, err := scanAssets(rows)
		rows.Close()
		if err != nil {
			return total, err
		}
		if len(assets) == 0 {
			return total, nil
		}
		// Fence one nonempty startup batch at a time. Offline maintenance
		// keeps the original per-row commits and partial progress reporting.
		apply := func(exec func(string, ...any) (sql.Result, error)) error {
			for _, a := range assets {
				cat, score, reason := ClassifyAssetSurface(a)
				if _, err := exec(`
UPDATE assets SET triage_category=$2, triage_score=$3, triage_reason=$4, triaged_at=now()
WHERE id=$1 AND triage_override=false`, a.ID, cat, score, reason); err != nil {
					return err
				}
				total++
			}
			return nil
		}
		if d.dispatch == nil {
			if err := apply(d.Exec); err != nil {
				return total, err
			}
		} else {
			before := total
			if err := d.CommitTaskTransition(context.Background(), func(tx *sql.Tx) error {
				return apply(tx.Exec)
			}); err != nil {
				return before, err
			}
		}
		if len(assets) < 500 {
			return total, nil
		}
	}
}

// BatchTriageAssets runs deterministic attack-surface classification on assets, skipping manually overridden ones unless includeOverridden is true.
func (d *DB) BatchTriageAssets(companyID int64, includeOverridden bool, limit int) (int, error) {
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	q := assetSelectCols + ` WHERE 1=1`
	var args []any
	if companyID > 0 {
		args = append(args, companyID)
		q += fmt.Sprintf(" AND company_id=$%d", len(args))
	}
	if !includeOverridden {
		q += ` AND triage_override = false`
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return 0, err
	}
	assets, err := scanAssets(rows)
	rows.Close()
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, a := range assets {
		cat, score, reason := ClassifyAssetSurface(a)
		if _, err := d.Exec(`
UPDATE assets SET triage_category=$2, triage_score=$3, triage_reason=$4, triaged_at=now(),
    triage_override = CASE WHEN $5 THEN false ELSE triage_override END
WHERE id=$1`, a.ID, cat, score, reason, includeOverridden); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

// SetAssetTriageOverride persists a manual operator triage classification.
func (d *DB) SetAssetTriageOverride(assetID int64, category string, score int, reason string) error {
	cat := NormalizeTriageCategory(category)
	if cat == "" {
		return fmt.Errorf("invalid triage_category %q", category)
	}
	if score < 0 {
		score = 0
	} else if score > 100 {
		score = 100
	}
	if score == 0 {
		score = DefaultScoreForCategory(cat)
	}
	return d.UpdateAssetTriage(assetID, &cat, &score, &reason, nil)
}

// UpdateAssetTriage updates category override and/or triage_status on one asset.
func (d *DB) UpdateAssetTriage(assetID int64, category *string, score *int, reason *string, triageStatus *string) error {
	if assetID <= 0 {
		return fmt.Errorf("invalid asset id")
	}
	sets := []string{}
	args := []any{assetID}
	if category != nil && strings.TrimSpace(*category) != "" {
		cat := NormalizeTriageCategory(*category)
		if cat == "" {
			return fmt.Errorf("invalid triage_category %q", *category)
		}
		args = append(args, cat)
		sets = append(sets, fmt.Sprintf("triage_category=$%d", len(args)), "triage_override=true", "triaged_at=now()")
		if score == nil || *score <= 0 {
			def := DefaultScoreForCategory(cat)
			score = &def
		}
	}
	if score != nil {
		sc := *score
		if sc < 0 {
			sc = 0
		} else if sc > 100 {
			sc = 100
		}
		args = append(args, sc)
		sets = append(sets, fmt.Sprintf("triage_score=$%d", len(args)))
	}
	if reason != nil && strings.TrimSpace(*reason) != "" {
		args = append(args, strings.TrimSpace(*reason))
		sets = append(sets, fmt.Sprintf("triage_reason=$%d", len(args)))
	}
	if triageStatus != nil && strings.TrimSpace(*triageStatus) != "" {
		st := ValidTriageStatus(*triageStatus)
		if st == "" {
			return fmt.Errorf("invalid triage_status %q", *triageStatus)
		}
		args = append(args, st)
		sets = append(sets, fmt.Sprintf("triage_status=$%d", len(args)))
	}
	if len(sets) == 0 {
		return fmt.Errorf("nothing to update")
	}
	res, err := d.Exec(`UPDATE assets SET `+strings.Join(sets, ", ")+` WHERE id=$1`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("asset %d not found", assetID)
	}
	return nil
}

type AssetCategorySummary struct {
	Category    string `json:"category"`
	Tier        string `json:"tier"`
	Total       int    `json:"total"`
	Unprocessed int    `json:"unprocessed"`
	Processing  int    `json:"processing"`
	Done        int    `json:"done"`
	Ignored     int    `json:"ignored"`
}

type AssetCategoriesOverview struct {
	Categories         []AssetCategorySummary `json:"categories"`
	TotalAll           int                    `json:"total_all"`
	TotalUnprocessed   int                    `json:"total_unprocessed"`
	HighPriorityCount  int                    `json:"high_priority_count"`
	P0Count            int                    `json:"p0_count"`
	P1Count            int                    `json:"p1_count"`
	HighPriorityAssets []*Asset               `json:"high_priority_assets"`
}

func assetCategoryScope(companyID, taskID int64) (string, []any) {
	where := "WHERE 1=1"
	var args []any
	if companyID > 0 {
		args = append(args, companyID)
		where += fmt.Sprintf(" AND company_id=$%d", len(args))
	}
	if taskID > 0 {
		args = append(args, taskID)
		where += fmt.Sprintf(" AND $%d = ANY(task_ids)", len(args))
	}
	return where, args
}

type AssetPriorityPreview struct {
	ID             int64  `json:"id"`
	Type           string `json:"type"`
	Target         string `json:"target"`
	StatusCode     *int   `json:"status_code,omitempty"`
	TriageCategory string `json:"triage_category"`
	TriageScore    int    `json:"triage_score"`
	PriorityTier   string `json:"priority_tier"`
}

type AssetPrioritySummary struct {
	TotalAll           int                    `json:"total_all"`
	HighPriorityCount  int                    `json:"high_priority_count"`
	P0Count            int                    `json:"p0_count"`
	P1Count            int                    `json:"p1_count"`
	HighPriorityAssets []AssetPriorityPreview `json:"high_priority_assets"`
}

// AssetPrioritySummary reads counts and the six displayed rows in one snapshot.
// Only the bounded label leaves SQL. Never send URL paths, query strings, user
// info, credentials, parameters, page titles or arbitrary asset metadata.
func (d *DB) AssetPrioritySummary(ctx context.Context, companyID, taskID int64) (*AssetPrioritySummary, error) {
	where, args := assetCategoryScope(companyID, taskID)
	rows, err := d.QueryContext(ctx, `
WITH totals AS (
    SELECT COUNT(*) AS total_all,
        COUNT(*) FILTER (WHERE triage_score >= 85 AND triage_status IN ('unprocessed','processing')) AS p0,
        COUNT(*) FILTER (WHERE triage_score >= 70 AND triage_score < 85 AND triage_status IN ('unprocessed','processing')) AS p1
    FROM assets `+where+`
), top_ids AS (
    SELECT id FROM assets `+where+`
        AND triage_score >= 70 AND triage_status IN ('unprocessed','processing')
    ORDER BY triage_score DESC, id DESC LIMIT 6
)
SELECT totals.total_all, totals.p0, totals.p1, COALESCE(a.id,0), COALESCE(left(a.type,40),''),
    left(COALESCE(
        CASE WHEN octet_length(a.url) <= 4096 THEN
            substring(a.url from '(?i)^https?://(?:[^/?#@[:space:]]*@)?((?:[a-z0-9._-]+|\[[a-f0-9:.]+\])(?::[0-9]+)?)(?:[/?#]|$)') END,
        CASE WHEN octet_length(a.domain) <= 255 THEN substring(a.domain from '(?i)^[a-z0-9._-]+$') END,
        CASE WHEN octet_length(a.ip) <= 64 THEN substring(a.ip from '(?i)^[a-f0-9:.]+$') END,
        CASE WHEN octet_length(a.app_name) <= 512 THEN substring(a.app_name from '^[[:alnum:]_. -]+$') END,
        '#' || a.id::text, ''), 160),
    a.status_code, COALESCE(left(a.triage_category,64),''), COALESCE(a.triage_score,0)
FROM totals LEFT JOIN top_ids ON true LEFT JOIN assets a ON a.id = top_ids.id
ORDER BY a.triage_score DESC, a.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &AssetPrioritySummary{HighPriorityAssets: []AssetPriorityPreview{}}
	for rows.Next() {
		var a AssetPriorityPreview
		if err := rows.Scan(&out.TotalAll, &out.P0Count, &out.P1Count, &a.ID, &a.Type,
			&a.Target, &a.StatusCode, &a.TriageCategory, &a.TriageScore); err != nil {
			return nil, err
		}
		if a.ID == 0 { // The LEFT JOIN keeps the totals when there is no preview.
			continue
		}
		a.TriageCategory = NormalizeTriageCategory(a.TriageCategory)
		if a.TriageCategory == "" {
			a.TriageCategory = TriageGeneralWeb
		}
		a.PriorityTier = PriorityTierForScore(a.TriageScore)
		out.HighPriorityAssets = append(out.HighPriorityAssets, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.HighPriorityCount = out.P0Count + out.P1Count
	return out, nil
}

// AssetCategorySummaries computes per-surface counts and top high-priority unprocessed targets.
func (d *DB) AssetCategorySummaries(companyID, taskID int64) (*AssetCategoriesOverview, error) {
	where, args := assetCategoryScope(companyID, taskID)

	byCat := make(map[string]*AssetCategorySummary, len(OrderedTriageCategories))
	ordered := make([]*AssetCategorySummary, 0, len(OrderedTriageCategories))
	for _, cat := range OrderedTriageCategories {
		s := &AssetCategorySummary{Category: cat, Tier: CategoryBaseTier(cat)}
		byCat[cat] = s
		ordered = append(ordered, s)
	}

	rows, err := d.Query(`
SELECT COALESCE(NULLIF(triage_category,''), 'general_web'), COALESCE(NULLIF(triage_status,''), 'unprocessed'), COUNT(*)
FROM assets `+where+` GROUP BY 1, 2`, args...)
	if err != nil {
		return nil, err
	}
	totalAll := 0
	totalUnprocessed := 0
	for rows.Next() {
		var cat, st string
		var cnt int
		if err := rows.Scan(&cat, &st, &cnt); err != nil {
			rows.Close()
			return nil, err
		}
		norm := NormalizeTriageCategory(cat)
		if norm == "" {
			norm = TriageGeneralWeb
		}
		sum := byCat[norm]
		sum.Total += cnt
		totalAll += cnt
		switch ValidTriageStatus(st) {
		case "processing":
			sum.Processing += cnt
		case "done":
			sum.Done += cnt
		case "ignored":
			sum.Ignored += cnt
		default:
			sum.Unprocessed += cnt
			totalUnprocessed += cnt
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	var highCount, p0Count, p1Count int
	if err := d.QueryRow(`
SELECT
    COUNT(*) FILTER (WHERE triage_score >= 70 AND triage_status IN ('unprocessed','processing')),
    COUNT(*) FILTER (WHERE triage_score >= 85 AND triage_status IN ('unprocessed','processing')),
    COUNT(*) FILTER (WHERE triage_score >= 70 AND triage_score < 85 AND triage_status IN ('unprocessed','processing'))
FROM assets `+where, args...).Scan(&highCount, &p0Count, &p1Count); err != nil {
		return nil, err
	}

	topRows, err := d.Query(assetSelectCols+" "+where+` AND triage_score >= 70 AND triage_status IN ('unprocessed','processing') ORDER BY triage_score DESC, id DESC LIMIT 10`, args...)
	if err != nil {
		return nil, err
	}
	highAssets, err := scanAssets(topRows)
	topRows.Close()
	if err != nil {
		return nil, err
	}
	if len(highAssets) > 0 {
		_ = d.Assets().PopulateAssetTriage(highAssets)
	}
	if highAssets == nil {
		highAssets = []*Asset{}
	}

	catsOut := make([]AssetCategorySummary, len(ordered))
	for i, s := range ordered {
		catsOut[i] = *s
	}
	return &AssetCategoriesOverview{
		Categories:         catsOut,
		TotalAll:           totalAll,
		TotalUnprocessed:   totalUnprocessed,
		HighPriorityCount:  highCount,
		P0Count:            p0Count,
		P1Count:            p1Count,
		HighPriorityAssets: highAssets,
	}, nil
}

type SurfaceAssetFilter struct {
	Type         string
	Category     string
	Priority     string // high | p0 | p1 | p2 | p3 | all
	TriageStatus string
	Query        string
	CompanyID    int64
	TaskID       int64
	Limit        int
	Offset       int
}

// QueryAssetsBySurface lists assets filtered by attack-surface category, priority tier, triage status, and search query.
func (d *DB) QueryAssetsBySurface(f SurfaceAssetFilter) ([]*Asset, int, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	where := "WHERE 1=1"
	var args []any

	if typ := strings.TrimSpace(f.Type); typ != "" && typ != "all" && typ != "surface" {
		args = append(args, typ)
		where += fmt.Sprintf(" AND type=$%d", len(args))
	}
	if f.CompanyID > 0 {
		args = append(args, f.CompanyID)
		where += fmt.Sprintf(" AND company_id=$%d", len(args))
	}
	if f.TaskID > 0 {
		args = append(args, f.TaskID)
		where += fmt.Sprintf(" AND $%d = ANY(task_ids)", len(args))
	}
	if cat := NormalizeTriageCategory(f.Category); cat != "" {
		args = append(args, cat)
		where += fmt.Sprintf(" AND triage_category=$%d", len(args))
	}
	switch strings.ToLower(strings.TrimSpace(f.Priority)) {
	case "high":
		where += " AND triage_score >= 70"
	case "p0":
		where += " AND triage_score >= 85"
	case "p1":
		where += " AND triage_score >= 70 AND triage_score < 85"
	case "p2":
		where += " AND triage_score >= 45 AND triage_score < 70"
	case "p3":
		where += " AND triage_score < 45"
	}
	if st := ValidTriageStatus(f.TriageStatus); st != "" {
		args = append(args, st)
		where += fmt.Sprintf(" AND triage_status=$%d", len(args))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+q+"%")
		n := len(args)
		where += fmt.Sprintf(` AND (
			COALESCE(url,'') ILIKE $%d OR COALESCE(domain,'') ILIKE $%d OR COALESCE(root_domain,'') ILIKE $%d OR
			COALESCE(ip,'') ILIKE $%d OR COALESCE(page_title,'') ILIKE $%d OR COALESCE(service_name,'') ILIKE $%d OR
			COALESCE(app_name,'') ILIKE $%d OR COALESCE(triage_reason,'') ILIKE $%d OR array_to_string(technologies, ',') ILIKE $%d
		)`, n, n, n, n, n, n, n, n, n)
	}

	var total int
	if err := d.QueryRow("SELECT COUNT(*) FROM assets "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if f.Offset >= total {
		return []*Asset{}, total, nil
	}

	args = append(args, f.Limit, f.Offset)
	q := assetSelectCols + " " + where + fmt.Sprintf(" ORDER BY triage_score DESC, id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, 0, err
	}
	assets, err := scanAssets(rows)
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	_ = d.Assets().PopulateAssetTriage(assets)
	if assets == nil {
		assets = []*Asset{}
	}
	return assets, total, nil
}

func (d *DB) ListAssetDriftEvents(companyID int64, unackOnly bool, limit int) ([]*AssetDriftEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT id, COALESCE(asset_id,0), company_id, drift_kind, field_name, old_value, new_value, severity, acknowledged, created_at FROM asset_drift_events WHERE 1=1`
	var args []any
	if companyID > 0 {
		args = append(args, companyID)
		q += fmt.Sprintf(" AND company_id=$%d", len(args))
	}
	if unackOnly {
		q += ` AND acknowledged = false`
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AssetDriftEvent{}
	for rows.Next() {
		var ev AssetDriftEvent
		var cid sql.NullInt64
		if err := rows.Scan(&ev.ID, &ev.AssetID, &cid, &ev.DriftKind, &ev.FieldName, &ev.OldValue, &ev.NewValue, &ev.Severity, &ev.Acknowledged, &ev.CreatedAt); err != nil {
			return nil, err
		}
		if cid.Valid {
			v := cid.Int64
			ev.CompanyID = &v
		}
		out = append(out, &ev)
	}
	return out, rows.Err()
}

func (d *DB) AckAssetDriftEvent(id int64) error {
	_, err := d.Exec(`UPDATE asset_drift_events SET acknowledged=true WHERE id=$1`, id)
	return err
}

func (d *DB) NewAssetDriftSince(lastID int64, limit int) ([]*AssetDriftEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Query(`
SELECT id, COALESCE(asset_id,0), company_id, drift_kind, field_name, old_value, new_value, severity, acknowledged, created_at
FROM asset_drift_events WHERE id > $1 ORDER BY id ASC LIMIT $2`, lastID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AssetDriftEvent{}
	for rows.Next() {
		var ev AssetDriftEvent
		var cid sql.NullInt64
		if err := rows.Scan(&ev.ID, &ev.AssetID, &cid, &ev.DriftKind, &ev.FieldName, &ev.OldValue, &ev.NewValue, &ev.Severity, &ev.Acknowledged, &ev.CreatedAt); err != nil {
			return nil, err
		}
		if cid.Valid {
			v := cid.Int64
			ev.CompanyID = &v
		}
		out = append(out, &ev)
	}
	return out, rows.Err()
}

// MarkAssetsTriageProcessing transitions unprocessed assets into processing when an intent claims them.
func (s *AssetStore) MarkAssetsTriageProcessing(assetIDs []int64) {
	if s == nil || s.db == nil || len(assetIDs) == 0 {
		return
	}
	_, _ = s.db.Exec(`
UPDATE assets
   SET triage_status='processing'
 WHERE id = ANY($1::bigint[])
   AND COALESCE(triage_status,'unprocessed') = 'unprocessed'`, assetIDs)
}

// MarkAssetsTriageDoneIfQuiescent advances assets to done once no open or running intent still targets them.
func (s *AssetStore) MarkAssetsTriageDoneIfQuiescent(assetIDs []int64) {
	if s == nil || s.db == nil || len(assetIDs) == 0 {
		return
	}
	_, _ = s.db.Exec(`
UPDATE assets a
   SET triage_status='done'
 WHERE a.id = ANY($1::bigint[])
   AND COALESCE(a.triage_status,'unprocessed') IN ('unprocessed','processing')
   AND NOT EXISTS (
     SELECT 1
     FROM exploration_anchors ea
     JOIN exploration_nodes en ON en.id=ea.node_id
     WHERE ea.asset_id=a.id
       AND en.kind='intent'
       AND en.state IN ('open','running')
   )`, assetIDs)
}
