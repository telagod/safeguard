"use client";

import { useMemo, useState } from "react";

import { ShieldAlertIcon } from "lucide-react";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { snapshotLabel } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api, PendingRevocationError } from "@/lib/api";
import { matchesScopeSelection, pendingScopeApprovals, type ScopeApproval } from "@/lib/scope-approval";

import type { TaskScopeState } from "./scope-review-dialog";

export function ScopeApprovalBanner({ state }: { state: TaskScopeState }) {
  const { taskId, scope, historical, select } = state;
  const [review, setReview] = useState<ScopeApproval[]>([]);
  const [busy, setBusy] = useState(false);
  const [results, setResults] = useState<string[]>([]);
  const pending = useMemo(() => pendingScopeApprovals(scope.value?.scope ?? [], taskId), [scope.value, taskId]);
  const changed = !!scope.error || !matchesScopeSelection(review, pending);

  async function approve() {
    if (busy || changed || !review.length) return;
    setBusy(true);
    let saved = 0;
    const receipts: string[] = [];
    try {
      const latest = await api.taskScope(taskId, AbortSignal.timeout(15000));
      if (!matchesScopeSelection(review, pendingScopeApprovals(latest.scope ?? [], taskId))) {
        setResults([t("Request changed. Review it again.")]);
        return;
      }
      for (const item of review) {
        try {
          await api.addTaskScope(taskId, item.kind, item.value);
          receipts.push(item.label + " · " + t("Decision saved"));
          saved++;
        } catch (e) {
          receipts.push(item.label + " · " + (e instanceof PendingRevocationError ? e.message : t("Receipt unknown")));
          for (const rest of review.slice(saved + 1)) receipts.push(rest.label + " · " + t("Not sent"));
          break;
        }
      }
      if (saved > 0) receipts.push(t("Saved scope · active version unconfirmed"));
      setResults(receipts);
    } catch {
      setResults([t("Unavailable") + " · " + t("Not sent")]);
    } finally {
      setReview([]);
      await scope.refresh(true);
      setBusy(false);
    }
  }

  if (!scope.error && !historical.length && !pending.length && !results.length && !review.length && scope.value)
    return null;

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs">
      <ShieldAlertIcon className="size-4 shrink-0" />
      <strong>
        {t("Task scope")} · {t("Task #{id}", { id: taskId })}
      </strong>
      <span role="status">{snapshotLabel(scope)}</span>
      {scope.error && (
        <Button size="xs" variant="outline" disabled={scope.refreshing} onClick={() => void scope.refresh()}>
          {t("Retry")}
        </Button>
      )}
      {historical.length > 0 && (
        <Button
          size="sm"
          className="h-auto whitespace-normal py-1.5"
          disabled={busy || !!scope.error}
          onClick={() => select("list")}
        >
          {t("Review historical access")} ({historical.length})
        </Button>
      )}
      {pending.length > 0 && (
        <Button size="sm" variant="outline" disabled={busy || !!scope.error} onClick={() => setReview(pending)}>
          {t("Review scope ({count})", { count: pending.length })}
        </Button>
      )}
      {results.length > 0 && (
        <>
          <ul role="status" className="max-h-20 min-w-0 overflow-auto [overflow-wrap:anywhere]">
            {results.map((receipt) => (
              <li key={receipt}>{receipt}</li>
            ))}
          </ul>
          <Button size="xs" variant="ghost" onClick={() => setResults([])}>
            {t("Close")}
          </Button>
        </>
      )}
      <AlertDialog
        open={!!review.length}
        onOpenChange={(open) => {
          if (!open && !busy) setReview([]);
        }}
      >
        <AlertDialogContent className="max-h-[88dvh] overflow-y-auto">
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Add scope to task #{id}", { id: taskId })}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("Approval grants network access to the selected scope. Company grants use current members.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {changed && <p role="alert">{t("Request changed. Review it again.")}</p>}
          <ul className="space-y-2 text-sm">
            {review.map((item) => (
              <li key={item.key} className="flex items-center gap-2 rounded-lg border p-2">
                <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                  <strong>
                    {item.kind} · {item.label}
                  </strong>
                  {item.label !== item.value && <code> · {item.value}</code>}
                  {(item.kind === "root_domain" || item.kind === "subdomain") && (
                    <p className="text-muted-foreground text-xs">{t("Includes this domain and its subdomains.")}</p>
                  )}
                  <div>
                    {item.inherited ? t("Source #{id}", { id: item.sourceTaskId }) : t("Task #{id}", { id: taskId })} →{" "}
                    {t("Task #{id}", { id: taskId })}
                  </div>
                </div>
                {review.length > 1 && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    onClick={() => setReview(review.filter((row) => row.key !== item.key))}
                  >
                    {t("Remove")}
                  </Button>
                )}
              </li>
            ))}
          </ul>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={busy || changed}
              onClick={(event) => {
                event.preventDefault();
                void approve();
              }}
            >
              {t("Approve {count} request(s)?", { count: review.length })}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
