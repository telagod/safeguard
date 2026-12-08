import React, { useEffect, useState } from "react";
import {
  CheckCircle2,
  Code2,
  Cpu,
  Play,
  Plus,
  Radar,
  RefreshCw,
  ShieldCheck,
  Trash2,
  XCircle,
} from "lucide-react";
import { api } from "../lib/api";
import {
  EvolutionRadarSummary,
  EvolutionSignal,
  VerificationOutcome,
  VerifierRecord,
} from "../types";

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

interface EvolutionRadarPanelProps {
  onJumpProposals?: () => void;
}

export const EvolutionRadarPanel: React.FC<EvolutionRadarPanelProps> = ({
  onJumpProposals,
}) => {
  const [radar, setRadar] = useState<EvolutionRadarSummary | null>(null);
  const [signals, setSignals] = useState<EvolutionSignal[]>([]);
  const [domainFilter, setDomainFilter] = useState("all");
  const [statusFilter, setStatusFilter] = useState("open");
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState<string | null>(null);

  const load = async () => {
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

  useEffect(() => {
    void load();
  }, [domainFilter, statusFilter]);

  const setSignalStatus = async (id: number, status: string) => {
    try {
      await api.post(`/evolution/signals/${id}/status`, { status });
      await load();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="space-y-4">
      {err && (
        <div className="p-3 rounded-lg bg-rose-500/10 border border-rose-500/30 text-xs text-rose-600 dark:text-rose-300">
          {err}
        </div>
      )}

      {/* Top Radar Telemetry */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <div className="sg-card p-4">
          <div className="text-[11px] font-medium text-[var(--text-muted)]">开放进化方向</div>
          <div className="mt-1 text-2xl font-semibold tabular-nums text-[var(--text-primary)]">
            {radar?.open_signals ?? 0}
          </div>
          <div className="mt-1 text-[11px] text-[var(--text-muted)]">
            Agent 在环自动汇聚信号
          </div>
        </div>
        <div className="sg-card p-4">
          <div className="text-[11px] font-medium text-[var(--text-muted)]">累计命中频次</div>
          <div className="mt-1 text-2xl font-semibold tabular-nums text-[var(--text-primary)]">
            {radar?.total_hits ?? 0}
          </div>
          <div className="mt-1 text-[11px] text-[var(--text-muted)]">按签名自动去重叠加</div>
        </div>
        <div className="sg-card p-4">
          <div className="text-[11px] font-medium text-[var(--text-muted)]">预计可省 Token</div>
          <div className="mt-1 text-2xl font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
            {((radar?.total_savable_tokens ?? 0) / 1000).toFixed(1)}K
          </div>
          <div className="mt-1 text-[11px] text-[var(--text-muted)]">
            固化为 Stage 2 零 Token 验证后
          </div>
        </div>
        <div className="sg-card p-4 flex flex-col justify-between">
          <div>
            <div className="text-[11px] font-medium text-[var(--text-muted)]">
              待审批 YAML 验证器
            </div>
            <div className="mt-1 text-2xl font-semibold tabular-nums text-amber-600 dark:text-amber-400">
              {radar?.pending_verifier_proposals ?? 0}
            </div>
          </div>
          {onJumpProposals && (
            <button
              onClick={onJumpProposals}
              className="mt-1 text-left text-[11px] text-emerald-600 dark:text-emerald-400 hover:underline font-medium"
            >
              前往提案队列审批 →
            </button>
          )}
        </div>
      </div>

      {/* Domain Breakdown + Filters */}
      <div className="sg-card overflow-hidden">
        <div className="px-4 py-3 border-b border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Radar className="w-4 h-4 text-emerald-500" />
            <span className="text-sm font-semibold text-[var(--text-primary)]">
              Agent 自主汇报的演进方向排行榜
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
            <button onClick={() => void load()} className="sg-btn-ghost text-xs py-1 px-2">
              <RefreshCw className={`w-3.5 h-3.5 ${loading ? "animate-spin" : ""}`} />
            </button>
          </div>
        </div>

        {signals.length === 0 ? (
          <div className="p-8 text-center text-xs text-[var(--text-muted)]">
            当前筛选条件下暂无进化信号。任务运行中遇到未命中 Stage 2 验证器、高死链率或 Agent 主动上报能力缺口时，将自动聚合展示在这里。
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-hairline)]">
            {signals.map((sig) => {
              const badge = SIGNAL_KIND_BADGE[sig.signal_kind] || {
                label: sig.signal_kind,
                cls: "bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/20",
              };
              return (
                <div
                  key={sig.id}
                  className="px-4 py-3 flex flex-col sm:flex-row sm:items-start justify-between gap-3 hover:bg-[var(--bg-subtle)]/50 transition-colors"
                >
                  <div className="space-y-1 min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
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
                      {sig.linked_proposal_id && <span>关联提案 #{sig.linked_proposal_id}</span>}
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    {sig.status !== "resolved" && (
                      <button
                        onClick={() => void setSignalStatus(sig.id, "resolved")}
                        className="sg-btn-ghost text-[11px] py-1 px-2 text-emerald-600 dark:text-emerald-400"
                        title="标记为已落地解决"
                      >
                        <CheckCircle2 className="w-3.5 h-3.5 mr-1 inline" />
                        已解决
                      </button>
                    )}
                    {sig.status !== "dismissed" && (
                      <button
                        onClick={() => void setSignalStatus(sig.id, "dismissed")}
                        className="sg-btn-ghost text-[11px] py-1 px-2 text-[var(--text-muted)]"
                        title="忽略此信号"
                      >
                        <XCircle className="w-3.5 h-3.5 mr-1 inline" />
                        忽略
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
                实时干跑测试验证器：<span className="font-mono text-sky-600 dark:text-sky-400">{testingId}</span>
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
            <div className="p-6 text-center text-xs text-[var(--text-muted)]">加载验证器列表...</div>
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
