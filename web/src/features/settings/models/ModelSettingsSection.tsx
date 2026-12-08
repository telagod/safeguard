import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  Activity,
  Check,
  ChevronDown,
  ChevronUp,
  Cpu,
  Plus,
  RefreshCw,
} from "lucide-react";
import { api } from "../../../lib/api";
import { formatNumber } from "../../../lib/format";
import { LlmHealthState, LlmProfile, LlmProfilesResponse } from "../../../types";
import {
  emptyDraft,
  ModelEditorDraft,
  parseEfforts,
  parseModalities,
  profileToDraft,
  PROTOCOL_LABELS,
  serializeEfforts,
} from "./modelPresets";
import { ModelProbeResult, ModelProfileEditor } from "./ModelProfileEditor";

export function ModelSettingsSection({
  onRefreshGlobal,
  notify,
}: {
  onRefreshGlobal: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [profiles, setProfiles] = useState<LlmProfile[]>([]);
  const [healthMap, setHealthMap] = useState<Record<number, LlmHealthState>>({});
  const [budgetInfo, setBudgetInfo] = useState({
    daily_token_budget: 0,
    today_total: 0,
  });
  const [budgetInput, setBudgetInput] = useState("0");

  const [expandedKey, setExpandedKey] = useState<number | "new" | null>(null);
  const [draft, setDraft] = useState<ModelEditorDraft>(() => emptyDraft(false));
  const [remoteModels, setRemoteModels] = useState<string[]>([]);
  const [fetchingModels, setFetchingModels] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testingKey, setTestingKey] = useState<number | "draft" | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);
  const [probeResult, setProbeResult] = useState<ModelProbeResult | null>(null);

  const loadModels = useCallback(async () => {
    try {
      const [pRes, bRes] = await Promise.all([
        api.get<LlmProfilesResponse>("/llm/profiles"),
        api.get<{ daily_token_budget: number; today_total: number }>(
          "/tokens/budget"
        ),
      ]);
      const items = pRes.items || [];
      setProfiles(items);
      const hm: Record<number, LlmHealthState> = {};
      for (const [pid, st] of pRes.health || []) {
        hm[pid] = st;
      }
      setHealthMap(hm);
      setBudgetInfo(bRes);
      setBudgetInput(String(bRes.daily_token_budget || 0));
    } catch (e) {
      notify("error", e instanceof Error ? e.message : "加载模型列表失败");
    }
  }, [notify]);

  useEffect(() => {
    void loadModels();
  }, [loadModels]);

  const toggleEditRow = (p: LlmProfile) => {
    if (expandedKey === p.id) {
      setExpandedKey(null);
      return;
    }
    setExpandedKey(p.id);
    setDraft(profileToDraft(p));
    setRemoteModels([]);
    setProbeResult(null);
    setConfirmDeleteId(null);
  };

  const openCreateCard = () => {
    setExpandedKey("new");
    setDraft(emptyDraft(profiles.length === 0));
    setRemoteModels([]);
    setProbeResult(null);
    setConfirmDeleteId(null);
  };

  const handleFetchModels = async () => {
    setFetchingModels(true);
    try {
      const res = await api.post<{ models: string[] }>("/llm/models", {
        profile_id: draft.id,
        format: draft.format,
        base_url: draft.base_url,
        proxy: draft.proxy,
        model: draft.model,
        api_key: draft.api_key || undefined,
      });
      const list = res.models || [];
      setRemoteModels(list);
      notify("success", `拉取到 ${list.length} 个可用模型`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "拉取模型失败");
    } finally {
      setFetchingModels(false);
    }
  };

  const handleTest = async (profileId?: number) => {
    setTestingKey(profileId ?? "draft");
    if (!profileId) setProbeResult(null);
    try {
      const orig = draft.id
        ? profiles.find((x) => x.id === draft.id)
        : undefined;
      const payload = profileId
        ? { profile_id: profileId }
        : {
            profile_id: draft.id,
            format: draft.format,
            base_url: draft.base_url,
            proxy: draft.proxy,
            model: draft.model,
            api_key: draft.api_key || undefined,
            max_tokens: draft.max_tokens > 0 ? draft.max_tokens : undefined,
            reasoning_effort: draft.reasoning_enabled
              ? draft.reasoning_effort
              : "",
            input_modalities_json: JSON.stringify(draft.input_modalities),
            reasoning_efforts_json: draft.reasoning_enabled
              ? serializeEfforts(draft.reasoning_rows)
              : "",
            extra_headers_json: orig?.extra_headers_json,
            extra_body_json: orig?.extra_body_json,
          };
      const res = await api.post<ModelProbeResult>("/llm/test", payload);
      if (!profileId) setProbeResult(res);
      if (res.ok) {
        notify(
          "success",
          `连通正常 (${res.latency_ms}ms): ${res.reply || "OK"}`
        );
      } else {
        notify("error", res.error || "连接失败");
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : "测试请求失败";
      if (!profileId) setProbeResult({ ok: false, error: msg });
      notify("error", msg);
    } finally {
      setTestingKey(null);
    }
  };

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      const orig = draft.id
        ? profiles.find((x) => x.id === draft.id)
        : undefined;
      const payload = {
        id: draft.id,
        name: draft.name.trim(),
        format: draft.format,
        base_url: draft.base_url.trim(),
        proxy: draft.proxy.trim(),
        model: draft.model.trim(),
        api_key: draft.api_key.trim(),
        context_window_k: Math.max(
          4,
          Math.round(Number(draft.context_window_k) || 128)
        ),
        max_tokens: Math.max(0, Math.round(Number(draft.max_tokens) || 0)),
        is_default: draft.is_default,
        streaming: draft.streaming,
        input_modalities_json: JSON.stringify(draft.input_modalities),
        reasoning_effort: draft.reasoning_enabled ? draft.reasoning_effort : "",
        reasoning_efforts_json: draft.reasoning_enabled
          ? serializeEfforts(draft.reasoning_rows)
          : "",
        rate_per_second: orig?.rate_per_second ?? 0,
        rate_per_minute: orig?.rate_per_minute ?? 0,
        max_tokens_field: orig?.max_tokens_field ?? "",
        session_header_key: orig?.session_header_key ?? "",
        priority: orig?.priority ?? 10,
        pool_exclude: orig?.pool_exclude ?? false,
        error_rules_json: orig?.error_rules_json ?? "[]",
        timeout_secs: orig?.timeout_secs ?? 180,
        temperature: orig?.temperature ?? null,
        prompt_cache_mode: orig?.prompt_cache_mode ?? "auto",
        extra_headers_json: orig?.extra_headers_json ?? "{}",
        extra_body_json: orig?.extra_body_json ?? "{}",
      };
      await api.post("/llm/profiles", payload);
      notify("success", `已保存模型配置「${draft.name.trim()}」`);
      setExpandedKey(null);
      await loadModels();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存模型配置失败");
    } finally {
      setSaving(false);
    }
  };

  const handleActivate = async (id: number) => {
    try {
      await api.post(`/llm/profiles/${id}/activate`, {});
      notify("success", "已切换默认主模型");
      await loadModels();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "切换失败");
    }
  };

  const handleDelete = async (id: number) => {
    try {
      await api.del(`/llm/profiles/${id}`);
      notify("success", "已删除模型配置");
      setConfirmDeleteId(null);
      if (expandedKey === id) setExpandedKey(null);
      await loadModels();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除失败");
    }
  };

  const handleResetHealth = async () => {
    try {
      await api.post("/llm/health/reset", {});
      notify("success", "已重置所有模型熔断状态");
      await loadModels();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "重置失败");
    }
  };

  const handleSaveBudget = async () => {
    try {
      const val = Math.max(0, Number(budgetInput) || 0);
      const res = await api.post<{
        daily_token_budget: number;
        today_total: number;
      }>("/tokens/budget", { daily_token_budget: val });
      setBudgetInfo(res);
      notify("success", "每日 Token 预算已更新");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存预算失败");
    }
  };

  const nowSecs = Math.floor(Date.now() / 1000);

  return (
    <div className="sg-card p-4 sm:p-5 space-y-4 min-w-0">
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
        <div className="min-w-0">
          <h2 className="text-base font-bold text-ink-primary flex items-center gap-2">
            <Cpu className="w-4 h-4 text-ink-secondary" />
            <span>大模型配置与负载均衡池 ({profiles.length})</span>
          </h2>
          <p className="text-xs text-ink-muted mt-0.5">
            接入端点、上下文与输出上限、多模态输入（文本/图片）与推理思考档位；按行展开编辑。
          </p>
        </div>
        <div className="flex items-center gap-2 flex-wrap shrink-0">
          <button
            type="button"
            onClick={() => void handleResetHealth()}
            className="sg-btn-secondary text-xs"
          >
            <RefreshCw className="w-3.5 h-3.5" />
            <span>重置熔断</span>
          </button>
          <button
            type="button"
            onClick={openCreateCard}
            className="sg-btn-primary text-xs"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>添加模型配置</span>
          </button>
        </div>
      </div>

      {/* Inline Create Card */}
      {expandedKey === "new" && (
        <div className="p-4 rounded-xl border border-edge-strong bg-subtle/60 min-w-0">
          <div className="flex items-center justify-between gap-2">
            <span className="text-sm font-bold text-ink-primary">
              新增模型配置
            </span>
            <button
              type="button"
              onClick={() => setExpandedKey(null)}
              className="text-xs text-ink-muted hover:underline"
            >
              收起
            </button>
          </div>
          <ModelProfileEditor
            draft={draft}
            onChange={setDraft}
            remoteModels={remoteModels}
            fetchingModels={fetchingModels}
            saving={saving}
            testingDraft={testingKey === "draft"}
            probeResult={probeResult}
            onFetchModels={() => void handleFetchModels()}
            onTestDraft={() => void handleTest(undefined)}
            onSave={(e) => void handleSave(e)}
            onCancel={() => setExpandedKey(null)}
            onClearProbe={() => setProbeResult(null)}
          />
        </div>
      )}

      {/* Provider/Model Rows */}
      {profiles.length === 0 && expandedKey !== "new" ? (
        <div className="py-10 text-center border border-dashed border-hairline rounded-xl text-xs text-ink-muted">
          暂无模型配置，点击「添加模型配置」接入 OpenAI / Claude / DeepSeek /
          Gemini / 本地模型
        </div>
      ) : (
        <div className="space-y-2.5">
          {profiles.map((p) => {
            const expanded = expandedKey === p.id;
            const h = healthMap[p.id];
            const isOpen = h && h.open_until > nowSecs;
            const coolLeft = isOpen ? Math.max(1, h.open_until - nowSecs) : 0;
            const mods = parseModalities(p.input_modalities_json);
            const efforts = parseEfforts(p.reasoning_efforts_json);
            const hasThink =
              efforts !== null ||
              (Boolean(p.reasoning_effort) && p.reasoning_effort !== "off");

            return (
              <div
                key={p.id}
                className={`p-3.5 rounded-xl border transition-colors min-w-0 ${
                  expanded || p.is_default
                    ? "border-edge-strong bg-subtle"
                    : "border-hairline bg-surface"
                }`}
              >
                <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2.5 min-w-0">
                  <div className="min-w-0 space-y-1">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      <span
                        className={`w-2 h-2 rounded-full shrink-0 ${
                          isOpen
                            ? "bg-rose-500"
                            : h && h.fails > 0
                            ? "bg-amber-500"
                            : "bg-emerald-500"
                        }`}
                      />
                      <span className="font-semibold text-sm text-ink-primary truncate">
                        {p.name}
                      </span>
                      {p.is_default && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-inverse text-ink-inverse font-medium">
                          默认主模型
                        </span>
                      )}
                      <span className="px-1.5 py-0.5 text-[10px] rounded bg-hover text-ink-secondary font-mono">
                        {PROTOCOL_LABELS[p.format] || p.format}
                      </span>
                      {mods.includes("image") && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                          多模态·图片
                        </span>
                      )}
                      {hasThink && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-hover text-ink-primary font-mono">
                          思考:{p.reasoning_effort || "已启用"}
                        </span>
                      )}
                      {isOpen && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-rose-500/15 text-rose-700 dark:text-rose-300">
                          冷却 {coolLeft}s
                        </span>
                      )}
                    </div>

                    <div className="text-xs text-ink-muted flex items-center gap-2 flex-wrap">
                      <span className="font-mono text-ink-primary truncate">
                        {p.model}
                      </span>
                      <span>·</span>
                      <span className="tabular-nums">
                        {p.context_window_k}K 上下文 /{" "}
                        {p.max_tokens > 0 ? p.max_tokens : "自动"} 输出
                      </span>
                      <span>·</span>
                      <span className="truncate">
                        {p.base_url || "官方默认端点"} · 密钥{" "}
                        {p.api_key_hint || "未设置"}
                      </span>
                    </div>
                  </div>

                  <div className="flex items-center gap-1.5 flex-wrap shrink-0">
                    {!p.is_default && (
                      <button
                        type="button"
                        onClick={() => void handleActivate(p.id)}
                        className="sg-btn-secondary text-xs px-2.5 py-1"
                      >
                        <Check className="w-3 h-3" />
                        <span>设为默认</span>
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={testingKey === p.id}
                      onClick={() => void handleTest(p.id)}
                      className="sg-btn-secondary text-xs px-2.5 py-1"
                    >
                      <Activity className="w-3 h-3" />
                      <span>{testingKey === p.id ? "测试中" : "测试连通"}</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => toggleEditRow(p)}
                      className="sg-btn-secondary text-xs px-2.5 py-1"
                    >
                      {expanded ? (
                        <ChevronUp className="w-3 h-3" />
                      ) : (
                        <ChevronDown className="w-3 h-3" />
                      )}
                      <span>{expanded ? "收起" : "编辑"}</span>
                    </button>
                    {confirmDeleteId === p.id ? (
                      <div className="inline-flex items-center gap-1">
                        <button
                          type="button"
                          onClick={() => void handleDelete(p.id)}
                          className="px-2 py-1 rounded-lg bg-rose-600 text-white text-xs font-medium"
                        >
                          确认
                        </button>
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteId(null)}
                          className="sg-btn-secondary text-xs px-2 py-1"
                        >
                          取消
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        onClick={() => setConfirmDeleteId(p.id)}
                        className="sg-btn-danger text-xs px-2.5 py-1"
                      >
                        删除
                      </button>
                    )}
                  </div>
                </div>

                {expanded && (
                  <ModelProfileEditor
                    draft={draft}
                    onChange={setDraft}
                    remoteModels={remoteModels}
                    fetchingModels={fetchingModels}
                    saving={saving}
                    testingDraft={testingKey === "draft"}
                    probeResult={probeResult}
                    onFetchModels={() => void handleFetchModels()}
                    onTestDraft={() => void handleTest(undefined)}
                    onSave={(e) => void handleSave(e)}
                    onCancel={() => setExpandedKey(null)}
                    onClearProbe={() => setProbeResult(null)}
                  />
                )}
              </div>
            );
          })}
        </div>
      )}

      {/* Compact Daily Token Budget Footer */}
      <div className="pt-3 border-t border-hairline flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2 text-xs">
        <div className="text-ink-muted">
          今日已消耗 Token：
          <span className="font-mono font-semibold text-ink-primary ml-1 tabular-nums">
            {formatNumber(budgetInfo.today_total)}
          </span>
          <span className="ml-2">(设为 0 表示不限制每日预算)</span>
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          <input
            type="number"
            min={0}
            className="sg-input py-1 px-2 text-xs w-32 font-mono tabular-nums"
            value={budgetInput}
            onChange={(e) => setBudgetInput(e.target.value)}
          />
          <button
            type="button"
            onClick={() => void handleSaveBudget()}
            className="sg-btn-secondary text-xs px-2.5 py-1"
          >
            更新每日预算
          </button>
        </div>
      </div>
    </div>
  );
}
