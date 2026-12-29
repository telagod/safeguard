"use client";

import * as React from "react";

import Link from "next/link";

import {
  ActivityIcon,
  BotIcon,
  CheckCircle2Icon,
  ChevronRightIcon,
  PlayCircleIcon,
  ShieldAlertIcon,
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
  run_launched: <PlayCircleIcon className="size-4" />,
  run_finished: <CheckCircle2Icon className="size-4" />,
  run_loot: <ShieldAlertIcon className="size-4" />,
  run_stopped: <SquareIcon className="size-4" />,
  decision: <ActivityIcon className="size-4" />,
  circuit_breaker: <ShieldAlertIcon className="size-4" />,
  model_error: <ShieldAlertIcon className="size-4" />,
  budget_exhausted: <ShieldAlertIcon className="size-4" />,
  run_steer: <PlayCircleIcon className="size-4" />,
  run_scope: <PlayCircleIcon className="size-4" />,
  handoff: <BotIcon className="size-4" />,
  chat_reply: <BotIcon className="size-4" />,
  patrol: <ActivityIcon className="size-4" />,
};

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
          <ul className="flex max-h-96 flex-col gap-1.5">
            {items.map((item) => (
              <li key={item.id} className="flex items-start gap-2 py-1.5 text-sm">
                <span className="text-muted-foreground mt-0.5">{KIND_ICON[item.kind] ?? null}</span>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge>{item.kind}</Badge>
                    {item.bot_name && <span className="font-medium">{item.bot_name}</span>}
                    <span className="text-muted-foreground text-xs">{formatRelativeTime(item.created_at)}</span>
                  </div>
                  <p className="text-muted-foreground mt-0.5 break-words">{item.summary}</p>
                  {item.run_id && (
                    <Link
                      href={`/runs/detail?id=${encodeURIComponent(item.run_id)}`}
                      className="text-primary inline-flex items-center gap-1 text-xs hover:underline"
                    >
                      {item.run_id}
                      <ChevronRightIcon className="size-3" />
                    </Link>
                  )}
                </div>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
