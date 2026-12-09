import { memo } from "react";
import {
  BarChart3,
  GitFork,
  LayoutGrid,
  Pause,
  Play,
  Sparkles,
} from "lucide-react";
import { MissionFeedTab } from "../../features/command/timelineModel";
import { MissionAllViewMode } from "../../stores/commandStore";
import { SegmentedControl } from "../ui/SegmentedControl";

export const CommandSubBar = memo(function CommandSubBar({
  feedTab,
  onTabChange,
  allViewMode,
  onAllViewModeChange,
  messagesCount,
  interventionCount,
  totalFindingCount,
  activitiesCount,
  liveStreamPaused,
  onToggleStreamPaused,
  genReportBusy,
  onGenerateTaskLootReport,
}: {
  feedTab: MissionFeedTab;
  onTabChange: (tab: MissionFeedTab) => void;
  allViewMode: MissionAllViewMode;
  onAllViewModeChange: (mode: MissionAllViewMode) => void;
  messagesCount: number;
  interventionCount: number;
  totalFindingCount: number;
  activitiesCount: number;
  liveStreamPaused: boolean;
  onToggleStreamPaused: () => void;
  genReportBusy: boolean;
  onGenerateTaskLootReport: () => void;
}) {
  return (
    <div className="border-b border-hairline bg-surface/95 backdrop-blur-sm shrink-0">
      <div className="h-10 px-3 sm:px-5 flex items-center justify-between gap-2">
        <SegmentedControl
          size="xs"
          tone="inverse"
          value={feedTab}
          onChange={onTabChange}
          ariaLabel="任务视图切换"
          options={[
            { value: "swarm", label: "蜂群编排" },
            {
              value: "chat",
              label: "指挥对话",
              count:
                interventionCount > 0
                  ? messagesCount + interventionCount
                  : messagesCount,
            },
            { value: "loot", label: "战果漏斗", count: totalFindingCount },
            { value: "stream", label: "原始流", count: activitiesCount },
          ]}
        />

        <div className="flex items-center gap-1.5 shrink-0">
          {feedTab === "swarm" && (
            <SegmentedControl
              size="xs"
              value={allViewMode}
              onChange={onAllViewModeChange}
              ariaLabel="蜂群视图模式"
              options={[
                {
                  value: "waterfall",
                  label: "时序瀑布",
                  icon: <BarChart3 className="w-3 h-3" />,
                  title: "同时间轴多智能体并行甘特图，展示 Intent Epoch 与工具耗时",
                },
                {
                  value: "graph",
                  label: "因果图谱",
                  icon: <GitFork className="w-3 h-3" />,
                  title: "Goal → Intent → Fact → Finding 分层有向无环拓扑图",
                },
                {
                  value: "lanes",
                  label: "职责泳道",
                  icon: <LayoutGrid className="w-3 h-3" />,
                  title: "按物理槽位与意图周期聚合各 Agent 执行明细",
                },
              ]}
            />
          )}

          {feedTab === "stream" && (
            <button
              type="button"
              onClick={onToggleStreamPaused}
              className={`sg-btn-secondary h-7 text-[11px] py-0 px-2.5 ${
                liveStreamPaused
                  ? "border-amber-500/40 text-amber-700 dark:text-amber-300"
                  : ""
              }`}
            >
              {liveStreamPaused ? (
                <>
                  <Play className="w-3 h-3" />
                  <span>恢复实时</span>
                </>
              ) : (
                <>
                  <Pause className="w-3 h-3" />
                  <span>暂停滚屏</span>
                </>
              )}
            </button>
          )}

          {feedTab === "loot" && (
            <button
              type="button"
              disabled={genReportBusy}
              onClick={onGenerateTaskLootReport}
              className="sg-btn-primary h-7 text-xs py-0 px-2.5"
            >
              <Sparkles className="w-3.5 h-3.5" />
              <span>
                {genReportBusy ? "实测生成中..." : "复测候选并生成明文简报"}
              </span>
            </button>
          )}
        </div>
      </div>
    </div>
  );
});
