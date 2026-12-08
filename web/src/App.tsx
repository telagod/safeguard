import { Suspense, lazy, useCallback, useEffect, useRef, useState } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { Toaster, toast } from "sonner";
import { AppShell } from "./components/AppShell";
import { AuthGate } from "./components/AuthGate";
import { api, getToken, setToken, setUnauthorizedHandler, subscribeEvents } from "./lib/api";
import { qk, queryClient } from "./lib/queryClient";
import { CommandCenterPage } from "./pages/CommandCenterPage";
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
      setAuthed(false);
      setSummary(null);
      setSseOnline(false);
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
      const st = await api.get<{ initialized: boolean }>("/auth/status");
      setInitialized(Boolean(st.initialized));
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

  const loadSummary = useCallback(
    async (forceFull = false) => {
      if (!authed) return;
      const wantFull = forceFull || pageRef.current === "dashboard";
      const path = wantFull ? "/dashboard/summary" : "/dashboard/summary?slim=1";
      try {
        const data = await api.get<DashboardSummary>(path);
        setSummary(data);
        setSseOnline(true);
      } catch {
        setSseOnline(false);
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
  }, [loadSummary]);

  useEffect(() => {
    if (!authed) return;
    void loadSummary();
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      void loadSummary();
    }, 25000);
    return () => window.clearInterval(timer);
  }, [authed, loadSummary]);

  // Real-time SSE events subscription (debounced summary/global refresh)
  useEffect(() => {
    if (!authed) {
      setSseOnline(false);
      return;
    }
    setSseOnline(true);
    const unsub = subscribeEvents((ev) => {
      const t = String(ev.type || "");
      if (t === "activity" || t === "intent_update") {
        return;
      }
      if (t === "report_generated") {
        notify("info", `新的人话简报已生成：${String(ev.title || "")}`);
      } else if (t === "evolution_proposed") {
        notify("info", `系统新增一条自进化改进建议：${String(ev.title || "")}`);
      }
      if (
        t === "report_generated" ||
        t === "evolution_proposed" ||
        t === "task_status" ||
        t === "finding_created" ||
        t === "finding_added" ||
        t === "assets_updated"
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
  }, [authed, notify, triggerRefresh]);

  const handleLogout = useCallback(() => {
    setToken(null);
    queryClient.clear();
    setAuthed(false);
    setSummary(null);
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
          onSuccess={() => {
            setInitialized(true);
            setAuthed(true);
            notify("success", "登录成功，欢迎进入 Safeguard 指挥台");
            triggerRefresh();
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
        </AppShell>
      )}
      <Toaster position="bottom-right" theme={theme} richColors closeButton />
    </QueryClientProvider>
  );
}
