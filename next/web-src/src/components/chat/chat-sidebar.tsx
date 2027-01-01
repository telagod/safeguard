"use client";

import * as React from "react";

import { PlusIcon, SearchIcon, UsersIcon, XIcon } from "lucide-react";

import { botAvatarClass, botAvatarEmoji } from "@/components/chat/bot-meta";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import type { BotInfo, GroupChatView } from "@/lib/types";
import { cn } from "@/lib/utils";

export function ChatSidebarPanel({
  bots,
  groups,
  activeKind,
  activeBotId,
  activeGroupId,
  busyBotIds,
  onSelectBot,
  onSelectGroup,
  onCreateBot,
  onOpenGroupDialog,
}: {
  bots: BotInfo[];
  groups: GroupChatView[];
  activeKind: "bot" | "group";
  activeBotId: string | null;
  activeGroupId: string | null;
  busyBotIds: Set<string>;
  onSelectBot: (bot: BotInfo) => void;
  onSelectGroup: (group: GroupChatView) => void;
  onCreateBot?: () => void;
  onOpenGroupDialog: () => void;
}) {
  const [filter, setFilter] = React.useState("");
  const botById = React.useMemo(() => new Map(bots.map((b) => [b.id, b])), [bots]);

  const sortedBots = React.useMemo(() => {
    const q = filter.trim().toLowerCase();
    const list = [...bots].sort((a, b) => {
      if (a.is_chief !== b.is_chief) return a.is_chief ? -1 : 1;
      return Date.parse(b.updated_at) - Date.parse(a.updated_at);
    });
    if (!q) return list;
    return list.filter(
      (b) =>
        b.title.toLowerCase().includes(q) ||
        b.name.toLowerCase().includes(q) ||
        (b.last_summary ?? "").toLowerCase().includes(q),
    );
  }, [bots, filter]);

  const filteredGroups = React.useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q) return groups;
    return groups.filter((g) => g.title.toLowerCase().includes(q) || (g.last_text ?? "").toLowerCase().includes(q));
  }, [groups, filter]);

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      <div className="px-2.5 pt-2.5 pb-2">
        <div className="relative">
          <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
          <Input
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            placeholder={t("搜索 Bot 或群聊")}
            className="bg-muted/40 focus-visible:bg-background h-8 rounded-lg border-transparent pr-7 pl-8 text-xs shadow-none"
          />
          {filter && (
            <button
              type="button"
              aria-label={t("清除搜索")}
              onClick={() => setFilter("")}
              className="text-muted-foreground hover:text-foreground absolute top-1/2 right-2 -translate-y-1/2"
            >
              <XIcon className="size-3.5" />
            </button>
          )}
        </div>
      </div>

      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-2 pb-3">
        <div>
          <div className="flex items-center justify-between px-2.5 pt-1 pb-1.5">
            <span className="text-muted-foreground text-xs font-medium">{t("群聊")}</span>
            <Button
              type="button"
              size="icon-xs"
              variant="ghost"
              aria-label={t("新建群聊")}
              title={t("新建群聊 / 拉 Bot 进群")}
              onClick={onOpenGroupDialog}
            >
              <PlusIcon className="size-3.5" />
            </Button>
          </div>
          {filteredGroups.length === 0 ? (
            <button
              type="button"
              onClick={onOpenGroupDialog}
              className="text-muted-foreground hover:text-foreground hover:bg-muted/40 mx-1 flex w-[calc(100%-0.5rem)] items-center justify-center gap-1.5 rounded-lg border border-dashed px-3 py-2.5 text-xs transition-colors"
            >
              <UsersIcon className="size-3.5" />
              {t("新建群聊，拉 Bot 一起干活")}
            </button>
          ) : (
            <div className="space-y-0.5">
              {filteredGroups.map((g) => {
                const active = activeKind === "group" && activeGroupId === g.id;
                const memberBots = g.bot_ids
                  .map((id) => botById.get(id))
                  .filter((b): b is BotInfo => Boolean(b))
                  .slice(0, 3);
                return (
                  <button
                    key={g.id}
                    type="button"
                    onClick={() => onSelectGroup(g)}
                    className={cn(
                      "flex w-full items-center gap-2.5 rounded-xl px-2.5 py-2 text-left transition-colors",
                      active ? "bg-accent/80" : "hover:bg-muted/50",
                    )}
                  >
                    <div className="flex -space-x-2.5 pl-0.5">
                      {memberBots.length > 0 ? (
                        memberBots.map((mb) => (
                          <span
                            key={mb.id}
                            className={cn(
                              "ring-background flex size-6 items-center justify-center rounded-full text-xs ring-2",
                              botAvatarClass(mb.role_template),
                            )}
                          >
                            {botAvatarEmoji(mb.role_template)}
                          </span>
                        ))
                      ) : (
                        <span className="bg-muted flex size-7 items-center justify-center rounded-full">
                          <UsersIcon className="size-3.5" />
                        </span>
                      )}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-xs font-medium">{g.title}</div>
                      <div className="text-muted-foreground truncate text-[11px]">
                        {g.last_text || t("{count} 名成员", { count: g.bot_ids.length })}
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>
          )}
        </div>

        <div>
          <div className="flex items-center justify-between px-2.5 pt-1 pb-1.5">
            <span className="text-muted-foreground text-xs font-medium">Bots</span>
            {onCreateBot && (
              <Button
                type="button"
                size="icon-xs"
                variant="ghost"
                aria-label={t("Create Bot")}
                title={t("Create Bot")}
                onClick={onCreateBot}
              >
                <PlusIcon className="size-3.5" />
              </Button>
            )}
          </div>
          <div className="space-y-0.5">
            {sortedBots.map((bot) => {
              const active = activeKind === "bot" && activeBotId === bot.id;
              const thinking = bot.enabled && (bot.state === "thinking" || busyBotIds.has(bot.id));
              return (
                <button
                  key={bot.id}
                  type="button"
                  data-bot-name={bot.name}
                  onClick={() => onSelectBot(bot)}
                  className={cn(
                    "flex w-full min-w-0 items-center gap-2.5 rounded-xl px-2.5 py-2.5 text-left transition-colors",
                    active ? "bg-accent/80" : "hover:bg-muted/50",
                    !bot.enabled && "opacity-55",
                  )}
                >
                  <div
                    className={cn(
                      "relative flex size-9 shrink-0 items-center justify-center rounded-full text-lg",
                      botAvatarClass(bot.role_template),
                    )}
                  >
                    {botAvatarEmoji(bot.role_template)}
                    {thinking && (
                      <span className="ring-background absolute -right-0.5 -bottom-0.5 size-2.5 animate-pulse rounded-full bg-emerald-500 ring-2" />
                    )}
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-xs font-semibold">{bot.title}</div>
                    <div className="text-muted-foreground mt-0.5 line-clamp-1 text-[11px]">
                      {thinking ? t("思考中…") : bot.last_summary || t("给我布置目标即可开始")}
                    </div>
                  </div>
                  {bot.active_runs > 0 && (
                    <span className="bg-primary/10 text-primary shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium">
                      {bot.active_runs}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
