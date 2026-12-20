import type { ScheduledJobRun } from "@/lib/types";

export function scheduleComparison(run: ScheduledJobRun) {
  if (run.status !== "completed" || run.comparison_status !== "compared") return undefined;
  return {
    added: run.new_findings,
    persisting: run.persisting_findings,
    missing: run.no_longer_observed,
    fixed: run.resolved_findings,
  };
}

export function parseInterval(minutes: string) {
  if (typeof minutes !== "string" || !/^\d+$/.test(minutes)) return undefined;
  const value = Number(minutes);
  return Number.isSafeInteger(value) && value > 0 && value <= 525600 ? value : undefined;
}

// Go serializes schedule revisions as RFC3339Nano. Date.parse also accepts
// partial dates and rolls impossible days into the following month. Check the
// calendar before using its instant, and retain fractions below a millisecond
// for ordering a throttle that falls within the same clock tick.
function scheduleInstant(value?: string) {
  if (typeof value !== "string") return;
  const parts =
    /^(\d{4}-\d{2}-\d{2})T((?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d)(?:\.(\d{1,9}))?(Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$/.exec(
      value,
    );
  if (!parts) return;
  const [, date, time, fraction = "", zone] = parts;
  const day = Date.parse(`${date}T00:00:00Z`);
  if (!Number.isFinite(day) || new Date(day).toISOString().slice(0, 10) !== date) return;
  const digits = fraction.padEnd(9, "0");
  const ms = Date.parse(`${date}T${time}.${digits.slice(0, 3)}${zone}`);
  if (!Number.isFinite(ms)) return;
  return { ms, remainder: Number(digits.slice(3)) };
}

export function validScheduleRevision(value: string) {
  return !!scheduleInstant(value);
}

// The database owns the phase. Do arithmetic on elapsed minutes, then let the
// view localize each instant separately across daylight saving transitions.
export function scheduledWindow(next?: string, minutes?: number, throttle?: string) {
  if (!minutes || !parseInterval(String(minutes))) return undefined;
  const start = scheduleInstant(next);
  const after = throttle == null ? start : scheduleInstant(throttle);
  if (!start || !after) return undefined;
  const slots = [0, 1, 2].map((n) => new Date(start.ms + minutes * 60_000 * n).toISOString());
  const later = after.ms > start.ms || (after.ms === start.ms && after.remainder > start.remainder);
  return { slots, earliest: later ? throttle : undefined };
}

export function scheduleControls(job: Pick<import("@/lib/types").ScheduledJob, "last_status" | "enabled">) {
  const blocked = ["invalid_interval", "scope_lost", "unsupported_policy"].includes(job.last_status);
  const active = ["claimed", "launched", "running"].includes(job.last_status);
  return { canRun: !blocked && !active, canDelete: !active, canToggle: job.enabled || !blocked };
}
