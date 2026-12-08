import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  Check,
  ChevronDown,
  ChevronUp,
  Cpu,
  Eye,
  EyeOff,
  Plus,
  RefreshCw,
  Save,
  Trash2,
} from "lucide-react";
import { api } from "../lib/api";
import { formatNumber } from "../lib/format";
import { LlmHealthState, LlmProfile, LlmProfilesResponse } from "../types";

type Modality = "text" | "image";
type ReasoningLevel = "off" | "minimal" | "low" | "medium" | "high" | "xhigh" | "max";

interface ReasoningRow {
  level: ReasoningLevel;
  wire: string;
}

interface ModelEditorDraft {
  id?: number;
  name: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url: string;
  api_key: string;
  api_key_hint: string;
  model: string;
  context_window_k: number;
  max_tokens: number;
  input_modalities: Modality[];
  reasoning_enabled: boolean;
  reasoning_effort: string;
  reasoning_rows: ReasoningRow[];
  proxy: string;
  is_default: boolean;
  streaming: boolean;
}

interface ProviderPreset {
  key: string;
  label: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url: string;
  suggested_model: string;
  context_window_k: number;
  max_tokens: number;
  input_modalities: Modality[];
  reasoning_enabled: boolean;
  reasoning_effort: string;
}

const ALL_REASONING_LEVELS: ReasoningLevel[] = [
  "off",
  "minimal",
  "low",
  "medium",
  "high",
  "xhigh",
  "max",
];

const INITIAL_REASONING_ROWS: ReasoningRow[] = [
  { level: "off", wire: "" },
  { level: "low", wire: "low" },
  { level: "medium", wire: "medium" },
  { level: "high", wire: "high" },
];

const PROVIDER_PRESETS: ProviderPreset[] = [
  {
    key: "openai",
    label: "OpenAI",
    format: "openai",
    base_url: "https://api.openai.com/v1",
    suggested_model: "gpt-4o",
    context_window_k: 128,
    max_tokens: 4096,
    input_modalities: ["text", "image"],
    reasoning_enabled: false,
    reasoning_effort: "",
  },
  {
    key: "anthropic",
    label: "Claude",
    format: "anthropic",
    base_url: "https://api.anthropic.com",
    suggested_model: "claude-sonnet-4-20250514",
    context_window_k: 200,
    max_tokens: 8192,
    input_modalities: ["text", "image"],
    reasoning_enabled: true,
    reasoning_effort: "medium",
  },
  {
    key: "deepseek",
    label: "DeepSeek",
    format: "openai",
    base_url: "https://api.deepseek.com/v1",
    suggested_model: "deepseek-chat",
    context_window_k: 128,
    max_tokens: 8192,
    input_modalities: ["text"],
    reasoning_enabled: true,
    reasoning_effort: "high",
  },
  {
    key: "gemini",
    label: "Gemini",
    format: "openai",
    base_url: "https://generativelanguage.googleapis.com/v1beta/openai",
    suggested_model: "gemini-2.5-pro",
    context_window_k: 1000,
    max_tokens: 8192,
    input_modalities: ["text", "image"],
    reasoning_enabled: true,
    reasoning_effort: "medium",
  },
  {
    key: "qwen",
    label: "阿里百炼 Qwen",
    format: "openai",
    base_url: "https://dashscope.aliyuncs.com/compatible-mode/v1",
    suggested_model: "qwen-max-latest",
    context_window_k: 128,
    max_tokens: 8192,
    input_modalities: ["text"],
    reasoning_enabled: false,
    reasoning_effort: "",
  },
  {
    key: "ollama",
    label: "Ollama 本地",
    format: "openai",
    base_url: "http://127.0.0.1:11434/v1",
    suggested_model: "qwen2.5-coder:32b",
    context_window_k: 32,
    max_tokens: 4096,
    input_modalities: ["text"],
    reasoning_enabled: false,
    reasoning_effort: "",
  },
];

const PROTOCOL_LABELS: Record<string, string> = {
  openai: "OpenAI Chat",
  anthropic: "Anthropic Messages",
  "openai-responses": "OpenAI Responses",
};

function parseModalities(raw?: string): Modality[] {
  if (!raw) return ["text"];
  try {
    const arr = JSON.parse(raw);
    if (!Array.isArray(arr)) return ["text"];
    const out: Modality[] = [];
    for (const v of arr) {
      const s = String(v).trim().toLowerCase();
      if ((s === "text" || s === "image") && !out.includes(s)) out.push(s);
    }
    return out.length > 0 ? out : ["text"];
  } catch {
    return ["text"];
  }
}

function parseEfforts(raw?: string): ReasoningRow[] | null {
  if (!raw || !raw.trim()) return null;
  try {
    const obj = JSON.parse(raw);
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) return null;
    const rows: ReasoningRow[] = [];
    for (const [k, v] of Object.entries(obj)) {
      const lk = k.trim().toLowerCase() as ReasoningLevel;
      if (!ALL_REASONING_LEVELS.includes(lk)) continue;
      rows.push({
        level: lk,
        wire: lk === "off" ? (typeof v === "string" ? v : "") : String(v ?? ""),
      });
    }
    return rows.length > 0 ? rows : null;
  } catch {
    return null;
  }
}

function serializeEfforts(rows: ReasoningRow[]): string {
  const out: Record<string, string | null> = {};
  for (const r of rows) {
    out[r.level] = r.level === "off" ? (r.wire.trim() ? r.wire.trim() : null) : r.wire.trim();
  }
  return JSON.stringify(out);
}

function profileToDraft(p: LlmProfile): ModelEditorDraft {
  const efforts = parseEfforts(p.reasoning_efforts_json);
  const legacyEff = (p.reasoning_effort || "").trim().toLowerCase();
  const hasEffort = efforts !== null || (legacyEff !== "" && legacyEff !== "off");
  const rows =
    efforts ??
    (hasEffort
      ? INITIAL_REASONING_ROWS.map((r) => ({ ...r }))
      : []);
  return {
    id: p.id,
    name: p.name,
    format: p.format,
    base_url: p.base_url,
    api_key: "",
    api_key_hint: p.api_key_hint || "",
    model: p.model,
    context_window_k: p.context_window_k || 128,
    max_tokens: p.max_tokens ?? 0,
    input_modalities: parseModalities(p.input_modalities_json),
    reasoning_enabled: hasEffort,
    reasoning_effort: legacyEff || (hasEffort ? "medium" : ""),
    reasoning_rows: rows,
    proxy: p.proxy || "",
    is_default: Boolean(p.is_default),
    streaming: Boolean(p.streaming),
  };
}

function emptyDraft(isDefault: boolean): ModelEditorDraft {
  return {
    id: undefined,
    name: "",
    format: "openai",
    base_url: "https://api.openai.com/v1",
    api_key: "",
    api_key_hint: "",
    model: "",
    context_window_k: 128,
    max_tokens: 4096,
    input_modalities: ["text"],
    reasoning_enabled: false,
    reasoning_effort: "",
    reasoning_rows: [],
    proxy: "",
    is_default: isDefault,
    streaming: true,
  };
}

function baseUrlPlaceholder(fmt: "openai" | "anthropic" | "openai-responses"): string {
  if (fmt === "anthropic") return "https://api.anthropic.com";
  return "https://api.openai.com/v1";
}

function resolveEndpointPreview(
  format: "openai" | "anthropic" | "openai-responses",
  baseUrl: string
): string {
  let b = baseUrl.trim().replace(/\/+$/, "");
  if (format === "anthropic") {
    if (!b) return "https://api.anthropic.com/v1/messages";
    if (b.endsWith("/v1/messages")) b = b.slice(0, -"/v1/messages".length).replace(/\/+$/, "");
    else if (b.endsWith("/messages")) b = b.slice(0, -"/messages".length).replace(/\/+$/, "");
    return b.endsWith("/v1") ? `${b}/messages` : `${b}/v1/messages`;
  }
  if (format === "openai-responses") {
    if (!b) return "https://api.openai.com/v1/responses";
    if (b.endsWith("/responses")) b = b.slice(0, -"/responses".length).replace(/\/+$/, "");
    return `${b}/responses`;
  }
  if (!b) return "https://api.openai.com/v1/chat/completions";
  if (b.endsWith("/chat/completions")) {
    b = b.slice(0, -"/chat/completions".length).replace(/\/+$/, "");
  }
  return `${b}/chat/completions`;
}

export function ModelSettingsSection({
  onRefreshGlobal,
  notify,
}: {
  onRefreshGlobal: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [profiles, setProfiles] = useState<LlmProfile[]>([]);
  const [healthMap, setHealthMap] = useState<Record<number, LlmHealthState>>({});
  const [budgetInfo, setBudgetInfo] = useState({ daily_token_budget: 0, today_total: 0 });
  const [budgetInput, setBudgetInput] = useState("0");

  // Single expanded card at a time, mirroring dsh-client-ui-settings-models
  const [expandedKey, setExpandedKey] = useState<number | "new" | null>(null);
  const [draft, setDraft] = useState<ModelEditorDraft>(() => emptyDraft(false));
  const [showKey, setShowKey] = useState(false);
  const [remoteModels, setRemoteModels] = useState<string[]>([]);
  const [remoteFilter, setRemoteFilter] = useState("");
  const [fetchingModels, setFetchingModels] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testingKey, setTestingKey] = useState<number | "draft" | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);
  const [probeResult, setProbeResult] = useState<{
    ok: boolean;
    latency_ms?: number;
    reply?: string;
    usage?: { input_tokens: number; output_tokens: number; cache_read_tokens: number };
    error?: string;
  } | null>(null);

  const loadModels = useCallback(async () => {
    try {
      const [pRes, bRes] = await Promise.all([
        api.get<LlmProfilesResponse>("/llm/profiles"),
        api.get<{ daily_token_budget: number; today_total: number }>("/tokens/budget"),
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

  const toggleEditRow = (p: LlmProfile) => {
    if (expandedKey === p.id) {
      setExpandedKey(null);
      return;
    }
    setExpandedKey(p.id);
    setDraft(profileToDraft(p));
    setShowKey(false);
    setRemoteModels([]);
    setRemoteFilter("");
    setProbeResult(null);
    setConfirmDeleteId(null);
  };

  const openCreateCard = () => {
    setExpandedKey("new");
    setDraft(emptyDraft(profiles.length === 0));
    setShowKey(false);
    setRemoteModels([]);
    setRemoteFilter("");
    setProbeResult(null);
    setConfirmDeleteId(null);
  };

  const applyPreset = (preset: ProviderPreset) => {
    const isPresetOrBlank =
      !draft.model.trim() || PROVIDER_PRESETS.some((pr) => pr.suggested_model === draft.model.trim());
    setDraft((prev) => ({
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
    setProbeResult(null);
  };

  const toggleModality = (mod: Modality, checked: boolean) => {
    setDraft((prev) => {
      const next = (["text", "image"] as const).filter((m) =>
        m === mod ? checked : prev.input_modalities.includes(m)
      );
      if (next.length === 0) return prev;
      return { ...prev, input_modalities: next };
    });
  };

  const toggleReasoning = (on: boolean) => {
    setDraft((prev) => {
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
    setDraft((prev) => ({
      ...prev,
      reasoning_rows: [
        ...prev.reasoning_rows,
        { level: nextLvl, wire: nextLvl === "off" ? "" : nextLvl },
      ],
    }));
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
      setRemoteFilter("");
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
      const orig = draft.id ? profiles.find((x) => x.id === draft.id) : undefined;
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
            reasoning_effort: draft.reasoning_enabled ? draft.reasoning_effort : "",
            input_modalities_json: JSON.stringify(draft.input_modalities),
            reasoning_efforts_json: draft.reasoning_enabled
              ? serializeEfforts(draft.reasoning_rows)
              : "",
            extra_headers_json: orig?.extra_headers_json,
            extra_body_json: orig?.extra_body_json,
          };
      const res = await api.post<{
        ok: boolean;
        latency_ms: number;
        reply?: string;
        usage?: { input_tokens: number; output_tokens: number; cache_read_tokens: number };
        error?: string;
      }>("/llm/test", payload);
      if (!profileId) setProbeResult(res);
      if (res.ok) {
        notify("success", `连通正常 (${res.latency_ms}ms): ${res.reply || "OK"}`);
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
    if (reasoningError) {
      notify("error", reasoningError);
      return;
    }
    setSaving(true);
    try {
      // Preserve backend-stored advanced fields not shown in the curated editor.
      const orig = draft.id ? profiles.find((x) => x.id === draft.id) : undefined;
      const payload = {
        id: draft.id,
        name: draft.name.trim(),
        format: draft.format,
        base_url: draft.base_url.trim(),
        proxy: draft.proxy.trim(),
        model: draft.model.trim(),
        api_key: draft.api_key.trim(),
        context_window_k: Math.max(4, Math.round(Number(draft.context_window_k) || 128)),
        max_tokens: Math.max(0, Math.round(Number(draft.max_tokens) || 0)),
        is_default: draft.is_default,
        streaming: draft.streaming,
        input_modalities_json: JSON.stringify(draft.input_modalities),
        reasoning_effort: draft.reasoning_enabled ? draft.reasoning_effort : "",
        reasoning_efforts_json: draft.reasoning_enabled
          ? serializeEfforts(draft.reasoning_rows)
          : "",
        // Preserved advanced fields:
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
      const res = await api.post<{ daily_token_budget: number; today_total: number }>(
        "/tokens/budget",
        { daily_token_budget: val }
      );
      setBudgetInfo(res);
      notify("success", "每日 Token 预算已更新");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存预算失败");
    }
  };

  const filteredRemote = useMemo(() => {
    const q = remoteFilter.trim().toLowerCase();
    if (!q) return remoteModels;
    return remoteModels.filter((m) => m.toLowerCase().includes(q));
  }, [remoteModels, remoteFilter]);

  const nowSecs = Math.floor(Date.now() / 1000);

  const renderEditorCard = () => (
    <form
      onSubmit={handleSave}
      className="mt-3 pt-3 border-t border-slate-200 dark:border-slate-800 space-y-4 min-w-0"
    >
      {/* Quick Presets */}
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="text-[11px] text-slate-400 mr-1">快捷预设：</span>
        {PROVIDER_PRESETS.map((pr) => (
          <button
            key={pr.key}
            type="button"
            onClick={() => applyPreset(pr)}
            className="px-2 py-0.5 rounded-md border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#1C1A17] hover:border-[#1A1917]/50 dark:hover:border-[#E8E2D6]/50 text-[11px] font-medium text-slate-700 dark:text-slate-200 transition-colors"
          >
            {pr.label}
          </button>
        ))}
      </div>

      {/* Name & Protocol */}
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div className="min-w-0">
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
            配置名称 *
          </label>
          <input
            className="sg-input text-xs"
            placeholder="例: deepseek / claude"
            value={draft.name}
            onChange={(e) => setDraft({ ...draft, name: e.target.value })}
            required
          />
        </div>
        <div className="min-w-0">
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
            接口协议
          </label>
          <select
            className="sg-input text-xs"
            value={draft.format}
            onChange={(e) =>
              setDraft({
                ...draft,
                format: e.target.value as "openai" | "anthropic" | "openai-responses",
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
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
            API Base URL
          </label>
          <input
            className="sg-input font-mono text-xs"
            placeholder={baseUrlPlaceholder(draft.format)}
            value={draft.base_url}
            onChange={(e) => setDraft({ ...draft, base_url: e.target.value })}
          />
          <div className="mt-1 text-[11px] font-mono text-slate-400 break-all">
            {resolveEndpointPreview(draft.format, draft.base_url)}
          </div>
        </div>
        <div className="min-w-0">
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
            API 密钥 {draft.id && draft.api_key_hint ? `(已保存 ${draft.api_key_hint})` : ""}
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
                setDraft({ ...draft, api_key: e.target.value });
                if (!e.target.value) setShowKey(false);
              }}
            />
            {draft.api_key.length > 0 && (
              <button
                type="button"
                onClick={() => setShowKey((v) => !v)}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
                aria-label={showKey ? "隐藏密钥" : "显示密钥"}
              >
                {showKey ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
              </button>
            )}
          </div>
        </div>
      </div>

      {/* Model ID + Fetch Models */}
      <div>
        <div className="flex flex-wrap items-center justify-between gap-2 mb-1">
          <label className="text-xs font-medium text-slate-600 dark:text-slate-300">
            模型 ID *
          </label>
          <button
            type="button"
            disabled={fetchingModels}
            onClick={() => void handleFetchModels()}
            className="text-xs text-slate-700 dark:text-slate-300 hover:underline"
          >
            {fetchingModels ? "拉取中..." : "获取可用模型"}
          </button>
        </div>
        <input
          className="sg-input font-mono text-xs"
          placeholder="gpt-4o / claude-sonnet-4-20250514 / deepseek-chat"
          value={draft.model}
          onChange={(e) => setDraft({ ...draft, model: e.target.value })}
          required
        />
        {remoteModels.length > 0 && (
          <div className="mt-2 p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#1C1A17] space-y-2">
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
                  onClick={() => setDraft({ ...draft, model: m })}
                  className={`px-2 py-0.5 text-[11px] font-mono rounded transition-colors ${
                    draft.model === m
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "bg-[#EEEAE0] dark:bg-[#2A2824] text-slate-800 dark:text-slate-200"
                  }`}
                >
                  {m}
                </button>
              ))}
            </div>
          </div>
        )}
      </div>

      {/* Capacity: Context Window & Max Tokens */}
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div>
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
            上下文窗口 (K)
          </label>
          <input
            type="number"
            min={4}
            max={4096}
            className="sg-input text-xs tabular-nums"
            value={draft.context_window_k}
            onChange={(e) =>
              setDraft({ ...draft, context_window_k: Number(e.target.value) })
            }
          />
        </div>
        <div>
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
            最大输出 Token
          </label>
          <input
            type="number"
            min={0}
            max={262144}
            className="sg-input text-xs tabular-nums"
            value={draft.max_tokens}
            onChange={(e) =>
              setDraft({ ...draft, max_tokens: Number(e.target.value) })
            }
          />
        </div>
      </div>

      {/* Multimodal Input Types (matching deepseek-harness ModelInputTypes) */}
      <div className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] space-y-2">
        <div className="text-xs font-semibold text-slate-700 dark:text-slate-200">
          输入类型（多模态）
        </div>
        <div className="flex flex-wrap items-center gap-4 text-xs">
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
                  lastSelected ? "opacity-70 cursor-not-allowed" : "cursor-pointer"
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

      {/* Reasoning / Thinking Parameters (matching deepseek-harness ModelReasoningEfforts) */}
      <div className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="text-xs font-semibold text-slate-700 dark:text-slate-200">
              推理 / 思考参数
            </div>
            <div className="text-[11px] text-slate-400">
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
                ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                : "bg-slate-200/70 text-slate-600 border-slate-300 dark:bg-slate-800 dark:text-slate-400 dark:border-slate-700"
            }`}
          >
            {draft.reasoning_enabled ? "启用推理 / 思考：开启" : "启用推理 / 思考：关闭"}
          </button>
        </div>

        {draft.reasoning_enabled && (
          <div className="space-y-3 pt-2 border-t border-slate-200/80 dark:border-slate-800/80">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 items-center">
              <label className="text-xs font-medium text-slate-600 dark:text-slate-300">
                当前默认激活思考档位
              </label>
              <select
                className="sg-input text-xs font-mono py-1.5"
                value={draft.reasoning_effort}
                onChange={(e) =>
                  setDraft({ ...draft, reasoning_effort: e.target.value })
                }
              >
                <option value="">跟随模型默认</option>
                {draft.reasoning_rows.map((r) => (
                  <option key={r.level} value={r.level}>
                    {r.level} {r.level === "off" ? "(关闭思考)" : `→ ${r.wire || r.level}`}
                  </option>
                ))}
              </select>
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between text-[11px] text-slate-400 px-0.5">
                <span>思考档位 ↔ API 参数值映射</span>
                <button
                  type="button"
                  disabled={draft.reasoning_rows.length >= ALL_REASONING_LEVELS.length}
                  onClick={addReasoningRow}
                  className="text-xs font-medium text-slate-700 dark:text-slate-300 hover:underline disabled:opacity-40"
                >
                  + 添加档位
                </button>
              </div>
              {draft.reasoning_rows.map((row, idx) => {
                const usedByOthers = new Set(
                  draft.reasoning_rows.filter((_, i) => i !== idx).map((x) => x.level)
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
                          wire: to === "off" ? "" : row.wire && row.level !== "off" ? row.wire : to,
                        };
                        setDraft({ ...draft, reasoning_rows: next });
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
                      placeholder={row.level === "off" ? "不发送思考参数" : row.level}
                      value={row.wire}
                      onChange={(e) => {
                        const next = [...draft.reasoning_rows];
                        next[idx] = { ...row, wire: e.target.value };
                        setDraft({ ...draft, reasoning_rows: next });
                      }}
                    />
                    <button
                      type="button"
                      onClick={() =>
                        setDraft({
                          ...draft,
                          reasoning_rows: draft.reasoning_rows.filter((_, i) => i !== idx),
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
                <p className="text-[11px] text-rose-600 dark:text-rose-400">{reasoningError}</p>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Compact Options Row */}
      <div className="flex flex-wrap items-center gap-4 text-xs">
        <label className="inline-flex items-center gap-1.5 cursor-pointer">
          <input
            type="checkbox"
            checked={draft.is_default}
            onChange={(e) => setDraft({ ...draft, is_default: e.target.checked })}
          />
          <span>设为默认模型</span>
        </label>
        <label className="inline-flex items-center gap-1.5 cursor-pointer">
          <input
            type="checkbox"
            checked={draft.streaming}
            onChange={(e) => setDraft({ ...draft, streaming: e.target.checked })}
          />
          <span>启用流式响应</span>
        </label>
        <div className="flex items-center gap-2 flex-1 min-w-[200px]">
          <span className="text-slate-500 dark:text-slate-400 shrink-0">代理：</span>
          <input
            className="sg-input py-1 px-2 text-xs font-mono flex-1 min-w-0"
            placeholder="直连留空"
            value={draft.proxy}
            onChange={(e) => setDraft({ ...draft, proxy: e.target.value })}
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
              {probeResult.ok ? `连通正常 (${probeResult.latency_ms}ms)` : "连通测试失败"}
            </span>
            {probeResult.usage && (
              <span className="font-mono text-[11px] tabular-nums">
                in={probeResult.usage.input_tokens} · out={probeResult.usage.output_tokens}
              </span>
            )}
          </div>
          <div className="font-mono break-all">
            {probeResult.ok ? probeResult.reply || "OK" : probeResult.error}
          </div>
        </div>
      )}

      {/* Footer Actions */}
      <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-slate-200/80 dark:border-slate-800/80">
        <button
          type="button"
          disabled={testingKey === "draft"}
          onClick={() => void handleTest(undefined)}
          className="sg-btn-secondary text-xs"
        >
          <Activity className="w-3.5 h-3.5" />
          <span>{testingKey === "draft" ? "测试中..." : "测试连通"}</span>
        </button>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setExpandedKey(null)}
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

  return (
    <div className="sg-card p-4 sm:p-5 space-y-4 min-w-0">
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
        <div className="min-w-0">
          <h2 className="text-base font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
            <Cpu className="w-4 h-4 text-slate-700 dark:text-slate-200" />
            <span>大模型配置与负载均衡池 ({profiles.length})</span>
          </h2>
          <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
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
          <button type="button" onClick={openCreateCard} className="sg-btn-primary text-xs">
            <Plus className="w-3.5 h-3.5" />
            <span>添加模型配置</span>
          </button>
        </div>
      </div>

      {/* Inline Create Card */}
      {expandedKey === "new" && (
        <div className="p-4 rounded-xl border border-[#1A1917]/60 dark:border-[#E8E2D6]/50 bg-[#EEEAE0]/45 dark:bg-[#24221F]/70 min-w-0">
          <div className="flex items-center justify-between gap-2">
            <span className="text-sm font-bold text-slate-900 dark:text-slate-100">
              新增模型配置
            </span>
            <button
              type="button"
              onClick={() => setExpandedKey(null)}
              className="text-xs text-slate-500 hover:underline"
            >
              收起
            </button>
          </div>
          {renderEditorCard()}
        </div>
      )}

      {/* Provider/Model Rows */}
      {profiles.length === 0 && expandedKey !== "new" ? (
        <div className="py-10 text-center border border-dashed border-slate-200 dark:border-slate-800 rounded-xl text-xs text-slate-400">
          暂无模型配置，点击「添加模型配置」接入 OpenAI / Claude / DeepSeek / Gemini / 本地模型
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
                    ? "border-[#1A1917]/70 bg-[#EEEAE0]/70 dark:border-[#E8E2D6]/55 dark:bg-[#24221F]"
                    : "border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-[#151412]"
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
                      <span className="font-semibold text-sm text-slate-900 dark:text-slate-100 truncate">
                        {p.name}
                      </span>
                      {p.is_default && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]">
                          默认主模型
                        </span>
                      )}
                      <span className="px-1.5 py-0.5 text-[10px] rounded bg-slate-200/70 dark:bg-slate-800 text-slate-600 dark:text-slate-300 font-mono">
                        {PROTOCOL_LABELS[p.format] || p.format}
                      </span>
                      {mods.includes("image") && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                          多模态·图片
                        </span>
                      )}
                      {hasThink && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-[#E6E0D3] dark:bg-[#2E2B26] text-slate-700 dark:text-slate-200 font-mono">
                          思考:{p.reasoning_effort || "已启用"}
                        </span>
                      )}
                      {isOpen && (
                        <span className="px-1.5 py-0.5 text-[10px] rounded bg-rose-500/15 text-rose-700 dark:text-rose-300">
                          冷却 {coolLeft}s
                        </span>
                      )}
                    </div>

                    <div className="text-xs text-slate-500 dark:text-slate-400 flex items-center gap-2 flex-wrap">
                      <span className="font-mono text-slate-700 dark:text-slate-200 truncate">
                        {p.model}
                      </span>
                      <span>·</span>
                      <span className="tabular-nums">
                        {p.context_window_k}K 上下文 / {p.max_tokens > 0 ? p.max_tokens : "自动"} 输出
                      </span>
                      <span>·</span>
                      <span className="truncate">
                        {p.base_url || "官方默认端点"} · 密钥 {p.api_key_hint || "未设置"}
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

                {expanded && renderEditorCard()}
              </div>
            );
          })}
        </div>
      )}

      {/* Compact Daily Token Budget Footer */}
      <div className="pt-3 border-t border-slate-200 dark:border-slate-800 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2 text-xs">
        <div className="text-slate-500 dark:text-slate-400">
          今日已消耗 Token：
          <span className="font-mono font-semibold text-slate-800 dark:text-slate-200 ml-1 tabular-nums">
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
