import { memo, useMemo, useState } from "react";
import { Check, ClipboardCopy, MessageSquare, Play, Search } from "lucide-react";
import { CodeBlock } from "../../components/CodeBlock";
import { SegmentedControl } from "../../components/ui/SegmentedControl";
import { formatTimeAgo, RISK_BADGE } from "../../lib/format";
import { ActionReport, Finding, PageId } from "../../types";
import { ComposerContextRef } from "./timelineModel";

export const TaskLootWorkbench = memo(function TaskLootWorkbench({
  taskFindings,
  taskReports,
  totalFindingCount,
  loadingLoot,
  retestingFid,
  copiedSecretKey,
  onCopyPlain,
  onRetestFinding,
  onAttachContext,
  onStartFindingChat,
  onNavigate,
}: {
  taskFindings: Finding[];
  taskReports: ActionReport[];
  totalFindingCount: number;
  loadingLoot: boolean;
  retestingFid: number | null;
  copiedSecretKey: string | null;
  onCopyPlain: (key: string, text: string) => void;
  onRetestFinding: (fid: number) => void;
  onAttachContext: (ctx: ComposerContextRef) => void;
  onStartFindingChat?: (findings: Finding[]) => void;
  onNavigate: (p: PageId) => void;
}) {
  const [lootSevFilter, setLootSevFilter] = useState<
    "all" | "critical" | "high" | "other"
  >("all");

  const filteredLootFindings = useMemo(() => {
    if (lootSevFilter === "all") return taskFindings;
    if (lootSevFilter === "critical") {
      return taskFindings.filter((f) => f.severity === "critical");
    }
    if (lootSevFilter === "high") {
      return taskFindings.filter((f) => f.severity === "high");
    }
    return taskFindings.filter(
      (f) => f.severity !== "critical" && f.severity !== "high"
    );
  }, [taskFindings, lootSevFilter]);

  return (
    <div className="space-y-4">
      {loadingLoot && taskFindings.length === 0 && taskReports.length === 0 ? (
        <div className="py-12 text-center text-xs text-ink-muted">
          正在加载实测战利品与关联简报...
        </div>
      ) : null}

      {taskReports.length > 0 && (
        <div className="space-y-2.5">
          <div className="text-xs font-semibold text-ink-primary flex items-center justify-between">
            <span>明文直出战利品简报 ({taskReports.length})</span>
            <button
              type="button"
              onClick={() => onNavigate("reports")}
              className="text-[11px] underline text-ink-secondary hover:text-ink-primary"
            >
              打开完整简报区
            </button>
          </div>
          <div className="grid grid-cols-1 gap-3">
            {taskReports.map((rpt) => (
              <div
                key={rpt.id}
                className="p-3.5 rounded-xl border border-hairline bg-surface space-y-2.5"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="text-sm font-semibold text-ink-primary truncate">
                    #{rpt.id} {rpt.title}
                  </span>
                  <span className="text-[11px] text-ink-muted shrink-0">
                    {formatTimeAgo(rpt.created_at)}
                  </span>
                </div>
                {(rpt.loot_items ?? []).length > 0 ? (
                  <div className="grid grid-cols-1 gap-2">
                    {(rpt.loot_items ?? []).map((item, idx) => (
                      <div
                        key={idx}
                        className="p-2.5 rounded-lg border border-hairline bg-elevated space-y-1.5 text-xs"
                      >
                        <div className="flex items-center justify-between gap-2 flex-wrap">
                          <span className="font-semibold text-ink-primary">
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
                          <div className="flex items-start justify-between gap-2 p-2 rounded bg-code text-[#F2EFE9] font-mono text-[11px]">
                            <span className="break-all select-all">
                              {item.secret_plain}
                            </span>
                            <button
                              type="button"
                              onClick={() =>
                                onCopyPlain(
                                  `rpt-${rpt.id}-${idx}`,
                                  item.secret_plain
                                )
                              }
                              className="shrink-0 text-[10px] px-1.5 py-0.5 rounded bg-white/10 hover:bg-white/20"
                            >
                              {copiedSecretKey === `rpt-${rpt.id}-${idx}` ? (
                                <Check className="w-3 h-3 text-emerald-400" />
                              ) : (
                                <ClipboardCopy className="w-3 h-3" />
                              )}
                            </button>
                          </div>
                        )}
                        {item.verify_cmd && (
                          <CodeBlock label="验证命令" code={item.verify_cmd} />
                        )}
                      </div>
                    ))}
                  </div>
                ) : (
                  <p className="text-xs text-ink-muted line-clamp-2">
                    {rpt.what_is_it}
                  </p>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      <div className="space-y-2.5">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="text-xs font-semibold text-ink-primary">
            候选发现（共 {totalFindingCount} 条 · 当前加载 {taskFindings.length}{" "}
            条）
          </div>
          <SegmentedControl
            size="xs"
            tone="inverse"
            value={lootSevFilter}
            onChange={setLootSevFilter}
            ariaLabel="按严重度过滤战利品"
            options={[
              { value: "all", label: "全部" },
              { value: "critical", label: "严重" },
              { value: "high", label: "高危" },
              { value: "other", label: "中低危" },
            ]}
          />
        </div>

        {filteredLootFindings.length === 0 && !loadingLoot ? (
          <div className="py-10 text-center text-xs text-ink-muted rounded-xl border border-dashed border-hairline">
            暂无匹配的漏洞或战利品记录
          </div>
        ) : (
          <div className="space-y-2">
            {filteredLootFindings.slice(0, 80).map((f) => {
              const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
              return (
                <div
                  key={f.id}
                  style={{
                    contentVisibility: "auto",
                    containIntrinsicSize: "0 92px",
                  }}
                  className="p-3 rounded-xl border border-hairline bg-surface space-y-1.5 text-xs"
                >
                  <div className="flex items-start justify-between gap-2 flex-wrap sm:flex-nowrap">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span
                          className={`px-1.5 py-0.5 rounded border text-[10px] ${sev.cls}`}
                        >
                          {sev.label}
                        </span>
                        <span className="font-mono text-ink-muted">#{f.id}</span>
                        <span className="px-1.5 py-0.5 rounded bg-subtle text-[10px] font-mono text-ink-secondary">
                          {f.status}
                        </span>
                      </div>
                      <div className="font-semibold text-ink-primary mt-1 break-words">
                        {f.title}
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
                      {onStartFindingChat && (
                        <button
                          type="button"
                          onClick={() => onStartFindingChat([f])}
                          className="sg-btn-primary text-[11px] py-1 px-2"
                          title="围绕此战果开启独立 Agent 对话"
                        >
                          <MessageSquare className="w-3 h-3" />
                          <span>专项对话</span>
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() =>
                          onAttachContext({
                            kind: "finding",
                            label: `发现 #${f.id} · ${f.title.slice(0, 26)}`,
                            prefixText: `针对发现 #${f.id}（${f.title}）继续顺藤摸瓜深挖：`,
                          })
                        }
                        className="sg-btn-secondary text-[11px] py-1 px-2"
                      >
                        <Search className="w-3 h-3" />
                        <span>顺着深挖</span>
                      </button>
                      <button
                        type="button"
                        disabled={retestingFid === f.id}
                        onClick={() => onRetestFinding(f.id)}
                        className="sg-btn-secondary text-[11px] py-1 px-2"
                      >
                        <Play className="w-3 h-3" />
                        <span>
                          {retestingFid === f.id ? "复测中..." : "实测复测"}
                        </span>
                      </button>
                    </div>
                  </div>
                  <p className="text-[11.5px] text-ink-secondary whitespace-pre-wrap break-all">
                    {f.summary}
                  </p>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
});
