import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { ShieldAlert } from "lucide-react";
import { Toaster, toast } from "sonner";
import { sanitizeToastMessage } from "./lib/errorFormat";
import { AppShell, PageScrollBody } from "./components/AppShell";
import { AuthGate } from "./components/AuthGate";
import { Modal } from "./components/Modal";
import {
  AllTasksDrawer,
  DispatchTaskModal,
} from "./components/TaskControlModals";
import { CommandPalette } from "./components/ui/CommandPalette";
import { SkeletonList } from "./components/ui/Skeleton";
import { useCollectionsQuery, useTasksQuery } from "./hooks/useCommandData";
import {
  invalidateAllGlobalQueries,
  useDashboardSummaryQuery,
  useHighPriorityAssetsQuery,
  usePendingApprovalsQuery,
} from "./hooks/useGlobalQueries";
import { useTaskControlActions } from "./hooks/useTaskMutations";
import {
  api,
  getToken,
  setToken,
  setUnauthorizedHandler,
  subscribeEvents,
  subscribeSseStatus,
} from "./lib/api";
import { formatDateTime } from "./lib/format";
import { HIGH_PRIORITY_CATEGORIES } from "./lib/priority";
import { qk, queryClient } from "./lib/queryClient";
import { navigateTo, useRoute } from "./lib/router";
import { CommandCenterPage } from "./pages/CommandCenterPage";
import type { AgentsTab } from "./pages/AgentsPage";
import { useCommandStore } from "./stores/commandStore";
import { useUiStore } from "./stores/uiStore";
import { Conversation, PageId, Task } from "./types";

const DashboardPage = lazy(() =>
  import("./pages/DashboardPage").then((m) => ({ default: m.DashboardPage }))
);
const AgentsPage = lazy(() =>
  import("./pages/AgentsPage").then((m) => ({ default: m.AgentsPage }))
);
const AssetsPage = lazy(() =>
  import("./pages/AssetsPage").then((m) => ({ default: m.AssetsPage }))
);
const ReportsPage = lazy(() =>
  import("./pages/ReportsPage").then((m) => ({ default: m.ReportsPage }))
);
const SettingsPage = lazy(() =>
  import("./pages/SettingsPage").then((m) => ({ default: m.SettingsPage }))
);

const THEME_KEY = "safeguard_theme_v2";
const HIGH_PRIORITY_CAT_SET = new Set<string>(HIGH_PRIORITY_CATEGORIES);
const VALID_AGENTS_TABS = new Set<AgentsTab>([
  "roster",
  "builder",
  "verifiers",
  "scripts",
  "skills",
  "evolution",
]);

function ConsoleApp() {
  const hasStoredToken = Boolean(getToken());
  const [authReady, setAuthReady] = useState<boolean>(hasStoredToken);
  const [initialized, setInitialized] = useState(true);
  const [initTokenRequired, setInitTokenRequired] = useState(false);
  const [authed, setAuthed] = useState<boolean>(hasStoredToken);

  const [theme, setTheme] = useState<"dark" | "light">(() => {
    try {
      return localStorage.getItem(THEME_KEY) === "dark" ? "dark" : "light";
    } catch {
      return "light";
    }
  });

  const { page, params, navigate } = useRoute();
  const [sseOnline, setSseOnline] = useState(false);
  const [decidingApprovalId, setDecidingApprovalId] = useState<number | null>(
    null
  );
  const [workerEdits, setWorkerEdits] = useState<Record<number, string>>({});

  const {
    dispatchOpen,
    tasksDrawerOpen,
    approvalsOpen,
    paletteOpen,
    closeDispatch,
    closeTasksDrawer,
    setApprovalsOpen,
    setPaletteOpen,
    resetOverlays,
  } = useUiStore();

  const notify = useCallback(
    (kind: "success" | "error" | "info", message: string) => {
      const safeMsg = sanitizeToastMessage(message);
      if (kind === "error") toast.error(safeMsg);
      else if (kind === "success") toast.success(safeMsg);
      else toast.info(safeMsg);
    },
    []
  );

  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
    try {
      localStorage.setItem(THEME_KEY, theme);
    } catch {
      // ignore
    }
  }, [theme]);

  useEffect(() => {
    if (!authed) return;
    const onKey = (e: globalThis.KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen(!useUiStore.getState().paletteOpen);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [authed, setPaletteOpen]);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      queryClient.clear();
      useCommandStore.getState().reset();
      useUiStore.getState().resetOverlays();
      setAuthed(false);
      setSseOnline(false);
    });
  }, []);

  useEffect(() => {
    return subscribeSseStatus((online) => setSseOnline(online));
  }, []);

  const checkAuthStatus = useCallback(async () => {
    try {
      const st = await api.get<{
        initialized: boolean;
        init_token_required?: boolean;
      }>("/auth/status");
      setInitialized(Boolean(st.initialized));
      setInitTokenRequired(Boolean(st.init_token_required));
      if (!st.initialized) {
        setToken(null);
        setAuthed(false);
      } else {
        setAuthed(Boolean(getToken()));
      }
    } catch {
      // keep existing token state if probe transiently fails
    } finally {
      setAuthReady(true);
    }
  }, []);

  useEffect(() => {
    void checkAuthStatus();
  }, [checkAuthStatus]);

  const summaryQuery = useDashboardSummaryQuery(authed, page === "dashboard");
  const approvalsQuery = usePendingApprovalsQuery(authed);
  const hpAssetsQuery = useHighPriorityAssetsQuery(authed && paletteOpen, true);
  const tasksQuery = useTasksQuery();
  const collectionsQuery = useCollectionsQuery(authed && dispatchOpen);
  const taskControl = useTaskControlActions();

  const summary = summaryQuery.data ?? null;
  const pendingApprovals = approvalsQuery.data ?? [];
  const allTasks = tasksQuery.data ?? summary?.tasks.recent ?? [];
  const collections = collectionsQuery.data ?? [];

  useEffect(() => {
    if (allTasks.length === 0) return;
    setWorkerEdits((prev) => {
      const next = { ...prev };
      let changed = false;
      for (const t of allTasks) {
        if (!(t.id in next)) {
          next[t.id] = String(t.max_workers);
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [allTasks]);

  const refreshDebounceRef = useRef<number | null>(null);

  const triggerRefresh = useCallback(() => {
    invalidateAllGlobalQueries();
  }, []);

  useEffect(() => {
    if (!authed) {
      setSseOnline(false);
      return;
    }
    const unsub = subscribeEvents((ev) => {
      const t = String(ev.type || "");
      if (t === "activity" || t === "intent_update") return;
      if (t === "intercept_pending") {
        const who = String(ev.agent_name || ev.agent || "agent");
        const tool = String(ev.tool_name || ev.tool || "");
        notify(
          "info",
          `高危动作等待审批：${who}${tool ? ` · ${tool}` : ""}`
        );
        void queryClient.invalidateQueries({ queryKey: qk.approvals });
        return;
      }
      if (t === "intercept_resolved") {
        void queryClient.invalidateQueries({ queryKey: qk.approvals });
        return;
      }
      if (t === "report_generated") {
        notify("info", `新战利品简报已生成：${String(ev.title || "")}`);
      } else if (t === "evolution_proposed") {
        const cnt = Number(ev.count || 1);
        notify("info", `新增 ${cnt} 条自进化改进建议`);
      }
      if (
        t === "resync" ||
        t === "report_generated" ||
        t === "evolution_proposed" ||
        t === "task_status" ||
        t === "finding_created"
      ) {
        if (refreshDebounceRef.current !== null) {
          window.clearTimeout(refreshDebounceRef.current);
        }
        refreshDebounceRef.current = window.setTimeout(() => {
          refreshDebounceRef.current = null;
          invalidateAllGlobalQueries();
        }, 2500);
      }
    });
    return () => {
      unsub();
      if (refreshDebounceRef.current !== null) {
        window.clearTimeout(refreshDebounceRef.current);
        refreshDebounceRef.current = null;
      }
    };
  }, [authed, notify, setApprovalsOpen]);

  const highPriorityUnprocessedCount = useMemo(() => {
    const tax = summary?.assets?.taxonomy ?? [];
    return tax
      .filter((c) => HIGH_PRIORITY_CAT_SET.has(c.category))
      .reduce((acc, c) => acc + (c.unprocessed || 0), 0);
  }, [summary]);

  const jumpHighPriorityAssets = useCallback(() => {
    navigate("assets", { priority: "high" });
  }, [navigate]);

  const jumpTask = useCallback(
    (tid: number) => {
      const matched = allTasks.find((t) => t.id === tid);
      useCommandStore.getState().selectTask(tid, matched?.status);
      navigate("command", { task: tid });
    },
    [allTasks, navigate]
  );

  const handleNav = useCallback(
    (next: PageId) => {
      if (next === "command") {
        const st = useCommandStore.getState();
        if (st.selectedTaskId) {
          navigate("command", { task: st.selectedTaskId });
          return;
        }
        if (st.activeConvId) {
          navigate("command", { conv: st.activeConvId });
          return;
        }
      }
      navigate(next);
    },
    [navigate]
  );

  const handleStartFindingConversation = useCallback(
    async (
      findingIds: number[],
      opts?: { title?: string; agentKey?: string; sourceReportId?: number }
    ) => {
      const cleanIds = Array.from(new Set(findingIds.filter((n) => n > 0)));
      if (cleanIds.length === 0) return;
      try {
        const created = await api.post<Conversation>("/conversations", {
          title: opts?.title || "",
          agent_key: opts?.agentKey || "dispatcher",
          finding_ids: cleanIds,
          source_report_id: opts?.sourceReportId,
        });
        queryClient.setQueryData<Conversation[]>(
          qk.globalConversations,
          (old = []) => [created, ...old.filter((c) => c.id !== created.id)]
        );
        useCommandStore.getState().selectGlobalConv(created);
        navigate("command", { conv: created.id });
        notify("success", `已开启战果专项对话「${created.title}」`);
      } catch (err) {
        notify(
          "error",
          err instanceof Error ? err.message : "开启战果对话失败"
        );
      }
    },
    [navigate, notify]
  );

  const handleDecideApproval = async (id: number, allow: boolean) => {
    setDecidingApprovalId(id);
    try {
      await api.post(`/guard/approvals/${id}/decide`, { allow });
      notify(
        allow ? "success" : "info",
        allow ? `已放行高危动作 #${id}` : `已拒绝高危动作 #${id}`
      );
      await queryClient.invalidateQueries({ queryKey: qk.approvals });
      const remaining =
        queryClient.getQueryData<typeof pendingApprovals>(qk.approvals) ?? [];
      if (remaining.length === 0) setApprovalsOpen(false);
    } catch (err) {
      notify(
        "error",
        err instanceof Error ? err.message : "提交审批决定失败"
      );
    } finally {
      setDecidingApprovalId(null);
    }
  };

  const handleLogout = useCallback(() => {
    void api.post("/auth/logout", {}, { skipAuthRedirect: true }).catch(() => {});
    setToken(null);
    queryClient.clear();
    useCommandStore.getState().reset();
    resetOverlays();
    setAuthed(false);
    setSseOnline(false);
    notify("info", "已安全退出登录");
  }, [notify, resetOverlays]);

  const rawAgentsTab = params.get("tab") as AgentsTab | null;
  const activeAgentsTab: AgentsTab =
    rawAgentsTab && VALID_AGENTS_TABS.has(rawAgentsTab)
      ? rawAgentsTab
      : "roster";

  const enabledAgents = useMemo(
    () => (summary?.agents ?? []).filter((a) => a.enabled),
    [summary]
  );

  if (!authReady) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-canvas text-ink-muted text-xs font-mono">
        INITIALIZING SAFEGUARD CONSOLE...
      </div>
    );
  }

  return (
    <>
      {!authed ? (
        <AuthGate
          initialized={initialized}
          initTokenRequired={initTokenRequired}
          onSuccess={() => {
            setInitialized(true);
            setInitTokenRequired(false);
            setAuthed(true);
            invalidateAllGlobalQueries();
            notify("success", "登录成功");
          }}
        />
      ) : (
        <AppShell
          page={page}
          onNavigate={handleNav}
          onOpenCommandPalette={() => setPaletteOpen(true)}
          theme={theme}
          onToggleTheme={() =>
            setTheme((t) => (t === "dark" ? "light" : "dark"))
          }
          onRefresh={triggerRefresh}
          onLogout={handleLogout}
          unreadReports={summary?.reports?.unread ?? 0}
          pendingEvolution={summary?.evolution?.pending_count ?? 0}
          pendingApprovals={pendingApprovals.length}
          highPriorityCount={highPriorityUnprocessedCount}
          onOpenApprovals={() => {
            void queryClient.invalidateQueries({ queryKey: qk.approvals });
            setApprovalsOpen(true);
          }}
          runningTasks={summary?.tasks?.running ?? 0}
          sseOnline={sseOnline}
        >
          {page === "command" && (
            <CommandCenterPage
              summary={summary}
              onRefresh={triggerRefresh}
              onNavigate={navigate}
              onJumpHighPriorityAssets={jumpHighPriorityAssets}
              onOpenAgentBuilder={() =>
                navigateTo("agents", { tab: "builder" })
              }
              notify={notify}
            />
          )}

          <Suspense
            fallback={
              <PageScrollBody maxWidth="max-w-4xl">
                <div className="sg-card p-6">
                  <SkeletonList rows={5} />
                </div>
              </PageScrollBody>
            }
          >
            {page === "dashboard" && (
              <PageScrollBody>
                <DashboardPage
                  summary={summary}
                  onRefresh={triggerRefresh}
                  onNavigate={navigate}
                  onJumpCategory={(cat) =>
                    navigate("assets", { category: cat })
                  }
                  onJumpHighPriorityAssets={jumpHighPriorityAssets}
                  onJumpTask={jumpTask}
                  notify={notify}
                />
              </PageScrollBody>
            )}

            {page === "agents" && (
              <AgentsPage
                initialTab={activeAgentsTab}
                onTabChange={(t) =>
                  navigate("agents", { tab: t }, { replace: true })
                }
                onRefreshGlobal={triggerRefresh}
                notify={notify}
              />
            )}

            {page === "assets" && (
              <AssetsPage
                initialCategory={params.get("category")}
                initialHighPriority={params.get("priority") === "high"}
                onNavigate={navigate}
                onJumpTask={jumpTask}
                onRefreshGlobal={triggerRefresh}
                notify={notify}
              />
            )}

            {page === "reports" && (
              <ReportsPage
                agents={summary?.agents ?? []}
                onRefreshGlobal={triggerRefresh}
                onJumpTask={jumpTask}
                onStartFindingConversation={handleStartFindingConversation}
                notify={notify}
              />
            )}

            {page === "settings" && (
              <SettingsPage
                onRefreshGlobal={triggerRefresh}
                onLogout={handleLogout}
                notify={notify}
              />
            )}
          </Suspense>

          <CommandPalette
            open={paletteOpen}
            onClose={() => setPaletteOpen(false)}
            summary={summary}
            theme={theme}
            pendingApprovals={pendingApprovals.length}
            highPriorityAssetsOverride={hpAssetsQuery.data}
            onNavigate={handleNav}
            onJumpHighPriorityAssets={jumpHighPriorityAssets}
            onJumpTask={jumpTask}
            onOpenApprovals={() => {
              void queryClient.invalidateQueries({ queryKey: qk.approvals });
              setApprovalsOpen(true);
            }}
            onToggleTheme={() =>
              setTheme((t) => (t === "dark" ? "light" : "dark"))
            }
          />

          <DispatchTaskModal
            open={dispatchOpen}
            onClose={closeDispatch}
            taxonomy={summary?.assets.taxonomy ?? []}
            collections={collections}
            enabledAgents={enabledAgents}
            defaultWorkers={summary?.tasks.default_workers ?? 3}
            onCreated={async (task: Task) => {
              await queryClient.invalidateQueries({ queryKey: qk.tasks });
              triggerRefresh();
              useCommandStore.getState().selectTask(task.id, task.status);
              navigate("command", { task: task.id });
            }}
            notify={notify}
          />

          <AllTasksDrawer
            open={tasksDrawerOpen}
            onClose={closeTasksDrawer}
            tasks={allTasks}
            loadingTasks={tasksQuery.isLoading}
            concurrencyLimit={summary?.tasks.concurrency_limit ?? 3}
            defaultWorkers={summary?.tasks.default_workers ?? 3}
            onRefreshTasks={() =>
              queryClient.invalidateQueries({ queryKey: qk.tasks })
            }
            onSelectTask={jumpTask}
            onTaskAction={taskControl.handleTaskAction}
            onContinueTask={taskControl.handleContinueTask}
            onBatchPauseRunning={() =>
              taskControl.handleBatchPauseRunning(allTasks)
            }
            batchBusy={taskControl.batchBusy}
            workerEdits={workerEdits}
            setWorkerEdits={setWorkerEdits}
            savingTaskId={taskControl.savingTaskId}
            onSaveTaskWorkers={async (tid) => {
              await taskControl.handleSaveTaskWorkers(
                tid,
                workerEdits[tid] ?? ""
              );
            }}
          />

          <Modal
            open={approvalsOpen}
            onClose={() => setApprovalsOpen(false)}
            title={`高危动作人工审批 (${pendingApprovals.length})`}
            subtitle="请审查完整工具调用参数后决策；超时未处理将自动拒绝。"
          >
            <div className="space-y-3 max-h-[68vh] overflow-y-auto pr-1">
              {pendingApprovals.length === 0 ? (
                <div className="py-8 text-center text-xs text-ink-muted">
                  当前无待审批高危动作
                </div>
              ) : (
                pendingApprovals.map((ap) => (
                  <div
                    key={ap.id}
                    className="p-3.5 rounded-xl border border-rose-500/30 bg-subtle space-y-2.5"
                  >
                    <div className="flex items-start justify-between gap-2 text-xs">
                      <div className="space-y-0.5 min-w-0">
                        <div className="font-semibold text-ink-primary flex items-center gap-1.5 flex-wrap">
                          <ShieldAlert className="w-3.5 h-3.5 text-rose-500 shrink-0" />
                          <span className="font-mono">#{ap.id}</span>
                          <span>{ap.agent_name}</span>
                          <span className="px-1.5 py-0.5 rounded bg-surface border border-hairline font-mono text-[11px]">
                            {ap.tool_name}
                          </span>
                          {ap.task_id ? (
                            <span className="font-mono text-ink-muted">
                              Task #{ap.task_id}
                            </span>
                          ) : null}
                        </div>
                        {ap.reason && (
                          <div className="text-amber-700 dark:text-amber-300 text-[11.5px] break-words">
                            拦截依据：{ap.reason}
                          </div>
                        )}
                      </div>
                      <span className="text-[10.5px] font-mono text-ink-muted shrink-0">
                        {ap.created_at ? formatDateTime(ap.created_at) : ""}
                      </span>
                    </div>

                    <pre className="p-2.5 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
                      {typeof ap.tool_input === "string"
                        ? ap.tool_input
                        : JSON.stringify(ap.tool_input, null, 2)}
                    </pre>

                    <div className="flex items-center justify-end gap-2">
                      <button
                        type="button"
                        disabled={decidingApprovalId === ap.id}
                        onClick={() => void handleDecideApproval(ap.id, false)}
                        className="sg-btn-danger text-xs px-3 py-1.5"
                      >
                        拒绝执行
                      </button>
                      <button
                        type="button"
                        disabled={decidingApprovalId === ap.id}
                        onClick={() => void handleDecideApproval(ap.id, true)}
                        className="sg-btn-primary text-xs px-3 py-1.5"
                      >
                        确认放行
                      </button>
                    </div>
                  </div>
                ))
              )}
            </div>
          </Modal>
        </AppShell>
      )}
      <Toaster
        position="bottom-right"
        theme={theme}
        richColors
        closeButton
        toastOptions={{ className: "sg-toast" }}
      />
    </>
  );
}

export default function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <ConsoleApp />
    </QueryClientProvider>
  );
}
