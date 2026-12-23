"use client";

import * as React from "react";

import { DownloadIcon, ListChecksIcon, RefreshCwIcon, RotateCcwIcon, Undo2Icon } from "lucide-react";
import { toast } from "sonner";

import { OperationStatusBadge, useOperationWatcher } from "@/components/batch/operation-ui";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Spinner } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Operation } from "@/lib/types";
import { cn } from "@/lib/utils";

export default function OperationsPage() {
  const [ops, setOps] = React.useState<Operation[]>([]);
  const [selectedId, setSelectedId] = React.useState<number | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [busy, setBusy] = React.useState(false);
  const opsRef = React.useRef<Operation[]>([]);
  opsRef.current = ops;

  const load = React.useCallback(async () => {
    try {
      const list = await api.operations({ limit: 100 });
      setOps(list);
      setSelectedId((current) => current ?? list[0]?.id ?? null);
    } catch (e) {
      toast.error(t("Could not load operations: {error}", { error: (e as Error).message }));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
    const timer = setInterval(() => {
      if (opsRef.current.some((o) => o.status === "queued" || o.status === "running")) void load();
    }, 2500);
    return () => clearInterval(timer);
  }, [load]);

  const { op, items } = useOperationWatcher(selectedId, () => void load());

  async function retryFailed() {
    if (!selectedId || busy) return;
    setBusy(true);
    try {
      const r = await api.retryOperation(selectedId);
      toast.success(t("Retrying {count} failed items", { count: r.retried }));
      await load();
    } catch (e) {
      toast.error(t("Retry failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  }

  async function undo() {
    if (!selectedId || busy) return;
    setBusy(true);
    try {
      const r = await api.undoOperation(selectedId);
      toast.success(t("Undid {count} changes", { count: r.undone }));
      await load();
    } catch (e) {
      toast.error(t("Undo failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  }

  async function cancel() {
    if (!selectedId || busy) return;
    setBusy(true);
    try {
      await api.cancelOperation(selectedId);
      toast.success(t("Cancelling operation"));
      await load();
    } catch (e) {
      toast.error(t("Cancel failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div data-viewport-lock="true" className="flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-hidden">
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <h1 className="flex items-center gap-2 font-semibold text-lg tracking-tight">
            <ListChecksIcon className="size-4 text-muted-foreground" /> {t("Operations")}
          </h1>
          <p className="text-muted-foreground text-xs">
            {t("Durable receipts for every batch action. Retry failures, undo reversible changes, or export results.")}
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={() => void load()}>
          <RefreshCwIcon /> {t("Refresh")}
        </Button>
      </div>

      <div className="grid min-h-0 flex-1 grid-cols-1 gap-3 overflow-hidden lg:grid-cols-[20rem_minmax(0,1fr)]">
        <Card className="min-h-0 gap-0 overflow-hidden py-0">
          <CardContent className="min-h-0 flex-1 p-0">
            <ScrollArea className="h-full">
              <div className="space-y-1 p-2">
                {loading && ops.length === 0 && (
                  <div className="flex items-center gap-2 p-3 text-muted-foreground text-sm">
                    <Spinner /> {t("Loading…")}
                  </div>
                )}
                {!loading && ops.length === 0 && (
                  <p className="p-3 text-muted-foreground text-sm">{t("No operations yet.")}</p>
                )}
                {ops.map((o) => (
                  <button
                    key={o.id}
                    type="button"
                    onClick={() => setSelectedId(o.id)}
                    className={cn(
                      "cv-row-sm flex w-full min-w-0 flex-col gap-1 rounded-md border px-2.5 py-2 text-left text-xs transition-colors hover:bg-muted/60",
                      selectedId === o.id && "border-primary/50 bg-primary/5",
                    )}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate font-medium">
                        #{o.id} · {o.entity}.{o.action}
                      </span>
                      <OperationStatusBadge status={o.status} />
                    </div>
                    <div className="flex items-center justify-between gap-2 text-muted-foreground">
                      <span className="tabular-nums">
                        {o.done}/{o.total} · {o.succeeded}✓ {o.failed}✗
                      </span>
                      <span>{new Date(o.created_at).toLocaleString()}</span>
                    </div>
                  </button>
                ))}
              </div>
            </ScrollArea>
          </CardContent>
        </Card>

        <Card className="min-h-0 gap-0 py-0">
          <CardContent className="flex min-h-0 flex-col p-0">
            {!selectedId && (
              <p className="p-4 text-muted-foreground text-sm">{t("Select an operation to see its receipt.")}</p>
            )}
            {selectedId && (
              <>
                <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2">
                  {op && <OperationStatusBadge status={op.status} />}
                  {op && (
                    <span className="text-muted-foreground text-xs tabular-nums">
                      {t("{done}/{total} processed · {succeeded} succeeded · {failed} failed · {skipped} skipped", {
                        done: op.done,
                        total: op.total,
                        succeeded: op.succeeded,
                        failed: op.failed,
                        skipped: op.skipped,
                      })}
                    </span>
                  )}
                  <div className="ml-auto flex flex-wrap items-center gap-1.5">
                    {op && op.failed > 0 && op.status !== "running" && op.status !== "queued" && (
                      <Button size="xs" variant="outline" onClick={() => void retryFailed()} disabled={busy}>
                        <RotateCcwIcon /> {t("Retry failed")}
                      </Button>
                    )}
                    {op?.undoable && !op.undone_at && (op.status === "completed" || op.status === "partial") && (
                      <Button size="xs" variant="outline" onClick={() => void undo()} disabled={busy}>
                        <Undo2Icon /> {t("Undo")}
                      </Button>
                    )}
                    {op && (op.status === "running" || op.status === "queued") && (
                      <Button size="xs" variant="outline" onClick={() => void cancel()} disabled={busy}>
                        {t("Cancel")}
                      </Button>
                    )}
                    <Button
                      size="xs"
                      variant="outline"
                      onClick={() => {
                        void api
                          .downloadOperation(selectedId)
                          .catch((e) => toast.error(t("Download failed: {error}", { error: (e as Error).message })));
                      }}
                    >
                      <DownloadIcon /> {t("CSV")}
                    </Button>
                  </div>
                </div>
                {op && op.total > 0 && (
                  <div className="px-3 pt-2">
                    <Progress value={Math.min(100, (op.done / op.total) * 100)} className="h-1.5" />
                  </div>
                )}
                {op?.error && <p className="px-3 pt-2 text-destructive text-xs">{op.error}</p>}
                {op && (
                  <div className="flex flex-wrap gap-1.5 px-3 pt-2 text-[11px] text-muted-foreground">
                    <Badge variant="outline" className="font-mono text-[10px]">
                      {op.entity}.{op.action}
                    </Badge>
                    <span>{t("Actor: {actor}", { actor: op.actor || "—" })}</span>
                    <span>{new Date(op.created_at).toLocaleString()}</span>
                    {op.undo_deadline && !op.undone_at && (
                      <span>{t("Undo until {time}", { time: new Date(op.undo_deadline).toLocaleString() })}</span>
                    )}
                  </div>
                )}
                <ScrollArea className="min-h-0 flex-1">
                  <div className="divide-y px-1 py-1">
                    {items.length === 0 && (
                      <p className="p-3 text-muted-foreground text-xs">{t("No item receipts yet.")}</p>
                    )}
                    {items.map((it) => (
                      <div key={it.id} className="flex min-w-0 items-start gap-2 px-2 py-1.5 text-xs">
                        <span className="w-16 shrink-0 font-mono text-muted-foreground">#{it.entity_id}</span>
                        <span className="min-w-0 flex-1 truncate" title={it.entity_label}>
                          {it.entity_label}
                        </span>
                        <Badge
                          variant="outline"
                          className={cn(
                            "shrink-0 text-[10px]",
                            it.status === "succeeded"
                              ? "border-emerald-500/40 text-emerald-700 dark:text-emerald-300"
                              : it.status === "failed"
                                ? "border-destructive/40 text-destructive"
                                : "text-muted-foreground",
                          )}
                        >
                          {it.status}
                        </Badge>
                        {it.error && (
                          <span className="max-w-[45%] shrink-0 truncate text-destructive" title={it.error}>
                            {it.error}
                          </span>
                        )}
                      </div>
                    ))}
                  </div>
                </ScrollArea>
              </>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
