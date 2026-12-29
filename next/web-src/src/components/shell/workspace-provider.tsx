"use client";

import * as React from "react";

import { usePathname, useRouter } from "next/navigation";

import {
  BellIcon,
  BotIcon,
  ListChecksIcon,
  MessageSquareIcon,
  PlayCircleIcon,
  PlusIcon,
  SearchIcon,
  Settings2Icon,
  ShieldCheckIcon,
} from "lucide-react";

import { ItemDetailDialog } from "@/components/chat/item-detail-dialog";
import { NewRunSheet } from "@/components/runs/new-run-sheet";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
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
import type { AgentItem, RunCard } from "@/lib/types";
import { commandNavItems, SETTINGS_TAB_LABELS } from "@/navigation/sidebar-items";

interface WorkspaceContextValue {
  openNewRun: () => void;
  openPalette: () => void;
  openApprovals: () => void;
  approvals: AgentItem[];
  approvalsCount: number;
  approvalsRefreshing: boolean;
  refreshApprovals: () => Promise<void>;
  openItem: (item: AgentItem) => void;
}

const WorkspaceContext = React.createContext<WorkspaceContextValue | null>(null);

export function useWorkspace() {
  const ctx = React.useContext(WorkspaceContext);
  if (!ctx) throw new Error("useWorkspace must be used within WorkspaceProvider");
  return ctx;
}

export function WorkspaceProvider({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const pathname = usePathname();

  const [newRunOpen, setNewRunOpen] = React.useState(false);
  const [paletteOpen, setPaletteOpen] = React.useState(false);
  const [selectedItemId, setSelectedItemId] = React.useState<string | null>(null);

  const botsSnap = useSnapshot("global:bots", (signal) => api.bots(signal), 20_000);
  const approvalsSnap = useSnapshot(
    "global:items:needs_you",
    (signal) => api.items("needs_you", undefined, signal),
    12_000,
  );
  const paletteRunsSnap = useSnapshot(paletteOpen ? "palette:runs" : null, (signal) => api.runs(signal), 15_000);

  const approvals = approvalsSnap.value?.items ?? [];
  const bots = botsSnap.value?.items ?? [];
  const selectedItem = approvals.find((it) => it.id === selectedItemId) ?? null;

  const openNewRun = React.useCallback(() => {
    setPaletteOpen(false);
    setNewRunOpen(true);
  }, []);

  const refreshApprovals = React.useCallback(() => approvalsSnap.refresh(true), [approvalsSnap.refresh]);

  const openItem = React.useCallback((item: AgentItem) => {
    setPaletteOpen(false);
    setSelectedItemId(item.id);
  }, []);

  const go = React.useCallback(
    (href: string) => {
      setPaletteOpen(false);
      router.push(href);
    },
    [router],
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
    () => ({
      openNewRun,
      openPalette: () => setPaletteOpen(true),
      openApprovals: () => go("/chat?items=approvals"),
      approvals,
      approvalsCount: approvals.length,
      approvalsRefreshing: approvalsSnap.refreshing,
      refreshApprovals,
      openItem,
    }),
    [openNewRun, go, approvals, approvalsSnap.refreshing, refreshApprovals, openItem],
  );

  const recentRuns: RunCard[] = (paletteRunsSnap.value?.items ?? []).slice(0, 8);

  return (
    <WorkspaceContext.Provider value={ctx}>
      {children}

      <NewRunSheet
        open={newRunOpen}
        onOpenChange={setNewRunOpen}
        onCreated={() => {
          setNewRunOpen(false);
        }}
      />

      <ItemDetailDialog
        item={selectedItem}
        bots={bots}
        open={selectedItem !== null}
        onOpenChange={(o) => {
          if (!o) setSelectedItemId(null);
        }}
        onItemChanged={() => {
          void refreshApprovals();
        }}
      />

      <CommandDialog open={paletteOpen} onOpenChange={setPaletteOpen} className="sm:max-w-xl">
        <CommandInput placeholder={t("Search pages, bots, runs, or type a command…")} />
        <CommandList className="max-h-[60dvh]">
          <CommandEmpty>{t("No matching results.")}</CommandEmpty>

          <CommandGroup heading={t("Quick actions")}>
            <CommandItem value={`new-run ${t("New run")} ${t("Create task")}`} onSelect={openNewRun}>
              <PlusIcon />
              <span>{t("New run")}</span>
            </CommandItem>
            <CommandItem
              value={`approvals ${t("Approvals")} ${t("Pending approvals")}`}
              onSelect={() => go("/chat?items=approvals")}
            >
              <ShieldCheckIcon />
              <span>{t("Review pending approvals")}</span>
              {approvals.length > 0 && (
                <Badge variant="secondary" className="ml-auto font-mono text-[10px]">
                  {approvals.length}
                </Badge>
              )}
            </CommandItem>
            <CommandItem value={`chat ${t("Open chat")}`} onSelect={() => go("/chat")}>
              <MessageSquareIcon />
              <span>{t("Talk to a Bot")}</span>
            </CommandItem>
          </CommandGroup>

          {approvals.length > 0 && (
            <>
              <CommandSeparator />
              <CommandGroup heading={t("Pending approvals")}>
                {approvals.slice(0, 5).map((item) => (
                  <CommandItem
                    key={item.id}
                    value={`approval-${item.id} #${item.number} ${item.title}`}
                    onSelect={() => openItem(item)}
                  >
                    <ShieldCheckIcon className="text-amber-500" />
                    <span className="truncate">
                      #{item.number} {item.title}
                    </span>
                  </CommandItem>
                ))}
              </CommandGroup>
            </>
          )}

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
                  {item.id === "chat" && approvals.length > 0 && (
                    <Badge
                      variant="secondary"
                      className="ml-auto font-mono text-[10px] text-amber-600 dark:text-amber-400"
                    >
                      {approvals.length}
                    </Badge>
                  )}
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
            {pathname === "/" ? t("Overview") : t("Command Palette")}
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
