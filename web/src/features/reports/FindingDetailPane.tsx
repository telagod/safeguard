import { memo, useState } from "react";
import {
  ArrowRight,
  Check,
  ChevronDown,
  ChevronRight,
  ClipboardCopy,
  KeyRound,
  MessageSquare,
  Play,
  ShieldCheck,
  Sparkles,
  Terminal,
  Trash2,
} from "lucide-react";
import { CodeBlock } from "../../components/CodeBlock";
import { MarkdownContent } from "../../components/MarkdownContent";
import {
  classifyFinding,
  distillKeySummary,
  extractKeyCredential,
  formatStageLabel,
  formatValuationDisplay,
  severityDotClass,
} from "../../lib/findingTaxonomy";
import { formatDateTime, RISK_BADGE } from "../../lib/format";
import { Finding, FindingRetest } from "../../types";
import {
  hasRetestEvidence,
  LIVENESS_BADGE,
  VERDICT_META,
} from "./reportsMeta";

export const FindingDetailPane = memo(function FindingDetailPane({
  selectedFinding,
  selectedFindingDetail,
  loadingDetail,
  retests,
  retestNote,
  onRetestNoteChange,
  verifyingId,
  retestBusy,
  deepening,
  findingReportMd,
  findingReportBusy,
  copiedKey,
  confirmDeleteId,
  onSetConfirmDeleteId,
  onStartChat,
  onStage2Verify,
  onOpenPoc,
  onDeepen,
  onPatchStatus,
  onDelete,
  onCopySecret,
  onGenerateReport,
  onRetest,
}: {
  selectedFinding: Finding | null;
  selectedFindingDetail: Finding | null;
  loadingDetail: boolean;
  retests: FindingRetest[];
  retestNote: string;
  onRetestNoteChange: (v: string) => void;
  verifyingId: number | null;
  retestBusy: boolean;
  deepening: boolean;
  findingReportMd: string;
  findingReportBusy: boolean;
  copiedKey: string | null;
  confirmDeleteId: number | null;
  onSetConfirmDeleteId: (id: number | null) => void;
  onStartChat?: (f: Finding) => void;
  onStage2Verify: (id: number) => void;
  onOpenPoc: (id: number) => void;
  onDeepen: (f: Finding) => void;
  onPatchStatus: (id: number, status: string) => void;
  onDelete: (id: number) => void;
  onCopySecret: (key: string, text: string) => void;
  onGenerateReport: (id: number) => void;
  onRetest: (id: number) => void;
}) {
  const [evidenceExpanded, setEvidenceExpanded] = useState(false);
  const [retestsExpanded, setRetestsExpanded] = useState(false);
  const [allPermsExpanded, setAllPermsExpanded] = useState(false);

  const activeFinding = selectedFindingDetail ?? selectedFinding;

  return (
    <div className="lg:col-span-8 flex flex-col min-w-0 min-h-0 overflow-hidden bg-surface">
      {/* Aligned Sub-Header */}
      <div className="h-9 px-5 border-b border-hairline bg-subtle/35 flex items-center justify-between gap-2 shrink-0 text-xs">
        {selectedFinding ? (
          <>
            <div className="flex items-center gap-2 min-w-0 truncate text-ink-muted">
              <span className="inline-flex items-center gap-1.5 font-medium text-ink-primary whitespace-nowrap">
                <span
                  className={`w-2 h-2 rounded-full ${severityDotClass(
                    selectedFinding.severity
                  )}`}
                />
                {(RISK_BADGE[selectedFinding.severity] || RISK_BADGE.info).label}
              </span>
              <span className="opacity-35">·</span>
              <span className="font-medium text-ink-secondary truncate">
                {classifyFinding(selectedFinding).label}
              </span>
              <span className="opacity-35">·</span>
              <span className="font-mono whitespace-nowrap">
                #{selectedFinding.id}
              </span>
              {selectedFinding.task_id && (
                <>
                  <span className="opacity-35">·</span>
                  <span className="font-mono whitespace-nowrap">
                    任务 #{selectedFinding.task_id}
                  </span>
                </>
              )}
            </div>

            {activeFinding?.liveness === "live" ? (
              <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-mono text-[11px] font-semibold whitespace-nowrap shrink-0">
                <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                {activeFinding.value_tier || "P1"} · LIVE 活体
              </span>
            ) : activeFinding ? (
              <span className="text-[11px] text-ink-muted whitespace-nowrap shrink-0">
                {
                  (
                    LIVENESS_BADGE[activeFinding.liveness || "unverified"] ||
                    LIVENESS_BADGE.unverified
                  ).label
                }
              </span>
            ) : null}
          </>
        ) : (
          <span className="text-ink-muted">战果详情</span>
        )}
      </div>

      {/* Scrollable Body */}
      <div className="flex-1 overflow-y-auto p-5 sm:p-6 min-h-0">
        {!selectedFinding ? (
          <div className="py-20 text-center text-ink-muted text-sm">
            在左侧选择一个战果或漏洞查看核心报告
          </div>
        ) : (
          <div className="space-y-5 min-w-0">
            {/* Title + Uniform h-8 Action Bar */}
            <div className="space-y-3 pb-4 border-b border-hairline">
              <h3 className="text-[18px] font-semibold tracking-[-0.015em] text-ink-primary leading-snug break-words">
                {selectedFinding.title}
              </h3>

              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="flex items-center gap-1.5 flex-wrap">
                  {onStartChat && (
                    <button
                      type="button"
                      onClick={() => onStartChat(selectedFinding)}
                      className="sg-btn-primary h-8 text-xs px-3 py-0"
                      title="携带该战果完整证据、估值与验活工具开启专项 Agent 对话"
                    >
                      <MessageSquare className="w-3.5 h-3.5" />
                      <span>围绕此战果开启对话</span>
                    </button>
                  )}

                  <button
                    type="button"
                    disabled={verifyingId === selectedFinding.id}
                    onClick={() => onStage2Verify(selectedFinding.id)}
                    className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                    title="执行确定性验活与额度检查（零 LLM 消耗）"
                  >
                    <ShieldCheck className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400" />
                    <span>
                      {verifyingId === selectedFinding.id ? "验活中..." : "验活"}
                    </span>
                  </button>

                  <button
                    type="button"
                    onClick={() => onOpenPoc(selectedFinding.id)}
                    className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                  >
                    <Terminal className="w-3.5 h-3.5" />
                    <span>PoC</span>
                  </button>

                  <button
                    type="button"
                    disabled={deepening}
                    onClick={() => onDeepen(selectedFinding)}
                    className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                  >
                    <ArrowRight className="w-3.5 h-3.5" />
                    <span>{deepening ? "派发中..." : "续跑深挖"}</span>
                  </button>
                </div>

                <div className="flex items-center gap-1.5 shrink-0">
                  <select
                    value={selectedFinding.status}
                    onChange={(e) =>
                      onPatchStatus(selectedFinding.id, e.target.value)
                    }
                    className="sg-input h-8 py-0 px-2.5 text-xs w-auto"
                    aria-label="修改漏洞状态"
                  >
                    <option value="open">待确认</option>
                    <option value="confirmed">已确认</option>
                    <option value="fixed">已修复</option>
                    <option value="false_positive">误报</option>
                  </select>

                  {confirmDeleteId === selectedFinding.id ? (
                    <div className="inline-flex items-center gap-1">
                      <button
                        type="button"
                        onClick={() => onDelete(selectedFinding.id)}
                        className="sg-btn-danger h-8 text-xs px-2.5 py-0"
                      >
                        确认
                      </button>
                      <button
                        type="button"
                        onClick={() => onSetConfirmDeleteId(null)}
                        className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                      >
                        取消
                      </button>
                    </div>
                  ) : (
                    <button
                      type="button"
                      onClick={() => onSetConfirmDeleteId(selectedFinding.id)}
                      className="inline-flex items-center justify-center h-8 w-8 rounded-lg border border-hairline text-ink-muted hover:text-rose-600 hover:border-rose-500/35 hover:bg-rose-500/10 transition-colors"
                      aria-label="删除漏洞"
                      title="删除记录"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              </div>
            </div>

            {/* Zero-Orphan Key Metrics Grid + Copyable Credential + Permissions */}
            {activeFinding &&
              (() => {
                const valDisplay = formatValuationDisplay(
                  activeFinding.valuation
                );
                const keyCred = extractKeyCredential(activeFinding);
                const metricCells: Array<{
                  key: string;
                  label: string;
                  value: string;
                  highlight?: "emerald" | "rose" | "amber";
                }> = [...valDisplay.scalars.slice(0, 6)];

                const extras: Array<{
                  key: string;
                  label: string;
                  value: string;
                  highlight?: "emerald" | "rose" | "amber";
                }> = [
                  {
                    key: "_stage",
                    label: "验证阶段",
                    value: formatStageLabel(activeFinding.stage),
                    highlight:
                      activeFinding.liveness === "live" ? "emerald" : undefined,
                  },
                ];
                if (activeFinding.verifier_id) {
                  extras.push({
                    key: "_verifier",
                    label: "验证器",
                    value: activeFinding.verifier_id,
                  });
                }
                if (activeFinding.asset_id) {
                  extras.push({
                    key: "_asset",
                    label: "源资产",
                    value: `#${activeFinding.asset_id}`,
                  });
                }
                if (activeFinding.proof_traffic_id) {
                  extras.push({
                    key: "_traffic",
                    label: "流量锚点",
                    value: `#${activeFinding.proof_traffic_id}`,
                  });
                }

                for (const ex of extras) {
                  if (metricCells.length >= 4 && metricCells.length % 4 === 0)
                    break;
                  metricCells.push(ex);
                }
                const displayCells =
                  metricCells.length > 4 && metricCells.length < 8
                    ? metricCells.slice(0, 4)
                    : metricCells.slice(0, 8);
                const gridColsClass =
                  displayCells.length === 1
                    ? "grid-cols-1"
                    : displayCells.length === 2
                    ? "grid-cols-2"
                    : displayCells.length === 3
                    ? "grid-cols-3"
                    : "grid-cols-2 sm:grid-cols-4";

                return (
                  <div className="space-y-3">
                    {displayCells.length > 0 && (
                      <div
                        className={`grid ${gridColsClass} gap-px bg-hairline border border-hairline rounded-xl overflow-hidden`}
                      >
                        {displayCells.map((item) => (
                          <div
                            key={item.key}
                            className="bg-surface px-3.5 py-2.5 min-w-0"
                          >
                            <div className="text-[11px] text-ink-muted">
                              {item.label}
                            </div>
                            <div
                              className={`mt-0.5 text-[13px] font-semibold font-mono truncate ${
                                item.highlight === "emerald"
                                  ? "text-emerald-700 dark:text-emerald-300"
                                  : item.highlight === "rose"
                                  ? "text-rose-600 dark:text-rose-400"
                                  : item.highlight === "amber"
                                  ? "text-amber-700 dark:text-amber-300"
                                  : "text-ink-primary"
                              }`}
                              title={item.value}
                            >
                              {item.value}
                            </div>
                          </div>
                        ))}
                      </div>
                    )}

                    {keyCred && (
                      <div className="flex items-center justify-between gap-3 px-3.5 py-2 rounded-xl border border-emerald-500/30 bg-emerald-500/[0.05]">
                        <div className="flex items-center gap-2 min-w-0 flex-1">
                          <KeyRound className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
                          <span className="text-[11px] font-medium text-emerald-700 dark:text-emerald-300 shrink-0">
                            {keyCred.label}
                          </span>
                          <code className="font-mono text-xs text-ink-primary select-all truncate">
                            {keyCred.value}
                          </code>
                        </div>
                        <button
                          type="button"
                          onClick={() =>
                            onCopySecret(
                              `cred-${selectedFinding.id}`,
                              keyCred.value
                            )
                          }
                          className="sg-btn-secondary h-7 text-[11px] px-2.5 py-0 shrink-0"
                        >
                          {copiedKey === `cred-${selectedFinding.id}` ? (
                            <Check className="w-3 h-3 text-emerald-500" />
                          ) : (
                            <ClipboardCopy className="w-3 h-3" />
                          )}
                          <span>
                            {copiedKey === `cred-${selectedFinding.id}`
                              ? "已复制"
                              : "复制凭据"}
                          </span>
                        </button>
                      </div>
                    )}

                    {valDisplay.lists.map((listItem) => {
                      const cap = allPermsExpanded ? listItem.items.length : 10;
                      const hidden = Math.max(0, listItem.items.length - cap);
                      return (
                        <div key={listItem.key} className="space-y-1.5">
                          <div className="flex items-center justify-between text-[11.5px] text-ink-muted">
                            <span>
                              {listItem.label}（{listItem.items.length}）
                            </span>
                            {listItem.items.length > 10 && (
                              <button
                                type="button"
                                onClick={() => setAllPermsExpanded((v) => !v)}
                                className="text-[11px] hover:text-ink-primary hover:underline"
                              >
                                {allPermsExpanded
                                  ? "收起"
                                  : `展开全部 ${listItem.items.length} 项`}
                              </button>
                            )}
                          </div>
                          <div className="flex flex-wrap gap-1.5">
                            {listItem.items.slice(0, cap).map((tag) => (
                              <span
                                key={tag}
                                className="px-2 py-0.5 rounded-md bg-subtle text-ink-secondary font-mono text-[11px]"
                              >
                                {tag}
                              </span>
                            ))}
                            {hidden > 0 && (
                              <button
                                type="button"
                                onClick={() => setAllPermsExpanded(true)}
                                className="px-2 py-0.5 rounded-md bg-subtle text-ink-muted hover:text-ink-primary font-mono text-[11px]"
                              >
                                +{hidden}
                              </button>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                );
              })()}

            {/* Concise Key-Facts Report */}
            <section className="pt-4 border-t border-hairline space-y-3">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="flex items-center gap-1.5 sg-kicker">
                  <Sparkles className="w-3.5 h-3.5 text-ink-muted" />
                  <span>{findingReportMd ? "战果精简报告" : "关键结论"}</span>
                </div>
                <div className="flex items-center gap-1.5">
                  {findingReportMd && (
                    <button
                      type="button"
                      onClick={() =>
                        onCopySecret(
                          `md-${selectedFinding.id}`,
                          findingReportMd
                        )
                      }
                      className="sg-btn-secondary h-7 text-[11.5px] px-2.5 py-0"
                    >
                      {copiedKey === `md-${selectedFinding.id}` ? (
                        <Check className="w-3 h-3 text-emerald-500" />
                      ) : (
                        <ClipboardCopy className="w-3 h-3" />
                      )}
                      <span>
                        {copiedKey === `md-${selectedFinding.id}`
                          ? "已复制"
                          : "复制报告"}
                      </span>
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={findingReportBusy}
                    onClick={() => onGenerateReport(selectedFinding.id)}
                    className="sg-btn-secondary h-7 text-[11.5px] px-2.5 py-0"
                  >
                    <Sparkles className="w-3 h-3" />
                    <span>
                      {findingReportBusy
                        ? "提炼中..."
                        : findingReportMd
                        ? "重新提炼"
                        : "生成精简报告"}
                    </span>
                  </button>
                </div>
              </div>

              {findingReportMd ? (
                <div className="rounded-xl border border-hairline bg-subtle/25 px-4 py-3.5">
                  <MarkdownContent content={findingReportMd} />
                </div>
              ) : (
                <div className="rounded-xl border border-hairline bg-subtle/25 px-4 py-3.5 space-y-2.5">
                  <p className="text-[13.5px] leading-[1.7] text-ink-primary whitespace-pre-wrap break-words">
                    {distillKeySummary(selectedFinding.summary) || "暂无关键结论"}
                  </p>
                  <div className="text-[11px] text-ink-muted">
                    已自动滤除排查过程日志；点击右上角「生成精简报告」可一键输出标准四段式报告。
                  </div>
                </div>
              )}
            </section>

            {/* Technical Appendix */}
            <section className="pt-3 border-t border-hairline space-y-2.5">
              <div className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <button
                    type="button"
                    onClick={() => setEvidenceExpanded((v) => !v)}
                    className="inline-flex items-center gap-1.5 text-xs font-medium text-ink-muted hover:text-ink-primary"
                  >
                    {evidenceExpanded ? (
                      <ChevronDown className="w-3.5 h-3.5" />
                    ) : (
                      <ChevronRight className="w-3.5 h-3.5" />
                    )}
                    <span>原始证据 (evidence.json)</span>
                  </button>
                  {activeFinding?.evidence !== undefined && (
                    <button
                      type="button"
                      onClick={() =>
                        onCopySecret(
                          `ev-${selectedFinding.id}`,
                          JSON.stringify(activeFinding?.evidence ?? {}, null, 2)
                        )
                      }
                      className="text-[11px] text-ink-muted hover:text-ink-primary inline-flex items-center gap-1"
                    >
                      <ClipboardCopy className="w-3 h-3" />
                      <span>复制 JSON</span>
                    </button>
                  )}
                </div>
                {evidenceExpanded &&
                  (loadingDetail && !selectedFindingDetail ? (
                    <div className="text-xs text-ink-muted py-2">
                      正在加载完整证据...
                    </div>
                  ) : (
                    <CodeBlock
                      label="evidence.json"
                      code={JSON.stringify(
                        activeFinding?.evidence ?? {},
                        null,
                        2
                      )}
                    />
                  ))}
              </div>

              <div className="space-y-2 pt-2 border-t border-hairline">
                <div className="flex items-center justify-between gap-2">
                  <button
                    type="button"
                    onClick={() => setRetestsExpanded((v) => !v)}
                    className="inline-flex items-center gap-1.5 text-xs font-medium text-ink-muted hover:text-ink-primary"
                  >
                    {retestsExpanded ? (
                      <ChevronDown className="w-3.5 h-3.5" />
                    ) : (
                      <ChevronRight className="w-3.5 h-3.5" />
                    )}
                    <span>实测复测记录 ({retests.length})</span>
                  </button>
                  <button
                    type="button"
                    disabled={retestBusy}
                    onClick={() => {
                      setRetestsExpanded(true);
                      onRetest(selectedFinding.id);
                    }}
                    className="sg-btn-secondary h-7 text-[11px] px-2.5 py-0"
                  >
                    <Play className="w-3 h-3" />
                    <span>{retestBusy ? "复测中..." : "立即复测"}</span>
                  </button>
                </div>

                {retestsExpanded && (
                  <div className="space-y-2.5 pt-1">
                    <input
                      className="sg-input h-8 text-xs py-0 px-2.5"
                      placeholder="可选：补充复测环境、新 Cookie 或验证要点..."
                      value={retestNote}
                      onChange={(e) => onRetestNoteChange(e.target.value)}
                    />
                    {retests.length === 0 ? (
                      <div className="text-xs text-ink-muted">
                        暂无历史复测记录
                      </div>
                    ) : (
                      <div className="divide-y divide-hairline max-h-72 overflow-y-auto">
                        {retests.map((rt) => {
                          const vMeta = rt.verdict
                            ? VERDICT_META[rt.verdict]
                            : undefined;
                          return (
                            <div
                              key={rt.id}
                              className="py-2.5 first:pt-1 space-y-1.5 text-xs"
                            >
                              <div className="flex items-center justify-between gap-2 flex-wrap">
                                <div className="flex items-center gap-2 flex-wrap">
                                  <span className="font-semibold text-ink-primary">
                                    {rt.status}
                                  </span>
                                  {vMeta ? (
                                    <span
                                      className={`px-1.5 py-0.5 text-[11px] font-medium rounded border ${vMeta.cls}`}
                                    >
                                      {vMeta.label}
                                    </span>
                                  ) : rt.verdict ? (
                                    <span className="px-1.5 py-0.5 text-[11px] font-mono rounded border border-edge text-ink-secondary">
                                      {rt.verdict}
                                    </span>
                                  ) : null}
                                </div>
                                <span className="text-ink-muted tabular-nums">
                                  {formatDateTime(rt.created_at)}
                                </span>
                              </div>
                              <p className="text-ink-secondary leading-relaxed whitespace-pre-wrap break-words">
                                {rt.summary}
                              </p>
                              {hasRetestEvidence(rt.evidence) && (
                                <CodeBlock
                                  label="retest-evidence.json"
                                  code={
                                    typeof rt.evidence === "string"
                                      ? rt.evidence
                                      : JSON.stringify(rt.evidence, null, 2)
                                  }
                                />
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>
                )}
              </div>
            </section>
          </div>
        )}
      </div>
    </div>
  );
});
