import { ReactNode, useState } from "react";
import {
  Bot,
  Database,
  FileText,
  LayoutDashboard,
  LogOut,
  Menu,
  MessageSquare,
  Moon,
  RefreshCw,
  Settings,
  ShieldCheck,
  Sparkles,
  Sun,
  X,
} from "lucide-react";
import { PageId } from "../types";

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
  runningTasks: number;
  sseOnline: boolean;
  fullBleed?: boolean;
  children: ReactNode;
}) {
  const [mobileOpen, setMobileOpen] = useState(false);

  const navContent = (
    <div className="flex flex-col h-full">
      <div className="px-4 py-4 border-b border-slate-200 dark:border-slate-800/80 flex items-center justify-between">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="w-8 h-8 rounded-lg bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] flex items-center justify-center shrink-0 shadow-sm">
            <ShieldCheck className="w-4 h-4" />
          </div>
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
        </div>
        <button
          onClick={() => setMobileOpen(false)}
          className="lg:hidden p-1 rounded-lg text-slate-400 hover:text-slate-200"
        >
          <X className="w-4 h-4" />
        </button>
      </div>

      <nav className="flex-1 p-3 space-y-1 overflow-y-auto">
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
                <span
                  className={`px-1.5 py-0.5 rounded-full text-[10px] font-semibold tabular-nums ${
                    item.id === "reports"
                      ? "bg-rose-500 text-white"
                      : item.id === "agents"
                      ? "bg-amber-500 text-slate-950"
                      : "bg-emerald-500 text-slate-950"
                  }`}
                >
                  {badgeCount}
                </span>
              )}
            </button>
          );
        })}
      </nav>

      <div className="p-3 border-t border-slate-200 dark:border-slate-800/80 space-y-2">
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
      {/* Desktop Fixed Rail */}
      <aside className="hidden lg:flex w-56 shrink-0 flex-col border-r border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#161513] sticky top-0 h-screen">
        {navContent}
      </aside>

      {/* Mobile Drawer */}
      {mobileOpen && (
        <div className="fixed inset-0 z-50 flex lg:hidden">
          <div
            className="fixed inset-0 bg-[#11100F]/60 backdrop-blur-sm"
            onClick={() => setMobileOpen(false)}
          />
          <aside className="relative z-10 w-64 max-w-[80vw] bg-[#FCFBF8] dark:bg-[#161513] border-r border-slate-200 dark:border-slate-800 h-full">
            {navContent}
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
        <header className="sticky top-0 z-30 h-12 px-4 sm:px-5 border-b border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#11100F] flex items-center justify-between gap-3 shrink-0">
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
