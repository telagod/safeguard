package db

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	TriageAILLM         = "ai_llm"
	TriageIdentityAuth  = "identity_auth"
	TriageAdminControl  = "admin_control"
	TriageDevOpsCICloud = "devops_ci_cloud"
	TriageAPIGraphQL    = "api_graphql"
	TriageDataStorage   = "data_storage"
	TriageEdgeStatic    = "edge_static"
	TriageGeneralWeb    = "general_web"
)

var validTriageCategories = map[string]bool{
	TriageAILLM:         true,
	TriageIdentityAuth:  true,
	TriageAdminControl:  true,
	TriageDevOpsCICloud: true,
	TriageAPIGraphQL:    true,
	TriageDataStorage:   true,
	TriageEdgeStatic:    true,
	TriageGeneralWeb:    true,
}

func ValidTriageCategory(c string) bool {
	return validTriageCategories[strings.TrimSpace(strings.ToLower(c))]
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

// ClassifyAssetSurface deterministically scores an asset into one of 8 attack-surface categories.
func ClassifyAssetSurface(a *Asset) (category string, score int, reason string) {
	if a == nil {
		return TriageGeneralWeb, 45, "nil asset"
	}
	var parts []string
	parts = append(parts, a.URL, a.Domain, a.PageTitle, a.ServiceName, a.AppName)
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
		{TriageAILLM, 95, "Matched AI/LLM inference or model gateway surface", []string{"ollama", "vllm", "litellm", "open-webui", "one-api", "new-api", "dify", "fastgpt", "gradio", "jupyter", "mlflow", "langserve", "11434", "huggingface", "openai", "llm"}},
		{TriageIdentityAuth, 90, "Matched SSO/identity/authentication surface", []string{"keycloak", "okta", "authentik", "authelia", "oauth", "oidc", "saml", "adfs", "sso", "ldap", "cognito", "login", "/auth"}},
		{TriageAdminControl, 88, "Matched admin/monitoring control plane", []string{"grafana", "prometheus", "kibana", "portainer", "rancher", "argocd", "harvester", "phpmyadmin", "pgadmin", "webmin", "cockpit", "/admin", "dashboard", "console"}},
		{TriageDevOpsCICloud, 85, "Matched DevOps/CI-CD/container registry surface", []string{"jenkins", "gitlab", "gitea", "harbor", "nexus", "artifactory", "vault", "consul", "nomad", "sonarqube", "kubelet", "10250", "5000", "registry", "docker", "terraform"}},
		{TriageDataStorage, 85, "Matched datastore/cache/search backend", []string{"redis", "6379", "elasticsearch", "9200", "mongodb", "27017", "postgres", "5432", "mysql", "3306", "clickhouse", "minio", "kafka", "rabbitmq", "etcd", "memcached"}},
		{TriageAPIGraphQL, 80, "Matched API/Swagger/GraphQL/Actuator surface", []string{"swagger", "openapi", "graphql", "graphiql", "actuator", "/api", "/v1", "/v2", "grpc", "redoc"}},
		{TriageEdgeStatic, 25, "Matched static/CDN/parked/redirect edge", []string{"cdn", "static", "parked", "cloudflare", "akamai", "fastly", "301 moved", "404 not found"}},
	}
	for _, r := range rules {
		for _, k := range r.keys {
			if strings.Contains(hay, k) {
				return r.cat, r.score, fmt.Sprintf("%s (keyword=%q)", r.reason, k)
			}
		}
	}
	if a.StatusCode != nil && *a.StatusCode >= 200 && *a.StatusCode < 300 {
		return TriageGeneralWeb, 55, "Reachable web/service asset (HTTP 2xx)"
	}
	return TriageGeneralWeb, 45, "Default web/network surface classification"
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
	rows, err := s.db.Query(`SELECT id, COALESCE(triage_category,''), triage_score, COALESCE(triage_reason,''), triage_override FROM assets WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var cat, reason string
		var score int
		var ov bool
		if err := rows.Scan(&id, &cat, &score, &reason, &ov); err != nil {
			return err
		}
		if a := byID[id]; a != nil {
			a.TriageCategory = cat
			a.TriageScore = score
			a.TriageReason = reason
			a.TriageOverride = ov
		}
	}
	return rows.Err()
}

// BatchTriageAssets runs deterministic attack-surface classification on assets, skipping manually overridden ones unless includeOverridden is true.
func (d *DB) BatchTriageAssets(companyID int64, includeOverridden bool, limit int) (int, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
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
	cat := strings.ToLower(strings.TrimSpace(category))
	if !ValidTriageCategory(cat) {
		return fmt.Errorf("invalid triage_category %q", category)
	}
	if score < 0 {
		score = 0
	} else if score > 100 {
		score = 100
	}
	res, err := d.Exec(`UPDATE assets SET triage_category=$2, triage_score=$3, triage_reason=$4, triage_override=true, triaged_at=now() WHERE id=$1`,
		assetID, cat, score, strings.TrimSpace(reason))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("asset %d not found", assetID)
	}
	return nil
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
