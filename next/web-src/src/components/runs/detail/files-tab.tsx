"use client";

import * as React from "react";

import {
  ArchiveIcon,
  Code2Icon,
  DownloadIcon,
  ExternalLinkIcon,
  EyeIcon,
  FileCode2Icon,
  FileTextIcon,
  FolderArchiveIcon,
  HardDriveIcon,
  Loader2Icon,
  PackageIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { Markdown } from "@/components/markdown";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api, downloadRunFile } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import { httpHref } from "@/lib/http-href";
import { formatRelativeTime } from "@/lib/time";
import type { RunFileContent, RunFileEntry, RunFileTier } from "@/lib/types";
import { cn } from "@/lib/utils";

const TIER_FILTERS = ["all", "L1", "L2", "L3"] as const;
type TierFilter = (typeof TIER_FILTERS)[number];

const MAX_TEXT_VIEW_BYTES = 2 * 1024 * 1024;

function tierBadgeClass(tier: RunFileTier): string {
  switch (tier) {
    case "L1":
      return "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-300";
    case "L2":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "L3":
      return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
  }
}

function tierHeaderLabel(tier: RunFileTier): { title: string; policy: string } {
  switch (tier) {
    case "L1":
      return { title: t("L1 Core records"), policy: t("Never deleted") };
    case "L2":
      return { title: t("L2 Scripts & notes"), policy: t("Long-term retention") };
    case "L3":
      return { title: t("L3 Large files"), policy: t("Priority cleanup target") };
  }
}

function fileKindLabel(kind: string): string {
  switch (kind) {
    case "report":
      return t("Report");
    case "session":
      return t("Session");
    case "note":
      return t("Notes");
    case "poc":
      return t("PoC script");
    case "secrets":
      return t("Secrets");
    case "archive":
      return t("Archive");
    case "source":
      return t("Source code");
    case "download":
      return t("Download");
    default:
      return t("Other");
  }
}

export function FilesTab({ runId }: { runId: string }) {
  const [tierFilter, setTierFilter] = React.useState<TierFilter>("all");
  const [searchInput, setSearchInput] = React.useState("");
  const [pocOnly, setPocOnly] = React.useState(false);

  const [exportingZip, setExportingZip] = React.useState(false);
  const [downloadingPath, setDownloadingPath] = React.useState<string | null>(null);

  const [selectedFile, setSelectedFile] = React.useState<RunFileEntry | null>(null);
  const [contentData, setContentData] = React.useState<RunFileContent | null>(null);
  const [contentLoading, setContentLoading] = React.useState(false);
  const [contentError, setContentError] = React.useState("");
  const [mdMode, setMdMode] = React.useState<"preview" | "raw">("preview");

  const snap = useSnapshot(`run:files:${runId}`, (signal) => api.runFiles(runId, signal), 10_000);
  const items = snap.value?.items ?? [];
  const workDirBytes = snap.value?.work_dir_bytes ?? 0;
  const archiveBytes = snap.value?.archive_bytes ?? 0;

  React.useEffect(() => {
    if (!selectedFile) {
      setContentData(null);
      setContentError("");
      return;
    }
    const ctl = new AbortController();
    setContentLoading(true);
    setContentError("");
    setContentData(null);
    setMdMode(selectedFile.path.toLowerCase().endsWith(".md") ? "preview" : "raw");
    api
      .runFileContent(runId, selectedFile.path, ctl.signal)
      .then((res) => {
        if (!ctl.signal.aborted) setContentData(res);
      })
      .catch((err) => {
        if (!ctl.signal.aborted) setContentError((err as Error).message);
      })
      .finally(() => {
        if (!ctl.signal.aborted) setContentLoading(false);
      });
    return () => ctl.abort();
  }, [runId, selectedFile]);

  const query = searchInput.trim().toLowerCase();
  const filtered = React.useMemo(() => {
    return items.filter((entry) => {
      if (tierFilter !== "all" && entry.tier !== tierFilter) return false;
      if (pocOnly) {
        const lowerPath = entry.path.toLowerCase();
        const isPoc = entry.kind === "poc" || lowerPath.includes("poc");
        if (!isPoc) return false;
      }
      if (!query) return true;
      const hay = [entry.path, entry.name, entry.kind, entry.source_url].filter(Boolean).join("\n").toLowerCase();
      return hay.includes(query);
    });
  }, [items, tierFilter, pocOnly, query]);

  const grouped = React.useMemo(() => {
    const groups: Record<RunFileTier, RunFileEntry[]> = { L1: [], L2: [], L3: [] };
    for (const entry of filtered) {
      if (entry.tier === "L1" || entry.tier === "L2" || entry.tier === "L3") {
        groups[entry.tier].push(entry);
      } else {
        groups.L2.push(entry);
      }
    }
    return (["L1", "L2", "L3"] as RunFileTier[]).filter((tier) => groups[tier].length > 0).map((tier) => ({
      tier,
      entries: groups[tier],
    }));
  }, [filtered]);

  async function handleExportZip() {
    setExportingZip(true);
    try {
      await downloadRunFile(runId, "");
      toast.success(t("Key bundle download started"));
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setExportingZip(false);
    }
  }

  async function handleDownloadFile(entry: RunFileEntry) {
    setDownloadingPath(entry.path);
    try {
      await downloadRunFile(runId, entry.path);
      toast.success(t("Download started: {name}", { name: entry.name }));
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setDownloadingPath(null);
    }
  }

  const isMarkdown = Boolean(selectedFile?.path.toLowerCase().endsWith(".md"));

  if (!snap.value && snap.refreshing) {
    return (
      <div className="grid gap-3">
        <Skeleton className="h-12 w-full rounded-lg" />
        <Skeleton className="h-44 w-full rounded-xl" />
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      {snap.error && (
        <Alert variant="destructive">
          <AlertDescription>{snap.error.message}</AlertDescription>
        </Alert>
      )}

      {/* Top toolbar */}
      <Card size="sm" className="shadow-none">
        <CardContent className="grid gap-3 px-4 py-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-3 text-xs">
              <div className="inline-flex items-center gap-1.5">
                <HardDriveIcon className="text-muted-foreground size-3.5" />
                <span className="text-muted-foreground">{t("work/ usage")}:</span>
                <span className="font-mono font-medium">{formatBytes(workDirBytes)}</span>
              </div>
              <div className="inline-flex items-center gap-1.5">
                <ArchiveIcon className="text-blue-600 size-3.5 dark:text-blue-400" />
                <span className="text-muted-foreground">{t("Archive usage")}:</span>
                <span className="font-mono font-medium">{formatBytes(archiveBytes)}</span>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" size="sm" disabled={exportingZip} onClick={() => void handleExportZip()}>
                {exportingZip ? <Loader2Icon className="animate-spin" /> : <FolderArchiveIcon />}
                {exportingZip ? t("Packaging…") : t("Download key bundle (.zip)")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={snap.refreshing}
                onClick={() => void snap.refresh(true)}
              >
                <RefreshCwIcon className={cn(snap.refreshing && "animate-spin")} />
                {t("Refresh")}
              </Button>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-52 flex-1">
              <SearchIcon className="text-muted-foreground absolute top-2.5 left-2.5 size-4" />
              <Input
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t("Filter files by path, type, or source URL…")}
                className="h-8 pl-8 text-xs"
              />
            </div>

            <div className="flex flex-wrap items-center gap-1 rounded-lg border p-0.5">
              {TIER_FILTERS.map((tf) => (
                <button
                  key={tf}
                  type="button"
                  onClick={() => setTierFilter(tf)}
                  className={cn(
                    "rounded-md px-2.5 py-1 text-xs font-medium transition-colors",
                    tierFilter === tf
                      ? "bg-primary text-primary-foreground"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {tf === "all" ? t("All") : tierHeaderLabel(tf).title}
                </button>
              ))}
            </div>

            <div className="flex items-center gap-2 rounded-lg border px-2.5 py-1.5">
              <Switch id="files-poc-only" size="sm" checked={pocOnly} onCheckedChange={setPocOnly} />
              <Label htmlFor="files-poc-only" className="cursor-pointer text-xs">
                {t("PoC only")}
              </Label>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* File groups */}
      {items.length === 0 ? (
        <Empty className="bg-card border py-12">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <FileTextIcon />
            </EmptyMedia>
            <EmptyTitle>{t("No files recorded yet")}</EmptyTitle>
            <EmptyDescription>
              {t("Reports, PoC scripts, notes, secrets, and sandbox artifacts for this run appear here.")}
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : grouped.length === 0 ? (
        <Empty className="bg-card border py-10">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <SearchIcon />
            </EmptyMedia>
            <EmptyTitle>{t("No matching files")}</EmptyTitle>
            <EmptyDescription>{t("Try clearing the tier filter, search query, or PoC-only toggle.")}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <div className="grid gap-4">
          {grouped.map(({ tier, entries }) => {
            const meta = tierHeaderLabel(tier);
            return (
              <div key={tier} className="grid gap-2">
                <div className="flex flex-wrap items-center gap-2 px-1">
                  <Badge variant="outline" className={cn("font-mono text-[11px]", tierBadgeClass(tier))}>
                    {tier}
                  </Badge>
                  <span className="text-sm font-medium">{meta.title}</span>
                  <span className="text-muted-foreground inline-flex items-center gap-1 text-xs">
                    {tier === "L1" && <ShieldCheckIcon className="text-blue-600 size-3.5 dark:text-blue-400" />}
                    {meta.policy}
                  </span>
                  <Badge variant="secondary" className="ml-auto font-mono text-[11px]">
                    {entries.length}
                  </Badge>
                </div>

                <Card size="sm" className="shadow-none">
                  <CardContent className="divide-y p-0">
                    {entries.map((entry) => {
                      const canView = !entry.cleaned && entry.is_text && entry.size < MAX_TEXT_VIEW_BYTES;
                      const isDownloading = downloadingPath === entry.path;
                      const safeSourceHref = httpHref(entry.source_url);
                      return (
                        <div
                          key={entry.path}
                          className="flex flex-col gap-2 px-4 py-2.5 sm:flex-row sm:items-center sm:justify-between"
                        >
                          <div className="min-w-0 space-y-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              {entry.kind === "poc" ? (
                                <FileCode2Icon className="text-emerald-600 size-3.5 shrink-0 dark:text-emerald-400" />
                              ) : entry.tier === "L3" ? (
                                <PackageIcon className="text-amber-600 size-3.5 shrink-0 dark:text-amber-400" />
                              ) : (
                                <FileTextIcon className="text-muted-foreground size-3.5 shrink-0" />
                              )}
                              <span
                                className="min-w-0 truncate font-mono text-xs font-medium"
                                title={entry.path}
                              >
                                {entry.path}
                              </span>
                              <Badge variant="outline" className={cn("text-[10px]", tierBadgeClass(entry.tier))}>
                                {entry.tier}
                              </Badge>
                              <Badge variant="secondary" className="text-[10px] font-normal">
                                {fileKindLabel(entry.kind)}
                              </Badge>
                              {entry.cleaned && (
                                <Badge
                                  variant="outline"
                                  className="border-slate-400/40 bg-slate-500/10 text-[10px] text-slate-600 dark:text-slate-300"
                                >
                                  {t("Large file cleaned (source kept)")}
                                </Badge>
                              )}
                            </div>

                            <div className="text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]">
                              <span className="font-mono">{formatBytes(entry.size)}</span>
                              {entry.mtime && <span>{formatRelativeTime(entry.mtime)}</span>}
                              {entry.source_url && (
                                <span className="inline-flex min-w-0 items-center gap-1">
                                  <span>{t("Source")}:</span>
                                  {safeSourceHref ? (
                                    <a
                                      href={safeSourceHref}
                                      target="_blank"
                                      rel="noreferrer"
                                      className="text-primary inline-flex max-w-sm items-center gap-1 truncate font-mono hover:underline"
                                      title={entry.source_url}
                                    >
                                      <span className="truncate">{entry.source_url}</span>
                                      <ExternalLinkIcon className="size-3 shrink-0" />
                                    </a>
                                  ) : (
                                    <span className="max-w-sm truncate font-mono" title={entry.source_url}>
                                      {entry.source_url}
                                    </span>
                                  )}
                                  <CopyButton text={entry.source_url} size="xs" variant="ghost" label="" />
                                </span>
                              )}
                            </div>
                          </div>

                          {!entry.cleaned && (
                            <div className="flex shrink-0 items-center gap-1.5">
                              {canView && (
                                <Button
                                  type="button"
                                  size="xs"
                                  variant="outline"
                                  onClick={() => setSelectedFile(entry)}
                                >
                                  <EyeIcon className="size-3.5" />
                                  {t("View")}
                                </Button>
                              )}
                              <Button
                                type="button"
                                size="xs"
                                variant="ghost"
                                disabled={isDownloading}
                                onClick={() => void handleDownloadFile(entry)}
                              >
                                {isDownloading ? (
                                  <Loader2Icon className="size-3.5 animate-spin" />
                                ) : (
                                  <DownloadIcon className="size-3.5" />
                                )}
                                {t("Download")}
                              </Button>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </CardContent>
                </Card>
              </div>
            );
          })}
        </div>
      )}

      {/* File Content Viewer Sheet */}
      <Sheet open={Boolean(selectedFile)} onOpenChange={(open) => !open && setSelectedFile(null)}>
        <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 sm:max-w-2xl">
          <SheetHeader className="border-b pr-12">
            <SheetTitle className="truncate font-mono text-sm">{selectedFile?.name}</SheetTitle>
            <SheetDescription className="flex flex-wrap items-center gap-2 font-mono text-xs">
              <span className="truncate">{selectedFile?.path}</span>
              {selectedFile && <span>· {formatBytes(selectedFile.size)}</span>}
              {contentData?.is_archive_member && (
                <Badge variant="secondary" className="text-[10px]">
                  {t("Extracted from archive")}
                </Badge>
              )}
            </SheetDescription>
          </SheetHeader>

          <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5">
            <div className="flex items-center gap-1.5">
              {isMarkdown && (
                <div className="flex items-center gap-0.5 rounded-md border p-0.5">
                  <button
                    type="button"
                    onClick={() => setMdMode("preview")}
                    className={cn(
                      "rounded px-2 py-0.5 text-xs font-medium transition-colors",
                      mdMode === "preview"
                        ? "bg-primary text-primary-foreground"
                        : "text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {t("Preview")}
                  </button>
                  <button
                    type="button"
                    onClick={() => setMdMode("raw")}
                    className={cn(
                      "inline-flex items-center gap-1 rounded px-2 py-0.5 text-xs font-medium transition-colors",
                      mdMode === "raw"
                        ? "bg-primary text-primary-foreground"
                        : "text-muted-foreground hover:text-foreground",
                    )}
                  >
                    <Code2Icon className="size-3" />
                    {t("Raw")}
                  </button>
                </div>
              )}
            </div>

            <div className="flex items-center gap-1.5">
              <CopyButton text={contentData?.content} size="xs" />
              {selectedFile && (
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onClick={() => void handleDownloadFile(selectedFile)}
                >
                  <DownloadIcon className="size-3.5" />
                  {t("Download")}
                </Button>
              )}
            </div>
          </div>

          <div className="min-h-0 flex-1 overflow-auto p-4">
            {contentLoading && (
              <div className="grid gap-2">
                <Skeleton className="h-6 w-2/3" />
                <Skeleton className="h-48 w-full" />
              </div>
            )}

            {contentError && (
              <Alert variant="destructive">
                <AlertDescription>{contentError}</AlertDescription>
              </Alert>
            )}

            {contentData && !contentLoading && (
              <div className="grid gap-3">
                {contentData.truncated && (
                  <Alert>
                    <AlertDescription className="text-xs">
                      {t("File preview was truncated due to size. Download the full file to inspect everything.")}
                    </AlertDescription>
                  </Alert>
                )}

                {isMarkdown && mdMode === "preview" ? (
                  <div className="rounded-lg border p-4">
                    <Markdown text={contentData.content} />
                  </div>
                ) : (
                  <pre className="bg-muted/50 max-h-[60vh] overflow-auto rounded-lg border p-4 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap">
                    {contentData.content}
                  </pre>
                )}
              </div>
            )}
          </div>
        </SheetContent>
      </Sheet>
    </div>
  );
}
