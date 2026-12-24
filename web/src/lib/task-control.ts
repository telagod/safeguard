import { t } from "@/i18n";
import type { Task } from "@/lib/types";

type ControlReceipt = { id: string; queued?: boolean; status?: string; stop_error?: string };

export function controlMessage({ id, queued, status, stop_error }: ControlReceipt) {
  if (status === "stop_unconfirmed" || stop_error)
    return {
      warning: true,
      text: [t("Task #{id} · stop unconfirmed", { id }), stop_error].filter(Boolean).join(" · "),
    };
  if (status === "stopping") return { warning: true, text: `#${id} · ${t("Stopping")}` };
  if (queued || status === "queued") return { warning: false, text: `#${id} · ${t("Queued")}` };
  if (status === "paused") return { warning: false, text: t("Task #{id} paused", { id }) };
  if (status === "running") return { warning: false, text: `#${id} · ${t("Running")}` };
  return { warning: true, text: `#${id} · ${t("Receipt unknown")}` };
}

type WorkState = Pick<
  Task,
  | "work_revision"
  | "initialization_pending"
  | "initialization_requires_review"
  | "settlement_requires_review"
  | "paused"
  | "status"
>;

export function workRevision(task?: WorkState) {
  const revision = task?.work_revision;
  return typeof revision === "string" && /^[0-9]+$/.test(revision) ? revision : undefined;
}

export function reviewBlocksControl(
  task: WorkState | undefined,
  action: "pause" | "resume" | "resume_planning" | "confirm_initialization",
) {
  if (action === "pause" || action === "confirm_initialization") return false;
  return task?.initialization_requires_review === true || task?.settlement_requires_review === true;
}

export function initializationMessage(task: WorkState) {
  if (task.initialization_requires_review === true) {
    return t("Initialization stopped after some goals were saved. Resume is blocked.");
  }
  if (task.initialization_pending !== true) return undefined;
  if (task.paused ?? task.status === "paused")
    return t("Initialization is incomplete. Check the goals before resuming.");
  return t("Initialization pending. Wait for the goal list to be confirmed.");
}

// This records the detail snapshot seen when submitting. A control receipt
// says nothing about which work revision was ultimately committed.
export type TaskControlNotice = { text: string; submittedRevision?: string };

export function receiptHeading(notice: TaskControlNotice, currentRevision?: string) {
  return notice.submittedRevision === currentRevision ? t("Last receipt") : t("Earlier control request");
}
