"use client";

import { CircleAlertIcon, InfoIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { initializationMessage, reviewBlocksControl } from "@/lib/task-control";
import type { Task } from "@/lib/types";

export function TaskWorkRevision({ revision }: { revision?: string }) {
  if (revision === undefined) return null;
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button
          variant="ghost"
          size="xs"
          className="h-auto min-w-0 max-w-full whitespace-normal py-1 font-normal text-muted-foreground"
        >
          <span className="min-w-0 tabular-nums [overflow-wrap:anywhere]">
            {t("Work revision {revision}", { revision })}
          </span>
          <InfoIcon className="size-3.5 shrink-0" aria-hidden />
        </Button>
      </PopoverTrigger>
      <PopoverContent className="max-w-[calc(100vw-2rem)] text-xs leading-relaxed">
        {t(
          "Changes to goals or pending work, and pausing the task, can invalidate a prior closure. The revision does not count runs.",
        )}
      </PopoverContent>
    </Popover>
  );
}

export function TaskReviewGuidance({
  task,
  onReview,
  onConfirmInitialization,
}: {
  task: Task;
  onReview: (tab: "overview" | "sessions") => void;
  onConfirmInitialization?: () => void;
}) {
  const initialization = initializationMessage(task);
  const settlement = task.settlement_requires_review === true;
  if (!initialization && !settlement) return null;
  const blocked = reviewBlocksControl(task, "resume");
  const paused = task.paused ?? task.status === "paused";
  return (
    <div
      id="task-review-guidance"
      role="status"
      className={
        blocked
          ? "min-w-0 space-y-1 rounded-md border border-amber-500/40 bg-amber-500/10 px-2 py-1 text-xs [overflow-wrap:anywhere]"
          : "min-w-0 text-muted-foreground text-xs [overflow-wrap:anywhere]"
      }
    >
      {initialization && (
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="flex min-w-0 items-start gap-1.5">
            {task.initialization_requires_review === true && (
              <CircleAlertIcon className="size-4 shrink-0" aria-hidden />
            )}
            {initialization}
          </span>
          {(task.initialization_requires_review === true || paused) && (
            <Button variant="link" size="xs" className="px-0 underline" onClick={() => onReview("overview")}>
              {t("Review goals")}
            </Button>
          )}
          {task.initialization_requires_review === true && onConfirmInitialization && (
            <Button variant="link" size="xs" className="px-0 underline" onClick={onConfirmInitialization}>
              {t("Confirm goals and resume")}
            </Button>
          )}
        </div>
      )}
      {settlement && (
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="flex min-w-0 items-start gap-1.5">
            <CircleAlertIcon className="size-4 shrink-0" aria-hidden />
            {t("Task closure is unconfirmed. Resume is blocked. Treat prior drafts as provisional.")}
          </span>
          <Button variant="link" size="xs" className="px-0 underline" onClick={() => onReview("sessions")}>
            {t("Review sessions")}
          </Button>
        </div>
      )}
    </div>
  );
}
