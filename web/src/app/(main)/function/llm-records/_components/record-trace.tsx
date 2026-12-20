import { InfoIcon } from "lucide-react";

import { intlLocale, t } from "@/i18n";

const fieldNames = {
  text: t("the response text"),
  thinking: t("reasoning"),
  raw_request: t("the raw request"),
  raw_response: t("the raw response"),
  error: t("the error message"),
  http_attempts: t("the HTTP attempt history"),
};
const list = new Intl.ListFormat(intlLocale, { style: "long", type: "conjunction" });

function recordedFields(value: unknown, allowed: (keyof typeof fieldNames)[]) {
  if (!Array.isArray(value)) return "";
  // The allowlist bounds the notice and keeps unknown or repeated fields out.
  return list.format(allowed.filter((key) => value.includes(key)).map((key) => fieldNames[key]));
}

// Raw HTTP bodies can contain repeated keys, significant whitespace and
// numbers beyond the precision of JavaScript. The copy action uses this text too.
export function formatRecordRequest(body: string | undefined, raw: boolean): string {
  if (raw || !body) return body ?? "";
  try {
    return JSON.stringify(JSON.parse(body), null, 2);
  } catch {
    return body;
  }
}

// Only the normalized response carries the recorder's diagnostics. Parse it
// once for both views and keep malformed or pre-JSON records readable.
export function parseRecordResponse(body = "") {
  const fallback = { text: body, truncated: "", repaired: "", unconfirmed: false };
  if (!body) return fallback;
  try {
    const value: unknown = JSON.parse(body);
    const record: Record<string, unknown> =
      value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
    return {
      text: JSON.stringify(value, null, 2),
      unconfirmed: record.stream_unconfirmed === true,
      truncated: recordedFields(record.trace_truncated, ["text", "thinking", "raw_response", "http_attempts"]),
      repaired: recordedFields(record.trace_repaired, ["raw_request", "raw_response", "error"]),
    };
  } catch {
    return fallback;
  }
}

type TraceNotice = Pick<ReturnType<typeof parseRecordResponse>, "truncated" | "repaired" | "unconfirmed">;

export function RecordTraceNote({ truncated, repaired, unconfirmed }: TraceNotice) {
  if (!truncated && !repaired && !unconfirmed) return null;
  return (
    <div
      role="note"
      className="flex max-h-36 min-w-0 shrink-0 items-start gap-1.5 overflow-y-auto border-amber-500/30 border-b bg-amber-500/10 px-3 py-1.5 text-amber-800 text-xs leading-4 dark:text-amber-300"
    >
      <InfoIcon aria-hidden className="mt-0.5 size-3.5 shrink-0" />
      <div className="min-w-0 [overflow-wrap:anywhere]">
        {unconfirmed && t("The stream ended without a completion marker. The response may be incomplete.")}
        {unconfirmed && (truncated || repaired) && " "}
        {truncated && t("Only part of {fields} was recorded.", { fields: truncated })}
        {truncated && repaired && " "}
        {repaired && t("Invalid bytes in {fields} were replaced for storage.", { fields: repaired })}
      </div>
    </div>
  );
}
