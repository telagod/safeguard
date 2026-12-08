import React, { useEffect, useState } from "react";
import {
  ArrowUpRight,
  Check,
  CheckCircle2,
  Code2,
  Cpu,
  Loader2,
  Play,
  Plus,
  Radar,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Trash2,
  Wand2,
  X,
  XCircle,
} from "lucide-react";
import { api } from "../lib/api";
import { formatTimeAgo } from "../lib/format";
import {
  EvolutionProposal,
  EvolutionRadarSummary,
  EvolutionSignal,
  VerificationOutcome,
  VerifierRecord,
} from "../types";
import { CodeBlock } from "./CodeBlock";

const DOMAIN_OPTIONS = [
  { id: "all", label: "全部领域" },
  { id: "ai-llm", label: "AI / LLM" },
  { id: "cloud-iam", label: "Cloud / IAM" },
  { id: "web-api", label: "Web / API" },
  { id: "data-infra", label: "Data / Infra" },
  { id: "net-iot", label: "Net / IoT" },
  { id: "general", label: "通用" },
];

const SIGNAL_KIND_BADGE: Record<string, { label: string; cls: string }> = {
  unmatched_verifier: {
    label: "缺确定性验证器",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30",
  },
  retest_to_verifier: {
    label: "已提炼 YAML 草案",
    cls: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
  },
  agent_capability_gap: {
    label: "Agent 能力缺口",
    cls: "bg-sky-500/12 text-sky-700 dark:text-sky-300 border-sky-500/30",
  },
  repeated_manual_probe: {
    label: "高频重复探测",
    cls: "bg-violet-500/12 text-violet-700 dark:text-violet-300 border-violet-500/30",
  },
  high_noise_detector: {
    label: "高死链率预警",
    cls: "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/30",
  },
};

const PROPOSAL_KIND_LABEL: Record<string, string> = {
  verifier_create: "新增 YAML 验证器",
  verifier_improve: "升级 YAML 验证器",
  skill_create: "新增领域 Skill",
  skill_improve: "修补现有 Skill",
  skill_prune: "清理冗余 Skill",
  script_create: "新增复用脚本",
  script_improve: "加固复用脚本",
  script_prune: "清理僵尸脚本",
  prompt_improve: "优化提示词",
  workflow_tune: "流程调优",
};

const SAMPLE_YAML = `id: custom_gateway_key
name: Custom AI Gateway Key
domain: ai-llm
description: Checks custom OpenAI-compatible gateway key liveness and budget.
match:
  secret_regex: "sk-[A-Za-z0-9_\\\\-]{16,}"
  requires_secret: true
  requires_base_url: true
steps:
  - id: models
    method: GET
    url: "{{base_url}}/v1/models"
    headers:
      Authorization: "Bearer {{secret}}"
    timeout_secs: 8
    extract:
      first_model:
        json: "data.0.id"
classify:
  - when: "steps.models.status == 401"
    liveness: revoked
    value_tier: P3
    provider: custom_gateway
    summary: "Key rejected (HTTP 401)"
  - when: "steps.models.status == 200 && exists(extracted.first_model)"
    liveness: live
    value_tier: P1
    provider: custom_gateway
    summary: "Live gateway key with active models"
`;

interface EvolutionJobStatus {
  running: boolean;
  job_kind: string;
  phase: string;
  progress_pct: number;
  message: string;
  started_at?: number | null;
  finished_at?: number | null;
  created_count: number;
  created_ids?: number[];
  noisy_signals_pruned: number;
  hollow_skills_detected: number;
  zombie_scripts_detected: number;
  error?: string | null;
}

interface UnifiedEvolutionPanelProps {
  proposals: EvolutionProposal[];
  pendingCount: number;
  evoFilter: string;
  onEvoFilterChange: (st: string) => void;
  analyzing: boolean;
  onRunBatchAnalyze: () => Promise<void>;
  onEvoDecision: (id: number, action: "apply" | "reject") => Promise<void>;
  onProposalsMutated: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}

export const EvolutionRadarPanel: React.FC<UnifiedEvolutionPanelProps> = ({
  proposals,
  pendingCount,
  evoFilter,
  onEvoFilterChange,
  analyzing,
  onEvoDecision,
  onProposalsMutated,
  notify,
}) => {
  const [radar, setRadar] = useState<EvolutionRadarSummary | null>(null);
  const [signals, setSignals] = useState<EvolutionSignal[]>([]);
  const [domainFilter, setDomainFilter] = useState("all");
  const [statusFilter, setStatusFilter] = useState("open");
  const [loading, setLoading] = useState(true);
  const [proposingSigId, setProposingSigId] = useState<number | null>(null);
  const [decidingPropId, setDecidingPropId] = useState<number | null>(null);
  const [batchApplying, setBatchApplying] = useState(false);
  const [hygieneRunning, setHygieneRunning] = useState(false);
  const [jobStatus, setJobStatus] = useState<EvolutionJobStatus | null>(null);
  const [startingAnalyze, setStartingAnalyze] = useState(false);
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));
  const [highlightedPropId, setHighlightedPropId] = useState<number | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const wasRunningRef = React.useRef(false);

  const isJobRunning = Boolean(jobStatus?.running) || startingAnalyze || analyzing;

  const loadRadar = async () => {
    setLoading(true);
    setErr(null);
    try {
      const qs = new URLSearchParams();
      if (domainFilter !== "all") qs.set("domain", domainFilter);
      if (statusFilter !== "all") qs.set("status", statusFilter);
      const [rRes, sRes] = await Promise.all([
        api.get<EvolutionRadarSummary>("/evolution/radar"),
        api.get<{ signals: EvolutionSignal[] }>(`/evolution/signals?${qs.toString()}`),
      ]);
      setRadar(rRes);
      setSignals(sRes.signals || []);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  // Restore persisted job status on mount (survives page switches & reloads!) and poll while running
  useEffect(() => {
    let alive = true;
    const pollStatus = async () => {
      try {
        const st = await api.get<EvolutionJobStatus>("/evolution/analyze/status");
        if (!alive) return;
        const prevRunning = wasRunningRef.current;
        wasRunningRef.current = Boolean(st.running);
        setJobStatus(st);
        if (prevRunning && !st.running) {
          if (st.phase === "completed") {
            notify("success", st.message || `智能诊断完成，新生成 ${st.created_count} 条提案`);
            if (st.created_count > 0 && evoFilter !== "pending" && evoFilter !== "all") {
              onEvoFilterChange("pending");
            }
          } else if (st.phase === "failed") {
            notify("error", st.error || st.message || "智能诊断失败");
          }
          onProposalsMutated();
          void loadRadar();
        }
      } catch {
        // ignore transient poll error
      }
    };
    void pollStatus();
    const timer = setInterval(() => {
      if (wasRunningRef.current) {
        setNowSec(Math.floor(Date.now() / 1000));
        void pollStatus();
      }
    }, 1200);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, []);

  useEffect(() => {
    void loadRadar();
  }, [domainFilter, statusFilter]);

  const handleBatchAnalyze = async () => {
    setStartingAnalyze(true);
    setErr(null);
    try {
      const res = await api.post<{ started: boolean; status: EvolutionJobStatus }>(
        "/evolution/analyze/start",
        {}
      );
      wasRunningRef.current = Boolean(res.status.running);
      setJobStatus(res.status);
      setNowSec(Math.floor(Date.now() / 1000));
      if (!res.started && res.status.running) {
        notify("info", "后台智能诊断已在运行中，切换页面不会中断");
      }
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setErr(msg);
      notify("error", msg);
    } finally {
      setStartingAnalyze(false);
    }
  };

  const handleBatchApplyAll = async () => {
    setBatchApplying(true);
    setErr(null);
    try {
      const res = await api.post<{
        applied: EvolutionProposal[];
        failed: Array<{ id: number; error: string }>;
      }>("/evolution/proposals/apply-batch", { all_pending: true });
      const okCount = res.applied?.length ?? 0;
      const failCount = res.failed?.length ?? 0;
      if (okCount > 0) {
        notify(
          "success",
          `一键采纳完成：${okCount} 条提案已生效${failCount > 0 ? `（${failCount} 条失败）` : ""}`
        );
      } else if (failCount > 0) {
        notify("error", `批量采纳失败：${res.failed[0]?.error || "请检查提案内容"}`);
      } else {
        notify("info", "当前没有待采纳的提案");
      }
      onProposalsMutated();
      await loadRadar();
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setErr(msg);
      notify("error", msg);
    } finally {
      setBatchApplying(false);
    }
  };

  const handleRunHygiene = async () => {
    setHygieneRunning(true);
    setErr(null);
    try {
      const rep = await api.post<{
        noisy_signals_pruned: number;
        bloat_proposals_created: number;
        hollow_skills_detected: number;
        zombie_scripts_detected: number;
        job_status?: EvolutionJobStatus;
      }>("/evolution/hygiene", {});
      if (rep.job_status) {
        setJobStatus(rep.job_status);
      }
      notify(
        "success",
        `防膨胀体检完成：清除 ${rep.noisy_signals_pruned} 条泛化噪音信号，检出 ${rep.hollow_skills_detected} 个冗余 Skill / ${rep.zombie_scripts_detected} 个僵尸脚本（已生成 ${rep.bloat_proposals_created} 条清理提案）`
      );
      if (rep.bloat_proposals_created > 0) {
        onEvoFilterChange("pending");
      }
      onProposalsMutated();
      await loadRadar();
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setErr(msg);
      notify("error", msg);
    } finally {
      setHygieneRunning(false);
    }
  };

  const handleDecision = async (id: number, action: "apply" | "reject") => {
    setDecidingPropId(id);
    try {
      await onEvoDecision(id, action);
      await loadRadar();
    } finally {
      setDecidingPropId(null);
    }
  };

  const handleProposeFromSignal = async (sig: EvolutionSignal) => {
    setProposingSigId(sig.id);
    setErr(null);
    try {
      const res = await api.post<{ proposal: EvolutionProposal; signal: EvolutionSignal }>(
        `/evolution/signals/${sig.id}/propose`,
        {}
      );
      notify("success", `已从方向 #${sig.id} 生成提案 #${res.proposal.id}，可在上方一键采纳`);
      if (evoFilter !== "pending" && evoFilter !== "all") {
        onEvoFilterChange("pending");
      }
      setHighlightedPropId(res.proposal.id);
      onProposalsMutated();
      await loadRadar();
      setTimeout(() => {
        document
          .getElementById(`evo-prop-${res.proposal.id}`)
          ?.scrollIntoView({ behavior: "smooth", block: "center" });
      }, 180);
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setErr(msg);
      notify("error", msg);
    } finally {
      setProposingSigId(null);
    }
  };

  const handleJumpProposal = (propId: number) => {
    if (evoFilter !== "all" && !proposals.some((p) => p.id === propId)) {
      onEvoFilterChange("all");
    }
    setHighlightedPropId(propId);
    setTimeout(() => {
      document
        .getElementById(`evo-prop-${propId}`)
        ?.scrollIntoView({ behavior: "smooth", block: "center" });
    }, 120);
  };

  const setSignalStatus = async (id: number, status: string) => {
    try {
      await api.post(`/evolution/signals/${id}/status`, { status });
      await loadRadar();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="space-y-5">
      {err && (
        <div className="p-3 rounded-lg bg-rose-500/10 border border-rose-500/30 text-xs text-rose-600 dark:text-rose-300">
          {err}
        </div>
      )}

      {/* Top Closed-Loop Telemetry: Direction Radar -> Pending Proposals -> Est. Savings */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <div className="sg-card p-4">
          <div className="text-[11px] font-medium text-[var(--text-muted)]">开放进化方向</div>
          <div className="mt-1 text-2xl font-semibold tabular-nums text-[var(--text-primary)]">
            {radar?.open_signals ?? 0}
          </div>
          <div className="mt-1 text-[11px] text-[var(--text-muted)]">
            累计命中 {radar?.total_hits ?? 0} 次
          </div>
        </div>
        <div className="sg-card p-4">
          <div className="text-[11px] font-medium text-[var(--text-muted)]">待审批进化提案</div>
          <div className="mt-1 text-2xl font-semibold tabular-nums text-amber-600 dark:text-amber-400">
            {pendingCount}
          </div>
          <div className="mt-1 text-[11px] text-[var(--text-muted)]">
            采纳后自动生效并关闭来源方向
          </div>
        </div>
        <div className="sg-card p-4">
          <div className="text-[11px] font-medium text-[var(--text-muted)]">预计可省 Token</div>
          <div className="mt-1 text-2xl font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
            {((radar?.total_savable_tokens ?? 0) / 1000).toFixed(1)}K
          </div>
          <div className="mt-1 text-[11px] text-[var(--text-muted)]">
            固化为 Stage 2 零 Token 验证器后
          </div>
        </div>
        <div className="sg-card p-4 flex flex-col justify-between gap-2">
          <div className="text-[11px] font-medium text-[var(--text-muted)]">智能演进 & 防膨胀</div>
          <div className="flex flex-col gap-1.5">
            <button
              type="button"
              disabled={isJobRunning}
              onClick={() => void handleBatchAnalyze()}
              className="sg-btn-primary text-xs py-1.5 px-3 w-full justify-center"
              title="后台持久化运行全库盘点与智能诊断，切换页面不中断"
            >
              {isJobRunning ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Wand2 className="w-3.5 h-3.5" />
              )}
              <span>
                {isJobRunning
                  ? `诊断运行中 (${jobStatus?.progress_pct ?? 15}%)`
                  : "智能诊断生成提案"}
              </span>
            </button>
            <button
              type="button"
              disabled={hygieneRunning || isJobRunning}
              onClick={() => void handleRunHygiene()}
              className="sg-btn-secondary text-[11px] py-1 px-2.5 w-full justify-center"
              title="清理泛化噪音信号，并检测冗余模板 Skill 与 0 调用僵尸脚本"
            >
              {hygieneRunning ? (
                <Loader2 className="w-3 h-3 animate-spin" />
              ) : (
                <Trash2 className="w-3 h-3" />
              )}
              <span>{hygieneRunning ? "体检清理中..." : "去噪 & 防膨胀体检"}</span>
            </button>
          </div>
        </div>
      </div>

      {/* Persistent Server-Side Progress Bar & Last-Run Status (survives page switches & reloads) */}
      {jobStatus && jobStatus.phase !== "idle" && (
        <div
          className={`sg-card px-4 py-3 space-y-2 border ${
            jobStatus.running
              ? "border-emerald-500/35 bg-emerald-500/5"
              : jobStatus.phase === "failed"
              ? "border-rose-500/35 bg-rose-500/5"
              : "border-[var(--border-hairline)]"
          }`}
        >
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
            <div className="flex items-center gap-2 min-w-0">
              {jobStatus.running ? (
                <Loader2 className="w-3.5 h-3.5 text-emerald-500 animate-spin shrink-0" />
              ) : jobStatus.phase === "failed" ? (
                <XCircle className="w-3.5 h-3.5 text-rose-500 shrink-0" />
              ) : (
                <CheckCircle2 className="w-3.5 h-3.5 text-emerald-500 shrink-0" />
              )}
              <span className="font-medium text-[var(--text-primary)] truncate">
                {jobStatus.message || (jobStatus.running ? "后台智能诊断进行中..." : "已完成")}
              </span>
            </div>
            <div className="flex items-center gap-2.5 text-[11px] font-mono text-[var(--text-muted)] shrink-0">
              {jobStatus.running && jobStatus.started_at ? (
                <span className="text-emerald-600 dark:text-emerald-400 font-semibold">
                  {jobStatus.progress_pct}% · 已运行 {Math.max(1, nowSec - jobStatus.started_at)}s
                  （切页不中断）
                </span>
              ) : jobStatus.finished_at ? (
                <span>
                  {jobStatus.job_kind === "hygiene" ? "上次体检" : "上次诊断"} ·{" "}
                  {formatTimeAgo(jobStatus.finished_at)}
                </span>
              ) : null}
            </div>
          </div>
          {jobStatus.running && (
            <div className="h-1.5 w-full rounded-full bg-[var(--bg-subtle)] overflow-hidden">
              <div
                className="h-full rounded-full bg-emerald-500 transition-all duration-500 ease-out"
                style={{ width: `${Math.max(8, Math.min(100, jobStatus.progress_pct))}%` }}
              />
            </div>
          )}
        </div>
      )}

      {/* Section A: Unified Actionable Proposals Queue */}
      <div className="sg-card overflow-hidden">
        <div className="px-4 py-3 border-b border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Sparkles className="w-4 h-4 text-amber-500" />
            <span className="text-sm font-semibold text-[var(--text-primary)]">
              进化提案审批队列
            </span>
            <span className="text-[11px] font-mono text-[var(--text-muted)]">
              ({proposals.length})
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {pendingCount > 0 && (
              <button
                type="button"
                disabled={batchApplying}
                onClick={() => void handleBatchApplyAll()}
                className="sg-btn-primary text-xs py-1 px-2.5 mr-1"
                title="一键按序应用全部待审批提案并自动关闭对应雷达方向"
              >
                {batchApplying ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                ) : (
                  <CheckCircle2 className="w-3.5 h-3.5" />
                )}
                <span>
                  {batchApplying ? "批量采纳中..." : `一键全部采纳 (${pendingCount})`}
                </span>
              </button>
            )}
            {["pending", "applied", "rejected", "all"].map((st) => (
              <button
                key={st}
                type="button"
                onClick={() => onEvoFilterChange(st)}
                className={`text-xs px-2.5 py-1 rounded-md border transition-colors ${
                  evoFilter === st
                    ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                    : "border-[var(--border-hairline)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
                }`}
              >
                {st === "pending"
                  ? "待采纳"
                  : st === "applied"
                  ? "已生效"
                  : st === "rejected"
                  ? "已驳回"
                  : "全部"}
              </button>
            ))}
          </div>
        </div>

        {proposals.length === 0 ? (
          <div className="p-6 text-center text-xs text-[var(--text-muted)]">
            当前筛选条件下暂无进化提案。点击下方任意雷达方向的「生成提案」或右上角「从 Top 方向批量生成提案」，即可自动产出可审批的 YAML 验证器 / 领域 Skill。
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-hairline)]">
            {proposals.map((p) => {
              const sourceSigId =
                typeof p.evidence?.source_signal_id === "number"
                  ? p.evidence.source_signal_id
                  : typeof p.payload?.source_signal_id === "number"
                  ? p.payload.source_signal_id
                  : null;
              const isHighlighted = highlightedPropId === p.id;
              return (
                <div
                  key={p.id}
                  id={`evo-prop-${p.id}`}
                  className={`p-4 space-y-2.5 transition-colors ${
                    isHighlighted ? "bg-emerald-500/8" : ""
                  }`}
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="space-y-1 min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span
                          className={`text-[10.5px] px-1.5 py-0.5 rounded font-mono border ${
                            p.kind.endsWith("_prune")
                              ? "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/30"
                              : p.kind.startsWith("verifier_")
                              ? "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30"
                              : "bg-[var(--bg-subtle)] text-[var(--text-primary)] border-[var(--border-hairline)]"
                          }`}
                        >
                          {PROPOSAL_KIND_LABEL[p.kind] || p.kind}
                        </span>
                        {sourceSigId && (
                          <span className="text-[10.5px] px-1.5 py-0.5 rounded bg-sky-500/10 text-sky-700 dark:text-sky-300 border border-sky-500/25 font-mono">
                            来源方向 #{sourceSigId}
                          </span>
                        )}
                        <h4 className="text-xs sm:text-sm font-semibold text-[var(--text-primary)]">
                          #{p.id} {p.title}
                        </h4>
                      </div>
                      <div className="text-[11px] text-[var(--text-muted)] font-mono">
                        目标: {p.target_key} · {formatTimeAgo(p.created_at)}
                      </div>
                    </div>

                    {p.status === "pending" ? (
                      <div className="flex items-center gap-1.5 shrink-0">
                        <button
                          type="button"
                          disabled={decidingPropId === p.id}
                          onClick={() => void handleDecision(p.id, "apply")}
                          className="sg-btn-primary text-xs py-1 px-2.5"
                        >
                          <Check className="w-3.5 h-3.5" />
                          <span>采纳生效</span>
                        </button>
                        <button
                          type="button"
                          disabled={decidingPropId === p.id}
                          onClick={() => void handleDecision(p.id, "reject")}
                          className="sg-btn-secondary text-xs py-1 px-2.5"
                        >
                          <X className="w-3.5 h-3.5" />
                          <span>驳回</span>
                        </button>
                      </div>
                    ) : (
                      <span
                        className={`text-[11px] px-2 py-0.5 rounded font-mono ${
                          p.status === "applied"
                            ? "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300"
                            : "bg-[var(--bg-subtle)] text-[var(--text-muted)]"
                        }`}
                      >
                        {p.status === "applied" ? "已采纳生效" : p.status}
                      </span>
                    )}
                  </div>

                  <p className="text-xs text-[var(--text-secondary)] leading-relaxed">
                    {p.rationale}
                  </p>

                  {p.after_text ? (
                    <CodeBlock code={p.after_text} label={`变更内容 (${p.target_key})`} />
                  ) : (
                    p.kind.endsWith("_prune") &&
                    p.before_text && (
                      <CodeBlock
                        code={p.before_text.slice(0, 1200)}
                        label={`将被清理的冗余内容 (${p.target_key})`}
                      />
                    )
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Section B: Agent Evolution Direction Radar (Directly Actionable -> Proposals) */}
      <div className="sg-card overflow-hidden">
        <div className="px-4 py-3 border-b border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Radar className="w-4 h-4 text-emerald-500" />
            <span className="text-sm font-semibold text-[var(--text-primary)]">
              Agent 进化方向雷达（一键转为上方提案）
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <select
              value={domainFilter}
              onChange={(e) => setDomainFilter(e.target.value)}
              className="sg-select text-xs py-1"
            >
              {DOMAIN_OPTIONS.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.label}
                </option>
              ))}
            </select>
            <select
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value)}
              className="sg-select text-xs py-1"
            >
              <option value="open">待处理 (open)</option>
              <option value="proposed">已生成提案</option>
              <option value="resolved">已解决</option>
              <option value="dismissed">已忽略</option>
              <option value="all">全部状态</option>
            </select>
            <button
              type="button"
              onClick={() => void loadRadar()}
              className="sg-btn-ghost text-xs py-1 px-2"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${loading ? "animate-spin" : ""}`} />
            </button>
          </div>
        </div>

        {signals.length === 0 ? (
          <div className="p-8 text-center text-xs text-[var(--text-muted)]">
            当前筛选条件下暂无进化方向信号。
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-hairline)]">
            {signals.map((sig) => {
              const badge = SIGNAL_KIND_BADGE[sig.signal_kind] || {
                label: sig.signal_kind,
                cls: "bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/20",
              };
              const isBusy = proposingSigId === sig.id;
              return (
                <div
                  key={sig.id}
                  className="px-4 py-3 flex flex-col sm:flex-row sm:items-start justify-between gap-3 hover:bg-[var(--bg-subtle)]/50 transition-colors"
                >
                  <div className="space-y-1 min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-[10.5px] font-mono text-[var(--text-muted)]">
                        #{sig.id}
                      </span>
                      <span
                        className={`inline-flex items-center px-1.5 py-0.5 rounded border text-[10px] font-medium ${badge.cls}`}
                      >
                        {badge.label}
                      </span>
                      <span className="px-1.5 py-0.5 rounded bg-[var(--bg-subtle)] text-[10px] font-mono text-[var(--text-secondary)]">
                        {sig.domain}
                      </span>
                      <span className="text-xs font-semibold text-[var(--text-primary)]">
                        {sig.title}
                      </span>
                    </div>
                    {sig.detail && (
                      <div className="text-xs text-[var(--text-secondary)] leading-relaxed">
                        {sig.detail}
                      </div>
                    )}
                    {sig.suggested_direction && (
                      <div className="text-[11px] text-emerald-700 dark:text-emerald-300 font-medium">
                        建议迭代方向：{sig.suggested_direction}
                      </div>
                    )}
                    <div className="flex flex-wrap items-center gap-3 text-[10.5px] font-mono text-[var(--text-muted)]">
                      <span>命中 {sig.hit_count} 次</span>
                      {sig.est_tokens_savable > 0 && (
                        <span>可省 ~{sig.est_tokens_savable} tokens</span>
                      )}
                      {sig.sample_task_id && <span>样本任务 #{sig.sample_task_id}</span>}
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
                    {sig.linked_proposal_id ? (
                      <button
                        type="button"
                        onClick={() => handleJumpProposal(sig.linked_proposal_id!)}
                        className="inline-flex items-center gap-1 text-[11px] py-1 px-2.5 rounded-md border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium hover:bg-emerald-500/15"
                      >
                        <span>查看提案 #{sig.linked_proposal_id}</span>
                        <ArrowUpRight className="w-3 h-3" />
                      </button>
                    ) : (
                      sig.status === "open" && (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleProposeFromSignal(sig)}
                          className="sg-btn-primary text-[11px] py-1 px-2.5"
                          title="基于此方向自动合成可审批的 YAML 验证器或领域 Skill 提案"
                        >
                          {isBusy ? (
                            <Loader2 className="w-3 h-3 animate-spin" />
                          ) : (
                            <Wand2 className="w-3 h-3" />
                          )}
                          <span>{isBusy ? "生成中..." : "生成提案"}</span>
                        </button>
                      )
                    )}
                    {sig.status !== "resolved" && (
                      <button
                        type="button"
                        onClick={() => void setSignalStatus(sig.id, "resolved")}
                        className="sg-btn-ghost text-[11px] py-1 px-2 text-emerald-600 dark:text-emerald-400"
                        title="标记为已落地解决"
                      >
                        <CheckCircle2 className="w-3.5 h-3.5" />
                      </button>
                    )}
                    {sig.status !== "dismissed" && (
                      <button
                        type="button"
                        onClick={() => void setSignalStatus(sig.id, "dismissed")}
                        className="sg-btn-ghost text-[11px] py-1 px-2 text-[var(--text-muted)]"
                        title="忽略此信号"
                      >
                        <XCircle className="w-3.5 h-3.5" />
                      </button>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
};

export const VerifiersManagerPanel: React.FC = () => {
  const [verifiers, setVerifiers] = useState<VerifierRecord[]>([]);
  const [domainFilter, setDomainFilter] = useState("all");
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);
  const [yamlBody, setYamlBody] = useState(SAMPLE_YAML);
  const [saving, setSaving] = useState(false);

  // Interactive test modal state
  const [testingId, setTestingId] = useState<string | null>(null);
  const [testSecret, setTestSecret] = useState("");
  const [testBaseUrl, setTestBaseUrl] = useState("");
  const [testRunning, setTestRunning] = useState(false);
  const [testResult, setTestResult] = useState<VerificationOutcome | null>(null);

  const load = async () => {
    setLoading(true);
    setErr(null);
    try {
      const qs = domainFilter !== "all" ? `?domain=${encodeURIComponent(domainFilter)}` : "";
      const res = await api.get<{ verifiers: VerifierRecord[] }>(`/verifiers${qs}`);
      setVerifiers(res.verifiers || []);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, [domainFilter]);

  const handleToggle = async (v: VerifierRecord) => {
    try {
      await api.post(`/verifiers/${encodeURIComponent(v.id)}/toggle`, { enabled: !v.enabled });
      await load();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    }
  };

  const handleDelete = async (id: string) => {
    try {
      await api.del(`/verifiers/${encodeURIComponent(id)}`);
      await load();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    }
  };

  const handleSaveYaml = async () => {
    setSaving(true);
    setErr(null);
    try {
      await api.post("/verifiers", { yaml_body: yamlBody, enabled: true });
      setShowCreate(false);
      await load();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  const handleRunTest = async () => {
    if (!testingId) return;
    setTestRunning(true);
    setErr(null);
    setTestResult(null);
    try {
      const res = await api.post<{ outcome: VerificationOutcome }>("/verifiers/test", {
        verifier_id: testingId,
        secret: testSecret.trim() || undefined,
        base_url: testBaseUrl.trim() || undefined,
      });
      setTestResult(res.outcome);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setTestRunning(false);
    }
  };

  return (
    <div className="space-y-4">
      {err && (
        <div className="p-3 rounded-lg bg-rose-500/10 border border-rose-500/30 text-xs text-rose-600 dark:text-rose-300">
          {err}
        </div>
      )}

      <div className="sg-card overflow-hidden">
        <div className="px-4 py-3 border-b border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <ShieldCheck className="w-4 h-4 text-emerald-500" />
            <span className="text-sm font-semibold text-[var(--text-primary)]">
              纯 Rust & 声明式 YAML 领域验证器（零 Python · 零 LLM 消耗）
            </span>
            <span className="text-[11px] font-mono text-[var(--text-muted)]">
              {verifiers.length} 个已注册
            </span>
          </div>
          <div className="flex items-center gap-2">
            <select
              value={domainFilter}
              onChange={(e) => setDomainFilter(e.target.value)}
              className="sg-select text-xs py-1"
            >
              {DOMAIN_OPTIONS.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.label}
                </option>
              ))}
            </select>
            <button
              onClick={() => setShowCreate((v) => !v)}
              className="sg-btn-primary text-xs py-1.5 px-3 inline-flex items-center gap-1"
            >
              <Plus className="w-3.5 h-3.5" />
              新建 YAML 验证器
            </button>
          </div>
        </div>

        {showCreate && (
          <div className="p-4 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/40 space-y-3">
            <div className="flex items-center justify-between">
              <div className="text-xs font-semibold text-[var(--text-primary)] flex items-center gap-1.5">
                <Code2 className="w-3.5 h-3.5 text-emerald-500" />
                声明式 YAML Verifier 编辑器（保存前自动执行 Schema 与安全方法校验）
              </div>
              <button
                onClick={() => setShowCreate(false)}
                className="text-xs text-[var(--text-muted)] hover:text-[var(--text-primary)]"
              >
                收起
              </button>
            </div>
            <textarea
              value={yamlBody}
              onChange={(e) => setYamlBody(e.target.value)}
              rows={14}
              className="w-full sg-input font-mono text-xs leading-relaxed"
              spellCheck={false}
            />
            <div className="flex justify-end gap-2">
              <button
                onClick={() => setShowCreate(false)}
                className="sg-btn-ghost text-xs py-1.5 px-3"
              >
                取消
              </button>
              <button
                onClick={() => void handleSaveYaml()}
                disabled={saving}
                className="sg-btn-primary text-xs py-1.5 px-4"
              >
                {saving ? "校验并保存中..." : "校验并注册到 Stage 2"}
              </button>
            </div>
          </div>
        )}

        {testingId && (
          <div className="p-4 border-b border-[var(--border-hairline)] bg-sky-500/5 space-y-3">
            <div className="flex items-center justify-between">
              <div className="text-xs font-semibold text-[var(--text-primary)]">
                实时干跑测试验证器：
                <span className="font-mono text-sky-600 dark:text-sky-400">{testingId}</span>
              </div>
              <button
                onClick={() => {
                  setTestingId(null);
                  setTestResult(null);
                }}
                className="text-xs text-[var(--text-muted)] hover:text-[var(--text-primary)]"
              >
                关闭
              </button>
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              <input
                value={testBaseUrl}
                onChange={(e) => setTestBaseUrl(e.target.value)}
                placeholder="目标 Base URL（如 https://api.example.com）"
                className="sg-input text-xs font-mono"
              />
              <input
                value={testSecret}
                onChange={(e) => setTestSecret(e.target.value)}
                placeholder="待测 Key / Token（可选）"
                className="sg-input text-xs font-mono"
              />
            </div>
            <div className="flex items-center gap-2">
              <button
                onClick={() => void handleRunTest()}
                disabled={testRunning}
                className="sg-btn-primary text-xs py-1.5 px-3 inline-flex items-center gap-1"
              >
                <Play className="w-3.5 h-3.5" />
                {testRunning ? "探测中..." : "执行 Stage 2 探测"}
              </button>
            </div>
            {testResult && (
              <pre className="p-3 rounded-lg bg-[var(--bg-canvas)] border border-[var(--border-hairline)] text-[11px] font-mono overflow-x-auto text-[var(--text-secondary)]">
                {JSON.stringify(testResult, null, 2)}
              </pre>
            )}
          </div>
        )}

        <div className="divide-y divide-[var(--border-hairline)]">
          {loading ? (
            <div className="p-6 text-center text-xs text-[var(--text-muted)]">
              加载验证器列表...
            </div>
          ) : (
            verifiers.map((v) => (
              <div
                key={v.id}
                className="px-4 py-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3 hover:bg-[var(--bg-subtle)]/40 transition-colors"
              >
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-mono border ${
                        v.kind === "builtin"
                          ? "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 border-emerald-500/25"
                          : "bg-sky-500/10 text-sky-700 dark:text-sky-300 border-sky-500/25"
                      }`}
                    >
                      <Cpu className="w-2.5 h-2.5" />
                      {v.kind === "builtin" ? "Rust 内置" : "YAML 模板"}
                    </span>
                    <span className="px-1.5 py-0.5 rounded bg-[var(--bg-subtle)] text-[10px] font-mono text-[var(--text-secondary)]">
                      {v.domain}
                    </span>
                    <span className="text-xs font-semibold text-[var(--text-primary)]">
                      {v.name}
                    </span>
                    <span className="text-[11px] font-mono text-[var(--text-muted)]">{v.id}</span>
                  </div>
                  <div className="text-xs text-[var(--text-secondary)]">{v.description}</div>
                  <div className="flex flex-wrap items-center gap-3 text-[10.5px] font-mono text-[var(--text-muted)]">
                    <span>执行 {v.run_count} 次</span>
                    <span className="text-emerald-600 dark:text-emerald-400">
                      活体 {v.live_count}
                    </span>
                    <span>死链/无额 {v.dead_count}</span>
                    {v.avg_latency_ms > 0 && <span>均值 {v.avg_latency_ms}ms</span>}
                    <span>来源 {v.source}</span>
                  </div>
                </div>

                <div className="flex items-center gap-1.5 shrink-0">
                  <button
                    onClick={() => {
                      setTestingId(v.id);
                      setTestResult(null);
                    }}
                    className="sg-btn-ghost text-[11px] py-1 px-2"
                    title="在线干跑测试"
                  >
                    <Play className="w-3 h-3 mr-1 inline" />
                    测试
                  </button>
                  <button
                    onClick={() => void handleToggle(v)}
                    className={`text-[11px] py-1 px-2.5 rounded-md border font-medium transition-colors ${
                      v.enabled
                        ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                        : "border-[var(--border-hairline)] text-[var(--text-muted)]"
                    }`}
                  >
                    {v.enabled ? "已启用" : "已停用"}
                  </button>
                  {v.kind !== "builtin" && (
                    <button
                      onClick={() => void handleDelete(v.id)}
                      className="sg-btn-ghost text-[11px] py-1 px-2 text-rose-500 hover:text-rose-600"
                      title="删除自定义 YAML 验证器"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
};
