import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { ShieldAlert } from "lucide-react";
import { Toaster, toast } from "sonner";
import { AppShell } from "./components/AppShell";
import { AuthGate } from "./components/AuthGate";
import { Modal } from "./components/Modal";
import { CommandPalette } from "./components/ui/CommandPalette";
import { SkeletonList } from "./components/ui/Skeleton";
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
import { CommandCenterPage } from "./pages/CommandCenterPage";
import type { AgentsTab } from "./pages/AgentsPage";
import { useCommandStore } from "./stores/commandStore";
import { Conversation, DashboardSummary, PageId } from "./types";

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
const HIGH_PRIORITY_CAT_SET = new Set<string>(HIGH_PRIORITY_CATEGORIES);

function parseHashPage(): PageId {
  const h = (window.location.hash || "").replace(/^#/, "").trim();
  if (h === "models") return "settings";
  if (h === "" || h === "home" || h === "command") return "command";
  if (
    h === "dashboard" ||
    h === "agents" ||
    h === "assets" ||
    h === "reports" ||
    h === "settings"
  ) {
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

  const [agentsTab, setAgentsTab] = useState<AgentsTab>("roster");
  const [assetInitialCategory, setAssetInitialCategory] = useState<string | null>(null);
  const [assetInitialHighPriority, setAssetInitialHighPriority] = useState<boolean>(false);
  const [focusTaskId, setFocusTaskId] = useState<number | null>(null);
  const [focusConvId, setFocusConvId] = useState<number | null>(null);

  const [summary, setSummary] = useState<DashboardSummary | null>(null);
  const [refreshSignal, setRefreshSignal] = useState(0);
  const [sseOnline, setSseOnline] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);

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

  // Global ⌘K / Ctrl+K shortcut
  useEffect(() => {
    if (!authed) return;
    const onKey = (e: globalThis.KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((prev) => !prev);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [authed]);

  // Register global 401 handler
  useEffect(() => {
    setUnauthorizedHandler(() => {
      queryClient.clear();
      useCommandStore.getState().reset();
      setAuthed(false);
      setSummary(null);
      setPendingApprovals([]);
      setApprovalModalOpen(false);
      setPaletteOpen(false);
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
      const st = await api.get<{ initialized: boolean; init_token_required?: boolean }>(
        "/auth/status"
      );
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
        // SSE status tracked independently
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

  const jumpHighPriorityAssets = useCallback(() => {
    setAssetInitialCategory(null);
    setAssetInitialHighPriority(true);
    navigate("assets");
  }, [navigate]);

  const handleStartFindingConversation = useCallback(
    async (
      findingIds: number[],
      opts?: { title?: string; agentKey?: string }
    ) => {
      const cleanIds = Array.from(new Set(findingIds.filter((n) => n > 0)));
      if (cleanIds.length === 0) return;
      try {
        const created = await api.post<Conversation>("/conversations", {
          title: opts?.title || "",
          agent_key: opts?.agentKey || "dispatcher",
          finding_ids: cleanIds,
        });
        queryClient.setQueryData<Conversation[]>(qk.globalConversations, (old = []) => [
          created,
          ...old.filter((c) => c.id !== created.id),
        ]);
        useCommandStore.getState().selectGlobalConv(created);
        setFocusConvId(created.id);
        navigate("command");
        notify("success", `已开启战果专项对话「${created.title}」`);
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "开启战果对话失败");
      }
    },
    [navigate, notify]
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

  // Real-time SSE events subscription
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

  const highPriorityUnprocessedCount = useMemo(() => {
    const tax = summary?.assets?.taxonomy ?? [];
    return tax
      .filter((c) => HIGH_PRIORITY_CAT_SET.has(c.category))
      .reduce((acc, c) => acc + (c.unprocessed || 0), 0);
  }, [summary]);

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
    setPaletteOpen(false);
    setSseOnline(false);
    notify("info", "已安全退出登录");
  }, [notify]);

  if (!authReady) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--bg-canvas)] text-slate-400 text-xs font-mono">
        INITIALIZING SAFEGUARD CONSOLE...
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
            notify("success", "登录成功");
          }}
        />
      ) : (
        <AppShell
          page={page}
          onNavigate={navigate}
          onJumpHighPriorityAssets={jumpHighPriorityAssets}
          onOpenCommandPalette={() => setPaletteOpen(true)}
          theme={theme}
          onToggleTheme={() => setTheme((t) => (t === "dark" ? "light" : "dark"))}
          onRefresh={triggerRefresh}
          onLogout={handleLogout}
          unreadReports={summary?.reports?.unread ?? 0}
          pendingEvolution={summary?.evolution?.pending_count ?? 0}
          pendingApprovals={pendingApprovals.length}
          highPriorityCount={highPriorityUnprocessedCount}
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
              initialConvId={focusConvId}
              onClearInitialConv={() => setFocusConvId(null)}
              onRefresh={triggerRefresh}
              onNavigate={navigate}
              onJumpHighPriorityAssets={jumpHighPriorityAssets}
              onOpenAgentBuilder={() => {
                setAgentsTab("builder");
                navigate("agents");
              }}
              notify={notify}
            />
          )}

          <Suspense
            fallback={
              <div className="sg-card p-6 max-w-4xl mx-auto">
                <SkeletonList rows={5} />
              </div>
            }
          >
            {page === "dashboard" && (
              <DashboardPage
                summary={summary}
                refreshSignal={refreshSignal}
                onRefresh={triggerRefresh}
                onNavigate={navigate}
                onJumpCategory={(cat) => {
                  setAssetInitialHighPriority(false);
                  setAssetInitialCategory(cat);
                  navigate("assets");
                }}
                onJumpHighPriorityAssets={jumpHighPriorityAssets}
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
                initialHighPriority={assetInitialHighPriority}
                onClearInitialCategory={() => setAssetInitialCategory(null)}
                onClearInitialHighPriority={() => setAssetInitialHighPriority(false)}
                onNavigate={navigate}
                onJumpTask={(tid) => {
                  setFocusTaskId(tid);
                  navigate("command");
                }}
                onRefreshGlobal={triggerRefresh}
                notify={notify}
              />
            )}

            {page === "reports" && (
              <ReportsPage
                agents={summary?.agents ?? []}
                onRefreshGlobal={triggerRefresh}
                onJumpTask={(tid) => {
                  setFocusTaskId(tid);
                  navigate("command");
                }}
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
            onNavigate={navigate}
            onJumpHighPriorityAssets={jumpHighPriorityAssets}
            onJumpTask={(tid) => {
              setFocusTaskId(tid);
              navigate("command");
            }}
            onOpenApprovals={() => {
              void loadPendingApprovals();
              setApprovalModalOpen(true);
            }}
            onToggleTheme={() => setTheme((t) => (t === "dark" ? "light" : "dark"))}
          />

          <Modal
            open={approvalModalOpen}
            onClose={() => setApprovalModalOpen(false)}
            title={`高危动作人工审批 (${pendingApprovals.length})`}
            subtitle="请审查完整工具调用参数后决策；超时未处理将自动拒绝。"
          >
            <div className="space-y-3 max-h-[68vh] overflow-y-auto pr-1">
              {pendingApprovals.length === 0 ? (
                <div className="py-8 text-center text-xs text-slate-400">
                  当前无待审批高危动作
                </div>
              ) : (
                pendingApprovals.map((ap) => (
                  <div
                    key={ap.id}
                    className="p-3.5 rounded-xl border border-rose-500/30 bg-[var(--bg-subtle)] space-y-2.5"
                  >
                    <div className="flex items-start justify-between gap-2 text-xs">
                      <div className="space-y-0.5 min-w-0">
                        <div className="font-semibold text-slate-900 dark:text-[#F3F1EC] flex items-center gap-1.5 flex-wrap">
                          <ShieldAlert className="w-3.5 h-3.5 text-rose-500 shrink-0" />
                          <span className="font-mono">#{ap.id}</span>
                          <span>{ap.agent_name}</span>
                          <span className="px-1.5 py-0.5 rounded bg-[var(--bg-surface)] border border-[var(--border-hairline)] font-mono text-[11px]">
                            {ap.tool_name}
                          </span>
                          {ap.task_id ? (
                            <span className="font-mono text-slate-400">Task #{ap.task_id}</span>
                          ) : null}
                        </div>
                        {ap.reason && (
                          <div className="text-amber-700 dark:text-amber-300 text-[11.5px] break-words">
                            拦截依据：{ap.reason}
                          </div>
                        )}
                      </div>
                      <span className="text-[10.5px] font-mono text-slate-400 shrink-0">
                        {ap.created_at ? formatDateTime(ap.created_at) : ""}
                      </span>
                    </div>

                    <pre className="p-2.5 rounded-lg bg-[#141413] text-[#F2EFE9] border border-white/10 font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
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
