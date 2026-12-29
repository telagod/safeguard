"use client";

import * as React from "react";

import { AlertTriangleIcon, HomeIcon, ListChecksIcon, MessageSquareIcon, PlusIcon } from "lucide-react";

import { botRoleIcon, botRoleIconColorClass } from "@/components/chat/bot-meta";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { t } from "@/i18n";
import { formatRelativeTime } from "@/lib/time";
import type { AgentItem, BotInfo, ChatInfo } from "@/lib/types";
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
  bots,
  selectedBotId,
  busyBotIds,
  onSelectBot,
  onNewBot,
  chats,
  botHomeChatId,
  activeChatId,
  onSelectChat,
  onNewChat,
  botItems,
  allApprovals,
  selectedItemId,
  onSelectItem,
  itemTab,
  onItemTabChange,
}: {
  bots: BotInfo[];
  selectedBotId: string | null;
  busyBotIds: Set<string>;
  onSelectBot: (bot: BotInfo) => void;
  onNewBot: () => void;
  chats: ChatInfo[];
  botHomeChatId: string;
  activeChatId: string | null;
  onSelectChat: (chatId: string) => void;
  onNewChat: () => void;
  botItems: AgentItem[];
  allApprovals: AgentItem[];
  selectedItemId: string | null;
  onSelectItem: (item: AgentItem) => void;
  itemTab: "bot" | "approvals";
  onItemTabChange: (tab: "bot" | "approvals") => void;
}) {
  const orderedChats = React.useMemo(() => {
    const home = chats.find((c) => c.id === botHomeChatId || c.kind === "home");
    const others = chats
      .filter((c) => c.id !== home?.id)
      .sort((a, b) => Date.parse(b.last_activity_at) - Date.parse(a.last_activity_at));
    return home ? [home, ...others] : others;
  }, [chats, botHomeChatId]);

  const visibleItems = itemTab === "approvals" ? allApprovals : botItems;

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      {/* Section 1: Bots list */}
      <div className="flex items-center gap-1.5 px-3 pt-2.5 pb-1.5">
        <span className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">{t("Bots")}</span>
        <Badge variant="secondary" className="font-mono text-[10px]">
          {bots.length}
        </Badge>
      </div>

      <div className="grid max-h-[34%] gap-1 overflow-y-auto px-2 pb-1.5">
        {bots.map((bot) => {
          const active = bot.id === selectedBotId;
          const thinking = bot.enabled && (bot.state === "thinking" || busyBotIds.has(bot.id));
          const RoleIcon = botRoleIcon(bot.role_template);

          let statusDotClass = "bg-emerald-500";
          let statusLabel = t("Idle");
          if (!bot.enabled) {
            statusDotClass = "bg-muted-foreground/40";
            statusLabel = t("Paused");
          } else if (thinking) {
            statusDotClass = "animate-pulse bg-blue-500";
            statusLabel = t("Bot thinking");
          }

          return (
            <button
              key={bot.id}
              type="button"
              data-bot-name={bot.name}
              onClick={() => onSelectBot(bot)}
              className={cn(
                "focus-visible:outline-ring flex w-full min-w-0 items-center gap-2 rounded-lg border px-2.5 py-2 text-left transition-colors focus-visible:outline-2",
                active
                  ? "border-primary/40 bg-secondary text-secondary-foreground shadow-2xs"
                  : "hover:bg-muted/60 text-foreground/90 border-transparent",
                !bot.enabled && "opacity-70",
              )}
            >
              <div className="bg-background relative flex size-7 shrink-0 items-center justify-center rounded-md border">
                <RoleIcon className={cn("size-3.5", botRoleIconColorClass(bot.role_template))} aria-hidden="true" />
                <span
                  className={cn(
                    "ring-background absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2",
                    statusDotClass,
                  )}
                  title={statusLabel}
                />
              </div>

              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1">
                  <span className="truncate text-xs font-semibold">{bot.title}</span>
                  {!bot.enabled && (
                    <Badge variant="outline" className="shrink-0 px-1 py-0 text-[9px]">
                      {t("Paused")}
                    </Badge>
                  )}
                </div>
                <div className="text-muted-foreground truncate font-mono text-[10px]">@{bot.name}</div>
              </div>

              <div className="flex shrink-0 flex-col items-end gap-0.5">
                {bot.needs_you_items > 0 && (
                  <span
                    className="inline-flex min-w-4 items-center justify-center rounded-full bg-amber-500 px-1.5 py-0.25 font-mono text-[10px] font-semibold text-white"
                    title={t("{count} pending approvals", { count: bot.needs_you_items })}
                  >
                    {bot.needs_you_items}
                  </span>
                )}
                {bot.active_runs > 0 && (
                  <span className="font-mono text-[10px] font-medium text-blue-600 dark:text-blue-400">
                    {t("{count} runs", { count: bot.active_runs })}
                  </span>
                )}
              </div>
            </button>
          );
        })}
      </div>

      <div className="px-2 pb-2">
        <Button type="button" variant="outline" size="xs" className="w-full justify-center gap-1.5" onClick={onNewBot}>
          <PlusIcon className="size-3.5" />
          <span>{t("New Bot")}</span>
        </Button>
      </div>

      <Separator />

      {/* Section 2: Current Bot's Conversations */}
      <div className="flex items-center justify-between gap-2 px-3 pt-2 pb-1.5">
        <span className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
          {t("Conversations")}
        </span>
        <Button type="button" size="icon-xs" variant="ghost" aria-label={t("New topic")} onClick={onNewChat}>
          <PlusIcon className="size-3.5" />
        </Button>
      </div>

      <div className="grid max-h-[24%] gap-0.5 overflow-y-auto px-2 pb-2">
        {orderedChats.map((c) => {
          const isHome = c.id === botHomeChatId || c.kind === "home";
          const active = c.id === activeChatId;
          return (
            <button
              key={c.id}
              type="button"
              onClick={() => onSelectChat(c.id)}
              className={cn(
                "focus-visible:outline-ring flex min-w-0 items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors focus-visible:outline-2",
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

      {/* Section 3: Items */}
      <div className="flex items-center justify-between gap-2 px-3 pt-2 pb-1.5">
        <span className="text-muted-foreground flex items-center gap-1.5 text-xs font-semibold tracking-wide uppercase">
          <ListChecksIcon className="size-3.5" aria-hidden="true" />
          {t("Items")}
        </span>
        {allApprovals.length > 0 && (
          <Badge
            variant="outline"
            className="border-amber-500/40 bg-amber-500/15 font-mono text-[10px] text-amber-800 dark:text-amber-300"
          >
            <AlertTriangleIcon className="size-2.5" aria-hidden="true" />
            {allApprovals.length}
          </Badge>
        )}
      </div>

      <div className="grid grid-cols-2 gap-1 px-2 pb-2">
        <button
          type="button"
          onClick={() => onItemTabChange("bot")}
          className={cn(
            "rounded-md px-2 py-1 text-xs font-medium transition-colors",
            itemTab === "bot"
              ? "bg-primary text-primary-foreground"
              : "bg-muted/50 text-muted-foreground hover:text-foreground",
          )}
        >
          {t("Current Bot")} ({botItems.length})
        </button>
        <button
          type="button"
          onClick={() => onItemTabChange("approvals")}
          className={cn(
            "rounded-md px-2 py-1 text-xs font-medium transition-colors",
            itemTab === "approvals"
              ? "bg-amber-600 text-white"
              : "bg-muted/50 text-muted-foreground hover:text-foreground",
          )}
        >
          {t("All approvals")} ({allApprovals.length})
        </button>
      </div>

      <div className="min-h-0 flex-1 space-y-1 overflow-y-auto px-2 pb-3">
        {visibleItems.length === 0 ? (
          <p className="text-muted-foreground px-2 py-4 text-center text-xs">
            {itemTab === "approvals" ? t("No pending approvals") : t("No open items")}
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
