"use client";

import { useEffect, useState } from "react";

import Link from "next/link";

import { ArrowUpRight, RefreshCw, X } from "lucide-react";

import { OfflineIndicator } from "@/components/pwa/offline-indicator";
import { Button } from "@/components/ui/button";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api, TARGET_GATE_POSTURE_REFRESH_EVENT } from "@/lib/api";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { setVisibleInterval } from "@/lib/polling";
import { createPostureRefresher } from "@/lib/target-gate-posture";

const UPDATE_DISMISSED_KEY = "safeguard-update-dismissed";

type Posture = { kind: "loading" } | { kind: "unavailable" } | { kind: "ready"; ungated: number; optedOut: number };

// A gate change is a security decision. Read the committed DB state instead of
// reusing the startup warning, and keep a failed read visibly unknown.
function useDestinationPosture() {
  const [posture, setPosture] = useState<Posture>({ kind: "loading" });

  useEffect(() => {
    const refresher = createPostureRefresher(
      (signal) => api.targetGatePosture(signal),
      (result) => {
        if (
          !Number.isSafeInteger(result.ungated_unfinished_tasks) ||
          !Number.isSafeInteger(result.explicit_opt_out_tasks) ||
          result.ungated_unfinished_tasks < 0 ||
          result.explicit_opt_out_tasks < 0 ||
          result.explicit_opt_out_tasks > result.ungated_unfinished_tasks
        ) {
          setPosture({ kind: "unavailable" });
          return;
        }
        setPosture({
          kind: "ready",
          ungated: result.ungated_unfinished_tasks,
          optedOut: result.explicit_opt_out_tasks,
        });
      },
      () => setPosture({ kind: "unavailable" }),
    );

    void refresher.refresh();
    const stop = setVisibleInterval(refresher.refresh, 15_000);
    window.addEventListener("focus", refresher.refresh);
    window.addEventListener(TARGET_GATE_POSTURE_REFRESH_EVENT, refresher.refresh);
    return () => {
      refresher.dispose();
      stop();
      window.removeEventListener("focus", refresher.refresh);
      window.removeEventListener(TARGET_GATE_POSTURE_REFRESH_EVENT, refresher.refresh);
    };
  }, []);

  return posture;
}

export function SystemStatus() {
  const health = useSnapshot("health", api.health, 30000);
  const [dismissed, setDismissed] = useState(() => getLocalStorageValue(UPDATE_DISMISSED_KEY));
  const latest = !health.error && health.value?.latest_version;
  const isolation = !health.error ? health.value?.isolation : undefined;
  const posture = useDestinationPosture();
  return (
    <section className="min-w-0 divide-y rounded-lg border bg-card text-sm">
      <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3">
        <h2 className="font-semibold">{t("System status")}</h2>
        <div className="flex flex-wrap items-center gap-2">
          <OfflineIndicator />
          <span className="text-xs text-muted-foreground">{snapshotLabel(health)}</span>
          <Button
            size="icon-sm"
            variant="ghost"
            disabled={health.refreshing}
            aria-label={t("Refresh")}
            onClick={() => {
              void health.refresh();
              window.dispatchEvent(new Event(TARGET_GATE_POSTURE_REFRESH_EVENT));
            }}
          >
            <RefreshCw />
          </Button>
        </div>
      </div>
      <div className="flex items-center justify-between gap-2 px-4 py-3">
        <span>SAFEGUARD</span>
        <span className="font-mono text-xs">{health.error ? t("Unavailable") : health.value?.version || "—"}</span>
      </div>
      {latest && dismissed !== latest && (
        <div className="flex items-center justify-between gap-2 px-4 py-3">
          <a
            href="https://github.com/telagod/safeguard/releases"
            target="_blank"
            rel="noreferrer"
            className="underline-offset-4 hover:underline"
          >
            {t("SAFEGUARD {version} is available. See the release notes.", { version: latest })}
          </a>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("Dismiss update notice")}
            onClick={() => {
              setLocalStorageValue(UPDATE_DISMISSED_KEY, latest);
              setDismissed(latest);
            }}
          >
            <X />
          </Button>
        </div>
      )}
      <div className="space-y-1.5 px-4 py-3">
        <div className="flex flex-wrap justify-between gap-2">
          <span>{t("Agent isolation")}</span>
          <span>
            {isolation?.mode === "isolated"
              ? t("Isolated")
              : isolation?.mode === "degraded"
                ? t("Degraded")
                : health.refreshing
                  ? t("Loading…")
                  : t("Unknown")}
          </span>
        </div>
        {isolation?.mode === "degraded" && (
          <p className="text-xs leading-relaxed text-destructive" title={isolation.reason}>
            {t(
              "Agent isolation is degraded: agent shells, tools and file tools run with the server's identity and may read its keys, config and database credentials.",
            )}
          </p>
        )}
      </div>
      <div className="space-y-1.5 px-4 py-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span>
            {t("Destination approvals")} · {t("All companies")}
          </span>
          <Link href="/function/tasks" className="inline-flex items-center gap-1 text-xs hover:underline">
            {t("View tasks")}
            <ArrowUpRight className="size-3.5" />
          </Link>
        </div>
        <p className="text-xs leading-relaxed text-muted-foreground">
          {posture.kind === "loading"
            ? t("Loading…")
            : posture.kind === "unavailable"
              ? t("Destination-gate status is unavailable. Check task settings before proceeding.")
              : t(
                  "Destination approvals are off for {count} unfinished tasks ({optOut} explicit opt-outs). Other network controls apply separately.",
                  { count: posture.ungated, optOut: posture.optedOut },
                )}
        </p>
      </div>
    </section>
  );
}
