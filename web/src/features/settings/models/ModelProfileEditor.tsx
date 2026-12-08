import { FormEvent, useMemo, useState } from "react";
import { Activity, Eye, EyeOff, Save, Trash2 } from "lucide-react";
import {
  ALL_REASONING_LEVELS,
  baseUrlPlaceholder,
  INITIAL_REASONING_ROWS,
  Modality,
  ModelEditorDraft,
  PROVIDER_PRESETS,
  ProviderPreset,
  ReasoningLevel,
  resolveEndpointPreview,
} from "./modelPresets";

export interface ModelProbeResult {
  ok: boolean;
  latency_ms?: number;
  reply?: string;
  usage?: {
    input_tokens: number;
    output_tokens: number;
    cache_read_tokens: number;
  };
  error?: string;
}

export function ModelProfileEditor({
  draft,
  onChange,
  remoteModels,
  fetchingModels,
  saving,
  testingDraft,
  probeResult,
  onFetchModels,
  onTestDraft,
  onSave,
  onCancel,
  onClearProbe,
}: {
  draft: ModelEditorDraft;
  onChange: React.Dispatch<React.SetStateAction<ModelEditorDraft>>;
  remoteModels: string[];
  fetchingModels: boolean;
  saving: boolean;
  testingDraft: boolean;
  probeResult: ModelProbeResult | null;
  onFetchModels: () => void;
  onTestDraft: () => void;
  onSave: (e: FormEvent) => void;
  onCancel: () => void;
  onClearProbe: () => void;
}) {
  const [showKey, setShowKey] = useState(false);
  const [remoteFilter, setRemoteFilter] = useState("");

  const reasoningError = useMemo(() => {
    if (!draft.reasoning_enabled) return null;
    if (!draft.reasoning_rows.some((r) => r.level !== "off")) {
      return "至少需要保留一个非 off 的思考档位";
    }
    if (draft.reasoning_rows.some((r) => r.level !== "off" && !r.wire.trim())) {
      return "非 off 思考档位的 API 参数值不能为空";
    }
    return null;
  }, [draft.reasoning_enabled, draft.reasoning_rows]);

  const filteredRemote = useMemo(() => {
    const q = remoteFilter.trim().toLowerCase();
    if (!q) return remoteModels;
    return remoteModels.filter((m) => m.toLowerCase().includes(q));
  }, [remoteModels, remoteFilter]);

  const applyPreset = (preset: ProviderPreset) => {
    const isPresetOrBlank =
      !draft.model.trim() ||
      PROVIDER_PRESETS.some((pr) => pr.suggested_model === draft.model.trim());
    onChange((prev) => ({
      ...prev,
      name: prev.name.trim() ? prev.name : preset.key,
      format: preset.format,
      base_url: preset.base_url,
      model: isPresetOrBlank ? preset.suggested_model : prev.model,
      context_window_k: preset.context_window_k,
      max_tokens: preset.max_tokens,
      input_modalities: [...preset.input_modalities],
      reasoning_enabled: preset.reasoning_enabled,
      reasoning_effort: preset.reasoning_effort,
      reasoning_rows: preset.reasoning_enabled
        ? INITIAL_REASONING_ROWS.map((r) => ({ ...r }))
        : [],
    }));
    onClearProbe();
  };

  const toggleModality = (mod: Modality, checked: boolean) => {
    onChange((prev) => {
      const next = (["text", "image"] as const).filter((m) =>
        m === mod ? checked : prev.input_modalities.includes(m)
      );
      if (next.length === 0) return prev;
      return { ...prev, input_modalities: next };
    });
  };

  const toggleReasoning = (on: boolean) => {
    onChange((prev) => {
      if (!on) {
        return {
          ...prev,
          reasoning_enabled: false,
          reasoning_effort: "",
          reasoning_rows: [],
        };
      }
      const rows =
        prev.reasoning_rows.length > 0
          ? prev.reasoning_rows
          : INITIAL_REASONING_ROWS.map((r) => ({ ...r }));
      return {
        ...prev,
        reasoning_enabled: true,
        reasoning_rows: rows,
        reasoning_effort: prev.reasoning_effort || "medium",
      };
    });
  };

  const addReasoningRow = () => {
    const used = new Set(draft.reasoning_rows.map((r) => r.level));
    const nextLvl = ALL_REASONING_LEVELS.find((l) => !used.has(l));
    if (!nextLvl) return;
    onChange((prev) => ({
      ...prev,
      reasoning_rows: [
        ...prev.reasoning_rows,
        { level: nextLvl, wire: nextLvl === "off" ? "" : nextLvl },
      ],
    }));
  };

  return (
    <form
      onSubmit={onSave}
      className="mt-3 pt-3 border-t border-hairline space-y-4 min-w-0"
    >
      {/* Quick Presets */}
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="text-[11px] text-ink-muted mr-1">快捷预设：</span>
        {PROVIDER_PRESETS.map((pr) => (
          <button
            key={pr.key}
            type="button"
            onClick={() => applyPreset(pr)}
            className="px-2 py-0.5 rounded-md border border-hairline bg-elevated hover:border-edge-strong text-[11px] font-medium text-ink-primary transition-colors"
          >
            {pr.label}
          </button>
        ))}
      </div>

      {/* Name & Protocol */}
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div className="min-w-0">
          <label className="block text-xs font-medium text-ink-secondary mb-1">
            配置名称 *
          </label>
          <input
            className="sg-input text-xs"
            placeholder="例: deepseek / claude"
            value={draft.name}
            onChange={(e) => onChange({ ...draft, name: e.target.value })}
            required
          />
        </div>
        <div className="min-w-0">
          <label className="block text-xs font-medium text-ink-secondary mb-1">
            接口协议
          </label>
          <select
            className="sg-input text-xs"
            value={draft.format}
            onChange={(e) =>
              onChange({
                ...draft,
                format: e.target.value as
                  | "openai"
                  | "anthropic"
                  | "openai-responses",
              })
            }
          >
            <option value="openai">OpenAI Chat Completions</option>
            <option value="anthropic">Anthropic Messages</option>
            <option value="openai-responses">OpenAI Responses API</option>
          </select>
        </div>
      </div>

      {/* Base URL & API Key */}
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div className="min-w-0">
          <label className="block text-xs font-medium text-ink-secondary mb-1">
            API Base URL
          </label>
          <input
            className="sg-input font-mono text-xs"
            placeholder={baseUrlPlaceholder(draft.format)}
            value={draft.base_url}
            onChange={(e) => onChange({ ...draft, base_url: e.target.value })}
          />
          <div className="mt-1 text-[11px] font-mono text-ink-muted break-all">
            {resolveEndpointPreview(draft.format, draft.base_url)}
          </div>
        </div>
        <div className="min-w-0">
          <label className="block text-xs font-medium text-ink-secondary mb-1">
            API 密钥{" "}
            {draft.id && draft.api_key_hint
              ? `(已保存 ${draft.api_key_hint})`
              : ""}
          </label>
          <div className="relative">
            <input
              type={showKey ? "text" : "password"}
              autoComplete="new-password"
              className="sg-input font-mono text-xs pr-9"
              placeholder={
                draft.id && draft.api_key_hint
                  ? `${draft.api_key_hint} · 留空保留已保存密钥`
                  : "sk-..."
              }
              value={draft.api_key}
              onChange={(e) => {
                onChange({ ...draft, api_key: e.target.value });
                if (!e.target.value) setShowKey(false);
              }}
            />
            {draft.api_key.length > 0 && (
              <button
                type="button"
                onClick={() => setShowKey((v) => !v)}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 text-ink-muted hover:text-ink-primary"
                aria-label={showKey ? "隐藏密钥" : "显示密钥"}
              >
                {showKey ? (
                  <EyeOff className="w-3.5 h-3.5" />
                ) : (
                  <Eye className="w-3.5 h-3.5" />
                )}
              </button>
            )}
          </div>
        </div>
      </div>

      {/* Model ID + Fetch Models */}
      <div>
        <div className="flex flex-wrap items-center justify-between gap-2 mb-1">
          <label className="text-xs font-medium text-ink-secondary">
            模型 ID *
          </label>
          <button
            type="button"
            disabled={fetchingModels}
            onClick={onFetchModels}
            className="text-xs text-ink-primary hover:underline"
          >
            {fetchingModels ? "拉取中..." : "获取可用模型"}
          </button>
        </div>
        <input
          className="sg-input font-mono text-xs"
          placeholder="gpt-4o / claude-sonnet-4-20250514 / deepseek-chat"
          value={draft.model}
          onChange={(e) => onChange({ ...draft, model: e.target.value })}
          required
        />
        {remoteModels.length > 0 && (
          <div className="mt-2 p-2.5 rounded-lg border border-hairline bg-elevated space-y-2">
            {remoteModels.length > 10 && (
              <input
                type="search"
                className="sg-input py-1 text-xs"
                placeholder={`搜索 ${remoteModels.length} 个模型...`}
                value={remoteFilter}
                onChange={(e) => setRemoteFilter(e.target.value)}
              />
            )}
            <div className="flex flex-wrap gap-1.5 max-h-24 overflow-y-auto">
              {filteredRemote.slice(0, 48).map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => onChange({ ...draft, model: m })}
                  className={`px-2 py-0.5 text-[11px] font-mono rounded transition-colors ${
                    draft.model === m
                      ? "bg-inverse text-ink-inverse"
                      : "bg-subtle text-ink-primary hover:bg-hover"
                  }`}
                >
                  {m}
                </button>
              ))}
            </div>
          </div>
        )}
      </div>

      {/* Capacity */}
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div>
          <label className="block text-xs font-medium text-ink-secondary mb-1">
            上下文窗口 (K)
          </label>
          <input
            type="number"
            min={4}
            max={4096}
            className="sg-input text-xs tabular-nums"
            value={draft.context_window_k}
            onChange={(e) =>
              onChange({ ...draft, context_window_k: Number(e.target.value) })
            }
          />
        </div>
        <div>
          <label className="block text-xs font-medium text-ink-secondary mb-1">
            最大输出 Token
          </label>
          <input
            type="number"
            min={0}
            max={262144}
            className="sg-input text-xs tabular-nums"
            value={draft.max_tokens}
            onChange={(e) =>
              onChange({ ...draft, max_tokens: Number(e.target.value) })
            }
          />
        </div>
      </div>

      {/* Multimodal Input Types */}
      <div className="p-3 rounded-xl border border-hairline bg-surface space-y-2">
        <div className="text-xs font-semibold text-ink-primary">
          输入类型（多模态）
        </div>
        <div className="flex flex-wrap items-center gap-4 text-xs text-ink-primary">
          {(
            [
              { id: "text" as const, label: "文本" },
              { id: "image" as const, label: "图片（视觉多模态）" },
            ]
          ).map((item) => {
            const checked = draft.input_modalities.includes(item.id);
            const lastSelected = checked && draft.input_modalities.length === 1;
            return (
              <label
                key={item.id}
                className={`inline-flex items-center gap-1.5 ${
                  lastSelected
                    ? "opacity-70 cursor-not-allowed"
                    : "cursor-pointer"
                }`}
              >
                <input
                  type="checkbox"
                  checked={checked}
                  disabled={lastSelected}
                  onChange={(e) => toggleModality(item.id, e.target.checked)}
                />
                <span>{item.label}</span>
              </label>
            );
          })}
        </div>
      </div>

      {/* Reasoning / Thinking Parameters */}
      <div className="p-3 rounded-xl border border-hairline bg-surface space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="text-xs font-semibold text-ink-primary">
              推理 / 思考参数
            </div>
            <div className="text-[11px] text-ink-muted">
              声明支持的思考档位与对应 API 参数值（关闭则按普通非思考模式调用）
            </div>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={draft.reasoning_enabled}
            onClick={() => toggleReasoning(!draft.reasoning_enabled)}
            className={`px-3 py-1 rounded-full text-xs font-semibold border transition-colors shrink-0 ${
              draft.reasoning_enabled
                ? "bg-inverse text-ink-inverse border-transparent"
                : "bg-subtle text-ink-muted border-edge"
            }`}
          >
            {draft.reasoning_enabled
              ? "启用推理 / 思考：开启"
              : "启用推理 / 思考：关闭"}
          </button>
        </div>

        {draft.reasoning_enabled && (
          <div className="space-y-3 pt-2 border-t border-hairline">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 items-center">
              <label className="text-xs font-medium text-ink-secondary">
                当前默认激活思考档位
              </label>
              <select
                className="sg-input text-xs font-mono py-1.5"
                value={draft.reasoning_effort}
                onChange={(e) =>
                  onChange({ ...draft, reasoning_effort: e.target.value })
                }
              >
                <option value="">跟随模型默认</option>
                {draft.reasoning_rows.map((r) => (
                  <option key={r.level} value={r.level}>
                    {r.level}{" "}
                    {r.level === "off"
                      ? "(关闭思考)"
                      : `→ ${r.wire || r.level}`}
                  </option>
                ))}
              </select>
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between text-[11px] text-ink-muted px-0.5">
                <span>思考档位 ↔ API 参数值映射</span>
                <button
                  type="button"
                  disabled={
                    draft.reasoning_rows.length >= ALL_REASONING_LEVELS.length
                  }
                  onClick={addReasoningRow}
                  className="text-xs font-medium text-ink-primary hover:underline disabled:opacity-40"
                >
                  + 添加档位
                </button>
              </div>
              {draft.reasoning_rows.map((row, idx) => {
                const usedByOthers = new Set(
                  draft.reasoning_rows
                    .filter((_, i) => i !== idx)
                    .map((x) => x.level)
                );
                return (
                  <div
                    key={`${row.level}-${idx}`}
                    className="flex flex-wrap sm:flex-nowrap items-center gap-2"
                  >
                    <select
                      aria-label={`推理档位 ${idx + 1}`}
                      className="sg-input py-1 px-2 text-xs font-mono w-28 shrink-0"
                      value={row.level}
                      onChange={(e) => {
                        const to = e.target.value as ReasoningLevel;
                        const next = [...draft.reasoning_rows];
                        next[idx] = {
                          level: to,
                          wire:
                            to === "off"
                              ? ""
                              : row.wire && row.level !== "off"
                              ? row.wire
                              : to,
                        };
                        onChange({ ...draft, reasoning_rows: next });
                      }}
                    >
                      {ALL_REASONING_LEVELS.filter(
                        (lvl) => lvl === row.level || !usedByOthers.has(lvl)
                      ).map((lvl) => (
                        <option key={lvl} value={lvl}>
                          {lvl}
                        </option>
                      ))}
                    </select>
                    <input
                      aria-label={`${row.level} API 参数值`}
                      className="sg-input py-1 px-2 text-xs font-mono flex-1 min-w-0 disabled:opacity-50"
                      disabled={row.level === "off"}
                      placeholder={
                        row.level === "off" ? "不发送思考参数" : row.level
                      }
                      value={row.wire}
                      onChange={(e) => {
                        const next = [...draft.reasoning_rows];
                        next[idx] = { ...row, wire: e.target.value };
                        onChange({ ...draft, reasoning_rows: next });
                      }}
                    />
                    <button
                      type="button"
                      onClick={() =>
                        onChange({
                          ...draft,
                          reasoning_rows: draft.reasoning_rows.filter(
                            (_, i) => i !== idx
                          ),
                        })
                      }
                      className="sg-btn-secondary p-1.5 text-rose-500 shrink-0"
                      aria-label={`删除 ${row.level}`}
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  </div>
                );
              })}
              {reasoningError && (
                <p className="text-[11px] text-rose-600 dark:text-rose-400">
                  {reasoningError}
                </p>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Compact Options Row */}
      <div className="flex flex-wrap items-center gap-4 text-xs text-ink-primary">
        <label className="inline-flex items-center gap-1.5 cursor-pointer">
          <input
            type="checkbox"
            checked={draft.is_default}
            onChange={(e) =>
              onChange({ ...draft, is_default: e.target.checked })
            }
          />
          <span>设为默认模型</span>
        </label>
        <label className="inline-flex items-center gap-1.5 cursor-pointer">
          <input
            type="checkbox"
            checked={draft.streaming}
            onChange={(e) =>
              onChange({ ...draft, streaming: e.target.checked })
            }
          />
          <span>启用流式响应</span>
        </label>
        <div className="flex items-center gap-2 flex-1 min-w-[200px]">
          <span className="text-ink-muted shrink-0">代理：</span>
          <input
            className="sg-input py-1 px-2 text-xs font-mono flex-1 min-w-0"
            placeholder="直连留空"
            value={draft.proxy}
            onChange={(e) => onChange({ ...draft, proxy: e.target.value })}
          />
        </div>
      </div>

      {probeResult && (
        <div
          className={`p-2.5 rounded-lg border text-xs space-y-1 ${
            probeResult.ok
              ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-800 dark:text-emerald-200"
              : "border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-300"
          }`}
        >
          <div className="font-semibold flex items-center justify-between gap-2 flex-wrap">
            <span>
              {probeResult.ok
                ? `连通正常 (${probeResult.latency_ms}ms)`
                : "连通测试失败"}
            </span>
            {probeResult.usage && (
              <span className="font-mono text-[11px] tabular-nums">
                in={probeResult.usage.input_tokens} · out=
                {probeResult.usage.output_tokens}
              </span>
            )}
          </div>
          <div className="font-mono break-all">
            {probeResult.ok ? probeResult.reply || "OK" : probeResult.error}
          </div>
        </div>
      )}

      {/* Footer Actions */}
      <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-hairline">
        <button
          type="button"
          disabled={testingDraft}
          onClick={onTestDraft}
          className="sg-btn-secondary text-xs"
        >
          <Activity className="w-3.5 h-3.5" />
          <span>{testingDraft ? "测试中..." : "测试连通"}</span>
        </button>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={onCancel}
            className="sg-btn-secondary text-xs"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={saving || Boolean(reasoningError)}
            className="sg-btn-primary text-xs"
          >
            <Save className="w-3.5 h-3.5" />
            <span>{saving ? "保存中..." : "保存配置"}</span>
          </button>
        </div>
      </div>
    </form>
  );
}
