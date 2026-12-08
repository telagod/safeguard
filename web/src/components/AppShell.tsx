import { ReactNode, useState } from "react";
import {
  Bot,
  ChevronsLeft,
  ChevronsRight,
  Database,
  FileText,
  Flame,
  LayoutDashboard,
  LogOut,
  Menu,
  MessageSquare,
  Moon,
  RefreshCw,
  Search,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Sun,
  X,
} from "lucide-react";
import { PageId } from "../types";

const NAV_COMPACT_KEY = "safeguard_nav_compact";

const NAV_ITEMS: Array<{
  id: PageId;
  label: string;
  section: "ops" | "config";
  icon: typeof MessageSquare;
}> = [
  { id: "command", label: "指挥中心", section: "ops", icon: MessageSquare },
  { id: "dashboard", label: "态势总览", section: "ops", icon: LayoutDashboard },
  { id: "assets", label: "资产测绘", section: "ops", icon: Database },
  { id: "reports", label: "战果与漏洞", section: "ops", icon: FileText },
  { id: "agents", label: "Agent 编排", section: "config", icon: Bot },
  { id: "settings", label: "平台设置", section: "config", icon: Settings },
];

export function AppShell({
  page,
  onNavigate,
  onJumpHighPriorityAssets,
  onOpenCommandPalette,
  theme,
  onToggleTheme,
  onRefresh,
  onLogout,
  unreadReports,
  pendingEvolution,
  pendingApprovals = 0,
  highPriorityCount = 0,
  onOpenApprovals,
  runningTasks,
  sseOnline,
  fullBleed = false,
  children,
}: {
  page: PageId;
  onNavigate: (p: PageId) => void;
  onJumpHighPriorityAssets?: () => void;
  onOpenCommandPalette?: () => void;
  theme: "dark" | "light";
  onToggleTheme: () => void;
  onRefresh: () => void;
  onLogout: () => void;
  unreadReports: number;
  pendingEvolution: number;
  pendingApprovals?: number;
  highPriorityCount?: number;
  onOpenApprovals?: () => void;
  runningTasks: number;
  sseOnline: boolean;
  fullBleed?: boolean;
  children: ReactNode;
}) {
  const [mobileOpen, setMobileOpen] = useState(false);
  const [compactPref, setCompactPref] = useState<boolean>(() => {
    try {
      const saved = localStorage.getItem(NAV_COMPACT_KEY);
      if (saved === "0") return false;
      return true;
    } catch {
      return true;
    }
  });

  const isCompactDesktop = fullBleed && compactPref;

  const toggleCompactPref = () => {
    setCompactPref((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(NAV_COMPACT_KEY, next ? "1" : "0");
      } catch {
        // ignore
      }
      return next;
    });
  };

  const opsItems = NAV_ITEMS.filter((i) => i.section === "ops");
  const cfgItems = NAV_ITEMS.filter((i) => i.section === "config");

  const getBadge = (id: PageId): { count: number; cls: string } => {
    if (id === "reports" && unreadReports > 0) {
      return { count: unreadReports, cls: "bg-rose-600 text-white" };
    }
    if (id === "assets" && highPriorityCount > 0) {
      return {
        count: highPriorityCount,
        cls: "bg-orange-500/15 text-orange-700 dark:text-orange-300 border border-orange-500/30",
      };
    }
    if (id === "agents" && pendingEvolution > 0) {
      return {
        count: pendingEvolution,
        cls: "bg-amber-500/15 text-amber-700 dark:text-amber-300 border border-amber-500/30",
      };
    }
    if (id === "command" && runningTasks > 0) {
      return {
        count: runningTasks,
        cls: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30",
      };
    }
    return { count: 0, cls: "" };
  };

  const renderNavItem = (item: (typeof NAV_ITEMS)[number], compact: boolean) => {
    const Icon = item.icon;
    const active = page === item.id;
    const badge = getBadge(item.id);

    if (compact) {
      return (
        <button
          key={item.id}
          type="button"
          title={item.label}
          aria-label={item.label}
          onClick={() => {
            onNavigate(item.id);
            setMobileOpen(false);
          }}
          className={`relative w-9 h-9 mx-auto rounded-lg flex items-center justify-center transition-colors ${
            active
              ? "bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F]"
              : "text-slate-500 dark:text-slate-400 hover:bg-[var(--bg-subtle)] hover:text-slate-900 dark:hover:text-slate-100"
          }`}
        >
          <Icon className="w-[17px] h-[17px]" />
          {badge.count > 0 && (
            <span
              className={`absolute -top-1 -right-1 min-w-[15px] h-[15px] px-1 rounded-full text-[9px] font-bold tabular-nums flex items-center justify-center ring-2 ring-[var(--bg-surface)] ${
                item.id === "reports"
                  ? "bg-rose-600 text-white"
                  : item.id === "assets"
                  ? "bg-orange-500 text-white"
                  : item.id === "command"
                  ? "bg-emerald-500 text-slate-950"
                  : "bg-amber-500 text-slate-950"
              }`}
            >
              {badge.count > 99 ? "99" : badge.count}
            </span>
          )}
        </button>
      );
    }

    return (
      <button
        key={item.id}
        type="button"
        onClick={() => {
          onNavigate(item.id);
          setMobileOpen(false);
        }}
        className={`group relative w-full flex items-center gap-2.5 px-2.5 h-9 rounded-lg text-left transition-colors ${
          active
            ? "bg-[var(--bg-subtle)] text-slate-900 dark:text-[#F3F1EC] font-semibold"
            : "text-slate-600 dark:text-slate-400 hover:bg-[var(--bg-subtle)]/70 hover:text-slate-900 dark:hover:text-slate-100 font-medium"
        }`}
      >
        {active && (
          <span className="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-r-full bg-[#141413] dark:bg-[#F3F1EC]" />
        )}
        <Icon
          className={`w-4 h-4 shrink-0 ${
            active
              ? "text-slate-900 dark:text-[#F3F1EC]"
              : "text-slate-400 group-hover:text-slate-700 dark:group-hover:text-slate-200"
          }`}
        />
        <span className="text-[13px] truncate flex-1">{item.label}</span>
        {badge.count > 0 && (
          <span
            className={`px-1.5 py-0.5 rounded-md text-[10px] font-mono font-semibold tabular-nums leading-none ${badge.cls}`}
          >
            {badge.count > 999 ? "999+" : badge.count}
          </span>
        )}
      </button>
    );
  };

  const renderNavContent = (compact: boolean) => (
    <div className="flex flex-col h-full">
      {/* Brand Header */}
      <div
        className={
          compact
            ? "h-12 border-b border-[var(--border-hairline)] flex items-center justify-center"
            : "h-12 px-3.5 border-b border-[var(--border-hairline)] flex items-center justify-between"
        }
      >
        <button
          type="button"
          onClick={() => onNavigate("dashboard")}
          className={`flex items-center ${compact ? "justify-center" : "gap-2.5 min-w-0"}`}
          title={sseOnline ? "Safeguard · 实时流在线" : "Safeguard · 正在重连"}
        >
          <div className="relative w-7 h-7 rounded-lg bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F] flex items-center justify-center shrink-0">
            <ShieldCheck className="w-4 h-4" />
            <span
              className={`absolute -bottom-0.5 -right-0.5 w-2 h-2 rounded-full ring-2 ring-[var(--bg-surface)] ${
                sseOnline ? "bg-emerald-500" : "bg-amber-400 animate-pulse"
              }`}
            />
          </div>
          {!compact && (
            <div className="min-w-0 text-left">
              <div className="font-semibold text-[13.5px] tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC] leading-none">
                Safeguard
              </div>
              <div className="text-[10.5px] font-mono text-slate-400 mt-0.5 leading-none">
                {sseOnline ? "LIVE · SECOPS" : "RECONNECTING"}
              </div>
            </div>
          )}
        </button>

        {!compact && (
          <button
            type="button"
            onClick={() => setMobileOpen(false)}
            className="lg:hidden p-1 rounded-md text-slate-400 hover:text-slate-900 dark:hover:text-slate-100"
          >
            <X className="w-4 h-4" />
          </button>
        )}
      </div>

      {/* Quick Command Search Trigger */}
      {onOpenCommandPalette && (
        <div className={compact ? "px-2 pt-2.5" : "px-3 pt-3"}>
          {compact ? (
            <button
              type="button"
              onClick={onOpenCommandPalette}
              title="快速搜索与跳转 (⌘K)"
              aria-label="打开命令面板"
              className="w-9 h-8 mx-auto rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/60 hover:bg-[var(--bg-subtle)] text-slate-500 dark:text-slate-400 flex items-center justify-center transition-colors"
            >
              <Search className="w-3.5 h-3.5" />
            </button>
          ) : (
            <button
              type="button"
              onClick={onOpenCommandPalette}
              className="w-full h-8 px-2.5 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/60 hover:bg-[var(--bg-subtle)] text-slate-500 dark:text-slate-400 flex items-center justify-between gap-2 text-xs transition-colors"
            >
              <span className="inline-flex items-center gap-1.5 truncate">
                <Search className="w-3.5 h-3.5 shrink-0" />
                <span className="truncate">快速检索与跳转</span>
              </span>
              <kbd className="sg-kbd shrink-0">⌘K</kbd>
            </button>
          )}
        </div>
      )}

      {/* Navigation Sections */}
      <nav className={`flex-1 overflow-y-auto ${compact ? "py-3 px-2 space-y-1.5" : "px-3 py-3 space-y-4"}`}>
        <div className={compact ? "space-y-1.5" : "space-y-0.5"}>
          {!compact && <div className="px-2.5 pb-1 sg-kicker">作战视图</div>}
          {opsItems.map((it) => renderNavItem(it, compact))}
        </div>

        <div className={compact ? "pt-2 border-t border-[var(--border-hairline)] space-y-1.5" : "space-y-0.5"}>
          {!compact && <div className="px-2.5 pb-1 sg-kicker">编排与平台</div>}
          {cfgItems.map((it) => renderNavItem(it, compact))}
        </div>
      </nav>

      {/* Footer Controls */}
      <div className={`${compact ? "p-2 space-y-1.5" : "p-3 space-y-2"} border-t border-[var(--border-hairline)]`}>
        {pendingApprovals > 0 && onOpenApprovals && (
          compact ? (
            <button
              type="button"
              onClick={onOpenApprovals}
              title={`有 ${pendingApprovals} 项高危动作等待审批`}
              aria-label="打开高危动作审批"
              className="relative w-9 h-9 mx-auto rounded-lg border border-rose-500/45 bg-rose-500/12 text-rose-600 dark:text-rose-300 flex items-center justify-center animate-pulse"
            >
              <ShieldAlert className="w-4 h-4" />
              <span className="absolute -top-1 -right-1 min-w-[15px] h-[15px] px-1 rounded-full text-[9px] font-bold bg-rose-600 text-white flex items-center justify-center">
                {pendingApprovals}
              </span>
            </button>
          ) : (
            <button
              type="button"
              onClick={onOpenApprovals}
              className="w-full flex items-center justify-between gap-2 px-2.5 py-2 rounded-lg text-xs font-semibold bg-rose-500/12 text-rose-700 dark:text-rose-300 border border-rose-500/35 hover:bg-rose-500/20 transition-colors"
            >
              <span className="flex items-center gap-1.5">
                <ShieldAlert className="w-3.5 h-3.5 shrink-0" />
                <span>高危动作待审批</span>
              </span>
              <span className="px-1.5 py-0.5 rounded bg-rose-600 text-white text-[10px] font-mono">
                {pendingApprovals}
              </span>
            </button>
          )
        )}

        {compact ? (
          <div className="flex flex-col items-center gap-1">
            {fullBleed && (
              <button
                type="button"
                onClick={toggleCompactPref}
                className="hidden lg:inline-flex w-9 h-8 items-center justify-center rounded-lg hover:bg-[var(--bg-subtle)] text-slate-500 dark:text-slate-400 transition-colors"
                title="展开侧栏"
                aria-label="展开侧栏"
              >
                <ChevronsRight className="w-4 h-4" />
              </button>
            )}
            <button
              type="button"
              onClick={onToggleTheme}
              className="w-9 h-8 inline-flex items-center justify-center rounded-lg hover:bg-[var(--bg-subtle)] text-slate-500 dark:text-slate-400 transition-colors"
              title={theme === "dark" ? "切换暖白浅色" : "切换炭黑暗色"}
              aria-label="切换主题"
            >
              {theme === "dark" ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>
            <button
              type="button"
              onClick={onRefresh}
              className="w-9 h-8 inline-flex items-center justify-center rounded-lg hover:bg-[var(--bg-subtle)] text-slate-500 dark:text-slate-400 transition-colors"
              title="刷新数据"
              aria-label="刷新数据"
            >
              <RefreshCw className="w-3.5 h-3.5" />
            </button>
            <button
              type="button"
              onClick={onLogout}
              className="w-9 h-8 inline-flex items-center justify-center rounded-lg hover:bg-rose-500/10 text-slate-400 hover:text-rose-500 transition-colors"
              title="退出登录"
              aria-label="退出登录"
            >
              <LogOut className="w-3.5 h-3.5" />
            </button>
          </div>
        ) : (
          <div className="space-y-1.5">
            {fullBleed && (
              <button
                type="button"
                onClick={toggleCompactPref}
                className="hidden lg:flex w-full sg-btn-ghost text-xs py-1 justify-between px-2"
                title="收起为图标轨"
              >
                <span>收起导航</span>
                <ChevronsLeft className="w-3.5 h-3.5" />
              </button>
            )}
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={onToggleTheme}
                className="flex-1 sg-btn-ghost text-xs py-1.5 justify-start px-2"
                title="切换明暗主题"
              >
                {theme === "dark" ? (
                  <Sun className="w-3.5 h-3.5" />
                ) : (
                  <Moon className="w-3.5 h-3.5" />
                )}
                <span>{theme === "dark" ? "浅色" : "暗色"}</span>
              </button>
              <button
                type="button"
                onClick={onRefresh}
                className="sg-btn-ghost p-1.5"
                title="刷新当前数据"
                aria-label="刷新"
              >
                <RefreshCw className="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onClick={onLogout}
                className="sg-btn-ghost p-1.5 hover:text-rose-500"
                title="退出登录"
                aria-label="退出登录"
              >
                <LogOut className="w-3.5 h-3.5" />
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );

  const activeNav = NAV_ITEMS.find((n) => n.id === page) ?? NAV_ITEMS[0];

  return (
    <div
      className={
        fullBleed
          ? "h-screen supports-[height:100dvh]:h-dvh overflow-hidden flex bg-[var(--bg-canvas)] text-[var(--ink-primary)]"
          : "min-h-screen flex bg-[var(--bg-canvas)] text-[var(--ink-primary)]"
      }
    >
      {/* Desktop Rail */}
      <aside
        className={`hidden lg:flex shrink-0 flex-col border-r border-[var(--border-hairline)] bg-[var(--bg-surface)] sticky top-0 h-screen transition-[width] duration-150 ${
          isCompactDesktop ? "w-[56px]" : "w-[216px]"
        }`}
      >
        {renderNavContent(isCompactDesktop)}
      </aside>

      {/* Mobile Drawer */}
      {mobileOpen && (
        <div className="fixed inset-0 z-50 flex lg:hidden">
          <div
            className="fixed inset-0 bg-black/55 backdrop-blur-[2px]"
            onClick={() => setMobileOpen(false)}
          />
          <aside className="relative z-10 w-60 max-w-[82vw] bg-[var(--bg-surface)] border-r border-[var(--border-hairline)] h-full">
            {renderNavContent(false)}
          </aside>
        </div>
      )}

      {/* Main Content */}
      <div
        className={
          fullBleed
            ? "flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden"
            : "flex-1 min-w-0 flex flex-col"
        }
      >
        <header
          className={`${
            fullBleed ? "lg:hidden" : ""
          } sticky top-0 z-30 h-12 px-4 sm:px-6 border-b border-[var(--border-hairline)] bg-[var(--bg-surface)]/95 backdrop-blur-sm flex items-center justify-between gap-3 shrink-0`}
        >
          <div className="flex items-center gap-2.5 min-w-0">
            <button
              type="button"
              onClick={() => setMobileOpen(true)}
              className="lg:hidden p-1.5 rounded-lg border border-[var(--border-hairline)] text-slate-600 dark:text-slate-300"
              aria-label="打开菜单"
            >
              <Menu className="w-4 h-4" />
            </button>
            <span className="text-[13.5px] font-semibold tracking-[-0.01em] text-slate-900 dark:text-[#F3F1EC] truncate">
              {activeNav.label}
            </span>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {pendingApprovals > 0 && onOpenApprovals && (
              <button
                type="button"
                onClick={onOpenApprovals}
                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-semibold bg-rose-500/12 text-rose-700 dark:text-rose-300 border border-rose-500/35 hover:bg-rose-500/20 transition-colors"
              >
                <ShieldAlert className="w-3.5 h-3.5" />
                <span>{pendingApprovals} 待审批</span>
              </button>
            )}

            {highPriorityCount > 0 && page !== "assets" && onJumpHighPriorityAssets && (
              <button
                type="button"
                onClick={onJumpHighPriorityAssets}
                className="hidden md:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-medium bg-orange-500/10 text-orange-700 dark:text-orange-300 border border-orange-500/25 hover:bg-orange-500/18 transition-colors tabular-nums"
              >
                <Flame className="w-3.5 h-3.5" />
                <span>{highPriorityCount} 高优待打</span>
              </button>
            )}

            {unreadReports > 0 && page !== "reports" && (
              <button
                type="button"
                onClick={() => onNavigate("reports")}
                className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-medium bg-rose-500/10 text-rose-700 dark:text-rose-300 border border-rose-500/25 hover:bg-rose-500/18 transition-colors tabular-nums"
              >
                <FileText className="w-3.5 h-3.5" />
                <span>{unreadReports} 未读战果</span>
              </button>
            )}

            {pendingEvolution > 0 && page !== "agents" && (
              <button
                type="button"
                onClick={() => onNavigate("agents")}
                className="hidden xl:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-medium bg-amber-500/10 text-amber-700 dark:text-amber-300 border border-amber-500/25 hover:bg-amber-500/18 transition-colors tabular-nums"
              >
                <Sparkles className="w-3.5 h-3.5" />
                <span>{pendingEvolution} 进化待审</span>
              </button>
            )}

            {onOpenCommandPalette && (
              <button
                type="button"
                onClick={onOpenCommandPalette}
                className="lg:hidden p-1.5 rounded-lg border border-[var(--border-hairline)] text-slate-500"
                aria-label="命令面板"
              >
                <Search className="w-4 h-4" />
              </button>
            )}
          </div>
        </header>

        <main
          className={
            fullBleed
              ? "flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden"
              : "flex-1 min-w-0 px-4 py-5 sm:px-6 sm:py-6 max-w-[1520px] w-full mx-auto"
          }
        >
          {children}
        </main>
      </div>
    </div>
  );
}
