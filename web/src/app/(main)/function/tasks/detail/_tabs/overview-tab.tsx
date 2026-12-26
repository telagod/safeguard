"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertTriangleIcon,
  CheckIcon,
  ChevronRightIcon,
  CoinsIcon,
  KeyRoundIcon,
  ListChecksIcon,
  OctagonAlertIcon,
  PencilIcon,
  PlusIcon,
  RadarIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  ShieldCheckIcon,
  TargetIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Progress } from "@/components/ui/progress";
import { Switch } from "@/components/ui/switch";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { intlLocale, t } from "@/i18n";
import { ApiError, api, PendingRevocationError } from "@/lib/api";
import { outcomeLabel } from "@/lib/coverage-evidence";
import {
  canSubmitWaiver,
  frontierCellKey,
  frontierProgressPct,
  frontierWaiveKey,
  isSameFrontierKey,
  MAX_WAIVER_REASON_LEN,
} from "@/lib/coverage-frontier";
import { engagementModeMeta, vulnClassLabel } from "@/lib/finding-taxonomy-meta";
import { formatBytes, formatShortDateTime, formatTokens } from "@/lib/format";
import { setVisibleInterval } from "@/lib/polling";
import {
  egressEntryKey,
  egressRecentLimit,
  newestFirstEgressEntries,
  olderEgressEntriesHidden,
  validEgressView,
} from "@/lib/task-egress-view";
import type {
  AssetInterceptKind,
  AssetInterceptRule,
  TaskBlackboardResponse,
  TaskConstraint,
  TaskGoal,
  TaskScopeRow,
} from "@/lib/types";
import { cn } from "@/lib/utils";

import { AttackPathsCard } from "../_components/attack-paths-card";
import { CoverageEvidence } from "../_components/coverage-evidence";
import type { TaskScopeState } from "../_components/scope-review-dialog";
import type { TaskTab } from "../_components/task-navigation";
import { TaskProgress } from "../_components/task-progress";
import { initialOverviewTabState, overviewTabReducer } from "../_state/overview-tab.reducer";
import {
  initialTaskInterceptRulesCardState,
  taskInterceptRulesCardReducer,
} from "../_state/task-intercept-rules-card.reducer";

// Cache hit rate = cache read / input (InputTokens already includes the cache_read subset, so the ratio is 0–100%).
function cacheHitRate(cacheRead: number, input: number): string {
  if (input <= 0) return "—";
  return `${Math.round((cacheRead / input) * 100)}%`;
}

// Display value of one test-scope row: domain / CIDR / company.
function scopeValue(row: TaskScopeRow): string {
  if (row.value) return row.value;
  if (row.domain) return row.domain;
  if (row.net) return row.net;
  if (row.collection_id) return row.collection_name ?? `#${row.collection_id}`;
  if (row.company_id) return row.company_name?.trim() ? row.company_name : t("Company #{id}", { id: row.company_id });
  return "—";
}

const SCOPE_KIND_LABELS: Record<TaskScopeRow["kind"], string> = {
  company: t("Company"),
  collection: t("Collection"),
  root_domain: t("Root domain"),
  subdomain: t("Subdomain"),
  ip: "IP",
  cidr: "CIDR",
  icp: "ICP",
  keyword: t("Keyword"),
};

const SCOPE_SOURCE_LABELS: Record<TaskScopeRow["source"], string> = {
  auto: t("Auto"),
  agent: t("Agent"),
  manual: t("Manual"),
};

type SectionRead = "loading" | "ready" | "failed";

function SectionReadNotice({ state, retry }: { state: SectionRead; retry: () => Promise<void> }) {
  if (state === "ready") return null;
  if (state === "loading")
    return (
      <p role="status" className="text-muted-foreground text-xs">
        {t("Loading…")}
      </p>
    );
  return (
    <div role="alert" className="flex items-center gap-2 text-destructive text-sm">
      {t("Unavailable")}
      <Button size="xs" variant="outline" onClick={() => void retry()}>
        {t("Retry")}
      </Button>
    </div>
  );
}

// The shared reader keeps a stable snapshot for unchanged scope. Re-read
// dependent views on a confirmed change without adding another polling loop.
function useRefreshOnScopeChange(
  scope: TaskScopeState["scope"]["value"],
  refresh: (invalidate?: boolean) => Promise<void>,
) {
  const previous = React.useRef(scope);
  React.useEffect(() => {
    const changed = previous.current !== undefined && previous.current !== scope;
    previous.current = scope;
    if (changed && scope) void refresh(true);
  }, [scope, refresh]);
}

export function OverviewTab({
  taskId,
  scopeState,
  coverageMode,
  onNavigate,
}: {
  taskId: string;
  scopeState: TaskScopeState;
  coverageMode: boolean;
  onNavigate: (tab: TaskTab) => void;
}) {
  const [state, dispatch] = React.useReducer(overviewTabReducer, initialOverviewTabState);
  const { data, rerunning, modelTokens } = state;
  const { task, intents, findings, coverage, frontier } = data;
  const [overviewError, setOverviewError] = React.useState(false);
  // Keep the evidence read independent from the activity poll. Older servers
  // may provide the frontier separately from the same task's coverage.
  const evidence = useSnapshot(
    `${taskId}:${coverageMode}`,
    async (signal) => {
      const snapshot = await api.taskCoverage(taskId, signal);
      if (typeof snapshot?.enabled !== "boolean") throw new Error(t("Unavailable"));
      if (coverageMode && snapshot.enabled && !snapshot.frontier) {
        const fallback = await api.taskCoverageFrontier(taskId, 50, signal).catch(() => null);
        if (fallback) return { ...snapshot, frontier: fallback };
      }
      return snapshot;
    },
    15000,
  );
  React.useEffect(() => {
    if (evidence.value) dispatch({ type: "coverageLoaded", coverage: evidence.value });
  }, [evidence.value]);
  const { cell: waiveCell, reason: waiveReason } = state.frontierWaive;
  const { pending: waiveBusy, error: waiveErr } = state.requests.frontierWaive;
  // Test scope list + add-form state.
  const scopeRead = scopeState.scope;
  useRefreshOnScopeChange(scopeRead.value, evidence.refresh);
  const scope = scopeRead.value?.scope ?? [];
  const unavailableScope = !!scopeRead.error || !scopeRead.value;
  const { pending: scopeBusy, error: scopeErr } = state.requests.scope;
  const { kind: scopeKind, value: scopeValueInput } = state.scope.form;
  // Goal management: goal list + add form + inline edit state.
  const { items: goals } = state.goals;
  const [goalsRead, setGoalsRead] = React.useState<SectionRead>("loading");
  const { pending: goalBusy, error: goalErr } = state.requests.goals;
  const { text: goalText, vulnclass: goalVuln } = state.goals.form;
  const { id: editingGoalId, text: editText, vulnclass: editVuln } = state.goals.editor;
  // Constraint management: constraint list + add form + inline edit state.
  const { items: constraints } = state.constraints;
  const [constraintsRead, setConstraintsRead] = React.useState<SectionRead>("loading");
  const { pending: conBusy, error: conErr } = state.requests.constraints;
  const { text: conText, kind: conKind } = state.constraints.form;
  const { id: editingConId, text: editConText, kind: editConKind } = state.constraints.editor;

  const [blackboard, setBlackboard] = React.useState<TaskBlackboardResponse | null>(null);

  const loadTokens = React.useCallback(async () => {
    try {
      const resp = await api.tokensByModel(taskId);
      dispatch({ type: "tokensLoaded", models: resp.models });
    } catch {
      // Ignore: without PG the endpoint errors and the card stays empty
    }
  }, [taskId]);

  const loadBlackboard = React.useCallback(async () => {
    try {
      const resp = await api.taskBlackboard(taskId);
      setBlackboard(resp);
    } catch {
      // Gracefully ignore when unavailable
    }
  }, [taskId]);

  const loadGoals = React.useCallback(async () => {
    try {
      const resp = await api.taskGoals(taskId);
      dispatch({ type: "goalsLoaded", goals: resp.goals });
      setGoalsRead("ready");
    } catch {
      setGoalsRead("failed");
    }
  }, [taskId]);

  const addGoal = async () => {
    const text = goalText.trim();
    if (!text) return;
    dispatch({ type: "request/started", key: "goals" });
    try {
      await api.addGoal(taskId, text, goalVuln.trim() || undefined);
      dispatch({ type: "goalAdded" });
      await loadGoals();
    } catch (e) {
      dispatch({ type: "request/failed", key: "goals", error: e instanceof Error ? e.message : t("Failed to add") });
    } finally {
      dispatch({ type: "request/finished", key: "goals" });
    }
  };

  const saveEditGoal = async (g: TaskGoal) => {
    const text = editText.trim();
    if (!text) return;
    dispatch({ type: "request/started", key: "goals" });
    try {
      await api.updateGoal(taskId, g.id, text, editVuln.trim() || undefined);
      dispatch({ type: "goalEditCancelled" });
      await loadGoals();
    } catch (e) {
      dispatch({ type: "request/failed", key: "goals", error: e instanceof Error ? e.message : t("Failed to save") });
    } finally {
      dispatch({ type: "request/finished", key: "goals" });
    }
  };

  const removeGoal = async (g: TaskGoal) => {
    dispatch({ type: "goalRemoved", id: g.id });
    try {
      await api.deleteGoal(taskId, g.id);
    } catch {
      await loadGoals(); // delete failed: re-fetch to restore
    }
  };

  const loadConstraints = React.useCallback(async () => {
    try {
      const resp = await api.taskConstraints(taskId);
      dispatch({ type: "constraintsLoaded", constraints: resp.constraints });
      setConstraintsRead("ready");
    } catch {
      setConstraintsRead("failed");
    }
  }, [taskId]);

  const addConstraint = async () => {
    const text = conText.trim();
    if (!text) return;
    dispatch({ type: "request/started", key: "constraints" });
    try {
      await api.addConstraint(taskId, text, conKind);
      dispatch({ type: "constraintAdded" });
      await loadConstraints();
    } catch (e) {
      dispatch({
        type: "request/failed",
        key: "constraints",
        error: e instanceof Error ? e.message : t("Failed to add"),
      });
    } finally {
      dispatch({ type: "request/finished", key: "constraints" });
    }
  };

  const saveEditConstraint = async (c: TaskConstraint) => {
    const text = editConText.trim();
    if (!text) return;
    dispatch({ type: "request/started", key: "constraints" });
    try {
      await api.updateConstraint(taskId, c.id, text, editConKind);
      dispatch({ type: "constraintEditCancelled" });
      await loadConstraints();
    } catch (e) {
      dispatch({
        type: "request/failed",
        key: "constraints",
        error: e instanceof Error ? e.message : t("Failed to save"),
      });
    } finally {
      dispatch({ type: "request/finished", key: "constraints" });
    }
  };

  const removeConstraint = async (c: TaskConstraint) => {
    dispatch({ type: "constraintRemoved", id: c.id });
    try {
      await api.deleteConstraint(taskId, c.id);
    } catch {
      await loadConstraints(); // delete failed: re-fetch to restore
    }
  };

  const addScope = async () => {
    const value = scopeValueInput.trim();
    if (!value || unavailableScope || scopeBusy) return;
    function scopeEffect() {
      if (scopeKind === "company") {
        return t("Approval grants network access to the selected scope. Company grants use current members.");
      }
      if (scopeKind === "root_domain" || scopeKind === "subdomain") {
        return t("Includes this domain and its subdomains.");
      }
      return "";
    }
    const effect = scopeEffect();
    if (
      !window.confirm(
        [`${t("Add scope to task #{id}", { id: taskId })} · ${scopeKind} · ${value}?`, effect]
          .filter(Boolean)
          .join("\n"),
      )
    )
      return;
    dispatch({ type: "request/started", key: "scope" });
    try {
      await api.addTaskScope(taskId, scopeKind, value);
      dispatch({ type: "scopeAdded" });
      await scopeRead.refresh(true);
    } catch (e) {
      if (e instanceof ApiError && e.status === 409 && !(e instanceof PendingRevocationError)) {
        await scopeRead.refresh(true);
        dispatch({ type: "request/failed", key: "scope", error: t("Review historical access") });
      } else
        dispatch({ type: "request/failed", key: "scope", error: e instanceof Error ? e.message : t("Failed to add") });
    } finally {
      dispatch({ type: "request/finished", key: "scope" });
    }
  };

  const removeScope = async (row: TaskScopeRow) => {
    if (
      unavailableScope ||
      scopeBusy ||
      row.pending_operator_review ||
      row.review_rejected ||
      String(row.task_id) !== taskId
    )
      return;
    if (!window.confirm(`${t("Task #{id}", { id: taskId })} · ${t("Remove")} · ${row.kind} · ${scopeValue(row)}?`))
      return;
    dispatch({ type: "request/started", key: "scope" });
    try {
      await api.deleteTaskScope(taskId, row.id);
    } catch (e) {
      dispatch({
        type: "request/failed",
        key: "scope",
        error: e instanceof PendingRevocationError ? e.message : t("Receipt unknown"),
      });
    } finally {
      await scopeRead.refresh(true);
      dispatch({ type: "request/finished", key: "scope" });
    }
  };

  // Re-run one: set back to open (optimistic local state update, 3s poll as backstop); a worker re-claims it and runs from scratch.
  const rerunOne = async (id: string) => {
    dispatch({ type: "rerunMarked", key: id, on: true });
    try {
      await api.rerunIntent(taskId, id);
      dispatch({ type: "intentRerun", id });
    } catch {
      // Ignore failures: the next poll still shows blocked and the user can click again
    } finally {
      dispatch({ type: "rerunMarked", key: id, on: false });
    }
  };

  // Re-run all of this task's blocked intents in bulk.
  const rerunAll = async () => {
    dispatch({ type: "rerunMarked", key: "__all__", on: true });
    try {
      await api.rerunBlocked(taskId);
      dispatch({ type: "blockedIntentsRerun" });
    } catch {
      // ignore
    } finally {
      dispatch({ type: "rerunMarked", key: "__all__", on: false });
    }
  };

  React.useEffect(() => {
    let cancelled = false;
    let loading = false;

    const load = async () => {
      if (loading) return;
      loading = true;
      try {
        const [taskResp, statsResp, intentsResp, findingsResp] = await Promise.all([
          api.task(taskId),
          api.stats(taskId),
          api.intents(taskId),
          api.findings(taskId),
        ]);
        if (cancelled) return;
        if (taskResp.id !== taskId) throw new Error(t("Request changed. Review it again."));
        setOverviewError(false);
        const activeTask = statsResp.active_task?.id === taskId ? statsResp.active_task : null;
        dispatch({
          type: "overviewLoaded",
          task: activeTask
            ? {
                ...taskResp,
                in_flight: taskResp.in_flight ?? activeTask.in_flight,
                goals_total: taskResp.goals_total ?? activeTask.goals_total,
                goals_met: taskResp.goals_met ?? activeTask.goals_met,
                engine_mode: statsResp.engine_mode ?? activeTask.engine_mode ?? taskResp.engine_mode,
                paused: activeTask.paused ?? taskResp.paused,
              }
            : taskResp,
          stats: statsResp,
          intents: intentsResp,
          findings: findingsResp,
        });
      } catch {
        if (!cancelled) setOverviewError(true);
      } finally {
        loading = false;
      }
    };

    void load();
    void loadTokens();
    void loadGoals();
    void loadConstraints();
    void loadBlackboard();
    const stopPolling = setVisibleInterval(() => {
      void load();
      void loadTokens();
      void loadGoals();
      void loadConstraints();
      void loadBlackboard();
    }, 3000);
    return () => {
      cancelled = true;
      stopPolling();
    };
  }, [taskId, loadTokens, loadGoals, loadConstraints, loadBlackboard]);

  const running = intents.filter((i) => i.state === "running");
  const open = intents.filter((i) => i.state === "open");
  const blocked = intents.filter((i) => i.state === "blocked");
  const taskFindings = findings.filter((f) => f.task_id === taskId && !f.inherited);
  const frontierPct = frontier ? frontierProgressPct(frontier) : null;
  const submitFrontierWaive = async () => {
    if (!waiveCell || waiveBusy || evidence.error || !canSubmitWaiver(waiveReason)) return;
    dispatch({ type: "request/started", key: "frontierWaive" });
    try {
      const resp = await api.waiveTaskCoverageFrontier(taskId, [frontierWaiveKey(waiveCell)], waiveReason.trim());
      dispatch({ type: "frontierWaived", frontier: resp.frontier });
      await evidence.refresh(true);
    } catch (e) {
      dispatch({ type: "request/failed", key: "frontierWaive", error: (e as Error).message });
    } finally {
      dispatch({ type: "request/finished", key: "frontierWaive" });
    }
  };
  // Token totals (across all models) for the card header overview.
  const tokenTotals = modelTokens.reduce(
    (acc, m) => {
      acc.input += m.input_tokens;
      acc.output += m.output_tokens;
      acc.cacheRead += m.cache_read_tokens;
      acc.cacheWrite += m.cache_write_tokens;
      acc.calls += m.calls;
      return acc;
    },
    { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, calls: 0 },
  );

  function renderOverviewStatus() {
    if (overviewError) {
      return (
        <p role="alert" className="mb-3 text-destructive text-sm">
          {t("Overview")} · {t("Unavailable")}
        </p>
      );
    }
    if (!task) {
      return (
        <p role="status" className="mb-3 text-muted-foreground text-sm">
          {t("Loading…")}
        </p>
      );
    }
    return null;
  }

  function renderGoals() {
    if (goals.length > 0) {
      return (
        <div className="flex flex-col gap-1.5">
          {goals.map((g) =>
            editingGoalId === g.id ? (
              <div key={g.id} className="flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5">
                <Input
                  className="h-7 w-full min-w-0 flex-1 text-sm sm:w-auto sm:min-w-56"
                  aria-label={t("Goal")}
                  value={editText}
                  onChange={(e) => dispatch({ type: "goalEditorChanged", patch: { text: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void saveEditGoal(g);
                    if (e.key === "Escape") dispatch({ type: "goalEditCancelled" });
                  }}
                  disabled={goalBusy}
                  autoFocus
                />
                <Input
                  className="h-7 w-full text-sm sm:w-32"
                  placeholder={t("Weakness class (optional)")}
                  value={editVuln}
                  onChange={(e) => dispatch({ type: "goalEditorChanged", patch: { vulnclass: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void saveEditGoal(g);
                    if (e.key === "Escape") dispatch({ type: "goalEditCancelled" });
                  }}
                  disabled={goalBusy}
                />
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={goalBusy || !editText.trim()}
                  aria-label={`${t("Save")} · ${g.text}`}
                  onClick={() => void saveEditGoal(g)}
                >
                  <CheckIcon className="size-3.5 text-emerald-500" />
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={goalBusy}
                  aria-label={`${t("Cancel")} · ${g.text}`}
                  onClick={() => dispatch({ type: "goalEditCancelled" })}
                >
                  <XIcon className="size-3.5" />
                </Button>
              </div>
            ) : (
              <div key={g.id} className="flex min-w-0 flex-wrap items-center gap-2 border-b py-2 text-sm last:border-0">
                <StatusBadge domain="goal" value={g.state} />
                <span className="min-w-0 grow basis-44 [overflow-wrap:anywhere]">{g.text}</span>
                {g.vulnclass && (
                  <span className="max-w-full text-muted-foreground text-xs [overflow-wrap:anywhere]">
                    {g.vulnclass}
                  </span>
                )}
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={goalBusy}
                  aria-label={`${t("Edit")} · ${g.text}`}
                  onClick={() => dispatch({ type: "goalEditStarted", goal: g })}
                >
                  <PencilIcon className="size-3.5" />
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={goalBusy}
                  aria-label={`${t("Delete")} · ${g.text}`}
                  onClick={() => void removeGoal(g)}
                >
                  <Trash2Icon className="size-3.5 text-red-500" />
                </Button>
              </div>
            ),
          )}
        </div>
      );
    }
    if (goalsRead === "ready") {
      return (
        <p className="text-muted-foreground text-sm">
          {t("No goals yet. Once added, the planner dispatches exploration intents from them and judges completion.")}
        </p>
      );
    }
    return null;
  }

  function renderConstraints() {
    if (constraints.length > 0) {
      return (
        <div className="flex flex-col gap-1.5">
          {constraints.map((c) =>
            editingConId === c.id ? (
              <div key={c.id} className="flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5">
                <NativeSelect
                  size="sm"
                  aria-label={t("Type")}
                  value={editConKind}
                  onChange={(e) =>
                    dispatch({
                      type: "constraintEditorChanged",
                      patch: { kind: e.target.value as TaskConstraint["kind"] },
                    })
                  }
                >
                  <NativeSelectOption value="deny">{t("Deny")}</NativeSelectOption>
                  <NativeSelectOption value="allow">{t("Allow")}</NativeSelectOption>
                </NativeSelect>
                <Input
                  className="h-7 w-full min-w-0 flex-1 text-sm sm:w-auto sm:min-w-56"
                  aria-label={t("Operation constraints")}
                  value={editConText}
                  onChange={(e) => dispatch({ type: "constraintEditorChanged", patch: { text: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void saveEditConstraint(c);
                    if (e.key === "Escape") dispatch({ type: "constraintEditCancelled" });
                  }}
                  disabled={conBusy}
                  autoFocus
                />
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={conBusy || !editConText.trim()}
                  aria-label={`${t("Save")} · ${c.text}`}
                  onClick={() => void saveEditConstraint(c)}
                >
                  <CheckIcon className="size-3.5 text-emerald-500" />
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={conBusy}
                  aria-label={`${t("Cancel")} · ${c.text}`}
                  onClick={() => dispatch({ type: "constraintEditCancelled" })}
                >
                  <XIcon className="size-3.5" />
                </Button>
              </div>
            ) : (
              <div key={c.id} className="flex min-w-0 flex-wrap items-center gap-2 border-b py-2 text-sm last:border-0">
                <span
                  className={`shrink-0 rounded px-1.5 py-0.5 text-xs ${
                    c.kind === "allow"
                      ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                      : "bg-red-500/15 text-red-600 dark:text-red-400"
                  }`}
                >
                  {c.kind === "allow" ? t("Allow") : t("Deny")}
                </span>
                <span className="min-w-0 grow basis-44 [overflow-wrap:anywhere]">{c.text}</span>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={conBusy}
                  aria-label={`${t("Edit")} · ${c.text}`}
                  onClick={() => dispatch({ type: "constraintEditStarted", constraint: c })}
                >
                  <PencilIcon className="size-3.5" />
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={conBusy}
                  aria-label={`${t("Delete")} · ${c.text}`}
                  onClick={() => void removeConstraint(c)}
                >
                  <Trash2Icon className="size-3.5 text-red-500" />
                </Button>
              </div>
            ),
          )}
        </div>
      );
    }
    if (constraintsRead === "ready") {
      return (
        <p className="text-muted-foreground text-sm">
          {t(
            "No operation constraints yet. They are extracted automatically from the description/goal at task creation; you can also add, edit, or delete them here to bound which operations are allowed/denied.",
          )}
        </p>
      );
    }
    return null;
  }

  function scopePlaceholder() {
    if (scopeKind === "company") {
      return t("Company name or id");
    }
    if (scopeKind === "ip" || scopeKind === "cidr") {
      return t("e.g. 10.0.0.1 or 10.0.0.0/24");
    }
    if (scopeKind === "icp") {
      return t("e.g. Beijing ICP No.12345678-1");
    }
    if (scopeKind === "keyword") {
      return t("e.g. a company-name keyword");
    }
    return t("e.g. example.com");
  }

  return (
    <div className="flex min-w-0 flex-col">
      {renderOverviewStatus()}
      <TaskProgress
        task={task}
        stats={data.stats}
        running={running}
        blocked={blocked.length}
        open={open.length}
        total={intents.length}
        findings={taskFindings}
        onNavigate={onNavigate}
      />
      <AttackPathsCard taskId={taskId} />
      {/* Blocked intents — errored/blocked intents (e.g. LLM network issues) that can be re-run in one click: set back to open,
          a worker re-claims and re-runs from scratch (data already written to the graph is kept); a terminal/paused task is revived automatically. */}
      {blocked.length > 0 && (
        <section className="min-w-0 space-y-3 border-destructive/40 border-t py-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="flex flex-wrap items-center gap-2 font-medium text-sm">
              <AlertTriangleIcon className="size-4 text-red-500" /> {t("Blocked/errored intents")}
              <span className="font-normal text-muted-foreground text-xs">
                {t("{count} shown", { count: blocked.length })}
              </span>
            </h2>
            <Button size="sm" variant="outline" disabled={rerunning.has("__all__")} onClick={() => void rerunAll()}>
              <RefreshCwIcon className={`size-3.5 ${rerunning.has("__all__") ? "animate-spin" : ""}`} />
              {t("Re-run all")}
            </Button>
          </div>
          <div className="flex flex-col gap-2">
            {blocked.slice(0, 20).map((i) => (
              <div key={i.id} className="flex items-center gap-2 text-sm">
                <StatusBadge domain="intent" value={i.state} />
                <span className="min-w-0 flex-1 truncate" title={i.payload}>
                  {i.payload}
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-7 shrink-0 px-2 text-xs"
                  disabled={rerunning.has(i.id)}
                  onClick={() => void rerunOne(i.id)}
                >
                  <RefreshCwIcon className={`size-3 ${rerunning.has(i.id) ? "animate-spin" : ""}`} />
                  {t("Re-run")}
                </Button>
              </div>
            ))}
            {blocked.length > 20 && (
              <p className="text-muted-foreground text-xs">
                {t('Only the first 20 are shown; click "Re-run all" to handle the remaining {count}.', {
                  count: blocked.length - 20,
                })}
              </p>
            )}
          </div>
        </section>
      )}

      <div className="mt-1 grid gap-3 lg:grid-cols-2">
        {/* Goal management: view/add/edit/delete this task's exploration goals. Adds and edits notify the planner and revive the task;
            deletes only notify the planner (no revival). A goal = a final deliverable/verifiable outcome, not an assessment step or enumeration action. */}
        <section className="sg-panel min-w-0 space-y-2.5 p-3 lg:col-span-2">
          <div>
            <h2
              id="task-goals"
              tabIndex={-1}
              className="flex scroll-mt-2 flex-wrap items-center gap-2 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring"
            >
              <ListChecksIcon className="size-4 text-muted-foreground" /> {t("Goal management")}
              <span className="font-normal text-muted-foreground text-xs">
                {t("(final verifiable goals, {count} in total; adds/edits notify the planner and revive the task)", {
                  count: goalsRead === "ready" ? goals.length : "—",
                })}
              </span>
            </h2>
          </div>
          <div className="flex flex-col gap-3">
            <details className="group/add min-w-0">
              <summary className="flex w-fit cursor-pointer list-none items-center gap-1.5 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring">
                <PlusIcon className="size-3.5 transition-transform group-open/add:rotate-45" />
                {t("Add")} · {t("Goal")}
              </summary>
              <div className="mt-2 flex flex-wrap items-center gap-2">
                <Input
                  className="h-7 w-full min-w-0 flex-1 text-sm sm:w-auto sm:min-w-56"
                  placeholder={t("Add a goal, e.g. 'gain unauthorized access with an admin account'")}
                  value={goalText}
                  onChange={(e) => dispatch({ type: "goalFormChanged", patch: { text: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void addGoal();
                  }}
                  disabled={goalBusy}
                />
                <Input
                  className="h-7 w-full text-sm sm:w-32"
                  placeholder={t("Weakness class (optional)")}
                  value={goalVuln}
                  onChange={(e) => dispatch({ type: "goalFormChanged", patch: { vulnclass: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void addGoal();
                  }}
                  disabled={goalBusy}
                />
                <Button
                  size="sm"
                  variant="outline"
                  disabled={goalBusy || !goalText.trim()}
                  onClick={() => void addGoal()}
                >
                  <PlusIcon className="size-3.5" /> {t("Add")}
                </Button>
              </div>
            </details>
            {goalErr && (
              <p role="alert" className="text-destructive text-xs">
                {goalErr}
              </p>
            )}
            <SectionReadNotice state={goalsRead} retry={loadGoals} />
            {/* Goal list */}
            {renderGoals()}
          </div>
        </section>
        {/* Original task description and goal as supplied at creation. */}
        <details className="sg-panel group/section min-w-0 space-y-2.5 p-3 lg:col-span-2">
          <summary className="flex cursor-pointer list-none flex-wrap items-center gap-2 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring">
            <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground transition-transform group-open/section:rotate-90" />
            <TargetIcon className="size-4 text-muted-foreground" /> {t("Task description & goal")}
            <Badge
              variant="outline"
              className={cn(
                "font-normal text-xs",
                engagementModeMeta(blackboard?.engagement_mode ?? task?.engagement_mode).badgeClass,
              )}
            >
              {engagementModeMeta(blackboard?.engagement_mode ?? task?.engagement_mode).label}
            </Badge>
          </summary>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <div className="font-medium text-muted-foreground text-xs">{t("Description")}</div>
              <p className="whitespace-pre-wrap break-words text-sm">{task?.description?.trim() || "—"}</p>
            </div>
            <div className="flex flex-col gap-1.5">
              <div className="font-medium text-muted-foreground text-xs">{t("Goal")}</div>
              <p className="whitespace-pre-wrap break-words text-sm">{task?.goal?.trim() || "—"}</p>
            </div>
          </div>
        </details>
        {/* Test scope: coverage denominator (only approved entries grant egress); can be edited manually. */}
        <section className="sg-panel min-w-0 space-y-2.5 p-3">
          <div>
            <h2 className="flex flex-wrap items-center gap-2 font-medium text-sm">
              <ShieldCheckIcon className="size-4 text-muted-foreground" /> {t("Test scope")}
              <span className="font-normal text-muted-foreground text-xs">
                {snapshotLabel(scopeRead)} ·{" "}
                {t("(coverage scope; only approved entries grant worker egress, {count} in total)", {
                  count: unavailableScope ? "—" : scope.length,
                })}
              </span>
            </h2>
          </div>
          <div className="flex flex-col gap-3">
            <details className="group/add min-w-0">
              <summary className="flex w-fit cursor-pointer list-none items-center gap-1.5 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring">
                <PlusIcon className="size-3.5 transition-transform group-open/add:rotate-45" />
                {t("Add")} · {t("Test scope")}
              </summary>
              <div className="mt-2 flex flex-wrap items-center gap-2">
                <NativeSelect
                  size="sm"
                  aria-label={t("Type")}
                  value={scopeKind}
                  onChange={(e) =>
                    dispatch({ type: "scopeFormChanged", patch: { kind: e.target.value as TaskScopeRow["kind"] } })
                  }
                >
                  <NativeSelectOption value="root_domain">{t("Root domain")}</NativeSelectOption>
                  <NativeSelectOption value="subdomain">{t("Subdomain")}</NativeSelectOption>
                  <NativeSelectOption value="ip">IP</NativeSelectOption>
                  <NativeSelectOption value="cidr">CIDR</NativeSelectOption>
                  <NativeSelectOption value="icp">ICP</NativeSelectOption>
                  <NativeSelectOption value="keyword">{t("Keyword")}</NativeSelectOption>
                  <NativeSelectOption value="company">{t("Company")}</NativeSelectOption>
                </NativeSelect>
                <Input
                  className="h-7 w-full text-sm sm:w-56"
                  placeholder={scopePlaceholder()}
                  aria-label={t("Test scope")}
                  value={scopeValueInput}
                  onChange={(e) => dispatch({ type: "scopeFormChanged", patch: { value: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void addScope();
                  }}
                  disabled={scopeBusy || unavailableScope}
                />
                <Button
                  size="sm"
                  variant="outline"
                  disabled={scopeBusy || unavailableScope || !scopeValueInput.trim()}
                  onClick={() => void addScope()}
                >
                  <PlusIcon className="size-3.5" /> {t("Add")}
                </Button>
              </div>
            </details>
            {scopeErr && (
              <p role="alert" className="text-destructive text-xs">
                {scopeErr}
              </p>
            )}
            {/* Scope list */}
            {scope.length > 0 ? (
              <div className="flex flex-col gap-1.5">
                {scope.map((row) => (
                  <div
                    key={`${row.task_id}:${row.id}`}
                    className="flex min-w-0 flex-wrap items-center gap-2 border-b py-2 text-sm last:border-0"
                  >
                    <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                      {SCOPE_KIND_LABELS[row.kind]}
                    </span>
                    <span className="min-w-0 grow basis-36 font-mono text-xs [overflow-wrap:anywhere]">
                      {scopeValue(row)}
                    </span>
                    <span className="shrink-0 text-muted-foreground text-xs">{SCOPE_SOURCE_LABELS[row.source]}</span>
                    {row.pending_operator_review && <Badge variant="outline">{t("Awaiting review")}</Badge>}
                    {row.review_rejected && <Badge variant="outline">{t("Rejected")}</Badge>}
                    {row.task_id.toString() === taskId && (row.pending_operator_review || row.review_rejected) && (
                      <Button
                        variant="outline"
                        size="sm"
                        className="h-auto max-w-full whitespace-normal py-1.5"
                        disabled={scopeBusy || unavailableScope}
                        onClick={() => scopeState.select(row)}
                      >
                        {row.pending_operator_review ? t("Review historical access") : t("New grant after rejection")}
                      </Button>
                    )}
                    {row.task_id.toString() === taskId ? (
                      !row.pending_operator_review &&
                      !row.review_rejected && (
                        <Button
                          size="sm"
                          variant="ghost"
                          className="h-6 shrink-0 px-1.5"
                          aria-label={`${t("Remove")} · ${scopeValue(row)}`}
                          disabled={scopeBusy || unavailableScope}
                          onClick={() => void removeScope(row)}
                        >
                          <Trash2Icon className="size-3.5 text-red-500" />
                        </Button>
                      )
                    ) : (
                      <span className="text-muted-foreground text-xs">
                        {t("Inherited")} · {t("Task #{id}", { id: row.task_id })}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            ) : (
              <p className="text-muted-foreground text-sm">
                {unavailableScope ? snapshotLabel(scopeRead) : t("No test scope recorded.")}
              </p>
            )}
          </div>
        </section>
        {/* Egress: what the per-task proxy enforces and its recent decisions */}
        <TaskEgressCard taskId={taskId} scope={scopeRead.value} />
        <TaskInterceptRulesCard taskId={taskId} />
        {/* Operation constraints: allow / deny. Constraints are injected into the planner/worker system prompt at the next
          planning round to bound exploration (injection can be toggled per planner/worker in system settings). Changes do not interrupt
          immediately; the next planning round picks them up naturally. */}
        <section className="sg-panel min-w-0 space-y-2.5 p-3">
          <div>
            <h2 className="flex flex-wrap items-center gap-2 font-medium text-sm">
              <ShieldAlertIcon className="size-4 text-muted-foreground" /> {t("Operation constraints")}
              <span className="font-normal text-muted-foreground text-xs">
                {t(
                  "(bounds planner/worker exploration, {count} in total; changes take effect at the next planning round)",
                  { count: constraintsRead === "ready" ? constraints.length : "—" },
                )}
              </span>
            </h2>
          </div>
          <div className="flex flex-col gap-3">
            <details className="group/add min-w-0">
              <summary className="flex w-fit cursor-pointer list-none items-center gap-1.5 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring">
                <PlusIcon className="size-3.5 transition-transform group-open/add:rotate-45" />
                {t("Add")} · {t("Operation constraints")}
              </summary>
              <div className="mt-2 flex flex-wrap items-center gap-2">
                <NativeSelect
                  size="sm"
                  aria-label={t("Type")}
                  value={conKind}
                  onChange={(e) =>
                    dispatch({
                      type: "constraintFormChanged",
                      patch: { kind: e.target.value as TaskConstraint["kind"] },
                    })
                  }
                >
                  <NativeSelectOption value="deny">{t("Deny")}</NativeSelectOption>
                  <NativeSelectOption value="allow">{t("Allow")}</NativeSelectOption>
                </NativeSelect>
                <Input
                  className="h-7 w-full min-w-0 flex-1 text-sm sm:w-auto sm:min-w-56"
                  placeholder={t(
                    "One operation constraint, e.g. 'test only the current port, do not scan other ports'",
                  )}
                  value={conText}
                  onChange={(e) => dispatch({ type: "constraintFormChanged", patch: { text: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void addConstraint();
                  }}
                  disabled={conBusy}
                />
                <Button
                  size="sm"
                  variant="outline"
                  disabled={conBusy || !conText.trim()}
                  onClick={() => void addConstraint()}
                >
                  <PlusIcon className="size-3.5" /> {t("Add")}
                </Button>
              </div>
            </details>
            {conErr && (
              <p role="alert" className="text-destructive text-xs">
                {conErr}
              </p>
            )}
            <SectionReadNotice state={constraintsRead} retry={loadConstraints} />
            {/* Constraint list */}
            {renderConstraints()}
          </div>
        </section>
      </div>
      {(coverage?.enabled || !coverage || evidence.error) && (
        <div className="flex min-w-0 flex-wrap items-center gap-2 border-t py-3 text-muted-foreground text-xs">
          <span role={evidence.error ? "alert" : undefined} className={evidence.error ? "text-destructive" : undefined}>
            {t("Coverage and evidence")} · {snapshotLabel(evidence)}
          </span>
          {coverageMode && coverage?.enabled && !frontier && (
            <span>
              {t("Coverage frontier")} · {t("Unavailable")}
            </span>
          )}
          <Button size="xs" variant="outline" disabled={evidence.refreshing} onClick={() => void evidence.refresh()}>
            {evidence.error ? t("Retry") : t("Refresh")}
          </Button>
        </div>
      )}
      {coverage?.enabled && <CoverageEvidence coverage={coverage} />}
      {coverageMode && coverage?.enabled && frontier && (
        <section className="min-w-0 space-y-3 border-t py-4">
          <div>
            <h2 className="flex flex-wrap items-center gap-2 font-medium text-sm">
              <TargetIcon className="size-4 text-muted-foreground" /> {t("Coverage frontier")}
              <Badge variant="secondary">{t("Coverage mode")}</Badge>
              {frontier.coverage_profile && <Badge variant="outline">{frontier.coverage_profile}</Badge>}
            </h2>
          </div>
          <div className="flex flex-col gap-3">
            <div className="flex flex-wrap items-baseline gap-3">
              <span className="font-semibold text-2xl tabular-nums">
                {frontierPct != null ? `${frontierPct}%` : "—"}
              </span>
              <span className="text-muted-foreground text-sm tabular-nums">
                {t("Closed cells {closed} / {total}", {
                  closed: Math.max(0, frontier.total_count - frontier.open_count),
                  total: frontier.total_count,
                })}
              </span>
              <span className="text-muted-foreground text-xs tabular-nums">
                {t("Open: {open}", { open: frontier.open_count })}
              </span>
            </div>
            {frontierPct != null && <Progress aria-label={t("Closed cells")} value={frontierPct} />}
            <p className="text-muted-foreground text-xs">
              {t("Closed cells include waivers, exclusions and self-reported results.")}
            </p>
            {frontier.capped && (
              <p className="flex items-center gap-1.5 text-amber-600 text-xs dark:text-amber-400">
                <AlertTriangleIcon className="size-3.5 shrink-0" />
                {t("Frontier cell cap reached; additional surfaces may not be tracked.")}
              </p>
            )}
            {Object.keys(frontier.counts_by_state ?? {}).length > 0 && (
              <div className="flex flex-wrap gap-1.5 text-xs">
                {Object.entries(frontier.counts_by_state).map(([st, count]) => (
                  <span key={st} className="rounded bg-muted px-1.5 py-0.5">
                    <span className="text-muted-foreground">{outcomeLabel(st)}</span>{" "}
                    <span className="font-medium tabular-nums">{count}</span>
                  </span>
                ))}
              </div>
            )}
            {frontier.top_uncovered?.length > 0 ? (
              <div className="flex flex-col gap-2">
                <span className="font-medium text-xs">{t("Top uncovered blind spots")}</span>
                <div className="flex flex-col gap-1.5">
                  {frontier.top_uncovered.map((cell) => {
                    const key = frontierCellKey(cell);
                    const selected = isSameFrontierKey(waiveCell, cell);
                    return (
                      <div key={key} className="flex flex-col gap-2 rounded-md border px-2.5 py-1.5 text-xs">
                        <div className="flex flex-wrap items-center gap-2">
                          <Badge variant="outline" className="font-mono text-[11px]">
                            {cell.risk_area}
                          </Badge>
                          <code className="min-w-0 flex-1 truncate font-mono">{cell.surface}</code>
                          {cell.vector && (
                            <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-muted-foreground">
                              vector={cell.vector}
                            </span>
                          )}
                          {cell.actor && (
                            <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-muted-foreground">
                              actor={cell.actor}
                            </span>
                          )}
                          {cell.requires_device && (
                            <Badge variant="secondary" className="font-mono text-[11px]">
                              device
                            </Badge>
                          )}
                          <span className="text-muted-foreground">{outcomeLabel(cell.state)}</span>
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-6 px-2 text-xs"
                            disabled={waiveBusy || !!evidence.error}
                            onClick={() => dispatch({ type: "frontierWaiveOpened", cell })}
                          >
                            {t("Waive")}
                          </Button>
                        </div>
                        {selected && (
                          <div className="flex flex-col gap-2 border-t pt-2">
                            <span className="font-medium">{t("Waive frontier cell")}</span>
                            <div className="flex flex-wrap items-center gap-2">
                              <Input
                                className="h-7 flex-1 text-xs"
                                maxLength={MAX_WAIVER_REASON_LEN}
                                placeholder={t("Reason for waiving (required, max 500 chars)")}
                                value={waiveReason}
                                disabled={waiveBusy}
                                onChange={(e) =>
                                  dispatch({ type: "frontierWaiveReasonChanged", reason: e.target.value })
                                }
                                onKeyDown={(e) => {
                                  if (e.key === "Enter" && canSubmitWaiver(waiveReason)) void submitFrontierWaive();
                                  if (e.key === "Escape") dispatch({ type: "frontierWaiveClosed" });
                                }}
                              />
                              <Button
                                type="button"
                                size="sm"
                                className="h-7 px-2.5 text-xs"
                                disabled={waiveBusy || !!evidence.error || !canSubmitWaiver(waiveReason)}
                                onClick={() => void submitFrontierWaive()}
                              >
                                {t("Confirm waive")}
                              </Button>
                              <Button
                                type="button"
                                size="sm"
                                variant="ghost"
                                className="h-7 px-2 text-xs"
                                disabled={waiveBusy}
                                onClick={() => dispatch({ type: "frontierWaiveClosed" })}
                              >
                                {t("Cancel")}
                              </Button>
                            </div>
                            {waiveErr && <p className="text-red-500 text-xs">{waiveErr}</p>}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            ) : (
              <p className="text-muted-foreground text-xs">
                {frontier.open_count === 0 ? t("No open cells recorded.") : t("Unavailable")}
              </p>
            )}
          </div>
        </section>
      )}
      {/* V3 Intelligence Blackboard: capability handles, EV leads, and surface circuit breakers. */}
      {blackboard && (
        <details className="group/section min-w-0 space-y-3 border-t py-3">
          <summary className="flex cursor-pointer list-none flex-wrap items-center gap-2 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring">
            <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground transition-transform group-open/section:rotate-90" />
            <RadarIcon className="size-4 text-muted-foreground" />
            {t("Intelligence Blackboard")}
            <span className="font-normal text-muted-foreground text-xs tabular-nums">
              {t("{handles} handles · {leads} leads · {deadEnds} circuit breakers", {
                handles: blackboard.capability_handles.length,
                leads: blackboard.leads.length,
                deadEnds: blackboard.dead_ends.length,
              })}
            </span>
          </summary>
          {blackboard.seed_finding_ids && blackboard.seed_finding_ids.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5 text-xs">
              <span>{t("Locked seed findings:")}</span>
              {blackboard.seed_finding_ids.map((fid) => (
                <Link
                  key={fid}
                  href={`/function/findings/detail?id=${fid}&from_task=${encodeURIComponent(taskId)}`}
                  className="rounded border bg-muted/50 px-1.5 py-0.5 font-mono text-primary hover:underline"
                >
                  #{fid}
                </Link>
              ))}
            </div>
          )}
          <div className="grid gap-4 xl:grid-cols-3">
            {/* Capability Handles */}
            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex items-center justify-between font-semibold text-xs">
                <span className="flex items-center gap-1.5">
                  <KeyRoundIcon className="size-3.5 text-amber-500" />
                  {t("Capability Handles")}
                </span>
                <Badge variant="secondary" className="font-mono text-[10px]">
                  {blackboard.capability_handles.length}
                </Badge>
              </div>
              {blackboard.capability_handles.length === 0 ? (
                <p className="text-muted-foreground text-xs">{t("No verified capability handles yet.")}</p>
              ) : (
                <div className="flex max-h-56 flex-col gap-1.5 overflow-y-auto pr-1 text-xs">
                  {blackboard.capability_handles.map((h) => (
                    <div key={h.id} className="border-b py-2 last:border-0">
                      <div className="flex flex-wrap items-center justify-between gap-1">
                        <span className="font-medium">{h.label}</span>
                        <Badge variant="outline" className="font-mono text-[10px]">
                          {h.liveness}
                        </Badge>
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                        <code>{h.kind}</code>
                        {h.target_scope && <span>· {h.target_scope}</span>}
                        {(h.secret_plain || h.secret_masked) && (
                          <code className="rounded bg-muted px-1">{h.secret_plain || h.secret_masked}</code>
                        )}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* Exploration Leads */}
            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex items-center justify-between font-semibold text-xs">
                <span className="flex items-center gap-1.5">
                  <RadarIcon className="size-3.5 text-muted-foreground" />
                  {t("EV Exploration Leads")}
                </span>
                <Badge variant="secondary" className="font-mono text-[10px]">
                  {blackboard.leads.length}
                </Badge>
              </div>
              {blackboard.leads.length === 0 ? (
                <p className="text-muted-foreground text-xs">{t("No exploration leads recorded.")}</p>
              ) : (
                <div className="flex max-h-56 flex-col gap-1.5 overflow-y-auto pr-1 text-xs">
                  {blackboard.leads.slice(0, 20).map((lead) => (
                    <div key={lead.id} className="border-b py-2 last:border-0">
                      <div className="flex flex-wrap items-center justify-between gap-1">
                        <Badge variant="default" className="h-4 px-1.5 font-mono text-[10px]">
                          EV {lead.ev_score}
                        </Badge>
                        <Badge variant="outline" className="font-mono text-[10px]">
                          {lead.state}
                        </Badge>
                      </div>
                      <p className="mt-1 line-clamp-2 font-medium">{lead.hypothesis}</p>
                      <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                        {lead.vulnclass && <span>{vulnClassLabel(lead.vulnclass)}</span>}
                        {lead.target_url && <code className="truncate">{lead.target_url}</code>}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* Dead Ends & Circuit Breakers */}
            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex items-center justify-between font-semibold text-xs">
                <span className="flex items-center gap-1.5">
                  <OctagonAlertIcon className="size-3.5 text-rose-500" />
                  {t("Surface Circuit Breakers")}
                </span>
                <Badge variant="secondary" className="font-mono text-[10px]">
                  {blackboard.dead_ends.length}
                </Badge>
              </div>
              {blackboard.dead_ends.length === 0 ? (
                <p className="text-muted-foreground text-xs">{t("No cooled-off dead ends triggered.")}</p>
              ) : (
                <div className="flex max-h-56 flex-col gap-1.5 overflow-y-auto pr-1 text-xs">
                  {blackboard.dead_ends.map((de) => (
                    <div key={de.id} className="border-b py-2 last:border-0">
                      <div className="flex flex-wrap items-center justify-between gap-1">
                        <code className="truncate font-mono text-[11px]">{de.surface_key}</code>
                        <Badge variant={de.cooled_off ? "destructive" : "outline"} className="font-mono text-[10px]">
                          {de.cooled_off ? t("Cooled off") : `${de.strike_count}x`}
                        </Badge>
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                        <span>{de.blocker_kind}</span>
                        {de.vulnclass && <span>· {vulnClassLabel(de.vulnclass)}</span>}
                      </div>
                      {de.unlock_hint && <p className="mt-0.5 text-[11px] text-muted-foreground">{de.unlock_hint}</p>}
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </details>
      )}
      {/* LLM token usage: grouped by model, data from llm_records (requires LLM recording enabled). */}
      <details className="group/section min-w-0 space-y-3 border-t py-3">
        <summary className="flex cursor-pointer list-none flex-wrap items-center gap-2 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring">
          <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground transition-transform group-open/section:rotate-90" />
          <CoinsIcon className="size-4 text-muted-foreground" /> {t("LLM token usage")}
          <span className="font-normal text-muted-foreground text-xs">
            {tokenTotals.calls > 0
              ? t("(per model, {count} calls in total)", { count: tokenTotals.calls })
              : t("(per model)")}
          </span>
        </summary>
        <div className="flex flex-col gap-3">
          {modelTokens.length > 0 ? (
            <>
              {/* Totals overview */}
              <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 text-sm">
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{t("Input")} </span>
                  <span className="font-semibold">{formatTokens(tokenTotals.input)}</span>
                </span>
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{t("Output")} </span>
                  <span className="font-semibold">{formatTokens(tokenTotals.output)}</span>
                </span>
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{t("Cache read")} </span>
                  <span className="font-semibold">{formatTokens(tokenTotals.cacheRead)}</span>
                </span>
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{t("Cache hit rate")} </span>
                  <span className="font-semibold text-emerald-500">
                    {cacheHitRate(tokenTotals.cacheRead, tokenTotals.input)}
                  </span>
                </span>
              </div>
              {/* Per-model detail table */}
              <div className="overflow-x-auto">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b text-left text-muted-foreground text-xs">
                      <th className="py-1.5 pr-3 font-medium">{t("Model")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{t("Calls")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{t("Input")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{t("Output")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{t("Cache read")}</th>
                      <th className="py-1.5 text-right font-medium">{t("Hit rate")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {modelTokens.map((m) => (
                      <tr key={m.model} className="border-b last:border-0">
                        <td className="max-w-[16rem] truncate py-1.5 pr-3 font-mono text-xs" title={m.model}>
                          {m.model}
                        </td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{m.calls}</td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{formatTokens(m.input_tokens)}</td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{formatTokens(m.output_tokens)}</td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{formatTokens(m.cache_read_tokens)}</td>
                        <td className="py-1.5 text-right text-emerald-500 tabular-nums">
                          {cacheHitRate(m.cache_read_tokens, m.input_tokens)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          ) : (
            <p className="text-muted-foreground text-sm">
              {t("No LLM usage yet (the task has made no calls, or records are still being written).")}
            </p>
          )}
        </div>
      </details>
    </div>
  );
}

function egressDecisionVariant(decision: string) {
  if (decision === "deny") return "destructive" as const;
  if (decision === "error") return "secondary" as const;
  return "default" as const;
}

// TaskEgressCard shows what the per-task egress proxy actually enforces (the allowlist it was started
// with) and what it decided lately, so an operator can tell a blocked host from an unapproved one.
// The saved scope can change independently of the running proxy.
function TaskEgressCard({ taskId, scope }: { taskId: string; scope: TaskScopeState["scope"]["value"] }) {
  const snapshot = useSnapshot(
    taskId,
    async (signal) => {
      const response = await api.taskEgress(taskId, signal);
      if (!validEgressView(response)) throw new Error(t("Unavailable"));
      return response;
    },
    15000,
  );
  useRefreshOnScopeChange(scope, snapshot.refresh);
  const { value: view, refreshing: busy } = snapshot;
  const load = snapshot.refresh;
  const err = snapshot.error?.message;

  const domains = view?.domains ?? [];
  const exactDomains = view?.exact_domains ?? [];
  const cidrs = view?.cidrs ?? [];
  const allowRuleCount = view?.allow_rule_count ?? 0;
  // Newest first, whether the backend appended the entries oldest- or
  // newest-first. The notice below also fires when this cap hides entries the
  // response still carries, so a slice of 11 to 100 is not silently truncated.
  const allEntries = view?.entries ?? [];
  const recent = newestFirstEgressEntries(allEntries, egressRecentLimit);
  const olderHidden = olderEgressEntriesHidden(allEntries.length, recent.length, Boolean(view?.entries_truncated));

  return (
    <section className="sg-panel min-w-0 space-y-2.5 p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="flex flex-wrap items-center gap-2 font-medium text-sm">
          <ShieldCheckIcon className="size-4 text-muted-foreground" /> {t("Task egress")}
          <span className="text-xs">{snapshotLabel(snapshot)}</span>
          {view?.sandbox_mode ? <Badge variant="secondary">{view.sandbox_mode}</Badge> : null}
          {view?.allow_public_egress && !view.revocation_pending && !view.scope_error && !err ? (
            <Badge variant="secondary" className="bg-emerald-500/15 text-emerald-600 dark:text-emerald-400">
              {t("Public egress open")}
            </Badge>
          ) : null}
        </h2>
        <Button size="icon-xs" variant="ghost" aria-label={t("Refresh")} disabled={busy} onClick={() => void load()}>
          <RefreshCwIcon className={busy ? "animate-spin" : undefined} />
        </Button>
      </div>
      <div className="flex flex-col gap-3">
        {err ? <p className="text-red-500 text-xs">{err}</p> : null}
        {view && (
          <>
            {view.revocation_pending && (
              <p role="alert" className="font-semibold text-destructive text-sm">
                {t("Scope saved. Stop unconfirmed. Retry pause before resuming.")}
              </p>
            )}
            {!snapshot.error && view.revocation_pending === false && view.revocation_confirmed_at && (
              <p className="text-muted-foreground text-xs">
                {t("Previous proxy stopped at {time}. New connections remain unverified.", {
                  time: formatShortDateTime(view.revocation_confirmed_at, { year: true }),
                })}
              </p>
            )}
            {view?.scope_error ? (
              <p className="text-amber-600 text-xs dark:text-amber-400">{view.scope_error}</p>
            ) : null}

            {!view.scope_error && (
              <div className="flex flex-col gap-1.5">
                <div className="text-muted-foreground text-xs">{t("Saved scope · active version unconfirmed")}</div>
                {exactDomains.length > 0 && (
                  <div className="flex flex-wrap gap-1">
                    {exactDomains.map((name) => (
                      <Badge
                        key={name}
                        variant="outline"
                        className="max-w-full whitespace-normal [overflow-wrap:anywhere]"
                      >
                        {t("Exact host")} · {name}
                      </Badge>
                    ))}
                  </div>
                )}
                {(function renderAllowedScope() {
                  if (domains.length + cidrs.length + exactDomains.length > 0) {
                    return (
                      <div className="flex flex-wrap gap-1">
                        {[...domains, ...cidrs].map((value) => (
                          <Badge
                            key={value}
                            variant="outline"
                            className="max-w-full whitespace-normal font-mono [overflow-wrap:anywhere]"
                          >
                            {domains.includes(value) ? `${t("Domain suffix")} · ` : ""}
                            {value}
                          </Badge>
                        ))}
                      </div>
                    );
                  }
                  if (view.revocation_pending || err) {
                    return null;
                  }
                  if (view?.allow_public_egress) {
                    return (
                      <p className="text-emerald-600 text-xs dark:text-emerald-400">
                        {t(
                          "Public internet egress is enabled without approval. Private/loopback/metadata IPs and global/task block rules ({count}) remain enforced.",
                          { count: view.deny_rule_count ?? 0 },
                        )}
                      </p>
                    );
                  }
                  return (
                    <p className="text-amber-600 text-xs dark:text-amber-400">
                      {t(
                        "The allowlist is empty: the proxy denies every connection until an operator approves task scope.",
                      )}
                    </p>
                  );
                })()}
                {!view.revocation_pending &&
                !err &&
                view?.allow_public_egress &&
                domains.length + cidrs.length + exactDomains.length > 0 ? (
                  <p className="text-emerald-600 text-xs dark:text-emerald-400">
                    {t(
                      "Public internet egress is also open without approval; {count} block rule(s) and private-IP hard-denies remain enforced.",
                      { count: view.deny_rule_count ?? 0 },
                    )}
                  </p>
                ) : null}
                {!view.revocation_pending && !err && allowRuleCount > 0 ? (
                  <p className="text-muted-foreground text-xs">
                    {t("Task allow rules also grant egress: {count}.", { count: allowRuleCount })}
                  </p>
                ) : null}
              </div>
            )}

            <div className="text-muted-foreground text-xs">
              {view?.audit_written ? (
                <span>
                  {formatBytes(view.audit_size)} ·{" "}
                  {view.audit_mtime ? new Date(view.audit_mtime).toLocaleString(intlLocale) : "—"} ·{" "}
                  {t("decisions from egress.jsonl")}
                </span>
              ) : (
                <span>{t("The task's egress audit file is unavailable.")}</span>
              )}
            </div>

            {recent.length > 0 && (
              <div className="flex flex-col gap-1">
                <p className="text-muted-foreground text-xs">
                  {t("An allowed connection does not confirm that the HTTP request and response were recorded.")}
                </p>
                {recent.map((entry, i) => (
                  <div
                    key={egressEntryKey(i, entry)}
                    className="flex flex-wrap items-center gap-2 rounded-md border px-2 py-1 text-xs"
                  >
                    <span className="min-w-0 flex-1 basis-36 truncate font-mono">
                      {entry.host}:{entry.port}
                    </span>
                    <span className="max-w-full truncate font-mono">{entry.protocol}</span>
                    <Badge variant={egressDecisionVariant(entry.decision)}>{entry.decision}</Badge>
                    <span className="truncate font-mono text-muted-foreground">{entry.resolved_ip}</span>
                    <span className="shrink-0 text-muted-foreground">{formatShortDateTime(entry.ts)}</span>
                  </div>
                ))}
              </div>
            )}
            {recent.length === 0 && view.audit_written && (
              <p className="text-muted-foreground text-xs">{t("No decisions to display.")}</p>
            )}
            {olderHidden ? <p className="text-muted-foreground text-xs">{t("Older entries are not shown.")}</p> : null}
          </>
        )}
      </div>
    </section>
  );
}

const TASK_RULE_KIND_OPTIONS: { value: AssetInterceptKind; label: string; placeholder: string }[] = [
  { value: "exact_domain", label: t("Domain (exact)"), placeholder: "example.gov.cn" },
  { value: "exact_ip", label: t("IP (exact)"), placeholder: "203.0.113.10" },
  { value: "exact_url", label: t("URL (exact)"), placeholder: "https://example.com/login" },
  { value: "domain_suffix", label: t("Domain (suffix)"), placeholder: "example.com" },
  { value: "fuzzy_domain", label: t("Domain (fuzzy)"), placeholder: ".gov.cn" },
  { value: "fuzzy_ip", label: t("IP (fuzzy)"), placeholder: "203.0.113." },
  { value: "fuzzy_url", label: t("URL (fuzzy)"), placeholder: "/admin" },
  { value: "cidr", label: "CIDR", placeholder: "192.168.0.0/16" },
];

const TASK_RULE_KIND_LABEL: Record<AssetInterceptKind, string> = Object.fromEntries(
  TASK_RULE_KIND_OPTIONS.map((o) => [o.value, o.label]),
) as Record<AssetInterceptKind, string>;

// TaskInterceptRulesCard manages "task-level asset intercept / allow rules" on the task detail overview:
// list + add + inline edit + delete + enable toggle. Rules apply to this task only and never enter the global table.
function TaskInterceptRulesCard({ taskId }: { taskId: string }) {
  const [state, dispatch] = React.useReducer(taskInterceptRulesCardReducer, initialTaskInterceptRulesCardState);
  const { rules } = state;
  const [rulesRead, setRulesRead] = React.useState<SectionRead>("loading");
  const { pending: busy, error: err } = state.requests.save;
  const { action: newAction, kind: newKind, pattern: newPattern, note: newNote } = state.form;
  const { id: editId, action: editAction, kind: editKind, pattern: editPattern, note: editNote } = state.editor;
  // The gate is its own read and its own write, so it keeps local state beside the reducer.
  // targetGate is undefined until the task row is read, so the switch never shows a guessed state.
  const [targetGate, setTargetGate] = React.useState<boolean | undefined>(undefined);
  const [taskFinished, setTaskFinished] = React.useState(false);
  const [gateBusy, setGateBusy] = React.useState(false);
  const [gateErr, setGateErr] = React.useState("");
  // Switching between two task details keeps this card mounted, so a response can arrive after the
  // operator moved to another task. Two things guard every state write: taskIdRef names the task the
  // card shows now (a write started for the previous task returns early), and the request counters drop
  // a response that a newer request for the same task has already superseded.
  const taskIdRef = React.useRef(taskId);
  taskIdRef.current = taskId;
  const rulesRequestRef = React.useRef(0);
  const gateRequestRef = React.useRef(0);

  const load = React.useCallback(async () => {
    if (taskIdRef.current !== taskId) return;
    const request = ++rulesRequestRef.current;
    try {
      const next = await api.taskInterceptRules(taskId);
      if (taskIdRef.current !== taskId || rulesRequestRef.current !== request) return;
      dispatch({ type: "rulesLoaded", rules: next });
      setRulesRead("ready");
    } catch {
      if (taskIdRef.current !== taskId || rulesRequestRef.current !== request) return;
      setRulesRead("failed");
    }
  }, [taskId]);

  const loadGate = React.useCallback(async () => {
    if (taskIdRef.current !== taskId) return;
    const request = ++gateRequestRef.current;
    setGateErr("");
    try {
      const task = await api.task(taskId);
      if (taskIdRef.current !== taskId || gateRequestRef.current !== request) return;
      // A backend that omits the field reads as unknown, never as "off".
      setTargetGate(typeof task.target_gate === "boolean" ? task.target_gate : undefined);
      setTaskFinished(task.status === "done" || task.status === "failed" || task.status === "timeout");
    } catch (e) {
      if (taskIdRef.current !== taskId || gateRequestRef.current !== request) return;
      setTargetGate(undefined);
      setGateErr((e as Error).message);
    }
  }, [taskId]);

  // The rules and the gate are read separately: a failure in one must not hide the other, and a failed
  // gate read must never leave the switch disabled with no way to retry. The gate state is dropped on a
  // task switch so the switch cannot show, or write, the previous task's value.
  React.useEffect(() => {
    setTargetGate(undefined);
    setTaskFinished(false);
    setGateErr("");
    setGateBusy(false);
    void load();
    void loadGate();
  }, [load, loadGate]);

  // toggleTargetGate flips the task's target gate. The API answers the patched task, so the switch shows
  // the state the backend actually stored rather than the one that was clicked.
  async function toggleTargetGate(next: boolean) {
    const request = ++gateRequestRef.current;
    setGateBusy(true);
    setGateErr("");
    try {
      const task = await api.setTaskTargetGate(taskId, next);
      if (taskIdRef.current !== taskId || gateRequestRef.current !== request) return;
      setTargetGate(typeof task.target_gate === "boolean" ? task.target_gate : undefined);
    } catch (e) {
      if (taskIdRef.current !== taskId || gateRequestRef.current !== request) return;
      setGateErr((e as Error).message);
    } finally {
      if (taskIdRef.current === taskId && gateRequestRef.current === request) setGateBusy(false);
    }
  }

  async function add() {
    if (!newPattern.trim()) return;
    dispatch({ type: "request/started", key: "save" });
    try {
      await api.createTaskInterceptRule(taskId, {
        action: newAction,
        kind: newKind,
        pattern: newPattern.trim(),
        note: newNote.trim(),
        enabled: true,
      });
      if (taskIdRef.current !== taskId) return;
      dispatch({ type: "ruleAdded" });
      await load();
    } catch (e) {
      if (taskIdRef.current !== taskId) return;
      if (e instanceof PendingRevocationError) {
        dispatch({ type: "ruleAdded" });
        await load();
      }
      dispatch({ type: "request/failed", key: "save", error: (e as Error).message });
    } finally {
      // The pending flag is shared state, so it is always cleared: a request that belongs to the
      // previous task must not leave the next task's form disabled.
      dispatch({ type: "request/finished", key: "save" });
    }
  }

  async function saveEdit(r: AssetInterceptRule) {
    if (!editPattern.trim()) return;
    dispatch({ type: "request/started", key: "save" });
    try {
      await api.updateTaskInterceptRule(taskId, r.id, {
        action: editAction,
        kind: editKind,
        pattern: editPattern.trim(),
        note: editNote.trim(),
        enabled: r.enabled,
      });
      if (taskIdRef.current !== taskId) return;
      dispatch({ type: "ruleSaved" });
      await load();
    } catch (e) {
      if (taskIdRef.current !== taskId) return;
      if (e instanceof PendingRevocationError) {
        dispatch({ type: "ruleSaved" });
        await load();
      }
      dispatch({ type: "request/failed", key: "save", error: (e as Error).message });
    } finally {
      dispatch({ type: "request/finished", key: "save" });
    }
  }

  async function changeRule(r: AssetInterceptRule, action: "toggle" | "remove") {
    if (busy) return;
    dispatch({ type: "request/started", key: "save" });
    try {
      if (action === "remove") await api.deleteTaskInterceptRule(taskId, r.id);
      else await api.toggleTaskInterceptRule(taskId, r.id, !r.enabled);
    } catch (e) {
      dispatch({ type: "request/failed", key: "save", error: (e as Error).message });
    } finally {
      await load();
      dispatch({ type: "request/finished", key: "save" });
    }
  }

  // Only an enabled block rule is affected by the gate; an allow rule or a switched-off rule is not, so the
  // amber warning below must not fire for them.
  const blockRuleCount = rules.filter((r) => r.enabled && r.action !== "allow").length;
  const placeholder = TASK_RULE_KIND_OPTIONS.find((o) => o.value === newKind)?.placeholder ?? "";

  function renderRules() {
    if (rules.length > 0) {
      return (
        <div className="flex flex-col gap-1.5">
          {rules.map((r) =>
            editId === r.id ? (
              <div key={r.id} className="flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5">
                <NativeSelect
                  size="sm"
                  aria-label={t("Actions")}
                  value={editAction}
                  onChange={(e) =>
                    dispatch({ type: "editorChanged", patch: { action: e.target.value as "block" | "allow" } })
                  }
                >
                  <NativeSelectOption value="block">{t("Block")}</NativeSelectOption>
                  <NativeSelectOption value="allow">{t("Allow")}</NativeSelectOption>
                </NativeSelect>
                <NativeSelect
                  size="sm"
                  aria-label={t("Type")}
                  value={editKind}
                  onChange={(e) =>
                    dispatch({ type: "editorChanged", patch: { kind: e.target.value as AssetInterceptKind } })
                  }
                >
                  {TASK_RULE_KIND_OPTIONS.map((o) => (
                    <NativeSelectOption key={o.value} value={o.value}>
                      {o.label}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                <Input
                  className="h-7 w-full min-w-0 flex-1 text-sm sm:w-auto sm:min-w-56"
                  aria-label={t("Pattern")}
                  value={editPattern}
                  onChange={(e) => dispatch({ type: "editorChanged", patch: { pattern: e.target.value } })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void saveEdit(r);
                    if (e.key === "Escape") dispatch({ type: "editCancelled" });
                  }}
                  disabled={busy}
                  autoFocus
                />
                <Input
                  className="h-7 w-full text-sm sm:w-36"
                  placeholder={t("Note (optional)")}
                  value={editNote}
                  onChange={(e) => dispatch({ type: "editorChanged", patch: { note: e.target.value } })}
                  disabled={busy}
                />
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={busy || !editPattern.trim()}
                  aria-label={`${t("Save")} · ${r.pattern}`}
                  onClick={() => void saveEdit(r)}
                >
                  <CheckIcon className="size-3.5 text-emerald-500" />
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={busy}
                  aria-label={`${t("Cancel")} · ${r.pattern}`}
                  onClick={() => dispatch({ type: "editCancelled" })}
                >
                  <XIcon className="size-3.5" />
                </Button>
              </div>
            ) : (
              <div key={r.id} className="flex min-w-0 flex-wrap items-center gap-2 border-b py-2 text-sm last:border-0">
                <span
                  className={`shrink-0 rounded px-1.5 py-0.5 text-xs ${
                    r.action === "allow"
                      ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                      : "bg-red-500/15 text-red-600 dark:text-red-400"
                  }`}
                >
                  {r.action === "allow" ? t("Allow") : t("Block")}
                </span>
                <span className="shrink-0 text-muted-foreground text-xs">{TASK_RULE_KIND_LABEL[r.kind]}</span>
                <code className="min-w-0 grow basis-44 text-xs [overflow-wrap:anywhere]">{r.pattern}</code>
                {r.note && (
                  <span className="max-w-full text-muted-foreground text-xs [overflow-wrap:anywhere]">{r.note}</span>
                )}
                <Switch
                  aria-label={r.pattern}
                  disabled={busy}
                  checked={r.enabled}
                  onCheckedChange={() => void changeRule(r, "toggle")}
                />
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={busy}
                  aria-label={`${t("Edit")} · ${r.pattern}`}
                  onClick={() => dispatch({ type: "editStarted", rule: r })}
                >
                  <PencilIcon className="size-3.5" />
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  disabled={busy}
                  aria-label={`${t("Delete")} · ${r.pattern}`}
                  onClick={() => void changeRule(r, "remove")}
                >
                  <Trash2Icon className="size-3.5 text-red-500" />
                </Button>
              </div>
            ),
          )}
        </div>
      );
    }
    if (rulesRead === "ready") {
      return (
        <p className="text-muted-foreground text-sm">
          {t(
            'No task-level rules. A "Block" hit forbids testing; "Allow" is a whitelist — once configured, this task only permits assets that match an allow rule (no whitelist when unconfigured).',
          )}
        </p>
      );
    }
    return null;
  }

  function gateDescription() {
    if (targetGate === undefined) {
      if (gateErr) {
        return t("The gate state could not be read.");
      }
      return t("Reading the gate state…");
    }
    if (targetGate) {
      return t(
        "On: a block rule stops the call before it runs. A destination that no approval pin covers waits about five minutes for your decision, then the call is refused.",
      );
    }
    if (blockRuleCount > 0) {
      return t(
        "Off: outbound connections are not checked, so the block rules below are NOT evaluated for network endpoints. Turn the gate on to enforce them.",
      );
    }
    return t("Off: outbound connections are not checked against these rules.");
  }

  return (
    <section className="sg-panel min-w-0 space-y-2.5 p-3">
      <div>
        <h2 className="flex flex-wrap items-center gap-2 font-medium text-sm">
          <ShieldCheckIcon className="size-4 text-muted-foreground" /> {t("Task-level asset intercept / allow")}
          <span className="font-normal text-muted-foreground text-xs">
            {t("(this task only, never global; block rules evaluate before allow rules, {count} in total)", {
              count: rulesRead === "ready" ? rules.length : "—",
            })}
          </span>
        </h2>
      </div>
      <div className="flex flex-col gap-3">
        {/* Target gate: the switch that decides whether the block rules below are matched against outbound
            network endpoints at all. It is editable mid-run; the next tool call reads the new value. */}
        <div className="flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-2 text-sm">
          <Switch
            id={`task-target-gate-${taskId}`}
            aria-describedby={`task-target-gate-note-${taskId}`}
            checked={targetGate === true}
            disabled={gateBusy || targetGate === undefined || taskFinished}
            onCheckedChange={(checked) => void toggleTargetGate(checked)}
          />
          <label htmlFor={`task-target-gate-${taskId}`} className="cursor-pointer font-medium">
            {t("Target gate (approve outbound network endpoints)")}
          </label>
          <span
            id={`task-target-gate-note-${taskId}`}
            className={`text-xs ${
              targetGate === false && blockRuleCount > 0
                ? "text-amber-600 dark:text-amber-400"
                : "text-muted-foreground"
            }`}
          >
            {gateDescription()}
          </span>
          {targetGate === undefined && gateErr && (
            <Button size="sm" variant="ghost" className="h-6 shrink-0 px-1.5" onClick={() => void loadGate()}>
              <RefreshCwIcon className="size-3.5" /> {t("Retry")}
            </Button>
          )}
          {gateErr && targetGate !== undefined && <span className="text-red-500 text-xs">{gateErr}</span>}
          {taskFinished && (
            <span className="text-muted-foreground text-xs">
              {t("This task has finished, so no tool call reads this gate.")}
            </span>
          )}
        </div>
        <p className="text-muted-foreground text-xs">
          {t(
            "Allow rules do not apply to this gate: they set asset scope and the sandbox egress list. The gate asks for every destination until an approval pins it.",
          )}
        </p>
        <details className="group/add min-w-0">
          <summary className="flex w-fit cursor-pointer list-none items-center gap-1.5 rounded-sm font-medium text-sm focus-visible:ring-2 focus-visible:ring-ring">
            <PlusIcon className="size-3.5 transition-transform group-open/add:rotate-45" />
            {t("Add")} · {t("Task-level asset intercept / allow")}
          </summary>
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <NativeSelect
              size="sm"
              aria-label={t("Actions")}
              value={newAction}
              onChange={(e) =>
                dispatch({ type: "formChanged", patch: { action: e.target.value as "block" | "allow" } })
              }
            >
              <NativeSelectOption value="block">{t("Block")}</NativeSelectOption>
              <NativeSelectOption value="allow">{t("Allow")}</NativeSelectOption>
            </NativeSelect>
            <NativeSelect
              size="sm"
              aria-label={t("Type")}
              value={newKind}
              onChange={(e) => dispatch({ type: "formChanged", patch: { kind: e.target.value as AssetInterceptKind } })}
            >
              {TASK_RULE_KIND_OPTIONS.map((o) => (
                <NativeSelectOption key={o.value} value={o.value}>
                  {o.label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <Input
              className="h-7 w-full min-w-0 flex-1 text-sm sm:w-auto sm:min-w-56"
              placeholder={placeholder}
              aria-label={t("Pattern")}
              value={newPattern}
              onChange={(e) => dispatch({ type: "formChanged", patch: { pattern: e.target.value } })}
              onKeyDown={(e) => {
                if (e.key === "Enter") void add();
              }}
              disabled={busy}
            />
            <Input
              className="h-7 w-full text-sm sm:w-36"
              placeholder={t("Note (optional)")}
              value={newNote}
              onChange={(e) => dispatch({ type: "formChanged", patch: { note: e.target.value } })}
              disabled={busy}
            />
            <Button size="sm" variant="outline" disabled={busy || !newPattern.trim()} onClick={() => void add()}>
              <PlusIcon className="size-3.5" /> {t("Add")}
            </Button>
          </div>
        </details>
        {err && (
          <p role="alert" className="text-destructive text-xs">
            {err}
          </p>
        )}
        <SectionReadNotice state={rulesRead} retry={load} />
        {/* Rule list */}
        {renderRules()}
      </div>
    </section>
  );
}
