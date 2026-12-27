import type { Finding } from "@/lib/types";

export type InboxSelection = { key: string; index: number };

// List polling can reorder, remove or replace rows. Keep the current finding by
// identity, then prefer its former position if it no longer matches the filter.
export function inboxIndex(keys: string[], selection: InboxSelection | null) {
  if (!keys.length) return -1;
  if (!selection) return 0;
  const current = keys.indexOf(selection.key);
  return current === -1 ? Math.min(selection.index, keys.length - 1) : current;
}

// Tab can move keyboard focus without selecting a row. Arrow keys should
// move relative to that row, while the preview follows the selected finding.
export function inboxDestination(key: string, selected: number, focusedRow?: number) {
  const from = focusedRow ?? selected;
  if (key === "j" || (key === "ArrowDown" && focusedRow != null)) return from + 1;
  if (key === "k" || (key === "ArrowUp" && focusedRow != null)) return from - 1;
  return null;
}

export function findingEvidenceChanged(
  finding: Pick<Finding, "verification_claim" | "evidence_version" | "verification_evidence_version">,
) {
  return (
    finding.verification_claim === "evidence_changed" ||
    (finding.evidence_version != null &&
      finding.verification_evidence_version != null &&
      finding.evidence_version !== finding.verification_evidence_version)
  );
}

// A quotation match is not an independent verification of the finding.
// A human triage state and an automated result are also separate signals.
export function reviewStep(finding: Finding) {
  if (findingEvidenceChanged(finding)) return "changed";
  if (finding.status === "confirmed" && finding.verification_status === "false_positive") return "conflict";
  if (
    ["resolved", "fixed", "false_positive", "ignored", "duplicate", "risk_accepted", "sealed"].includes(finding.status)
  ) {
    return "closed";
  }
  if (
    finding.verification_status !== "verified" ||
    finding.verification_claim === "quotes_matched" ||
    finding.verification_claim === "quotes_unconfirmed"
  ) {
    if (finding.status === "confirmed") return "confirmed";
    if (!finding.verification_status || finding.verification_status === "not_assessed") return "unassessed";
    return "review";
  }
  return "triage";
}
