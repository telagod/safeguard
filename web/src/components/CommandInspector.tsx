import { Dispatch, FormEvent, memo, SetStateAction, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  ClipboardCopy,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Sparkles,
  Terminal,
  X,
} from "lucide-react";
import { CodeBlock } from "./CodeBlock";
import { extractActivityTargetPreview, formatTimeAgo, RISK_BADGE } from "../lib/format";
import { ActionReport, Finding, PageId } from "../types";

export interface ExplorationNodeItem {
  id: number;
  kind: string;
  state: string;
  priority: number;
  summary: string;
  owner: string;
  created_at: number;
}

export interface TaskConstraintItem {
  id: number;
  kind: string;
  text: string;
}

export interface TaskGraphOverview {
  task: {
    id: number;
    max_workers: number;
  };
  round_no: number;
  coverage: { scoped_total: number; tested_total: number; coverage_pct: number };
  constraints: TaskConstraintItem[];
  goals: ExplorationNodeItem[];
  intents: ExplorationNodeItem[];
  facts: ExplorationNodeItem[];
  findings: ExplorationNodeItem[];
  hints: ExplorationNodeItem[];
}

export interface TaskActivityItem {
  id?: number;
  task_id?: number;
  node_id?: number | null;
  worker: string;
  kind: string;
  tool: string;
  is_error?: boolean;
  summary: string;
  detail?: string;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  created_at: number;
}

export type InspectorTab = "live" | "loot";

export const CommandInspector = memo(function CommandInspector({
  activeTab,
  onTabChange,
  onClose,
  taskStatus,
  runningIntents,
  latestByWorker,
  steerMap,
  setSteerMap,
  onSteerIntent,
  onRefreshRealtime,
  liveStreamPaused,
  onToggleStreamPaused,
  workerFilter,
  setWorkerFilter,
  activityWorkers,
  totalActivityCount,
  errorActivityCount,
  filteredActivities,
  visibleLimit,
  onShowMore,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  totalIntentsCount,
  sortedIntents,
  onRerunBlockedIntents,
  newGoalText,
  setNewGoalText,
  addingGoal,
  onAddGoalAndRevive,
  goals,
  taskFindings,
  taskReports,
  loadingLoot,
  retestingFid,
  onRetestFinding,
  genReportBusy,
  onGenerateTaskLootReport,
  onNavigate,
  copiedSecretKey,
  onCopyPlain,
}: {
  activeTab: InspectorTab;
  onTabChange: (tab: InspectorTab) => void;
  onClose: () => void;
  taskStatus: string;
  runningIntents: ExplorationNodeItem[];
  latestByWorker: Record<string, TaskActivityItem>;
  steerMap: Record<number, string>;
  setSteerMap: Dispatch<SetStateAction<Record<number, string>>>;
  onSteerIntent: (intentId: number) => void;
  onRefreshRealtime: () => void;
  liveStreamPaused: boolean;
  onToggleStreamPaused: () => void;
  workerFilter: string;
  setWorkerFilter: Dispatch<SetStateAction<string>>;
  activityWorkers: string[];
  totalActivityCount: number;
  errorActivityCount: number;
  filteredActivities: TaskActivityItem[];
  visibleLimit: number;
  onShowMore: () => void;
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  totalIntentsCount: number;
  sortedIntents: ExplorationNodeItem[];
  onRerunBlockedIntents: () => void;
  newGoalText: string;
  setNewGoalText: Dispatch<SetStateAction<string>>;
  addingGoal: boolean;
  onAddGoalAndRevive: (e: FormEvent) => void;
  goals: ExplorationNodeItem[];
  taskFindings: Finding[];
  taskReports: ActionReport[];
  loadingLoot: boolean;
  retestingFid: number | null;
  onRetestFinding: (findingId: number) => void;
  genReportBusy: boolean;
  onGenerateTaskLootReport: () => void;
  onNavigate: (p: PageId) => void;
  copiedSecretKey: string | null;
  onCopyPlain: (key: string, value: string) => void;
}) {
  const [intentsOpen, setIntentsOpen] = useState(false);
  const isRunning = taskStatus === "running" || taskStatus === "settling";
  const visibleActivities = filteredActivities.slice(0, visibleLimit);
  const remainingActivities = filteredActivities.length - visibleActivities.length;

  return (
    <div className="flex flex-col h-full min-h-0 bg-[#FAF8F4] dark:bg-[#141311]">
      {/* Inspector Header */}
      <div className="h-12 px-3.5 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-2 shrink-0">
        <div
          role="tablist"
          aria-label="检查器视图"
          className="inline-flex items-center p-0.5 rounded-lg bg-[#EEEAE0] dark:bg-[#1E1D1A] border border-slate-200 dark:border-slate-800"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "live"}
            onClick={() => onTabChange("live")}
            className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-medium transition-colors ${
              activeTab === "live"
                ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                : "text-slate-600 dark:text-slate-300 hover:text-slate-900 dark:hover:text-slate-100"
            }`}
          >
            <span
              className={`w-1.5 h-1.5 rounded-full ${
                isRunning ? "bg-emerald-500 animate-pulse" : "bg-slate-400"
              }`}
            />
            <span>实时监控</span>
            {runningIntents.length > 0 && (
              <span className="text-[10px] font-mono opacity-80">({runningIntents.length})</span>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "loot"}
            onClick={() => onTabChange("loot")}
            className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-medium transition-colors ${
              activeTab === "loot"
                ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                : "text-slate-600 dark:text-slate-300 hover:text-slate-900 dark:hover:text-slate-100"
            }`}
          >
            <span>战利品</span>
            <span className="text-[10px] font-mono opacity-80">({taskFindings.length})</span>
          </button>
        </div>

        <button
          type="button"
          onClick={onClose}
          className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 hover:bg-slate-200/60 dark:hover:bg-slate-800 transition-colors"
          aria-label="关闭检查器"
        >
          <X className="w-4 h-4" />
        </button>
      </div>

      {/* Live Tab */}
      {activeTab === "live" && (
        <div className="flex-1 overflow-y-auto p-3.5 space-y-4 min-h-0">
          {/* Active Agents Section */}
          <div className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-semibold text-slate-800 dark:text-slate-100">
                活跃 Agent ({runningIntents.length} 执行中)
              </span>
              <button
                type="button"
                onClick={onRefreshRealtime}
                className="inline-flex items-center gap-1 text-[11px] text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100"
              >
                <RefreshCw className="w-3 h-3" />
                <span>刷新</span>
              </button>
            </div>

            <div className="space-y-2">
              {/* Planner card */}
              {(() => {
                const pAct = latestByWorker.planner;
                const preview = extractActivityTargetPreview(pAct?.detail);
                return (
                  <div className="p-2.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] space-y-1 text-xs min-w-0">
                    <div className="flex items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-slate-900 dark:text-[#F3EFE6]">
                        <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
                        <span>planner · 编排</span>
                      </span>
                      <span className="text-[10px] text-slate-400 shrink-0">
                        {pAct ? formatTimeAgo(pAct.created_at) : "待命"}
                      </span>
                    </div>
                    <div className="text-[11px] text-slate-700 dark:text-slate-300 line-clamp-2 break-words">
                      {pAct ? `[${pAct.tool || pAct.kind}] ${pAct.summary}` : "暂无 Planner 动作"}
                    </div>
                    {preview && (
                      <div className="text-[10px] font-mono text-slate-500 dark:text-slate-400 truncate">
                        {preview}
                      </div>
                    )}
                  </div>
                );
              })()}

              {runningIntents.length === 0 ? (
                <div className="px-3 py-2 rounded-lg border border-dashed border-slate-200 dark:border-slate-800 text-[11px] text-slate-400 text-center">
                  当前无运行中 Worker
                </div>
              ) : (
                runningIntents.map((it) => {
                  const owner = it.owner || "worker";
                  const wAct = latestByWorker[owner];
                  const preview = extractActivityTargetPreview(wAct?.detail);
                  return (
                    <div
                      key={it.id}
                      className="p-2.5 rounded-xl border border-emerald-500/35 bg-[#FCFBF8] dark:bg-[#191816] space-y-1.5 text-xs min-w-0"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-emerald-700 dark:text-emerald-300 min-w-0">
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                          <span className="truncate">
                            {owner} · #{it.id}
                          </span>
                        </span>
                        <span className="text-[10px] text-slate-400 shrink-0">
                          {wAct ? formatTimeAgo(wAct.created_at) : "刚领取"}
                        </span>
                      </div>
                      <div className="text-[11px] text-slate-700 dark:text-slate-200 line-clamp-1 break-words">
                        {it.summary}
                      </div>
                      {wAct && (
                        <div className="px-2 py-1 rounded bg-[#F1EDE4] dark:bg-[#11100F] text-[10.5px] space-y-0.5 min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className="font-mono font-semibold text-slate-900 dark:text-[#F3EFE6] shrink-0">
                              {wAct.tool || wAct.kind}
                            </span>
                            {wAct.is_error && (
                              <span className="px-1 rounded bg-rose-500/15 text-rose-600 dark:text-rose-300 text-[10px] shrink-0">
                                报错
                              </span>
                            )}
                            <span className="text-slate-600 dark:text-slate-300 truncate">
                              {wAct.summary}
                            </span>
                          </div>
                          {preview && (
                            <div className="font-mono text-[10px] text-slate-500 dark:text-slate-400 truncate">
                              {preview}
                            </div>
                          )}
                        </div>
                      )}
                      <div className="flex gap-1.5 pt-0.5">
                        <input
                          className="sg-input py-1 px-2 text-[11px] flex-1 min-w-0"
                          placeholder="实时注入纠偏提示..."
                          value={steerMap[it.id] || ""}
                          onChange={(e) =>
                            setSteerMap((prev) => ({ ...prev, [it.id]: e.target.value }))
                          }
                        />
                        <button
                          type="button"
                          onClick={() => onSteerIntent(it.id)}
                          className="sg-btn-secondary text-[11px] py-1 px-2 shrink-0"
                        >
                          纠偏
                        </button>
                      </div>
                    </div>
                  );
                })
              )}
            </div>
          </div>

          {/* Live Execution Stream */}
          <div className="space-y-2 pt-2 border-t border-slate-200 dark:border-slate-800">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0">
                <Terminal className="w-3.5 h-3.5 text-slate-700 dark:text-slate-200 shrink-0" />
                <span className="text-xs font-semibold text-slate-800 dark:text-slate-100 truncate">
                  执行流 ({filteredActivities.length})
                </span>
                <span
                  className={`px-1.5 py-0.5 rounded-full text-[10px] border shrink-0 ${
                    liveStreamPaused
                      ? "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
                      : "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                  }`}
                >
                  {liveStreamPaused ? "已暂停" : "实时"}
                </span>
              </div>
              <button
                type="button"
                onClick={onToggleStreamPaused}
                className="sg-btn-secondary text-[11px] py-1 px-2"
              >
                {liveStreamPaused ? (
                  <>
                    <Play className="w-3 h-3" />
                    <span>恢复</span>
                  </>
                ) : (
                  <>
                    <Pause className="w-3 h-3" />
                    <span>暂停</span>
                  </>
                )}
              </button>
            </div>

            {/* Filter Pills */}
            <div className="flex flex-wrap items-center gap-1">
              <button
                type="button"
                onClick={() => setWorkerFilter("all")}
                className={`px-2 py-0.5 rounded text-[11px] font-medium transition-colors ${
                  workerFilter === "all"
                    ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                    : "bg-[#EEEAE0]/80 dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
                }`}
              >
                全部 ({totalActivityCount})
              </button>
              {activityWorkers.map((w) => (
                <button
                  key={w}
                  type="button"
                  onClick={() => setWorkerFilter(w)}
                  className={`px-2 py-0.5 rounded text-[11px] font-mono transition-colors ${
                    workerFilter === w
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "bg-[#EEEAE0]/80 dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
                  }`}
                >
                  {w}
                </button>
              ))}
              <button
                type="button"
                onClick={() => setWorkerFilter("errors")}
                className={`px-2 py-0.5 rounded text-[11px] font-medium transition-colors ${
                  workerFilter === "errors"
                    ? "bg-rose-600 text-[#FAF8F4]"
                    : "bg-rose-500/10 text-rose-700 dark:text-rose-300"
                }`}
              >
                仅报错 ({errorActivityCount})
              </button>
            </div>

            {filteredActivities.length === 0 ? (
              <div className="py-6 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
                暂无匹配执行轨迹
              </div>
            ) : (
              <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#171614] divide-y divide-slate-200/80 dark:divide-slate-800/80">
                {visibleActivities.map((act, idx) => {
                  const rowKey = String(act.id ?? `live-${act.created_at}-${idx}`);
                  const cachedDetail =
                    typeof act.id === "number" ? activityDetailCache[act.id] : undefined;
                  const effectiveDetail = cachedDetail ?? act.detail ?? "";
                  const hasDetail = Boolean(effectiveDetail.trim());
                  const isOpen = Boolean(expandedActivityIds[rowKey]);
                  const isLoadingFull =
                    typeof act.id === "number" && loadingActivityDetailId === act.id;
                  const preview = extractActivityTargetPreview(effectiveDetail);
                  const tokTotal = (act.input_tokens ?? 0) + (act.output_tokens ?? 0);
                  return (
                    <div
                      key={rowKey}
                      style={{ contentVisibility: "auto", containIntrinsicSize: "0 68px" }}
                      className={`p-2.5 text-xs space-y-1 min-w-0 ${
                        act.is_error ? "bg-rose-500/5" : ""
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-1.5 flex-wrap min-w-0">
                          <span className="px-1.5 py-0.5 rounded bg-[#EEEAE0] dark:bg-[#24221F] font-mono text-[10.5px] font-semibold text-slate-900 dark:text-[#F3EFE6]">
                            {act.worker || "agent"}
                          </span>
                          <span className="font-mono text-[11px] text-slate-700 dark:text-slate-200 truncate">
                            {act.tool || act.kind || "step"}
                          </span>
                          {act.is_error && (
                            <span className="px-1 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                              报错
                            </span>
                          )}
                          {tokTotal > 0 && (
                            <span className="text-[10px] font-mono text-slate-400 tabular-nums">
                              {act.input_tokens ?? 0}↑/{act.output_tokens ?? 0}↓
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          <span className="text-[10px] text-slate-400">
                            {formatTimeAgo(Number(act.created_at || 0))}
                          </span>
                          {hasDetail && (
                            <button
                              type="button"
                              onClick={() => onToggleActivityDetail(rowKey, act)}
                              className="inline-flex items-center gap-0.5 text-[10px] text-slate-600 dark:text-slate-300 hover:underline"
                            >
                              {isOpen ? (
                                <ChevronDown className="w-3 h-3" />
                              ) : (
                                <ChevronRight className="w-3 h-3" />
                              )}
                              <span>{isLoadingFull ? "加载..." : "详情"}</span>
                            </button>
                          )}
                        </div>
                      </div>

                      <div className="text-[11.5px] text-slate-700 dark:text-slate-200 break-words">
                        {act.summary}
                      </div>

                      {!isOpen && preview && preview !== act.summary && (
                        <div className="font-mono text-[10.5px] text-slate-500 dark:text-slate-400 truncate">
                          {preview}
                        </div>
                      )}

                      {isOpen && hasDetail && (
                        <pre className="p-2 rounded-lg bg-[#161513] text-[#F2EFE9] border border-[#2C2924] font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
                          {isLoadingFull && cachedDetail === undefined
                            ? "正在按需加载完整输出..."
                            : effectiveDetail}
                        </pre>
                      )}
                    </div>
                  );
                })}
                {remainingActivities > 0 && (
                  <div className="p-2 text-center">
                    <button
                      type="button"
                      onClick={onShowMore}
                      className="sg-btn-secondary text-[11px] py-1 px-3"
                    >
                      显示更早轨迹（剩余 {remainingActivities} 条）
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Collapsible Intents & Goals Accordion */}
          <div className="pt-2 border-t border-slate-200 dark:border-slate-800">
            <button
              type="button"
              onClick={() => setIntentsOpen((o) => !o)}
              className="w-full flex items-center justify-between gap-2 py-1.5 text-xs font-semibold text-slate-700 dark:text-slate-200 hover:text-slate-950 dark:hover:text-white"
            >
              <span className="flex items-center gap-1.5">
                {intentsOpen ? (
                  <ChevronDown className="w-3.5 h-3.5" />
                ) : (
                  <ChevronRight className="w-3.5 h-3.5" />
                )}
                <span>探索意图与目标</span>
                <span className="text-[11px] font-mono font-normal text-slate-400">
                  (意图 {totalIntentsCount} · 目标 {goals.length})
                </span>
              </span>
            </button>

            {intentsOpen && (
              <div className="mt-2 space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] text-slate-500">意图队列 (活跃优先)</span>
                  <button
                    type="button"
                    onClick={onRerunBlockedIntents}
                    className="sg-btn-secondary text-[11px] py-1 px-2"
                  >
                    <RefreshCw className="w-3 h-3" />
                    <span>重跑阻塞意图</span>
                  </button>
                </div>
                <div className="space-y-1.5 max-h-52 overflow-y-auto">
                  {sortedIntents.map((it) => (
                    <div
                      key={it.id}
                      className={`p-2 rounded-lg border text-xs flex items-start justify-between gap-2 ${
                        it.state === "running"
                          ? "border-emerald-500/40 bg-emerald-500/5"
                          : "border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816]"
                      }`}
                    >
                      <span className="text-[11.5px] text-slate-800 dark:text-slate-200 break-words">
                        <span className="font-mono text-slate-400">#{it.id}</span> {it.summary}
                      </span>
                      <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono shrink-0">
                        {it.state}
                      </span>
                    </div>
                  ))}
                </div>

                <form onSubmit={onAddGoalAndRevive} className="flex gap-1.5">
                  <input
                    className="sg-input flex-1 min-w-0 text-xs py-1.5"
                    placeholder="追加子目标（提交后自动唤醒续跑）..."
                    value={newGoalText}
                    onChange={(e) => setNewGoalText(e.target.value)}
                  />
                  <button
                    type="submit"
                    disabled={addingGoal || !newGoalText.trim()}
                    className="sg-btn-primary text-xs px-2.5 py-1.5 shrink-0"
                  >
                    <Plus className="w-3.5 h-3.5" />
                    <span>{addingGoal ? "..." : "追加"}</span>
                  </button>
                </form>

                {goals.length > 0 && (
                  <div className="space-y-1">
                    {goals.map((g) => (
                      <div
                        key={g.id}
                        className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] flex items-start justify-between gap-2 text-[11px]"
                      >
                        <span className="text-slate-800 dark:text-slate-200 break-words">
                          #{g.id} {g.summary}
                        </span>
                        <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono shrink-0">
                          {g.state}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Loot & Briefings Tab */}
      {activeTab === "loot" && (
        <div className="flex-1 overflow-y-auto p-3.5 space-y-4 min-h-0">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="text-xs text-slate-500 dark:text-slate-400">
              明文可用战利品与实测复验
            </div>
            <button
              type="button"
              disabled={genReportBusy}
              onClick={onGenerateTaskLootReport}
              className="sg-btn-primary text-xs px-2.5 py-1.5"
            >
              <Sparkles className="w-3.5 h-3.5" />
              <span>{genReportBusy ? "实测出简报中..." : "复测候选并生成简报"}</span>
            </button>
          </div>

          {loadingLoot && taskFindings.length === 0 && taskReports.length === 0 ? (
            <div className="py-10 text-center text-xs text-slate-400">正在加载战利品与简报...</div>
          ) : null}

          {taskReports.length > 0 && (
            <div className="space-y-2.5">
              <div className="text-xs font-semibold text-slate-700 dark:text-slate-200">
                关联战利品简报 ({taskReports.length})
              </div>
              {taskReports.map((rpt) => (
                <div
                  key={rpt.id}
                  className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] space-y-2"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-semibold text-slate-900 dark:text-slate-100 truncate">
                      #{rpt.id} {rpt.title}
                    </span>
                    <button
                      type="button"
                      onClick={() => onNavigate("reports")}
                      className="text-[11px] underline text-slate-700 dark:text-slate-200 shrink-0"
                    >
                      去简报区
                    </button>
                  </div>
                  {(rpt.loot_items ?? []).length > 0 ? (
                    <div className="space-y-2">
                      {(rpt.loot_items ?? []).map((item, idx) => (
                        <div
                          key={idx}
                          className="p-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-[#F6F3EC] dark:bg-[#141311] space-y-1.5 text-xs"
                        >
                          <div className="flex items-center justify-between gap-2 flex-wrap">
                            <span className="font-semibold text-slate-900 dark:text-slate-100">
                              {item.title}
                            </span>
                            <span className="text-[10px] px-1.5 py-0.5 rounded border border-emerald-500/30 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                              {item.verify_status === "retest_verified"
                                ? "已复测可用"
                                : item.verify_status === "observed_usable"
                                ? "实测可用"
                                : item.verify_status}
                            </span>
                          </div>
                          {item.secret_plain && (
                            <div className="flex items-start justify-between gap-2 p-2 rounded bg-[#161513] text-[#F2EFE9] font-mono text-[11px]">
                              <span className="break-all select-all">{item.secret_plain}</span>
                              <button
                                type="button"
                                onClick={() =>
                                  onCopyPlain(`rpt-${rpt.id}-${idx}`, item.secret_plain)
                                }
                                className="shrink-0 text-[10px] px-1.5 py-0.5 rounded bg-[#2B2925] hover:bg-[#3A3732]"
                              >
                                {copiedSecretKey === `rpt-${rpt.id}-${idx}` ? (
                                  <Check className="w-3 h-3 text-emerald-400" />
                                ) : (
                                  <ClipboardCopy className="w-3 h-3" />
                                )}
                              </button>
                            </div>
                          )}
                          {item.verify_cmd && <CodeBlock label="验证命令" code={item.verify_cmd} />}
                        </div>
                      ))}
                    </div>
                  ) : (
                    <p className="text-xs text-slate-500 line-clamp-2">{rpt.what_is_it}</p>
                  )}
                </div>
              ))}
            </div>
          )}

          <div className="space-y-2">
            <div className="text-xs font-semibold text-slate-700 dark:text-slate-200">
              候选发现 ({taskFindings.length})
            </div>
            {taskFindings.length === 0 ? (
              <div className="py-8 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
                本任务暂无已记录漏洞或战利品
              </div>
            ) : (
              taskFindings.slice(0, 30).map((f) => {
                const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
                return (
                  <div
                    key={f.id}
                    className="p-2.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] space-y-1.5 text-xs"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className={`px-1.5 py-0.5 rounded border text-[10px] ${sev.cls}`}>
                            {sev.label}
                          </span>
                          <span className="font-mono text-slate-400">#{f.id}</span>
                          <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono">
                            {f.status}
                          </span>
                        </div>
                        <div className="font-semibold text-slate-900 dark:text-slate-100 mt-1 break-words">
                          {f.title}
                        </div>
                      </div>
                      <button
                        type="button"
                        disabled={retestingFid === f.id}
                        onClick={() => onRetestFinding(f.id)}
                        className="sg-btn-secondary text-[11px] py-1 px-2 shrink-0"
                      >
                        <Play className="w-3 h-3" />
                        <span>{retestingFid === f.id ? "复测中..." : "复测"}</span>
                      </button>
                    </div>
                    <p className="text-[11.5px] text-slate-600 dark:text-slate-300 whitespace-pre-wrap break-all">
                      {f.summary}
                    </p>
                  </div>
                );
              })
            )}
          </div>
        </div>
      )}
    </div>
  );
});
