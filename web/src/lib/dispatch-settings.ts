import type { Settings } from "./types";

export type DispatchSection = "tasks" | "workers";
export const dispatchKeys = [
  "task_concurrency_enabled",
  "task_concurrency_limit",
  "workers",
  "worker_scale_mode",
  "worker_auto_min",
  "worker_auto_max",
  "worker_auto_cpu_high",
  "worker_auto_mem_high",
] as const;
export type DispatchSnapshot = Required<Pick<Settings, (typeof dispatchKeys)[number] | "dispatch_revision">>;
export type DispatchDraft = {
  revision: string;
  enabled: boolean;
  limit: string;
  workers: string;
  mode: "auto" | "fixed";
  min: string;
  max: string;
  cpu: string;
  memory: string;
};
export const maxTaskConcurrency = 2147483647;

export type DispatchKey = (typeof dispatchKeys)[number];
export type DispatchValues = Pick<DispatchSnapshot, DispatchKey>;
export type DispatchRepair = {
  repair_revision: string;
  fields: { [K in DispatchKey]: DispatchValues[K] | null };
  invalid: DispatchKey[];
};
export type RepairDraft = Partial<Record<DispatchKey, string>>;
export const dispatchRanges = {
  task_concurrency_limit: [1, maxTaskConcurrency],
  workers: [1, 128],
  worker_auto_min: [1, 128],
  worker_auto_max: [1, 128],
  worker_auto_cpu_high: [40, 98],
  worker_auto_mem_high: [40, 98],
} as const;

function validField(key: DispatchKey, value: unknown): boolean {
  if (key === "task_concurrency_enabled") return typeof value === "boolean";
  if (key === "worker_scale_mode") return value === "auto" || value === "fixed";
  const [low, high] = dispatchRanges[key];
  return inRange(value, low, high);
}

function inRange(value: unknown, low: number, high: number): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= low && value <= high;
}

function validPair(min: unknown, max: unknown) {
  return typeof min !== "number" || typeof max !== "number" || min <= max;
}

export function isDispatchRevision(value: unknown): value is string {
  return typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
}

export function isDispatchSnapshot(value: Partial<Settings> | null | undefined): value is DispatchSnapshot {
  if (!value) return false;
  return (
    isDispatchRevision(value.dispatch_revision) &&
    dispatchKeys.every((key) => validField(key, value[key])) &&
    validPair(value.worker_auto_min, value.worker_auto_max)
  );
}

// The repair API never returns raw invalid settings. It must identify exactly
// the same fields as missing in both representations. Do not guess defaults.
export function isDispatchRepair(raw: unknown): raw is DispatchRepair {
  if (!raw || typeof raw !== "object") return false;
  const { repair_revision: revision, fields, invalid } = raw as Partial<DispatchRepair>;
  if (
    !isDispatchRevision(revision) ||
    !fields ||
    typeof fields !== "object" ||
    Object.keys(fields).length !== dispatchKeys.length ||
    !Array.isArray(invalid) ||
    !invalid.length ||
    invalid.length > dispatchKeys.length ||
    new Set(invalid).size !== invalid.length ||
    !invalid.every((key) => dispatchKeys.includes(key))
  )
    return false;
  return (
    dispatchKeys.every(
      (key) =>
        Object.hasOwn(fields, key) && (invalid.includes(key) ? fields[key] === null : validField(key, fields[key])),
    ) && validPair(fields.worker_auto_min, fields.worker_auto_max)
  );
}

function parseRepairValue(key: DispatchKey, text: string) {
  if (key === "task_concurrency_enabled") {
    if (text === "true") return true;
    if (text === "false") return false;
    return undefined;
  }
  if (key === "worker_scale_mode") return text;
  return /^\d+$/.test(text) ? Number(text) : undefined;
}

export function dispatchRepairCandidate(review: DispatchRepair, draft: RepairDraft) {
  const values: Record<string, unknown> = {};
  const invalid = new Set<DispatchKey>();
  for (const key of dispatchKeys) {
    const original = review.fields[key];
    if (original !== null) {
      values[key] = original;
      continue;
    }
    const value = parseRepairValue(key, draft[key] ?? "");
    if (!validField(key, value)) invalid.add(key);
    else values[key] = value;
  }
  if (!validPair(values.worker_auto_min, values.worker_auto_max)) {
    if (review.fields.worker_auto_min === null) invalid.add("worker_auto_min");
    if (review.fields.worker_auto_max === null) invalid.add("worker_auto_max");
  }
  return { invalid, values: invalid.size ? undefined : (values as DispatchValues) };
}

export function dispatchRepairMatches(values: DispatchValues, response: Partial<Settings>) {
  return isDispatchSnapshot(response) && dispatchKeys.every((key) => response[key] === values[key]);
}

export function dispatchDraft(v: DispatchSnapshot): DispatchDraft {
  return {
    revision: v.dispatch_revision,
    enabled: v.task_concurrency_enabled,
    limit: String(v.task_concurrency_limit),
    workers: String(v.workers),
    mode: v.worker_scale_mode,
    min: String(v.worker_auto_min),
    max: String(v.worker_auto_max),
    cpu: String(v.worker_auto_cpu_high),
    memory: String(v.worker_auto_mem_high),
  };
}

export function dispatchFieldValidity(d: DispatchDraft) {
  const valid = (v: string, min: number, max: number) => /^\d+$/.test(v) && inRange(Number(v), min, max);
  return {
    limit: valid(d.limit, 1, maxTaskConcurrency),
    workers: valid(d.workers, 1, 128),
    min: valid(d.min, 1, 128),
    max: valid(d.max, 1, 128) && Number(d.max) >= Number(d.min),
    cpu: valid(d.cpu, 40, 98),
    memory: valid(d.memory, 40, 98),
  };
}

// A hidden input must never change a limit. Disabling the cap preserves
// the last stored value even if the draft numeric field was empty.
export function dispatchPatch(
  section: DispatchSection,
  d: DispatchDraft,
  saved: DispatchSnapshot,
): Partial<DispatchSnapshot> | undefined {
  if (d.revision !== saved.dispatch_revision) return;
  const valid = dispatchFieldValidity(d);
  let patch: Partial<DispatchSnapshot>;
  if (section === "tasks") {
    if (d.enabled && !valid.limit) return;
    patch = d.enabled
      ? { task_concurrency_enabled: true, task_concurrency_limit: Number(d.limit) }
      : { task_concurrency_enabled: false };
  } else if (d.mode === "fixed") {
    if (!valid.workers) return;
    patch = { worker_scale_mode: "fixed", workers: Number(d.workers) };
  } else {
    if (d.mode !== "auto" || !valid.min || !valid.max || !valid.cpu || !valid.memory) return;
    patch = {
      worker_scale_mode: "auto",
      worker_auto_min: Number(d.min),
      worker_auto_max: Number(d.max),
      worker_auto_cpu_high: Number(d.cpu),
      worker_auto_mem_high: Number(d.memory),
    };
  }
  if (!dispatchKeys.some((key) => key in patch && patch[key] !== saved[key])) return;
  return { ...patch, dispatch_revision: d.revision };
}

// The generic PUT also returns unrelated settings. Verify only the reviewed
// group and never adopt a fresh version for an old draft after a conflict.
export function dispatchReceiptMatches(
  prior: DispatchSnapshot,
  patch: Partial<DispatchSnapshot>,
  response: Partial<Settings>,
) {
  const expected = { ...prior, ...patch };
  return (
    patch.dispatch_revision === prior.dispatch_revision &&
    isDispatchSnapshot(response) &&
    response.dispatch_revision !== prior.dispatch_revision &&
    dispatchKeys.every((key) => response[key] === expected[key])
  );
}
