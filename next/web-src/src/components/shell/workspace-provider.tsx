"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import {
  BellIcon,
  BotIcon,
  ListChecksIcon,
  MessageSquareIcon,
  PlayCircleIcon,
  SearchIcon,
  Settings2Icon,
  ShieldAlertIcon,
} from "lucide-react";

import { toast } from "sonner";

import { StatusBadge } from "@/components/status-badge";
import {
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from "@/components/ui/command";
import { Kbd } from "@/components/ui/kbd";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { BotInfo, RunCard } from "@/lib/types";
import { commandNavItems, SETTINGS_TAB_LABELS } from "@/navigation/sidebar-items";

interface WorkspaceContextValue {
  openPalette: () => void;
  instructBot: (text: string, botRef?: string) => Promise<boolean>;
  instructing: boolean;
}

const WorkspaceContext = React.createContext<WorkspaceContextValue | null>(null);

export function useWorkspace() {
  const ctx = React.useContext(WorkspaceContext);
  if (!ctx) throw new Error("useWorkspace must be used within WorkspaceProvider");
  return ctx;
}

export function WorkspaceProvider({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const [paletteOpen, setPaletteOpen] = React.useState(false);
  const [instructing, setInstructing] = React.useState(false);

  const paletteRunsSnap = useSnapshot(paletteOpen ? "palette:runs" : null, (signal) => api.runs(signal), 15_000);
  const botsSnap = useSnapshot(paletteOpen ? "palette:bots" : null, (signal) => api.bots(signal), 30_000);

  const go = React.useCallback(
    (href: string) => {
      setPaletteOpen(false);
      router.push(href);
    },
    [router],
  );

  const instructBot = React.useCallback(
    async (text: string, botRef?: string): Promise<boolean> => {
      const clean = text.trim();
      if (!clean || instructing) return false;
      setInstructing(true);
      try {
        let target = botRef;
        if (!target) {
          const res = await api.bots().catch(() => null);
          target = res?.chief_id || res?.items?.find((b) => b.is_chief)?.id || "chief";
        }
        const detail = await api.botDetail(target).catch(() => null);
        const chatId = detail?.bot.home_chat_id || "";
        await api.sendBotMessage(target, clean, chatId || undefined);
        router.push(`/chat?bot=${encodeURIComponent(target)}`);
        return true;
      } catch (err) {
        toast.error((err as Error).message || t("Failed to send instruction to Bot"));
        return false;
      } finally {
        setInstructing(false);
      }
    },
    [router, instructing],
  );

  React.useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const ctx = React.useMemo<WorkspaceContextValue>(
    () => ({ openPalette: () => setPaletteOpen(true), instructBot, instructing }),
    [instructBot, instructing],
  );

  const recentRuns: RunCard[] = (paletteRunsSnap.value?.items ?? []).slice(0, 8);
  const bots: BotInfo[] = botsSnap.value?.items ?? [];

  return (
    <WorkspaceContext.Provider value={ctx}>
      {children}

      <CommandDialog open={paletteOpen} onOpenChange={setPaletteOpen} className="sm:max-w-xl">
        <CommandInput placeholder={t("搜索页面、Bot 或任务…")} />
        <CommandList className="max-h-[60dvh]">
          <CommandEmpty>{t("No matching results.")}</CommandEmpty>

          <CommandGroup heading={t("Quick actions")}>
            <CommandItem value={`chat ${t("Talk to a Bot")} ${t("Open chat")}`} onSelect={() => go("/chat")}>
              <MessageSquareIcon />
              <span>{t("Talk to a Bot")}</span>
            </CommandItem>
            <CommandItem value={`findings ${t("Findings")} 漏洞库`} onSelect={() => go("/findings")}>
              <ShieldAlertIcon />
              <span>{t("查看全部漏洞发现")}</span>
            </CommandItem>
          </CommandGroup>

          <CommandSeparator />
          <CommandGroup heading={t("Navigation")}>
            {commandNavItems.map((item) => {
              const Icon = item.icon;
              return (
                <CommandItem
                  key={item.id}
                  value={`${item.url} ${item.title} ${(item.keywords ?? []).join(" ")}`}
                  onSelect={() => go(item.url)}
                >
                  <Icon />
                  <span>{item.title}</span>
                </CommandItem>
              );
            })}
          </CommandGroup>

          <CommandSeparator />
          <CommandGroup heading={t("Jump to section")}>
            <CommandItem
              value={`queue ${t("Queue")} ${t("Scheduler & queue")}`}
              onSelect={() => go("/system?tab=queue")}
            >
              <ListChecksIcon />
              <span>{t("Scheduler & queue")}</span>
            </CommandItem>
            {Object.entries(SETTINGS_TAB_LABELS)
              .filter(([key]) => key !== "overview")
              .map(([key, label]) => (
                <CommandItem
                  key={key}
                  value={`settings-${key} ${label} ${t("Settings")}`}
                  onSelect={() => go(`/settings?tab=${key}`)}
                >
                  {key === "notifications" ? <BellIcon /> : <Settings2Icon />}
                  <span className="text-muted-foreground text-xs">{t("Settings")} /</span>
                  <span>{label}</span>
                </CommandItem>
              ))}
          </CommandGroup>

          {bots.length > 0 && (
            <>
              <CommandSeparator />
              <CommandGroup heading={t("Bots")}>
                {bots.map((bot) => (
                  <CommandItem
                    key={bot.id}
                    value={`bot-${bot.id} ${bot.name} ${bot.title} @${bot.name}`}
                    onSelect={() => go(`/chat?bot=${encodeURIComponent(bot.id)}`)}
                  >
                    <BotIcon />
                    <span className="truncate">{bot.title}</span>
                    <span className="text-muted-foreground font-mono text-xs">@{bot.name}</span>
                  </CommandItem>
                ))}
              </CommandGroup>
            </>
          )}

          {recentRuns.length > 0 && (
            <>
              <CommandSeparator />
              <CommandGroup heading={t("Recent runs")}>
                {recentRuns.map((run) => (
                  <CommandItem
                    key={run.id}
                    value={`run-${run.id} #${run.run_seq} ${run.target} ${run.objective ?? ""}`}
                    onSelect={() => go(`/runs/detail?id=${encodeURIComponent(run.id)}`)}
                  >
                    <PlayCircleIcon />
                    <span className="truncate font-mono text-xs">{run.target}</span>
                    <StatusBadge domain="task" value={run.status} className="ml-auto" />
                  </CommandItem>
                ))}
              </CommandGroup>
            </>
          )}
        </CommandList>
        <div className="text-muted-foreground flex items-center justify-between border-t px-3 py-2 text-[11px]">
          <span className="flex items-center gap-1.5">
            <SearchIcon className="size-3" />
            {t("Command Palette")}
          </span>
          <span className="flex items-center gap-1">
            <Kbd>↑↓</Kbd> {t("Navigate")}
            <Kbd className="ml-2">↵</Kbd> {t("Open")}
            <Kbd className="ml-2">esc</Kbd>
          </span>
        </div>
      </CommandDialog>
    </WorkspaceContext.Provider>
  );
}
