"use client";

import { useId, useMemo, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { ApiError, api, PendingRevocationError } from "@/lib/api";
import {
  detailMatchesReview,
  groupScope,
  historicalReviewHint,
  sameReview,
  scopeReasonBytes,
  scopeTargetLabel,
  scopeTargetValue,
} from "@/lib/scope-review";
import type { HistoricalScopeReview, TaskScopeRow } from "@/lib/types";

import { ReviewPages } from "./review-pages";

export function useTaskScope(taskId: string) {
  const scope = useSnapshot(
    taskId,
    async (signal) => {
      const result = await api.taskScope(taskId, signal);
      if (!Array.isArray(result.scope)) throw new Error(t("Unavailable"));
      return result;
    },
    15_000,
  );
  const historical = useMemo(
    () =>
      scope.value?.scope.filter((row) => String(row.task_id) === taskId && row.pending_operator_review === true) ?? [],
    [taskId, scope.value],
  );
  const [selected, setSelected] = useState<TaskScopeRow | "list">();
  const opener = useRef<HTMLElement | null>(null);
  const select = (next?: TaskScopeRow | "list") => {
    if (!selected && next && document.activeElement instanceof HTMLElement) opener.current = document.activeElement;
    setSelected(next);
  };
  const [busy, setBusy] = useState(false);
  return { taskId, scope, historical, selected, select, busy, setBusy, opener };
}
export type TaskScopeState = ReturnType<typeof useTaskScope>;

export function ScopeReviewDialog({ state }: { state: TaskScopeState }) {
  const { taskId, scope, historical, selected, select, busy } = state;
  if (!selected) return null;
  const fresh = selected !== "list" && selected.review_rejected;
  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next && !busy) select(undefined);
      }}
    >
      <DialogContent
        showCloseButton={!busy}
        onCloseAutoFocus={(event) => {
          if (state.opener.current?.isConnected) {
            event.preventDefault();
            state.opener.current.focus();
          }
        }}
        className="max-h-[90dvh] min-w-0 overflow-y-auto [overflow-wrap:anywhere] sm:max-w-xl"
      >
        <DialogHeader>
          <DialogTitle className="pr-6">
            {fresh ? t("New grant after rejection") : t("Review historical access")}
          </DialogTitle>
          <DialogDescription>
            {t("Task #{id}", { id: taskId })} · {snapshotLabel(scope)}
          </DialogDescription>
        </DialogHeader>
        {selected === "list" ? (
          <>
            {scope.error && <p role="alert">{t("Unavailable")}</p>}
            {!scope.error && !historical.length && <p role="status">{t("Request changed. Review it again.")}</p>}
            <ReviewPages
              items={historical}
              render={(row) => (
                <li key={row.id}>
                  <button
                    type="button"
                    disabled={!!scope.error}
                    className="block w-full rounded-md p-3 text-left hover:bg-muted focus-visible:outline-2"
                    onClick={() => select(row)}
                  >
                    <span className="block font-medium text-sm">
                      #{row.id} · {scopeTargetLabel(row)}
                    </span>
                    <span className="text-muted-foreground">{historicalReviewHint(row.review_hint)}</span>
                  </button>
                </li>
              )}
            />
          </>
        ) : (
          <ScopeDecision key={selected.id + "-" + selected.review_revision} row={selected} state={state} />
        )}
        <div className="flex flex-wrap justify-end gap-2">
          {selected !== "list" && !fresh && historical.length > 0 && (
            <Button size="sm" variant="outline" disabled={busy} onClick={() => select("list")}>
              {t("Review historical access")}
            </Button>
          )}
          <Button size="sm" variant="outline" disabled={busy} onClick={() => select(undefined)}>
            {t("Close")}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function HistoricalScopeSummary({ row, detail }: { row: TaskScopeRow; detail: HistoricalScopeReview }) {
  const original = detail.original;
  function sourceLabel() {
    if (original.source === "manual") {
      return t("Manual");
    }
    if (original.source === "auto") {
      return t("Auto");
    }
    if (original.source === "agent") {
      return t("Agent");
    }
    return t("Unknown");
  }
  const source = sourceLabel();
  return (
    <div className="min-w-0 space-y-2 text-sm">
      <p className="text-xs text-muted-foreground">
        {t("Original record")} · {source} · {original.created_at ?? "—"}
      </p>
      {original.reason?.trim() && (
        <p className="whitespace-pre-wrap rounded-md bg-muted p-2 text-xs">{original.reason}</p>
      )}
      {groupScope(row) ? (
        <>
          <p className="text-xs leading-relaxed">
            {t("Only unchanged frozen members can be restored. New members stay excluded.")}
          </p>
          {detail.frozen.some((member) => member.kind === "domain") && (
            <p className="text-muted-foreground text-xs">{t("Domain grants include their subdomains.")}</p>
          )}
          <p className="font-medium text-xs">
            {t("Frozen members")} · {detail.frozen.length}
          </p>
          {detail.frozen.length > 0 && (
            <ReviewPages
              items={detail.frozen}
              render={(item) => (
                <li
                  key={item.kind + ":" + item.value}
                  className="flex flex-wrap items-baseline justify-between gap-x-2 p-2"
                >
                  <code>
                    {item.kind} · {item.value}
                  </code>
                  <span className="text-muted-foreground">{item.created_at}</span>
                </li>
              )}
            />
          )}
        </>
      ) : null}
    </div>
  );
}

function ScopeDecision({ row, state }: { row: TaskScopeRow; state: TaskScopeState }) {
  const { taskId, scope, busy, setBusy } = state;
  const fresh = row.review_rejected === true && row.pending_operator_review !== true;
  const [reason, setReason] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [outcome, setOutcome] = useState("");
  const [invalid, setInvalid] = useState(false);
  const [empty, setEmpty] = useState(false);
  const guard = useRef(false);
  const live = scope.value?.scope.find((item) => item.id === row.id && String(item.task_id) === taskId);
  const current = !scope.error && sameReview(taskId, row, live);
  const detail = useSnapshot(
    taskId + ":" + row.id + ":" + row.review_revision,
    async (signal) => {
      if (fresh || !current) return null;
      const result = await api.taskScopeReview(taskId, row.id, signal);
      if (!detailMatchesReview(row, result)) throw new Error(t("Request changed. Review it again."));
      return result;
    },
    0,
  );
  const noMembers = empty || (!fresh && groupScope(row) && detail.value?.frozen.length === 0);
  const ready = current && !invalid && !outcome && (fresh || (!!detail.value && !detail.error));
  const bytes = scopeReasonBytes(reason);
  const target = scopeTargetValue(row);
  const confirmId = useId();
  const reasonId = useId();
  const disabled = !ready || busy || bytes < 1 || bytes > 2000 || (fresh && confirmation.trim() !== target);

  async function decide(decision: "approve" | "reject") {
    if (
      disabled ||
      guard.current ||
      !row.review_revision ||
      (decision === "approve" && noMembers) ||
      (fresh && decision !== "approve")
    )
      return;
    guard.current = true;
    setBusy(true);
    try {
      if (fresh) {
        const granted = await api.grantAfterScopeRejection(taskId, row.kind, target, row.review_revision, reason);
        if (
          !granted?.approved_by_operator ||
          granted.expanded ||
          granted.id !== row.id ||
          granted.task_id !== row.task_id ||
          granted.kind !== row.kind ||
          scopeTargetValue(granted) !== target
        )
          throw new Error();
      } else {
        const result = await api.decideTaskScopeReview(taskId, row.id, row.review_revision, decision, reason);
        if (result?.ok !== true) throw new Error();
      }
      setOutcome(
        decision === "reject" ? t("Historical access rejected.") : t("Saved scope · active version unconfirmed"),
      );
    } catch (error) {
      if (error instanceof PendingRevocationError) setOutcome(error.message);
      else if (error instanceof ApiError && (error.status === 412 || error.status === 428 || error.status === 404))
        setInvalid(true);
      else if (error instanceof ApiError && error.status === 409 && !fresh && groupScope(row) && decision === "approve")
        setEmpty(true);
      else setOutcome(t("Receipt unknown"));
    } finally {
      await scope.refresh(true);
      guard.current = false;
      setBusy(false);
    }
  }

  function renderReview() {
    if (outcome) {
      return <p role="status">{outcome}</p>;
    }
    if (!current || invalid) {
      return <p role="alert">{t("Request changed. Review it again.")}</p>;
    }
    if (!fresh && !detail.value) {
      return (
        <div className="flex flex-wrap items-center gap-2">
          <p role={detail.error ? "alert" : "status"}>{detail.error?.message || snapshotLabel(detail)}</p>
          {detail.error && (
            <Button size="xs" variant="outline" disabled={detail.refreshing} onClick={() => void detail.refresh()}>
              {t("Retry")}
            </Button>
          )}
        </div>
      );
    }
    return (
      <>
        {detail.value && <HistoricalScopeSummary row={row} detail={detail.value} />}
        {noMembers && (
          <p role="alert" className="text-destructive">
            {t("No unchanged frozen members remain. Only rejection is available.")}
          </p>
        )}
        {fresh && (
          <>
            <p className="rounded-md border border-amber-500/40 p-2 text-xs">
              {groupScope(row)
                ? t(
                    "This new grant takes a snapshot of current members. It can include addresses outside the rejected grant.",
                  )
                : t("This creates a new grant for the previously rejected target.")}
            </p>
            <label htmlFor={confirmId} className="block space-y-1 text-xs">
              <span>{t("Type {target} to confirm", { target })}</span>
              <Input
                id={confirmId}
                value={confirmation}
                disabled={busy}
                onChange={(e) => setConfirmation(e.target.value)}
              />
            </label>
          </>
        )}
        <label htmlFor={reasonId} className="block space-y-1 text-xs">
          <span>
            {t("Enter a reason of 1–2,000 bytes.")} ·{" "}
            <span className={bytes > 2000 ? "text-destructive" : ""}>{bytes} / 2,000</span>
          </span>
          <Textarea
            id={reasonId}
            disabled={busy}
            required
            aria-invalid={bytes > 2000}
            value={reason}
            onChange={(e) => setReason(e.target.value)}
          />
        </label>
        <div className="flex flex-wrap gap-2">
          {!fresh && (
            <Button size="sm" variant="outline" disabled={disabled} onClick={() => void decide("reject")}>
              {t("Reject")}
            </Button>
          )}
          <Button
            size="sm"
            className="h-auto whitespace-normal py-2"
            disabled={disabled || noMembers}
            onClick={() => void decide("approve")}
          >
            {fresh ? t("Confirm new grant") : t("Approve reviewed access")}
          </Button>
        </div>
      </>
    );
  }

  return (
    <div className="min-w-0 space-y-3 text-sm">
      <div className="min-w-0 space-y-1 rounded-md border p-3">
        <p className="font-medium">
          #{row.id} · {scopeTargetLabel(row)}
        </p>
        <p className="text-muted-foreground text-xs">
          {historicalReviewHint(row.review_hint)} · {t("Revision")} {row.review_revision ?? "—"}
        </p>
        {row.kind === "root_domain" || row.kind === "subdomain" ? (
          <p className="text-xs">{t("Includes this domain and its subdomains.")}</p>
        ) : null}
      </div>
      {renderReview()}
    </div>
  );
}
