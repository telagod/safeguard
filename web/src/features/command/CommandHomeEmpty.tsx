import { memo } from "react";
import { AgentAvatar } from "../../components/AgentAvatar";
import { HighPriorityAssetsPanel } from "../../components/HighPriorityAssetsPanel";
import { ScoredAsset } from "../../lib/priority";
import { AgentRecord, Asset, Finding, Task } from "../../types";

export const CommandHomeEmpty = memo(function CommandHomeEmpty({
  selectedTask,
  currentChatAgent,
  currentChatAgentKey,
  boundFindings,
  runningTasks,
  highPriorityAssets,
  loadingHighPriority,
  dispatchingAssetId,
  quickPrompts,
  onSelectTask,
  onDispatchHighPriorityAsset,
  onJumpHighPriorityAssets,
  onSendQuickPrompt,
}: {
  selectedTask: Task | null;
  currentChatAgent?: AgentRecord;
  currentChatAgentKey: string;
  boundFindings: Finding[];
  runningTasks: Task[];
  highPriorityAssets: ScoredAsset[];
  loadingHighPriority: boolean;
  dispatchingAssetId: number | null;
  quickPrompts: string[];
  onSelectTask?: (tid: number, status?: string) => void;
  onDispatchHighPriorityAsset?: (asset: Asset) => void;
  onJumpHighPriorityAssets?: () => void;
  onSendQuickPrompt: (q: string) => void;
}) {
  return (
    <div className="pt-4 pb-6 space-y-5">
      {/* Compact Tactical Header */}
      <div className="flex items-center justify-between gap-3 flex-wrap">
        <div className="flex items-center gap-3 min-w-0">
          <AgentAvatar
            avatar={currentChatAgent?.avatar || "compass"}
            color={currentChatAgent?.color || "amber"}
            size="md"
          />
          <div className="min-w-0">
            <h3 className="text-[16px] font-semibold tracking-[-0.02em] text-ink-primary truncate">
              {selectedTask
                ? `#${selectedTask.id} ${selectedTask.title}`
                : boundFindings.length > 0
                ? `战果专项分析 · ${boundFindings.length} 项已锁定`
                : "作战指挥台"}
            </h3>
            <p className="text-xs text-ink-muted truncate mt-0.5">
              {selectedTask
                ? selectedTask.goal
                : boundFindings.length > 0
                ? `由「${currentChatAgent?.name || currentChatAgentKey}」主控 · 已自动载入选定战果的完整证据、估值与验活工具`
                : `当前会话由「${currentChatAgent?.name || currentChatAgentKey}」主控 · 支持任务调度、资产深挖与实时纠偏`}
            </p>
          </div>
        </div>
      </div>

      {/* Active Running Missions Strip (Global View, hide when focused on specific findings) */}
      {!selectedTask &&
        boundFindings.length === 0 &&
        runningTasks.length > 0 &&
        onSelectTask && (
          <div className="sg-card overflow-hidden">
            <div className="px-4 py-2.5 border-b border-hairline flex items-center justify-between">
              <span className="sg-kicker flex items-center gap-1.5">
                <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
                运行中任务 ({runningTasks.length})
              </span>
            </div>
            <div className="divide-y divide-hairline">
              {runningTasks.slice(0, 3).map((t) => (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => onSelectTask(t.id, t.status)}
                  className="w-full px-4 py-2.5 text-left flex items-center justify-between gap-3 hover:bg-subtle/70 transition-colors text-xs"
                >
                  <span className="font-medium text-ink-primary truncate">
                    #{t.id} {t.title}
                  </span>
                  <span className="font-mono text-[11px] text-emerald-600 dark:text-emerald-400 shrink-0 tabular-nums">
                    R{t.round_no} · {t.max_workers}W →
                  </span>
                </button>
              ))}
            </div>
          </div>
        )}

      {/* High-Priority Targets Spotlight */}
      {!selectedTask &&
        boundFindings.length === 0 &&
        onDispatchHighPriorityAsset &&
        onJumpHighPriorityAssets && (
          <HighPriorityAssetsPanel
            items={highPriorityAssets}
            loading={loadingHighPriority}
            limit={5}
            compact
            dispatchingAssetId={dispatchingAssetId}
            onDispatchAsset={onDispatchHighPriorityAsset}
            onOpenAllHighPriority={onJumpHighPriorityAssets}
          />
        )}

      {/* Quick Tactical Directives */}
      <div className="space-y-2">
        <div className="sg-kicker px-0.5">
          {boundFindings.length > 0 ? "战果专项快捷指令" : "快捷指令"}
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
          {quickPrompts.map((q) => (
            <button
              key={q}
              type="button"
              onClick={() => onSendQuickPrompt(q)}
              className="px-3.5 py-2.5 rounded-lg border border-hairline bg-surface hover:border-edge-strong hover:bg-subtle/60 text-left text-xs text-ink-secondary hover:text-ink-primary transition-colors"
            >
              {q}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
});
