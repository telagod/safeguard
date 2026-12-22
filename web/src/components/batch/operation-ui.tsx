"use client";

import * as React from "react";

import {
  AlertTriangleIcon,
  CheckCircle2Icon,
  ClockIcon,
  DownloadIcon,
  Loader2Icon,
  RotateCcwIcon,
  Undo2Icon,
  XCircleIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Progress } from "@/components/ui/progress";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Spinner } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Operation, OperationItem, OperationPreview, OperationRequest } from "@/lib/types";
import { cn } from "@/lib/utils";

export function operationStatusLabel(status: string): string {
  switch (status) {
    case "queued":
      return t("Queued");
    case "running":
      return t("Running");
    case "completed":
      return t("Completed");
    case "partial":
      return t("Partially completed");
    case "failed":
      return t("Failed");
    case "cancelled":
      return t("Cancelled");
    case "undone":
      return t("Undone");
    default:
      return status;
  }
}

export function OperationStatusBadge({ status }: { status: string }) {
  const tone =
    status === "completed"
      ? "border-emerald-500/40 text-emerald-700 dark:text-emerald-300"
      : status === "partial"
        ? "border-amber-500/40 text-amber-700 dark:text-amber-300"
        : status === "failed"
          ? "border-destructive/40 text-destructive"
          : status === "undone" || status === "cancelled"
            ? "border-muted-foreground/30 text-muted-foreground"
            : "border-primary/40 text-primary";
  return (
    <Badge variant="outline" className={cn("gap-1 font-medium text-[10px]", tone)}>
      {status === "running" || status === "queued" ? (
        <Loader2Icon className="size-3 animate-spin" />
      ) : status === "completed" ? (
        <CheckCircle2Icon className="size-3" />
      ) : status === "failed" ? (
        <XCircleIcon className="size-3" />
      ) : (
        <ClockIcon className="size-3" />
      )}
      {operationStatusLabel(status)}
    </Badge>
  );
}

export function riskLabel(risk: string): string {
  switch (risk) {
    case "high":
      return t("High risk");
    case "medium":
      return t("Medium risk");
    default:
      return t("Low risk");
  }
}

function RiskBadge({ risk }: { risk: string }) {
  return (
    <Badge
      variant="outline"
      className={cn(
        "text-[10px]",
        risk === "high"
          ? "border-destructive/50 text-destructive"
          : risk === "medium"
            ? "border-amber-500/50 text-amber-700 dark:text-amber-300"
            : "border-emerald-500/40 text-emerald-700 dark:text-emerald-300",
      )}
    >
      {risk === "high" && <AlertTriangleIcon className="size-3" />}
      {riskLabel(risk)}
    </Badge>
  );
}

function formatValue(value: unknown): string {
  if (value === null || value === undefined) return "—";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

export function BatchPreviewDialog({
  open,
  onOpenChange,
  request,
  title,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  request: OperationRequest | null;
  title?: string;
  onCreated?: (op: Operation) => void;
}) {
  const [preview, setPreview] = React.useState<OperationPreview | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState("");
  const [submitting, setSubmitting] = React.useState(false);

  React.useEffect(() => {
    if (!open || !request) return;
    let live = true;
    setPreview(null);
    setError("");
    setLoading(true);
    api
      .operationPreview(request)
      .then((p) => {
        if (live) setPreview(p);
      })
      .catch((e) => {
        if (live) setError((e as Error).message);
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, [open, request]);

  async function confirm() {
    if (!request || submitting) return;
    setSubmitting(true);
    try {
      const key =
        typeof crypto !== "undefined" && "randomUUID" in crypto
          ? crypto.randomUUID()
          : `${Date.now()}-${Math.random().toString(36).slice(2)}`;
      const op = await api.createOperation({ ...request, idempotency_key: key });
      toast.success(t("Operation #{id} queued", { id: op.id }));
      onCreated?.(op);
      onOpenChange(false);
    } catch (e) {
      toast.error(t("Operation failed: {error}", { error: (e as Error).message }));
    } finally {
      setSubmitting(false);
    }
  }

  const impactEntries = preview ? Object.entries(preview.impact ?? {}) : [];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[88vh] w-[min(42rem,calc(100vw-1.5rem))] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex flex-wrap items-center gap-2">
            {title ?? preview?.label ?? t("Batch operation")}
            {preview && <RiskBadge risk={preview.risk} />}
            {preview?.reversible && (
              <Badge variant="secondary" className="text-[10px]">
                {t("Reversible")}
              </Badge>
            )}
          </DialogTitle>
          <DialogDescription>
            {t("Review the impact before running this operation. Nothing changes until you confirm.")}
          </DialogDescription>
        </DialogHeader>

        {loading && (
          <div className="flex items-center gap-2 py-6 text-muted-foreground text-sm">
            <Spinner /> {t("Calculating impact…")}
          </div>
        )}
        {error && <p className="rounded-md border border-destructive/40 px-3 py-2 text-destructive text-sm">{error}</p>}
        {preview && (
          <div className="space-y-3 text-sm">
            <div className="grid grid-cols-3 gap-px overflow-hidden rounded-lg border bg-border">
              <div className="bg-card px-3 py-2">
                <div className="text-muted-foreground text-xs">{t("Matched")}</div>
                <div className="font-semibold text-lg tabular-nums">{preview.matched}</div>
              </div>
              <div className="bg-card px-3 py-2">
                <div className="text-muted-foreground text-xs">{t("Eligible")}</div>
                <div className="font-semibold text-lg tabular-nums">{preview.eligible}</div>
              </div>
              <div className="bg-card px-3 py-2">
                <div className="text-muted-foreground text-xs">{t("Skipped")}</div>
                <div className="font-semibold text-lg tabular-nums">{preview.skipped.length}</div>
              </div>
            </div>

            {preview.warnings.length > 0 && (
              <div className="space-y-1 rounded-md border border-amber-500/40 bg-amber-500/5 px-3 py-2 text-amber-800 text-xs dark:text-amber-300">
                {preview.warnings.map((w) => (
                  <p key={w}>{w}</p>
                ))}
              </div>
            )}

            {impactEntries.length > 0 && (
              <div>
                <div className="mb-1 font-medium text-xs text-muted-foreground">{t("Impact")}</div>
                <div className="flex flex-wrap gap-2">
                  {impactEntries.map(([key, value]) => (
                    <Badge key={key} variant="secondary" className="font-normal">
                      {key.replace(/_/g, " ")}: <span className="font-semibold tabular-nums">{formatValue(value)}</span>
                    </Badge>
                  ))}
                </div>
              </div>
            )}

            {preview.skipped.length > 0 && (
              <div>
                <div className="mb-1 font-medium text-xs text-muted-foreground">{t("Skipped items")}</div>
                <div className="max-h-32 space-y-1 overflow-y-auto rounded-md border px-2 py-1.5 text-xs">
                  {preview.skipped.slice(0, 20).map((s) => (
                    <div key={s.id} className="flex min-w-0 items-baseline gap-2">
                      <span className="shrink-0 font-mono text-muted-foreground">#{s.id}</span>
                      <span className="min-w-0 flex-1 truncate">{s.label}</span>
                      <span className="shrink-0 text-muted-foreground">{s.reason}</span>
                    </div>
                  ))}
                  {preview.skipped.length > 20 && (
                    <p className="text-muted-foreground">
                      {t("…and {count} more", { count: preview.skipped.length - 20 })}
                    </p>
                  )}
                </div>
              </div>
            )}

            {preview.sample.length > 0 && (
              <div>
                <div className="mb-1 font-medium text-xs text-muted-foreground">{t("Sample")}</div>
                <div className="max-h-40 space-y-1 overflow-y-auto rounded-md border px-2 py-1.5 text-xs">
                  {preview.sample.map((s) => (
                    <div key={s.id} className="flex min-w-0 items-baseline gap-2">
                      <span className="shrink-0 font-mono text-muted-foreground">#{s.id}</span>
                      <span className="min-w-0 flex-1 truncate">{s.label}</span>
                      {s.before !== undefined && (
                        <span className="shrink-0 text-muted-foreground">
                          {formatValue(s.before)} → {formatValue(s.after)}
                        </span>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={submitting}>
            {t("Cancel")}
          </Button>
          <Button
            variant={preview?.destructive ? "destructive" : "default"}
            onClick={() => void confirm()}
            disabled={loading || submitting || !preview || preview.eligible === 0}
          >
            {submitting ? <Spinner /> : null}
            {preview?.destructive ? t("Confirm permanent action") : t("Run operation")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function showOperationToast(op: Operation, onChanged?: () => void) {
  const summary = t("Operation #{id}: {succeeded} succeeded, {failed} failed, {skipped} skipped", {
    id: op.id,
    succeeded: op.succeeded,
    failed: op.failed,
    skipped: op.skipped,
  });
  if (op.undoable && (op.status === "completed" || op.status === "partial")) {
    toast.success(summary, {
      action: {
        label: t("Undo"),
        onClick: () => {
          void api
            .undoOperation(op.id)
            .then((r) => {
              toast.success(t("Undid {count} changes", { count: r.undone }));
              onChanged?.();
            })
            .catch((e) => toast.error(t("Undo failed: {error}", { error: (e as Error).message })));
        },
      },
    });
    return;
  }
  if (op.status === "failed") toast.error(summary);
  else toast.success(summary);
}

export function useOperationWatcher(opId: number | null, onDone?: (op: Operation) => void) {
  const [op, setOp] = React.useState<Operation | null>(null);
  const [items, setItems] = React.useState<OperationItem[]>([]);
  const doneRef = React.useRef<number | null>(null);
  const onDoneRef = React.useRef(onDone);
  onDoneRef.current = onDone;

  React.useEffect(() => {
    if (!opId) {
      setOp(null);
      setItems([]);
      return;
    }
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const tick = async () => {
      try {
        const next = await api.operation(opId);
        if (!live) return;
        setOp(next);
        if (next.status !== "queued" && next.status !== "running") {
          const list = await api.operationItems(opId, { limit: 200 });
          if (live) setItems(list);
          if (doneRef.current !== opId) {
            doneRef.current = opId;
            onDoneRef.current?.(next);
          }
          return;
        }
        timer = setTimeout(() => void tick(), 1000);
      } catch {
        if (live) timer = setTimeout(() => void tick(), 2000);
      }
    };
    void tick();
    return () => {
      live = false;
      if (timer) clearTimeout(timer);
    };
  }, [opId]);

  return { op, items };
}

export function OperationsDrawer({
  open,
  onOpenChange,
  onChanged,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onChanged?: () => void;
}) {
  const [ops, setOps] = React.useState<Operation[]>([]);
  const [selectedId, setSelectedId] = React.useState<number | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const opsRef = React.useRef<Operation[]>([]);
  opsRef.current = ops;
  const { op, items } = useOperationWatcher(selectedId, () => {
    void load();
    onChanged?.();
  });

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const list = await api.operations({ limit: 50 });
      setOps(list);
      setSelectedId((current) => current ?? list[0]?.id ?? null);
    } catch (e) {
      toast.error(t("Could not load operations: {error}", { error: (e as Error).message }));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    if (!open) return;
    void load();
    const timer = setInterval(() => {
      if (opsRef.current.some((o) => o.status === "queued" || o.status === "running")) void load();
    }, 2500);
    return () => clearInterval(timer);
  }, [open, load]);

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
      onChanged?.();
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
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex w-[min(56rem,100vw)] flex-col gap-0 p-0 sm:max-w-none">
        <SheetHeader className="border-b px-4 py-3">
          <SheetTitle>{t("Operations")}</SheetTitle>
          <SheetDescription>
            {t("Durable receipts for every batch action. Retry failures, undo reversible changes, or export results.")}
          </SheetDescription>
        </SheetHeader>
        <div className="grid min-h-0 flex-1 grid-cols-1 md:grid-cols-[18rem_1fr]">
          <div className="min-h-0 border-b md:border-r md:border-b-0">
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
                      "flex w-full min-w-0 flex-col gap-1 rounded-md border px-2.5 py-2 text-left text-xs transition-colors hover:bg-muted/60",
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
          </div>
          <div className="flex min-h-0 flex-col">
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
          </div>
        </div>
      </SheetContent>
    </Sheet>
  );
}
