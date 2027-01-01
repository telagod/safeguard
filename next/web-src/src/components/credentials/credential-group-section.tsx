"use client";

import * as React from "react";

import { ChevronDownIcon, Loader2Icon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { CredentialGroup, CredentialItem, CredentialsResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

import { formatGroupBreakdown, GROUP_META } from "./credential-meta";
import { CredentialRow } from "./credential-row";

const GROUP_PAGE_SIZE = 30;

export interface GroupRefreshHandle {
  refresh: () => Promise<void>;
  handleItemDeleted: (groupItemsCount: number) => void;
}

interface CredentialGroupSectionProps {
  group: CredentialGroup;
  expanded: boolean;
  onToggleExpand: () => void;
  category: string;
  provider: string;
  httpStatus: number | null;
  statusClass: string;
  query: string;
  hasActiveFilter: boolean;
  globalGroupCount: number;
  classCounts: Record<string, number>;
  expandedIds: Set<number>;
  onToggleItem: (id: number) => void;
  probingId: number | null;
  onProbe: (cred: CredentialItem) => void;
  onDelete: (cred: CredentialItem, group: CredentialGroup, onAfterDelete: () => Promise<void>) => void;
  onSelectProvider: (provider: string) => void;
  onMeta: (res: CredentialsResponse) => void;
  registerRefresh: (group: CredentialGroup, fn: (() => Promise<void>) | null) => void;
}

export function CredentialGroupSection({
  group,
  expanded,
  onToggleExpand,
  category,
  provider,
  httpStatus,
  statusClass,
  query,
  hasActiveFilter,
  globalGroupCount,
  classCounts,
  expandedIds,
  onToggleItem,
  probingId,
  onProbe,
  onDelete,
  onSelectProvider,
  onMeta,
  registerRefresh,
}: CredentialGroupSectionProps) {
  const meta = GROUP_META[group];
  const filterKey = `${category}:${provider}:${httpStatus ?? 0}:${statusClass}:${query}`;

  const [pageState, setPageState] = React.useState<{ key: string; page: number }>({
    key: filterKey,
    page: 0,
  });
  const page = pageState.key === filterKey ? pageState.page : 0;
  const setPage = React.useCallback(
    (next: number | ((prev: number) => number)) => {
      setPageState((prev) => {
        const cur = prev.key === filterKey ? prev.page : 0;
        const resolved = typeof next === "function" ? next(cur) : next;
        return { key: filterKey, page: Math.max(0, resolved) };
      });
    },
    [filterKey],
  );

  const offset = page * GROUP_PAGE_SIZE;
  // Use null scope when collapsed so useSnapshot does not fetch or poll this group.
  const scope = expanded ? `credentials:group:${group}:${filterKey}:${page}:${GROUP_PAGE_SIZE}` : null;
  const snap = useSnapshot(
    scope,
    (signal) =>
      api.credentials(
        {
          group,
          category,
          provider,
          httpStatus: httpStatus ?? undefined,
          statusClass,
          q: query,
          limit: GROUP_PAGE_SIZE,
          offset,
        },
        signal,
      ),
    15_000,
  );

  React.useEffect(() => {
    if (snap.value) onMeta(snap.value);
  }, [snap.value, onMeta]);

  React.useEffect(() => {
    if (!expanded) {
      registerRefresh(group, null);
      return;
    }
    registerRefresh(group, () => snap.refresh(true));
    return () => registerRefresh(group, null);
  }, [expanded, group, registerRefresh, snap.refresh]);

  const data = snap.value;
  const items = data?.items ?? [];
  const filteredTotal = data?.total;
  const [cachedFiltered, setCachedFiltered] = React.useState<{ key: string; total: number } | null>(null);
  React.useEffect(() => {
    if (filteredTotal !== undefined) {
      setCachedFiltered({ key: filterKey, total: filteredTotal });
    }
  }, [filterKey, filteredTotal]);

  const resolvedFilteredTotal =
    filteredTotal !== undefined ? filteredTotal : cachedFiltered?.key === filterKey ? cachedFiltered.total : undefined;
  const pageCount = Math.max(1, Math.ceil((filteredTotal ?? 0) / GROUP_PAGE_SIZE));
  const rangeStart = (filteredTotal ?? 0) === 0 ? 0 : offset + 1;
  const rangeEnd = (filteredTotal ?? 0) === 0 ? 0 : Math.min(offset + items.length, filteredTotal ?? 0);

  const breakdown = React.useMemo(() => formatGroupBreakdown(group, classCounts), [group, classCounts]);

  const handleDeleteClick = (cred: CredentialItem) => {
    onDelete(cred, group, async () => {
      if (items.length <= 1 && page > 0) {
        setPage((p) => p - 1);
      } else {
        await snap.refresh(true);
      }
    });
  };

  return (
    <section className="bg-card/40 overflow-hidden rounded-xl border">
      {/* Group header */}
      <button
        type="button"
        onClick={onToggleExpand}
        aria-expanded={expanded}
        className="hover:bg-muted/40 flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors"
      >
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <ChevronDownIcon
            className={cn(
              "text-muted-foreground size-4 shrink-0 transition-transform duration-150",
              !expanded && "-rotate-90",
            )}
          />
          <span className={cn("text-sm font-semibold", meta.accentClass)}>{t(meta.labelKey)}</span>
          <Badge variant="outline" className={cn("h-5 px-2 font-mono text-[11px] tabular-nums", meta.badgeClass)}>
            {hasActiveFilter && resolvedFilteredTotal !== undefined
              ? `${resolvedFilteredTotal} / ${globalGroupCount}`
              : globalGroupCount}
          </Badge>
          {!expanded && hasActiveFilter && resolvedFilteredTotal === undefined && (
            <span className="text-muted-foreground text-[11px]">{t("All vault")}</span>
          )}
          {expanded && snap.refreshing && <Loader2Icon className="text-muted-foreground size-3.5 animate-spin" />}
        </div>

        <div className="text-muted-foreground hidden min-w-0 items-center gap-2 truncate text-xs md:flex">
          {breakdown && <span className="truncate font-mono text-[11px]">{breakdown}</span>}
          {!expanded && <span className="shrink-0 text-[11px]">{t("Click to load")}</span>}
        </div>
      </button>

      {/* Group body */}
      {expanded && (
        <div className="grid min-w-0 grid-cols-1 gap-1.5 border-t p-2.5 [&>*]:min-w-0">
          {snap.error && (
            <div className="border-destructive/30 bg-destructive/10 text-destructive rounded-md border px-3 py-2 text-xs">
              {snap.error.message}
            </div>
          )}

          {!data && snap.refreshing && (
            <div className="grid gap-1.5">
              {[1, 2, 3].map((i) => (
                <Skeleton key={i} className="h-14 w-full rounded-lg" />
              ))}
            </div>
          )}
          {!(!data && snap.refreshing) && items.length === 0 && !snap.error && (
            <div className="text-muted-foreground py-6 text-center text-xs">
              {hasActiveFilter ? t("No matching credentials in this group") : t("No credentials in this group")}
            </div>
          )}
          {!(!data && snap.refreshing) && items.length > 0 && (
            <>
              <div className="grid min-w-0 grid-cols-1 gap-1.5 [&>*]:min-w-0">
                {items.map((cred) => (
                  <CredentialRow
                    key={cred.id}
                    cred={cred}
                    expanded={expandedIds.has(cred.id)}
                    probing={probingId === cred.id}
                    onToggle={() => onToggleItem(cred.id)}
                    onProbe={onProbe}
                    onDelete={handleDeleteClick}
                    onSelectProvider={onSelectProvider}
                  />
                ))}
              </div>

              {(filteredTotal ?? 0) > GROUP_PAGE_SIZE && (
                <div className="flex flex-wrap items-center justify-between gap-2 px-1 pt-1.5">
                  <p className="text-muted-foreground text-xs tabular-nums">
                    {t("Showing {from}–{to} of {total}", {
                      from: rangeStart,
                      to: rangeEnd,
                      total: filteredTotal ?? 0,
                    })}
                  </p>
                  <div className="flex items-center gap-1.5">
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={page <= 0 || snap.refreshing}
                      onClick={() => setPage((p) => p - 1)}
                    >
                      {t("Previous")}
                    </Button>
                    <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
                      {page + 1} / {pageCount}
                    </span>
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={page + 1 >= pageCount || snap.refreshing}
                      onClick={() => setPage((p) => p + 1)}
                    >
                      {t("Next")}
                    </Button>
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      )}
    </section>
  );
}
