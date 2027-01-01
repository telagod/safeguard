"use client";

import * as React from "react";

import Link from "next/link";

import {
  ActivityIcon,
  ArrowLeftRightIcon,
  BotIcon,
  CheckCircle2Icon,
  ChevronRightIcon,
  CompassIcon,
  GlobeIcon,
  MessageSquareIcon,
  PlayCircleIcon,
  RadarIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  ShieldCheckIcon,
  SquareIcon,
} from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { activityStreamUrl, api, streamToken, streamUnauthorized } from "@/lib/api";
import { SSEStream } from "@/lib/sse";
import { formatRelativeTime } from "@/lib/time";
import type { ActivityItem } from "@/lib/types";

const KIND_ICON: Record<string, React.ReactNode> = {
  bot_created: <BotIcon className="size-4" />,
  chat_reply: <MessageSquareIcon className="size-4" />,
  circuit_breaker: <ShieldAlertIcon className="size-4 text-amber-500" />,
  continue_goal: <RefreshCwIcon className="size-4" />,
  decision: <ActivityIcon className="size-4" />,
  handoff: <ArrowLeftRightIcon className="size-4" />,
  model_error: <ShieldAlertIcon className="size-4 text-red-500" />,
  patrol: <RadarIcon className="size-4" />,
  run_event: <ActivityIcon className="size-4" />,
  run_launched: <PlayCircleIcon className="size-4 text-blue-500" />,
  run_message: <MessageSquareIcon className="size-4" />,
  run_scope: <GlobeIcon className="size-4" />,
  run_steer: <CompassIcon className="size-4" />,
  verify_launched: <ShieldCheckIcon className="size-4 text-emerald-500" />,
  run_finished: <CheckCircle2Icon className="size-4 text-emerald-500" />,
  run_loot: <ShieldAlertIcon className="size-4 text-red-500" />,
  run_stopped: <SquareIcon className="size-4" />,
  budget_exhausted: <ShieldAlertIcon className="size-4 text-amber-500" />,
};

function parseDetail(raw: string | undefined): Record<string, unknown> | null {
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? (parsed as Record<string, unknown>) : null;
  } catch {
    return null;
  }
}

function activityKindLabel(kind: string, detail: Record<string, unknown> | null): string {
  if (kind === "run_event" && typeof detail?.kind === "string" && detail.kind) {
    const sub = detail.kind;
    switch (sub) {
      case "run_started":
        return t("Run started");
      case "run_finished":
        return t("Run finished");
      case "hypothesis_done":
        return t("Hypothesis verified");
      case "loot":
        return t("Finding discovered");
      default:
        return t("Run event");
    }
  }
  switch (kind) {
    case "bot_created":
      return t("Bot created");
    case "chat_reply":
      return t("Bot reply");
    case "circuit_breaker":
      return t("Circuit breaker");
    case "continue_goal":
      return t("Continue goal");
    case "decision":
      return t("Autonomous decision");
    case "handoff":
      return t("Bot handoff");
    case "model_error":
      return t("Model error");
    case "patrol":
      return t("Patrol check");
    case "run_event":
      return t("Run event");
    case "run_launched":
      return t("Run launched");
    case "run_message":
      return t("Run message");
    case "run_scope":
      return t("Scope updated");
    case "run_steer":
      return t("Run steered");
    case "verify_launched":
      return t("Verification launched");
    case "run_finished":
      return t("Run finished");
    case "run_loot":
      return t("Finding discovered");
    case "run_stopped":
      return t("Run stopped");
    case "budget_exhausted":
      return t("Budget exhausted");
    default:
      return kind;
  }
}

function extractItemNumber(item: ActivityItem, detail: Record<string, unknown> | null): string | null {
  if (detail) {
    if (typeof detail.item_number === "number" && detail.item_number > 0) return String(detail.item_number);
    if (typeof detail.item_number === "string" && /^\d+$/.test(detail.item_number)) return detail.item_number;
  }
  if (item.item_id && /^\d+$/.test(item.item_id)) return item.item_id;
  return null;
}

export function ActivityFeed() {
  const [items, setItems] = React.useState<ActivityItem[]>([]);
  const [connected, setConnected] = React.useState(false);

  React.useEffect(() => {
    const ac = new AbortController();
    api
      .activity({ limit: 40 }, ac.signal)
      .then((res) => setItems(res.items ?? []))
      .catch(() => undefined);
    return () => ac.abort();
  }, []);

  React.useEffect(() => {
    const stream = new SSEStream(activityStreamUrl(), streamToken, streamUnauthorized);
    stream.onopen = () => setConnected(true);
    stream.onerror = () => setConnected(false);
    const onMessage = (event: Event) => {
      const me = event as MessageEvent;
      if (!me.data) return;
      try {
        const payload = JSON.parse(String(me.data));
        if (payload.type === "snapshot" && Array.isArray(payload.items)) {
          setItems((payload.items as ActivityItem[]).slice(0, 200));
        } else if (payload.type === "activity" && payload.activity) {
          const a = payload.activity as ActivityItem;
          setItems((prev) => {
            if (prev.some((p) => p.id === a.id)) return prev;
            return [a, ...prev].slice(0, 200);
          });
        }
      } catch {
        // ignore
      }
    };
    stream.addEventListener("message", onMessage);
    return () => {
      stream.removeEventListener("message", onMessage);
      stream.close();
    };
  }, []);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <ActivityIcon className="size-4" />
          {t("Activity feed")}
          <Badge variant={connected ? "secondary" : "outline"}>{connected ? t("Live") : t("Connecting")}</Badge>
        </CardTitle>
        <CardDescription>{t("Real-time autonomous Bot actions and run events.")}</CardDescription>
      </CardHeader>
      <CardContent>
        {items.length === 0 ? (
          <p className="text-muted-foreground text-sm">{t("No activity yet.")}</p>
        ) : (
          <ul className="flex max-h-96 flex-col gap-1.5 overflow-y-auto pr-1">
            {items.map((item) => {
              const detail = parseDetail(item.detail);
              const label = activityKindLabel(item.kind, detail);
              const itemNumber = extractItemNumber(item, detail);
              const botLink = item.bot_id ? `/chat?bot=${encodeURIComponent(item.bot_id)}` : null;

              return (
                <li key={item.id} className="flex items-start gap-2.5 py-1.5 text-sm">
                  <span className="text-muted-foreground mt-0.5 shrink-0">
                    {KIND_ICON[item.kind] ?? <ActivityIcon className="size-4" />}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant="secondary" className="text-[11px]" title={item.kind}>
                        {label}
                      </Badge>
                      {item.bot_name &&
                        (botLink ? (
                          <Link href={botLink} className="text-xs font-medium hover:underline">
                            {item.bot_name}
                          </Link>
                        ) : (
                          <span className="text-xs font-medium">{item.bot_name}</span>
                        ))}
                      <span className="text-muted-foreground text-xs">{formatRelativeTime(item.created_at)}</span>
                    </div>
                    <p className="text-muted-foreground mt-0.5 text-xs leading-relaxed break-words">{item.summary}</p>
                    <div className="mt-1 flex flex-wrap items-center gap-2.5">
                      {item.run_id && (
                        <Link
                          href={`/runs/detail?id=${encodeURIComponent(item.run_id)}`}
                          className="text-primary inline-flex items-center gap-0.5 font-mono text-[11px] hover:underline"
                        >
                          {item.run_id.slice(0, 18)}
                          <ChevronRightIcon className="size-3" />
                        </Link>
                      )}
                      {itemNumber && (
                        <Link
                          href={`/chat?item=${encodeURIComponent(itemNumber)}`}
                          className="text-primary inline-flex items-center gap-0.5 text-[11px] hover:underline"
                        >
                          {t("Item #{num}", { num: itemNumber })}
                          <ChevronRightIcon className="size-3" />
                        </Link>
                      )}
                      {!item.run_id && !itemNumber && botLink && (
                        <Link
                          href={botLink}
                          className="text-primary inline-flex items-center gap-0.5 text-[11px] hover:underline"
                        >
                          {t("Open chat")}
                          <ChevronRightIcon className="size-3" />
                        </Link>
                      )}
                    </div>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
