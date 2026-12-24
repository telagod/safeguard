"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  ArchiveIcon,
  ArrowLeftIcon,
  BrainIcon,
  ChevronDownIcon,
  CircleAlertIcon,
  ClockIcon,
  FolderOpenIcon,
  MoreVerticalIcon,
  PauseIcon,
  PlayIcon,
  ShieldAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ThemeToggleButton } from "@/app/(main)/_components/main-content";
import { PlaintextNotice } from "@/components/plaintext-notice";
import { StatusBadge } from "@/components/status-badge";
import { TaskLLMProfileChain } from "@/components/task-llm-profile-chain";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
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
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Spinner } from "@/components/ui/spinner";
import { Tabs, TabsContent } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import {
  controlMessage,
  receiptHeading,
  reviewBlocksControl,
  type TaskControlNotice,
  workRevision,
} from "@/lib/task-control";
import type { LLMProfile, Task } from "@/lib/types";
import { cn } from "@/lib/utils";

import { ScopeApprovalBanner } from "./_components/scope-approval-banner";
import { ScopeReviewDialog, useTaskScope } from "./_components/scope-review-dialog";
import { defaultTaskTab, TASK_TABS, TaskNavigation, type TaskTab } from "./_components/task-navigation";
import { TaskReviewGuidance, TaskWorkRevision } from "./_components/task-work-status";
import { initialTaskDetailState, taskDetailReducer } from "./_state/task-detail.reducer";
import { initTaskLLMControlState, type TaskLLMDraft, taskLLMControlReducer } from "./_state/task-llm-control.reducer";
import { FindingsTab } from "./_tabs/findings-tab";
import { OverviewTab } from "./_tabs/overview-tab";

// Keep the default view and the direct jump to task goals synchronous.
// Heavy secondary panels load only when Radix mounts their active content.
const AssetsTab = React.lazy(() => import("./_tabs/assets-tab").then((m) => ({ default: m.AssetsTab })));
const BroadcastTab = React.lazy(() => import("./_tabs/broadcast-tab").then((m) => ({ default: m.BroadcastTab })));
const CoverageGraphTab = React.lazy(() =>
  import("./_tabs/coverage-graph-tab").then((m) => ({ default: m.CoverageGraphTab })),
);
const CredentialsTab = React.lazy(() => import("./_tabs/credentials-tab").then((m) => ({ default: m.CredentialsTab })));
const GraphTab = React.lazy(() => import("./_tabs/graph-tab").then((m) => ({ default: m.GraphTab })));
const InterceptTab = React.lazy(() => import("./_tabs/intercept-tab").then((m) => ({ default: m.InterceptTab })));
const ReportTab = React.lazy(() => import("./_tabs/report-tab").then((m) => ({ default: m.ReportTab })));
const RetestsTab = React.lazy(() => import("./_tabs/retests-tab").then((m) => ({ default: m.RetestsTab })));
const SessionsTab = React.lazy(() => import("./_tabs/sessions-tab").then((m) => ({ default: m.SessionsTab })));

function TaskPanel({ children, ...props }: React.ComponentProps<typeof TabsContent>) {
  return (
    <TabsContent {...props}>
      <React.Suspense
        fallback={
          <p role="status" aria-busy="true" className="py-4 text-center text-muted-foreground text-sm">
            {t("Loading…")}
          </p>
        }
      >
        {children}
      </React.Suspense>
    </TabsContent>
  );
}

function taskProfileIDs(task: Task): string[] {
  if (task.llm_profile_ids && task.llm_profile_ids.length > 0) {
    return task.llm_profile_ids.map(String);
  }
  return task.llm_profile_id ? [String(task.llm_profile_id)] : [];
}

function taskLLMDraft(task: Task): TaskLLMDraft {
  const profileIDs = taskProfileIDs(task);
  return {
    profileIDs,
    rotate: task.llm_rotate ?? false,
    activeProfileID: task.active_llm_profile_id ? String(task.active_llm_profile_id) : (profileIDs[0] ?? ""),
  };
}

function TaskLLMControl({ task, profiles, onUpdated }: { task: Task; profiles: LLMProfile[]; onUpdated: () => void }) {
  const [state, dispatch] = React.useReducer(taskLLMControlReducer, task, (initialTask) =>
    initTaskLLMControlState(taskLLMDraft(initialTask)),
  );
  const { open } = state;
  const saving = state.requests.save.pending;
  const { profileIDs, rotate: llmRotate, activeProfileID } = state.draft;
  const popoverContentRef = React.useRef<HTMLDivElement>(null);

  const chain = taskProfileIDs(task);
  const exhausted = task.llm_failover_state === "chain_exhausted";
  // The chain can be edited in any state, terminal included: after the task ends the main agent conversation still uses this chain,
  // and a broken model on it must be replaceable, or a completed task could no longer be interacted with.
  const terminal = ["done", "failed", "timeout"].includes(task.status);
  // A null active profile on an exhausted, non-empty chain is a persisted end
  // cursor. Keep the status display honest; choosing the first profile is only
  // the editor's reset draft and does not mean it is currently active.
  let activeID = chain[0] ?? "";
  if (exhausted) activeID = "";
  if (task.active_llm_profile_id) activeID = String(task.active_llm_profile_id);
  const activeProfile = profiles.find((profile) => profile.id === activeID);
  function configurationLabel() {
    if (exhausted) {
      return t("Configuration chain exhausted");
    }
    if (task.llm_rotate) {
      return t("Worker rotation ({count})", { count: chain.length });
    }
    return activeProfile?.name ?? (activeID ? t("Config #{id}", { id: activeID }) : t("Follow default config"));
  }
  const currentLabel = configurationLabel();
  const activeIndex = chain.indexOf(activeID);
  const backupCount = activeIndex >= 0 ? Math.max(0, chain.length - activeIndex - 1) : 0;
  const currentTitle = [
    currentLabel,
    activeProfile?.model,
    backupCount > 0 ? t("{count} backups", { count: backupCount }) : "",
  ]
    .filter(Boolean)
    .join(" · ");
  let editorDescription = t(
    "Rotation changes apply to new worker intents. Profile changes apply to subsequent LLM calls; in-flight calls keep their provider. Saving resets exhausted profiles.",
  );
  if (terminal) editorDescription = t("The task has ended; changes only affect subsequent main agent conversations.");
  let saveLabel = t("Save");
  if (exhausted) saveLabel = t("Save and reset");
  if (saving) saveLabel = t("Saving");

  const syncDraft = React.useCallback(() => {
    dispatch({ type: "draftReset", draft: taskLLMDraft(task) });
  }, [task]);

  const handleOpenChange = (next: boolean) => {
    dispatch({ type: "openChanged", open: next });
    if (next) syncDraft();
  };

  const save = async () => {
    dispatch({ type: "request/started", key: "save" });
    try {
      const result = await api.updateTaskLLMProfiles(
        task.id,
        profileIDs.map(Number),
        activeProfileID ? Number(activeProfileID) : undefined,
        llmRotate,
      );
      if (result.switch_event) {
        toast.info(result.switch_event.summary, { id: `task-${task.id}-llm-${result.switch_event.seq}` });
      } else {
        toast.success(
          result.reopened_intents > 0
            ? t("LLM configs updated and {count} quota-blocked intents reopened", { count: result.reopened_intents })
            : t("LLM configs updated"),
        );
      }
      dispatch({ type: "openChanged", open: false });
      onUpdated();
    } catch (error) {
      toast.error(t("Update failed: {error}", { error: (error as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "save" });
    }
  };

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <Button
          size="icon-sm"
          variant={exhausted ? "destructive" : "ghost"}
          aria-label={t("View or switch the task LLM config")}
          title={currentTitle}
        >
          <BrainIcon />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        ref={popoverContentRef}
        align="end"
        className="max-h-[80dvh] w-[min(28rem,calc(100vw-2rem))] gap-4 overflow-y-auto p-4"
      >
        <PopoverHeader>
          <PopoverTitle>
            {task.llm_rotate ? t("Task LLM config chain · Worker rotation on") : t("Task LLM config chain")}
          </PopoverTitle>
          <p className="text-sm [overflow-wrap:anywhere]">{currentTitle}</p>
          <PopoverDescription>{editorDescription}</PopoverDescription>
        </PopoverHeader>

        {exhausted && (
          <Alert variant="destructive">
            <CircleAlertIcon />
            <AlertTitle>{t("Configuration chain quota exhausted")}</AlertTitle>
            <AlertDescription>
              {task.llm_failover_reason ??
                t("All selected configs were judged to be out of quota. Saving the chain resets the failure state.")}
            </AlertDescription>
          </Alert>
        )}

        <TaskLLMProfileChain
          profiles={profiles}
          value={profileIDs}
          rotate={llmRotate}
          onRotateChange={(rotate) => dispatch({ type: "rotateChanged", rotate })}
          onValueChange={(profileIDs) => dispatch({ type: "profileIDsChanged", profileIDs })}
          activeProfileId={activeProfileID}
          onActiveProfileChange={(next) => dispatch({ type: "activeProfileChanged", activeProfileID: next })}
          inputId="task-llm-profiles"
          disabled={saving}
          portalContainer={popoverContentRef}
        />

        <div className="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => dispatch({ type: "openChanged", open: false })}
          >
            {t("Close")}
          </Button>
          <Button type="button" size="sm" onClick={save} disabled={saving}>
            {saving && <Spinner data-icon="inline-start" />}
            {saveLabel}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

function TaskDetailRoute() {
  const id = useSearchParams().get("id")?.trim();
  if (!id) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-10 text-center">
        <p role="alert" className="text-muted-foreground">
          {t("Missing task ID")}
        </p>
        <Button asChild variant="outline">
          <Link href="/function/tasks">
            <ArrowLeftIcon /> {t("Back to task list")}
          </Link>
        </Button>
      </div>
    );
  }
  return <TaskDetailInner key={id} id={id} />;
}

function TaskDetailInner({ id }: { id: string }) {
  const router = useRouter();
  const [state, dispatch] = React.useReducer(taskDetailReducer, initialTaskDetailState);
  const detail = useSnapshot(id, async (signal) => {
    const task = await api.task(id, signal);
    if (task.id !== id) throw new Error(t("Request changed. Review it again."));
    return task;
  });
  const scopeState = useTaskScope(id);
  const stats = useSnapshot(id, (signal) => api.stats(id, signal));
  const task = detail.value;
  const active = stats.value?.active_task;
  const currentEngine = !stats.error && active?.id === task?.id ? active?.engine_mode : undefined;
  const paused = task?.paused ?? task?.status === "paused";
  const load = () => {
    void detail.refresh(true);
    void stats.refresh(true);
  };
  const [controlling, setControlling] = React.useState(false);
  const [receipt, setReceipt] = React.useState<TaskControlNotice>();
  const revision = workRevision(task);
  const unconfirmed = task?.status === "stop_unconfirmed";
  const stopping = task?.status === "stopping";
  const unavailable = Boolean(detail.error || controlling || stopping);
  const primaryControl = paused && !unconfirmed ? "resume" : "pause";
  const controlNeedsReview = reviewBlocksControl(task, primaryControl);
  const plannerNeedsReview = reviewBlocksControl(task, "resume_planning");
  const approvals = useSnapshot(id, (signal) => api.interceptTaskPendingSummary(id, signal));
  const approval = useSearchParams().get("approval");
  const [tab, setTab] = useQueryState("tab", defaultTaskTab(approval), TASK_TABS);
  const contentRef = React.useRef<HTMLDivElement>(null);

  // Shortcuts leave their button behind. Move focus into the destination,
  // while the tab strip itself keeps its normal arrow-key focus behavior.
  function openPanel(next: TaskTab, goals = false) {
    setTab(next);
    requestAnimationFrame(() => {
      const panel = contentRef.current?.querySelector<HTMLElement>('[role="tabpanel"][data-state="active"]');
      const target = goals ? panel?.querySelector<HTMLElement>("#task-goals") : panel;
      if (!target) return;
      target.focus({ preventScroll: true });
      if (goals) target.scrollIntoView({ block: "start" });
      else if (contentRef.current) contentRef.current.scrollTop = 0;
    });
  }

  const { profiles } = state;
  const pendingSummary = approvals.value;
  const interceptPendingCount = pendingSummary?.total ?? 0;
  const archiving = state.requests.archive.pending;
  const [archiveOpen, setArchiveOpen] = React.useState(false);
  const [forceOpen, setForceOpen] = React.useState(false);
  const mounted = React.useRef(false);
  React.useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  React.useEffect(() => {
    api
      .llmProfiles()
      .then((items) => dispatch({ type: "profilesLoaded", profiles: items }))
      .catch(() => dispatch({ type: "profilesLoaded", profiles: [] }));
  }, []);

  async function control(action: "pause" | "resume" | "resume_planning" | "recover" | "confirm_initialization") {
    if (
      !task ||
      unavailable ||
      (unconfirmed && action !== "pause" && action !== "recover" && action !== "confirm_initialization") ||
      (action !== "recover" && action !== "confirm_initialization" && reviewBlocksControl(task, action)) ||
      ["done", "failed", "timeout"].includes(task.status)
    )
      return;
    setControlling(true);
    setReceipt(undefined);
    try {
      const result = await api.controlTask(task.id, action);
      const notice = controlMessage(result);
      setReceipt({ text: notice.text, submittedRevision: revision });
      if (notice.warning) toast.warning(notice.text);
      else toast.success(notice.text);
    } catch (e) {
      setReceipt({
        text: e instanceof ApiError && e.status === 409 ? e.message : t("Receipt unknown"),
        submittedRevision: revision,
      });
      toast.error(t("Operation failed: {error}", { error: (e as Error).message }));
    } finally {
      void stats.refresh(true);
      await detail.refresh(true);
      setControlling(false);
    }
  }

  async function extendTaskTimeout(seconds: number) {
    if (!task || unavailable || unconfirmed || ["done", "failed", "timeout"].includes(task.status)) return;
    try {
      await api.extendTask(task.id, seconds);
      toast.success(t("Task extended by +{minutes}m", { minutes: Math.round(seconds / 60) }));
      load();
    } catch (e) {
      toast.error(t("Extend failed: {error}", { error: (e as Error).message }));
    }
  }

  async function archiveTask() {
    if (!task || archiving || unavailable) return;
    dispatch({ type: "request/started", key: "archive" });
    try {
      await api.archiveTask(task.id);
      if (!mounted.current) return;
      toast.success(t("Task queued for archiving"));
      router.push("/function/tasks");
    } catch (error) {
      if (!mounted.current) return;
      toast.error(t("Archive failed: {error}", { error: (error as Error).message }));
      dispatch({ type: "request/finished", key: "archive" });
    }
  }

  if (!task) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-10 text-center">
        <p className="text-muted-foreground">
          {detail.error instanceof ApiError && detail.error.status === 404
            ? t("Task {id} was deleted, archived, or does not exist", { id })
            : snapshotLabel(detail)}
        </p>
        {detail.error && (
          <Button disabled={detail.refreshing} onClick={load}>
            {t("Retry")}
          </Button>
        )}
        {detail.error && (
          <Button asChild variant="outline">
            <Link href="/function/tasks">
              <ArrowLeftIcon /> {t("Back to task list")}
            </Link>
          </Button>
        )}
      </div>
    );
  }

  const terminal = ["done", "failed", "timeout"].includes(task.status);
  const archiveLifecycleEligible = terminal || paused || task.status === "paused";
  const canArchive = !unavailable && archiveLifecycleEligible && !task.archive_blocked_by_task_id;
  let archiveDisabledReason = task.queued
    ? t("Queued tasks must be paused first")
    : t("Running tasks must be paused first");
  if (archiveLifecycleEligible && task.archive_blocked_by_task_id) {
    archiveDisabledReason = t(
      "The task is directly inherited by unarchived task #{id}; archive the dependent task first",
      { id: task.archive_blocked_by_task_id },
    );
  }
  // Planner recovery states worth an operator's eye; a terminal task no longer plans.
  const planning =
    !terminal && task.planning && ["stalled", "retrying", "needs_attention"].includes(task.planning.state)
      ? task.planning
      : null;
  const engineMode = paused ? "paused" : (currentEngine ?? task.engine_mode);
  let controlVariant: "default" | "secondary" | "outline" = "outline";
  let controlIcon = <PauseIcon data-icon="inline-start" />;
  let controlLabel = t("Pause");
  if (unconfirmed || stopping) {
    controlVariant = unconfirmed ? "default" : "secondary";
    controlLabel = unconfirmed ? t("Retry pause") : t("Stopping");
  } else if (paused) {
    controlVariant = "default";
    controlIcon = <PlayIcon data-icon="inline-start" />;
    controlLabel = t("Resume");
  }
  const showTaskStatus = terminal || unconfirmed || stopping || task.queued || !engineMode;
  const approvalsUnavailable = Boolean(approvals.error || !pendingSummary);
  const llmExhausted = task.llm_failover_state === "chain_exhausted";
  const taskFilesHref = `/function/workspace?path=${encodeURIComponent(`tasks/${task.id}`)}`;

  return (
    <Tabs
      value={tab}
      onValueChange={setTab}
      data-viewport-lock="true"
      className="flex min-h-0 min-w-0 flex-1 flex-col gap-0 overflow-hidden"
    >
      <header className="@container/task-header sticky top-0 z-20 flex max-h-[60dvh] min-w-0 shrink-0 flex-col gap-1.5 overflow-y-auto border-border/80 border-b bg-[var(--surface-header)] px-3 pt-2 pb-1.5 backdrop-blur-md lg:px-4">
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5">
          <div className="flex min-w-0 flex-[1_1_18rem] items-center gap-1.5">
            <SidebarTrigger className="-ml-1 shrink-0" />
            <Button asChild variant="ghost" size="icon-sm">
              <Link href="/function/tasks" aria-label={t("Tasks")}>
                <ArrowLeftIcon />
              </Link>
            </Button>
            <h1 className="min-w-0 truncate font-semibold text-base" title={task.name || task.description}>
              {task.name || task.description || t("Task #{id}", { id: task.id })}
            </h1>
            <Popover>
              <PopoverTrigger asChild>
                <Button
                  variant="ghost"
                  size="xs"
                  aria-label={t("Task #{id}", { id: task.id })}
                  className="max-w-[26%] gap-0.5 px-1 font-mono font-normal text-muted-foreground"
                >
                  <span className="truncate">#{task.id}</span>
                  <ChevronDownIcon />
                </Button>
              </PopoverTrigger>
              <PopoverContent align="start" className="max-h-[65dvh] w-[min(24rem,calc(100vw-2rem))] overflow-y-auto">
                <PopoverHeader>
                  <PopoverTitle>{t("Task #{id}", { id: task.id })}</PopoverTitle>
                  <PopoverDescription className="whitespace-pre-wrap [overflow-wrap:anywhere]">
                    {task.description}
                  </PopoverDescription>
                </PopoverHeader>
                {task.goal && <p className="whitespace-pre-wrap text-sm [overflow-wrap:anywhere]">{task.goal}</p>}
                <div className="flex flex-wrap gap-2 text-muted-foreground text-xs">
                  {!task.company_ids?.length && <span>{t("No linked company")}</span>}
                  {task.company_ids?.map((companyID) => (
                    <span key={companyID}>{t("Company #{id}", { id: companyID })}</span>
                  ))}
                </div>
              </PopoverContent>
            </Popover>
            <StatusBadge
              domain={showTaskStatus ? "task" : "engine"}
              value={showTaskStatus ? task.status : (engineMode ?? task.status)}
              dot
              className="shrink-0"
            />
          </div>
          <div className="flex min-w-0 grow @2xl/task-header:grow-0 flex-wrap items-center gap-1">
            <Button
              type="button"
              size="sm"
              variant={interceptPendingCount || approvalsUnavailable ? "outline" : "ghost"}
              className={cn(
                "mr-auto tabular-nums",
                interceptPendingCount || approvalsUnavailable
                  ? "border-amber-500/40 bg-amber-500/10 text-amber-900 dark:text-amber-200"
                  : "text-muted-foreground",
              )}
              onClick={() => openPanel("intercept")}
            >
              {(interceptPendingCount > 0 || approvalsUnavailable) && <ShieldAlertIcon />}
              {t("Pending approvals ({count})", { count: approvalsUnavailable ? "?" : interceptPendingCount })}
            </Button>
            <TaskLLMControl task={task} profiles={profiles} onUpdated={load} />
            <ThemeToggleButton />
            {!terminal && (
              <>
                <Button
                  size="sm"
                  variant={controlVariant}
                  onClick={() => void control(primaryControl)}
                  disabled={unavailable || controlNeedsReview}
                  aria-describedby={controlNeedsReview ? "task-review-guidance" : undefined}
                >
                  {controlling ? <Spinner data-icon="inline-start" /> : controlIcon}
                  {controlLabel}
                </Button>
                {unconfirmed && (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => setForceOpen(true)}
                    disabled={unavailable}
                    title={t("Force recover")}
                  >
                    {t("Force recover")}
                  </Button>
                )}
              </>
            )}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button size="icon-sm" variant="ghost" aria-label={t("More actions")}>
                  <MoreVerticalIcon />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-60 max-w-[calc(100vw-2rem)]">
                <DropdownMenuItem asChild>
                  <Link href={taskFilesHref}>
                    <FolderOpenIcon />
                    {t("Task files")}
                  </Link>
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={terminal || unavailable || unconfirmed}
                  onSelect={() => void extendTaskTimeout(900)}
                  title={t("Extend task timeout by 15 minutes")}
                >
                  <ClockIcon />
                  {t("Extend +15m")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  disabled={!canArchive || archiving}
                  onSelect={() => {
                    if (canArchive && !archiving) setArchiveOpen(true);
                  }}
                >
                  {archiving ? <Spinner /> : <ArchiveIcon />}
                  {t("Archive task")}
                </DropdownMenuItem>
                {!canArchive && !unavailable && !unconfirmed && (
                  <p className="px-1.5 pb-1 text-muted-foreground text-xs [overflow-wrap:anywhere]">
                    {archiveDisabledReason}
                  </p>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>

        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground text-xs">
          {task.goal && (
            <p className="min-w-0 flex-1 truncate" title={task.goal}>
              {task.goal}
            </p>
          )}
          <TaskWorkRevision revision={revision} />
          {!detail.error && <span>{snapshotLabel(detail)}</span>}
        </div>
        {(detail.error || stats.error || approvals.error) && (
          <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive text-xs">
            {detail.error && (
              <span>
                {t("Task #{id}", { id: task.id })} · {snapshotLabel(detail)}
              </span>
            )}
            {stats.error && (
              <span>
                {t("Engine")} · {snapshotLabel(stats)}
              </span>
            )}
            {approvals.error && (
              <span>
                {t("Pending approvals")} · {snapshotLabel(approvals)}
              </span>
            )}
            <Button
              size="xs"
              variant="outline"
              onClick={() => {
                if (detail.error) void detail.refresh();
                if (stats.error) void stats.refresh();
                if (approvals.error) void approvals.refresh();
              }}
            >
              {t("Retry")}
            </Button>
          </div>
        )}
        {(planning || llmExhausted || unconfirmed || (task.queued && task.status !== "queued")) && (
          <div role="status" className="flex flex-wrap items-center gap-2 text-xs [overflow-wrap:anywhere]">
            {unconfirmed && (
              <span role="alert" className="text-destructive">
                {task.stop_error || t("Stop unconfirmed")}
              </span>
            )}
            {llmExhausted && <span className="text-destructive">{t("Configuration chain exhausted")}</span>}
            {task.queued && task.status !== "queued" && <StatusBadge domain="task" value="queued" />}
            {planning && (
              <>
                <StatusBadge domain="planning" value={planning.state} dot />
                <span className="min-w-0 flex-1">{planning.reason}</span>
                {!paused && (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => void control("resume_planning")}
                    disabled={unavailable || unconfirmed || plannerNeedsReview}
                    aria-describedby={plannerNeedsReview ? "task-review-guidance" : undefined}
                  >
                    {controlling ? <Spinner data-icon="inline-start" /> : <PlayIcon data-icon="inline-start" />}
                    {t("Resume planning")}
                  </Button>
                )}
              </>
            )}
          </div>
        )}
        <TaskReviewGuidance
          task={task}
          onReview={(next) => openPanel(next, next === "overview")}
          onConfirmInitialization={() => void control("confirm_initialization")}
        />
        {receipt && (
          <p role="status" className="text-xs [overflow-wrap:anywhere]">
            {receiptHeading(receipt, revision)} · {receipt.text}
          </p>
        )}
        <ScopeApprovalBanner state={scopeState} />
        <ScopeReviewDialog state={scopeState} />
        <TaskNavigation tab={tab} onNavigate={setTab} pendingCount={approvalsUnavailable ? 0 : interceptPendingCount} />
      </header>

      <AlertDialog open={archiveOpen} onOpenChange={setArchiveOpen}>
        <AlertDialogContent className="max-h-[90dvh] overflow-y-auto">
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Archive task #{id}?", { id: task.id })}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                'The task graph, related records, exclusive assets and traffic, working files, and LLM history will be compressed into cold storage. Once archiving completes, restore it from the "Archived" tab of the task list.',
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <PlaintextNotice archive />
          <AlertDialogFooter>
            <AlertDialogCancel disabled={archiving}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction onClick={() => void archiveTask()} disabled={archiving || !canArchive}>
              {t("Confirm archive")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <AlertDialog open={forceOpen} onOpenChange={(next) => !controlling && setForceOpen(next)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Force recover task #{id}?", { id: task.id })}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                "Force recovery clears the unconfirmed stop barrier without a verified sandbox stop. Only use it after confirming the task's sandbox is no longer running; a surviving worker could overlap with resumed work.",
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={controlling}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={controlling}
              onClick={(event) => {
                event.preventDefault();
                setForceOpen(false);
                void control("recover");
              }}
            >
              {t("Force recover")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Tab content */}
      <div
        key={tab}
        ref={contentRef}
        className={cn(
          "min-h-0 min-w-0 flex-1 overflow-y-auto",
          tab === "sessions" ? "p-2 sm:p-2.5 lg:px-3" : "p-3 lg:px-4",
        )}
      >
        <TaskPanel value="sessions" className="mt-0 h-full min-h-[19rem]">
          <SessionsTab taskId={id} taskPaused={paused} pendingIntercepts={pendingSummary?.agents ?? []} />
        </TaskPanel>
        <TaskPanel value="overview" className="mt-0">
          <OverviewTab
            taskId={id}
            scopeState={scopeState}
            coverageMode={task.task_mode === "coverage"}
            onNavigate={openPanel}
          />
        </TaskPanel>
        <TaskPanel value="graph" className="mt-0">
          <GraphTab taskId={id} />
        </TaskPanel>
        <TaskPanel value="broadcast" className="mt-0">
          <BroadcastTab taskId={id} />
        </TaskPanel>
        <TaskPanel value="findings" className="mt-0">
          <FindingsTab taskId={id} onNavigate={openPanel} />
        </TaskPanel>
        <TaskPanel value="retests" className="mt-0">
          <RetestsTab key={id} taskId={id} />
        </TaskPanel>
        <TaskPanel value="assets" className="mt-0">
          <AssetsTab taskId={id} />
        </TaskPanel>
        <TaskPanel value="credentials" className="mt-0">
          <CredentialsTab taskId={id} />
        </TaskPanel>
        <TaskPanel value="coverage" className="mt-0">
          <CoverageGraphTab taskId={id} coverageEnabled={task?.coverage_enabled !== false} />
        </TaskPanel>
        <TaskPanel value="intercept" className="mt-0">
          <InterceptTab taskId={id} onRefresh={approvals.refresh} />
        </TaskPanel>
        <TaskPanel value="report" className="mt-0">
          <ReportTab taskId={id} onNavigate={openPanel} />
        </TaskPanel>
      </div>
    </Tabs>
  );
}

// useSearchParams must sit under a Suspense boundary for static export.
export default function TaskDetailPage() {
  return (
    <React.Suspense fallback={null}>
      <TaskDetailRoute />
    </React.Suspense>
  );
}
