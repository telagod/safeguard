import { ReactNode, useState } from "react";
import {
  Bot,
  ChevronsLeft,
  ChevronsRight,
  Database,
  FileText,
  LayoutDashboard,
  LogOut,
  Menu,
  MessageSquare,
  Moon,
  RefreshCw,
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
  desc: string;
  icon: typeof MessageSquare;
}> = [
  { id: "command", label: "指挥中心", desc: "Bot 对话 · 调度 · 实时监控", icon: MessageSquare },
  { id: "dashboard", label: "数据大屏", desc: "态势 · 资产 · 算力分析", icon: LayoutDashboard },
  { id: "agents", label: "Agent 与进化", desc: "能力编排 · 脚本 · 自进化", icon: Bot },
  { id: "assets", label: "资产中心", desc: "8大专业分类 · 批量调度", icon: Database },
  { id: "reports", label: "人话简报区", desc: "是什么 · 能干嘛 · 怎么用", icon: FileText },
  { id: "settings", label: "系统设置", desc: "模型配置 · 必须配置 · 高级扩展", icon: Settings },
];

export function AppShell({
  page,
  onNavigate,
  theme,
  onToggleTheme,
  onRefresh,
  onLogout,
  unreadReports,
  pendingEvolution,
  pendingApprovals = 0,
  onOpenApprovals,
  runningTasks,
  sseOnline,
  fullBleed = false,
  children,
}: {
  page: PageId;
  onNavigate: (p: PageId) => void;
  theme: "dark" | "light";
  onToggleTheme: () => void;
  onRefresh: () => void;
  onLogout: () => void;
  unreadReports: number;
  pendingEvolution: number;
  pendingApprovals?: number;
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

  const renderNavContent = (compact: boolean) => (
    <div className="flex flex-col h-full">
      <div
        className={
          compact
            ? "py-3.5 border-b border-slate-200 dark:border-slate-800/80 flex flex-col items-center justify-center relative"
            : "px-4 py-4 border-b border-slate-200 dark:border-slate-800/80 flex items-center justify-between"
        }
      >
        <div className={`flex items-center ${compact ? "justify-center" : "gap-2.5 min-w-0"}`}>
          <div
            className="relative w-8 h-8 rounded-lg bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] flex items-center justify-center shrink-0 shadow-sm"
            title={sseOnline ? "Safeguard · 实时在线" : "Safeguard · 重连中"}
          >
            <ShieldCheck className="w-4 h-4" />
            {compact && (
              <span
                className={`absolute -bottom-0.5 -right-0.5 w-2.5 h-2.5 rounded-full ring-2 ring-[#FCFBF8] dark:ring-[#161513] ${
                  sseOnline ? "bg-emerald-500" : "bg-amber-400"
                }`}
              />
            )}
          </div>
          {!compact && (
            <div className="min-w-0">
              <div className="font-bold text-sm tracking-tight text-slate-900 dark:text-slate-100 truncate">
                Safeguard
              </div>
              <div className="text-[11px] text-slate-500 dark:text-slate-400 flex items-center gap-1">
                <span
                  className={`w-1.5 h-1.5 rounded-full ${
                    sseOnline ? "bg-emerald-500" : "bg-amber-400"
                  }`}
                />
                <span>{sseOnline ? "实时在线" : "重连中"}</span>
              </div>
            </div>
          )}
        </div>
        {!compact && (
          <button
            onClick={() => setMobileOpen(false)}
            className="lg:hidden p-1 rounded-lg text-slate-400 hover:text-slate-200"
          >
            <X className="w-4 h-4" />
          </button>
        )}
      </div>

      <nav className={`flex-1 overflow-y-auto ${compact ? "py-3 px-2 space-y-2" : "p-3 space-y-1"}`}>
        {NAV_ITEMS.map((item) => {
          const Icon = item.icon;
          const active = page === item.id;
          const badgeCount =
            item.id === "reports"
              ? unreadReports
              : item.id === "agents"
              ? pendingEvolution
              : item.id === "command"
              ? runningTasks
              : 0;
          const badgeCls =
            item.id === "reports"
              ? "bg-rose-500 text-white"
              : item.id === "agents"
              ? "bg-amber-500 text-slate-950"
              : "bg-emerald-500 text-slate-950";

          if (compact) {
            return (
              <button
                key={item.id}
                type="button"
                title={`${item.label} · ${item.desc}`}
                aria-label={item.label}
                onClick={() => {
                  onNavigate(item.id);
                  setMobileOpen(false);
                }}
                className={`relative w-10 h-10 mx-auto rounded-xl flex items-center justify-center transition-all ${
                  active
                    ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                    : "text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800/70"
                }`}
              >
                <Icon className="w-4 h-4" />
                {badgeCount > 0 && (
                  <span
                    className={`absolute -top-1 -right-1 min-w-[16px] h-4 px-1 rounded-full text-[9.5px] font-bold tabular-nums flex items-center justify-center ring-2 ring-[#FCFBF8] dark:ring-[#161513] ${badgeCls}`}
                  >
                    {badgeCount > 99 ? "99" : badgeCount}
                  </span>
                )}
              </button>
            );
          }

          return (
            <button
              key={item.id}
              onClick={() => {
                onNavigate(item.id);
                setMobileOpen(false);
              }}
              className={`w-full flex items-center gap-3 px-3 py-2.5 rounded-xl text-left transition-all ${
                active
                  ? "bg-[#1A1917] text-[#FAF8F4] border border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6] shadow-sm"
                  : "text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800/70 border border-transparent"
              }`}
            >
              <Icon className={`w-4 h-4 shrink-0 ${active ? "text-[#FAF8F4] dark:text-[#141311]" : ""}`} />
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium truncate">{item.label}</div>
                <div
                  className={`text-[11px] truncate ${
                    active
                      ? "text-[#CFC8BC] dark:text-[#57524A]"
                      : "text-slate-400 dark:text-slate-500"
                  }`}
                >
                  {item.desc}
                </div>
              </div>
              {badgeCount > 0 && (
                <span className={`px-1.5 py-0.5 rounded-full text-[10px] font-semibold tabular-nums ${badgeCls}`}>
                  {badgeCount}
                </span>
              )}
            </button>
          );
        })}
      </nav>

      <div className={`${compact ? "p-2 space-y-1.5" : "p-3 space-y-2"} border-t border-slate-200 dark:border-slate-800/80`}>
        {pendingApprovals > 0 && onOpenApprovals && (
          compact ? (
            <button
              type="button"
              onClick={onOpenApprovals}
              title={`有 ${pendingApprovals} 项高危动作等待人工审批`}
              aria-label="打开待审批高危动作"
              className="relative w-9 h-9 mx-auto rounded-lg border border-rose-500/50 bg-rose-500/15 text-rose-600 dark:text-rose-300 flex items-center justify-center animate-pulse"
            >
              <ShieldAlert className="w-4 h-4" />
              <span className="absolute -top-1 -right-1 min-w-[16px] h-4 px-1 rounded-full text-[9.5px] font-bold bg-rose-600 text-white flex items-center justify-center">
                {pendingApprovals}
              </span>
            </button>
          ) : (
            <button
              type="button"
              onClick={onOpenApprovals}
              className="w-full flex items-center justify-between gap-2 px-3 py-2 rounded-xl text-xs font-semibold bg-rose-500/15 text-rose-700 dark:text-rose-300 border border-rose-500/40 hover:bg-rose-500/25 transition-colors"
            >
              <span className="flex items-center gap-1.5">
                <ShieldAlert className="w-3.5 h-3.5 shrink-0" />
                <span>待审批高危动作</span>
              </span>
              <span className="px-1.5 py-0.5 rounded-full bg-rose-600 text-white text-[10px]">
                {pendingApprovals}
              </span>
            </button>
          )
        )}
        {compact ? (
          <div className="flex flex-col items-center gap-1.5">
            {fullBleed && (
              <button
                type="button"
                onClick={toggleCompactPref}
                className="hidden lg:inline-flex w-9 h-8 items-center justify-center rounded-lg border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] hover:bg-slate-100 dark:hover:bg-[#2C2925] text-slate-600 dark:text-slate-300 transition-colors"
                title="展开导航边栏"
                aria-label="展开导航边栏"
              >
                <ChevronsRight className="w-3.5 h-3.5" />
              </button>
            )}
            <button
              type="button"
              onClick={onToggleTheme}
              className="w-9 h-8 inline-flex items-center justify-center rounded-lg border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] hover:bg-slate-100 dark:hover:bg-[#2C2925] text-slate-700 dark:text-slate-200 transition-colors"
              title={theme === "dark" ? "切换为暖白" : "切换为炭黑"}
              aria-label="切换明暗主题"
            >
              {theme === "dark" ? <Sun className="w-3.5 h-3.5" /> : <Moon className="w-3.5 h-3.5" />}
            </button>
            <button
              type="button"
              onClick={onRefresh}
              className="w-9 h-8 inline-flex items-center justify-center rounded-lg border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] hover:bg-slate-100 dark:hover:bg-[#2C2925] text-slate-700 dark:text-slate-200 transition-colors"
              title="刷新当前视图数据"
              aria-label="刷新视图"
            >
              <RefreshCw className="w-3.5 h-3.5" />
            </button>
            <button
              type="button"
              onClick={onLogout}
              className="w-9 h-8 inline-flex items-center justify-center rounded-lg border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] hover:bg-rose-50 dark:hover:bg-rose-500/15 text-rose-500 dark:text-rose-400 transition-colors"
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
                className="hidden lg:flex w-full sg-btn-secondary text-xs py-1.5 justify-between px-2.5"
                title="收起为极简图标轨"
              >
                <span>收起为图标轨</span>
                <ChevronsLeft className="w-3.5 h-3.5" />
              </button>
            )}
            <div className="flex items-center gap-2">
              <button
                onClick={onToggleTheme}
                className="flex-1 sg-btn-secondary text-xs py-1.5"
                title="切换明暗主题"
              >
                {theme === "dark" ? <Sun className="w-3.5 h-3.5" /> : <Moon className="w-3.5 h-3.5" />}
                <span>{theme === "dark" ? "暖白" : "炭黑"}</span>
              </button>
              <button
                onClick={onRefresh}
                className="sg-btn-secondary px-2.5 py-1.5"
                title="刷新当前视图数据"
              >
                <RefreshCw className="w-3.5 h-3.5" />
              </button>
              <button
                onClick={onLogout}
                className="sg-btn-secondary px-2.5 py-1.5 text-rose-500 dark:text-rose-400"
                title="退出登录"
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
          ? "h-screen supports-[height:100dvh]:h-dvh overflow-hidden flex bg-[#F6F3EC] dark:bg-[#11100F] text-slate-900 dark:text-slate-100"
          : "min-h-screen flex bg-[#F6F3EC] dark:bg-[#11100F] text-slate-900 dark:text-slate-100"
      }
    >
      {/* Desktop Fixed Rail (60px compact icon rail in fullBleed, 224px otherwise) */}
      <aside
        className={`hidden lg:flex shrink-0 flex-col border-r border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#161513] sticky top-0 h-screen transition-[width] duration-150 ${
          isCompactDesktop ? "w-[60px]" : "w-56"
        }`}
      >
        {renderNavContent(isCompactDesktop)}
      </aside>

      {/* Mobile Drawer */}
      {mobileOpen && (
        <div className="fixed inset-0 z-50 flex lg:hidden">
          <div
            className="fixed inset-0 bg-[#11100F]/60 backdrop-blur-sm"
            onClick={() => setMobileOpen(false)}
          />
          <aside className="relative z-10 w-64 max-w-[80vw] bg-[#FCFBF8] dark:bg-[#161513] border-r border-slate-200 dark:border-slate-800 h-full">
            {renderNavContent(false)}
          </aside>
        </div>
      )}

      {/* Main Content Area */}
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
          } sticky top-0 z-30 h-12 px-4 sm:px-5 border-b border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#11100F] flex items-center justify-between gap-3 shrink-0`}
        >
          <div className="flex items-center gap-3 min-w-0">
            <button
              onClick={() => setMobileOpen(true)}
              className="lg:hidden p-1.5 rounded-lg border border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300"
              aria-label="打开菜单"
            >
              <Menu className="w-4 h-4" />
            </button>
            <div className="min-w-0">
              <h2 className="text-sm sm:text-base font-semibold truncate">
                {activeNav.label}
              </h2>
            </div>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {pendingApprovals > 0 && onOpenApprovals && (
              <button
                onClick={onOpenApprovals}
                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-semibold bg-rose-500/15 text-rose-700 dark:text-rose-300 border border-rose-500/40 hover:bg-rose-500/25 transition-colors"
              >
                <ShieldAlert className="w-3.5 h-3.5" />
                <span>{pendingApprovals} 项待审批</span>
              </button>
            )}
            {pendingEvolution > 0 && (
              <button
                onClick={() => onNavigate("agents")}
                className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium bg-amber-500/15 text-amber-700 dark:text-amber-300 border border-amber-500/30 hover:bg-amber-500/25 transition-colors"
              >
                <Sparkles className="w-3.5 h-3.5" />
                <span>{pendingEvolution} 条进化待采纳</span>
              </button>
            )}
            {unreadReports > 0 && (
              <button
                onClick={() => onNavigate("reports")}
                className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium bg-rose-500/15 text-rose-700 dark:text-rose-300 border border-rose-500/30 hover:bg-rose-500/25 transition-colors"
              >
                <FileText className="w-3.5 h-3.5" />
                <span>{unreadReports} 份新简报</span>
              </button>
            )}
            <button
              onClick={onToggleTheme}
              className="lg:hidden p-1.5 rounded-lg border border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300"
              aria-label="切换主题"
            >
              {theme === "dark" ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>
          </div>
        </header>

        <main
          className={
            fullBleed
              ? "flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden"
              : "flex-1 min-w-0 p-4 sm:p-6 max-w-[1600px] w-full mx-auto"
          }
        >
          {children}
        </main>
      </div>
    </div>
  );
}
