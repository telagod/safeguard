import { t } from "@/i18n";
import type { TaskCoverage } from "@/lib/types";

// The ledger and frontier overlap. Only the four asset groups are disjoint.
export function assetBasis(coverage: TaskCoverage) {
  const assets = coverage.assessment?.assets;
  if (!assets) return undefined;
  const counts = [assets.approved_local, assets.approved_source_only, assets.unapproved_only, assets.fact_only];
  if (
    !counts.every((n) => Number.isSafeInteger(n) && n >= 0) ||
    counts.reduce((a, b) => a + b, 0) !== coverage.denominator ||
    ![assets.local_facts_in_approved, assets.without_cell].every(
      (n) => Number.isSafeInteger(n) && n >= 0 && n <= assets.approved_local,
    )
  )
    return undefined;
  return assets;
}

export function evidenceSource(status?: string) {
  switch (status) {
    case "task_linked":
      return t("Citations linked to this task");
    case "missing":
      return t("Missing reference");
    case "unavailable":
      return t("Source unavailable");
    case "text_only":
      return t("Text only");
    case "none":
      return t("No evidence supplied");
    default:
      return t("Unknown");
  }
}

export function coverageGapLabel(kind: string) {
  switch (kind) {
    case "source_missing":
      return evidenceSource("missing");
    case "source_unavailable":
      return evidenceSource("unavailable");
    case "missing_evidence":
      return evidenceSource("none");
    case "missing_reason":
      return t("Missing reason");
    case "needs_follow_up":
      return t("Follow-up required");
    case "unrecorded_risk_class":
      return t("Risk class unexamined");
    case "frontier_limit_reached":
      return t("Frontier limit reached");
    default:
      return kind;
  }
}

export function outcomeLabel(outcome: string) {
  switch (outcome) {
    case "no_issue_found":
    case "reported_clean":
      return t("Reported clean · not independently verified");
    case "reported":
      return t("Reported");
    case "needs_follow_up":
      return t("Follow-up required");
    case "not_applicable":
      return t("Not applicable");
    case "ruled_out":
      return t("Ruled out");
    case "waived":
      return t("Waived");
    case "out_of_scope":
      return t("Out of scope");
    case "untested":
      return t("Untested");
    case "running":
      return t("Running");
    case "verified_clean":
      return t("Legacy clean label");
    case "vulnerable":
      return t("Vulnerable");
    default:
      return outcome;
  }
}
