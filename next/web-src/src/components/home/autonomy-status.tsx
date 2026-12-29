"use client";

import { ActivityIcon, BotIcon, PlayCircleIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";

/** Compact status strip: current autonomy mode, live Bots and active sandbox runs. */
export function AutonomyStatus() {
  const snap = useSnapshot(
    "home:autonomy",
    async (signal) => {
      const [act, bots] = await Promise.all([
        api.activity({ limit: 1 }, signal).catch(() => undefined),
        api.bots(signal).catch(() => undefined),
      ]);
      return { mode: act?.autonomy_mode ?? "full_auto", bots: bots?.items ?? [] };
    },
    5_000,
  );

  const mode = snap.value?.mode ?? "full_auto";
  const bots = snap.value?.bots ?? [];
  const thinking = bots.filter((b) => b.state === "thinking").length;
  const active = bots.reduce((sum, b) => sum + (b.active_runs ?? 0), 0);
  const fullAuto = mode === "full_auto";

  return (
    <Card size="sm">
      <CardContent className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5 text-xs">
        <span className="flex items-center gap-1.5 font-medium">
          <ActivityIcon className="size-3.5" aria-hidden="true" />
          {t("Autonomy")}
        </span>
        <Badge variant={fullAuto ? "secondary" : "outline"}>{fullAuto ? t("Full auto") : t("Supervised")}</Badge>
        <span className="text-muted-foreground flex items-center gap-1.5">
          <BotIcon className="size-3.5" aria-hidden="true" />
          {t("{count} bots", { count: bots.length })}
          {thinking > 0 && (
            <span className="text-foreground font-medium">{t("{count} thinking", { count: thinking })}</span>
          )}
        </span>
        <span className="text-muted-foreground flex items-center gap-1.5">
          <PlayCircleIcon className="size-3.5" aria-hidden="true" />
          {t("{count} active runs", { count: active })}
        </span>
        <span className="text-muted-foreground">
          {fullAuto
            ? t("Bots act immediately; every action streams to the activity feed below.")
            : t("Over-threshold actions wait for your approval.")}
        </span>
      </CardContent>
    </Card>
  );
}
