"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowLeftRightIcon,
  BotIcon,
  CheckCircle2Icon,
  ExternalLinkIcon,
  Loader2Icon,
  XCircleIcon,
} from "lucide-react";
import { toast } from "sonner";

import { botRoleBadgeClass, botRoleIcon } from "@/components/chat/bot-meta";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogBody, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Separator } from "@/components/ui/separator";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import type { AgentItem, AgentItemEvent, BotInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

function extractLinkedRunId(link: string): string | null {
  if (link.startsWith("run:")) return link.slice(4);
  return null;
}

export function ItemDetailDialog({
  item,
  bots,
  open,
  onOpenChange,
  onItemChanged,
}: {
  item: AgentItem | null;
  bots: BotInfo[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onItemChanged: (updated?: AgentItem) => void;
}) {
  const [events, setEvents] = React.useState<AgentItemEvent[]>([]);
  const [loadingEvents, setLoadingEvents] = React.useState(false);
  const [updatingStatus, setUpdatingStatus] = React.useState(false);

  const itemRef = item ? String(item.number) : null;
  const itemVersion = item?.version ?? 0;

  React.useEffect(() => {
    if (!open || !itemRef || itemVersion < 0) {
      setEvents([]);
      return;
    }
    const ac = new AbortController();
    setLoadingEvents(true);
    void api
      .item(itemRef, ac.signal)
      .then((res) => {
        if (!ac.signal.aborted) setEvents(res.events ?? []);
      })
      .catch(() => {
        if (!ac.signal.aborted) setEvents([]);
      })
      .finally(() => {
        if (!ac.signal.aborted) setLoadingEvents(false);
      });
    return () => ac.abort();
  }, [open, itemRef, itemVersion]);

  async function handleSetStatus(nextStatus: "done" | "canceled") {
    if (!item) return;
    setUpdatingStatus(true);
    try {
      const updated = await api.setItemStatus(String(item.number), nextStatus);
      toast.success(t("Item #{num} marked {status}", { num: item.number, status: nextStatus }));
      onItemChanged(updated);
      onOpenChange(false);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setUpdatingStatus(false);
    }
  }

  const ownerBot = React.useMemo(() => {
    if (!item?.bot_id) return null;
    return bots.find((b) => b.id === item.bot_id || b.name === item.bot_id) ?? null;
  }, [bots, item?.bot_id]);

  const OwnerIcon = botRoleIcon(ownerBot?.role_template ?? "custom");
  const isOpen = item ? item.status !== "done" && item.status !== "canceled" : false;
  const isCreateBot = item?.question.action === "create_bot";

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg">
        {item && (
          <>
            <DialogHeader>
              <DialogTitle className="flex flex-wrap items-center gap-2 text-sm">
                <Badge variant="outline" className="font-mono text-xs">
                  #{item.number}
                </Badge>
                <span className="leading-snug">{item.title}</span>
              </DialogTitle>
            </DialogHeader>

            <DialogBody className="space-y-4 text-xs">
              <div className="flex flex-wrap items-center gap-1.5">
                <Badge variant="secondary" className="font-mono text-[10px]">
                  {item.kind}
                </Badge>
                <Badge
                  variant="outline"
                  className={cn(
                    "font-mono text-[10px]",
                    item.status === "needs_you" &&
                      "border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-300",
                  )}
                >
                  {item.status}
                </Badge>
                {ownerBot && (
                  <Badge
                    variant="outline"
                    className={cn("gap-1 text-[10px]", botRoleBadgeClass(ownerBot.role_template))}
                  >
                    <OwnerIcon className="size-2.5" aria-hidden="true" />
                    <span>{ownerBot.title}</span>
                  </Badge>
                )}
                {Boolean(item.handoff_count && item.handoff_count > 0) && (
                  <Badge variant="outline" className="gap-1 font-mono text-[10px]">
                    <ArrowLeftRightIcon className="size-2.5" aria-hidden="true" />
                    {t("{count} handoffs", { count: item.handoff_count ?? 0 })}
                  </Badge>
                )}
                <span className="text-muted-foreground font-mono text-[10px]">{item.origin}</span>
              </div>

              {item.done_means && <p className="text-muted-foreground leading-relaxed">{item.done_means}</p>}

              {item.question.text && (
                <div
                  className={cn(
                    "space-y-2.5 rounded-lg border p-3",
                    isCreateBot ? "border-violet-500/40 bg-violet-500/5" : "border-amber-500/30 bg-amber-500/5",
                  )}
                >
                  <div className="flex items-center justify-between gap-2">
                    <p
                      className={cn(
                        "font-medium",
                        isCreateBot ? "text-violet-900 dark:text-violet-200" : "text-amber-900 dark:text-amber-200",
                      )}
                    >
                      {isCreateBot ? t("New Bot request") : t("Item note")}
                    </p>
                    {isCreateBot && (
                      <Badge
                        variant="outline"
                        className="gap-1 border-violet-500/40 bg-violet-500/10 text-[10px] text-violet-700 dark:text-violet-300"
                      >
                        <BotIcon className="size-2.5" aria-hidden="true" />
                        create_bot
                      </Badge>
                    )}
                  </div>
                  <p className="leading-relaxed whitespace-pre-wrap">{item.question.text}</p>
                  {item.question.answer && (
                    <div className="border-t pt-2 text-[11px]">
                      <span className="text-muted-foreground">{t("Answer")}: </span>
                      <span className="font-medium">{item.question.answer}</span>
                    </div>
                  )}
                  {!item.question.answer && item.status === "needs_you" && (
                    <p className="text-muted-foreground border-t pt-2 text-[11px]">
                      {t("Full auto mode requires no manual approval (legacy items are handled automatically).")}
                    </p>
                  )}
                </div>
              )}

              {!item.question.text && item.status === "needs_you" && (
                <p className="rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-[11px] text-amber-800 dark:text-amber-300">
                  {t("Full auto mode requires no manual approval (legacy items are handled automatically).")}
                </p>
              )}

              {item.links.length > 0 && (
                <div className="space-y-1.5">
                  <p className="text-muted-foreground font-medium">{t("Linked runs & refs")}</p>
                  <div className="grid gap-1.5">
                    {item.links.map((link) => {
                      const runId = extractLinkedRunId(link);
                      if (runId) {
                        return (
                          <Link
                            key={link}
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

              {item.note && (
                <div className="space-y-1">
                  <p className="text-muted-foreground font-medium">{t("Note")}</p>
                  <p className="bg-muted/40 rounded-md border p-2 leading-relaxed whitespace-pre-wrap">{item.note}</p>
                </div>
              )}

              {isOpen && (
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
            </DialogBody>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
