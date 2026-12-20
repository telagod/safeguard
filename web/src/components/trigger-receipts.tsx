"use client";

import { RefreshCwIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import { toneClasses } from "@/lib/status";
import type { TriggerDelivery } from "@/lib/types";

type HistoryProps = {
  rows?: TriggerDelivery[];
  label: string;
  loading: boolean;
  failed: boolean;
  refresh: () => void;
  previous?: () => void;
  next?: () => void;
};

function eventLabel(kind: string) {
  switch (kind) {
    case "interval":
      return t("Interval");
    case "task_create":
      return t("task created");
    case "task_timeout":
      return t("task timeout");
    case "goal_met":
      return t("goal met");
    case "tool_call":
      return t("Tool call");
    case "finding":
      return t("New finding");
    case "asset_drift":
      return t("asset drift");
    default:
      return kind;
  }
}

function outcome(row: TriggerDelivery) {
  if (row.outcome === "recorded") return [t("Input recorded"), toneClasses.blue];
  if (row.outcome === "failed") return [t("Failed"), toneClasses.red];
  if (row.outcome === "skipped") return [t("Skipped"), toneClasses.neutral];
  return [row.reason === "awaiting_input" ? t("Awaiting input") : t("Unconfirmed"), toneClasses.amber];
}

function reasonText(reason: string) {
  switch (reason) {
    case "cursor_passed":
      return t("The scheduler had already passed this event");
    case "before_subscription":
      return t("Before subscription");
    case "before_scan_cutoff":
      return t("Before this scheduler started");
    case "interrupted_before_input":
      return t("Interrupted before recording input");
    case "subscription_changed":
    case "subscription_or_source_changed":
      return t("Subscription or source changed");
    case "finding_unavailable":
      return t("Finding unavailable");
    case "agent_unavailable":
      return t("Agent unavailable");
    case "runtime_unavailable":
      return t("Runtime unavailable");
    case "input_not_recorded":
      return t("Input was not recorded");
    case "report_not_admitted":
    case "report_not_due":
      return t("Report not scheduled");
    case "unconfirmed":
    case "awaiting_input":
    case "conversation_input_recorded":
      return null;
    default:
      return reason;
  }
}

export function TriggerReceipts({ rows, label, loading, failed, refresh, previous, next }: HistoryProps) {
  return (
    <section aria-label={t("Trigger history")} aria-busy={loading} className="min-w-0 space-y-2 rounded-md border p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-medium text-sm">{t("Trigger history")}</h3>
        <span className={failed ? "text-destructive text-xs" : "text-muted-foreground text-xs"} role="status">
          {label}
        </span>
        <Button variant="outline" size="sm" className="ml-auto" onClick={refresh} disabled={loading}>
          <RefreshCwIcon className={loading ? "animate-spin" : ""} />
          {t("Refresh")}
        </Button>
      </div>
      <p className="text-muted-foreground text-xs">
        {t("Only “Input recorded” confirms that the conversation saved the input. Execution may still be pending.")}
      </p>
      {rows?.length === 0 && !failed && <p className="py-2 text-muted-foreground text-sm">{t("No trigger history")}</p>}
      {rows && rows.length > 0 && (
        <ol className="max-h-80 divide-y overflow-y-auto text-xs tabular-nums [overflow-wrap:anywhere]">
          {rows.map((row) => {
            const [status, tone] = outcome(row);
            const reason = reasonText(row.reason);
            return (
              <li key={row.id} className="grid gap-1.5 py-2.5 pr-1">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="outline" className={tone}>
                    {status}
                  </Badge>
                  <span>
                    {eventLabel(row.event_kind)}{" "}
                    {row.event_id > 0 && row.event_kind !== "interval" && `#${row.event_id}`}
                  </span>
                  {row.task_id > 0 && <span>{t("Task #{id}", { id: row.task_id })}</span>}
                  <time dateTime={row.created_at} title={row.created_at} className="ml-auto text-muted-foreground">
                    {formatShortDateTime(row.created_at, { year: true })}
                  </time>
                </div>
                <div className="flex flex-wrap gap-x-3 gap-y-1 text-muted-foreground">
                  <span>#{row.id}</span>
                  <span>
                    {t("Trigger #{id} · revision {revision}", {
                      id: row.trigger_id,
                      revision: row.subscription_revision,
                    })}
                  </span>
                  {row.conversation_id && <span>{t("Conversation #{id}", { id: row.conversation_id })}</span>}
                  {row.input_activity_id && (
                    <span>
                      {t("Input")} #{row.input_activity_id}
                    </span>
                  )}
                  {reason && <span title={row.reason}>{reason}</span>}
                </div>
              </li>
            );
          })}
        </ol>
      )}
      {(previous ?? next) && (
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="outline" onClick={previous} disabled={!previous || loading}>
            {t("Previous")}
          </Button>
          <Button size="sm" variant="outline" onClick={next} disabled={!next || loading || failed}>
            {t("Next")}
          </Button>
        </div>
      )}
    </section>
  );
}
