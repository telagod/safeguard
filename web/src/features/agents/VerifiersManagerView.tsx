import React, { useEffect, useState } from "react";
import { Code2, Cpu, Play, Plus, ShieldCheck, Trash2 } from "lucide-react";
import { api } from "../../lib/api";
import { VerificationOutcome, VerifierRecord } from "../../types";
import { DOMAIN_OPTIONS } from "./EvolutionRadarView";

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

export const VerifiersManagerView: React.FC = () => {
  const [verifiers, setVerifiers] = useState<VerifierRecord[]>([]);
  const [domainFilter, setDomainFilter] = useState("all");
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);
  const [yamlBody, setYamlBody] = useState(SAMPLE_YAML);
  const [saving, setSaving] = useState(false);

  const [testingId, setTestingId] = useState<string | null>(null);
  const [testSecret, setTestSecret] = useState("");
  const [testBaseUrl, setTestBaseUrl] = useState("");
  const [testRunning, setTestRunning] = useState(false);
  const [testResult, setTestResult] = useState<VerificationOutcome | null>(null);

  const load = async () => {
    setLoading(true);
    setErr(null);
    try {
      const qs =
        domainFilter !== "all" ? `?domain=${encodeURIComponent(domainFilter)}` : "";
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
      await api.post(`/verifiers/${encodeURIComponent(v.id)}/toggle`, {
        enabled: !v.enabled,
      });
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
        <div className="px-4 py-3 border-b border-hairline flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <ShieldCheck className="w-4 h-4 text-emerald-500" />
            <span className="text-sm font-semibold text-ink-primary">
              纯 Rust &amp; 声明式 YAML 领域验证器（零 Python · 零 LLM 消耗）
            </span>
            <span className="text-[11px] font-mono text-ink-muted">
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
              type="button"
              onClick={() => setShowCreate((v) => !v)}
              className="sg-btn-primary text-xs py-1.5 px-3 inline-flex items-center gap-1"
            >
              <Plus className="w-3.5 h-3.5" />
              新建 YAML 验证器
            </button>
          </div>
        </div>

        {showCreate && (
          <div className="p-4 border-b border-hairline bg-subtle/40 space-y-3">
            <div className="flex items-center justify-between">
              <div className="text-xs font-semibold text-ink-primary flex items-center gap-1.5">
                <Code2 className="w-3.5 h-3.5 text-emerald-500" />
                声明式 YAML Verifier 编辑器（保存前自动执行 Schema 与安全方法校验）
              </div>
              <button
                type="button"
                onClick={() => setShowCreate(false)}
                className="text-xs text-ink-muted hover:text-ink-primary"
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
                type="button"
                onClick={() => setShowCreate(false)}
                className="sg-btn-ghost text-xs py-1.5 px-3"
              >
                取消
              </button>
              <button
                type="button"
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
          <div className="p-4 border-b border-hairline bg-sky-500/5 space-y-3">
            <div className="flex items-center justify-between">
              <div className="text-xs font-semibold text-ink-primary">
                实时干跑测试验证器：
                <span className="font-mono text-sky-600 dark:text-sky-400">
                  {testingId}
                </span>
              </div>
              <button
                type="button"
                onClick={() => {
                  setTestingId(null);
                  setTestResult(null);
                }}
                className="text-xs text-ink-muted hover:text-ink-primary"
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
                type="button"
                onClick={() => void handleRunTest()}
                disabled={testRunning}
                className="sg-btn-primary text-xs py-1.5 px-3 inline-flex items-center gap-1"
              >
                <Play className="w-3.5 h-3.5" />
                {testRunning ? "探测中..." : "执行 Stage 2 探测"}
              </button>
            </div>
            {testResult && (
              <pre className="p-3 rounded-lg bg-canvas border border-hairline text-[11px] font-mono overflow-x-auto text-ink-secondary">
                {JSON.stringify(testResult, null, 2)}
              </pre>
            )}
          </div>
        )}

        <div className="divide-y divide-hairline">
          {loading ? (
            <div className="p-6 text-center text-xs text-ink-muted">
              加载验证器列表...
            </div>
          ) : (
            verifiers.map((v) => (
              <div
                key={v.id}
                className="px-4 py-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3 hover:bg-subtle/40 transition-colors"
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
                    <span className="px-1.5 py-0.5 rounded bg-subtle text-[10px] font-mono text-ink-secondary">
                      {v.domain}
                    </span>
                    <span className="text-xs font-semibold text-ink-primary">
                      {v.name}
                    </span>
                    <span className="text-[11px] font-mono text-ink-muted">{v.id}</span>
                  </div>
                  <div className="text-xs text-ink-secondary">{v.description}</div>
                  <div className="flex flex-wrap items-center gap-3 text-[10.5px] font-mono text-ink-muted">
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
                    type="button"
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
                    type="button"
                    onClick={() => void handleToggle(v)}
                    className={`text-[11px] py-1 px-2.5 rounded-md border font-medium transition-colors ${
                      v.enabled
                        ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                        : "border-hairline text-ink-muted"
                    }`}
                  >
                    {v.enabled ? "已启用" : "已停用"}
                  </button>
                  {v.kind !== "builtin" && (
                    <button
                      type="button"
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
