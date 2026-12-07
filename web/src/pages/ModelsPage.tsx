import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  AlertTriangle,
  BarChart3,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Cpu,
  Eye,
  EyeOff,
  FileSearch,
  Gauge,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
  Server,
  ShieldAlert,
  Sparkles,
  Trash2,
} from "lucide-react";
import { CodeBlock } from "../components/CodeBlock";
import { Drawer } from "../components/Modal";
import { api } from "../lib/api";
import { formatDateTime, formatNumber, formatTimeAgo } from "../lib/format";
import {
  DailyTokenStat,
  DashboardSummary,
  LlmCallRecord,
  LlmCallRecordDetail,
  LlmErrorRule,
  LlmHealthState,
  LlmProfile,
  LlmProfilesResponse,
  ModelTokenStat,
  SettingsData,
} from "../types";

type ModelsTab = "studio" | "failover" | "analytics" | "records";

interface ProfileFormState {
  id?: number;
  name: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url: string;
  proxy: string;
  model: string;
  api_key: string;
  api_key_hint: string;
  rate_per_second: number;
  rate_per_minute: number;
  context_window_k: number;
  max_tokens: number;
  max_tokens_field: string;
  session_header_key: string;
  priority: number;
  pool_exclude: boolean;
  is_default: boolean;
  streaming: boolean;
  timeout_secs: number;
  temperature: string;
  reasoning_effort: "" | "low" | "medium" | "high";
  prompt_cache_mode: "auto" | "on" | "off";
  error_rules: LlmErrorRule[];
  header_rows: Array<{ key: string; value: string }>;
  extra_body_json: string;
}

interface ProviderPreset {
  key: string;
  label: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url: string;
  suggested_model: string;
  context_window_k: number;
  max_tokens: number;
  max_tokens_field: string;
  prompt_cache_mode: "auto" | "on" | "off";
  timeout_secs: number;
}

const PROVIDER_PRESETS: ProviderPreset[] = [
  {
    key: "openai",
    label: "OpenAI",
    format: "openai",
    base_url: "https://api.openai.com/v1",
    suggested_model: "gpt-4o",
    context_window_k: 128,
    max_tokens: 4096,
    max_tokens_field: "max_tokens",
    prompt_cache_mode: "auto",
    timeout_secs: 180,
  },
  {
    key: "anthropic",
    label: "Anthropic Claude",
    format: "anthropic",
    base_url: "https://api.anthropic.com",
    suggested_model: "claude-sonnet-4-20250514",
    context_window_k: 200,
    max_tokens: 8192,
    max_tokens_field: "max_tokens",
    prompt_cache_mode: "on",
    timeout_secs: 240,
  },
  {
    key: "deepseek",
    label: "DeepSeek",
    format: "openai",
    base_url: "https://api.deepseek.com/v1",
    suggested_model: "deepseek-chat",
    context_window_k: 128,
    max_tokens: 8192,
    max_tokens_field: "max_tokens",
    prompt_cache_mode: "auto",
    timeout_secs: 180,
  },
  {
    key: "openrouter",
    label: "OpenRouter",
    format: "openai",
    base_url: "https://openrouter.ai/api/v1",
    suggested_model: "anthropic/claude-sonnet-4",
    context_window_k: 200,
    max_tokens: 8192,
    max_tokens_field: "max_tokens",
    prompt_cache_mode: "auto",
    timeout_secs: 240,
  },
  {
    key: "gemini",
    label: "Gemini (OpenAI 兼容)",
    format: "openai",
    base_url: "https://generativelanguage.googleapis.com/v1beta/openai",
    suggested_model: "gemini-2.5-pro",
    context_window_k: 1000,
    max_tokens: 8192,
    max_tokens_field: "max_tokens",
    prompt_cache_mode: "auto",
    timeout_secs: 240,
  },
  {
    key: "qwen",
    label: "阿里百炼 Qwen",
    format: "openai",
    base_url: "https://dashscope.aliyuncs.com/compatible-mode/v1",
    suggested_model: "qwen-max-latest",
    context_window_k: 128,
    max_tokens: 8192,
    max_tokens_field: "max_tokens",
    prompt_cache_mode: "auto",
    timeout_secs: 180,
  },
  {
    key: "ollama",
    label: "Ollama 本地",
    format: "openai",
    base_url: "http://127.0.0.1:11434/v1",
    suggested_model: "qwen2.5-coder:32b",
    context_window_k: 32,
    max_tokens: 4096,
    max_tokens_field: "max_tokens",
    prompt_cache_mode: "off",
    timeout_secs: 300,
  },
];

const RECOMMENDED_ERROR_RULES: LlmErrorRule[] = [
  { status: "401", action: "failover", hard_failure: true },
  { status: "402", action: "failover", hard_failure: true },
  { status: "403", action: "failover", hard_failure: true },
  { status: "429", action: "retry_same", hard_failure: false },
  { status: "5xx", action: "retry_same", hard_failure: false },
  { status: "413", action: "reject", hard_failure: false },
];

const TOKEN_FIELD_PRESETS = ["max_tokens", "max_completion_tokens", "max_output_tokens"];

function createEmptyForm(isDefault = false): ProfileFormState {
  return {
    id: undefined,
    name: "",
    format: "openai",
    base_url: "https://api.openai.com/v1",
    proxy: "",
    model: "",
    api_key: "",
    api_key_hint: "",
    rate_per_second: 0,
    rate_per_minute: 0,
    context_window_k: 128,
    max_tokens: 4096,
    max_tokens_field: "",
    session_header_key: "",
    priority: 10,
    pool_exclude: false,
    is_default: isDefault,
    streaming: true,
    timeout_secs: 180,
    temperature: "",
    reasoning_effort: "",
    prompt_cache_mode: "auto",
    error_rules: [],
    header_rows: [],
    extra_body_json: "{}",
  };
}

function parseRulesSafe(raw: string): LlmErrorRule[] {
  try {
    const arr = JSON.parse(raw || "[]");
    return Array.isArray(arr) ? arr : [];
  } catch {
    return [];
  }
}

function parseHeadersRowsSafe(raw: string): Array<{ key: string; value: string }> {
  try {
    const obj = JSON.parse(raw || "{}");
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) return [];
    return Object.entries(obj).map(([k, v]) => ({
      key: String(k),
      value: typeof v === "string" ? v : JSON.stringify(v),
    }));
  } catch {
    return [];
  }
}

function profileToForm(p: LlmProfile): ProfileFormState {
  const eff = (p.reasoning_effort || "").toLowerCase();
  const cm = (p.prompt_cache_mode || "auto").toLowerCase();
  return {
    id: p.id,
    name: p.name,
    format: p.format,
    base_url: p.base_url,
    proxy: p.proxy,
    model: p.model,
    api_key: "",
    api_key_hint: p.api_key_hint || "",
    rate_per_second: p.rate_per_second || 0,
    rate_per_minute: p.rate_per_minute || 0,
    context_window_k: p.context_window_k || 128,
    max_tokens: p.max_tokens ?? 0,
    max_tokens_field: p.max_tokens_field || "",
    session_header_key: p.session_header_key || "",
    priority: p.priority ?? 0,
    pool_exclude: Boolean(p.pool_exclude),
    is_default: Boolean(p.is_default),
    streaming: Boolean(p.streaming),
    timeout_secs: p.timeout_secs > 0 ? p.timeout_secs : 180,
    temperature: p.temperature !== null && p.temperature !== undefined ? String(p.temperature) : "",
    reasoning_effort:
      eff === "low" || eff === "medium" || eff === "high" ? eff : "",
    prompt_cache_mode: cm === "on" || cm === "off" ? cm : "auto",
    error_rules: parseRulesSafe(p.error_rules_json),
    header_rows: parseHeadersRowsSafe(p.extra_headers_json),
    extra_body_json:
      p.extra_body_json && p.extra_body_json.trim() ? p.extra_body_json : "{}",
  };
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

function serializeHeadersRows(rows: Array<{ key: string; value: string }>): string {
  const out: Record<string, string> = {};
  for (const r of rows) {
    const k = r.key.trim();
    if (!k) continue;
    out[k] = r.value;
  }
  return JSON.stringify(out);
}

export function ModelsPage({
  summary,
  refreshSignal,
  onRefreshGlobal,
  notify,
}: {
  summary: DashboardSummary | null;
  refreshSignal: number;
  onRefreshGlobal: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [tab, setTab] = useState<ModelsTab>("studio");

  // Core LLM pool state
  const [profiles, setProfiles] = useState<LlmProfile[]>([]);
  const [healthMap, setHealthMap] = useState<Record<number, LlmHealthState>>({});
  const [boundAgents, setBoundAgents] = useState<
    Record<string, Array<{ key: string; name: string }>>
  >({});
  const [globalRules, setGlobalRules] = useState<LlmErrorRule[]>([]);
  const [settings, setSettings] = useState<SettingsData | null>(null);
  const [budgetInfo, setBudgetInfo] = useState({ daily_token_budget: 0, today_total: 0 });
  const [budgetInput, setBudgetInput] = useState("0");
  const [loading, setLoading] = useState(false);

  // Studio Master-Detail state
  const [profileSearch, setProfileSearch] = useState("");
  const [selectedProfileId, setSelectedProfileId] = useState<number | "new" | null>(null);
  const [form, setForm] = useState<ProfileFormState>(() => createEmptyForm(true));
  const [showKey, setShowKey] = useState(false);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [remoteModels, setRemoteModels] = useState<string[]>([]);
  const [remoteModelFilter, setRemoteModelFilter] = useState("");
  const [fetchingModels, setFetchingModels] = useState(false);
  const [savingProfile, setSavingProfile] = useState(false);
  const [confirmDeleteId, setConfirmDeleteId] = useState<number | null>(null);
  const [testingId, setTestingId] = useState<number | "form" | null>(null);
  const [probeResult, setProbeResult] = useState<{
    ok: boolean;
    latency_ms?: number;
    reply?: string;
    model?: string;
    usage?: { input_tokens: number; output_tokens: number; cache_read_tokens: number };
    error?: string;
  } | null>(null);

  // Failover & global breaker settings state
  const [poolPolicy, setPoolPolicy] = useState({
    llm_pool_enabled: true,
    llm_pool_bind_fallback: false,
    llm_breaker_soft_trip_after: 3,
    llm_breaker_cooldown_secs: 0,
    prompt_cache_enabled: true,
    llm_record: false,
  });
  const [savingPolicy, setSavingPolicy] = useState(false);
  const [savingGlobalRules, setSavingGlobalRules] = useState(false);

  // Analytics & audit logs
  const [dailyStats, setDailyStats] = useState<DailyTokenStat[]>([]);
  const [modelStats, setModelStats] = useState<ModelTokenStat[]>([]);
  const [loadingAnalytics, setLoadingAnalytics] = useState(false);
  const [records, setRecords] = useState<LlmCallRecord[]>([]);
  const [loadingRecords, setLoadingRecords] = useState(false);
  const [recordStatusFilter, setRecordStatusFilter] = useState<"all" | "ok" | "error">("all");
  const [recordTaskFilter, setRecordTaskFilter] = useState("");
  const [confirmClearRecords, setConfirmClearRecords] = useState(false);
  const [inspectRecord, setInspectRecord] = useState<LlmCallRecordDetail | null>(null);
  const [loadingRecordDetail, setLoadingRecordDetail] = useState(false);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [pRes, sRes, bRes] = await Promise.all([
        api.get<LlmProfilesResponse>("/llm/profiles"),
        api.get<SettingsData>("/settings"),
        api.get<{ daily_token_budget: number; today_total: number }>("/tokens/budget"),
      ]);
      const items = pRes.items || [];
      setProfiles(items);
      const hm: Record<number, LlmHealthState> = {};
      for (const [pid, st] of pRes.health || []) {
        hm[pid] = st;
      }
      setHealthMap(hm);
      setBoundAgents(pRes.bound_agents || {});
      setGlobalRules(pRes.global_error_rules || []);
      setSettings(sRes);
      setPoolPolicy({
        llm_pool_enabled: Boolean(sRes.llm_pool_enabled),
        llm_pool_bind_fallback: Boolean(sRes.llm_pool_bind_fallback),
        llm_breaker_soft_trip_after:
          sRes.llm_breaker_soft_trip_after ??
          pRes.breaker_policy?.soft_trip_after ??
          3,
        llm_breaker_cooldown_secs:
          sRes.llm_breaker_cooldown_secs ??
          pRes.breaker_policy?.cooldown_secs ??
          0,
        prompt_cache_enabled: sRes.prompt_cache_enabled ?? true,
        llm_record: Boolean(sRes.llm_record),
      });
      setBudgetInfo(bRes);
      setBudgetInput(String(bRes.daily_token_budget || 0));

      setSelectedProfileId((prev) => {
        if (prev === "new") return "new";
        if (typeof prev === "number") {
          const found = items.find((x) => x.id === prev);
          if (found) return found.id;
        }
        const def = items.find((x) => x.is_default) || items[0];
        if (def) {
          setForm(profileToForm(def));
          return def.id;
        }
        setForm(createEmptyForm(true));
        return "new";
      });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "加载模型配置失败");
    } finally {
      setLoading(false);
    }
  }, [notify]);

  useEffect(() => {
    void loadAll();
  }, [loadAll, refreshSignal]);

  const loadAnalytics = useCallback(async () => {
    setLoadingAnalytics(true);
    try {
      const [dRes, mRes, bRes] = await Promise.all([
        api.get<{ items: DailyTokenStat[]; today_total: number; daily_budget: number }>(
          "/tokens/daily?days=14"
        ),
        api.get<{ items: ModelTokenStat[] }>("/tokens/by-model"),
        api.get<{ daily_token_budget: number; today_total: number }>("/tokens/budget"),
      ]);
      setDailyStats(dRes.items || []);
      setModelStats(mRes.items || []);
      setBudgetInfo(bRes);
      setBudgetInput(String(bRes.daily_token_budget || 0));
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "加载算力统计失败");
    } finally {
      setLoadingAnalytics(false);
    }
  }, [notify]);

  const loadRecords = useCallback(async () => {
    setLoadingRecords(true);
    try {
      const qs = new URLSearchParams({ limit: "100" });
      const tid = Number.parseInt(recordTaskFilter.trim(), 10);
      if (Number.isInteger(tid) && tid > 0) qs.set("task_id", String(tid));
      const res = await api.get<{ items: LlmCallRecord[] }>(`/llm/records?${qs.toString()}`);
      setRecords(res.items || []);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "加载调用审计日志失败");
    } finally {
      setLoadingRecords(false);
    }
  }, [recordTaskFilter, notify]);

  useEffect(() => {
    if (tab === "analytics") void loadAnalytics();
    if (tab === "records") void loadRecords();
  }, [tab, loadAnalytics, loadRecords]);

  const nowSecs = Math.floor(Date.now() / 1000);
  const activeDefaultProfile = useMemo(
    () => profiles.find((p) => p.is_default) || profiles[0] || null,
    [profiles]
  );
  const poolMembers = useMemo(
    () =>
      profiles.filter((p) =>
        poolPolicy.llm_pool_enabled ? !p.pool_exclude || p.is_default : p.is_default
      ),
    [profiles, poolPolicy.llm_pool_enabled]
  );
  const excludedProfiles = useMemo(
    () => profiles.filter((p) => !poolMembers.some((m) => m.id === p.id)),
    [profiles, poolMembers]
  );
  const openBreakersCount = useMemo(
    () =>
      Object.values(healthMap).filter((st) => st && st.open_until > nowSecs).length,
    [healthMap, nowSecs]
  );

  const filteredProfiles = useMemo(() => {
    const q = profileSearch.trim().toLowerCase();
    if (!q) return profiles;
    return profiles.filter(
      (p) =>
        p.name.toLowerCase().includes(q) ||
        p.model.toLowerCase().includes(q) ||
        p.base_url.toLowerCase().includes(q)
    );
  }, [profiles, profileSearch]);

  const selectProfile = (p: LlmProfile) => {
    setSelectedProfileId(p.id);
    setForm(profileToForm(p));
    setShowKey(false);
    setRemoteModels([]);
    setProbeResult(null);
    setConfirmDeleteId(null);
    setAdvancedOpen(
      parseHeadersRowsSafe(p.extra_headers_json).length > 0 ||
        (p.extra_body_json.trim() !== "" && p.extra_body_json.trim() !== "{}")
    );
  };

  const startNewProfile = () => {
    setSelectedProfileId("new");
    setForm(createEmptyForm(profiles.length === 0));
    setShowKey(false);
    setRemoteModels([]);
    setProbeResult(null);
    setConfirmDeleteId(null);
    setAdvancedOpen(false);
  };

  const cloneProfile = (p: LlmProfile) => {
    const cloned = profileToForm(p);
    cloned.id = undefined;
    cloned.name = `${p.name}-copy`;
    cloned.is_default = false;
    cloned.api_key = "";
    cloned.api_key_hint = "";
    setSelectedProfileId("new");
    setForm(cloned);
    setProbeResult(null);
    notify("info", `已基于「${p.name}」创建副本，请填写 API Key 后保存`);
  };

  const applyPreset = (preset: ProviderPreset) => {
    const isPresetDefaultOrEmpty =
      !form.model.trim() || PROVIDER_PRESETS.some((pr) => pr.suggested_model === form.model.trim());
    setForm((prev) => ({
      ...prev,
      name: prev.name.trim() ? prev.name : preset.key,
      format: preset.format,
      base_url: preset.base_url,
      model: isPresetDefaultOrEmpty ? preset.suggested_model : prev.model,
      context_window_k: preset.context_window_k,
      max_tokens: preset.max_tokens,
      max_tokens_field: preset.max_tokens_field,
      prompt_cache_mode: preset.prompt_cache_mode,
      timeout_secs: preset.timeout_secs,
    }));
    setProbeResult(null);
  };

  const extraBodyValidation = useMemo(() => {
    const raw = form.extra_body_json.trim();
    if (!raw || raw === "{}") return { ok: true, msg: "" };
    try {
      const parsed = JSON.parse(raw);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        return { ok: false, msg: "必须为 JSON 对象（例如 {\"top_p\": 0.9}）" };
      }
      return { ok: true, msg: "" };
    } catch (err) {
      return { ok: false, msg: err instanceof Error ? err.message : "JSON 格式错误" };
    }
  }, [form.extra_body_json]);

  const safeFoldChars = useMemo(() => {
    const globalFold = settings?.context_fold_chars ?? 48000;
    const modelCap = Math.max(4, Number(form.context_window_k) || 128) * 1800;
    return Math.max(8000, Math.min(globalFold, modelCap));
  }, [settings?.context_fold_chars, form.context_window_k]);

  const tokenFieldSelectValue = useMemo(() => {
    const f = form.max_tokens_field.trim();
    if (!f) return "max_tokens";
    return TOKEN_FIELD_PRESETS.includes(f) ? f : "__custom__";
  }, [form.max_tokens_field]);

  const handleSaveProfile = async (e: FormEvent) => {
    e.preventDefault();
    if (!extraBodyValidation.ok) {
      notify("error", `extra_body_json 格式错误: ${extraBodyValidation.msg}`);
      return;
    }
    const headersJson = serializeHeadersRows(form.header_rows);
    const bodyJson = form.extra_body_json.trim() || "{}";
    let tempVal: number | null = null;
    if (form.temperature.trim() !== "") {
      const parsed = Number(form.temperature.trim());
      if (!Number.isFinite(parsed) || parsed < 0 || parsed > 2) {
        notify("error", "温度 Temperature 需为 0.0 到 2.0 之间的数值");
        return;
      }
      tempVal = parsed;
    }

    setSavingProfile(true);
    try {
      const payload = {
        id: form.id,
        name: form.name.trim(),
        format: form.format,
        base_url: form.base_url.trim(),
        proxy: form.proxy.trim(),
        model: form.model.trim(),
        api_key: form.api_key.trim(),
        rate_per_second: Math.max(0, Number(form.rate_per_second) || 0),
        rate_per_minute: Math.max(0, Number(form.rate_per_minute) || 0),
        context_window_k: Math.max(4, Math.round(Number(form.context_window_k) || 128)),
        max_tokens: Math.max(0, Math.round(Number(form.max_tokens) || 0)),
        max_tokens_field: form.max_tokens_field.trim(),
        session_header_key: form.session_header_key.trim(),
        priority: Math.round(Number(form.priority) || 0),
        pool_exclude: form.pool_exclude,
        is_default: form.is_default,
        streaming: form.streaming,
        error_rules_json: JSON.stringify(form.error_rules),
        timeout_secs: Math.min(900, Math.max(10, Math.round(Number(form.timeout_secs) || 180))),
        temperature: tempVal,
        reasoning_effort: form.reasoning_effort,
        prompt_cache_mode: form.prompt_cache_mode,
        extra_headers_json: headersJson,
        extra_body_json: bodyJson,
      };
      const saved = await api.post<LlmProfile>("/llm/profiles", payload);
      notify("success", `已保存模型配置「${saved.name}」`);
      setSelectedProfileId(saved.id);
      setForm(profileToForm(saved));
      await loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存模型配置失败");
    } finally {
      setSavingProfile(false);
    }
  };

  const handleFetchModels = async () => {
    setFetchingModels(true);
    try {
      const res = await api.post<{ models: string[] }>("/llm/models", {
        profile_id: form.id,
        format: form.format,
        base_url: form.base_url,
        proxy: form.proxy,
        model: form.model,
        api_key: form.api_key || undefined,
        extra_headers_json: serializeHeadersRows(form.header_rows),
      });
      const list = res.models || [];
      setRemoteModels(list);
      setRemoteModelFilter("");
      notify("success", `已从上游拉取 ${list.length} 个可用模型`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "拉取上游模型失败");
    } finally {
      setFetchingModels(false);
    }
  };

  const handleTestProfile = async (profileId?: number) => {
    setTestingId(profileId ?? "form");
    if (!profileId) setProbeResult(null);
    try {
      const tempParsed =
        form.temperature.trim() !== "" ? Number(form.temperature.trim()) : undefined;
      const payload = profileId
        ? { profile_id: profileId }
        : {
            profile_id: form.id,
            format: form.format,
            base_url: form.base_url,
            proxy: form.proxy,
            model: form.model,
            api_key: form.api_key || undefined,
            max_tokens: form.max_tokens > 0 ? form.max_tokens : undefined,
            max_tokens_field: form.max_tokens_field || undefined,
            session_header_key: form.session_header_key || undefined,
            timeout_secs: form.timeout_secs,
            temperature: Number.isFinite(tempParsed) ? tempParsed : undefined,
            reasoning_effort: form.reasoning_effort,
            prompt_cache_mode: form.prompt_cache_mode,
            extra_headers_json: serializeHeadersRows(form.header_rows),
            extra_body_json: form.extra_body_json.trim() || "{}",
          };
      const res = await api.post<{
        ok: boolean;
        latency_ms: number;
        reply?: string;
        model?: string;
        usage?: { input_tokens: number; output_tokens: number; cache_read_tokens: number };
        error?: string;
      }>("/llm/test", payload);
      if (!profileId) setProbeResult(res);
      if (res.ok) {
        notify("success", `连通正常 (${res.latency_ms}ms): ${res.reply || "OK"}`);
      } else {
        notify("error", res.error || "连接未通过");
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : "连通测试异常";
      if (!profileId) setProbeResult({ ok: false, error: msg });
      notify("error", msg);
    } finally {
      setTestingId(null);
    }
  };

  const handleActivateProfile = async (id: number) => {
    try {
      await api.post(`/llm/profiles/${id}/activate`, {});
      notify("success", "已切换默认主模型");
      await loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "切换失败");
    }
  };

  const handleDeleteProfile = async (id: number) => {
    try {
      await api.del(`/llm/profiles/${id}`);
      notify("success", "已删除模型配置");
      setConfirmDeleteId(null);
      if (selectedProfileId === id) {
        setSelectedProfileId(null);
      }
      await loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除模型失败");
    }
  };

  const handleResetHealth = async () => {
    try {
      await api.post("/llm/health/reset", {});
      notify("success", "已重置所有模型熔断状态与失败计数");
      await loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "重置熔断失败");
    }
  };

  const handleSavePoolPolicy = async () => {
    setSavingPolicy(true);
    try {
      await api.put("/settings", {
        llm_pool_enabled: poolPolicy.llm_pool_enabled,
        llm_pool_bind_fallback: poolPolicy.llm_pool_bind_fallback,
        llm_breaker_soft_trip_after: Math.min(
          20,
          Math.max(1, Number(poolPolicy.llm_breaker_soft_trip_after) || 3)
        ),
        llm_breaker_cooldown_secs: Math.min(
          3600,
          Math.max(0, Number(poolPolicy.llm_breaker_cooldown_secs) || 0)
        ),
        prompt_cache_enabled: poolPolicy.prompt_cache_enabled,
        llm_record: poolPolicy.llm_record,
      });
      notify("success", "全局模型池与熔断策略已保存并生效");
      await loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存池策略失败");
    } finally {
      setSavingPolicy(false);
    }
  };

  const handleSaveGlobalRules = async () => {
    setSavingGlobalRules(true);
    try {
      const res = await api.post<{ rules: LlmErrorRule[] }>("/llm/error-rules", {
        rules: globalRules,
      });
      setGlobalRules(res.rules || []);
      notify("success", "全局错误处理规则已更新");
      await loadAll();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存错误规则失败");
    } finally {
      setSavingGlobalRules(false);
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
      notify("error", err instanceof Error ? err.message : "更新预算失败");
    }
  };

  const handleOpenRecordDetail = async (id: number) => {
    setLoadingRecordDetail(true);
    try {
      const res = await api.get<LlmCallRecordDetail>(`/llm/records/${id}`);
      setInspectRecord(res);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "读取调用详情失败");
    } finally {
      setLoadingRecordDetail(false);
    }
  };

  const handleClearRecords = async () => {
    try {
      const qs = recordTaskFilter.trim()
        ? `?task_id=${encodeURIComponent(recordTaskFilter.trim())}`
        : "";
      const res = await api.del<{ deleted: number }>(`/llm/records${qs}`);
      notify("success", `已清理 ${res.deleted ?? 0} 条调用审计记录`);
      setConfirmClearRecords(false);
      await loadRecords();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "清理失败");
    }
  };

  const filteredRemoteModels = useMemo(() => {
    const q = remoteModelFilter.trim().toLowerCase();
    if (!q) return remoteModels;
    return remoteModels.filter((m) => m.toLowerCase().includes(q));
  }, [remoteModels, remoteModelFilter]);

  const filteredRecords = useMemo(() => {
    if (recordStatusFilter === "all") return records;
    return records.filter((r) => r.status === recordStatusFilter);
  }, [records, recordStatusFilter]);

  const maxDailyTokens = useMemo(
    () =>
      Math.max(
        1,
        ...dailyStats.map((d) => d.input_tokens + d.output_tokens)
      ),
    [dailyStats]
  );

  const budgetPct =
    budgetInfo.daily_token_budget > 0
      ? Math.min(100, Math.round((budgetInfo.today_total / budgetInfo.daily_token_budget) * 100))
      : 0;

  return (
    <div className="space-y-4 min-w-0">
      {/* Header + Top KPI Strip */}
      <div className="sg-card p-4 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-lg font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
            <Cpu className="w-5 h-5 text-slate-800 dark:text-slate-100 shrink-0" />
            <span>大模型配置与调度控制面</span>
          </h1>
          <p className="text-xs text-slate-500 dark:text-slate-400 mt-1">
            全参数模型接入、RPS/RPM 限流、超时与思维链深度控制、熔断故障转移链及调用审计。
          </p>
        </div>

        <div className="flex items-center gap-2 flex-wrap">
          <button
            type="button"
            disabled={loading}
            onClick={() => void loadAll()}
            className="sg-btn-secondary text-xs"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? "animate-spin" : ""}`} />
            <span>刷新状态</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setTab("studio");
              startNewProfile();
            }}
            className="sg-btn-primary text-xs"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>新增模型配置</span>
          </button>
        </div>
      </div>

      <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3">
        <div className="sg-card p-3.5 min-w-0">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>默认主模型</span>
            <Server className="w-4 h-4 text-slate-700 dark:text-slate-200" />
          </div>
          <div className="mt-1.5 font-semibold text-sm text-slate-900 dark:text-slate-100 truncate">
            {activeDefaultProfile ? activeDefaultProfile.name : "尚未配置"}
          </div>
          <div className="mt-1 flex items-center justify-between gap-2 text-xs text-slate-500 dark:text-slate-400">
            <span className="font-mono truncate">
              {activeDefaultProfile ? activeDefaultProfile.model : "请新建并设为默认"}
            </span>
            {activeDefaultProfile && (
              <button
                type="button"
                disabled={testingId === activeDefaultProfile.id}
                onClick={() => void handleTestProfile(activeDefaultProfile.id)}
                className="text-[11px] font-medium hover:underline shrink-0 text-slate-800 dark:text-slate-200"
              >
                {testingId === activeDefaultProfile.id ? "测试中..." : "快测"}
              </button>
            )}
          </div>
        </div>

        <div className="sg-card p-3.5 min-w-0">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>故障转移池</span>
            <ShieldAlert
              className={`w-4 h-4 ${openBreakersCount > 0 ? "text-rose-500" : "text-emerald-500"}`}
            />
          </div>
          <div className="mt-1.5 flex items-baseline justify-between gap-2">
            <span className="text-xl font-bold tabular-nums">
              {poolMembers.length}
              <span className="text-xs font-normal text-slate-400 ml-1">
                / {profiles.length} 活跃池节点
              </span>
            </span>
            {openBreakersCount > 0 && (
              <span className="text-[11px] px-1.5 py-0.5 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 font-medium shrink-0">
                熔断 {openBreakersCount}
              </span>
            )}
          </div>
          <div className="mt-1 flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>软熔断 {poolPolicy.llm_breaker_soft_trip_after} 次</span>
            <button
              type="button"
              onClick={() => void handleResetHealth()}
              className="text-[11px] hover:underline text-slate-700 dark:text-slate-300"
            >
              重置全部熔断
            </button>
          </div>
        </div>

        <div className="sg-card p-3.5 min-w-0">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>今日算力与日预算</span>
            <Gauge className="w-4 h-4 text-slate-700 dark:text-slate-200" />
          </div>
          <div className="mt-1.5 flex items-baseline justify-between gap-2">
            <span className="text-xl font-bold tabular-nums">
              {formatNumber(budgetInfo.today_total)}
              <span className="text-xs font-normal text-slate-400 ml-1">Tokens</span>
            </span>
            <span className="text-xs text-slate-500 dark:text-slate-400 tabular-nums">
              {budgetInfo.daily_token_budget > 0
                ? `上限 ${formatNumber(budgetInfo.daily_token_budget)}`
                : "不限预算"}
            </span>
          </div>
          <div className="mt-2 h-1.5 rounded-full bg-slate-200/70 dark:bg-slate-800 overflow-hidden">
            <div
              className="h-full bg-[#1A1917] dark:bg-[#F3EFE6] rounded-full transition-all"
              style={{ width: `${budgetInfo.daily_token_budget > 0 ? budgetPct : 100}%`, opacity: budgetInfo.daily_token_budget > 0 ? 1 : 0.2 }}
            />
          </div>
        </div>

        <div className="sg-card p-3.5 min-w-0">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>KV Prompt 缓存效率</span>
            <Sparkles className="w-4 h-4 text-emerald-600 dark:text-emerald-400" />
          </div>
          <div className="mt-1.5 flex items-baseline justify-between gap-2">
            <span className="text-xl font-bold tabular-nums">
              {(summary?.token_efficiency?.cache_hit_pct ?? 0).toFixed(1)}%
              <span className="text-xs font-normal text-slate-400 ml-1">命中率</span>
            </span>
            <span className="text-xs text-emerald-700 dark:text-emerald-300 tabular-nums font-medium">
              估省 {formatNumber(summary?.token_efficiency?.est_tokens_saved ?? 0)}
            </span>
          </div>
          <div className="mt-1 text-xs text-slate-500 dark:text-slate-400 truncate">
            全局缓存：{poolPolicy.prompt_cache_enabled ? "已开启" : "已关闭"} · 完整日志：
            {poolPolicy.llm_record ? "开启" : "摘要"}
          </div>
        </div>
      </div>

      {/* 4-Tab Bar */}
      <div className="flex items-center gap-1.5 flex-wrap sg-card p-1.5">
        {(
          [
            { id: "studio", label: "模型与配置工作台", icon: Cpu },
            { id: "failover", label: "故障转移与熔断策略", icon: ShieldAlert },
            { id: "analytics", label: "用量分析与每日预算", icon: BarChart3 },
            { id: "records", label: "调用审计日志", icon: FileSearch },
          ] as const
        ).map((item) => {
          const Icon = item.icon;
          const active = tab === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => setTab(item.id)}
              className={`px-3 py-1.5 rounded-lg text-xs font-semibold inline-flex items-center gap-1.5 transition-colors ${
                active
                  ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                  : "text-slate-600 dark:text-slate-300 hover:bg-[#EEEAE0] dark:hover:bg-[#22201D]"
              }`}
            >
              <Icon className="w-3.5 h-3.5" />
              <span>{item.label}</span>
            </button>
          );
        })}
      </div>

      {/* ================= TAB 1: STUDIO ================= */}
      {tab === "studio" && (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-start min-w-0">
          {/* Left Rail: Profiles List */}
          <div className="lg:col-span-4 sg-card p-3.5 space-y-3 min-w-0">
            <div className="flex items-center justify-between gap-2">
              <h2 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                模型池节点 ({profiles.length})
              </h2>
              <button
                type="button"
                onClick={startNewProfile}
                className="sg-btn-secondary text-xs px-2.5 py-1"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>新建</span>
              </button>
            </div>

            <div className="relative">
              <Search className="w-3.5 h-3.5 text-slate-400 absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="search"
                className="sg-input pl-8 py-1.5 text-xs"
                placeholder="筛选配置名 / Model ID / 地址..."
                value={profileSearch}
                onChange={(e) => setProfileSearch(e.target.value)}
              />
            </div>

            <div className="space-y-2.5 max-h-[68vh] overflow-y-auto pr-0.5">
              {filteredProfiles.length === 0 ? (
                <div className="py-10 text-center border border-dashed border-slate-200 dark:border-slate-800 rounded-xl text-xs text-slate-400">
                  暂无匹配模型配置，点击「新建」添加
                </div>
              ) : (
                filteredProfiles.map((p) => {
                  const selected = selectedProfileId === p.id;
                  const h = healthMap[p.id];
                  const isOpen = h && h.open_until > nowSecs;
                  const coolLeft = isOpen ? Math.max(1, h.open_until - nowSecs) : 0;
                  const bound = boundAgents[String(p.id)] || [];

                  return (
                    <div
                      key={p.id}
                      className={`p-3 rounded-xl border transition-all min-w-0 ${
                        selected
                          ? "border-[#1A1917] bg-[#EEEAE0] dark:border-[#E8E2D6]/75 dark:bg-[#24221F]"
                          : "border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] hover:border-slate-300 dark:hover:border-slate-700"
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => selectProfile(p)}
                        className="w-full text-left space-y-1.5 min-w-0"
                      >
                        <div className="flex items-start justify-between gap-2 min-w-0">
                          <div className="flex items-center gap-1.5 flex-wrap min-w-0">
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
                                默认
                              </span>
                            )}
                            {p.pool_exclude && !p.is_default && (
                              <span className="px-1.5 py-0.5 text-[10px] rounded bg-amber-500/15 text-amber-700 dark:text-amber-300">
                                仅专绑
                              </span>
                            )}
                          </div>
                          <span className="px-1.5 py-0.5 text-[10px] rounded bg-slate-200/70 dark:bg-slate-800 text-slate-600 dark:text-slate-300 font-mono shrink-0">
                            {p.format}
                          </span>
                        </div>

                        <div className="text-xs font-mono text-slate-700 dark:text-slate-200 truncate">
                          {p.model}
                        </div>

                        <div className="flex items-center gap-1.5 flex-wrap text-[11px] text-slate-500 dark:text-slate-400 tabular-nums">
                          <span>{p.context_window_k}K</span>
                          <span>·</span>
                          <span>{p.timeout_secs || 180}s 超时</span>
                          <span>·</span>
                          <span>优先级 {p.priority}</span>
                          <span>·</span>
                          <span>缓存 {p.prompt_cache_mode || "auto"}</span>
                        </div>

                        {(p.rate_per_second > 0 || p.rate_per_minute > 0) && (
                          <div className="text-[11px] font-mono text-slate-500 dark:text-slate-400">
                            限流：
                            {p.rate_per_second > 0 ? `${p.rate_per_second} RPS ` : ""}
                            {p.rate_per_minute > 0 ? `${p.rate_per_minute} RPM` : ""}
                          </div>
                        )}

                        {isOpen && (
                          <div className="text-[11px] text-rose-600 dark:text-rose-400 line-clamp-1">
                            熔断冷却剩余 {coolLeft}s · {h.last_error || "连续异常"}
                          </div>
                        )}
                      </button>

                      {bound.length > 0 && (
                        <div className="mt-2 flex items-center gap-1 flex-wrap">
                          {bound.map((ag) => (
                            <span
                              key={ag.key}
                              className="px-1.5 py-0.5 rounded text-[10px] font-mono bg-[#E6E0D3] dark:bg-[#2C2925] text-slate-700 dark:text-slate-200"
                            >
                              @{ag.key}
                            </span>
                          ))}
                        </div>
                      )}

                      <div className="flex items-center gap-1.5 flex-wrap mt-2.5 pt-2 border-t border-slate-200/80 dark:border-slate-800/80">
                        {!p.is_default && (
                          <button
                            type="button"
                            onClick={() => void handleActivateProfile(p.id)}
                            className="sg-btn-secondary text-[11px] px-2 py-1"
                          >
                            <Check className="w-3 h-3" />
                            <span>设为默认</span>
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={testingId === p.id}
                          onClick={() => void handleTestProfile(p.id)}
                          className="sg-btn-secondary text-[11px] px-2 py-1"
                        >
                          <Activity className="w-3 h-3" />
                          <span>{testingId === p.id ? "测试中" : "快测"}</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => cloneProfile(p)}
                          className="sg-btn-secondary text-[11px] px-2 py-1"
                          title="基于此配置克隆新模型"
                        >
                          <Copy className="w-3 h-3" />
                        </button>
                        {confirmDeleteId === p.id ? (
                          <div className="inline-flex items-center gap-1 ml-auto">
                            <button
                              type="button"
                              onClick={() => void handleDeleteProfile(p.id)}
                              className="px-2 py-1 rounded-lg bg-rose-600 text-white text-[11px] font-medium"
                            >
                              确认删除
                            </button>
                            <button
                              type="button"
                              onClick={() => setConfirmDeleteId(null)}
                              className="sg-btn-secondary text-[11px] px-2 py-1"
                            >
                              取消
                            </button>
                          </div>
                        ) : (
                          <button
                            type="button"
                            onClick={() => setConfirmDeleteId(p.id)}
                            className="sg-btn-secondary text-[11px] px-2 py-1 text-rose-500 ml-auto"
                            title="删除"
                          >
                            <Trash2 className="w-3 h-3" />
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })
              )}
            </div>
          </div>

          {/* Right Workbench: Structured 5-Section Editor */}
          <form onSubmit={handleSaveProfile} className="lg:col-span-8 sg-card p-4 sm:p-5 space-y-5 min-w-0">
            <div className="flex flex-wrap items-center justify-between gap-2 pb-3 border-b border-slate-200 dark:border-slate-800">
              <div className="min-w-0">
                <h2 className="text-base font-bold text-slate-900 dark:text-slate-100 truncate">
                  {form.id ? `编辑模型配置 · ${form.name}` : "新建大模型接入配置"}
                </h2>
                <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                  全字段直通运行引擎，保存后即时热重建模型调度池。
                </p>
              </div>
              <button
                type="button"
                onClick={() => {
                  if (form.id) {
                    const orig = profiles.find((p) => p.id === form.id);
                    if (orig) selectProfile(orig);
                  } else {
                    startNewProfile();
                  }
                }}
                className="sg-btn-secondary text-xs px-2.5 py-1"
              >
                <RotateCcw className="w-3.5 h-3.5" />
                <span>重置修改</span>
              </button>
            </div>

            {/* One-Click Provider Presets */}
            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold text-slate-500 dark:text-slate-400 uppercase tracking-wider">
                常用厂商预设模板（不覆盖已填 API Key）
              </div>
              <div className="flex flex-wrap gap-1.5">
                {PROVIDER_PRESETS.map((pr) => (
                  <button
                    key={pr.key}
                    type="button"
                    onClick={() => applyPreset(pr)}
                    className="px-2.5 py-1 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] hover:border-[#1A1917]/50 dark:hover:border-[#E8E2D6]/50 text-xs font-medium text-slate-700 dark:text-slate-200 transition-colors"
                  >
                    {pr.label}
                  </button>
                ))}
              </div>
            </div>

            {/* Section 1: Identity & Auth */}
            <section className="p-3.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-[#151412] space-y-3">
              <div className="text-xs font-bold text-slate-800 dark:text-slate-200">
                1. 基础接入与身份鉴权
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="min-w-0">
                  <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                    配置名称 *
                  </label>
                  <input
                    className="sg-input text-xs"
                    placeholder="例: claude-sonnet / deepseek-v3"
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    required
                  />
                </div>
                <div className="min-w-0">
                  <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                    接口协议 (Format)
                  </label>
                  <select
                    className="sg-input text-xs"
                    value={form.format}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        format: e.target.value as "openai" | "anthropic" | "openai-responses",
                      })
                    }
                  >
                    <option value="openai">OpenAI Chat Completions (/chat/completions)</option>
                    <option value="anthropic">Anthropic Messages (/v1/messages)</option>
                    <option value="openai-responses">OpenAI Responses API (/responses)</option>
                  </select>
                </div>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="min-w-0">
                  <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                    API Base URL
                  </label>
                  <input
                    className="sg-input font-mono text-xs"
                    placeholder="https://api.openai.com/v1"
                    value={form.base_url}
                    onChange={(e) => setForm({ ...form, base_url: e.target.value })}
                  />
                  <div className="mt-1 text-[11px] font-mono text-slate-500 dark:text-slate-400 break-all">
                    实际请求端点：{resolveEndpointPreview(form.format, form.base_url)}
                  </div>
                </div>
                <div className="min-w-0">
                  <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                    API Key {form.id ? `(当前 ${form.api_key_hint || "未设置"}，留空保留)` : ""}
                  </label>
                  <div className="relative">
                    <input
                      type={showKey ? "text" : "password"}
                      className="sg-input font-mono text-xs pr-9"
                      placeholder={form.id ? "留空则保留原密钥" : "sk-..."}
                      value={form.api_key}
                      onChange={(e) => setForm({ ...form, api_key: e.target.value })}
                    />
                    <button
                      type="button"
                      onClick={() => setShowKey((v) => !v)}
                      className="absolute right-2.5 top-1/2 -translate-y-1/2 text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
                      aria-label={showKey ? "隐藏密钥" : "显示密钥"}
                    >
                      {showKey ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                    </button>
                  </div>
                </div>
              </div>

              <div>
                <div className="flex flex-wrap items-center justify-between gap-2 mb-1">
                  <label className="text-xs font-medium text-slate-600 dark:text-slate-300">
                    模型标识 (Model ID) *
                  </label>
                  <button
                    type="button"
                    disabled={fetchingModels}
                    onClick={() => void handleFetchModels()}
                    className="text-xs font-medium text-slate-700 dark:text-slate-300 hover:underline"
                  >
                    {fetchingModels ? "拉取中..." : "从上游拉取可用模型列表"}
                  </button>
                </div>
                <input
                  className="sg-input font-mono text-xs"
                  placeholder="gpt-4o / claude-sonnet-4-20250514 / deepseek-chat"
                  value={form.model}
                  onChange={(e) => setForm({ ...form, model: e.target.value })}
                  required
                />
                {remoteModels.length > 0 && (
                  <div className="mt-2 p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#1C1A17] space-y-2">
                    {remoteModels.length > 10 && (
                      <input
                        type="search"
                        className="sg-input py-1 text-xs"
                        placeholder={`在 ${remoteModels.length} 个上游模型中过滤...`}
                        value={remoteModelFilter}
                        onChange={(e) => setRemoteModelFilter(e.target.value)}
                      />
                    )}
                    <div className="flex flex-wrap gap-1.5 max-h-28 overflow-y-auto">
                      {filteredRemoteModels.slice(0, 60).map((m) => (
                        <button
                          key={m}
                          type="button"
                          onClick={() => setForm({ ...form, model: m })}
                          className={`px-2 py-0.5 text-[11px] font-mono rounded transition-colors ${
                            form.model === m
                              ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                              : "bg-[#EEEAE0] dark:bg-[#2A2824] text-slate-800 dark:text-slate-200 hover:bg-[#E2DDD0] dark:hover:bg-[#35322D]"
                          }`}
                        >
                          {m}
                        </button>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            </section>

            {/* Section 2: Context & Generation */}
            <section className="p-3.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-[#151412] space-y-3">
              <div className="text-xs font-bold text-slate-800 dark:text-slate-200">
                2. 上下文窗口与生成参数
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div className="min-w-0">
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    上下文窗口 (K Tokens)
                  </label>
                  <input
                    type="number"
                    min={4}
                    max={4096}
                    className="sg-input text-xs tabular-nums"
                    value={form.context_window_k}
                    onChange={(e) =>
                      setForm({ ...form, context_window_k: Number(e.target.value) })
                    }
                  />
                  <div className="mt-1 text-[11px] text-slate-400">
                    自动折算折叠上限约 {formatNumber(safeFoldChars)} 字符
                  </div>
                </div>
                <div className="min-w-0">
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    最大输出 Token (0=不限)
                  </label>
                  <input
                    type="number"
                    min={0}
                    max={262144}
                    className="sg-input text-xs tabular-nums"
                    value={form.max_tokens}
                    onChange={(e) =>
                      setForm({ ...form, max_tokens: Number(e.target.value) })
                    }
                  />
                </div>
                <div className="min-w-0">
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    Token 上限字段名
                  </label>
                  <select
                    className="sg-input text-xs font-mono"
                    value={tokenFieldSelectValue}
                    onChange={(e) => {
                      const v = e.target.value;
                      if (v === "__custom__") {
                        setForm({ ...form, max_tokens_field: form.max_tokens_field || "max_completion_tokens" });
                      } else {
                        setForm({ ...form, max_tokens_field: v === "max_tokens" ? "" : v });
                      }
                    }}
                  >
                    <option value="max_tokens">max_tokens (标准)</option>
                    <option value="max_completion_tokens">max_completion_tokens (o1/o3/GPT-5)</option>
                    <option value="max_output_tokens">max_output_tokens (Responses)</option>
                    <option value="__custom__">自定义字段名...</option>
                  </select>
                  {tokenFieldSelectValue === "__custom__" && (
                    <input
                      className="sg-input text-xs font-mono mt-1.5"
                      placeholder="输入 JSON 字段名"
                      value={form.max_tokens_field}
                      onChange={(e) =>
                        setForm({ ...form, max_tokens_field: e.target.value })
                      }
                    />
                  )}
                </div>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div className="min-w-0">
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    采样温度 (Temperature, 0-2)
                  </label>
                  <input
                    type="number"
                    step="0.05"
                    min={0}
                    max={2}
                    placeholder="留空=模型默认"
                    className="sg-input text-xs tabular-nums"
                    value={form.temperature}
                    onChange={(e) => setForm({ ...form, temperature: e.target.value })}
                  />
                </div>
                <div className="min-w-0">
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    推理深度 (Reasoning / Thinking)
                  </label>
                  <select
                    className="sg-input text-xs"
                    value={form.reasoning_effort}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        reasoning_effort: e.target.value as "" | "low" | "medium" | "high",
                      })
                    }
                  >
                    <option value="">默认不开启</option>
                    <option value="low">low（轻量思考 / Anthropic 2K）</option>
                    <option value="medium">medium（中度思考 / Anthropic 8K）</option>
                    <option value="high">high（深度思考 / Anthropic 16K）</option>
                  </select>
                  {form.format === "anthropic" && form.reasoning_effort !== "" && (
                    <div className="mt-1 text-[11px] text-amber-600 dark:text-amber-400">
                      Anthropic 启用思考模式时自动忽略 Temperature 并放宽 max_tokens
                    </div>
                  )}
                </div>
                <div className="min-w-0">
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    KV Prompt 缓存策略
                  </label>
                  <select
                    className="sg-input text-xs"
                    value={form.prompt_cache_mode}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        prompt_cache_mode: e.target.value as "auto" | "on" | "off",
                      })
                    }
                  >
                    <option value="auto">跟随全局开关 (auto)</option>
                    <option value="on">强制开启 (on)</option>
                    <option value="off">强制关闭 (off，兼容不支缓存网关)</option>
                  </select>
                </div>
              </div>

              <label className="inline-flex items-center gap-2 cursor-pointer text-xs pt-1">
                <input
                  type="checkbox"
                  checked={form.streaming}
                  onChange={(e) => setForm({ ...form, streaming: e.target.checked })}
                />
                <span>启用 SSE 流式响应 (Streaming)</span>
              </label>
            </section>

            {/* Section 3: Rate Limit, Timeout & Network */}
            <section className="p-3.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-[#151412] space-y-3">
              <div className="text-xs font-bold text-slate-800 dark:text-slate-200">
                3. 速率限制、单次超时与网络路由
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div>
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    请求超时 (秒, 10-900)
                  </label>
                  <input
                    type="number"
                    min={10}
                    max={900}
                    className="sg-input text-xs tabular-nums"
                    value={form.timeout_secs}
                    onChange={(e) =>
                      setForm({ ...form, timeout_secs: Number(e.target.value) })
                    }
                  />
                </div>
                <div>
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    每秒请求上限 (RPS, 0=不限)
                  </label>
                  <input
                    type="number"
                    step="0.1"
                    min={0}
                    className="sg-input text-xs tabular-nums"
                    value={form.rate_per_second}
                    onChange={(e) =>
                      setForm({ ...form, rate_per_second: Number(e.target.value) })
                    }
                  />
                </div>
                <div>
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    每分钟请求上限 (RPM, 0=不限)
                  </label>
                  <input
                    type="number"
                    step="1"
                    min={0}
                    className="sg-input text-xs tabular-nums"
                    value={form.rate_per_minute}
                    onChange={(e) =>
                      setForm({ ...form, rate_per_minute: Number(e.target.value) })
                    }
                  />
                </div>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    模型专用代理 (可选)
                  </label>
                  <input
                    className="sg-input font-mono text-xs"
                    placeholder="socks5h://127.0.0.1:7890 或留空直连"
                    value={form.proxy}
                    onChange={(e) => setForm({ ...form, proxy: e.target.value })}
                  />
                </div>
                <div>
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    会话黏性请求头 (Session Header Key)
                  </label>
                  <input
                    className="sg-input font-mono text-xs"
                    placeholder="例: X-Session-Id (用于网关绑定会话)"
                    value={form.session_header_key}
                    onChange={(e) =>
                      setForm({ ...form, session_header_key: e.target.value })
                    }
                  />
                </div>
              </div>
            </section>

            {/* Section 4: Pool & Per-Model Error Rules */}
            <section className="p-3.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-[#151412] space-y-3">
              <div className="text-xs font-bold text-slate-800 dark:text-slate-200">
                4. 调度优先级与单模型错误规则
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 items-center">
                <div>
                  <label className="block text-xs text-slate-600 dark:text-slate-300 mb-1">
                    池调度优先级 (越大越优先)
                  </label>
                  <input
                    type="number"
                    className="sg-input text-xs tabular-nums"
                    value={form.priority}
                    onChange={(e) =>
                      setForm({ ...form, priority: Number(e.target.value) })
                    }
                  />
                </div>
                <label className="inline-flex items-center gap-2 cursor-pointer text-xs pt-4">
                  <input
                    type="checkbox"
                    checked={form.is_default}
                    onChange={(e) =>
                      setForm({ ...form, is_default: e.target.checked })
                    }
                  />
                  <span>设为全局默认主模型</span>
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer text-xs pt-4">
                  <input
                    type="checkbox"
                    checked={form.pool_exclude}
                    onChange={(e) =>
                      setForm({ ...form, pool_exclude: e.target.checked })
                    }
                  />
                  <span>不参与公共故障转移池</span>
                </label>
              </div>

              <div className="pt-2 border-t border-slate-200/80 dark:border-slate-800/80 space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-medium text-slate-600 dark:text-slate-300">
                    单模型错误码覆盖规则（优先于全局规则）
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      setForm({
                        ...form,
                        error_rules: [
                          ...form.error_rules,
                          { status: "429", action: "retry_same", hard_failure: false },
                        ],
                      })
                    }
                    className="sg-btn-secondary text-[11px] px-2 py-1"
                  >
                    <Plus className="w-3 h-3" />
                    <span>添加规则</span>
                  </button>
                </div>

                {form.error_rules.length === 0 ? (
                  <div className="text-[11px] text-slate-400">
                    未配置单模型覆盖规则，将直接继承全局故障转移错误规则。
                  </div>
                ) : (
                  <div className="space-y-1.5">
                    {form.error_rules.map((r, idx) => (
                      <div
                        key={idx}
                        className="flex flex-wrap items-center gap-2 p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#1C1A17]"
                      >
                        <input
                          className="sg-input py-1 px-2 text-xs font-mono w-24"
                          placeholder="429 / 5xx"
                          value={r.status}
                          onChange={(e) => {
                            const next = [...form.error_rules];
                            next[idx] = { ...r, status: e.target.value };
                            setForm({ ...form, error_rules: next });
                          }}
                        />
                        <select
                          className="sg-input py-1 px-2 text-xs w-40"
                          value={r.action}
                          onChange={(e) => {
                            const next = [...form.error_rules];
                            next[idx] = {
                              ...r,
                              action: e.target.value as LlmErrorRule["action"],
                            };
                            setForm({ ...form, error_rules: next });
                          }}
                        >
                          <option value="retry_same">原地退避重试</option>
                          <option value="failover">立即切换备用节点</option>
                          <option value="reject">直接报错中断</option>
                        </select>
                        <label className="inline-flex items-center gap-1.5 text-xs cursor-pointer">
                          <input
                            type="checkbox"
                            checked={r.hard_failure}
                            onChange={(e) => {
                              const next = [...form.error_rules];
                              next[idx] = { ...r, hard_failure: e.target.checked };
                              setForm({ ...form, error_rules: next });
                            }}
                          />
                          <span>立即硬熔断</span>
                        </label>
                        <button
                          type="button"
                          onClick={() =>
                            setForm({
                              ...form,
                              error_rules: form.error_rules.filter((_, i) => i !== idx),
                            })
                          }
                          className="sg-btn-secondary text-xs p-1 text-rose-500 ml-auto"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </section>

            {/* Section 5: Collapsible Advanced Extensions */}
            <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-[#151412]">
              <button
                type="button"
                onClick={() => setAdvancedOpen((v) => !v)}
                className="w-full px-3.5 py-2.5 flex items-center justify-between text-xs font-bold text-slate-800 dark:text-slate-200"
              >
                <span>
                  5. 高级协议扩展（自定义 HTTP Headers · 额外 JSON 请求体）
                </span>
                {advancedOpen ? (
                  <ChevronDown className="w-4 h-4" />
                ) : (
                  <ChevronRight className="w-4 h-4" />
                )}
              </button>

              {advancedOpen && (
                <div className="px-3.5 pb-3.5 pt-2 border-t border-slate-200/80 dark:border-slate-800/80 space-y-4">
                  <div className="space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <label className="text-xs font-medium text-slate-600 dark:text-slate-300">
                        自定义请求头 (Extra HTTP Headers)
                      </label>
                      <button
                        type="button"
                        onClick={() =>
                          setForm({
                            ...form,
                            header_rows: [...form.header_rows, { key: "", value: "" }],
                          })
                        }
                        className="sg-btn-secondary text-[11px] px-2 py-1"
                      >
                        <Plus className="w-3 h-3" />
                        <span>添加请求头</span>
                      </button>
                    </div>
                    {form.header_rows.length === 0 ? (
                      <div className="text-[11px] text-slate-400">
                        无额外请求头，可用于网关鉴权、OpenRouter 标识或自定义租户 Header。
                      </div>
                    ) : (
                      <div className="space-y-1.5">
                        {form.header_rows.map((row, idx) => (
                          <div key={idx} className="grid grid-cols-12 gap-2 items-center">
                            <input
                              className="sg-input col-span-5 py-1 px-2 text-xs font-mono"
                              placeholder="Header-Name"
                              value={row.key}
                              onChange={(e) => {
                                const next = [...form.header_rows];
                                next[idx] = { ...row, key: e.target.value };
                                setForm({ ...form, header_rows: next });
                              }}
                            />
                            <input
                              className="sg-input col-span-6 py-1 px-2 text-xs font-mono"
                              placeholder="Header Value"
                              value={row.value}
                              onChange={(e) => {
                                const next = [...form.header_rows];
                                next[idx] = { ...row, value: e.target.value };
                                setForm({ ...form, header_rows: next });
                              }}
                            />
                            <button
                              type="button"
                              onClick={() =>
                                setForm({
                                  ...form,
                                  header_rows: form.header_rows.filter((_, i) => i !== idx),
                                })
                              }
                              className="sg-btn-secondary col-span-1 py-1 px-1 text-rose-500 justify-center"
                            >
                              <Trash2 className="w-3.5 h-3.5" />
                            </button>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>

                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between gap-2">
                      <label className="text-xs font-medium text-slate-600 dark:text-slate-300">
                        额外 JSON 请求体参数 (Extra Body JSON)
                      </label>
                      <span
                        className={`text-[11px] ${
                          extraBodyValidation.ok
                            ? "text-emerald-600 dark:text-emerald-400"
                            : "text-rose-600 dark:text-rose-400"
                        }`}
                      >
                        {extraBodyValidation.ok ? "JSON 校验通过" : extraBodyValidation.msg}
                      </span>
                    </div>
                    <textarea
                      rows={3}
                      className="sg-input font-mono text-xs"
                      placeholder='{"top_p": 0.9, "seed": 42}'
                      value={form.extra_body_json}
                      onChange={(e) =>
                        setForm({ ...form, extra_body_json: e.target.value })
                      }
                    />
                    <div className="text-[11px] text-slate-400">
                      顶层键自动合并至发往上游的请求 JSON（保留受保护的 model / messages / input 字段不被覆盖）。
                    </div>
                  </div>
                </div>
              )}
            </section>

            {/* Inline Probe Result Banner */}
            {probeResult && (
              <div
                className={`p-3 rounded-xl border text-xs space-y-1 ${
                  probeResult.ok
                    ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-800 dark:text-emerald-200"
                    : "border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-300"
                }`}
              >
                <div className="font-semibold flex items-center justify-between gap-2 flex-wrap">
                  <span>
                    {probeResult.ok
                      ? `连通测试通过 (${probeResult.latency_ms}ms) · ${probeResult.model}`
                      : "连通测试失败"}
                  </span>
                  {probeResult.usage && (
                    <span className="font-mono text-[11px] tabular-nums">
                      in={probeResult.usage.input_tokens} · out={probeResult.usage.output_tokens}
                      {probeResult.usage.cache_read_tokens > 0
                        ? ` · cache=${probeResult.usage.cache_read_tokens}`
                        : ""}
                    </span>
                  )}
                </div>
                <div className="font-mono break-all">
                  {probeResult.ok ? probeResult.reply || "OK" : probeResult.error}
                </div>
              </div>
            )}

            {/* Action Footer */}
            <div className="flex flex-wrap items-center justify-between gap-2 pt-3 border-t border-slate-200 dark:border-slate-800">
              <button
                type="button"
                disabled={testingId === "form"}
                onClick={() => void handleTestProfile(undefined)}
                className="sg-btn-secondary text-xs"
              >
                <Activity className="w-3.5 h-3.5" />
                <span>{testingId === "form" ? "测试中..." : "测试当前参数连通"}</span>
              </button>

              <button
                type="submit"
                disabled={savingProfile || !extraBodyValidation.ok}
                className="sg-btn-primary text-xs"
              >
                <Save className="w-3.5 h-3.5" />
                <span>{savingProfile ? "保存并重建池中..." : "保存模型配置"}</span>
              </button>
            </div>
          </form>
        </div>
      )}

      {/* ================= TAB 2: FAILOVER & BREAKER ================= */}
      {tab === "failover" && (
        <div className="space-y-4 min-w-0">
          {/* Routing Chain Visualization */}
          <div className="sg-card p-4 sm:p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h2 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                  故障转移优先级路由链 ({poolMembers.length} 个池节点)
                </h2>
                <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                  请求优先发往排在最前面的健康节点；若某节点进入熔断冷却，将自动顺延至下一个健康备节点。
                </p>
              </div>
              <button
                type="button"
                onClick={() => void handleResetHealth()}
                className="sg-btn-secondary text-xs"
              >
                <RefreshCw className="w-3.5 h-3.5" />
                <span>重置全部熔断状态</span>
              </button>
            </div>

            {poolMembers.length === 0 ? (
              <div className="py-8 text-center text-xs text-slate-400 border border-dashed border-slate-200 dark:border-slate-800 rounded-xl">
                当前无可参与故障转移的模型，请先配置大模型。
              </div>
            ) : (
              <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3">
                {poolMembers.map((m, idx) => {
                  const h = healthMap[m.id];
                  const isOpen = h && h.open_until > nowSecs;
                  const coolLeft = isOpen ? Math.max(1, h.open_until - nowSecs) : 0;
                  return (
                    <div
                      key={m.id}
                      className={`p-3 rounded-xl border min-w-0 space-y-1.5 ${
                        isOpen
                          ? "border-rose-500/40 bg-rose-500/5"
                          : "border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412]"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-bold text-slate-800 dark:text-slate-100 truncate">
                          #{idx + 1} · {m.name}
                        </span>
                        <span
                          className={`px-1.5 py-0.5 rounded text-[10px] font-medium shrink-0 ${
                            isOpen
                              ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                              : "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                          }`}
                        >
                          {isOpen ? `冷却 ${coolLeft}s` : "健康可用"}
                        </span>
                      </div>
                      <div className="text-xs font-mono text-slate-600 dark:text-slate-300 truncate">
                        {m.model} ({m.format})
                      </div>
                      <div className="text-[11px] text-slate-500 dark:text-slate-400 tabular-nums">
                        优先级 {m.priority} · 超时 {m.timeout_secs || 180}s ·{" "}
                        {m.is_default ? "默认主入口" : "备用转移节点"}
                      </div>
                      {h && h.last_error && (
                        <div className="text-[11px] text-rose-600 dark:text-rose-400 line-clamp-1">
                          最近错误：{h.last_error}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}

            {excludedProfiles.length > 0 && (
              <div className="text-xs text-slate-500 dark:text-slate-400 flex items-center gap-2 flex-wrap pt-2 border-t border-slate-200/80 dark:border-slate-800/80">
                <span>未进公共池模型（仅专绑调用）：</span>
                {excludedProfiles.map((ex) => (
                  <span
                    key={ex.id}
                    className="px-2 py-0.5 rounded bg-[#EEEAE0] dark:bg-[#24221F] font-mono text-[11px] text-slate-700 dark:text-slate-200"
                  >
                    {ex.name} ({ex.model})
                  </span>
                ))}
              </div>
            )}
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
            {/* Global Pool & Breaker Policy */}
            <div className="sg-card p-4 sm:p-5 space-y-4">
              <div className="flex items-center justify-between gap-2">
                <div>
                  <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                    全局调度与熔断器策略
                  </h3>
                  <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                    控制负载均衡开关、绑定模型回退以及 HealthRegistry 连续失败阈值与冷却时长。
                  </p>
                </div>
              </div>

              <div className="space-y-2.5">
                {[
                  {
                    key: "llm_pool_enabled" as const,
                    label: "启用多模型故障转移池",
                    desc: "开启后允许所有未排除的模型按优先级组成自动备援链",
                  },
                  {
                    key: "llm_pool_bind_fallback" as const,
                    label: "任务/Agent 绑定模型异常时自动回退公共池",
                    desc: "即使任务显式指定了某个模型，在故障/限流后仍自动转移至健康备节点",
                  },
                  {
                    key: "prompt_cache_enabled" as const,
                    label: "全局启用 KV Prompt 前缀缓存",
                    desc: "单模型设为「跟随全局 (auto)」时受此开关控制",
                  },
                  {
                    key: "llm_record" as const,
                    label: "录制完整 LLM 请求与响应正文",
                    desc: "开启后调用审计日志保存最高 32 KiB 请求/响应体用于排障分析",
                  },
                ].map((item) => {
                  const checked = poolPolicy[item.key];
                  return (
                    <div
                      key={item.key}
                      className="flex items-center justify-between gap-3 p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412]"
                    >
                      <div className="min-w-0">
                        <div className="text-xs font-semibold text-slate-800 dark:text-slate-100">
                          {item.label}
                        </div>
                        <div className="text-[11px] text-slate-500 dark:text-slate-400 mt-0.5">
                          {item.desc}
                        </div>
                      </div>
                      <button
                        type="button"
                        onClick={() =>
                          setPoolPolicy({ ...poolPolicy, [item.key]: !checked })
                        }
                        className={`px-3 py-1 rounded-full text-xs font-semibold border shrink-0 transition-colors ${
                          checked
                            ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                            : "bg-slate-200/70 text-slate-600 border-slate-300 dark:bg-slate-800 dark:text-slate-400 dark:border-slate-700"
                        }`}
                      >
                        {checked ? "已开启" : "已关闭"}
                      </button>
                    </div>
                  );
                })}
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                    软失败熔断阈值 (连续次数 1-20)
                  </label>
                  <input
                    type="number"
                    min={1}
                    max={20}
                    className="sg-input text-xs tabular-nums"
                    value={poolPolicy.llm_breaker_soft_trip_after}
                    onChange={(e) =>
                      setPoolPolicy({
                        ...poolPolicy,
                        llm_breaker_soft_trip_after: Number(e.target.value),
                      })
                    }
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                    固定冷却秒数 (0=阶梯退避 60/300/1800s)
                  </label>
                  <input
                    type="number"
                    min={0}
                    max={3600}
                    className="sg-input text-xs tabular-nums"
                    value={poolPolicy.llm_breaker_cooldown_secs}
                    onChange={(e) =>
                      setPoolPolicy({
                        ...poolPolicy,
                        llm_breaker_cooldown_secs: Number(e.target.value),
                      })
                    }
                  />
                </div>
              </div>

              <div className="flex justify-end">
                <button
                  type="button"
                  disabled={savingPolicy}
                  onClick={() => void handleSavePoolPolicy()}
                  className="sg-btn-primary text-xs"
                >
                  <Save className="w-3.5 h-3.5" />
                  <span>{savingPolicy ? "保存中..." : "保存全局池与熔断策略"}</span>
                </button>
              </div>
            </div>

            {/* Global Error Rules */}
            <div className="sg-card p-4 sm:p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                    全局错误状态码兜底规则 ({globalRules.length})
                  </h3>
                  <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                    当单模型未单独覆盖某状态码时生效（支持如 402、429、5xx）。
                  </p>
                </div>
                <div className="flex items-center gap-1.5 flex-wrap">
                  <button
                    type="button"
                    onClick={() => setGlobalRules([...RECOMMENDED_ERROR_RULES])}
                    className="sg-btn-secondary text-[11px] px-2.5 py-1"
                  >
                    载入生产推荐
                  </button>
                  <button
                    type="button"
                    onClick={() =>
                      setGlobalRules([
                        ...globalRules,
                        { status: "5xx", action: "retry_same", hard_failure: false },
                      ])
                    }
                    className="sg-btn-secondary text-[11px] px-2.5 py-1"
                  >
                    <Plus className="w-3 h-3" />
                    <span>添加</span>
                  </button>
                </div>
              </div>

              <div className="space-y-2">
                {globalRules.length === 0 ? (
                  <div className="py-8 text-center text-xs text-slate-400 border border-dashed border-slate-200 dark:border-slate-800 rounded-xl">
                    当前使用引擎内置默认策略（429/5xx 自动退避重试，401-404 触发切换）。可点击「载入生产推荐」精细管控。
                  </div>
                ) : (
                  globalRules.map((r, idx) => (
                    <div
                      key={idx}
                      className="flex flex-wrap items-center gap-2 p-2.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412]"
                    >
                      <input
                        className="sg-input py-1 px-2 text-xs font-mono w-24"
                        placeholder="429 / 5xx"
                        value={r.status}
                        onChange={(e) => {
                          const next = [...globalRules];
                          next[idx] = { ...r, status: e.target.value };
                          setGlobalRules(next);
                        }}
                      />
                      <select
                        className="sg-input py-1 px-2 text-xs w-40"
                        value={r.action}
                        onChange={(e) => {
                          const next = [...globalRules];
                          next[idx] = {
                            ...r,
                            action: e.target.value as LlmErrorRule["action"],
                          };
                          setGlobalRules(next);
                        }}
                      >
                        <option value="retry_same">原地退避重试</option>
                        <option value="failover">切换备用模型</option>
                        <option value="reject">直接报错中断</option>
                      </select>
                      <label className="inline-flex items-center gap-1.5 text-xs cursor-pointer">
                        <input
                          type="checkbox"
                          checked={r.hard_failure}
                          onChange={(e) => {
                            const next = [...globalRules];
                            next[idx] = { ...r, hard_failure: e.target.checked };
                            setGlobalRules(next);
                          }}
                        />
                        <span>立即硬熔断</span>
                      </label>
                      <button
                        type="button"
                        onClick={() =>
                          setGlobalRules(globalRules.filter((_, i) => i !== idx))
                        }
                        className="sg-btn-secondary text-xs p-1 text-rose-500 ml-auto"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    </div>
                  ))
                )}
              </div>

              <div className="flex justify-end">
                <button
                  type="button"
                  disabled={savingGlobalRules}
                  onClick={() => void handleSaveGlobalRules()}
                  className="sg-btn-primary text-xs"
                >
                  <Save className="w-3.5 h-3.5" />
                  <span>{savingGlobalRules ? "保存中..." : "保存全局错误规则"}</span>
                </button>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* ================= TAB 3: ANALYTICS & BUDGET ================= */}
      {tab === "analytics" && (
        <div className="space-y-4 min-w-0">
          {/* Daily Budget Card */}
          <div className="sg-card p-4 sm:p-5 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
            <div>
              <h2 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                每日 Token 安全预算熔断配额
              </h2>
              <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                今日已消耗{" "}
                <span className="font-mono font-semibold text-slate-800 dark:text-slate-100">
                  {formatNumber(budgetInfo.today_total)}
                </span>{" "}
                Tokens（设为 0 表示不设每日总上限）。
              </p>
            </div>
            <div className="flex items-center gap-2 flex-wrap">
              <input
                type="number"
                min={0}
                className="sg-input py-1.5 px-2.5 text-xs w-36 font-mono tabular-nums"
                value={budgetInput}
                onChange={(e) => setBudgetInput(e.target.value)}
              />
              <button
                type="button"
                onClick={() => void handleSaveBudget()}
                className="sg-btn-primary text-xs"
              >
                <Save className="w-3.5 h-3.5" />
                <span>更新每日预算</span>
              </button>
              <button
                type="button"
                disabled={loadingAnalytics}
                onClick={() => void loadAnalytics()}
                className="sg-btn-secondary text-xs"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${loadingAnalytics ? "animate-spin" : ""}`} />
                <span>刷新</span>
              </button>
            </div>
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-start">
            {/* Model Breakdown Table */}
            <div className="lg:col-span-7 sg-card p-4 space-y-3 min-w-0">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                按模型统计 Token 消耗与 KV 命中率
              </h3>
              <div className="overflow-x-auto">
                <table className="w-full text-xs text-left">
                  <thead>
                    <tr className="border-b border-slate-200 dark:border-slate-800 text-slate-500 dark:text-slate-400">
                      <th className="py-2 pr-3 font-medium">模型</th>
                      <th className="py-2 px-2 font-medium text-right">调用</th>
                      <th className="py-2 px-2 font-medium text-right">输入</th>
                      <th className="py-2 px-2 font-medium text-right">输出</th>
                      <th className="py-2 pl-2 font-medium text-right">缓存命中</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800/70 tabular-nums">
                    {modelStats.length === 0 ? (
                      <tr>
                        <td colSpan={5} className="py-8 text-center text-slate-400">
                          暂无调用统计记录
                        </td>
                      </tr>
                    ) : (
                      modelStats.map((row) => {
                        const hitPct =
                          row.input_tokens > 0
                            ? Math.min(100, (row.cache_read_tokens / row.input_tokens) * 100)
                            : 0;
                        return (
                          <tr key={row.model}>
                            <td className="py-2 pr-3 font-mono text-slate-800 dark:text-slate-100">
                              {row.model}
                            </td>
                            <td className="py-2 px-2 text-right">{row.calls}</td>
                            <td className="py-2 px-2 text-right">{formatNumber(row.input_tokens)}</td>
                            <td className="py-2 px-2 text-right">{formatNumber(row.output_tokens)}</td>
                            <td className="py-2 pl-2 text-right font-mono text-emerald-700 dark:text-emerald-300">
                              {formatNumber(row.cache_read_tokens)} ({hitPct.toFixed(0)}%)
                            </td>
                          </tr>
                        );
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </div>

            {/* 14-day Daily Bars */}
            <div className="lg:col-span-5 sg-card p-4 space-y-3 min-w-0">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                近 14 日算力趋势
              </h3>
              {dailyStats.length === 0 ? (
                <div className="py-8 text-center text-xs text-slate-400">暂无按日统计记录</div>
              ) : (
                <div className="space-y-2">
                  {dailyStats.map((d) => {
                    const tot = d.input_tokens + d.output_tokens;
                    const pct = Math.max(3, Math.round((tot / maxDailyTokens) * 100));
                    return (
                      <div key={d.day} className="space-y-1 text-xs">
                        <div className="flex items-center justify-between text-slate-600 dark:text-slate-300 tabular-nums">
                          <span className="font-mono">{d.day}</span>
                          <span>
                            {d.calls} 次 · {formatNumber(tot)}
                            {d.cache_read_tokens > 0
                              ? ` (缓存 ${formatNumber(d.cache_read_tokens)})`
                              : ""}
                          </span>
                        </div>
                        <div className="h-2 rounded-full bg-slate-200/70 dark:bg-slate-800 overflow-hidden">
                          <div
                            className="h-full rounded-full bg-[#1A1917] dark:bg-[#F3EFE6]"
                            style={{ width: `${pct}%` }}
                          />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {/* ================= TAB 4: AUDIT RECORDS ================= */}
      {tab === "records" && (
        <div className="sg-card p-4 space-y-3 min-w-0">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 flex-wrap">
              {(
                [
                  { key: "all", label: `全部 (${records.length})` },
                  { key: "ok", label: "成功" },
                  { key: "error", label: "失败" },
                ] as const
              ).map((s) => (
                <button
                  key={s.key}
                  type="button"
                  onClick={() => setRecordStatusFilter(s.key)}
                  className={`px-2.5 py-1 rounded-lg text-xs font-medium ${
                    recordStatusFilter === s.key
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "text-slate-500 dark:text-slate-400 hover:bg-[#EEEAE0] dark:hover:bg-[#22201D]"
                  }`}
                >
                  {s.label}
                </button>
              ))}
              {!poolPolicy.llm_record && (
                <span className="text-[11px] text-amber-600 dark:text-amber-400 inline-flex items-center gap-1 ml-1">
                  <AlertTriangle className="w-3 h-3" />
                  <span>当前仅录制摘要（可在「故障转移与熔断策略」开启完整正文录制）</span>
                </span>
              )}
            </div>

            <div className="flex items-center gap-2 flex-wrap">
              <input
                type="number"
                min={1}
                placeholder="按任务 #ID 过滤"
                className="sg-input py-1 px-2.5 text-xs w-32 tabular-nums"
                value={recordTaskFilter}
                onChange={(e) => setRecordTaskFilter(e.target.value)}
              />
              <button
                type="button"
                disabled={loadingRecords}
                onClick={() => void loadRecords()}
                className="sg-btn-secondary text-xs px-2.5 py-1"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${loadingRecords ? "animate-spin" : ""}`} />
                <span>刷新</span>
              </button>
              {confirmClearRecords ? (
                <div className="inline-flex items-center gap-1">
                  <button
                    type="button"
                    onClick={() => void handleClearRecords()}
                    className="px-2.5 py-1 rounded-lg bg-rose-600 text-white text-xs font-medium"
                  >
                    确认清空
                  </button>
                  <button
                    type="button"
                    onClick={() => setConfirmClearRecords(false)}
                    className="sg-btn-secondary text-xs px-2 py-1"
                  >
                    取消
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  onClick={() => setConfirmClearRecords(true)}
                  className="sg-btn-danger text-xs px-2.5 py-1"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                  <span>清空记录</span>
                </button>
              )}
            </div>
          </div>

          <div className="overflow-x-auto">
            <table className="w-full text-xs text-left">
              <thead>
                <tr className="border-b border-slate-200 dark:border-slate-800 text-slate-500 dark:text-slate-400">
                  <th className="py-2 pr-2 font-medium">时间</th>
                  <th className="py-2 px-2 font-medium">任务 / 会话</th>
                  <th className="py-2 px-2 font-medium">配置 / 模型</th>
                  <th className="py-2 px-2 font-medium text-right">耗时</th>
                  <th className="py-2 px-2 font-medium text-right">Token (入/出/缓存)</th>
                  <th className="py-2 px-2 font-medium">状态</th>
                  <th className="py-2 pl-2 font-medium text-right">详情</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200/70 dark:divide-slate-800/70 tabular-nums">
                {filteredRecords.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="py-10 text-center text-slate-400">
                      {loadingRecords ? "加载审计记录中..." : "暂无调用审计记录"}
                    </td>
                  </tr>
                ) : (
                  filteredRecords.map((rec) => (
                    <tr key={rec.id} className="hover:bg-[#EEEAE0]/40 dark:hover:bg-[#22201D]/60">
                      <td className="py-2 pr-2 whitespace-nowrap text-slate-500 dark:text-slate-400">
                        {formatTimeAgo(rec.created_at)}
                      </td>
                      <td className="py-2 px-2 font-mono">
                        {rec.task_id ? `#${rec.task_id}` : "对话"} · {rec.session_id || "—"}
                      </td>
                      <td className="py-2 px-2 font-mono">
                        {rec.profile_name || "pool"} / {rec.model || "default"}
                      </td>
                      <td className="py-2 px-2 text-right font-mono">{rec.latency_ms}ms</td>
                      <td className="py-2 px-2 text-right font-mono">
                        {rec.input_tokens} / {rec.output_tokens} / {rec.cache_read_tokens}
                      </td>
                      <td className="py-2 px-2">
                        <span
                          className={`px-1.5 py-0.5 rounded text-[10px] font-medium ${
                            rec.status === "ok"
                              ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                              : "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                          }`}
                        >
                          {rec.status}
                        </span>
                      </td>
                      <td className="py-2 pl-2 text-right">
                        <button
                          type="button"
                          disabled={loadingRecordDetail}
                          onClick={() => void handleOpenRecordDetail(rec.id)}
                          className="sg-btn-secondary text-[11px] px-2 py-0.5"
                        >
                          查看
                        </button>
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* Call Record Detail Drawer */}
      <Drawer
        open={!!inspectRecord}
        onClose={() => setInspectRecord(null)}
        title={
          inspectRecord
            ? `调用记录 #${inspectRecord.record.id} · ${inspectRecord.record.model || "pool"}`
            : ""
        }
        subtitle={
          inspectRecord
            ? `${formatDateTime(inspectRecord.record.created_at)} · 耗时 ${inspectRecord.record.latency_ms}ms · ${inspectRecord.record.status}`
            : ""
        }
      >
        {inspectRecord && (
          <div className="space-y-4 text-xs min-w-0">
            <div className="sg-card-elevated p-3 grid grid-cols-2 sm:grid-cols-4 gap-2 tabular-nums">
              <div>
                <div className="text-slate-400">配置节点</div>
                <div className="font-mono font-semibold mt-0.5">
                  {inspectRecord.record.profile_name || "默认池"}
                </div>
              </div>
              <div>
                <div className="text-slate-400">输入 Token</div>
                <div className="font-mono font-semibold mt-0.5">
                  {inspectRecord.record.input_tokens}
                </div>
              </div>
              <div>
                <div className="text-slate-400">输出 Token</div>
                <div className="font-mono font-semibold mt-0.5">
                  {inspectRecord.record.output_tokens}
                </div>
              </div>
              <div>
                <div className="text-slate-400">缓存命中</div>
                <div className="font-mono font-semibold mt-0.5 text-emerald-600 dark:text-emerald-300">
                  {inspectRecord.record.cache_read_tokens}
                </div>
              </div>
            </div>

            {inspectRecord.record.error && (
              <div className="p-3 rounded-xl border border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-300 font-mono break-all">
                {inspectRecord.record.error}
              </div>
            )}

            <div className="space-y-1.5">
              <div className="font-semibold text-slate-600 dark:text-slate-300">请求报文 / 摘要</div>
              <CodeBlock code={inspectRecord.req_json || "(空)"} label="请求 JSON" />
            </div>

            <div className="space-y-1.5">
              <div className="font-semibold text-slate-600 dark:text-slate-300">响应报文 / 摘要</div>
              <CodeBlock code={inspectRecord.resp_json || "(空)"} label="响应 JSON" />
            </div>
          </div>
        )}
      </Drawer>
    </div>
  );
}
