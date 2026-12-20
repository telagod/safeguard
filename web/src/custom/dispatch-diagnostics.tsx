"use client";

import { intlLocale, t } from "@/i18n";
import type { AutoscalerStatus, TaskRunBudget } from "@/lib/types";

function count(value?: number) {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0
    ? value.toLocaleString(intlLocale)
    : "—";
}

function dispatchReason(reason: string) {
  switch (reason) {
    case "telemetry_missing":
      return t("Waiting for the first host sample.");
    case "telemetry_stale":
      return t("Host sample expired or time is inconsistent.");
    case "telemetry_incomplete":
      return t("Host probes returned incomplete data.");
    case "telemetry_invalid":
      return t("Host measurements are invalid.");
    case "dispatch_settings_unavailable":
      return t("Dispatch limits could not be verified. New work is paused.");
    case "host_critical":
      return t("Host pressure is critical.");
    case "host_recovering":
      return t("Waiting for 15 seconds of healthy host samples.");
    case "host_capacity":
      return t("No host capacity available.");
    default:
      return t("Unknown");
  }
}

function budgetReason(reason?: string) {
  switch (reason) {
    case "history_loading":
      return t("Loading budget history.");
    case "history_unavailable":
      return t("Budget history unavailable. Check database access.");
    case "reservation_unconfirmed":
      return t("Outstanding reservation. Keep the task paused and reconcile usage offline.");
    case "final_settlement_unconfirmed":
      return t("Final settlement unconfirmed. Review the ledger and task closure separately.");
    case "checkpoint_write_unconfirmed":
      return t("Budget write unconfirmed. Check the ledger before resuming.");
    default:
      return t("Budget status unavailable");
  }
}

function ReasonDetails({ reason }: { reason: string }) {
  return (
    <details className="min-w-0 text-muted-foreground">
      <summary className="cursor-pointer py-1 font-medium">{t("Reason code")}</summary>
      <code className="select-all">{reason}</code>
    </details>
  );
}

export function DispatchStatus({ auto, stale = false }: { auto?: AutoscalerStatus; stale?: boolean }) {
  const reason = auto?.dispatch_block_reason;
  const limit = auto?.dispatch_limit;
  const held = auto?.dispatch_held;
  const heldDisplay = count(held);
  const limitDisplay = count(limit);
  const known = heldDisplay !== "—" && limitDisplay !== "—";
  const blocked = !!reason || limit === 0;

  let status = null;
  if (stale) {
    status = <strong>{t("Current dispatch status unknown")}</strong>;
  } else if (blocked) {
    status = (
      <div className="flex min-w-0 flex-1 basis-64 flex-wrap items-start justify-between gap-x-3">
        <div role="status" className="min-w-0 flex-1 basis-56">
          <p className="font-medium">
            {t("New dispatch blocked")} · {dispatchReason(reason ?? "")}
          </p>
          <p className="text-muted-foreground">{t("Previously admitted work can still finish.")}</p>
        </div>
        {reason && <ReasonDetails reason={reason} />}
      </div>
    );
  } else if (!known) {
    status = <span>{t("Current dispatch status unknown")}</span>;
  } else if ((held ?? 0) >= (limit ?? 0)) {
    status = <span>{t("All dispatch slots occupied")}</span>;
  }
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-5 gap-y-2 rounded-lg border p-3 text-xs leading-relaxed [overflow-wrap:anywhere]">
      <dl className="grid w-full min-w-0 max-w-80 grid-cols-2 items-end gap-3">
        <div>
          <dt className="text-muted-foreground">{t("Dispatch slots in use")}</dt>
          <dd className="text-base font-semibold tabular-nums">{heldDisplay}</dd>
        </div>
        <div className="border-l pl-3">
          <dt className="text-muted-foreground">{t("Dispatch limit")}</dt>
          <dd className="text-base font-semibold tabular-nums">{limitDisplay}</dd>
        </div>
      </dl>
      {status}
    </div>
  );
}

function formatCost(micros?: number) {
  return typeof micros === "number" && Number.isSafeInteger(micros) && micros >= 0
    ? (micros / 1_000_000).toLocaleString(intlLocale, { minimumFractionDigits: 2, maximumFractionDigits: 6 })
    : "—";
}

function BudgetRow({
  label,
  tokens,
  turns,
  cost,
}: {
  label: string;
  tokens?: number;
  turns?: number;
  cost?: number | null;
}) {
  return (
    <tr className="border-t align-top">
      <th className="py-1 pr-2 text-left font-normal text-muted-foreground" scope="row">
        {label}
      </th>
      <td className="py-1 pl-2 text-right tabular-nums">{count(tokens)}</td>
      <td className="py-1 pl-2 text-right tabular-nums">{count(turns)}</td>
      {cost !== null && <td className="py-1 pl-2 text-right tabular-nums">{formatCost(cost)}</td>}
    </tr>
  );
}

export function BudgetDiagnostics({ budget, stale = false }: { budget?: TaskRunBudget; stale?: boolean }) {
  if (!budget) return <p className="mt-1 text-muted-foreground text-xs">{t("No budget snapshot")}</p>;
  const reason = budget.blocked_reason;
  const blocked = !!reason || budget.unavailable === true;
  const showHistory =
    (budget.unavailable === false && !reason) ||
    reason === "reservation_unconfirmed" ||
    reason === "final_settlement_unconfirmed" ||
    reason === "checkpoint_write_unconfirmed";
  const current = !stale && !blocked && budget.unavailable === false;
  const excess = budget.estimate_exceeded_runs > 0;
  const over =
    budget.over_budget_tokens > 0 || budget.over_budget_turns > 0 || (budget.over_budget_cost_micros ?? 0) > 0;
  const priced = budget.cost_tracked === true;
  const cost = (amount?: number) => (priced ? (amount ?? 0) : null);
  return (
    <div className="mt-2 min-w-0 space-y-1 text-xs leading-relaxed [overflow-wrap:anywhere]">
      {blocked && (
        <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-3 rounded-md bg-amber-500/10 px-2 py-1.5">
          <div className="min-w-0 flex-1 basis-56">
            <strong className="font-medium">
              {stale ? t("Budget status unavailable") : t("Budget admission blocked")}
            </strong>
            <p>{budgetReason(reason)}</p>
          </div>
          {reason && <ReasonDetails reason={reason} />}
        </div>
      )}
      {showHistory ? (
        <details className="min-w-0 space-y-2">
          <summary className="cursor-pointer py-1">
            <span className="font-medium">{t("Run budget")}</span> · {t("In flight")} {count(budget.in_flight)}
            {current && over && <strong className="ml-2 text-destructive">{t("Over budget")}</strong>}
            {excess && (
              <span className="ml-2">
                {t("Runs over estimate")} · {count(budget.estimate_exceeded_runs)}
              </span>
            )}
          </summary>
          {!current && <p>{t("Last recorded counters. Available balance unconfirmed.")}</p>}
          <table className="w-full table-fixed text-xs">
            <caption className="sr-only">{t("Run budget")}</caption>
            <thead>
              <tr>
                <th scope="col" className={priced ? "w-1/3 text-left font-medium" : "w-[42%] text-left font-medium"}>
                  {t("Usage")}
                </th>
                <th scope="col" className="text-right font-medium">
                  {t("Tokens")}
                </th>
                <th scope="col" className="text-right font-medium">
                  {t("Turns")}
                </th>
                {priced && (
                  <th scope="col" className="text-right font-medium">
                    {t("Cost")}
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              <BudgetRow
                label={t("Spent")}
                tokens={budget.spent_tokens}
                turns={budget.spent_turns}
                cost={cost(budget.spent_cost_micros)}
              />
              <BudgetRow
                label={t("Reserved")}
                tokens={budget.reserved_tokens}
                turns={budget.reserved_turns}
                cost={cost(budget.reserved_cost_micros)}
              />
              {current && (
                <>
                  <BudgetRow
                    label={t("Available")}
                    tokens={budget.available_tokens}
                    turns={budget.available_turns}
                    cost={priced ? budget.available_cost_micros : null}
                  />
                  <BudgetRow
                    label={t("Wrap-up remaining")}
                    tokens={budget.wrapup_tokens}
                    turns={budget.wrapup_turns}
                    cost={cost(budget.wrapup_cost_micros)}
                  />
                </>
              )}
              <BudgetRow
                label={t("Above estimates")}
                tokens={budget.estimate_excess_tokens}
                turns={budget.estimate_excess_turns}
                cost={cost(budget.estimate_excess_cost_micros)}
              />
              {current && (
                <BudgetRow
                  label={t("Over budget")}
                  tokens={budget.over_budget_tokens}
                  turns={budget.over_budget_turns}
                  cost={cost(budget.over_budget_cost_micros)}
                />
              )}
            </tbody>
          </table>
          <p>
            {t("Runs over estimate")} · {count(budget.estimate_exceeded_runs)}
          </p>
          <p className="text-muted-foreground">
            {t("Estimate excess sums individual overruns. Over budget compares known spending with the task limit.")}
          </p>
        </details>
      ) : (
        !blocked && <p>{t("Budget status unavailable")}</p>
      )}
    </div>
  );
}
