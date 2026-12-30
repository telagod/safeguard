"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  ArchiveIcon,
  FileCode2Icon,
  HardDriveIcon,
  Loader2Icon,
  PackageOpenIcon,
  RefreshCwIcon,
  SaveIcon,
  ShieldCheckIcon,
  SparklesIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatBytes, formatShortDateTime } from "@/lib/format";
import type { RetentionSettings } from "@/lib/types";
import { cn } from "@/lib/utils";

export function StorageSection({
  retention,
  onSaved,
}: {
  retention: RetentionSettings;
  onSaved: () => Promise<void>;
}) {
  const statsSnap = useSnapshot("settings:storage:stats", (signal) => api.storageStats(signal), 15_000);
  const stats = statsSnap.value;

  const [softPct, setSoftPct] = React.useState(String(retention.disk_soft_percent ?? 75));
  const [hardPct, setHardPct] = React.useState(String(retention.disk_hard_percent ?? 85));
  const [compressDays, setCompressDays] = React.useState(String(retention.session_compress_days ?? 3));
  const [saving, setSaving] = React.useState(false);
  const [formError, setFormError] = React.useState("");

  const [guardRunning, setGuardRunning] = React.useState<"compress" | "hard" | null>(null);
  const [hardConfirmOpen, setHardConfirmOpen] = React.useState(false);

  const lastRetentionKey = React.useRef("");
  React.useEffect(() => {
    const key = JSON.stringify([
      retention.disk_soft_percent,
      retention.disk_hard_percent,
      retention.session_compress_days,
    ]);
    if (key === lastRetentionKey.current) return;
    lastRetentionKey.current = key;
    setSoftPct(String(retention.disk_soft_percent ?? 75));
    setHardPct(String(retention.disk_hard_percent ?? 85));
    setCompressDays(String(retention.session_compress_days ?? 3));
  }, [retention.disk_soft_percent, retention.disk_hard_percent, retention.session_compress_days]);

  async function handleRunGuard(mode: "compress" | "hard") {
    setGuardRunning(mode);
    try {
      const res = await api.runStorageGuard(mode);
      toast.success(
        t("Storage guard completed: freed {freed}, compressed {compressed} files, cleaned {cleaned} files", {
          freed: formatBytes(res.freed_bytes),
          compressed: res.compressed_files,
          cleaned: res.cleaned_files,
        }),
      );
      setHardConfirmOpen(false);
      await statsSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setGuardRunning(null);
    }
  }

  async function handleSaveThresholds(e: React.FormEvent) {
    e.preventDefault();
    const soft = Math.trunc(Number(softPct));
    const hard = Math.trunc(Number(hardPct));
    const days = Math.trunc(Number(compressDays));

    if (!Number.isFinite(soft) || soft < 50 || soft > 95) {
      setFormError(t("Soft threshold must be between 50% and 95%"));
      return;
    }
    if (!Number.isFinite(hard) || hard < 50 || hard > 95) {
      setFormError(t("Hard threshold must be between 50% and 95%"));
      return;
    }
    if (soft >= hard) {
      setFormError(t("Soft threshold must be lower than hard threshold"));
      return;
    }
    if (!Number.isFinite(days) || days < 0) {
      setFormError(t("Session compression days must be 0 or greater"));
      return;
    }

    setSaving(true);
    setFormError("");
    try {
      await api.putSettings({
        retention: {
          ...retention,
          disk_soft_percent: soft,
          disk_hard_percent: hard,
          session_compress_days: days,
        },
      });
      toast.success(t("Storage guard thresholds saved"));
      await Promise.all([onSaved(), statsSnap.refresh(true)]);
    } catch (err) {
      const msg = (err as Error).message;
      setFormError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  const usedPct = Math.min(100, Math.max(0, stats?.disk_used_percent ?? 0));
  const softMark = Math.min(95, Math.max(50, stats?.soft_percent ?? retention.disk_soft_percent ?? 75));
  const hardMark = Math.min(95, Math.max(50, stats?.hard_percent ?? retention.disk_hard_percent ?? 85));
  const barColor =
    usedPct >= hardMark ? "bg-red-500" : usedPct >= softMark ? "bg-amber-500" : "bg-emerald-500";

  return (
    <div className="grid gap-4">
      {statsSnap.error && (
        <Alert variant="destructive">
          <AlertCircleIcon />
          <AlertDescription>{statsSnap.error.message}</AlertDescription>
        </Alert>
      )}

      {/* 1. Disk watermark card */}
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <HardDriveIcon className="size-4" />
                {t("Disk watermark & tiering guard")}
              </CardTitle>
              <CardDescription>
                {t(
                  "Monitors disk usage and cleans only L3 large files when thresholds are exceeded; L0 credentials, findings, PoCs, and L1 reports/sessions are never deleted.",
                )}
              </CardDescription>
            </div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={statsSnap.refreshing}
              onClick={() => void statsSnap.refresh(true)}
            >
              <RefreshCwIcon className={cn(statsSnap.refreshing && "animate-spin")} />
              {t("Refresh")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="grid gap-4">
          {!stats && statsSnap.refreshing ? (
            <Skeleton className="h-24 w-full rounded-lg" />
          ) : stats ? (
            <>
              <div className="grid grid-cols-3 gap-3">
                <div className="rounded-lg border p-3">
                  <p className="text-muted-foreground text-xs">{t("Total disk")}</p>
                  <p className="mt-1 font-mono text-lg font-semibold">{formatBytes(stats.disk_total_bytes)}</p>
                </div>
                <div className="rounded-lg border p-3">
                  <p className="text-muted-foreground text-xs">{t("Free space")}</p>
                  <p className="mt-1 font-mono text-lg font-semibold">{formatBytes(stats.disk_free_bytes)}</p>
                </div>
                <div className="rounded-lg border p-3">
                  <p className="text-muted-foreground text-xs">{t("Disk usage")}</p>
                  <p
                    className={cn(
                      "mt-1 font-mono text-lg font-semibold",
                      usedPct >= hardMark
                        ? "text-red-600 dark:text-red-400"
                        : usedPct >= softMark
                          ? "text-amber-600 dark:text-amber-400"
                          : "text-emerald-600 dark:text-emerald-400",
                    )}
                  >
                    {usedPct.toFixed(1)}%
                  </p>
                </div>
              </div>

              {/* Watermark bar with soft & hard threshold markers */}
              <div className="grid gap-2">
                <div className="relative pt-5">
                  <div
                    className="text-amber-700 dark:text-amber-300 absolute top-0 -translate-x-1/2 font-mono text-[10px] font-medium whitespace-nowrap"
                    style={{ left: `${softMark}%` }}
                  >
                    {t("Soft {pct}%", { pct: softMark })}
                  </div>
                  <div
                    className="text-red-700 dark:text-red-300 absolute top-0 -translate-x-1/2 font-mono text-[10px] font-medium whitespace-nowrap"
                    style={{ left: `${hardMark}%` }}
                  >
                    {t("Hard {pct}%", { pct: hardMark })}
                  </div>
                  <div className="bg-muted relative h-3 w-full overflow-hidden rounded-full">
                    <div
                      className={cn("h-full rounded-full transition-all", barColor)}
                      style={{ width: `${usedPct}%` }}
                    />
                    <div
                      className="bg-amber-500 absolute inset-y-0 w-0.5"
                      style={{ left: `${softMark}%` }}
                      title={t("Soft threshold ({pct}%)", { pct: softMark })}
                    />
                    <div
                      className="bg-red-500 absolute inset-y-0 w-0.5"
                      style={{ left: `${hardMark}%` }}
                      title={t("Hard threshold ({pct}%)", { pct: hardMark })}
                    />
                  </div>
                </div>

                <div className="text-muted-foreground flex flex-wrap items-center justify-between gap-2 text-xs">
                  <span>
                    {t("Event logs table")}: <span className="font-mono">{formatBytes(stats.tiers.events_db_bytes)}</span>
                  </span>
                  {stats.last_guard && (
                    <span>
                      {t("Last guard")}:{" "}
                      <span className="font-mono">{formatShortDateTime(stats.last_guard.at, { seconds: false })}</span> ·{" "}
                      {t("Freed {size}", { size: formatBytes(stats.last_guard.freed_bytes) })}
                      {stats.last_guard.note ? ` (${stats.last_guard.note})` : ""}
                    </span>
                  )}
                </div>
              </div>
            </>
          ) : null}
        </CardContent>
      </Card>

      {/* 2. Four-tier retention policy cards (2x2 grid) */}
      <div className="grid gap-3 md:grid-cols-2">
        {/* L0 */}
        <Card className="border-emerald-500/30 bg-emerald-500/5">
          <CardHeader className="pb-2">
            <div className="flex items-start justify-between gap-2">
              <CardTitle className="flex items-center gap-2 text-sm">
                <ShieldCheckIcon className="size-4 text-emerald-600 dark:text-emerald-400" />
                {t("L0 Core loot (Never deleted)")}
              </CardTitle>
              <Badge
                variant="outline"
                className="border-emerald-500/30 bg-emerald-500/10 text-[10px] text-emerald-700 dark:text-emerald-300"
              >
                {t("Never deleted")}
              </Badge>
            </div>
            <CardDescription className="text-xs">
              {t("Stored directly in PostgreSQL; preserved even if runs are deleted.")}
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-2 text-xs">
            <p className="font-mono text-lg font-semibold">
              {stats ? formatBytes(stats.tiers.l0_db_bytes) : "—"}
            </p>
            {stats && (
              <div className="text-muted-foreground flex flex-wrap gap-x-3 gap-y-1">
                <span>
                  {t("Credentials")}: <strong className="text-foreground font-mono">{stats.protected_summary.credentials_count}</strong>
                </span>
                <span>
                  {t("Findings")}: <strong className="text-foreground font-mono">{stats.protected_summary.loot_count}</strong>
                </span>
                <span>
                  {t("Archived PoCs")}: <strong className="text-foreground font-mono">{stats.protected_summary.poc_archived_count}</strong>
                </span>
              </div>
            )}
          </CardContent>
        </Card>

        {/* L1 */}
        <Card className="border-blue-500/30 bg-blue-500/5">
          <CardHeader className="pb-2">
            <div className="flex items-start justify-between gap-2">
              <CardTitle className="flex items-center gap-2 text-sm">
                <ArchiveIcon className="size-4 text-blue-600 dark:text-blue-400" />
                {t("L1 Reports & sessions (Never deleted)")}
              </CardTitle>
              <Badge
                variant="outline"
                className="border-blue-500/30 bg-blue-500/10 text-[10px] text-blue-700 dark:text-blue-300"
              >
                {t("Never deleted")}
              </Badge>
            </div>
            <CardDescription className="text-xs">
              {t("Reports and ledgers archived in DB; historical sessions auto-compressed to .tar.gz.")}
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-2 text-xs">
            <p className="font-mono text-lg font-semibold">
              {stats ? formatBytes(stats.tiers.l1_archive_bytes) : "—"}
            </p>
            {stats && (
              <div className="text-muted-foreground flex flex-wrap gap-x-3 gap-y-1">
                <span>
                  {t("Archived reports")}:{" "}
                  <strong className="text-foreground font-mono">{stats.protected_summary.reports_archived_count}</strong>
                </span>
                <span>
                  {t("Compressed session archives")}:{" "}
                  <strong className="text-foreground font-mono">{stats.protected_summary.sessions_archives}</strong>
                </span>
              </div>
            )}
          </CardContent>
        </Card>

        {/* L2 */}
        <Card>
          <CardHeader className="pb-2">
            <div className="flex items-start justify-between gap-2">
              <CardTitle className="flex items-center gap-2 text-sm">
                <FileCode2Icon className="size-4 text-emerald-600 dark:text-emerald-400" />
                {t("L2 Scripts & reference data (Long-term retention)")}
              </CardTitle>
              <Badge
                variant="outline"
                className="border-emerald-500/30 bg-emerald-500/10 text-[10px] text-emerald-700 dark:text-emerald-300"
              >
                {t("Long-term retention")}
              </Badge>
            </div>
            <CardDescription className="text-xs">
              {t("PoC scripts, API samples, and small source files.")}
            </CardDescription>
          </CardHeader>
          <CardContent className="text-xs">
            <p className="font-mono text-lg font-semibold">
              {stats ? formatBytes(stats.tiers.l2_work_bytes) : "—"}
            </p>
          </CardContent>
        </Card>

        {/* L3 */}
        <Card className="border-amber-500/30 bg-amber-500/5">
          <CardHeader className="pb-2">
            <div className="flex items-start justify-between gap-2">
              <CardTitle className="flex items-center gap-2 text-sm">
                <PackageOpenIcon className="size-4 text-amber-600 dark:text-amber-400" />
                {t("L3 Large packages & cache (Priority cleanup)")}
              </CardTitle>
              <Badge
                variant="outline"
                className="border-amber-500/30 bg-amber-500/10 text-[10px] text-amber-700 dark:text-amber-300"
              >
                {t("Priority cleanup")}
              </Badge>
            </div>
            <CardDescription className="text-xs">
              {t(
                "Large files like APKs and source repositories are cleaned first under disk pressure, keeping source URLs.",
              )}
            </CardDescription>
          </CardHeader>
          <CardContent className="text-xs">
            <p className="font-mono text-lg font-semibold text-amber-700 dark:text-amber-300">
              {stats ? formatBytes(stats.tiers.l3_large_bytes) : "—"}
            </p>
          </CardContent>
        </Card>
      </div>

      {/* 3. Manual guard action card */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Manual storage maintenance")}</CardTitle>
          <CardDescription>
            {t("Trigger compression, deduplication, or L3 large-file cleanup on demand.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-wrap items-center gap-3">
          <Button
            type="button"
            variant="outline"
            disabled={guardRunning !== null}
            onClick={() => void handleRunGuard("compress")}
          >
            {guardRunning === "compress" ? <Loader2Icon className="animate-spin" /> : <SparklesIcon />}
            {guardRunning === "compress" ? t("Compressing…") : t("Compress & deduplicate now")}
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={guardRunning !== null}
            onClick={() => setHardConfirmOpen(true)}
          >
            {guardRunning === "hard" ? <Loader2Icon className="animate-spin" /> : <Trash2Icon />}
            {guardRunning === "hard" ? t("Cleaning…") : t("Clean large temporary files now")}
          </Button>
        </CardContent>
      </Card>

      {/* 4. Threshold config form */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Guard thresholds & compression policy")}</CardTitle>
          <CardDescription>
            {t("Soft threshold triggers compression and deduplication; hard threshold cleans L3 large files.")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form noValidate onSubmit={(e) => void handleSaveThresholds(e)} className="grid gap-4">
            {formError && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{formError}</AlertDescription>
              </Alert>
            )}

            <div className="grid gap-3 sm:grid-cols-3">
              <div className="grid gap-1.5">
                <Label htmlFor="storage-soft-pct">{t("Soft threshold (%)")}</Label>
                <Input
                  id="storage-soft-pct"
                  type="number"
                  min={50}
                  max={95}
                  value={softPct}
                  disabled={saving}
                  onChange={(e) => setSoftPct(e.target.value)}
                />
                <p className="text-muted-foreground text-[11px]">{t("Recommended: 75% (range 50–95)")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="storage-hard-pct">{t("Hard threshold (%)")}</Label>
                <Input
                  id="storage-hard-pct"
                  type="number"
                  min={50}
                  max={95}
                  value={hardPct}
                  disabled={saving}
                  onChange={(e) => setHardPct(e.target.value)}
                />
                <p className="text-muted-foreground text-[11px]">{t("Recommended: 85% (range 50–95)")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="storage-compress-days">{t("Session compression age (days)")}</Label>
                <Input
                  id="storage-compress-days"
                  type="number"
                  min={0}
                  value={compressDays}
                  disabled={saving}
                  onChange={(e) => setCompressDays(e.target.value)}
                />
                <p className="text-muted-foreground text-[11px]">{t("Compress only, never delete (default 3 days)")}</p>
              </div>
            </div>

            <div>
              <Button type="submit" disabled={saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {saving ? t("Saving…") : t("Save storage policy")}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      {/* Hard cleanup confirm dialog */}
      <AlertDialog open={hardConfirmOpen} onOpenChange={setHardConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Clean large temporary files now?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                "Only removes large files such as APKs and source repositories from non-running tasks. Credentials, findings, reports, and sessions are never touched.",
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={guardRunning === "hard"}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={guardRunning === "hard"}
              onClick={(e) => {
                e.preventDefault();
                void handleRunGuard("hard");
              }}
            >
              {guardRunning === "hard" ? t("Cleaning…") : t("Confirm cleanup")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
