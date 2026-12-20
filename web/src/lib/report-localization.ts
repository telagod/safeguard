import { isOutputLanguageCode, type ReportLanguageSetting } from "@/lib/output-languages";
import type { ActionReport, Finding } from "@/lib/types";

// The server accepts "follow" for local generation. Consent must target an
// explicit language, since the global setting can change between requests.
export function canLocalizeReport(language: unknown) {
  return isOutputLanguageCode(language) && language !== "en";
}

export function isReportFindingId(id: unknown) {
  return (
    (typeof id === "string" || typeof id === "number") &&
    /^[1-9][0-9]*$/.test(String(id)) &&
    Number.isSafeInteger(Number(id))
  );
}

export function reportScope(finding: Finding) {
  return JSON.stringify([
    finding.finding_id ?? finding.id,
    finding.task_id,
    finding.evidence_version,
    finding.verified_at,
    finding.severity,
  ]);
}

type ReportOptions = {
  audience: ActionReport["audience"];
  language: ReportLanguageSetting;
  localize: boolean;
};

export const initialReportOptions: ReportOptions = {
  audience: "bug_bounty",
  language: "follow",
  localize: false,
};

type Event =
  | { type: "audience"; value: ReportOptions["audience"] }
  | { type: "language"; value: ReportLanguageSetting }
  | { type: "localize"; value: boolean }
  | { type: "consume" };

export function reportOptions(state: ReportOptions, event: Event): ReportOptions {
  switch (event.type) {
    case "audience":
      return { ...state, audience: event.value, localize: false };
    case "language":
      return { ...state, language: event.value, localize: false };
    case "localize":
      return { ...state, localize: event.value === true && canLocalizeReport(state.language) };
    case "consume":
      return { ...state, localize: false };
  }
}
