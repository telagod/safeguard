"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import { Bug, MessageSquare, Network, Search, Sparkles, Target } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Command, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { t } from "@/i18n";
import { ApiError, http } from "@/lib/api";
import { auth } from "@/lib/auth";
import { updateQuery } from "@/lib/navigation";
import { taskAssetTypeLabel } from "@/lib/task-assets";
import { hitHref, isSearchShortcut, type NavigationHit, searchPath } from "@/navigation/sidebar/links";
import { auditItems, auditTitle, primaryItems, relatedItems, settingsItems } from "@/navigation/sidebar/sidebar-items";
import { useCompanyStore } from "@/stores/company/company-store";

const placeholder = t("Search pages, tasks, findings and assets…");
const pages = [
  {
    title: t("Primary navigation"),
    items: primaryItems,
    aliases: [t("Overview"), t("Engagements")],
  },
  { title: t("Engagements"), items: relatedItems, aliases: [] },
  { title: auditTitle, items: auditItems.filter((item) => item.id !== "approvals"), aliases: [t("Evidence")] },
  {
    title: t("System Settings"),
    items: settingsItems,
    aliases: [t("AI & Tools"), t("Guardrails"), t("Administration")],
  },
];

const sections = [
  { kind: "task", title: t("Tasks"), icon: Target },
  { kind: "finding", title: t("Findings"), icon: Bug },
  { kind: "asset", title: t("Assets"), icon: Network },
  { kind: "conversation", title: t("Conversations"), icon: MessageSquare },
];

type Result = { path: string; hits: NavigationHit[]; error?: string };

function useSearchResults(path: string | null) {
  const [result, setResult] = React.useState<Result>();
  const [attempt, setAttempt] = React.useState(0);
  const retry = () => {
    setResult(undefined);
    setAttempt((n) => n + 1);
  };

  React.useEffect(() => {
    void attempt;
    if (!path) return;
    const controller = new AbortController();
    const { signal } = controller;
    // Keep identity out of React state, keys, URLs and logs. The shared HTTP
    // client supplies authentication. A late reply must belong to this login.
    const session = auth.getToken();
    const current = () => !signal.aborted && session !== null && session === auth.getToken();
    let timeout: number | undefined;
    const timer = window.setTimeout(async () => {
      if (!current()) return;
      timeout = window.setTimeout(() => {
        if (current()) setResult({ path, hits: [], error: t("Record search is unavailable.") });
        controller.abort();
      }, 8000);
      try {
        const { items } = await http<{ items: NavigationHit[] }>(path, { signal, cache: "no-store" });
        if (!current()) return;
        if (
          !Array.isArray(items) ||
          items.length > 12 ||
          items.some((item) => !item || typeof item.label !== "string" || !hitHref(item))
        ) {
          throw new Error("Invalid search results");
        }
        setResult({ path, hits: items });
      } catch (error) {
        if (!current()) return;
        const forbidden = error instanceof ApiError && error.status === 403;
        setResult({
          path,
          hits: [],
          error: forbidden ? t("You do not have permission to search records.") : t("Record search is unavailable."),
        });
      } finally {
        window.clearTimeout(timeout);
      }
    }, 250);
    return () => {
      window.clearTimeout(timer);
      window.clearTimeout(timeout);
      controller.abort();
    };
  }, [attempt, path]);

  // Hide stale data during render, before the previous effect cleans up.
  return { result: result?.path === path ? result : undefined, retry, clear: () => setResult(undefined) };
}

function SearchContents({ close }: { close: () => void }) {
  const router = useRouter();
  const companyID = useCompanyStore((s) => s.companyId);
  const companyName = useCompanyStore((s) => s.companyName);
  const [query, setQuery] = React.useState("");
  const [composing, setComposing] = React.useState(false);
  const rawQuery = query.trim();
  const doMode = rawQuery.startsWith(">");
  const doText = doMode ? rawQuery.slice(1).trim() : "";
  const term = rawQuery.toLowerCase();
  const path = composing || doMode ? null : searchPath(query, companyID);
  const { result, retry, clear } = useSearchResults(path);

  const navigate = (href: string) => {
    close();
    if (useCompanyStore.getState().companyId !== companyID) return;
    // Same-page asset links also need to notify the history-backed filters.
    if (href.startsWith("/function/assets?") && window.location.pathname.replace(/\/+$/, "") === "/function/assets") {
      const params = new URL(href, window.location.origin).searchParams;
      updateQuery({ tab: params.get("tab"), asset_id: params.get("asset_id") });
    } else {
      router.push(href);
    }
  };

  const groups = pages.map(({ title, items, aliases }) => ({
    title,
    items: items.filter((item) => {
      const words = [title, ...aliases, item.title, item.id, item.url, ...(item.aliases ?? [])].join(" ").toLowerCase();
      return term.split(/\s+/).every((word) => words.includes(word));
    }),
  }));
  const empty = !doMode && !groups.some((group) => group.items.length) && !result?.hits.length;
  const pending = !!path && !result;
  let status = t("↑↓ Navigate · Enter Open · Esc Close");
  if (doMode) status = t("Enter a batch request and press Enter to plan it with AI");
  else if (result?.error) status = result.error;
  else if (pending) status = t("Searching…");
  else if (term && !path && !composing) {
    status =
      Array.from(term).length < 2
        ? t("Type at least two characters or #ID to search records.")
        : t("Record search is unavailable.");
  } else if (empty && !composing) status = t("No results found.");

  return (
    <>
      <Command label={t("Search")} shouldFilter={false} vimBindings={false} loop className="h-auto">
        <div className="pr-10">
          <CommandInput
            placeholder={placeholder}
            value={query}
            maxLength={80}
            autoComplete="off"
            spellCheck={false}
            onCompositionStart={() => {
              clear();
              setComposing(true);
            }}
            onCompositionEnd={() => setComposing(false)}
            onValueChange={(value) => {
              if (value.trim() !== query.trim()) clear();
              setQuery(value);
            }}
          />
        </div>
        <CommandList className="max-h-[min(50dvh,24rem)]" aria-busy={pending}>
          {doMode && (
            <CommandGroup heading={t("Batch actions")}>
              <CommandItem
                value="ai-plan"
                disabled={!doText}
                onSelect={() => {
                  if (!doText) return;
                  window.dispatchEvent(new CustomEvent("safeguard:ai-plan", { detail: { utterance: doText } }));
                  close();
                }}
              >
                <Sparkles aria-hidden="true" className="text-primary" />
                <span className="min-w-0 flex-1 truncate">
                  {doText ? t("Plan with AI: {text}", { text: doText }) : t("Type a request after >")}
                </span>
              </CommandItem>
              {!doText && (
                <p className="px-2 py-1.5 text-muted-foreground text-xs">
                  {t("Example: > archive stale conversations with no findings")}
                </p>
              )}
            </CommandGroup>
          )}
          {!doMode &&
            groups.map(({ title, items }) =>
              items.length ? (
                <CommandGroup key={title} heading={title}>
                  {items.map((item) => (
                    <CommandItem key={item.id} value={item.id} onSelect={() => navigate(item.url)}>
                      <item.icon aria-hidden="true" className="text-muted-foreground" />
                      <span className="truncate">{item.title}</span>
                    </CommandItem>
                  ))}
                </CommandGroup>
              ) : null,
            )}
          {!doMode &&
            sections.map(({ kind, title, icon: Icon }) => {
              const hits = result?.hits.filter((hit) => hit.kind === kind);
              if (!hits?.length) return null;
              return (
                <CommandGroup key={kind} heading={title}>
                  {hits.map((hit) => (
                    <CommandItem
                      key={hit.id}
                      value={`${kind}-${hit.id}`}
                      onSelect={() => {
                        const href = hitHref(hit);
                        if (href) navigate(href);
                      }}
                    >
                      <Icon aria-hidden="true" className="text-muted-foreground" />
                      <span className="min-w-0 flex-1 truncate">{hit.label || title}</span>
                      <span className="max-w-36 truncate text-muted-foreground text-xs tabular-nums">
                        {hit.kind === "asset" && hit.asset_type && `${taskAssetTypeLabel(hit.asset_type)} · `}#{hit.id}
                      </span>
                    </CommandItem>
                  ))}
                </CommandGroup>
              );
            })}
        </CommandList>
      </Command>
      <div className="flex min-h-10 items-center justify-between gap-3 border-t px-2 py-1.5 text-muted-foreground text-xs">
        <span role="status" aria-live="polite">
          {status}
        </span>
        {result?.error ? (
          <Button type="button" variant="outline" size="sm" onClick={retry}>
            {t("Retry")}
          </Button>
        ) : (
          <span className="max-w-36 truncate">
            {companyID === null ? t("All companies") : companyName || t("Company")}
          </span>
        )}
      </div>
    </>
  );
}

export function SearchDialog({ hideTrigger = false }: { hideTrigger?: boolean }) {
  const [open, setOpen] = React.useState(false);
  const [mac, setMac] = React.useState(false);

  React.useEffect(() => {
    setMac(/Mac|iPhone|iPad/.test(window.navigator.platform));
    const keydown = (event: KeyboardEvent) => {
      if (!isSearchShortcut(event)) return;
      event.preventDefault();
      setOpen((value) => !value);
    };
    document.addEventListener("keydown", keydown);
    return () => document.removeEventListener("keydown", keydown);
  }, []);

  React.useEffect(() => {
    if (!open) return;
    const close = () => setOpen(false);
    const onStorage = (event: StorageEvent) => {
      if (!event.key || event.key === "safeguard_token" || event.key === "safeguard-active-company") close();
    };
    const unsubscribe = useCompanyStore.subscribe((state, previous) => {
      if (state.companyId !== previous.companyId) close();
    });
    window.addEventListener("storage", onStorage);
    window.addEventListener("pagehide", close);
    window.addEventListener("popstate", close);
    return () => {
      unsubscribe();
      window.removeEventListener("storage", onStorage);
      window.removeEventListener("pagehide", close);
      window.removeEventListener("popstate", close);
    };
  }, [open]);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      {!hideTrigger && (
        <DialogTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-label={t("Search")}
            aria-keyshortcuts="Meta+K Control+K Meta+J Control+J"
            className="h-8 gap-2 px-2 font-normal text-muted-foreground hover:text-foreground"
          >
            <Search data-icon="inline-start" />
            <span className="hidden sm:inline">{t("Search")}</span>
            <kbd className="hidden h-5 select-none items-center rounded border px-1.5 text-[11px] sm:inline-flex">
              {mac ? "⌘ K" : "Ctrl K"}
            </kbd>
          </Button>
        </DialogTrigger>
      )}
      <DialogContent className="top-[10dvh] translate-y-0 gap-0 overflow-hidden p-0 sm:top-[18dvh] sm:max-w-lg">
        <DialogTitle className="sr-only">{t("Search")}</DialogTitle>
        <DialogDescription className="sr-only">{placeholder}</DialogDescription>
        {open && <SearchContents close={() => setOpen(false)} />}
      </DialogContent>
    </Dialog>
  );
}
