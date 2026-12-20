import type { InterceptBatchDecideResult, InterceptDetail, InterceptPending } from "@/lib/types";

type Request = InterceptPending & { audit?: InterceptDetail["audit"] };
export type Decision = "allowed" | "denied";

export function targetsOf(row: Request) {
  return row.audit?.targets ?? row.targets ?? [];
}

export function requestExpiry(row: Pick<Request, "expires_at" | "audit">) {
  return row.expires_at || row.audit?.expires_at;
}

export function isCurrentRequest(row: Request, detail: InterceptDetail | undefined, now = Date.now()) {
  if (
    !Number.isSafeInteger(row.id) ||
    row.id <= 0 ||
    !detail ||
    row.status !== "pending" ||
    detail.status !== "pending"
  )
    return false;
  const expiry = requestExpiry(detail);
  if (expiry && !(Date.parse(expiry) > now)) return false;
  if (row.review_revision && detail.review_revision !== row.review_revision) return false;
  if (requestExpiry(row) && requestExpiry(row) !== expiry) return false;
  if (
    "audit" in row &&
    (requestExpiry(row) !== expiry ||
      (row.timeout_action ?? row.audit?.timeout_action) !== (detail.timeout_action ?? detail.audit?.timeout_action) ||
      (row.merged_ask ?? row.audit?.merged_ask) !== (detail.merged_ask ?? detail.audit?.merged_ask))
  )
    return false;
  if (
    row.id !== detail.id ||
    row.task_id !== detail.task_id ||
    row.conversation_id !== detail.conversation_id ||
    row.tool_name !== detail.tool_name ||
    row.agent_name !== detail.agent_name ||
    row.reason !== detail.reason ||
    JSON.stringify(row.tool_input) !== JSON.stringify(detail.tool_input)
  )
    return false;
  if (row.decision_source && row.decision_source !== detail.decision_source) return false;
  if (detail.decision_source === "target") {
    const targets = targetsOf(detail);
    if (
      Boolean(detail.task_id) === Boolean(detail.conversation_id) ||
      !targets.length ||
      targets.some(
        (target) =>
          !target.host?.trim() ||
          (target.port != null && (!Number.isInteger(target.port) || target.port < 0 || target.port > 65535)),
      )
    )
      return false;
    // The queue can contain just host/port, but the review returned by the
    // detail endpoint also carries the resolved addresses and pin metadata.
    if ("audit" in row && JSON.stringify(targetsOf(row)) !== JSON.stringify(targets)) return false;
    if (
      row.targets &&
      (row.targets.length !== targets.length ||
        row.targets.some(
          (target, index) => target.host !== targets[index].host || (target.port ?? 0) !== (targets[index].port ?? 0),
        ))
    )
      return false;
  }
  return true;
}

export function requestSummary(row: Request) {
  const target = targetsOf(row)[0];
  if (target) return target.host + (target.port ? `:${target.port}` : ":*");
  const input = row.tool_input ?? {};
  for (const key of ["url", "host", "domain", "path", "command", "name"]) {
    if (typeof input[key] === "string" && input[key]) return input[key];
  }
  return row.decision_source === "target" ? row.reason : JSON.stringify(input);
}

// Limit parallel reads when collecting snapshots for a bulk review or resolving
// an uncertain receipt. A failed read is an unknown state, never an approval.
export async function readApprovals(ids: number[], read: (id: number) => Promise<InterceptDetail>) {
  let cursor = 0;
  const values = new Map<number, InterceptDetail>();
  await Promise.all(
    Array.from({ length: Math.min(ids.length, 4) }, async () => {
      while (cursor < ids.length) {
        const id = ids[cursor++];
        try {
          const detail = await read(id);
          if (detail.id === id) values.set(id, detail);
        } catch {
          // Omit unreadable ids. Callers must check each id before submitting.
        }
      }
    }),
  );
  return values;
}

export type Receipt = {
  id: number;
  outcome: "saved" | "settled" | "pending" | "unknown" | "unsent";
  status?: InterceptPending["status"];
  action?: "allow" | "deny";
  error?: string;
};

// Responses may be lost after the server commits. The unacknowledged chunk
// must be reconciled by id. Only later chunks are known to be unsent.
export async function submitApprovals(
  ids: number[],
  decision: Decision,
  submit: (chunk: number[], decision: Decision) => Promise<InterceptBatchDecideResult>,
  read: (id: number) => Promise<InterceptDetail>,
) {
  const receipts: Receipt[] = [];
  let sandboxNote = false;
  for (let start = 0; start < ids.length; start += 100) {
    const chunk = ids.slice(start, start + 100);
    let result: InterceptBatchDecideResult | undefined;
    try {
      result = await submit(chunk, decision);
      sandboxNote ||= Boolean(result.sandbox_egress_note);
    } catch {
      // Only a read-back can establish what was committed.
    }
    const byId = new Map(result?.results?.map((item) => [item.id, item]));
    const uncertain = chunk.filter((id) => !byId.get(id)?.ok);
    const actual = await readApprovals(uncertain, read);
    for (const id of chunk) {
      const response = byId.get(id);
      const detail = actual.get(id);
      let outcome: Receipt["outcome"];
      if (response?.ok) outcome = "saved";
      else if (!detail) outcome = "unknown";
      else outcome = detail.status === "pending" ? "pending" : "settled";
      receipts.push({
        id,
        outcome,
        status: response?.ok ? decision : detail?.status,
        action: detail?.effective_action ?? detail?.audit?.effective_action,
        error: response?.error,
      });
    }
    if (!result) {
      for (const id of ids.slice(start + chunk.length)) receipts.push({ id, outcome: "unsent" });
      break;
    }
  }
  return { receipts, sandboxNote };
}
