"use client";

import * as React from "react";

import { AlertTriangleIcon, HomeIcon, ListChecksIcon, MessageSquareIcon, PlusIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { t } from "@/i18n";
import { formatRelativeTime } from "@/lib/time";
import type { AgentItem, ChatInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

function itemStatusClass(status: AgentItem["status"]): string {
  switch (status) {
    case "needs_you":
      return "border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-300";
    case "in_progress":
      return "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-300";
    case "done":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "canceled":
      return "border-slate-500/30 bg-slate-500/10 text-slate-600 dark:text-slate-400";
    default:
      return "border-border bg-muted text-muted-foreground";
  }
}

export function ChatSidebarPanel({
  chats,
  homeChatId,
  activeChatId,
  items,
  selectedItemId,
  onSelectChat,
  onNewChat,
  onSelectItem,
  itemTab,
  onItemTabChange,
}: {
  chats: ChatInfo[];
  homeChatId: string;
  activeChatId: string | null;
  items: AgentItem[];
  selectedItemId: string | null;
  onSelectChat: (chatId: string) => void;
  onNewChat: () => void;
  onSelectItem: (item: AgentItem) => void;
  itemTab: "open" | "needs_you";
  onItemTabChange: (tab: "open" | "needs_you") => void;
}) {
  const orderedChats = React.useMemo(() => {
    const home = chats.find((c) => c.id === homeChatId || c.kind === "home");
    const others = chats
      .filter((c) => c.id !== home?.id)
      .sort((a, b) => Date.parse(b.last_activity_at) - Date.parse(a.last_activity_at));
    return home ? [home, ...others] : others;
  }, [chats, homeChatId]);

  const needsYouItems = React.useMemo(() => items.filter((it) => it.status === "needs_you"), [items]);
  const visibleItems = itemTab === "needs_you" ? needsYouItems : items;

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      {/* Conversations section */}
      <div className="flex items-center justify-between gap-2 px-3 py-2.5">
        <span className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
          {t("Conversations")}
        </span>
        <Button type="button" size="icon-xs" variant="ghost" aria-label={t("New topic")} onClick={onNewChat}>
          <PlusIcon className="size-3.5" />
        </Button>
      </div>

      <div className="grid max-h-[38%] gap-0.5 overflow-y-auto px-2 pb-2">
        {orderedChats.map((c) => {
          const isHome = c.id === homeChatId || c.kind === "home";
          const active = c.id === activeChatId;
          return (
            <button
              key={c.id}
              type="button"
              onClick={() => onSelectChat(c.id)}
              className={cn(
                "focus-visible:outline-ring flex min-w-0 items-center gap-2 rounded-lg px-2.5 py-2 text-left text-xs transition-colors focus-visible:outline-2",
                active
                  ? "bg-secondary text-secondary-foreground font-medium"
                  : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
              )}
            >
              {isHome ? (
                <HomeIcon className="size-3.5 shrink-0" aria-hidden="true" />
              ) : (
                <MessageSquareIcon className="size-3.5 shrink-0" aria-hidden="true" />
              )}
              <span className="min-w-0 flex-1 truncate">{isHome ? t("Home Chat") : c.title}</span>
              {c.closed_at && (
                <Badge variant="outline" className="shrink-0 text-[9px]">
                  {t("Closed")}
                </Badge>
              )}
            </button>
          );
        })}
      </div>

      <Separator />

      {/* Items section */}
      <div className="flex items-center justify-between gap-2 px-3 pt-2.5 pb-2">
        <span className="text-muted-foreground flex items-center gap-1.5 text-xs font-semibold tracking-wide uppercase">
          <ListChecksIcon className="size-3.5" aria-hidden="true" />
          {t("Items")}
        </span>
        {needsYouItems.length > 0 && (
          <Badge
            variant="outline"
            className="border-amber-500/40 bg-amber-500/15 font-mono text-[10px] text-amber-800 dark:text-amber-300"
          >
            <AlertTriangleIcon className="size-2.5" aria-hidden="true" />
            {needsYouItems.length}
          </Badge>
        )}
      </div>

      <div className="grid grid-cols-2 gap-1 px-2 pb-2">
        <button
          type="button"
          onClick={() => onItemTabChange("open")}
          className={cn(
            "rounded-md px-2 py-1 text-xs font-medium transition-colors",
            itemTab === "open"
              ? "bg-primary text-primary-foreground"
              : "bg-muted/50 text-muted-foreground hover:text-foreground",
          )}
        >
          {t("Open")} ({items.length})
        </button>
        <button
          type="button"
          onClick={() => onItemTabChange("needs_you")}
          className={cn(
            "rounded-md px-2 py-1 text-xs font-medium transition-colors",
            itemTab === "needs_you"
              ? "bg-amber-600 text-white"
              : "bg-muted/50 text-muted-foreground hover:text-foreground",
          )}
        >
          {t("Needs you")} ({needsYouItems.length})
        </button>
      </div>

      <div className="min-h-0 flex-1 space-y-1 overflow-y-auto px-2 pb-3">
        {visibleItems.length === 0 ? (
          <p className="text-muted-foreground px-2 py-4 text-center text-xs">
            {itemTab === "needs_you" ? t("No pending approvals") : t("No open items")}
          </p>
        ) : (
          visibleItems.map((it) => {
            const selected = it.id === selectedItemId;
            return (
              <button
                key={it.id}
                type="button"
                onClick={() => onSelectItem(it)}
                className={cn(
                  "focus-visible:outline-ring flex w-full min-w-0 flex-col gap-1 rounded-lg border p-2 text-left text-xs transition-colors focus-visible:outline-2",
                  selected ? "border-primary bg-primary/5" : "border-border/70 bg-background hover:bg-muted/40",
                )}
              >
                <div className="flex items-center justify-between gap-1.5">
                  <span className="text-muted-foreground font-mono text-[10px]">#{it.number}</span>
                  <span
                    className={cn(
                      "rounded border px-1.5 py-0.25 font-mono text-[10px] font-medium",
                      itemStatusClass(it.status),
                    )}
                  >
                    {it.status}
                  </span>
                </div>
                <span className="line-clamp-2 leading-snug font-medium">{it.title}</span>
                <span className="text-muted-foreground font-mono text-[10px]">
                  {formatRelativeTime(it.last_activity_at)}
                </span>
              </button>
            );
          })
        )}
      </div>
    </div>
  );
}
