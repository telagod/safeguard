"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowUpRightIcon, ChevronLeftIcon, ChevronRightIcon } from "lucide-react";

import { FindingRetestPanel } from "@/components/finding-retest-panel";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Finding } from "@/lib/types";

import { initialRetestsTabState, PAGE_SIZE, retestsTabReducer } from "../_state/retests-tab.reducer";

function findingLabel(finding: Finding) {
  return finding.name?.trim() || finding.vulnclass.trim() || t("Uncategorized");
}

export function RetestsTab({ taskId }: { taskId: string }) {
  const [state, dispatch] = React.useReducer(retestsTabReducer, initialRetestsTabState);
  const { selectedId, refreshVersion } = state;
  const { page } = state.pagination;
  const { data, error } = state.list;
  const refresh = React.useCallback(() => dispatch({ type: "refreshRequested" }), []);

  // Only this task's own findings, including those without graph nodes.
  // Fetch history only for the selection, and wait for each poll to finish.
  React.useEffect(() => {
    let disposed = false;
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        const result = await api.findingsPage({ task: taskId, page, pageSize: PAGE_SIZE, sort: "time" });
        if (disposed) return;
        const lastPage = Math.max(1, Math.ceil(result.total / PAGE_SIZE));
        if (page > lastPage) {
          dispatch({ type: "pagination/pageChanged", page: lastPage });
          return;
        }
        dispatch({ type: "pageLoaded", data: result });
      } catch (e) {
        if (!disposed) dispatch({ type: "loadFailed", error: (e as Error).message });
      } finally {
        if (!disposed) timer = setTimeout(() => void load(), 3000);
      }
    }
    void refreshVersion; // Refresh triage immediately after a retest completes.
    void load();
    return () => {
      disposed = true;
      clearTimeout(timer);
    };
  }, [taskId, page, refreshVersion]);

  const loaded = data?.page === page;
  const findings = loaded ? data.items : [];
  const selected = findings.find((finding) => finding.id === selectedId);

  return (
    <div className="@container/retests flex flex-col gap-4">
      {error ? (
        <Alert variant="destructive">
          <AlertDescription>
            {t("Failed to load task weaknesses: {error}", { error })}
            <Button variant="outline" size="sm" onClick={refresh}>
              {t("Retry")}
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}
      <div className="grid @3xl/retests:grid-cols-[minmax(15rem,20rem)_minmax(0,1fr)] items-start gap-4">
        <section className="min-w-0 space-y-3 @3xl/retests:border-r border-b @3xl/retests:border-b-0 @3xl/retests:pr-4 pb-4">
          <div className="space-y-1">
            <h2 className="font-medium text-sm">
              {t("Select a weakness")}
              {data ? ` · ${data.total}` : ""}
            </h2>
            <p className="text-muted-foreground text-xs">
              {t("View retest history for this task's weaknesses, or start a new retest.")}
            </p>
          </div>
          <div className="flex @3xl/retests:max-h-[60dvh] max-h-[28dvh] flex-col overflow-y-auto">
            {!loaded && !error ? <Skeleton className="h-24 w-full" /> : null}
            {findings.map((finding, index) => (
              <React.Fragment key={finding.id}>
                {index > 0 ? <Separator className="my-1" /> : null}
                <Button
                  variant={finding.id === selectedId ? "secondary" : "ghost"}
                  className="h-auto w-full shrink-0 flex-col items-start gap-2 whitespace-normal py-3 text-left"
                  aria-label={t("Select weakness: {name}", { name: findingLabel(finding) })}
                  aria-pressed={finding.id === selectedId}
                  onClick={() => dispatch({ type: "findingSelected", id: finding.id })}
                >
                  <span className="line-clamp-2 max-w-full [overflow-wrap:anywhere]">{findingLabel(finding)}</span>
                  <span className="flex flex-wrap items-center gap-2">
                    <StatusBadge domain="severity" value={finding.severity} dot />
                    <StatusBadge domain="finding" value={finding.status} dot />
                  </span>
                </Button>
              </React.Fragment>
            ))}
            {loaded && findings.length === 0 ? (
              <Empty>
                <EmptyHeader>
                  <EmptyTitle>{t("No weaknesses to retest")}</EmptyTitle>
                  <EmptyDescription>
                    {t("Once this task discovers weaknesses, you can manually start a retest here.")}
                  </EmptyDescription>
                </EmptyHeader>
              </Empty>
            ) : null}
          </div>
          {data && data.total > PAGE_SIZE ? (
            <div className="flex items-center justify-between gap-2">
              <Button
                variant="outline"
                size="icon-sm"
                aria-label={t("Previous page of weaknesses")}
                disabled={page === 1}
                onClick={() => dispatch({ type: "pagination/pageChanged", page: page - 1 })}
              >
                <ChevronLeftIcon />
              </Button>
              <span className="text-muted-foreground text-xs">
                {t("Page {page} / {total}", { page, total: Math.ceil(data.total / PAGE_SIZE) })}
              </span>
              <Button
                variant="outline"
                size="icon-sm"
                aria-label={t("Next page of weaknesses")}
                disabled={page * PAGE_SIZE >= data.total}
                onClick={() => dispatch({ type: "pagination/pageChanged", page: page + 1 })}
              >
                <ChevronRightIcon />
              </Button>
            </div>
          ) : null}
        </section>
        {selected ? (
          <div className="flex min-w-0 flex-col gap-4">
            <div className="flex flex-col gap-2">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <h2 className="min-w-0 flex-1 break-words font-medium">{findingLabel(selected)}</h2>
                <Button asChild variant="ghost" size="sm">
                  <Link
                    href={`/function/findings/detail?id=${encodeURIComponent(selected.finding_id || selected.id)}&from_task=${encodeURIComponent(taskId)}`}
                  >
                    {t("Weakness details")} <ArrowUpRightIcon data-icon="inline-end" />
                  </Link>
                </Button>
              </div>
              <p className="line-clamp-3 break-words text-muted-foreground text-sm">{selected.summary}</p>
            </div>
            <FindingRetestPanel
              key={selected.id}
              findingId={selected.finding_id || selected.id}
              findingName={findingLabel(selected)}
              onCompleted={refresh}
            />
          </div>
        ) : null}
      </div>
    </div>
  );
}
