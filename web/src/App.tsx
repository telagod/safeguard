import { Suspense, lazy, useCallback, useEffect, useRef, useState } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { ShieldAlert } from "lucide-react";
import { Toaster, toast } from "sonner";
import { AppShell } from "./components/AppShell";
import { AuthGate } from "./components/AuthGate";
import { Modal } from "./components/Modal";
import {
  api,
  getToken,
  setToken,
  setUnauthorizedHandler,
  subscribeEvents,
  subscribeSseStatus,
} from "./lib/api";
import { formatDateTime } from "./lib/format";
import { qk, queryClient } from "./lib/queryClient";
import { CommandCenterPage } from "./pages/CommandCenterPage";
import { useCommandStore } from "./stores/commandStore";
import { DashboardSummary, PageId } from "./types";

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

interface PendingGuardApproval {
  id: number;
  task_id?: number | null;
  agent_name: string;
  tool_name: string;
  tool_input: unknown;
  status: string;
  reason: string;
  created_at: number;
}

const THEME_KEY = "safeguard_theme_v2";

function parseHashPage(): PageId {
  const h = (window.location.hash || "").replace(/^#/, "").trim();
  if (h === "models") return "settings";
  if (h === "" || h === "home" || h === "command") return "command";
  if (h === "dashboard" || h === "agents" || h === "assets" || h === "reports" || h === "settings") {
    return h;
  }
  return "command";
}

export default function App() {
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

  const [page, setPage] = useState<PageId>(parseHashPage);
  const pageRef = useRef<PageId>(page);
  pageRef.current = page;

  const [agentsTab, setAgentsTab] = useState<"roster" | "builder" | "scripts" | "skills" | "evolution">("roster");
  const [assetInitialCategory, setAssetInitialCategory] = useState<string | null>(null);
  const [focusTaskId, setFocusTaskId] = useState<number | null>(null);

  const [summary, setSummary] = useState<DashboardSummary | null>(null);
  const [refreshSignal, setRefreshSignal] = useState(0);
  const [sseOnline, setSseOnline] = useState(false);

  // Global Guard human-in-the-loop approval queue + modal
  const [pendingApprovals, setPendingApprovals] = useState<PendingGuardApproval[]>([]);
  const [approvalModalOpen, setApprovalModalOpen] = useState(false);
  const [decidingApprovalId, setDecidingApprovalId] = useState<number | null>(null);

  const notify = useCallback((kind: "success" | "error" | "info", message: string) => {
    if (kind === "error") {
      toast.error(message);
    } else if (kind === "success") {
      toast.success(message);
    } else {
      toast.info(message);
    }
  }, []);

  // Theme class sync
  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
    try {
      localStorage.setItem(THEME_KEY, theme);
    } catch {
      // ignore
    }
  }, [theme]);

  // Register global 401 handler
  useEffect(() => {
    setUnauthorizedHandler(() => {
      queryClient.clear();
      useCommandStore.getState().reset();
      setAuthed(false);
      setSummary(null);
      setPendingApprovals([]);
      setApprovalModalOpen(false);
      setSseOnline(false);
    });
  }, []);

  // Subscribe to true SSE connection status
  useEffect(() => {
    return subscribeSseStatus((online) => {
      setSseOnline(online);
    });
  }, []);

  // Hash navigation sync
  useEffect(() => {
    const onHash = () => setPage(parseHashPage());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  const checkAuthStatus = useCallback(async () => {
    try {
      const st = await api.get<{ initialized: boolean; init_token_required?: boolean }>("/auth/status");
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

  const loadPendingApprovals = useCallback(async () => {
    if (!authed) return;
    try {
      const res = await api.get<{ items: PendingGuardApproval[] }>(
        "/guard/approvals?status=pending&limit=50"
      );
      setPendingApprovals(res.items || []);
    } catch {
      // ignore transient error
    }
  }, [authed]);

  const loadSummary = useCallback(
    async (forceFull = false) => {
      if (!authed) return;
      const wantFull = forceFull || pageRef.current === "dashboard";
      const path = wantFull ? "/dashboard/summary" : "/dashboard/summary?slim=1";
      try {
        const data = await api.get<DashboardSummary>(path);
        setSummary(data);
      } catch {
        // SSE status is tracked independently by subscribeSseStatus
      }
    },
    [authed]
  );

  const navigate = useCallback(
    (next: PageId) => {
      setPage(next);
      if (window.location.hash !== `#${next}`) {
        window.location.hash = `#${next}`;
      }
      if (next === "dashboard") {
        void loadSummary(true);
      }
    },
    [loadSummary]
  );

  const refreshDebounceRef = useRef<number | null>(null);

  const triggerRefresh = useCallback(() => {
    setRefreshSignal((n) => n + 1);
    void queryClient.invalidateQueries({ queryKey: qk.tasks });
    void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
    void loadSummary();
    void loadPendingApprovals();
  }, [loadSummary, loadPendingApprovals]);

  useEffect(() => {
    if (!authed) return;
    void loadSummary();
    void loadPendingApprovals();
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      void loadSummary();
      void loadPendingApprovals();
    }, 25000);
    return () => window.clearInterval(timer);
  }, [authed, loadSummary, loadPendingApprovals]);

  // Real-time SSE events subscription (debounced summary/global refresh + Guard approvals)
  useEffect(() => {
    if (!authed) {
      setSseOnline(false);
      return;
    }
    const unsub = subscribeEvents((ev) => {
      const t = String(ev.type || "");
      if (t === "activity" || t === "intent_update") {
        return;
      }
      if (t === "intercept_pending") {
        notify(
          "info",
          `高危动作等待审批：${String(ev.agent || "agent")} · ${String(ev.tool || "")}`
        );
        void loadPendingApprovals();
        setApprovalModalOpen(true);
        return;
      }
      if (t === "report_generated") {
        notify("info", `新的人话简报已生成：${String(ev.title || "")}`);
      } else if (t === "evolution_proposed") {
        const cnt = Number(ev.count || 1);
        notify("info", `系统新增 ${cnt} 条自进化改进建议`);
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
          triggerRefresh();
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
  }, [authed, notify, triggerRefresh, loadPendingApprovals]);

  const handleDecideApproval = async (id: number, allow: boolean) => {
    setDecidingApprovalId(id);
    try {
      await api.post(`/guard/approvals/${id}/decide`, { allow });
      notify(allow ? "success" : "info", allow ? `已放行高危动作 #${id}` : `已拒绝高危动作 #${id}`);
      setPendingApprovals((prev) => {
        const next = prev.filter((a) => a.id !== id);
        if (next.length === 0) setApprovalModalOpen(false);
        return next;
      });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "提交审批决定失败");
    } finally {
      setDecidingApprovalId(null);
    }
  };

  const handleLogout = useCallback(() => {
    void api.post("/auth/logout", {}, { skipAuthRedirect: true }).catch(() => {});
    setToken(null);
    queryClient.clear();
    useCommandStore.getState().reset();
    setAuthed(false);
    setSummary(null);
    setPendingApprovals([]);
    setApprovalModalOpen(false);
    setSseOnline(false);
    notify("info", "已安全退出登录");
  }, [notify]);

  if (!authReady) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[#F6F3EC] dark:bg-[#11100F] text-slate-500 dark:text-slate-400 text-sm">
        正在初始化 Safeguard 控制台...
      </div>
    );
  }

  return (
    <QueryClientProvider client={queryClient}>
      {!authed ? (
        <AuthGate
          initialized={initialized}
          initTokenRequired={initTokenRequired}
          onSuccess={() => {
            setInitialized(true);
            setInitTokenRequired(false);
            setAuthed(true);
            setRefreshSignal((n) => n + 1);
            notify("success", "登录成功，欢迎进入 Safeguard 指挥台");
          }}
        />
      ) : (
        <AppShell
          page={page}
          onNavigate={navigate}
          theme={theme}
          onToggleTheme={() => setTheme((t) => (t === "dark" ? "light" : "dark"))}
          onRefresh={triggerRefresh}
          onLogout={handleLogout}
          unreadReports={summary?.reports?.unread ?? 0}
          pendingEvolution={summary?.evolution?.pending_count ?? 0}
          pendingApprovals={pendingApprovals.length}
          onOpenApprovals={() => {
            void loadPendingApprovals();
            setApprovalModalOpen(true);
          }}
          runningTasks={summary?.tasks?.running ?? 0}
          sseOnline={sseOnline}
          fullBleed={page === "command"}
        >
          {page === "command" && (
            <CommandCenterPage
              summary={summary}
              refreshSignal={refreshSignal}
              initialTaskId={focusTaskId}
              onClearInitialTask={() => setFocusTaskId(null)}
              onRefresh={triggerRefresh}
              onNavigate={navigate}
              onOpenAgentBuilder={() => {
                setAgentsTab("builder");
                navigate("agents");
              }}
              notify={notify}
            />
          )}

          <Suspense
            fallback={
              <div className="p-8 text-center text-xs text-slate-400">正在加载视图...</div>
            }
          >
            {page === "dashboard" && (
              <DashboardPage
                summary={summary}
                refreshSignal={refreshSignal}
                onRefresh={triggerRefresh}
                onNavigate={navigate}
                onJumpCategory={(cat) => {
                  setAssetInitialCategory(cat);
                  navigate("assets");
                }}
                onJumpTask={(tid) => {
                  setFocusTaskId(tid);
                  navigate("command");
                }}
                notify={notify}
              />
            )}

            {page === "agents" && (
              <AgentsPage
                initialTab={agentsTab}
                onTabChange={setAgentsTab}
                onRefreshGlobal={triggerRefresh}
                notify={notify}
              />
            )}

            {page === "assets" && (
              <AssetsPage
                initialCategory={assetInitialCategory}
                onClearInitialCategory={() => setAssetInitialCategory(null)}
                onNavigate={navigate}
                onRefreshGlobal={triggerRefresh}
                notify={notify}
              />
            )}

            {page === "reports" && (
              <ReportsPage
                onRefreshGlobal={triggerRefresh}
                onJumpTask={(tid) => {
                  setFocusTaskId(tid);
                  navigate("command");
                }}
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

          <Modal
            open={approvalModalOpen}
            onClose={() => setApprovalModalOpen(false)}
            title={`高危动作人工审批 (${pendingApprovals.length})`}
            subtitle="请仔细审查完整工具参数后再决定是否放行；超时未处理将自动拒绝。"
          >
            <div className="space-y-3 max-h-[68vh] overflow-y-auto pr-1">
              {pendingApprovals.length === 0 ? (
                <div className="py-8 text-center text-xs text-slate-400">
                  当前没有待审批的高危动作
                </div>
              ) : (
                pendingApprovals.map((ap) => (
                  <div
                    key={ap.id}
                    className="p-3.5 rounded-xl border border-amber-500/40 bg-slate-50/70 dark:bg-[#171614] space-y-2.5"
                  >
                    <div className="flex items-start justify-between gap-2 text-xs">
                      <div className="space-y-0.5 min-w-0">
                        <div className="font-semibold text-slate-900 dark:text-slate-100 flex items-center gap-1.5 flex-wrap">
                          <ShieldAlert className="w-3.5 h-3.5 text-amber-500 shrink-0" />
                          <span>#{ap.id}</span>
                          <span>{ap.agent_name}</span>
                          <span className="px-1.5 py-0.5 rounded bg-slate-200/70 dark:bg-slate-800 font-mono text-[11px]">
                            {ap.tool_name}
                          </span>
                          {ap.task_id ? (
                            <span className="font-mono text-slate-400">Task #{ap.task_id}</span>
                          ) : null}
                        </div>
                        {ap.reason && (
                          <div className="text-amber-700 dark:text-amber-300 text-[11.5px] break-words">
                            拦截原因：{ap.reason}
                          </div>
                        )}
                      </div>
                      <span className="text-[10.5px] text-slate-400 shrink-0">
                        {ap.created_at ? formatDateTime(ap.created_at) : ""}
                      </span>
                    </div>

                    <pre className="p-2.5 rounded-lg bg-[#161513] text-[#F2EFE9] border border-[#2C2924] font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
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
      <Toaster position="bottom-right" theme={theme} richColors closeButton />
    </QueryClientProvider>
  );
}
