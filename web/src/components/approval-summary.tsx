"use client";

import { t } from "@/i18n";
import { type Receipt, requestExpiry, requestSummary, targetsOf } from "@/lib/approval-state";
import { formatShortDateTime } from "@/lib/format";
import type { InterceptDetail, InterceptPending, InterceptPreview } from "@/lib/types";

type Request = InterceptPending & { audit?: InterceptDetail["audit"] };
type Metadata = InterceptPreview & Pick<Request, "audit">;

export function approvalOrigin(row: Metadata) {
  if (row.task_id) return t("Task #{id}", { id: row.task_id });
  if (row.conversation_id) return t("Conversation #{id}", { id: row.conversation_id });
  return t("Unknown source");
}

export function approvedAction(row: Request) {
  const action = row.effective_action || row.audit?.effective_action;
  if (action === "allow" || (!action && row.status === "allowed")) return t("Allow");
  if (action === "deny" || (!action && row.status === "denied")) return t("Deny");
  return t("Unknown");
}

export function approvalLifetime(row: Metadata) {
  if (row.decision_source !== "target") return t("This request only");
  if (Boolean(row.task_id) === Boolean(row.conversation_id)) return t("Unknown source");
  return row.conversation_id ? t("This conversation · until revoked") : t("This task · until revoked");
}

function approvalTiming(row: Metadata) {
  const expiry = requestExpiry(row);
  if ((row.timeout_enabled ?? row.audit?.timeout_enabled) === false && !expiry) {
    return {
      deadline:
        row.decision_source === "target" ? t("May stay pending after the call stops waiting.") : t("No rule timeout"),
    };
  }
  const policy = row.timeout_action || row.audit?.timeout_action;
  const deadline =
    expiry && Number.isFinite(Date.parse(expiry))
      ? t("Due {time}", { time: formatShortDateTime(expiry) })
      : t("Deadline unknown");
  function policyLabel() {
    if (policy === "allow") return t("Auto-allow");
    if (policy === "deny") return t("Auto-deny");
    return t("Timeout policy unknown");
  }
  return { deadline, policy: policyLabel() };
}

export function approvalDeadline(row: Metadata) {
  const { deadline, policy } = approvalTiming(row);
  return [deadline, policy].filter(Boolean).join(" · ");
}

export function ApprovalPreview({ row }: { row: InterceptPreview }) {
  return (
    <span className="flex min-w-0 flex-col gap-1 text-xs leading-5">
      <strong className="truncate font-medium">
        #{row.id} · {approvalOrigin(row)} · {row.agent_name || t("Agent")} · {row.tool_name}
      </strong>
      <span className="text-muted-foreground [overflow-wrap:anywhere]">
        {approvalLifetime(row)} · {approvalDeadline(row)}
      </span>
    </span>
  );
}

export function ApprovalSummary({ row, compact = false }: { row: Request; compact?: boolean }) {
  const targets = targetsOf(row);
  const { deadline, policy } = approvalTiming(row);
  function resolvedAddresses(target: (typeof targets)[number]) {
    if (target.resolved_ips?.length) return t("Resolved addresses") + " · " + target.resolved_ips.join(", ");
    if (row.status === "pending" && target.kind === "domain") {
      return t("The address will be resolved and bound after approval.");
    }
    return t("Addresses unavailable");
  }
  return (
    <span className="flex min-w-0 flex-col gap-1 whitespace-normal text-xs leading-5 [overflow-wrap:anywhere]">
      <strong className="font-medium">
        #{row.id} · {approvalOrigin(row)} · {row.agent_name || t("Agent")} · {row.tool_name}
      </strong>
      {(row.status === "pending" || (!compact && row.decision_source === "target")) && (
        <span className="flex min-w-0 flex-wrap items-center gap-x-2">
          <span>{approvalLifetime(row)}</span>
          <span className="inline-flex max-w-full flex-wrap items-center gap-x-2">
            <span>{deadline}</span>
            {policy && <strong className="font-medium">{policy}</strong>}
          </span>
        </span>
      )}
      {targets.length ? (
        targets.map((target) => (
          <span key={target.host + ":" + target.port} className="flex min-w-0 flex-col">
            <code>
              {target.host} · {target.port || t("All ports")}
            </code>
            {!compact && (
              <>
                {target.redirect_from && <span>{t("Redirected from {origin}", { origin: target.redirect_from })}</span>}
                {target.pinned_ips?.length ? (
                  <span>
                    {t("Previous addresses")} · {target.pinned_ips.join(", ")}
                  </span>
                ) : null}
                <span>{resolvedAddresses(target)}</span>
                {target.name_only_effective && (
                  <span>{t("The proxy chooses the address. Only the name is bound.")}</span>
                )}
              </>
            )}
          </span>
        ))
      ) : (
        <code className={compact && row.decision_source !== "target" ? "line-clamp-3" : "whitespace-pre-wrap"}>
          {requestSummary(row)}
        </code>
      )}
      {!compact && row.decision_source === "target" && (
        <span className="font-medium">
          {t("This destination may be shared by other calls in the same scope.")}
          {(row.merged_ask || row.audit?.merged_ask) && " " + t("Also decides this tool request.")}
        </span>
      )}
    </span>
  );
}

export function approvalMessage(allowed: boolean, sandboxNote: boolean) {
  if (!allowed) return t("Denial saved");
  return sandboxNote
    ? t("Approval saved. Check task egress separately. Execution is unconfirmed.")
    : t("Approval saved. Execution is unconfirmed.");
}

export function receiptLabel(receipt: Receipt) {
  const labels = {
    saved: t("Decision saved"),
    settled: t("Already decided"),
    pending: t("Pending approval"),
    unknown: t("Receipt unknown"),
    unsent: t("Not sent"),
  };
  const status = receipt.status;
  function actionLabel() {
    if (receipt.action === "allow" || status === "allowed") return t("Allowed");
    if (receipt.action === "deny" || status === "denied") return t("Denied");
    return null;
  }
  return [labels[receipt.outcome], status === "timeout" ? t("Timed out") : null, actionLabel(), receipt.error]
    .filter(Boolean)
    .join(" · ");
}

export function DecisionSession({ session }: { session?: string }) {
  if (!session?.trim()) return null;
  return (
    <>
      <dt className="text-muted-foreground">{t("Login session")}</dt>
      <dd className="min-w-0 space-y-1 [overflow-wrap:anywhere]">
        <code>{session}</code>
        <p className="text-muted-foreground">
          {t("The session ID distinguishes logins. It cannot identify the person who made this decision.")}
        </p>
      </dd>
    </>
  );
}
