"use client";

import { useEffect, useState } from "react";

import Link from "next/link";

import { ShieldAlertIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverHeader, PopoverTitle, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { api, TARGET_GATE_POSTURE_REFRESH_EVENT } from "@/lib/api";
import { setVisibleInterval } from "@/lib/polling";
import { createPostureRefresher } from "@/lib/target-gate-posture";
import { cn } from "@/lib/utils";

type Posture = { kind: "loading" } | { kind: "unavailable" } | { kind: "ready"; ungated: number; optedOut: number };

// A gate change is a security decision. Read the committed DB state instead of
// reusing the startup warning, and keep a failed read visibly unknown.
export function TargetGatePostureNotification({ compact = false }: { compact?: boolean }) {
  const [posture, setPosture] = useState<Posture>({ kind: "loading" });
  const [open, setOpen] = useState(false);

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

  if (posture.kind === "loading" || (posture.kind === "ready" && posture.ungated === 0)) return null;

  const isUnavailable = posture.kind === "unavailable";
  const label = isUnavailable
    ? t("Destination-gate status is unavailable. Check task settings before proceeding.")
    : t("Destination approvals off ({count})", { count: posture.ungated });
  const shortTitle = isUnavailable ? t("Destination-gate status unavailable") : t("Destination approvals off");

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-label={label}
          title={label}
          className="h-7 shrink-0 gap-1.5 border-amber-500/40 bg-amber-500/10 px-2 text-amber-900 hover:bg-amber-500/20 hover:text-amber-950 dark:text-amber-200 dark:hover:text-amber-100"
        >
          <ShieldAlertIcon className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
          <span className={cn("hidden text-xs font-medium", compact ? "xl:inline" : "md:inline")}>{shortTitle}</span>
          <span className="inline-flex min-w-4 items-center justify-center rounded-full bg-amber-500/20 px-1 text-[11px] font-semibold tabular-nums">
            {posture.kind === "ready" ? posture.ungated : "!"}
          </span>
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-[min(22rem,calc(100vw-2rem))] gap-3 p-3.5">
        <div role="alert" className="flex flex-col gap-3">
          <div className="flex items-start gap-2.5">
            <ShieldAlertIcon className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
            <PopoverHeader className="min-w-0 flex-1">
              <PopoverTitle className="text-sm">{shortTitle}</PopoverTitle>
            </PopoverHeader>
          </div>
          <p className="text-xs leading-relaxed text-muted-foreground">
            {isUnavailable
              ? t("Destination-gate status is unavailable. Check task settings before proceeding.")
              : t(
                  "Destination approvals are off for {count} unfinished tasks ({optOut} explicit opt-outs). Other network controls apply separately.",
                  {
                    count: posture.ungated,
                    optOut: posture.optedOut,
                  },
                )}
          </p>
          <div className="flex justify-end">
            <Button asChild size="sm" variant="outline" onClick={() => setOpen(false)}>
              <Link prefetch={false} href="/function/tasks">
                {t("View tasks")}
              </Link>
            </Button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
