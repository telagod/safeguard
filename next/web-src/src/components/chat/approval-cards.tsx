"use client";

import * as React from "react";

import { AlertTriangleIcon, BotIcon, CheckIcon, Loader2Icon, SendIcon, XIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AgentItem } from "@/lib/types";
import { cn } from "@/lib/utils";

/** Determine approve boolean from option index and question.action per backend contract. */
export function resolveOptionApprove(item: AgentItem, optionIndex: number): boolean {
  const opt = item.question.options?.[optionIndex] ?? "";
  if (item.question.action === "launch_run" || item.question.action === "create_bot") {
    if (optionIndex === 1) return false;
  }
  if (/拒绝|否|reject|decline/i.test(opt)) {
    return false;
  }
  return true;
}

export function ItemApprovalActions({
  item,
  onAnswered,
  compact = false,
}: {
  item: AgentItem;
  onAnswered: (updated: AgentItem) => void;
  compact?: boolean;
}) {
  const [customNote, setCustomNote] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  const options = item.question.options ?? [];
  const recommendedIdx = (item.question.recommended ?? 1) - 1;

  async function submitDecision(answer: string, approve: boolean) {
    setBusy(true);
    try {
      const updated = await api.answerItem(String(item.number), { answer, approve });
      toast.success(
        approve ? t("Approved item #{num}", { num: item.number }) : t("Declined item #{num}", { num: item.number }),
      );
      setCustomNote("");
      onAnswered(updated);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="grid gap-2">
      <div className="flex flex-wrap items-center gap-1.5">
        {options.length > 0 ? (
          options.map((opt, idx) => {
            const approve = resolveOptionApprove(item, idx);
            const isRecommended = idx === recommendedIdx;
            return (
              <Button
                key={opt}
                type="button"
                size={compact ? "xs" : "sm"}
                variant={isRecommended ? "default" : "outline"}
                disabled={busy}
                onClick={() => void submitDecision(opt, approve)}
              >
                {busy && <Loader2Icon className="size-3 animate-spin" />}
                {opt}
              </Button>
            );
          })
        ) : (
          <>
            <Button
              type="button"
              size={compact ? "xs" : "sm"}
              disabled={busy}
              onClick={() => void submitDecision(t("Approved"), true)}
            >
              <CheckIcon className="size-3.5" />
              {t("Approve")}
            </Button>
            <Button
              type="button"
              size={compact ? "xs" : "sm"}
              variant="outline"
              disabled={busy}
              onClick={() => void submitDecision(t("Rejected"), false)}
            >
              <XIcon className="size-3.5" />
              {t("Reject")}
            </Button>
          </>
        )}
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          const trimmed = customNote.trim();
          if (!trimmed) return;
          void submitDecision(trimmed, false);
        }}
        className="flex items-center gap-1.5"
      >
        <Input
          value={customNote}
          disabled={busy}
          onChange={(e) => setCustomNote(e.target.value)}
          placeholder={t("Reject or enter other note…")}
          className={cn("h-7 min-w-0 flex-1 text-xs", !compact && "h-8")}
        />
        <Button
          type="submit"
          size={compact ? "xs" : "sm"}
          variant="outline"
          disabled={busy || !customNote.trim()}
          aria-label={t("Submit decision note")}
        >
          <SendIcon className="size-3" />
        </Button>
      </form>
    </div>
  );
}

export function ApprovalStrip({
  items,
  onSelectItem,
  onAnswered,
  onViewAll,
}: {
  items: AgentItem[];
  onSelectItem: (item: AgentItem) => void;
  onAnswered: (updated: AgentItem) => void;
  onViewAll: () => void;
}) {
  if (items.length === 0) return null;
  const visible = items.slice(0, 3);
  const overflow = items.length - visible.length;

  return (
    <div className="border-b bg-amber-500/5 px-3 py-2.5 sm:px-4">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-xs font-medium text-amber-800 dark:text-amber-300">
          <AlertTriangleIcon className="size-3.5 shrink-0" aria-hidden="true" />
          <span>{t("Needs your approval ({count})", { count: items.length })}</span>
        </div>
        {overflow > 0 && (
          <Button type="button" variant="ghost" size="xs" onClick={onViewAll}>
            {t("View all {count} approvals", { count: items.length })}
          </Button>
        )}
      </div>
      <div className="grid gap-2 md:grid-cols-2 xl:grid-cols-3">
        {visible.map((item) => {
          const isCreateBot = item.question.action === "create_bot";
          return (
            <div
              key={item.id}
              className={cn(
                "bg-card flex min-w-0 flex-col justify-between gap-2 overflow-hidden rounded-lg border p-2.5 shadow-xs",
                isCreateBot ? "border-violet-500/40" : "border-amber-500/30",
              )}
            >
              <div className="grid min-w-0 gap-1.5">
                <div className="flex min-w-0 items-center justify-between gap-2">
                  <button
                    type="button"
                    onClick={() => onSelectItem(item)}
                    className="hover:text-primary flex min-w-0 items-center gap-1.5 text-left text-xs font-semibold"
                  >
                    <Badge
                      variant="outline"
                      className="shrink-0 border-amber-500/40 bg-amber-500/10 font-mono text-[10px] text-amber-800 dark:text-amber-300"
                    >
                      #{item.number}
                    </Badge>
                    <span className="truncate">{item.title}</span>
                  </button>
                  {isCreateBot ? (
                    <Badge
                      variant="outline"
                      className="shrink-0 gap-1 border-violet-500/40 bg-violet-500/10 text-[10px] text-violet-700 dark:text-violet-300"
                    >
                      <BotIcon className="size-2.5" aria-hidden="true" />
                      {t("New Bot request")}
                    </Badge>
                  ) : (
                    item.question.action && (
                      <Badge variant="secondary" className="shrink-0 font-mono text-[10px]">
                        {item.question.action}
                      </Badge>
                    )
                  )}
                </div>

                {isCreateBot ? (
                  <div className="bg-muted/40 text-foreground max-h-24 overflow-y-auto rounded-md border px-2 py-1.5 text-[11px] leading-relaxed whitespace-pre-wrap">
                    {item.question.text ? item.question.text : (item.done_means ?? item.title)}
                  </div>
                ) : (
                  <p className="text-muted-foreground line-clamp-2 text-xs leading-relaxed">
                    {item.question.text ? item.question.text : (item.done_means ?? item.title)}
                  </p>
                )}
              </div>
              <ItemApprovalActions item={item} onAnswered={onAnswered} compact />
            </div>
          );
        })}
      </div>
    </div>
  );
}
