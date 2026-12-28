"use client";

import * as React from "react";

import Link from "next/link";

import { CheckCircle2Icon, ExternalLinkIcon, Loader2Icon, ShieldCheckIcon, XCircleIcon, XIcon } from "lucide-react";
import { toast } from "sonner";

import { ItemApprovalActions } from "@/components/chat/approval-cards";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";
import type { AgentItem, AgentItemEvent, SupervisorStatus, SupervisorWakeup } from "@/lib/types";
import { cn } from "@/lib/utils";

function extractLinkedRunId(link: string): string | null {
  if (link.startsWith("run:")) return link.slice(4);
  return null;
}

export function ContextPanel({
  selectedItem,
  onClearSelection,
  onItemChanged,
  supervisor,
  wakeups,
  needsYouItems,
  onSelectItem,
}: {
  selectedItem: AgentItem | null;
  onClearSelection: () => void;
  onItemChanged: (updated?: AgentItem) => void;
  supervisor?: SupervisorStatus;
  wakeups: SupervisorWakeup[];
  needsYouItems: AgentItem[];
  onSelectItem: (item: AgentItem) => void;
}) {
  const [events, setEvents] = React.useState<AgentItemEvent[]>([]);
  const [loadingEvents, setLoadingEvents] = React.useState(false);
  const [updatingStatus, setUpdatingStatus] = React.useState(false);

  const selectedRef = selectedItem ? String(selectedItem.number) : null;
  const selectedVersion = selectedItem?.version ?? 0;
  React.useEffect(() => {
    if (!selectedRef || selectedVersion < 0) {
      setEvents([]);
      return;
    }
    const ac = new AbortController();
    setLoadingEvents(true);
    void api
      .item(selectedRef, ac.signal)
      .then((res) => {
        if (!ac.signal.aborted) setEvents(res.events);
      })
      .catch(() => {
        if (!ac.signal.aborted) setEvents([]);
      })
      .finally(() => {
        if (!ac.signal.aborted) setLoadingEvents(false);
      });
    return () => ac.abort();
  }, [selectedRef, selectedVersion]);

  async function handleSetStatus(nextStatus: "done" | "canceled") {
    if (!selectedItem) return;
    setUpdatingStatus(true);
    try {
      const updated = await api.setItemStatus(String(selectedItem.number), nextStatus);
      toast.success(t("Item #{num} marked {status}", { num: selectedItem.number, status: nextStatus }));
      onItemChanged(updated);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setUpdatingStatus(false);
    }
  }

  if (selectedItem) {
    const isOpen = selectedItem.status !== "done" && selectedItem.status !== "canceled";
    return (
      <div className="flex h-full min-h-0 min-w-0 flex-col">
        <div className="flex items-center justify-between gap-2 border-b px-3 py-2.5">
          <div className="flex min-w-0 items-center gap-1.5">
            <Badge variant="outline" className="font-mono text-[10px]">
              #{selectedItem.number}
            </Badge>
            <span className="truncate text-xs font-semibold">{t("Item detail")}</span>
          </div>
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            aria-label={t("Close item detail")}
            onClick={onClearSelection}
          >
            <XIcon className="size-3.5" />
          </Button>
        </div>

        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-3 text-xs">
          <div className="space-y-1.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge variant="secondary" className="font-mono text-[10px]">
                {selectedItem.kind}
              </Badge>
              <Badge
                variant="outline"
                className={cn(
                  "font-mono text-[10px]",
                  selectedItem.status === "needs_you" &&
                    "border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-300",
                )}
              >
                {selectedItem.status}
              </Badge>
              <span className="text-muted-foreground font-mono text-[10px]">{selectedItem.origin}</span>
            </div>
            <h3 className="text-sm leading-snug font-semibold">{selectedItem.title}</h3>
            {selectedItem.done_means && (
              <p className="text-muted-foreground leading-relaxed">{selectedItem.done_means}</p>
            )}
          </div>

          {selectedItem.question.text && (
            <div className="space-y-2.5 rounded-lg border border-amber-500/30 bg-amber-500/5 p-2.5">
              <p className="font-medium text-amber-900 dark:text-amber-200">{t("Approval question")}</p>
              <p className="leading-relaxed">{selectedItem.question.text}</p>
              {selectedItem.question.answer && (
                <div className="border-t pt-2 text-[11px]">
                  <span className="text-muted-foreground">{t("Answer")}: </span>
                  <span className="font-medium">{selectedItem.question.answer}</span>
                </div>
              )}
              {!selectedItem.question.answer && selectedItem.status === "needs_you" && (
                <ItemApprovalActions item={selectedItem} onAnswered={(u) => onItemChanged(u)} />
              )}
            </div>
          )}

          {selectedItem.links.length > 0 && (
            <div className="space-y-1.5">
              <p className="text-muted-foreground font-medium">{t("Linked runs & refs")}</p>
              <div className="grid gap-1.5">
                {selectedItem.links.map((link) => {
                  const runId = extractLinkedRunId(link);
                  if (runId) {
                    return (
                      <Link
                        key={link}
                        prefetch={false}
                        href={`/runs/detail?id=${encodeURIComponent(runId)}`}
                        className="hover:bg-muted/50 flex items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 font-mono text-[11px] transition-colors"
                      >
                        <span className="truncate">{runId}</span>
                        <ExternalLinkIcon className="text-muted-foreground size-3 shrink-0" />
                      </Link>
                    );
                  }
                  return (
                    <div key={link} className="rounded-md border px-2.5 py-1.5 font-mono text-[11px]">
                      {link}
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {selectedItem.note && (
            <div className="space-y-1">
              <p className="text-muted-foreground font-medium">{t("Note")}</p>
              <p className="bg-muted/40 rounded-md border p-2 leading-relaxed">{selectedItem.note}</p>
            </div>
          )}

          {isOpen && selectedItem.status !== "needs_you" && (
            <div className="flex flex-wrap gap-1.5">
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={updatingStatus}
                onClick={() => void handleSetStatus("done")}
              >
                <CheckCircle2Icon className="size-3" />
                {t("Mark done")}
              </Button>
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={updatingStatus}
                onClick={() => void handleSetStatus("canceled")}
              >
                <XCircleIcon className="size-3" />
                {t("Cancel item")}
              </Button>
            </div>
          )}

          <Separator />

          <div className="space-y-1.5">
            <p className="text-muted-foreground font-medium">{t("Activity")}</p>
            {loadingEvents && (
              <div className="text-muted-foreground flex items-center gap-1.5 py-2">
                <Loader2Icon className="size-3 animate-spin" />
                <span>{t("Loading…")}</span>
              </div>
            )}
            {!loadingEvents && events.length === 0 && (
              <p className="text-muted-foreground">{t("No recorded item events.")}</p>
            )}
            {!loadingEvents && events.length > 0 && (
              <div className="space-y-1.5">
                {events.map((ev) => (
                  <div key={ev.id} className="rounded-md border px-2.5 py-1.5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono font-medium">{ev.kind}</span>
                      <span className="text-muted-foreground font-mono text-[10px]">
                        {formatShortDateTime(ev.created_at, { seconds: false })}
                      </span>
                    </div>
                    <p className="text-muted-foreground mt-0.5 leading-snug">{ev.body}</p>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      <div className="flex items-center gap-1.5 border-b px-3 py-2.5">
        <ShieldCheckIcon className="text-primary size-3.5" aria-hidden="true" />
        <span className="text-xs font-semibold">{t("Supervisor & context")}</span>
      </div>

      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-3 text-xs">
        {supervisor && (
          <div className="space-y-2 rounded-lg border p-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium">{t("Supervisor state")}</span>
              <Badge
                variant="outline"
                className={cn(
                  "font-mono text-[10px]",
                  supervisor.state === "thinking"
                    ? "border-blue-500/40 bg-blue-500/10 text-blue-700 dark:text-blue-300"
                    : "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
                )}
              >
                {supervisor.state === "thinking" ? t("Supervisor thinking") : t("Supervisor idle")}
              </Badge>
            </div>
            {supervisor.last_summary && (
              <p className="text-muted-foreground leading-relaxed">{supervisor.last_summary}</p>
            )}
            {supervisor.last_error && (
              <p className="font-mono text-[11px] text-red-600 dark:text-red-400">{supervisor.last_error}</p>
            )}
            <div className="text-muted-foreground flex items-center justify-between border-t pt-2 font-mono text-[10px]">
              <span>{t("{count} turns", { count: supervisor.turns_total })}</span>
              <span>{t("{count} queued", { count: supervisor.pending_wakeups })}</span>
            </div>
          </div>
        )}

        {needsYouItems.length > 0 && (
          <div className="space-y-1.5">
            <p className="text-muted-foreground font-medium">
              {t("Pending approvals ({count})", { count: needsYouItems.length })}
            </p>
            <div className="space-y-1.5">
              {needsYouItems.map((it) => (
                <button
                  key={it.id}
                  type="button"
                  onClick={() => onSelectItem(it)}
                  className="flex w-full flex-col gap-0.5 rounded-lg border border-amber-500/30 bg-amber-500/5 p-2 text-left transition-colors hover:bg-amber-500/10"
                >
                  <span className="font-mono text-[10px] text-amber-800 dark:text-amber-300">#{it.number}</span>
                  <span className="line-clamp-2 font-medium">{it.title}</span>
                </button>
              ))}
            </div>
          </div>
        )}

        {supervisor && supervisor.recent_decisions.length > 0 && (
          <div className="space-y-1.5">
            <p className="text-muted-foreground font-medium">{t("Recent decisions")}</p>
            <ul className="space-y-1">
              {supervisor.recent_decisions.slice(0, 6).map((dec) => (
                <li key={dec} className="bg-muted/40 rounded-md border px-2 py-1.5 leading-snug">
                  {dec}
                </li>
              ))}
            </ul>
          </div>
        )}

        {wakeups.length > 0 && (
          <div className="space-y-1.5">
            <p className="text-muted-foreground font-medium">{t("Recent wakeups")}</p>
            <div className="space-y-1">
              {wakeups.slice(0, 6).map((wk) => (
                <div key={wk.id} className="flex items-center justify-between gap-2 rounded-md border px-2 py-1.5">
                  <span className="truncate font-mono text-[11px]">{wk.kind}</span>
                  <span className="text-muted-foreground shrink-0 font-mono text-[10px]">
                    {formatRelativeTime(wk.created_at)}
                  </span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
