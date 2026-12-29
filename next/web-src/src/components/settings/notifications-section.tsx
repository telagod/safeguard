"use client";

import * as React from "react";

import Link from "next/link";

import { BellRingIcon, Loader2Icon, PencilIcon, PlusIcon, RefreshCwIcon, SendIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { isMaskedSecret, maskedSecretHint } from "@/components/notify/channel-fields";
import { ChannelSheet } from "@/components/notify/channel-sheet";
import { StatusBadge } from "@/components/status-badge";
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
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatRunElapsed } from "@/lib/download";
import { formatShortDateTime } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";
import type { NotifyChannel, NotifyDelivery, NotifyKindMeta } from "@/lib/types";

const ALL_CHANNELS = "__all__";

function destinationSummary(ch: NotifyChannel, meta?: NotifyKindMeta): string {
  const keys = meta?.destination_keys ?? ["url", "webhook", "chat_id", "to"];
  for (const k of keys) {
    const v = ch.config[k];
    if (v === undefined || v === null || v === "") continue;
    if (isMaskedSecret(v)) return maskedSecretHint(v);
    if (Array.isArray(v)) return v.join(", ");
    return String(v);
  }
  return "—";
}

export function NotificationsSection() {
  const [sheetOpen, setSheetOpen] = React.useState(false);
  const [editingChannel, setEditingChannel] = React.useState<NotifyChannel | null>(null);
  const [deletingChannel, setDeletingChannel] = React.useState<NotifyChannel | null>(null);
  const [deleting, setDeleting] = React.useState(false);
  const [testingId, setTestingId] = React.useState<number | null>(null);
  const [togglingId, setTogglingId] = React.useState<number | null>(null);
  const [deliveryChannelFilter, setDeliveryChannelFilter] = React.useState(ALL_CHANNELS);

  const mainSnap = useSnapshot(
    "notify:main",
    async (signal) => {
      const [meta, channelsRes] = await Promise.all([api.notifyMeta(signal), api.notifyChannels(signal)]);
      return { meta, channels: channelsRes.channels ?? [] };
    },
    15_000,
  );

  const filterChannelId = deliveryChannelFilter === ALL_CHANNELS ? undefined : Number(deliveryChannelFilter);
  const deliveriesSnap = useSnapshot(
    `notify:deliveries:${deliveryChannelFilter}`,
    (signal) => api.notifyDeliveries(filterChannelId, 100, signal),
    15_000,
  );

  const meta = mainSnap.value?.meta;
  const kinds = meta?.kinds ?? [];
  const kindMap = React.useMemo(() => new Map(kinds.map((k) => [k.kind, k])), [kinds]);
  const channels = mainSnap.value?.channels ?? [];

  const rawDeliveries = deliveriesSnap.value?.items ?? [];
  // Filter client-side as well so mock-server responses respect channel selection accurately.
  const deliveries = React.useMemo(() => {
    if (filterChannelId === undefined) return rawDeliveries;
    return rawDeliveries.filter((d) => d.channel_id === filterChannelId);
  }, [rawDeliveries, filterChannelId]);

  const latestDeliveryByChannel = React.useMemo(() => {
    const map = new Map<number, NotifyDelivery>();
    for (const d of rawDeliveries) {
      if (!map.has(d.channel_id)) map.set(d.channel_id, d);
    }
    return map;
  }, [rawDeliveries]);

  function openCreate() {
    setEditingChannel(null);
    setSheetOpen(true);
  }

  function openEdit(ch: NotifyChannel) {
    setEditingChannel(ch);
    setSheetOpen(true);
  }

  async function handleToggleEnabled(ch: NotifyChannel, enabled: boolean) {
    setTogglingId(ch.id);
    try {
      await api.updateNotifyChannel(ch.id, {
        name: ch.name,
        kind: ch.kind,
        config: ch.config,
        mode: ch.mode,
        enabled,
        rate_per_min: ch.rate_per_min,
        filter: ch.filter,
      });
      toast.success(enabled ? t("Enabled {name}", { name: ch.name }) : t("Disabled {name}", { name: ch.name }));
      await mainSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setTogglingId(null);
    }
  }

  async function handleTest(ch: NotifyChannel) {
    setTestingId(ch.id);
    try {
      const res = await api.testNotifyChannel(ch.id);
      if (res.ok) {
        toast.success(t("{name}: test delivered ({latency}ms)", { name: ch.name, latency: res.latency_ms ?? 0 }));
      } else {
        toast.error(t("{name}: {error}", { name: ch.name, error: res.error ? res.error : t("Test failed") }));
      }
      await deliveriesSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setTestingId(null);
    }
  }

  async function handleConfirmDelete() {
    if (!deletingChannel) return;
    setDeleting(true);
    try {
      await api.deleteNotifyChannel(deletingChannel.id);
      toast.success(t("Deleted channel {name}", { name: deletingChannel.name }));
      setDeletingChannel(null);
      await mainSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
      setDeletingChannel(null);
    } finally {
      setDeleting(false);
    }
  }

  return (
    <div className="grid min-w-0 grid-cols-1 gap-5 [&>*]:min-w-0">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="space-y-0.5">
          <h2 className="text-base font-semibold">{t("Notification channels")}</h2>
          <p className="text-muted-foreground text-xs">
            {t("Route run completions and verified findings to webhooks, chat bots, and email.")}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => {
              void mainSnap.refresh(true);
              void deliveriesSnap.refresh(true);
            }}
          >
            <RefreshCwIcon className={mainSnap.refreshing ? "animate-spin" : undefined} />
            {t("Refresh")}
          </Button>
          <Button type="button" size="sm" onClick={openCreate}>
            <PlusIcon />
            {t("Add channel")}
          </Button>
        </div>
      </div>

      {mainSnap.error && (
        <Alert variant="destructive">
          <AlertDescription>{mainSnap.error.message}</AlertDescription>
        </Alert>
      )}

      {/* Stats strip */}
      {meta?.stats && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-5">
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Channels")}</p>
              <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">
                {meta.stats.channels_on} / {meta.stats.channels}
              </p>
              <p className="text-muted-foreground mt-0.5 text-[11px]">{t("Enabled / total")}</p>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Sent today")}</p>
              <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">{meta.stats.sent_today}</p>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Pending")}</p>
              <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">{meta.stats.pending}</p>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Failed")}</p>
              <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">{meta.stats.failed}</p>
            </CardContent>
          </Card>
          <Card size="sm" className="col-span-2 lg:col-span-1">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Global status")}</p>
              <p className="mt-1 text-base font-semibold">{meta.global.enabled ? t("Active") : t("Disabled")}</p>
              <p className="text-muted-foreground mt-0.5 font-mono text-[11px]">
                {t("Digest every {min}m", { min: meta.global.digest_interval_min })}
              </p>
            </CardContent>
          </Card>
        </div>
      )}

      {/* Channel cards */}
      {!mainSnap.value && mainSnap.refreshing && (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          <Skeleton className="h-48 rounded-xl" />
          <Skeleton className="h-48 rounded-xl" />
        </div>
      )}
      {Boolean(mainSnap.value || !mainSnap.refreshing) && channels.length === 0 && (
        <Empty className="bg-card border py-12">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <BellRingIcon />
            </EmptyMedia>
            <EmptyTitle>{t("No notification channels")}</EmptyTitle>
            <EmptyDescription>
              {t("Add a DingTalk, Feishu, WeCom, Slack, Telegram, Email, or Webhook channel to receive alerts.")}
            </EmptyDescription>
          </EmptyHeader>
          <EmptyContent>
            <Button type="button" onClick={openCreate}>
              <PlusIcon />
              {t("Add channel")}
            </Button>
          </EmptyContent>
        </Empty>
      )}
      {channels.length > 0 && (
        <div className="grid min-w-0 grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3 [&>*]:min-w-0">
          {channels.map((ch) => {
            const kMeta = kindMap.get(ch.kind);
            const latest = latestDeliveryByChannel.get(ch.id);
            const events = ch.filter.events ?? [];
            return (
              <Card key={ch.id} className="flex min-w-0 flex-col overflow-hidden">
                <CardHeader>
                  <div className="flex min-w-0 items-start justify-between gap-2">
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <CardTitle className="truncate text-base">{ch.name}</CardTitle>
                        <Badge variant="outline" className="text-[11px]">
                          {kMeta?.label ?? ch.kind}
                        </Badge>
                        <Badge variant="secondary" className="font-mono text-[10px]">
                          {ch.mode}
                        </Badge>
                      </div>
                      <CardDescription className="truncate font-mono text-xs" title={destinationSummary(ch, kMeta)}>
                        {destinationSummary(ch, kMeta)}
                      </CardDescription>
                    </div>
                    <Switch
                      checked={ch.enabled}
                      disabled={togglingId === ch.id}
                      aria-label={t("Toggle {name}", { name: ch.name })}
                      onCheckedChange={(v) => void handleToggleEnabled(ch, v)}
                      className="shrink-0"
                    />
                  </div>
                </CardHeader>
                <CardContent className="grid flex-1 gap-2.5 text-xs">
                  <div className="flex flex-wrap gap-1">
                    {events.length > 0 ? (
                      events.map((ev) => (
                        <Badge key={ev} variant="secondary" className="font-mono text-[10px]">
                          {ev}
                        </Badge>
                      ))
                    ) : (
                      <span className="text-muted-foreground">{t("All events")}</span>
                    )}
                    {ch.filter.min_verdict && (
                      <Badge variant="outline" className="font-mono text-[10px]">
                        ≥ {ch.filter.min_verdict}
                      </Badge>
                    )}
                  </div>
                  <div className="text-muted-foreground flex flex-wrap items-center justify-between gap-2 border-t pt-2">
                    <span className="font-mono">{t("{rate}/min", { rate: ch.rate_per_min })}</span>
                    {latest ? (
                      <div className="flex items-center gap-1.5">
                        <StatusBadge domain="delivery" value={latest.status} dot />
                        <span className="font-mono text-[11px]">{formatRelativeTime(latest.created_at)}</span>
                      </div>
                    ) : (
                      <span>{t("No deliveries yet")}</span>
                    )}
                  </div>
                </CardContent>
                <CardFooter className="flex flex-wrap items-center justify-end gap-1.5 border-t pt-3">
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={testingId === ch.id}
                    onClick={() => void handleTest(ch)}
                  >
                    {testingId === ch.id ? (
                      <Loader2Icon className="size-3 animate-spin" />
                    ) : (
                      <SendIcon className="size-3" />
                    )}
                    {t("Test")}
                  </Button>
                  <Button type="button" size="xs" variant="outline" onClick={() => openEdit(ch)}>
                    <PencilIcon className="size-3" />
                    {t("Edit")}
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    onClick={() => setDeletingChannel(ch)}
                    className="text-muted-foreground hover:text-destructive"
                  >
                    <Trash2Icon className="size-3" />
                    {t("Delete")}
                  </Button>
                </CardFooter>
              </Card>
            );
          })}
        </div>
      )}

      {/* Deliveries table */}
      <Card className="min-w-0 overflow-hidden">
        <CardHeader className="gap-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="text-base">{t("Deliveries")}</CardTitle>
              <CardDescription>{t("Recent notification dispatch attempts and delivery outcomes.")}</CardDescription>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Select value={deliveryChannelFilter} onValueChange={setDeliveryChannelFilter}>
                <SelectTrigger className="h-8 w-44 text-xs" aria-label={t("Filter by channel")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={ALL_CHANNELS}>{t("All channels")}</SelectItem>
                  {channels.map((ch) => (
                    <SelectItem key={ch.id} value={String(ch.id)}>
                      {ch.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button type="button" size="sm" variant="outline" onClick={() => void deliveriesSnap.refresh(true)}>
                <RefreshCwIcon className={deliveriesSnap.refreshing ? "animate-spin" : undefined} />
                {t("Refresh")}
              </Button>
            </div>
          </div>
        </CardHeader>
        <CardContent className="p-0">
          {deliveriesSnap.error && (
            <div className="p-4">
              <Alert variant="destructive">
                <AlertDescription>{deliveriesSnap.error.message}</AlertDescription>
              </Alert>
            </div>
          )}
          {deliveries.length === 0 ? (
            <p className="text-muted-foreground py-10 text-center text-xs">{t("No deliveries recorded.")}</p>
          ) : (
            <div className="overflow-x-auto">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-28">{t("Status")}</TableHead>
                    <TableHead>{t("Channel")}</TableHead>
                    <TableHead>{t("Message")}</TableHead>
                    <TableHead className="w-20 text-right">{t("Attempts")}</TableHead>
                    <TableHead>{t("Error")}</TableHead>
                    <TableHead className="w-36">{t("Time")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {deliveries.map((d) => (
                    <TableRow key={d.id}>
                      <TableCell>
                        <StatusBadge domain="delivery" value={d.status} dot />
                      </TableCell>
                      <TableCell>
                        <div className="grid gap-0.5 text-xs">
                          <span className="font-medium">{d.channel_name || `#${d.channel_id}`}</span>
                          {d.kind && <span className="text-muted-foreground font-mono text-[11px]">{d.kind}</span>}
                        </div>
                      </TableCell>
                      <TableCell className="max-w-[300px]">
                        <div className="grid gap-0.5 text-xs">
                          <span className="truncate font-medium" title={d.title ?? ""}>
                            {d.title || "—"}
                          </span>
                          <div className="text-muted-foreground flex items-center gap-2 text-[11px]">
                            {d.summary && <span className="truncate">{d.summary}</span>}
                            {d.run_id && (
                              <Link
                                prefetch={false}
                                href={`/runs/detail?id=${encodeURIComponent(d.run_id)}`}
                                className="text-primary shrink-0 font-mono hover:underline"
                              >
                                {d.run_id.slice(0, 10)}
                              </Link>
                            )}
                          </div>
                        </div>
                      </TableCell>
                      <TableCell className="text-right font-mono text-xs tabular-nums">{d.attempts}</TableCell>
                      <TableCell className="max-w-[240px]">
                        {d.last_error ? (
                          <span
                            className="block truncate font-mono text-xs text-red-600 dark:text-red-400"
                            title={d.last_error}
                          >
                            {d.last_error}
                          </span>
                        ) : (
                          <span className="text-muted-foreground text-xs">—</span>
                        )}
                      </TableCell>
                      <TableCell className="font-mono text-xs whitespace-nowrap">
                        <div className="grid gap-0.5">
                          <span title={formatShortDateTime(d.created_at)}>{formatRelativeTime(d.created_at)}</span>
                          {d.sent_at && (
                            <span className="text-muted-foreground text-[10px]">
                              {formatRunElapsed(d.created_at, d.sent_at)}
                            </span>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      <ChannelSheet
        open={sheetOpen}
        channel={editingChannel}
        kinds={kinds}
        onOpenChange={setSheetOpen}
        onSaved={() => {
          void mainSnap.refresh(true);
          void deliveriesSnap.refresh(true);
        }}
      />

      <AlertDialog open={deletingChannel !== null} onOpenChange={(o) => !o && setDeletingChannel(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete notification channel?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {deletingChannel
                ? t("This will permanently remove channel {name}. Existing delivery records remain in history.", {
                    name: deletingChannel.name,
                  })
                : ""}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                void handleConfirmDelete();
              }}
            >
              {deleting ? t("Deleting…") : t("Delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
