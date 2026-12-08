import { useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  Bot,
  Crosshair,
  Database,
  FileText,
  Flame,
  LayoutDashboard,
  MessageSquare,
  Moon,
  Search,
  Settings,
  ShieldAlert,
  Sun,
} from "lucide-react";
import {
  fetchHighPriorityAssets,
  formatAssetTarget,
  PRIORITY_BADGE,
  ScoredAsset,
} from "../../lib/priority";
import { DashboardSummary, PageId } from "../../types";

interface CommandItem {
  id: string;
  group: string;
  label: string;
  sublabel?: string;
  badge?: string;
  badgeCls?: string;
  icon: typeof Search;
  action: () => void;
}

export function CommandPalette({
  open,
  onClose,
  summary,
  theme,
  pendingApprovals,
  onNavigate,
  onJumpHighPriorityAssets,
  onJumpTask,
  onOpenApprovals,
  onToggleTheme,
}: {
  open: boolean;
  onClose: () => void;
  summary: DashboardSummary | null;
  theme: "dark" | "light";
  pendingApprovals: number;
  onNavigate: (p: PageId) => void;
  onJumpHighPriorityAssets: () => void;
  onJumpTask: (tid: number) => void;
  onOpenApprovals: () => void;
  onToggleTheme: () => void;
}) {
  const [query, setQuery] = useState("");
  const [activeIdx, setActiveIdx] = useState(0);
  const [hpAssets, setHpAssets] = useState<ScoredAsset[]>([]);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (!open) return;
    setQuery("");
    setActiveIdx(0);
    setTimeout(() => inputRef.current?.focus(), 20);
    const ac = new AbortController();
    void fetchHighPriorityAssets({
      onlyUnprocessed: true,
      perCategoryLimit: 12,
      signal: ac.signal,
    }).then((rows) => {
      if (!ac.signal.aborted) setHpAssets(rows.slice(0, 8));
    });
    return () => ac.abort();
  }, [open]);

  const items = useMemo<CommandItem[]>(() => {
    const out: CommandItem[] = [];

    // Urgent / Quick Actions
    if (pendingApprovals > 0) {
      out.push({
        id: "act-approvals",
        group: "高优操作",
        label: `处理待审批高危动作 (${pendingApprovals})`,
        sublabel: "安全护栏人工拦截确认队列",
        badge: "URGENT",
        badgeCls: "bg-rose-500/15 text-rose-600 dark:text-rose-300 border-rose-500/30",
        icon: ShieldAlert,
        action: () => {
          onClose();
          onOpenApprovals();
        },
      });
    }

    out.push({
      id: "act-hp-assets",
      group: "高优操作",
      label: "查看高优先级待打资产 (P0 / P1)",
      sublabel: "直达资产测绘高优聚焦视图，按风险分值排序",
      badge: "P0/P1",
      badgeCls: "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/30",
      icon: Flame,
      action: () => {
        onClose();
        onJumpHighPriorityAssets();
      },
    });

    // Navigation
    const navs: Array<{ id: PageId; label: string; sub: string; icon: typeof Search }> = [
      { id: "command", label: "指挥中心", sub: "多智能体任务调度与实时作战室", icon: MessageSquare },
      { id: "dashboard", label: "态势总览", sub: "高优攻击面、活跃任务、战果与算力趋势", icon: LayoutDashboard },
      { id: "assets", label: "资产测绘", sub: "全量资产台账、8 大分类与高优聚焦", icon: Database },
      { id: "reports", label: "战果与漏洞", sub: "已验证明文战利品、PoC 与复测台", icon: FileText },
      { id: "agents", label: "Agent 编排", sub: "角色能力、复用脚本、技能与自进化", icon: Bot },
      { id: "settings", label: "平台设置", sub: "模型路由、代理、护栏、黑名单与集成", icon: Settings },
    ];
    for (const n of navs) {
      out.push({
        id: `nav-${n.id}`,
        group: "页面跳转",
        label: n.label,
        sublabel: n.sub,
        icon: n.icon,
        action: () => {
          onClose();
          onNavigate(n.id);
        },
      });
    }

    // Active / Recent Tasks
    for (const t of (summary?.tasks.recent ?? []).slice(0, 6)) {
      out.push({
        id: `task-${t.id}`,
        group: "近期任务",
        label: `#${t.id} ${t.title}`,
        sublabel: `${t.status} · 第 ${t.round_no} 轮 · ${t.max_workers}W`,
        badge: t.status === "running" ? "运行中" : undefined,
        badgeCls: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
        icon: Activity,
        action: () => {
          onClose();
          onJumpTask(t.id);
        },
      });
    }

    // High-Priority Assets preview
    for (const row of hpAssets) {
      const pMeta = PRIORITY_BADGE[row.priority.tier];
      out.push({
        id: `hp-${row.asset.id}`,
        group: "高优先级待排查资产",
        label: formatAssetTarget(row.asset),
        sublabel: [row.asset.title, ...row.priority.reasons].filter(Boolean).join(" · "),
        badge: pMeta.short,
        badgeCls: pMeta.cls,
        icon: Crosshair,
        action: () => {
          onClose();
          onJumpHighPriorityAssets();
        },
      });
    }

    // Utility
    out.push({
      id: "act-theme",
      group: "偏好",
      label: theme === "dark" ? "切换为暖白浅色主题" : "切换为炭黑暗色主题",
      icon: theme === "dark" ? Sun : Moon,
      action: () => {
        onToggleTheme();
        onClose();
      },
    });

    return out;
  }, [
    summary,
    hpAssets,
    pendingApprovals,
    theme,
    onClose,
    onNavigate,
    onJumpHighPriorityAssets,
    onJumpTask,
    onOpenApprovals,
    onToggleTheme,
  ]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter(
      (it) =>
        it.label.toLowerCase().includes(q) ||
        (it.sublabel || "").toLowerCase().includes(q) ||
        it.group.toLowerCase().includes(q) ||
        (it.badge || "").toLowerCase().includes(q)
    );
  }, [items, query]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query]);

  if (!open) return null;

  const grouped = new Map<string, Array<CommandItem & { flatIdx: number }>>();
  filtered.forEach((it, flatIdx) => {
    const arr = grouped.get(it.group) ?? [];
    arr.push({ ...it, flatIdx });
    grouped.set(it.group, arr);
  });

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center pt-[12vh] px-4 bg-black/55 backdrop-blur-[2px]"
      onClick={onClose}
    >
      <div
        className="w-full max-w-xl rounded-xl border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-2xl overflow-hidden"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-2.5 px-3.5 h-12 border-b border-[var(--border-hairline)]">
          <Search className="w-4 h-4 text-slate-400 shrink-0" />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                onClose();
              } else if (e.key === "ArrowDown") {
                e.preventDefault();
                setActiveIdx((i) => (filtered.length ? (i + 1) % filtered.length : 0));
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setActiveIdx((i) =>
                  filtered.length ? (i - 1 + filtered.length) % filtered.length : 0
                );
              } else if (e.key === "Enter" && filtered[activeIdx]) {
                e.preventDefault();
                filtered[activeIdx].action();
              }
            }}
            placeholder="搜索页面、任务、高优先级资产或操作..."
            className="flex-1 bg-transparent text-[13.5px] text-slate-900 dark:text-[#F3F1EC] placeholder:text-slate-400 focus:outline-none"
          />
          <kbd className="sg-kbd">ESC</kbd>
        </div>

        <div className="max-h-[56vh] overflow-y-auto py-2">
          {filtered.length === 0 ? (
            <div className="py-10 text-center text-xs text-slate-400">
              未找到匹配的命令或目标
            </div>
          ) : (
            Array.from(grouped.entries()).map(([group, rows]) => (
              <div key={group} className="mb-1.5 last:mb-0">
                <div className="px-3.5 py-1 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-slate-400 dark:text-slate-500">
                  {group}
                </div>
                {rows.map((it) => {
                  const Icon = it.icon;
                  const active = it.flatIdx === activeIdx;
                  return (
                    <button
                      key={it.id}
                      type="button"
                      onMouseEnter={() => setActiveIdx(it.flatIdx)}
                      onClick={it.action}
                      className={`w-full px-3.5 py-2 flex items-center gap-3 text-left transition-colors ${
                        active
                          ? "bg-[var(--bg-subtle)] text-slate-900 dark:text-[#F3F1EC]"
                          : "text-slate-700 dark:text-slate-300"
                      }`}
                    >
                      <Icon className="w-4 h-4 text-slate-400 shrink-0" />
                      <div className="min-w-0 flex-1">
                        <div className="text-[13px] font-medium truncate">{it.label}</div>
                        {it.sublabel && (
                          <div className="text-[11px] text-slate-400 truncate">
                            {it.sublabel}
                          </div>
                        )}
                      </div>
                      {it.badge && (
                        <span
                          className={`px-1.5 py-0.5 rounded border text-[10px] font-mono font-semibold shrink-0 ${
                            it.badgeCls ||
                            "bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/20"
                          }`}
                        >
                          {it.badge}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </div>

        <div className="px-3.5 py-2 border-t border-[var(--border-hairline)] bg-[var(--bg-subtle)]/50 flex items-center justify-between text-[11px] text-slate-400">
          <div className="flex items-center gap-3">
            <span className="inline-flex items-center gap-1">
              <kbd className="sg-kbd">↑↓</kbd> 选择
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="sg-kbd">↵</kbd> 执行
            </span>
          </div>
          <span className="font-mono">⌘K / Ctrl+K</span>
        </div>
      </div>
    </div>
  );
}
