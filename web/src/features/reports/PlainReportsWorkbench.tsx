import { memo, useMemo, useState } from "react";
import {
  Archive,
  ArrowRight,
  Check,
  CheckCircle2,
  ClipboardCopy,
  FileText,
  KeyRound,
  MessageSquare,
  Play,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Terminal,
  Trash2,
} from "lucide-react";
import { CodeBlock } from "../../components/CodeBlock";
import { SkeletonList } from "../../components/ui/Skeleton";
import { formatDateTime, formatTimeAgo, RISK_BADGE } from "../../lib/format";
import { ActionReport, VerifiedLootItem } from "../../types";
import {
  LOOT_STATUS_META,
  parseHowToSegments,
  REPORT_STATUS_META,
} from "./reportsMeta";

export const PlainReportsWorkbench = memo(function PlainReportsWorkbench({
  reports,
  counts,
  loading,
  statusFilter,
  onStatusFilterChange,
  riskFilter,
  onRiskFilterChange,
  selectedReportId,
  onSelectReport,
  refreshReportBusy,
  retestingLootFid,
  startingChatBusy,
  copiedMd,
  lootCopiedKey,
  onRefreshSelectedWithRetest,
  onRetestLootItem,
  onPatchStatus,
  onDeleteReport,
  onCopyMarkdown,
  onCopySecret,
  onJumpFinding,
  onJumpTask,
  onStartChat,
}: {
  reports: ActionReport[];
  counts: { total: number; unread: number; read: number; archived: number };
  loading: boolean;
  statusFilter: string;
  onStatusFilterChange: (s: string) => void;
  riskFilter: string;
  onRiskFilterChange: (r: string) => void;
  selectedReportId: number | null;
  onSelectReport: (id: number) => void;
  refreshReportBusy: boolean;
  retestingLootFid: number | null;
  startingChatBusy: boolean;
  copiedMd: boolean;
  lootCopiedKey: string | null;
  onRefreshSelectedWithRetest: (r: ActionReport) => void;
  onRetestLootItem: (item: VerifiedLootItem, r: ActionReport) => void;
  onPatchStatus: (r: ActionReport, status: "unread" | "read" | "archived") => void;
  onDeleteReport: (id: number) => void;
  onCopyMarkdown: (md: string) => void;
  onCopySecret: (key: string, val: string) => void;
  onJumpFinding: (fid: number) => void;
  onJumpTask?: (tid: number) => void;
  onStartChat?: (findingIds: number[], title: string) => void;
}) {
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);

  const selectedReport = useMemo(
    () => reports.find((r) => r.id === selectedReportId) || null,
    [reports, selectedReportId]
  );

  const howToSegments = useMemo(
    () => (selectedReport ? parseHowToSegments(selectedReport.how_to_use) : []),
    [selectedReport]
  );

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-12 lg:divide-x lg:divide-hairline overflow-hidden bg-surface">
      {/* Left Report Inbox */}
      <div className="lg:col-span-4 flex flex-col min-w-0 min-h-0 overflow-hidden border-b lg:border-b-0 border-hairline">
        <div className="h-10 px-3.5 border-b border-hairline bg-subtle/35 flex items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-1 overflow-x-auto no-scrollbar">
            {[
              { key: "all", label: `全部 ${counts.total}` },
              { key: "unread", label: `未读 ${counts.unread}` },
              { key: "read", label: `已读 ${counts.read}` },
              { key: "archived", label: `归档 ${counts.archived}` },
            ].map((s) => (
              <button
                key={s.key}
                type="button"
                onClick={() => onStatusFilterChange(s.key)}
                className={`h-7 px-2 rounded-md text-xs font-medium whitespace-nowrap transition-colors ${
                  statusFilter === s.key
                    ? "bg-inverse text-ink-inverse"
                    : "text-ink-muted hover:bg-surface hover:text-ink-primary"
                }`}
              >
                {s.label}
              </button>
            ))}
          </div>
          <select
            value={riskFilter}
            onChange={(e) => onRiskFilterChange(e.target.value)}
            className="sg-input h-7 py-0 px-2 text-xs w-auto shrink-0"
            aria-label="按风险等级筛选"
          >
            <option value="all">全部风险</option>
            <option value="critical">严重</option>
            <option value="high">高危</option>
            <option value="medium">中危</option>
            <option value="low">低危</option>
            <option value="info">信息</option>
          </select>
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-hairline min-h-0">
          {loading && reports.length === 0 ? (
            <div className="p-3">
              <SkeletonList rows={5} />
            </div>
          ) : reports.length === 0 ? (
            <div className="text-center py-14 px-4">
              <FileText className="w-7 h-7 text-ink-subtle mx-auto mb-2" />
              <p className="text-xs text-ink-muted">
                暂无符合条件的人话简报。任务完成时会自动生成，也可点击右上角手动生成。
              </p>
            </div>
          ) : (
            reports.map((r) => {
              const active = r.id === selectedReportId;
              const risk = RISK_BADGE[r.risk_level] || RISK_BADGE.info;
              const st = REPORT_STATUS_META[r.status] || REPORT_STATUS_META.unread;
              return (
                <button
                  key={r.id}
                  type="button"
                  onClick={() => {
                    onSelectReport(r.id);
                    setConfirmDeleteId(null);
                  }}
                  className={`w-full text-left px-4 py-3 border-l-[3px] transition-colors ${
                    active
                      ? "border-l-inverse bg-subtle/80"
                      : "border-l-transparent hover:bg-subtle/45"
                  }`}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-1.5 min-w-0">
                      {r.status === "unread" && (
                        <span className="w-2 h-2 rounded-full bg-inverse shrink-0" />
                      )}
                      <span className="font-semibold text-[13px] text-ink-primary truncate">
                        {r.title}
                      </span>
                    </div>
                    <span
                      className={`px-1.5 py-0.5 text-[10.5px] rounded border shrink-0 ${risk.cls}`}
                    >
                      {risk.label}
                    </span>
                  </div>

                  <p className="text-xs text-ink-muted line-clamp-2 mt-1">
                    {r.what_is_it}
                  </p>

                  <div className="flex items-center justify-between gap-2 mt-2 text-[11px] text-ink-muted">
                    <div className="flex items-center gap-2 flex-wrap">
                      <span className={`px-1.5 py-0.5 rounded border ${st.cls}`}>
                        {st.label}
                      </span>
                      {Array.isArray(r.loot_items) && r.loot_items.length > 0 && (
                        <span className="px-1.5 py-0.5 rounded border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium">
                          战利品 {r.loot_items.length}
                        </span>
                      )}
                      <span>资产 {r.asset_count}</span>
                      <span>发现 {r.finding_count}</span>
                    </div>
                    <span className="shrink-0 tabular-nums">
                      {formatTimeAgo(r.updated_at)}
                    </span>
                  </div>
                </button>
              );
            })
          )}
        </div>
      </div>

      {/* Right Plain-Language Reader */}
      <div className="lg:col-span-8 flex flex-col min-w-0 min-h-0 overflow-hidden">
        <div className="h-10 px-5 border-b border-hairline bg-subtle/35 flex items-center justify-between gap-2 shrink-0 text-xs text-ink-muted">
          {selectedReport ? (
            <>
              <div className="flex items-center gap-2 min-w-0 truncate">
                <span
                  className={`px-1.5 py-0.5 text-[11px] font-medium rounded border whitespace-nowrap ${
                    (RISK_BADGE[selectedReport.risk_level] || RISK_BADGE.info).cls
                  }`}
                >
                  {(RISK_BADGE[selectedReport.risk_level] || RISK_BADGE.info).label}
                </span>
                <span
                  className={`px-1.5 py-0.5 text-[11px] rounded border whitespace-nowrap ${
                    (
                      REPORT_STATUS_META[selectedReport.status] ||
                      REPORT_STATUS_META.unread
                    ).cls
                  }`}
                >
                  {
                    (
                      REPORT_STATUS_META[selectedReport.status] ||
                      REPORT_STATUS_META.unread
                    ).label
                  }
                </span>
                {selectedReport.task_id ? (
                  <span className="font-mono whitespace-nowrap">
                    任务 #{selectedReport.task_id}
                  </span>
                ) : null}
                <span className="opacity-35">·</span>
                <span className="whitespace-nowrap">
                  资产 {selectedReport.asset_count}
                </span>
                <span className="whitespace-nowrap">
                  发现 {selectedReport.finding_count}
                </span>
              </div>
              <span className="text-[11px] text-ink-muted whitespace-nowrap shrink-0 tabular-nums">
                更新于 {formatDateTime(selectedReport.updated_at)}
              </span>
            </>
          ) : (
            <span>战利品简报详情</span>
          )}
        </div>

        <div className="flex-1 overflow-y-auto p-5 sm:p-6 min-h-0">
          {!selectedReport ? (
            <div className="py-20 text-center text-ink-muted text-sm">
              请在左侧选择一份人话简报查看详情
            </div>
          ) : (
            <div className="space-y-5 min-w-0">
              <div className="flex flex-col gap-3 pb-4 border-b border-hairline">
                <h2 className="text-[18px] font-semibold tracking-[-0.015em] text-ink-primary leading-snug break-words">
                  {selectedReport.title}
                </h2>

                <div className="flex items-center gap-2 flex-wrap">
                  {onStartChat &&
                    (() => {
                      const reportFindingIds = Array.from(
                        new Set(
                          (selectedReport.loot_items ?? [])
                            .map((it) => it.finding_id)
                            .filter(
                              (id): id is number =>
                                typeof id === "number" && id > 0
                            )
                        )
                      );
                      if (reportFindingIds.length === 0) return null;
                      return (
                        <button
                          type="button"
                          disabled={startingChatBusy}
                          onClick={() =>
                            onStartChat(
                              reportFindingIds,
                              `简报战果 · ${selectedReport.title.slice(0, 26)}`
                            )
                          }
                          className="sg-btn-primary h-8 text-xs px-3 py-0"
                        >
                          <MessageSquare className="w-3.5 h-3.5" />
                          <span>
                            围绕 {reportFindingIds.length} 条战利品开启对话
                          </span>
                        </button>
                      );
                    })()}
                  <button
                    type="button"
                    disabled={refreshReportBusy}
                    onClick={() => onRefreshSelectedWithRetest(selectedReport)}
                    className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                  >
                    <RotateCcw
                      className={`w-3.5 h-3.5 ${
                        refreshReportBusy ? "animate-spin" : ""
                      }`}
                    />
                    <span>
                      {refreshReportBusy ? "复测中..." : "复测并刷新简报"}
                    </span>
                  </button>
                  {selectedReport.task_id && onJumpTask && (
                    <button
                      type="button"
                      onClick={() => onJumpTask(selectedReport.task_id!)}
                      className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                    >
                      <ArrowRight className="w-3.5 h-3.5" />
                      <span>打开任务续跑</span>
                    </button>
                  )}
                  {selectedReport.status !== "read" && (
                    <button
                      type="button"
                      onClick={() => onPatchStatus(selectedReport, "read")}
                      className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                    >
                      <CheckCircle2 className="w-3.5 h-3.5 text-emerald-500" />
                      <span>标为已读</span>
                    </button>
                  )}
                  {selectedReport.status !== "archived" && (
                    <button
                      type="button"
                      onClick={() => onPatchStatus(selectedReport, "archived")}
                      className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                    >
                      <Archive className="w-3.5 h-3.5" />
                      <span>归档</span>
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => onCopyMarkdown(selectedReport.markdown)}
                    className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                  >
                    {copiedMd ? (
                      <Check className="w-3.5 h-3.5 text-emerald-500" />
                    ) : (
                      <ClipboardCopy className="w-3.5 h-3.5" />
                    )}
                    <span>{copiedMd ? "已复制" : "复制 Markdown"}</span>
                  </button>

                  {confirmDeleteId === selectedReport.id ? (
                    <div className="inline-flex items-center gap-1 ml-auto">
                      <button
                        type="button"
                        onClick={() => {
                          onDeleteReport(selectedReport.id);
                          setConfirmDeleteId(null);
                        }}
                        className="sg-btn-danger h-8 text-xs px-2.5 py-0"
                      >
                        确认删除
                      </button>
                      <button
                        type="button"
                        onClick={() => setConfirmDeleteId(null)}
                        className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                      >
                        取消
                      </button>
                    </div>
                  ) : (
                    <button
                      type="button"
                      onClick={() => setConfirmDeleteId(selectedReport.id)}
                      className="ml-auto inline-flex items-center justify-center h-8 w-8 rounded-lg border border-hairline text-ink-muted hover:text-rose-600 hover:border-rose-500/35 hover:bg-rose-500/10 transition-colors"
                      aria-label="删除简报"
                      title="删除简报"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              </div>

              {/* Verified Plaintext Loot Section */}
              <section className="rounded-xl border border-edge bg-elevated p-4 space-y-3">
                <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
                  <div className="flex items-center gap-2 flex-wrap">
                    <ShieldCheck className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
                    <span className="text-xs font-bold uppercase tracking-wider text-ink-primary">
                      复测可用战利品（明文直出）
                    </span>
                    <span className="px-2 py-0.5 text-[11px] font-mono rounded-full bg-subtle text-ink-primary border border-hairline">
                      {(selectedReport.loot_items ?? []).length} 项
                    </span>
                  </div>
                  <span className="text-[11px] text-ink-muted">
                    凭据 / Token / 接口载荷默认完整明文直出，不掩码截断
                  </span>
                </div>

                {(selectedReport.loot_items ?? []).length === 0 ? (
                  <div className="rounded-lg border border-dashed border-edge bg-subtle/40 p-3.5 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                    <p className="text-xs text-ink-secondary leading-relaxed">
                      当前简报暂无结构化明文战利品。可点击右侧按钮实测复验 Top 候选漏洞并提取明文战利品。
                    </p>
                    <button
                      type="button"
                      disabled={refreshReportBusy}
                      onClick={() =>
                        onRefreshSelectedWithRetest(selectedReport)
                      }
                      className="sg-btn-primary text-xs px-3 py-1.5 shrink-0"
                    >
                      <RotateCcw
                        className={`w-3.5 h-3.5 ${
                          refreshReportBusy ? "animate-spin" : ""
                        }`}
                      />
                      <span>
                        {refreshReportBusy
                          ? "实测复验中..."
                          : "复测候选并生成明文战利品简报"}
                      </span>
                    </button>
                  </div>
                ) : (
                  <div className="space-y-3">
                    {(selectedReport.loot_items ?? []).map((item, idx) => {
                      const stMeta =
                        LOOT_STATUS_META[item.verify_status] ||
                        LOOT_STATUS_META.unverified;
                      const copyKey = `${selectedReport.id}-${item.finding_id ?? idx}-${idx}`;
                      const isCopied = lootCopiedKey === copyKey;
                      const isRetesting =
                        item.finding_id !== null &&
                        item.finding_id !== undefined &&
                        retestingLootFid === item.finding_id;
                      return (
                        <div
                          key={copyKey}
                          className="rounded-xl border border-hairline bg-surface p-3.5 space-y-2.5"
                        >
                          <div className="flex flex-col gap-2.5">
                            <div className="min-w-0 space-y-1">
                              <div className="flex items-center gap-1.5 flex-wrap">
                                <span
                                  className={`px-2 py-0.5 text-[11px] font-semibold rounded border whitespace-nowrap ${stMeta.cls}`}
                                >
                                  {stMeta.label}
                                </span>
                                {item.kind && (
                                  <span className="px-1.5 py-0.5 text-[11px] font-mono rounded bg-subtle text-ink-secondary whitespace-nowrap">
                                    {item.kind}
                                  </span>
                                )}
                                {item.finding_id ? (
                                  <button
                                    type="button"
                                    onClick={() =>
                                      onJumpFinding(item.finding_id!)
                                    }
                                    className="px-1.5 py-0.5 text-[11px] font-mono rounded border border-hairline text-ink-secondary hover:bg-subtle whitespace-nowrap"
                                  >
                                    #{item.finding_id}
                                  </button>
                                ) : null}
                                <span className="font-semibold text-sm text-ink-primary break-words">
                                  {item.title || "已验证战利品"}
                                </span>
                              </div>
                              {item.target && (
                                <div className="text-xs font-mono text-ink-muted break-all">
                                  目标：{item.target}
                                </div>
                              )}
                            </div>

                            <div className="flex items-center gap-1.5 flex-wrap">
                              {item.finding_id && onStartChat ? (
                                <button
                                  type="button"
                                  disabled={startingChatBusy}
                                  onClick={() =>
                                    onStartChat(
                                      [item.finding_id!],
                                      `战果深挖 · #${item.finding_id} ${(
                                        item.title || "战利品"
                                      ).slice(0, 26)}`
                                    )
                                  }
                                  className="sg-btn-primary text-xs px-2.5 py-1"
                                >
                                  <MessageSquare className="w-3 h-3" />
                                  <span>围绕此战果对话</span>
                                </button>
                              ) : null}
                              {item.finding_id ? (
                                <button
                                  type="button"
                                  disabled={isRetesting}
                                  onClick={() =>
                                    onRetestLootItem(item, selectedReport)
                                  }
                                  className="sg-btn-secondary text-xs px-2.5 py-1"
                                >
                                  <RotateCcw
                                    className={`w-3 h-3 ${
                                      isRetesting ? "animate-spin" : ""
                                    }`}
                                  />
                                  <span>
                                    {isRetesting ? "复验中..." : "立即实测复验"}
                                  </span>
                                </button>
                              ) : null}
                              {selectedReport.task_id && onJumpTask && (
                                <button
                                  type="button"
                                  onClick={() =>
                                    onJumpTask(selectedReport.task_id!)
                                  }
                                  className="sg-btn-secondary text-xs px-2.5 py-1"
                                >
                                  <ArrowRight className="w-3 h-3" />
                                  <span>回任务续跑</span>
                                </button>
                              )}
                            </div>
                          </div>

                          {item.secret_plain && (
                            <div className="space-y-1">
                              <div className="flex items-center justify-between gap-2">
                                <span className="inline-flex items-center gap-1 text-[11px] font-medium text-ink-secondary">
                                  <KeyRound className="w-3 h-3" />
                                  <span>明文凭据 / 核心载荷</span>
                                </span>
                                <button
                                  type="button"
                                  onClick={() =>
                                    onCopySecret(copyKey, item.secret_plain)
                                  }
                                  className="sg-btn-secondary h-6 text-[11px] px-2 py-0"
                                >
                                  {isCopied ? (
                                    <Check className="w-3 h-3 text-emerald-500" />
                                  ) : (
                                    <ClipboardCopy className="w-3 h-3" />
                                  )}
                                  <span>{isCopied ? "已复制" : "复制明文"}</span>
                                </button>
                              </div>
                              <pre className="p-2.5 rounded-lg font-mono text-xs bg-code text-[#F2EFE9] border border-white/10 whitespace-pre-wrap break-all select-all">
                                {item.secret_plain}
                              </pre>
                            </div>
                          )}

                          {(item.capability || item.verify_proof) && (
                            <div className="grid grid-cols-1 gap-1.5 text-xs text-ink-secondary">
                              {item.capability && (
                                <div className="break-words">
                                  <span className="font-semibold text-ink-primary">
                                    权限与能力：
                                  </span>
                                  {item.capability}
                                </div>
                              )}
                              {item.verify_proof && (
                                <div className="break-words">
                                  <span className="font-semibold text-ink-primary">
                                    实测证明：
                                  </span>
                                  <span className="font-mono text-[11px] whitespace-pre-wrap break-all">
                                    {item.verify_proof}
                                  </span>
                                </div>
                              )}
                            </div>
                          )}

                          {item.verify_cmd && (
                            <CodeBlock
                              code={item.verify_cmd}
                              label="复测 / 利用命令"
                            />
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </section>

              <section className="pt-4 border-t border-hairline">
                <div className="flex items-center gap-1.5 sg-kicker mb-2">
                  <Sparkles className="w-3.5 h-3.5" />
                  <span>概述</span>
                </div>
                <p className="text-[13.5px] text-ink-primary leading-relaxed whitespace-pre-wrap break-words">
                  {selectedReport.what_is_it || "暂无说明"}
                </p>
              </section>

              <section className="pt-4 border-t border-hairline">
                <div className="flex items-center gap-1.5 sg-kicker text-amber-600 dark:text-amber-400 mb-2">
                  <ShieldAlert className="w-3.5 h-3.5" />
                  <span>安全影响与利用能力</span>
                </div>
                <p className="text-[13.5px] text-ink-primary leading-relaxed whitespace-pre-wrap break-words">
                  {selectedReport.what_can_it_do || "暂无说明"}
                </p>
              </section>

              <section className="pt-4 border-t border-hairline space-y-3">
                <div className="flex items-center gap-1.5 sg-kicker text-emerald-600 dark:text-emerald-400">
                  <Terminal className="w-3.5 h-3.5" />
                  <span>复现与验证步骤</span>
                </div>
                {howToSegments.length === 0 ? (
                  <p className="text-xs text-ink-muted">暂无具体操作步骤</p>
                ) : (
                  howToSegments.map((seg, idx) =>
                    seg.kind === "code" ? (
                      <CodeBlock
                        key={idx}
                        code={seg.value}
                        label={seg.lang ? `命令 (${seg.lang})` : "验证命令"}
                      />
                    ) : (
                      <p
                        key={idx}
                        className="text-[13.5px] text-ink-primary leading-relaxed whitespace-pre-wrap break-words"
                      >
                        {seg.value}
                      </p>
                    )
                  )
                )}
              </section>

              <section className="pt-4 border-t border-hairline">
                <div className="flex items-center gap-1.5 sg-kicker mb-2">
                  <Play className="w-3.5 h-3.5" />
                  <span>后续处置建议</span>
                </div>
                <p className="text-[13.5px] text-ink-primary leading-relaxed whitespace-pre-wrap break-words">
                  {selectedReport.next_steps || "暂无进一步建议"}
                </p>
              </section>
            </div>
          )}
        </div>
      </div>
    </div>
  );
});
