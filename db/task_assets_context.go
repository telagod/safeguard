package db

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// directTaskContextCTE is the current task plus exactly its explicitly related
// source tasks. It is deliberately non-recursive.
const directTaskContextCTE = `
context_tasks AS (
  SELECT t.id AS task_id, t.exploration_id
  FROM tasks t
  WHERE t.id=$1 AND t.deleted_at IS NULL
  UNION ALL
  SELECT source.id, source.exploration_id
  FROM task_relations relation
  JOIN tasks source ON source.id=relation.source_task_id AND source.deleted_at IS NULL
  WHERE relation.task_id=$1
)`

// Cross-company scope is opt-in. A task with approved company rows
// may also see unassigned assets, but never those owned by a different company.
const contextCompanyCTE = directTaskContextCTE + `,
task_companies AS MATERIALIZED (
  SELECT DISTINCT ts.company_id
  FROM task_scope ts
  JOIN context_tasks ctx ON ctx.task_id=ts.task_id
  WHERE ts.kind='company' AND ts.company_id IS NOT NULL AND ts.approved_by_operator=true
)`

const contextCompanyFilter = `(NOT EXISTS (SELECT 1 FROM task_companies)
    OR a.company_id IS NULL OR a.company_id IN (SELECT company_id FROM task_companies))`

// declaredScopeFilter keeps a task_scope row ts in the coverage match only when it is
// declared (source<>'auto') or when it is an auto row under a domain or IP root the same
// task declared: the same or a deeper domain of a declared root_domain/subdomain, or a
// net inside a declared ip/cidr. A declared company, icp or keyword row is not a root
// here. Auto rows come from destination-derived content (insert_assets, intent
// asset_ids), so anything else stays out of the coverage denominator.
//
// The scope CTEs below materialize this decision once per query into
// eligible_scope; it used to be a correlated EXISTS re-run for every asset row,
// scanning task_scope tens of thousands of times per request.
const declaredScopeFilter = `(ts.source <> 'auto' OR EXISTS (
    SELECT 1 FROM declared_roots d
    WHERE d.task_id = ts.task_id AND (
         (d.domain IS NOT NULL AND ts.domain IS NOT NULL
          AND (ts.domain = d.domain OR right(ts.domain, length(d.domain)+1) = '.' || d.domain))
      OR (d.net IS NOT NULL AND ts.net IS NOT NULL AND ts.net <<= d.net)
    )
  ))`

const declaredRootsCTE = `,
declared_roots AS MATERIALIZED (
  SELECT ts.task_id,
         CASE WHEN ts.kind IN ('root_domain','subdomain') AND ts.domain IS NOT NULL THEN ts.domain END AS domain,
         CASE WHEN ts.kind IN ('ip','cidr') AND ts.net IS NOT NULL THEN ts.net END AS net
  FROM task_scope ts
  JOIN context_tasks ctx ON ctx.task_id=ts.task_id
  WHERE ts.source <> 'auto'
)`

// contextScopeCTE resolves the scope rows that count toward coverage for the
// current task and its direct source tasks.
const contextScopeCTE = contextCompanyCTE + declaredRootsCTE + `,
eligible_scope AS MATERIALIZED (
  SELECT ts.task_id, ts.kind, ts.company_id, ts.collection_id, ts.domain, ts.net, ts.value, ts.approved_by_operator
  FROM task_scope ts
  JOIN context_tasks ctx ON ctx.task_id=ts.task_id
  WHERE ` + declaredScopeFilter + `
)`

// taskScopeCTE is the single-task counterpart of contextScopeCTE for the legacy
// per-task readers (TaskCoverage / ListUntestedAssets), which read one task's
// own scope rows and ignore direct source tasks. $1=taskID.
const taskScopeCTE = `
task_companies AS MATERIALIZED (
  SELECT DISTINCT ts.company_id
  FROM task_scope ts
  WHERE ts.task_id=$1 AND ts.kind='company' AND ts.company_id IS NOT NULL AND ts.approved_by_operator=true
),
declared_roots AS MATERIALIZED (
  SELECT ts.task_id,
         CASE WHEN ts.kind IN ('root_domain','subdomain') AND ts.domain IS NOT NULL THEN ts.domain END AS domain,
         CASE WHEN ts.kind IN ('ip','cidr') AND ts.net IS NOT NULL THEN ts.net END AS net
  FROM task_scope ts
  WHERE ts.task_id=$1 AND ts.source <> 'auto'
),
eligible_scope AS MATERIALIZED (
  SELECT ts.task_id, ts.kind, ts.company_id, ts.collection_id, ts.domain, ts.net, ts.value, ts.approved_by_operator
  FROM task_scope ts
  WHERE ts.task_id=$1 AND ` + declaredScopeFilter + `
)`

// scopeArm renders one "asset matches an eligible_scope row" branch. The former
// single OR-joined predicate could only be planned as a BitmapOr per asset row;
// one branch per kind lets each arm use the asset index for its column (domain /
// root_domain / company / ip). It projects the matched scope row's task and
// approval so callers can attribute the match without re-joining task_scope.
func scopeArm(cond string) string {
	return `
  SELECT a.id AS id, a.type AS type,
         COALESCE(a.url, a.domain, a.ip, a.app_name, a.root_domain, '') AS label,
         ts.task_id AS scope_task, ts.approved_by_operator AS scope_approved
  FROM assets a
  JOIN eligible_scope ts ON ` + cond + `
  WHERE ` + contextCompanyFilter
}

// hostIPArm matches an IP stored only in the host field (assets.domain). It runs
// the guarded regex before the inet conversion so ordinary DNS names never reach
// try_inet.
const hostIPArm = `
  SELECT a.id AS id, a.type AS type,
         COALESCE(a.url, a.domain, a.ip, a.app_name, a.root_domain, '') AS label,
         ts.task_id AS scope_task, ts.approved_by_operator AS scope_approved
  FROM assets a
  JOIN eligible_scope ts ON ts.kind IN ('ip','cidr')
       AND a.domain IS DISTINCT FROM a.ip
       AND a.domain ~ '^[[:xdigit:]:./[:space:]]+$'
       AND ts.net >>= try_inet(a.domain)
  WHERE ` + contextCompanyFilter

func scopeArms(withHostIP bool, hostCond string) string {
	arms := []string{
		scopeArm("ts.kind='company' AND a.company_id = ts.company_id"),
		scopeArm("ts.kind='root_domain' AND a.root_domain = ts.domain"),
		scopeArm("ts.kind='subdomain' AND a.domain = ts.domain"),
		scopeArm("ts.kind IN ('ip','cidr') AND ts.net >>= try_inet(a.ip)"),
		scopeArm("ts.kind='collection' AND EXISTS (SELECT 1 FROM asset_collection_members m WHERE m.collection_id = ts.collection_id AND m.asset_id = a.id)"),
		scopeArm("ts.kind='icp' AND (lower(regexp_replace(COALESCE(a.icp,''), '[[:space:]]+', '', 'g')) = ts.value OR lower(regexp_replace(COALESCE(a.app_icp,''), '[[:space:]]+', '', 'g')) = ts.value)"),
	}
	if withHostIP {
		arms = append(arms, scopeArm(hostCond))
	}
	return strings.Join(arms, " UNION ALL ")
}

// contextCoverageCTE builds the coverage target/tested CTEs over the shared
// scope arms. withHostIP additionally admits assets whose IP is stored only in
// the host field (operator graph and assessment snapshot).
func contextCoverageCTE(withHostIP bool) string {
	arms := scopeArms(withHostIP, "ts.kind IN ('ip','cidr') AND a.domain IS DISTINCT FROM a.ip AND a.domain ~ '^[[:xdigit:]:./[:space:]]+$' AND ts.net >>= try_inet(a.domain)")
	return contextScopeCTE + `,
scoped_assets AS (` + arms + `
),
target AS (
  SELECT DISTINCT id, type, label FROM scoped_assets
	UNION
	SELECT a.id, a.type,
	       COALESCE(a.url, a.domain, a.ip, a.app_name, a.root_domain, '') AS label
	FROM assets a
	JOIN exploration_anchors ea ON ea.asset_id=a.id
	JOIN exploration_nodes en ON en.id=ea.node_id AND en.kind='fact'
	JOIN context_tasks ctx ON ctx.exploration_id=en.exploration_id
	WHERE ` + contextCompanyFilter + `
),
tested AS (
  SELECT ea.asset_id, bool_or(ctx.task_id=$1) AS local_fact
  FROM exploration_anchors ea
  JOIN exploration_nodes en ON en.id=ea.node_id AND en.kind='fact'
  JOIN assets a ON a.id=ea.asset_id
  JOIN context_tasks ctx ON ctx.exploration_id=en.exploration_id
  WHERE ` + contextCompanyFilter + `
  GROUP BY ea.asset_id
)`
}

// covTargetCTE is the single-task coverage denominator (no direct sources) used
// by TaskCoverage and ListUntestedAssets. $1=taskID, $2=explorationID.
func covTargetCTE() string {
	return taskScopeCTE + `,
destination AS (
  SELECT DISTINCT id, type, label FROM (` + scopeArms(false, "") + `
  ) scoped
),
tested AS (
  SELECT DISTINCT ea.asset_id
  FROM exploration_anchors ea
  JOIN exploration_nodes en ON en.id = ea.node_id
  WHERE en.exploration_id = $2 AND en.kind = 'fact'
)`
}

// coverageMembershipCTE is the operator assessment's membership set: every
// asset matched by a coverage scope row (including the host-field IP arm) plus
// fact-anchored assets, each tagged with its scope task and approval.
func coverageMembershipCTE() string {
	return contextScopeCTE + `,
membership AS (
  SELECT m.id, m.type, 1 AS scoped,
         CASE WHEN NOT m.scope_approved THEN 0 WHEN m.scope_task=$1 THEN 2 ELSE 1 END AS approval,
         0 AS fact
  FROM (` + scopeArms(true, hostIPArmCond) + `
  ) m
  UNION ALL
  SELECT a.id, a.type, 0, 0,
         CASE WHEN ctx.task_id<>$1 THEN 1 WHEN n.state='confirmed' THEN 3 ELSE 2 END
  FROM context_tasks ctx
  JOIN exploration_nodes n ON n.exploration_id=ctx.exploration_id AND n.kind='fact'
  JOIN exploration_anchors ea ON ea.node_id=n.id
  JOIN assets a ON a.id=ea.asset_id
  WHERE ` + contextCompanyFilter + `
)`
}

const hostIPArmCond = "ts.kind IN ('ip','cidr') AND a.domain IS DISTINCT FROM a.ip AND a.domain ~ '^[[:xdigit:]:./[:space:]]+$' AND ts.net >>= try_inet(a.domain)"

// scopeTargetCTE selects every asset that BELONGS to the current task's (and its
// direct source tasks') operator-approved scope — membership, not literal value:
// a root_domain scope pulls in every subdomain / service / endpoint whose own
// root_domain column equals it; an ip/cidr scope pulls in assets whose ip OR
// IP-literal host falls inside the net. $1 is the task id. Agent/auto rows
// (approved_by_operator=false) are coverage-only and never widen this read path.
// Unlike contextCoverageCTE it carries neither the fact-anchor union nor the
// tested set — it is pure "in declared scope", independent of what has already
// been touched. Used by the agent's list_assets so a query returns the task's
// relevant assets, not the whole shared store.
//
// When the task (or a direct source) is associated with one or more approved
// companies, scope membership is additionally bounded to those companies:
// assets are global and a reused IP:port may still be owned by another company
// from an earlier run, so an ip/cidr/domain rule alone must never surface
// another company's assets in this task's asset library.
var scopeTargetCTE = `
context_tasks AS (
  SELECT t.id AS task_id
  FROM tasks t
  WHERE t.id=$1 AND t.deleted_at IS NULL
  UNION ALL
  SELECT source.id
  FROM task_relations relation
  JOIN tasks source ON source.id=relation.source_task_id AND source.deleted_at IS NULL
  WHERE relation.task_id=$1
),
task_companies AS MATERIALIZED (
  SELECT DISTINCT ts.company_id
  FROM task_scope ts
  JOIN context_tasks ctx ON ctx.task_id=ts.task_id
  WHERE ts.kind='company' AND ts.company_id IS NOT NULL AND ts.approved_by_operator=true
),
eligible_scope AS MATERIALIZED (
  SELECT ts.task_id, ts.kind, ts.company_id, ts.collection_id, ts.domain, ts.net, ts.value, ts.approved_by_operator
  FROM task_scope ts
  JOIN context_tasks ctx ON ctx.task_id=ts.task_id
  WHERE ts.approved_by_operator=true
),
target AS (
  SELECT DISTINCT m.id FROM (` + scopeArms(true, hostIPArmCond) + `
  ) m
)`

// hostScopeCTE exposes every scope row (coverage-only or approved) of the
// current task and its direct sources, for HostsByTaskWithSources which follows
// scope membership regardless of source and without the declared-root rule.
const hostScopeCTE = directTaskContextCTE + `,
task_companies AS MATERIALIZED (
  SELECT DISTINCT ts.company_id
  FROM task_scope ts
  JOIN context_tasks ctx ON ctx.task_id=ts.task_id
  WHERE ts.kind='company' AND ts.company_id IS NOT NULL AND ts.approved_by_operator=true
),
eligible_scope AS MATERIALIZED (
  SELECT ts.task_id, ts.kind, ts.company_id, ts.collection_id, ts.domain, ts.net, ts.value, ts.approved_by_operator
  FROM task_scope ts
  JOIN context_tasks ctx ON ctx.task_id=ts.task_id
)`

// ListTaskScopeWithSources returns the current task's scope followed by the
// scopes of its direct source tasks. TaskScope.TaskID preserves provenance.
func (s *AssetStore) ListTaskScopeWithSources(taskID int64) ([]TaskScope, error) {
	rows, err := s.db.Query(`WITH `+directTaskContextCTE+`
SELECT ts.id, ts.task_id, ts.kind, COALESCE(ts.company_id,0), COALESCE(c.name,''),
       COALESCE(ts.collection_id,0), COALESCE(col.name,''), COALESCE(ts.domain,''),
       COALESCE(ts.net::text,''), COALESCE(ts.value,''), ts.source, COALESCE(ts.reason,''), COALESCE(ts.expanded,false),
       COALESCE(ts.approved_by_operator,false),r.revision IS NOT NULL AND r.decision IS NULL,
       COALESCE(r.decision='reject',false),COALESCE(r.revision::text,''),COALESCE(r.hint,'')
FROM task_scope ts
JOIN context_tasks ctx ON ctx.task_id=ts.task_id
LEFT JOIN sandbox_scope_reviews r ON r.task_id=ts.task_id AND r.scope_id=ts.id
 AND (r.decision IS NULL OR (r.decision='reject' AND r.regranted_at IS NULL))
LEFT JOIN companies c ON c.id=ts.company_id
LEFT JOIN asset_collections col ON col.id=ts.collection_id
ORDER BY CASE WHEN ts.task_id=$1 THEN 0 ELSE 1 END, ts.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskScope{}
	for rows.Next() {
		var scope TaskScope
		var companyID, collectionID int64
		if err := rows.Scan(&scope.ID, &scope.TaskID, &scope.Kind, &companyID, &scope.CompanyName, &collectionID, &scope.CollectionName, &scope.Domain, &scope.Net, &scope.Value, &scope.Source, &scope.Reason, &scope.Expanded, &scope.ApprovedByOperator, &scope.PendingOperatorReview, &scope.ReviewRejected, &scope.ReviewRevision, &scope.ReviewHint); err != nil {
			return nil, err
		}
		if companyID > 0 {
			scope.CompanyID = &companyID
		}
		if collectionID > 0 {
			scope.CollectionID = &collectionID
		}
		out = append(out, scope)
	}
	return out, rows.Err()
}

// TaskCoverageWithSources computes one coverage view over the union of the
// current task and its direct sources: source scopes and fact-anchored assets
// extend the denominator, while fact anchors count as tested. Auto scope rows
// count only under a declared domain or IP root (declaredScopeFilter), and an intent anchor
// alone (insert_assets, asset_ids) no longer adds an asset. No row is copied.
func (s *AssetStore) TaskCoverageWithSources(taskID int64) (*Coverage, error) {
	cov := &Coverage{ByType: []CoverageByType{}}
	if err := s.db.QueryRow(`WITH `+directTaskContextCTE+`
SELECT count(*) FROM task_scope ts JOIN context_tasks ctx ON ctx.task_id=ts.task_id`, taskID).Scan(&cov.ScopeRows); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`WITH `+contextCoverageCTE(false)+`
SELECT target.type, count(*) AS total,
       count(tested.asset_id) AS tested,
       count(*) FILTER (WHERE tested.local_fact)
FROM target LEFT JOIN tested ON tested.asset_id=target.id GROUP BY target.type ORDER BY target.type`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var byType CoverageByType
		var local int
		if err := rows.Scan(&byType.Type, &byType.Total, &byType.Tested, &local); err != nil {
			return nil, err
		}
		cov.ByType = append(cov.ByType, byType)
		cov.Denominator += byType.Total
		cov.Tested += byType.Tested
		cov.LocalFactAssets += local
		cov.InheritedFactAssets += byType.Tested - local
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cov.Denominator > 0 {
		pct := float64(cov.Tested) / float64(cov.Denominator)
		cov.Pct = &pct
	}
	return cov, nil
}

// ListUntestedAssetsWithSources is the direct-source-aware backlog query used
// by inherited tasks. Source fact anchors remove assets from the backlog.
func (s *AssetStore) ListUntestedAssetsWithSources(taskID int64, typ string, limit, offset int) ([]CoverageAsset, int, error) {
	if limit <= 0 {
		limit = 10
	}
	if offset < 0 {
		offset = 0
	}
	typeFilter := ""
	args := []any{taskID}
	if typ != "" {
		typeFilter = " AND target.type = $2"
		args = append(args, typ)
	}
	var total int
	if err := s.db.QueryRow(`WITH `+contextCoverageCTE(false)+`
SELECT count(*) FROM target WHERE target.id NOT IN (SELECT asset_id FROM tested)`+typeFilter, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	pageArgs := append(append([]any{}, args...), limit, offset)
	limitPosition := strconv.Itoa(len(args) + 1)
	offsetPosition := strconv.Itoa(len(args) + 2)
	rows, err := s.db.Query(`WITH `+contextCoverageCTE(false)+`
SELECT target.id, target.type, target.label,
       COALESCE(a.triage_category,''), COALESCE(a.triage_score,0), a.status_code,
       COALESCE(a.page_title,''), COALESCE(array_to_json(a.technologies)::text,'[]'),
       COALESCE(a.url,''), COALESCE(a.domain,''), COALESCE(a.root_domain,''), COALESCE(a.ip,''),
       COALESCE(a.service_name,''), COALESCE(a.service_type,''), COALESCE(a.app_name,''), a.port,
       EXISTS(SELECT 1 FROM asset_drift_events de WHERE de.asset_id=a.id AND de.acknowledged=false) AS has_drift
FROM target
JOIN assets a ON a.id = target.id
WHERE target.id NOT IN (SELECT asset_id FROM tested)`+typeFilter+`
ORDER BY COALESCE(NULLIF(a.triage_score,0), CASE WHEN a.type='endpoint' THEN 72 WHEN a.type='app' THEN 62 WHEN a.type IN ('root_domain','subdomain','ip') THEN 38 ELSE 48 END) DESC,
         (CASE WHEN a.status_code BETWEEN 200 AND 399 THEN 1 ELSE 0 END) DESC,
         target.id DESC
LIMIT $`+limitPosition+` OFFSET $`+offsetPosition, pageArgs...)
	if err != nil {
		return nil, total, err
	}
	defer rows.Close()
	out := []CoverageAsset{}
	for rows.Next() {
		asset, err := scanCoverageAsset(rows)
		if err != nil {
			return nil, total, err
		}
		out = append(out, asset)
	}
	return out, total, rows.Err()
}

// TaskAttackSurfaceSummary computes the 9-category attack surface breakdown and
// returns the top untested high-priority entry points for planner decision-making.
func (s *AssetStore) TaskAttackSurfaceSummary(taskID int64, topLimit int) (map[string]any, error) {
	if s == nil || s.db == nil || taskID <= 0 {
		return nil, nil
	}
	if topLimit <= 0 {
		topLimit = 10
	}
	rows, err := s.db.Query(`WITH `+contextCoverageCTE(false)+`
SELECT target.id, target.type, target.label,
       COALESCE(a.triage_category,''), COALESCE(a.triage_score,0), a.status_code,
       COALESCE(a.page_title,''), COALESCE(array_to_json(a.technologies)::text,'[]'),
       COALESCE(a.url,''), COALESCE(a.domain,''), COALESCE(a.root_domain,''), COALESCE(a.ip,''),
       COALESCE(a.service_name,''), COALESCE(a.service_type,''), COALESCE(a.app_name,''), a.port,
       EXISTS(SELECT 1 FROM asset_drift_events de WHERE de.asset_id=a.id AND de.acknowledged=false) AS has_drift,
       (target.id IN (SELECT asset_id FROM tested)) AS is_tested
FROM target
JOIN assets a ON a.id = target.id
ORDER BY COALESCE(NULLIF(a.triage_score,0), CASE WHEN a.type='endpoint' THEN 72 WHEN a.type='app' THEN 62 WHEN a.type IN ('root_domain','subdomain','ip') THEN 38 ELSE 48 END) DESC,
         target.id DESC
LIMIT 500`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type catAgg struct {
		Total    int `json:"total"`
		Untested int `json:"untested"`
		P0P1     int `json:"p0_p1"`
	}
	byCat := make(map[string]*catAgg, len(OrderedTriageCategories))
	for _, c := range OrderedTriageCategories {
		byCat[c] = &catAgg{}
	}
	var topUntested []CoverageAsset
	for rows.Next() {
		var asset CoverageAsset
		var scNull, portNull sql.NullInt64
		var techsRaw, rawURL, domain, rootDomain, ip, svcName, svcType, appName string
		var isTested bool
		if err := rows.Scan(
			&asset.ID, &asset.Type, &asset.Label,
			&asset.TriageCategory, &asset.TriageScore, &scNull,
			&asset.PageTitle, &techsRaw,
			&rawURL, &domain, &rootDomain, &ip,
			&svcName, &svcType, &appName, &portNull,
			&asset.HasDrift, &isTested,
		); err != nil {
			return nil, err
		}
		if scNull.Valid {
			v := int(scNull.Int64)
			asset.StatusCode = &v
		}
		if techsRaw != "" {
			_ = json.Unmarshal([]byte(techsRaw), &asset.Technologies)
		}
		finalizeCoverageAsset(&asset, rawURL, domain, rootDomain, ip, svcName, svcType, appName, portNull)
		agg := byCat[asset.TriageCategory]
		if agg == nil {
			agg = &catAgg{}
			byCat[asset.TriageCategory] = agg
		}
		agg.Total++
		if !isTested {
			agg.Untested++
			if len(topUntested) < topLimit {
				topUntested = append(topUntested, asset)
			}
		}
		if asset.TriageScore >= 70 {
			agg.P0P1++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	catRows := make([]map[string]any, 0, len(OrderedTriageCategories))
	for _, c := range OrderedTriageCategories {
		agg := byCat[c]
		if agg.Total == 0 {
			continue
		}
		catRows = append(catRows, map[string]any{
			"category": c,
			"total":    agg.Total,
			"untested": agg.Untested,
			"p0_p1":    agg.P0P1,
		})
	}
	return map[string]any{
		"categories":           catRows,
		"top_entry_candidates": topUntested,
	}, nil
}

// HostsByTaskWithSources resolves exact HTTP host candidates from assets that
// are attached to, anchored by, or in scope for the current task or a direct
// source. Traffic remains global and is not copied. This read helper must not be
// used for destructive task cleanup; HostsByTask intentionally retains that
// narrower, task-owned behavior.
func (s *AssetStore) HostsByTaskWithSources(taskID int64) ([]string, error) {
	rows, err := s.db.Query(`WITH `+hostScopeCTE+`,
context_assets AS (
  SELECT DISTINCT a.id
  FROM assets a
  WHERE EXISTS (SELECT 1 FROM context_tasks ctx WHERE ctx.task_id=ANY(a.task_ids))
  UNION
  SELECT ea.asset_id
  FROM exploration_anchors ea
  JOIN exploration_nodes en ON en.id=ea.node_id
  JOIN context_tasks ctx ON ctx.exploration_id=en.exploration_id
  UNION
  SELECT m.id FROM (`+scopeArms(false, "")+`
  ) m
)
SELECT COALESCE(a.domain,''), COALESCE(a.ip,''), COALESCE(a.url,'')
FROM assets a JOIN context_assets ctx ON ctx.id=a.id
WHERE `+contextCompanyFilter, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hosts := map[string]struct{}{}
	add := func(host string) {
		host = strings.TrimSpace(strings.ToLower(host))
		if host != "" {
			hosts[host] = struct{}{}
		}
	}
	for rows.Next() {
		var domain, ip, rawURL string
		if err := rows.Scan(&domain, &ip, &rawURL); err != nil {
			return nil, err
		}
		add(domain)
		add(ip)
		if parsed, err := url.Parse(rawURL); err == nil {
			add(parsed.Hostname())
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(hosts))
	for host := range hosts {
		out = append(out, host)
	}
	sort.Strings(out)
	return out, nil
}
