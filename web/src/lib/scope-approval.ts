// Unapproved task scope rows: the worker's egress stays closed until an operator
// promotes each one through POST /api/tasks/{id}/scope.
import type { TaskScopeRow } from "@/lib/types";

export type ScopeApproval = {
  key: string;
  kind: TaskScopeRow["kind"];
  value: string;
  label: string;
  inherited: boolean;
  sourceTaskId: number;
  rowId: number;
};

// Only kinds the worker's egress allowlist reads (company, domain, ip/cidr) return a
// destination; approving an icp or keyword row would hide the banner without opening egress.
export function scopeApprovalTarget(row: TaskScopeRow): { kind: TaskScopeRow["kind"]; value: string } | null {
  // Historical grants have their own versioned, single-row decision.
  if (hasReview(row)) return null;
  return ordinaryTarget(row);
}

function hasReview(row: TaskScopeRow) {
  return [row.pending_operator_review, row.review_rejected, row.review_revision, row.review_hint].some(Boolean);
}

function ordinaryTarget(row: TaskScopeRow) {
  switch (row.kind) {
    case "company":
      return (row.company_id ?? 0) > 0 ? { kind: row.kind, value: String(row.company_id) } : null;
    case "root_domain":
    case "subdomain":
      return row.domain ? { kind: row.kind, value: row.domain } : null;
    case "ip":
    case "cidr":
      return row.net ? { kind: row.kind, value: row.net } : null;
    default:
      // icp and keyword rows never open egress, so approving them would only hide the banner.
      return null;
  }
}

function normalizeDomain(value: string): string {
  return value
    .trim()
    .toLowerCase()
    .replace(/^\*\./, "")
    .replace(/^\.+|\.+$/g, "");
}

function isDomainKind(kind: TaskScopeRow["kind"]): boolean {
  return kind === "root_domain" || kind === "subdomain";
}

function isDomainCovered(domain: string, approvedDomains: Set<string>): boolean {
  let rem = normalizeDomain(domain);
  while (rem) {
    if (approvedDomains.has(rem)) return true;
    const dot = rem.indexOf(".");
    if (dot < 0 || dot + 1 >= rem.length) break;
    rem = rem.slice(dot + 1);
  }
  return false;
}

// Postgres cidr::text returns single IPs as "<ip>/32" or "<ipv6>/128", which can
// leave sibling "ip" and "cidr" rows for the exact same host address.
function canonicalHostIP(kind: TaskScopeRow["kind"], value: string): string | null {
  if (kind !== "ip" && kind !== "cidr") return null;
  let v = value.trim().toLowerCase();
  if (v.startsWith("[") && v.endsWith("]")) v = v.slice(1, -1);
  if (v.includes(":")) {
    if (v.endsWith("/128")) v = v.slice(0, -4);
    if (v.includes("/")) return null;
    return `hostip:${v}`;
  }
  if (v.endsWith("/32")) v = v.slice(0, -3);
  if (v.includes("/")) return null;
  return `hostip:${v}`;
}

// Egress is granted only by an approved, unexpanded row of THIS task (db/task_scope_egress.go);
// an approved row inherited from a source task grants nothing, so it must not mask a pending
// own row. A key approved here still clears identical inherited rows from the list.
export function pendingScopeApprovals(rows: TaskScopeRow[], taskId: string): ScopeApproval[] {
  const ownTaskID = Number(taskId);
  // Do not offer a versionless inherited duplicate or sibling single-host
  // CIDR for a historical row in this task.
  const reserved = new Set<string>();
  const approvedKeys = new Set<string>();
  const approvedDomains = new Set<string>();
  const approvedHostIPs = new Set<string>();
  for (const row of rows) {
    if (row.task_id !== ownTaskID) continue;
    if (hasReview(row)) {
      const historic = ordinaryTarget(row);
      if (historic)
        reserved.add(
          isDomainKind(historic.kind)
            ? `domain:${normalizeDomain(historic.value)}`
            : (canonicalHostIP(historic.kind, historic.value) ?? `${historic.kind}:${historic.value}`),
        );
      continue;
    }
    if (row.approved_by_operator !== true || row.expanded === true) continue;
    const target = scopeApprovalTarget(row);
    if (!target) continue;
    if (isDomainKind(target.kind)) {
      const norm = normalizeDomain(target.value);
      if (norm) approvedDomains.add(norm);
    } else {
      approvedKeys.add(`${target.kind}:${target.value}`);
      const hostIP = canonicalHostIP(target.kind, target.value);
      if (hostIP) approvedHostIPs.add(hostIP);
    }
  }
  const seen = new Set<string>();
  const pending: ScopeApproval[] = [];
  for (const row of rows) {
    if (row.approved_by_operator === true || row.source === "auto") continue;
    const target = scopeApprovalTarget(row);
    if (!target) continue;
    let key: string;
    let dedupKey: string;
    if (isDomainKind(target.kind)) {
      if (isDomainCovered(target.value, approvedDomains)) continue;
      key = `domain:${normalizeDomain(target.value)}`;
      dedupKey = key;
    } else {
      key = `${target.kind}:${target.value}`;
      const hostIP = canonicalHostIP(target.kind, target.value);
      if (approvedKeys.has(key) || (hostIP && approvedHostIPs.has(hostIP))) continue;
      dedupKey = hostIP ?? key;
    }
    if (seen.has(dedupKey) || reserved.has(dedupKey)) continue;
    seen.add(dedupKey);
    pending.push({
      key,
      kind: target.kind,
      value: target.value,
      label: [row.domain, row.net, row.value, row.company_name].find(Boolean) ?? target.value,
      inherited: row.task_id !== ownTaskID,
      sourceTaskId: row.task_id,
      rowId: row.id,
    });
  }
  return pending;
}

// Compare the exact selection on submit, including the source row and the
// displayed label. Replacing a row with the same address requires review.
export function matchesScopeSelection(reviewed: ScopeApproval[], pending: ScopeApproval[]) {
  if (!reviewed.length) return true;
  const byKey = new Map(pending.map((row) => [row.key, row]));
  return reviewed.every((item) => {
    const row = byKey.get(item.key);
    return (
      row?.rowId === item.rowId &&
      row.sourceTaskId === item.sourceTaskId &&
      row.kind === item.kind &&
      row.value === item.value &&
      row.label === item.label
    );
  });
}
