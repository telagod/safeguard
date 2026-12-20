import type { Finding } from "@/lib/types";

export type TaskFindingFilter = "all" | "pending" | "severe";

export function taskFindingLists(findings: Finding[], taskId: string, direction: "asc" | "desc") {
  const all = findings
    .filter((finding) => finding.task_id === taskId || finding.inherited)
    .sort((a, b) => {
      const compared = Date.parse(a.ts) - Date.parse(b.ts);
      if (compared) return direction === "asc" ? compared : -compared;
      return b.id.localeCompare(a.id, undefined, { numeric: true });
    });
  return {
    all,
    pending: all.filter((finding) => finding.status === "pending"),
    severe: all.filter((finding) => finding.severity === "critical" || finding.severity === "high"),
  };
}

export function canUpdateTaskFinding(finding: Finding, taskId: string) {
  return Boolean(finding.finding_id && !finding.inherited && finding.task_id === taskId);
}

export function taskFindingHref(finding: Finding, taskId: string) {
  if (!finding.finding_id) return undefined;
  const params = new URLSearchParams({ id: finding.finding_id });
  if (finding.inherited) params.set("context_task", taskId);
  params.set("from_task", taskId);
  return `/function/findings/detail?${params}`;
}
