import { t } from "@/i18n";
import type { HistoricalScopeReview, TaskScopeRow } from "@/lib/types";

export function historicalReviewHint(hint?: string) {
  switch (hint) {
    case "legacy_unverified":
      return t("Prior approval unverified");
    case "legacy_derived":
      return t("Derived from earlier work");
    case "legacy_public":
      return t("Previously auto-approved for public access");
    case "legacy_model":
      return t("Previously approved by a model");
    case "legacy_archive":
      return t("Restored from an older archive");
    default:
      return t("Unknown");
  }
}

export function groupScope(row: TaskScopeRow) {
  return row.kind === "company" || row.kind === "collection";
}

export function scopeTargetValue(row: TaskScopeRow) {
  switch (row.kind) {
    case "company":
      return row.company_id && Number.isSafeInteger(row.company_id) && row.company_id > 0 ? String(row.company_id) : "";
    case "collection":
      return row.collection_id && Number.isSafeInteger(row.collection_id) && row.collection_id > 0
        ? String(row.collection_id)
        : "";
    case "root_domain":
    case "subdomain":
      return row.domain ?? row.value ?? "";
    case "ip":
    case "cidr":
      return row.net ?? row.value ?? "";
    default:
      return "";
  }
}

export function scopeTargetLabel(row: TaskScopeRow) {
  const target = scopeTargetValue(row);
  if (row.kind === "company") return [t("Company"), "#" + target, row.company_name].filter(Boolean).join(" ");
  if (row.kind === "collection") return [t("Collection"), "#" + target, row.collection_name].filter(Boolean).join(" ");
  let kind: string;
  if (row.kind === "root_domain") kind = t("Root domain");
  else if (row.kind === "subdomain") kind = t("Subdomain");
  else kind = row.kind.toUpperCase();
  return [kind, target].join(" · ");
}

export function sameReview(taskID: string, row: TaskScopeRow, live?: TaskScopeRow) {
  return (
    !!live &&
    String(row.task_id) === taskID &&
    live.task_id === row.task_id &&
    Number.isSafeInteger(row.task_id) &&
    row.id === live.id &&
    Number.isSafeInteger(row.id) &&
    row.id > 0 &&
    row.kind === live.kind &&
    row.approved_by_operator === false &&
    live.approved_by_operator === false &&
    row.expanded === true &&
    live.expanded === true &&
    row.pending_operator_review === live.pending_operator_review &&
    row.review_rejected === live.review_rejected &&
    row.review_hint === live.review_hint &&
    typeof row.review_revision === "string" &&
    /^[1-9][0-9]*$/.test(row.review_revision) &&
    row.review_revision === live.review_revision &&
    scopeTargetValue(row).trim() !== "" &&
    scopeTargetValue(row) === scopeTargetValue(live)
  );
}

export function detailMatchesReview(row: TaskScopeRow, detail: HistoricalScopeReview) {
  const { original, frozen } = detail;
  if (
    !original ||
    !Array.isArray(frozen) ||
    row.pending_operator_review !== true ||
    row.review_rejected ||
    !row.review_hint ||
    row.review_hint !== detail.review_hint ||
    detail.review_revision !== row.review_revision ||
    original.task_id !== row.task_id ||
    original.id !== row.id ||
    original.kind !== row.kind ||
    !scopeTargetValue(row) ||
    scopeTargetValue(row) !== scopeTargetValue(original)
  )
    return false;
  if (!groupScope(row)) return frozen.length === 0;
  return frozen.every(
    (item) =>
      !!item &&
      item.task_id === row.task_id &&
      (row.kind === "company" ? item.company_id === row.company_id : item.collection_id === row.collection_id) &&
      (item.kind === "domain" || item.kind === "cidr") &&
      typeof item.value === "string" &&
      !!item.value.trim() &&
      typeof item.created_at === "string" &&
      !!item.created_at,
  );
}

export function scopeReasonBytes(value: string) {
  return new TextEncoder().encode(value.trim()).length;
}
