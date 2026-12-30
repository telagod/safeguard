"use client";

import * as React from "react";

import { HomeIcon, MessageSquarePlusIcon, PlusIcon, SearchIcon, XIcon } from "lucide-react";

import { botAvatarClass, botAvatarEmoji, botRoleIcon } from "@/components/chat/bot-meta";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import type { BotInfo, ChatInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

export interface BotLastActivity {
  text: string;
  at: string;
}

export function ChatSidebarPanel({
  bots,
  selectedBotId,
  activeChatId,
  busyBotIds,
  lastActivityByBot,
  onSelectBot,
  onNewBot,
  botChatsById,
  onSelectChat,
  onNewChat,
}: {
  bots: BotInfo[];
  selectedBotId: string | null;
  activeChatId: string | null;
  busyBotIds: Set<string>;
  lastActivityByBot: Record<string, BotLastActivity>;
  onSelectBot: (bot: BotInfo) => void;
  onNewBot: () => void;
  botChatsById: Record<string, ChatInfo[]>;
  onSelectChat: (bot: BotInfo, chatId: string) => void;
  onNewChat: () => void;
}) {
  const [filter, setFilter] = React.useState("");

  const filteredBots = React.useMemo(() => {
    const q = filter.trim().toLowerCase();
    const sorted = [...bots].sort((a, b) => {
      if (a.is_chief !== b.is_chief) return a.is_chief ? -1 : 1;
      const ta = Date.parse(lastActivityByBot[a.id]?.at ?? a.updated_at) || 0;
      const tb = Date.parse(lastActivityByBot[b.id]?.at ?? b.updated_at) || 0;
      return tb - ta;
    });
    if (!q) return sorted;
    return sorted.filter(
      (b) =>
        b.title.toLowerCase().includes(q) ||
        b.name.toLowerCase().includes(q) ||
        (lastActivityByBot[b.id]?.text ?? b.last_summary ?? "").toLowerCase().includes(q),
    );
  }, [bots, filter, lastActivityByBot]);

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      <div className="px-2.5 pt-2.5 pb-2">
        <div className="relative">
          <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
          <Input
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            placeholder={t("Search bots or messages")}
            className="bg-muted/40 focus-visible:bg-background h-8 rounded-lg border-transparent pr-7 pl-8 text-xs shadow-none"
          />
          {filter && (
            <button
              type="button"
              aria-label={t("Clear search")}
              onClick={() => setFilter("")}
              className="text-muted-foreground hover:text-foreground absolute top-1/2 right-2 -translate-y-1/2"
            >
              <XIcon className="size-3.5" />
            </button>
          )}
        </div>
      </div>

      <div className="flex items-center justify-between px-3.5 pt-1 pb-1.5">
        <span className="text-muted-foreground text-xs font-medium">{t("Bots")}</span>
        <div className="flex items-center gap-0.5">
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            aria-label={t("New conversation")}
            title={t("New conversation")}
            onClick={onNewChat}
            disabled={!selectedBotId}
          >
            <MessageSquarePlusIcon className="size-3.5" />
          </Button>
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            aria-label={t("New Bot")}
            title={t("New Bot")}
            onClick={onNewBot}
          >
            <PlusIcon className="size-3.5" />
          </Button>
        </div>
      </div>

      <div className="min-h-0 flex-1 space-y-1.5 overflow-y-auto px-2 pb-3">
        {filteredBots.length === 0 && (
          <p className="text-muted-foreground px-3 py-8 text-center text-xs">
            {filter ? t("No matching bots") : t("No bots yet")}
          </p>
        )}
        {filteredBots.map((bot) => {
          const botActive = bot.id === selectedBotId;
          const thinking = bot.enabled && (bot.state === "thinking" || busyBotIds.has(bot.id));
          const activity = lastActivityByBot[bot.id];
          const preview = activity?.text || bot.last_summary || bot.last_error || roleSummaryText(bot.role_template);
          const activityTime = activity?.at || bot.updated_at;
          const extraChats = (botChatsById[bot.id] ?? [])
            .filter((c) => c.id !== bot.home_chat_id && c.kind !== "home" && !c.closed_at)
            .sort((a, b) => Date.parse(b.last_activity_at) - Date.parse(a.last_activity_at))
            .slice(0, botActive ? 5 : 1);

          return (
            <div key={bot.id} className="min-w-0">
              <button
                type="button"
                data-bot-name={bot.name}
                onClick={() => onSelectBot(bot)}
                className={cn(
                  "focus-visible:outline-ring flex w-full min-w-0 items-start gap-2.5 rounded-xl px-2.5 py-2.5 text-left transition-colors focus-visible:outline-2",
                  botActive ? "bg-accent/70 text-accent-foreground" : "hover:bg-muted/50 text-foreground/90",
                  !bot.enabled && "opacity-60",
                )}
              >
                <div
                  className={cn(
                    "relative flex size-10 shrink-0 items-center justify-center rounded-full text-xl",
                    botAvatarClass(bot.role_template),
                  )}
                >
                  <span aria-hidden="true">{botAvatarEmoji(bot.role_template)}</span>
                  {thinking && (
                    <span className="ring-background absolute -right-0.5 -bottom-0.5 size-2.5 animate-pulse rounded-full bg-emerald-500 ring-2" />
                  )}
                </div>

                <div className="min-w-0 flex-1">
                  <div className="flex items-baseline justify-between gap-2">
                    <span className="truncate text-sm font-semibold">{bot.title}</span>
                    <span className="text-muted-foreground shrink-0 text-[11px]">
                      {formatChatRelativeTime(activityTime)}
                    </span>
                  </div>
                  <div className="text-muted-foreground mt-0.5 line-clamp-1 text-xs leading-snug">
                    {thinking ? t("Thinking…") : preview}
                  </div>
                  <div className="mt-1 flex items-center gap-1.5">
                    {bot.active_runs > 0 && (
                      <span className="bg-primary/10 text-primary rounded px-1.5 py-0.25 text-[10px] font-medium">
                        {t("{count} active tasks", { count: bot.active_runs })}
                      </span>
                    )}
                    {!bot.enabled && (
                      <span className="bg-muted text-muted-foreground rounded px-1.5 py-0.25 text-[10px]">
                        {t("Paused")}
                      </span>
                    )}
                  </div>
                </div>
              </button>

              <div className="mt-0.5 ml-6 space-y-0.5 pl-2.5">
                <button
                  type="button"
                  onClick={() => onSelectBot(bot)}
                  className={cn(
                    "flex w-full min-w-0 items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors",
                    botActive && activeChatId && activeChatId === bot.home_chat_id
                      ? "bg-muted text-foreground font-medium"
                      : "text-muted-foreground hover:bg-muted/40 hover:text-foreground",
                  )}
                >
                  <HomeIcon className="size-3 shrink-0 opacity-75" />
                  <span className="truncate">{t("Home Chat")}</span>
                </button>
                {extraChats.map((c) => (
                  <button
                    key={c.id}
                    type="button"
                    onClick={() => onSelectChat(bot, c.id)}
                    className={cn(
                      "flex w-full min-w-0 items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors",
                      botActive && activeChatId === c.id
                        ? "bg-muted text-foreground font-medium"
                        : "text-muted-foreground hover:bg-muted/40 hover:text-foreground",
                    )}
                  >
                    <span className="size-3 shrink-0 text-center opacity-70">#</span>
                    <span className="truncate">{c.title}</span>
                    {c.id === activeChatId && botActive && <BotRoleIconInline roleTemplate={bot.role_template} />}
                  </button>
                ))}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function roleSummaryText(roleTemplate: string): string {
  switch (roleTemplate) {
    case "chief":
      return t("Give me a target or goal and I will coordinate specialist bots to get it done.");
    case "recon":
      return t("I map attack surfaces, subdomains, ports and fingerprints.");
    case "vuln":
      return t("I verify vulnerabilities with PoCs and collect evidence.");
    case "intel":
      return t("I research OSINT, threat intel and exposed credentials.");
    case "report":
      return t("I summarize verified findings into structured reports.");
    default:
      return t("Send a message to start a conversation.");
  }
}

function BotRoleIconInline({ roleTemplate }: { roleTemplate: string }) {
  const Icon = botRoleIcon(roleTemplate);
  return <Icon className="text-muted-foreground ml-auto size-3 shrink-0" aria-hidden="true" />;
}

function formatChatRelativeTime(iso: string): string {
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return "";
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return t("{count} sec ago", { count: Math.max(1, diffSec) });
  const min = Math.floor(diffSec / 60);
  if (min < 60) return t("{count} min ago", { count: min });
  const hour = Math.floor(min / 60);
  if (hour < 24) return t("{count} hour ago", { count: hour });
  const day = Math.floor(hour / 24);
  if (day < 7) return t("{count} day ago", { count: day });
  const dt = new Date(ts);
  return `${dt.getMonth() + 1}/${dt.getDate()}`;
}
