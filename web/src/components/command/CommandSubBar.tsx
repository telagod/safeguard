import { memo } from "react";
import { Pause, Play, Sparkles } from "lucide-react";
import { MissionFeedTab } from "../../features/command/timelineModel";
import { SegmentedControl } from "../ui/SegmentedControl";

export const CommandSubBar = memo(function CommandSubBar({
  feedTab,
  onTabChange,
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
            { value: "swarm", label: "执行动态", count: activitiesCount },
            {
              value: "chat",
              label: "指挥对话",
              count:
                interventionCount > 0
                  ? messagesCount + interventionCount
                  : messagesCount,
            },
            { value: "loot", label: "战果简报", count: totalFindingCount },
          ]}
        />

        <div className="flex items-center gap-1.5 shrink-0">
          {feedTab === "swarm" && (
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
                  <span>暂停实时</span>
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
