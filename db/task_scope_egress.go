package db

import (
	"database/sql"
	"strings"
)

// egressExecer is satisfied by *DB, *sql.DB and *sql.Tx.
type egressExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// ScopeEgress is one materialized egress entry an operator approval granted.
type ScopeEgress struct {
	Kind  string // domain|cidr
	Value string
}

// snapshotCompanyEgressSQL freezes the domains and CIDRs a company grant covers
// right now: its operator-approved company_scope domain and IP/CIDR rules. The
// sandbox proxy reads task_scope_egress, so inventory written after this point
// cannot widen an approved task. Assets and agent-written company_scope rows
// (add_company_scope, ScopeSentry sync) are never copied: a worker controls
// both, and the next operator approval would otherwise promote them.
const snapshotCompanyEgressSQL = `
INSERT INTO task_scope_egress(task_id, kind, value, company_id)
SELECT $1, e.kind, e.value, e.company_id
FROM (
    SELECT 'domain' AS kind, lower(trim(cs.domain)) AS value, cs.company_id,cs.created_at AS member_since
    FROM company_scope cs
    JOIN unnest($2::bigint[]) AS ids(id) ON ids.id = cs.company_id
    WHERE cs.kind = 'domain' AND COALESCE(cs.domain, '') <> ''
      AND cs.approved_by_operator = TRUE
    UNION ALL
    SELECT 'cidr', cs.net::text, cs.company_id,cs.created_at
    FROM company_scope cs
    JOIN unnest($2::bigint[]) AS ids(id) ON ids.id = cs.company_id
    WHERE cs.kind IN ('ip', 'cidr') AND cs.net IS NOT NULL
      AND cs.approved_by_operator = TRUE
) e
WHERE e.value <> ''`

// snapshotCompanyEgress records the current inventory of every given company as
// task egress. Call it only from an operator-approval path.
func snapshotCompanyEgress(ex egressExecer, taskID int64, companyIDs []int64) error {
	if taskID <= 0 || len(companyIDs) == 0 {
		return nil
	}
	_, err := ex.Exec(snapshotCompanyEgressSQL+" ON CONFLICT DO NOTHING", taskID, companyIDs)
	return err
}

const snapshotCollectionEgressSQL = `
INSERT INTO task_scope_egress(task_id, kind, value, collection_id)
SELECT $1, e.kind, e.value, e.collection_id
FROM (
    SELECT 'domain' AS kind, lower(trim(a.root_domain)) AS value, m.collection_id,m.added_at AS member_since
    FROM asset_collection_members m
    JOIN unnest($2::bigint[]) AS ids(id) ON ids.id = m.collection_id
    JOIN assets a ON a.id = m.asset_id
    WHERE COALESCE(a.root_domain, '') <> '' AND try_inet(a.root_domain) IS NULL
    UNION ALL
    SELECT 'domain', lower(trim(a.domain)), m.collection_id,m.added_at
    FROM asset_collection_members m
    JOIN unnest($2::bigint[]) AS ids(id) ON ids.id = m.collection_id
    JOIN assets a ON a.id = m.asset_id
    WHERE COALESCE(a.domain, '') <> '' AND try_inet(a.domain) IS NULL
    UNION ALL
    SELECT 'cidr', trim(a.domain), m.collection_id,m.added_at
    FROM asset_collection_members m
    JOIN unnest($2::bigint[]) AS ids(id) ON ids.id = m.collection_id
    JOIN assets a ON a.id = m.asset_id
    WHERE COALESCE(a.domain, '') <> '' AND try_inet(a.domain) IS NOT NULL
    UNION ALL
    SELECT 'cidr', trim(a.ip), m.collection_id,m.added_at
    FROM asset_collection_members m
    JOIN unnest($2::bigint[]) AS ids(id) ON ids.id = m.collection_id
    JOIN assets a ON a.id = m.asset_id
    WHERE COALESCE(a.ip, '') <> '' AND try_inet(a.ip) IS NOT NULL
) e
WHERE e.value <> ''`

// snapshotCollectionEgress freezes the domains and IPs belonging to every given
// asset collection at operator-approval time so later member additions cannot
// silently widen a running task's sandbox egress.
func snapshotCollectionEgress(ex egressExecer, taskID int64, collectionIDs []int64) error {
	if taskID <= 0 || len(collectionIDs) == 0 {
		return nil
	}
	_, err := ex.Exec(snapshotCollectionEgressSQL+" ON CONFLICT DO NOTHING", taskID, collectionIDs)
	return err
}

// CollectionEgressForTask returns the frozen entries one operator-approved
// collection grant gave this task.
func (d *DB) CollectionEgressForTask(taskID, collectionID int64) ([]ScopeEgress, error) {
	rows, err := d.Query(`
SELECT kind, value FROM task_scope_egress
WHERE task_id=$1 AND collection_id=$2
ORDER BY kind, value`, taskID, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScopeEgress
	for rows.Next() {
		var e ScopeEgress
		if err := rows.Scan(&e.Kind, &e.Value); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CompanyEgressForTask returns the frozen entries one operator-approved company
// grant gave this task. A company without entries grants no egress.
func (d *DB) CompanyEgressForTask(taskID, companyID int64) ([]ScopeEgress, error) {
	rows, err := d.Query(`
SELECT kind, value FROM task_scope_egress
WHERE task_id=$1 AND company_id=$2
ORDER BY kind, value`, taskID, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScopeEgress
	for rows.Next() {
		var e ScopeEgress
		if err := rows.Scan(&e.Kind, &e.Value); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// TaskEgressGrants returns the normalized egress entries an operator approved
// for this task: the task's own approved, unexpanded task_scope rows and the
// entries frozen into task_scope_egress by approved company grants (the same
// rows, normalized the same way, that feed the sandbox proxy's allowlist).
// Unapproved rows (agent-written, expanded) grant nothing, and task allow
// interception rules play no role here either: they satisfy neither the
// network nor the gate (TestAllowRuleDoesNotSatisfyGate). The target gate
// consults this set so it cannot demand an approval for a destination whose
// address space the operator already granted.
func (d *DB) TaskEgressGrants(taskID int64) ([]ScopeEgress, error) {
	if taskID <= 0 {
		return nil, nil
	}
	seenDom := map[string]bool{}
	seenCIDR := map[string]bool{}
	var out []ScopeEgress
	add := func(kind, value string) {
		if kind == "domain" {
			value = strings.ToLower(strings.TrimSpace(value))
			value = strings.TrimPrefix(value, "*.")
			value = strings.TrimPrefix(value, ".")
		} else {
			value = strings.TrimSpace(value)
		}
		if value == "" {
			return
		}
		seen := seenCIDR
		if kind == "domain" {
			seen = seenDom
		}
		if !seen[value] {
			seen[value] = true
			out = append(out, ScopeEgress{Kind: kind, Value: value})
		}
	}
	rows, err := d.Query(`SELECT kind, COALESCE(domain,''), COALESCE(net::text,''), COALESCE(value,''), COALESCE(company_id,0), COALESCE(collection_id,0) FROM task_scope WHERE task_id=$1 AND approved_by_operator=true AND COALESCE(expanded,false)=false`, taskID)
	if err != nil {
		return nil, err
	}
	var companyIDs, collectionIDs []int64
	seenComp := map[int64]bool{}
	seenCol := map[int64]bool{}
	for rows.Next() {
		var kind, dom, netStr, val string
		var compID, colID int64
		if rows.Scan(&kind, &dom, &netStr, &val, &compID, &colID) != nil {
			continue
		}
		switch kind {
		case "company":
			if compID > 0 && !seenComp[compID] {
				seenComp[compID] = true
				companyIDs = append(companyIDs, compID)
			}
		case "collection":
			if colID > 0 && !seenCol[colID] {
				seenCol[colID] = true
				collectionIDs = append(collectionIDs, colID)
			}
		case "domain", "root_domain", "subdomain":
			if dom != "" {
				add("domain", dom)
			} else {
				add("domain", val)
			}
		case "cidr", "ip", "ip_range":
			if netStr != "" {
				add("cidr", netStr)
			} else {
				add("cidr", val)
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, cid := range companyIDs {
		entries, err := d.CompanyEgressForTask(taskID, cid)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			add(e.Kind, e.Value)
		}
	}
	for _, colID := range collectionIDs {
		entries, err := d.CollectionEgressForTask(taskID, colID)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			add(e.Kind, e.Value)
		}
	}
	return out, nil
}
