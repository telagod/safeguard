"use client";

import * as React from "react";

import { RefreshCwIcon, RotateCcwIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { statusMeta, toneClasses } from "@/lib/status";
import type { NotificationChannel, NotificationDelivery } from "@/lib/types";

import { deliveryListReducer, initialDeliveryListState } from "../_state/delivery-list.reducer";
import { DeliveryReview, deliveryHoldMessage } from "./delivery-review";

export function DeliveryList({
  channels,
  initialReviewChannel,
  onChange,
}: {
  channels: NotificationChannel[];
  initialReviewChannel?: number | "all";
  onChange: () => void;
}) {
  const [listState, dispatch] = React.useReducer(
    deliveryListReducer,
    initialReviewChannel
      ? {
          ...initialDeliveryListState,
          filters: {
            channelID: initialReviewChannel === "all" ? undefined : initialReviewChannel,
            state: "pending_review",
          },
        }
      : initialDeliveryListState,
  );
  const { channelID, state } = listState.filters;
  const { page, size: pageSize } = listState.pagination;
  const [selected, setSelected] = React.useState<NotificationDelivery>();
  const [retrying, setRetrying] = React.useState<number>();
  const history = useSnapshot(
    `deliveries:${channelID}:${state}:${page}:${pageSize}`,
    (signal) => api.notifyDeliveries({ channelId: channelID, state, page, pageSize }, signal),
    0,
  );
  const rows = history.value?.deliveries ?? [];
  const total = history.value?.total ?? 0;
  const loading = history.refreshing;
  const unavailable = !!history.error || loading;
  const changed = () => {
    onChange();
    void history.refresh(true);
  };
  React.useEffect(() => {
    const last = history.value ? Math.max(1, Math.ceil(history.value.total / pageSize)) : undefined;
    if (last && page > last) dispatch({ type: "pagination/pageChanged", page: last });
  }, [history.value, page, pageSize]);

  async function retry(id: number) {
    if (retrying != null || unavailable) return;
    setRetrying(id);
    try {
      await api.notifyRetryDelivery(id);
      toast.success(t("Re-queued"));
      changed();
    } catch (e) {
      toast.error(t("Retry failed: {error}", { error: (e as Error).message }));
    } finally {
      setRetrying(undefined);
    }
  }

  function emptyLabel() {
    if (loading) return t("Loading…");
    return history.error ? t("Unavailable") : t("No delivery records");
  }

  const maxPage = Math.max(1, Math.ceil(total / pageSize));

  return (
    <div className="@container/deliveries flex min-w-0 flex-col gap-3 [overflow-wrap:anywhere]">
      <div className="@xl/deliveries:flex grid min-w-0 grid-cols-[minmax(0,1fr)_auto] @xl/deliveries:flex-wrap items-center gap-2">
        <Select
          value={channelID ? String(channelID) : "all"}
          onValueChange={(v) => {
            dispatch({ type: "filtersChanged", patch: { channelID: v === "all" ? undefined : Number(v) } });
          }}
        >
          <SelectTrigger
            aria-label={t("Channel")}
            size="sm"
            className="col-span-full min-h-9 @xl/deliveries:w-44 w-full min-w-0"
          >
            <SelectValue placeholder={t("All channels")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t("All channels")}</SelectItem>
            {channels.map((c) => (
              <SelectItem key={c.id} value={String(c.id)}>
                {c.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={state ?? "all"}
          onValueChange={(v) => {
            dispatch({ type: "filtersChanged", patch: { state: v === "all" ? undefined : v } });
          }}
        >
          <SelectTrigger aria-label={t("Status")} size="sm" className="min-h-9 @xl/deliveries:w-48 w-full min-w-0">
            <SelectValue placeholder={t("All statuses")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t("All statuses")}</SelectItem>
            <SelectItem value="pending_review">{t("Pending review")}</SelectItem>
            {["pending", "sending", "sent", "failed", "skipped"].map((s) => (
              <SelectItem key={s} value={s}>
                {statusMeta("delivery", s).label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          size="sm"
          className="min-h-9"
          variant="outline"
          onClick={() => void history.refresh()}
          disabled={loading}
        >
          <RefreshCwIcon className={loading ? "animate-spin" : ""} /> {t("Refresh")}
        </Button>
        <span role="status" className={history.error ? "text-destructive text-xs" : "text-muted-foreground text-xs"}>
          {snapshotLabel(history)}
        </span>
        {history.value && (
          <span className="ml-auto text-muted-foreground text-xs">{t("{count} in total", { count: total })}</span>
        )}
      </div>

      <Card className="min-w-0 py-0">
        <Table aria-label={t("Delivery log")} className="block @5xl/deliveries:table table-fixed">
          <TableHeader className="sr-only @5xl/deliveries:not-sr-only @5xl/deliveries:table-header-group">
            <TableRow className="[&_th]:whitespace-normal [&_th]:px-3">
              <TableHead scope="col" className="w-[28%]">
                {t("Weakness")}
              </TableHead>
              <TableHead scope="col" className="w-[21%]">
                {t("Channel")} · {t("Time")}
              </TableHead>
              <TableHead scope="col" className="w-[18%]">
                {t("Status")}
              </TableHead>
              <TableHead scope="col">
                {t("Error")} · {t("Review")}
              </TableHead>
              <TableHead scope="col" className="w-32 text-right">
                {t("Actions")}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody className="block @5xl/deliveries:table-row-group">
            {rows.length === 0 ? (
              <TableRow className="block @5xl/deliveries:table-row">
                <TableCell
                  colSpan={5}
                  className="block @5xl/deliveries:table-cell py-8 text-center text-muted-foreground"
                >
                  {emptyLabel()}
                </TableCell>
              </TableRow>
            ) : (
              rows.map((d) => (
                <DeliveryRow
                  key={d.id}
                  d={d}
                  unavailable={unavailable}
                  retrying={retrying != null}
                  onReview={() => setSelected(d)}
                  onRetry={() => void retry(d.id)}
                />
              ))
            )}
          </TableBody>
        </Table>
      </Card>

      {selected && (
        <DeliveryReview key={selected.id} row={selected} close={() => setSelected(undefined)} changed={changed} />
      )}
      {maxPage > 1 && (
        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button
            size="sm"
            variant="outline"
            disabled={page <= 1}
            onClick={() => dispatch({ type: "pageStepped", delta: -1 })}
          >
            {t("Previous")}
          </Button>
          <span className="text-muted-foreground text-sm">
            {page} / {maxPage}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={page >= maxPage}
            onClick={() => dispatch({ type: "pageStepped", delta: 1 })}
          >
            {t("Next")}
          </Button>
        </div>
      )}
    </div>
  );
}

const cellClass =
  "block min-w-0 whitespace-normal p-0 [overflow-wrap:anywhere] @5xl/deliveries:table-cell @5xl/deliveries:p-3";
const badgeClass = "h-auto min-h-5 max-w-full whitespace-normal";

function DeliveryRow({
  d,
  unavailable,
  retrying,
  onReview,
  onRetry,
}: {
  d: NotificationDelivery;
  unavailable: boolean;
  retrying: boolean;
  onReview: () => void;
  onRetry: () => void;
}) {
  const severity = statusMeta("severity", d.severity);
  const status = statusMeta("delivery", d.state);
  const review = !!(d.held && d.review_revision && !d.reviewed_at);
  const retry = !d.held && (d.state === "failed" || d.state === "skipped");
  function rowTone() {
    if (d.held) return d.review_decision ? toneClasses.blue : toneClasses.amber;
    return toneClasses[status.tone];
  }
  const tone = rowTone();
  function deliveryLabel() {
    if (d.review_decision === "received") return t("Receipt confirmed manually");
    if (d.review_decision === "closed") return t("Closed");
    if (d.unconfirmed) return t("Unconfirmed");
    if (d.held) return t("Held");
    return status.label;
  }
  return (
    <TableRow className="@5xl/deliveries:table-row grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-start gap-x-3 gap-y-2 p-3">
      <TableCell className={`${cellClass} ${review || retry ? "" : "col-span-full"}`}>
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <Badge variant="outline" className={`${badgeClass} ${toneClasses[severity.tone]}`}>
            {severity.label}
          </Badge>
          {d.event_kind === "finding_status_changed" && (
            <Badge variant="outline" className={badgeClass}>
              {t("Status change")}
            </Badge>
          )}
          <span className="text-muted-foreground text-xs tabular-nums">#{d.id}</span>
        </div>
        <p className="mt-1 font-medium leading-snug">{d.title || t("(untitled)")}</p>
      </TableCell>
      <TableCell className={`${cellClass} col-span-full`}>
        <div className="flex @5xl/deliveries:flex-col flex-wrap items-baseline gap-x-2 gap-y-1">
          <span>{d.channel_name}</span>
          <time className="text-muted-foreground text-xs tabular-nums" dateTime={d.created_at}>
            {formatTime(d.created_at)}
          </time>
        </div>
      </TableCell>
      <TableCell className={`${cellClass} col-span-full`}>
        <div className="flex @5xl/deliveries:flex-col flex-wrap @5xl/deliveries:items-start items-center gap-x-2 gap-y-1">
          <Badge variant="outline" className={`${badgeClass} ${tone}`}>
            {deliveryLabel()}
          </Badge>
          <span className="text-muted-foreground text-xs">
            {t("Attempts")} · {d.attempts}
          </span>
        </div>
      </TableCell>
      <TableCell
        className={`${cellClass} col-span-full text-muted-foreground text-xs leading-relaxed ${!d.last_error && !d.reviewed_at ? "hidden" : ""}`}
      >
        {d.last_error &&
          (d.last_error.length > 180 ? (
            <details>
              <summary className="cursor-pointer py-1 font-medium text-foreground">{t("Error")}</summary>
              <p className="whitespace-pre-wrap" title={d.last_error}>
                {deliveryHoldMessage(d)}
              </p>
            </details>
          ) : (
            <p className="whitespace-pre-wrap" title={d.last_error}>
              {deliveryHoldMessage(d)}
            </p>
          ))}
        {d.reviewed_at && (
          <details>
            <summary className="cursor-pointer py-1 font-medium text-foreground">
              {d.review_actor} · <time dateTime={d.reviewed_at}>{formatTime(d.reviewed_at)}</time>
            </summary>
            <p className="whitespace-pre-wrap">{d.review_reason}</p>
          </details>
        )}
      </TableCell>
      <TableCell className={`${cellClass} col-start-2 row-start-1 text-right ${!review && !retry ? "hidden" : ""}`}>
        {review && (
          <Button
            size="sm"
            className="h-auto min-h-9 @5xl/deliveries:max-w-full max-w-28 whitespace-normal py-1.5"
            variant="outline"
            aria-label={`${t("Review")} #${d.id}`}
            disabled={unavailable}
            onClick={onReview}
          >
            {t("Review")}
          </Button>
        )}
        {retry && (
          <Button
            size="sm"
            className="h-auto min-h-9 @5xl/deliveries:max-w-full max-w-28 whitespace-normal py-1.5"
            variant="outline"
            aria-label={`${t("Retry")} #${d.id}`}
            disabled={unavailable || retrying}
            onClick={onRetry}
          >
            <RotateCcwIcon /> {t("Retry")}
          </Button>
        )}
      </TableCell>
    </TableRow>
  );
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(intlLocale, { hour12: false });
}
