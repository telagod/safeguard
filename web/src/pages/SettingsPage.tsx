import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  Activity,
  Bell,
  Check,
  CheckCircle2,
  Clock,
  Cpu,
  Download,
  Globe,
  KeyRound,
  LogOut,
  Network,
  Play,
  Plug,
  Plus,
  RefreshCw,
  Save,
  Shield,
  ShieldAlert,
  Sliders,
  Sparkles,
  Terminal,
  Trash2,
  Wrench,
} from "lucide-react";
import { Modal } from "../components/Modal";
import { api, getToken } from "../lib/api";
import { formatBytes, formatDateTime, formatNumber } from "../lib/format";
import {
  AgentRecord,
  LlmProfile,
  McpServer,
  SandboxStats,
  SchemaField,
  SchemaGroup,
  SettingsData,
  SettingsSchema,
} from "../types";

type SettingsTier = "required" | "advanced";
type AdvancedSection = "schema" | "guard" | "mcp" | "notify" | "intel" | "ops" | "ext";

interface InterceptRule {
  id: number;
  name: string;
  enabled: boolean;
  priority: number;
  match_target: string;
  match_type: string;
  pattern: string;
  action: string;
  message: string;
}

interface InterceptApproval {
  id: number;
  agent_name: string;
  tool_name: string;
  tool_input: unknown;
  status: string;
  reason: string;
  created_at: number;
}

interface BlacklistRule {
  id: number;
  name: string;
  enabled: boolean;
  kind: string;
  pattern: string;
  reason: string;
}

interface NotifyChannelItem {
  id: number;
  name: string;
  kind: string;
  enabled: boolean;
  mode: string;
  min_severity: string;
  rate_per_min: number;
  config: Record<string, unknown>;
}

interface ScheduledJob {
  id: number;
  name: string;
  enabled: boolean;
  interval_minutes: number;
  title: string;
  goal: string;
  max_workers: number;
  last_task_id: number | null;
  next_run_at: number;
}

interface ServerLogLine {
  ts?: number;
  level?: string;
  target?: string;
  message?: string;
}

interface MetricsData {
  storage?: Record<string, unknown>;
  tokens?: {
    input_tokens?: number;
    output_tokens?: number;
    cache_read_tokens?: number;
  };
  guard?: {
    compiled_rules: number;
    recent_audit_len: number;
  };
  sandbox?: SandboxStats;
  rss_bytes?: number | null;
}

const DEFAULT_LLM_FORM = {
  id: undefined as number | undefined,
  name: "",
  format: "openai" as "openai" | "anthropic" | "openai-responses",
  base_url: "https://api.openai.com/v1",
  proxy: "",
  model: "",
  api_key: "",
  context_window_k: 128,
  max_tokens: 4096,
  priority: 10,
  rate_per_second: 0,
  pool_exclude: false,
  is_default: false,
  streaming: true,
};

export function SettingsPage({
  onRefreshGlobal,
  onLogout,
  notify,
}: {
  onRefreshGlobal: () => void;
  onLogout: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [tier, setTier] = useState<SettingsTier>("required");
  const [advSection, setAdvSection] = useState<AdvancedSection>("schema");

  // Core settings + schema
  const [settings, setSettings] = useState<SettingsData | null>(null);
  const [draft, setDraft] = useState<Record<string, unknown>>({});
  const [secretInputs, setSecretInputs] = useState<Record<string, string>>({});
  const [schema, setSchema] = useState<SettingsSchema | null>(null);
  const [agents, setAgents] = useState<AgentRecord[]>([]);
  const [savingSettings, setSavingSettings] = useState(false);

  // Proxy probe
  const [proxyTesting, setProxyTesting] = useState(false);
  const [proxyResult, setProxyResult] = useState<{
    ok: boolean;
    status_code?: number;
    latency_ms: number;
    error?: string;
  } | null>(null);

  // LLM Pool & Budget
  const [profiles, setProfiles] = useState<LlmProfile[]>([]);
  const [llmModalOpen, setLlmModalOpen] = useState(false);
  const [llmForm, setLlmForm] = useState({ ...DEFAULT_LLM_FORM });
  const [remoteModels, setRemoteModels] = useState<string[]>([]);
  const [fetchingModels, setFetchingModels] = useState(false);
  const [testingProfileId, setTestingProfileId] = useState<number | "form" | null>(null);
  const [savingProfile, setSavingProfile] = useState(false);
  const [budgetInfo, setBudgetInfo] = useState({ daily_token_budget: 0, today_total: 0 });
  const [budgetInput, setBudgetInput] = useState("0");

  // Admin account security
  const [oldPassword, setOldPassword] = useState("");
  const [newUsername, setNewUsername] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [authBusy, setAuthBusy] = useState(false);

  // Advanced: Guard + Blacklist + Approvals
  const [guardRules, setGuardRules] = useState<InterceptRule[]>([]);
  const [approvals, setApprovals] = useState<InterceptApproval[]>([]);
  const [blacklist, setBlacklist] = useState<BlacklistRule[]>([]);
  const [judgeEnabled, setJudgeEnabled] = useState(false);
  const [newRule, setNewRule] = useState({
    name: "",
    match_target: "shell_command",
    match_type: "regex",
    pattern: "",
    action: "ask",
    message: "",
  });
  const [newBlack, setNewBlack] = useState({
    name: "",
    kind: "domain_suffix",
    pattern: "",
    reason: "",
  });

  // Advanced: MCP
  const [mcpServers, setMcpServers] = useState<McpServer[]>([]);
  const [mcpToolsCount, setMcpToolsCount] = useState(0);
  const [newMcp, setNewMcp] = useState({
    name: "",
    transport: "http",
    url: "",
    headers_json: "{}",
  });

  // Advanced: Notify
  const [channels, setChannels] = useState<NotifyChannelItem[]>([]);
  const [newChannel, setNewChannel] = useState({
    name: "",
    kind: "webhook",
    mode: "realtime",
    min_severity: "medium",
    config_json: '{"url":""}',
  });

  // Advanced: Intel creds
  const [fofaCreds, setFofaCreds] = useState({ email: "", key: "", configured: false, reachable: false });
  const [shodanCreds, setShodanCreds] = useState({
    api_key: "",
    base_url: "https://api.shodan.io",
    configured: false,
    reachable: false,
    api_key_hint: "",
  });
  const [ssCreds, setSsCreds] = useState({
    base_url: "",
    api_key: "",
    configured: false,
    api_key_hint: "",
  });

  // Advanced: Ops (Metrics, Schedules, Logs)
  const [metrics, setMetrics] = useState<MetricsData | null>(null);
  const [schedules, setSchedules] = useState<ScheduledJob[]>([]);
  const [newSchedule, setNewSchedule] = useState({
    name: "",
    title: "",
    goal: "",
    interval_minutes: 60,
  });
  const [logs, setLogs] = useState<ServerLogLine[]>([]);

  // Advanced: Extensible KV (`ext.*`)
  const [newExtKey, setNewExtKey] = useState("");
  const [newExtVal, setNewExtVal] = useState("");
  const [extEdits, setExtEdits] = useState<Record<string, string>>({});

  const loadCore = useCallback(async () => {
    try {
      const [sRes, schRes, pRes, aRes, bRes] = await Promise.all([
        api.get<SettingsData>("/settings"),
        api.get<SettingsSchema>("/settings/schema"),
        api.get<{ items: LlmProfile[] }>("/llm/profiles"),
        api.get<{ items: AgentRecord[] }>("/agents"),
        api.get<{ daily_token_budget: number; today_total: number }>("/tokens/budget"),
      ]);
      setSettings(sRes);
      setDraft({ ...(sRes as unknown as Record<string, unknown>) });
      setSchema(schRes);
      setProfiles(pRes.items || []);
      setAgents(aRes.items || []);
      setBudgetInfo(bRes);
      setBudgetInput(String(bRes.daily_token_budget || 0));

      const extMap: Record<string, string> = {};
      for (const [k, v] of Object.entries(sRes.ext || {})) {
        extMap[k] = typeof v === "string" ? v : JSON.stringify(v);
      }
      setExtEdits(extMap);
    } catch (e) {
      notify("error", e instanceof Error ? e.message : "加载设置失败");
    }
  }, [notify]);

  const loadAdvancedData = useCallback(async (section: AdvancedSection) => {
    try {
      if (section === "guard") {
        const [r, ap, bl, j] = await Promise.all([
          api.get<{ items: InterceptRule[] }>("/guard/rules"),
          api.get<{ items: InterceptApproval[] }>("/guard/approvals?status=pending&limit=50"),
          api.get<{ items: BlacklistRule[] }>("/asset-blacklist"),
          api.get<{ enabled?: boolean }>("/guard/judge"),
        ]);
        setGuardRules(r.items || []);
        setApprovals(ap.items || []);
        setBlacklist(bl.items || []);
        setJudgeEnabled(Boolean(j.enabled));
      } else if (section === "mcp") {
        const [srv, tools] = await Promise.all([
          api.get<{ items: McpServer[] }>("/mcp/servers"),
          api.get<{ items: unknown[] }>("/mcp/tools"),
        ]);
        setMcpServers(srv.items || []);
        setMcpToolsCount((tools.items || []).length);
      } else if (section === "notify") {
        const res = await api.get<{ items: NotifyChannelItem[] }>("/notify/channels");
        setChannels(res.items || []);
      } else if (section === "intel") {
        const [fofa, shodan, ss] = await Promise.all([
          api.get<{ email?: string; configured?: boolean; reachable?: boolean }>("/sync/fofa/status"),
          api.get<{ base_url?: string; configured?: boolean; reachable?: boolean; api_key_hint?: string }>(
            "/sync/shodan/status"
          ),
          api.get<{ base_url?: string; configured?: boolean; api_key_hint?: string }>(
            "/sync/scopesentry/status"
          ),
        ]);
        setFofaCreds((prev) => ({
          ...prev,
          email: fofa.email || "",
          configured: Boolean(fofa.configured),
          reachable: Boolean(fofa.reachable),
        }));
        setShodanCreds((prev) => ({
          ...prev,
          base_url: shodan.base_url || "https://api.shodan.io",
          configured: Boolean(shodan.configured),
          reachable: Boolean(shodan.reachable),
          api_key_hint: shodan.api_key_hint || "",
        }));
        setSsCreds((prev) => ({
          ...prev,
          base_url: ss.base_url || "",
          configured: Boolean(ss.configured),
          api_key_hint: ss.api_key_hint || "",
        }));
      } else if (section === "ops") {
        const [m, sc, lg] = await Promise.all([
          api.get<MetricsData>("/metrics"),
          api.get<{ items: ScheduledJob[] }>("/schedules"),
          api.get<{ items: ServerLogLine[] }>("/logs?limit=80"),
        ]);
        setMetrics(m);
        setSchedules(sc.items || []);
        setLogs(lg.items || []);
      }
    } catch (e) {
      notify("error", e instanceof Error ? e.message : "加载高级模块数据失败");
    }
  }, [notify]);

  useEffect(() => {
    loadCore();
  }, [loadCore]);

  useEffect(() => {
    if (tier === "advanced") {
      loadAdvancedData(advSection);
    }
  }, [tier, advSection, loadAdvancedData]);

  const setDraftField = (key: string, val: unknown) => {
    setDraft((prev) => ({ ...prev, [key]: val }));
  };

  const handleSaveTierFields = async (groups: SchemaGroup[]) => {
    setSavingSettings(true);
    try {
      const payload: Record<string, unknown> = {};
      for (const g of groups) {
        for (const f of g.fields || []) {
          if (f.type === "secret") {
            const secretVal = secretInputs[f.key];
            if (secretVal && secretVal.trim()) {
              payload[f.key] = secretVal.trim();
            }
          } else if (draft[f.key] !== undefined) {
            payload[f.key] = draft[f.key];
          }
        }
      }
      const updated = await api.put<SettingsData>("/settings", payload);
      setSettings(updated);
      setDraft({ ...(updated as unknown as Record<string, unknown>) });
      setSecretInputs({});
      notify("success", "配置已保存并即时生效");
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存失败");
    } finally {
      setSavingSettings(false);
    }
  };

  const handleTestProxy = async () => {
    setProxyTesting(true);
    setProxyResult(null);
    try {
      const res = await api.post<{
        ok: boolean;
        status_code?: number;
        latency_ms: number;
        error?: string;
      }>("/settings/proxy-test", {
        proxy_url: String(draft.global_proxy ?? ""),
        target_url: "https://cp.cloudflare.com/generate_204",
      });
      setProxyResult(res);
      if (res.ok) {
        notify("success", `代理连通正常 (${res.latency_ms}ms)`);
      } else {
        notify("error", res.error || "代理测试未通过");
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : "代理测试异常";
      setProxyResult({ ok: false, latency_ms: 0, error: msg });
      notify("error", msg);
    } finally {
      setProxyTesting(false);
    }
  };

  const handleDetectPython = async () => {
    try {
      const res = await api.post<{ python_interpreter: string }>("/settings/detect-python", {});
      setDraftField("python_interpreter", res.python_interpreter);
      notify("success", `检测到解释器: ${res.python_interpreter}`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "自动检测失败");
    }
  };

  const handleDownloadCa = async () => {
    try {
      const tok = getToken();
      const resp = await fetch("/api/v1/proxy/ca.pem", {
        headers: tok ? { Authorization: `Bearer ${tok}` } : {},
      });
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
      const blob = await resp.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "safeguard-ca.pem";
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      notify("success", "已下载 MITM CA 证书");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "证书下载失败");
    }
  };

  // LLM Pool handlers
  const openNewProfile = () => {
    setLlmForm({ ...DEFAULT_LLM_FORM, is_default: profiles.length === 0 });
    setRemoteModels([]);
    setLlmModalOpen(true);
  };

  const openEditProfile = (p: LlmProfile) => {
    setLlmForm({
      id: p.id,
      name: p.name,
      format: p.format,
      base_url: p.base_url,
      proxy: p.proxy,
      model: p.model,
      api_key: "",
      context_window_k: p.context_window_k,
      max_tokens: p.max_tokens,
      priority: p.priority,
      rate_per_second: p.rate_per_second,
      pool_exclude: p.pool_exclude,
      is_default: p.is_default,
      streaming: p.streaming,
    });
    setRemoteModels([]);
    setLlmModalOpen(true);
  };

  const handleFetchModels = async () => {
    setFetchingModels(true);
    try {
      const res = await api.post<{ models: string[] }>("/llm/models", {
        profile_id: llmForm.id,
        format: llmForm.format,
        base_url: llmForm.base_url,
        proxy: llmForm.proxy,
        model: llmForm.model,
        api_key: llmForm.api_key || undefined,
      });
      setRemoteModels(res.models || []);
      notify("success", `拉取到 ${(res.models || []).length} 个模型`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "拉取模型失败");
    } finally {
      setFetchingModels(false);
    }
  };

  const handleTestLlmProfile = async (profileId?: number) => {
    setTestingProfileId(profileId ?? "form");
    try {
      const payload = profileId
        ? { profile_id: profileId }
        : {
            profile_id: llmForm.id,
            format: llmForm.format,
            base_url: llmForm.base_url,
            proxy: llmForm.proxy,
            model: llmForm.model,
            api_key: llmForm.api_key || undefined,
          };
      const res = await api.post<{ ok: boolean; latency_ms: number; reply?: string; error?: string }>(
        "/llm/test",
        payload
      );
      if (res.ok) {
        notify("success", `模型连通成功 (${res.latency_ms}ms): ${res.reply || "OK"}`);
      } else {
        notify("error", res.error || "连接失败");
      }
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "测试请求失败");
    } finally {
      setTestingProfileId(null);
    }
  };

  const handleSaveProfile = async (e: FormEvent) => {
    e.preventDefault();
    setSavingProfile(true);
    try {
      await api.post("/llm/profiles", llmForm);
      notify("success", `已保存模型配置「${llmForm.name}」`);
      setLlmModalOpen(false);
      await loadCore();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存模型配置失败");
    } finally {
      setSavingProfile(false);
    }
  };

  const handleActivateProfile = async (id: number) => {
    try {
      await api.post(`/llm/profiles/${id}/activate`, {});
      notify("success", "已切换默认 LLM 模型");
      await loadCore();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "切换失败");
    }
  };

  const handleDeleteProfile = async (id: number) => {
    try {
      await api.del(`/llm/profiles/${id}`);
      notify("success", "已删除模型配置");
      await loadCore();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除失败");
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

  const handleChangeCredentials = async (e: FormEvent) => {
    e.preventDefault();
    setAuthBusy(true);
    try {
      await api.post("/auth/change-password", {
        old_password: oldPassword,
        new_username: newUsername.trim() || undefined,
        new_password: newPassword || undefined,
      });
      setOldPassword("");
      setNewPassword("");
      notify("success", "管理员凭据已更新");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新失败");
    } finally {
      setAuthBusy(false);
    }
  };

  // Extensible KV helpers
  const parseExtValue = (raw: string): unknown => {
    const t = raw.trim();
    if (t === "true") return true;
    if (t === "false") return false;
    if (t !== "" && !Number.isNaN(Number(t)) && /^-?\d+(\.\d+)?$/.test(t)) return Number(t);
    if ((t.startsWith("{") && t.endsWith("}")) || (t.startsWith("[") && t.endsWith("]"))) {
      try {
        return JSON.parse(t);
      } catch {
        return raw;
      }
    }
    return raw;
  };

  const handleSaveExtKey = async (key: string, val: unknown) => {
    const cleanKey = key.trim();
    if (!cleanKey || /\s/.test(cleanKey)) {
      notify("error", "配置键名不能为空且不能包含空格");
      return;
    }
    try {
      const updated = await api.put<SettingsData>("/settings", {
        ext: { [cleanKey]: val },
      });
      setSettings(updated);
      const extMap: Record<string, string> = {};
      for (const [k, v] of Object.entries(updated.ext || {})) {
        extMap[k] = typeof v === "string" ? v : JSON.stringify(v);
      }
      setExtEdits(extMap);
      notify("success", val === null ? `已删除扩展项 ${cleanKey}` : `已保存扩展项 ${cleanKey}`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新扩展配置失败");
    }
  };

  // Helper to render schema field uniformly
  const renderSchemaField = (field: SchemaField) => {
    const rawVal = draft[field.key];
    if (field.type === "boolean") {
      const checked = Boolean(rawVal);
      return (
        <div
          key={field.key}
          className="flex items-center justify-between gap-3 p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/60 dark:bg-[#151412]"
        >
          <div className="min-w-0">
            <div className="text-sm font-medium text-slate-800 dark:text-slate-100">
              {field.label}
            </div>
            <div className="text-[11px] font-mono text-slate-400">{field.key}</div>
          </div>
          <button
            type="button"
            onClick={() => setDraftField(field.key, !checked)}
            className={`px-3 py-1 rounded-full text-xs font-semibold border transition-colors shrink-0 ${
              checked
                ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-300 border-emerald-500/40"
                : "bg-slate-200/70 dark:bg-slate-800 text-slate-500 border-slate-300 dark:border-slate-700"
            }`}
          >
            {checked ? "已开启" : "已关闭"}
          </button>
        </div>
      );
    }

    if (field.key === "default_agent_key") {
      return (
        <div key={field.key} className="space-y-1.5">
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300">
            {field.label} <span className="font-mono text-slate-400">({field.key})</span>
          </label>
          <select
            className="sg-input"
            value={String(rawVal ?? "worker")}
            onChange={(e) => setDraftField(field.key, e.target.value)}
          >
            {agents.map((a) => (
              <option key={a.key} value={a.key}>
                {a.name} ({a.key}) — {a.role}
              </option>
            ))}
          </select>
        </div>
      );
    }

    if (field.type === "select" && field.options) {
      return (
        <div key={field.key} className="space-y-1.5">
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300">
            {field.label} <span className="font-mono text-slate-400">({field.key})</span>
          </label>
          <select
            className="sg-input"
            value={String(rawVal ?? "")}
            onChange={(e) => setDraftField(field.key, e.target.value)}
          >
            {field.options.map((opt) => (
              <option key={opt} value={opt}>
                {opt}
              </option>
            ))}
          </select>
        </div>
      );
    }

    if (field.type === "number") {
      return (
        <div key={field.key} className="space-y-1.5">
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300">
            {field.label} <span className="font-mono text-slate-400">({field.key})</span>
          </label>
          <input
            type="number"
            min={field.min}
            max={field.max}
            className="sg-input"
            value={Number(rawVal ?? field.default ?? 0)}
            onChange={(e) => setDraftField(field.key, Number(e.target.value))}
          />
        </div>
      );
    }

    if (field.type === "secret") {
      const isSet =
        field.key === "brave_search_api_key"
          ? Boolean(settings?.brave_key_set)
          : field.key === "tavily_search_api_key"
          ? Boolean(settings?.tavily_key_set)
          : false;
      return (
        <div key={field.key} className="space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <label className="text-xs font-medium text-slate-600 dark:text-slate-300">
              {field.label}
            </label>
            <span
              className={`text-[11px] px-1.5 py-0.5 rounded ${
                isSet
                  ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-300"
                  : "bg-slate-200 dark:bg-slate-800 text-slate-500"
              }`}
            >
              {isSet ? "已保存密钥" : "未配置"}
            </span>
          </div>
          <input
            type="password"
            className="sg-input"
            placeholder={isSet ? "留空则保留已保存密钥，输入新值可覆盖" : field.placeholder || "输入 API Key"}
            value={secretInputs[field.key] ?? ""}
            onChange={(e) => setSecretInputs((p) => ({ ...p, [field.key]: e.target.value }))}
          />
        </div>
      );
    }

    if (field.type === "python_path") {
      return (
        <div key={field.key} className="space-y-1.5">
          <label className="block text-xs font-medium text-slate-600 dark:text-slate-300">
            {field.label} <span className="font-mono text-slate-400">({field.key})</span>
          </label>
          <div className="flex items-center gap-2">
            <input
              className="sg-input flex-1 min-w-0 font-mono text-xs"
              placeholder={field.placeholder || "/usr/bin/python3"}
              value={String(rawVal ?? "")}
              onChange={(e) => setDraftField(field.key, e.target.value)}
            />
            <button
              type="button"
              onClick={handleDetectPython}
              className="sg-btn-secondary text-xs shrink-0"
            >
              <Wrench className="w-3.5 h-3.5" />
              <span>自动检测</span>
            </button>
          </div>
        </div>
      );
    }

    // Standard string (with special helpers for global_proxy)
    const isGlobalProxy = field.key === "global_proxy";
    return (
      <div key={field.key} className="space-y-1.5">
        <label className="block text-xs font-medium text-slate-600 dark:text-slate-300">
          {field.label} <span className="font-mono text-slate-400">({field.key})</span>
        </label>
        <div className="flex flex-wrap items-center gap-2">
          <input
            className="sg-input flex-1 min-w-[200px] font-mono text-xs"
            placeholder={field.placeholder || ""}
            value={String(rawVal ?? "")}
            onChange={(e) => setDraftField(field.key, e.target.value)}
          />
          {isGlobalProxy && (
            <>
              <button
                type="button"
                disabled={proxyTesting}
                onClick={handleTestProxy}
                className="sg-btn-secondary text-xs shrink-0"
              >
                <Globe className="w-3.5 h-3.5" />
                <span>{proxyTesting ? "测试中..." : "测试连通"}</span>
              </button>
              <button
                type="button"
                onClick={() => {
                  setDraftField("global_proxy", "");
                  setProxyResult(null);
                }}
                className="sg-btn-secondary text-xs shrink-0"
              >
                清空直连
              </button>
            </>
          )}
        </div>
        {isGlobalProxy && proxyResult && (
          <div
            className={`text-xs px-3 py-2 rounded-lg border ${
              proxyResult.ok
                ? "bg-emerald-50 dark:bg-emerald-500/10 border-emerald-200 dark:border-emerald-500/30 text-emerald-700 dark:text-emerald-300"
                : "bg-rose-50 dark:bg-rose-500/10 border-rose-200 dark:border-rose-500/30 text-rose-700 dark:text-rose-300"
            }`}
          >
            {proxyResult.ok
              ? `代理连通成功：HTTP ${proxyResult.status_code ?? 204}，耗时 ${proxyResult.latency_ms} ms`
              : `代理连接失败 (${proxyResult.latency_ms} ms)：${proxyResult.error || "未知错误"}`}
          </div>
        )}
      </div>
    );
  };

  const requiredGroups = (schema?.tiers.find((t) => t.key === "required")?.groups || []).filter(
    (g) => (g.fields || []).length > 0
  );
  const advancedGroups = (schema?.tiers.find((t) => t.key === "advanced")?.groups || []).filter(
    (g) => (g.fields || []).length > 0
  );

  const activeDefaultProfile = profiles.find((p) => p.is_default) || profiles[0];

  return (
    <div className="space-y-4 min-w-0">
      {/* Header + Tier Switcher */}
      <div className="sg-card p-4 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-lg font-bold text-slate-900 dark:text-slate-100">
            统一系统配置与平台运维
          </h1>
          <p className="text-xs text-slate-500 dark:text-slate-400 mt-1">
            首屏聚焦开箱必须配置（大模型与出口代理）；高阶调优、防护规则、MCP、通知与扩展 KV 集中在高级配置。
          </p>
        </div>

        <div className="inline-flex rounded-lg border border-slate-200 dark:border-slate-700 p-0.5 bg-slate-100/70 dark:bg-slate-900 self-start sm:self-auto">
          <button
            type="button"
            onClick={() => setTier("required")}
            className={`px-3.5 py-1.5 rounded-md text-xs font-semibold inline-flex items-center gap-1.5 transition-colors ${
              tier === "required"
                ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                : "text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
            }`}
          >
            <Sparkles className="w-3.5 h-3.5" />
            <span>必须配置</span>
          </button>
          <button
            type="button"
            onClick={() => setTier("advanced")}
            className={`px-3.5 py-1.5 rounded-md text-xs font-semibold inline-flex items-center gap-1.5 transition-colors ${
              tier === "advanced"
                ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                : "text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
            }`}
          >
            <Sliders className="w-3.5 h-3.5" />
            <span>高级配置与扩展</span>
          </button>
        </div>
      </div>

      {/* =================== REQUIRED TIER =================== */}
      {tier === "required" && (
        <div className="space-y-4 min-w-0">
          {/* Readiness Banner */}
          <div className="sg-card p-4 flex flex-col md:flex-row md:items-center md:justify-between gap-3 bg-gradient-to-r from-[#EFECE4]/80 via-transparent to-[#E8E2D6]/50 dark:from-[#24221F]/80 dark:via-transparent dark:to-[#1C1A17]/50">
            <div className="flex items-start gap-3 min-w-0">
              <div
                className={`w-10 h-10 rounded-xl flex items-center justify-center shrink-0 ${
                  activeDefaultProfile
                    ? "bg-emerald-500/15 text-emerald-500 border border-emerald-500/30"
                    : "bg-amber-500/15 text-amber-500 border border-amber-500/30"
                }`}
              >
                <CheckCircle2 className="w-5 h-5" />
              </div>
              <div className="min-w-0">
                <div className="font-semibold text-sm text-slate-900 dark:text-slate-100">
                  {activeDefaultProfile
                    ? `系统核心就绪 · 默认模型：${activeDefaultProfile.name} (${activeDefaultProfile.model})`
                    : "尚未配置可用 LLM 模型，请先下方添加并激活一个大模型"}
                </div>
                <div className="flex items-center gap-3 text-xs text-slate-500 dark:text-slate-400 mt-1 flex-wrap">
                  <span>出口网络：{settings?.global_proxy ? "已配置上游代理" : "服务器直连"}</span>
                  <span>默认调度 Agent：{settings?.default_agent_key || "worker"}</span>
                  <span>本地 MITM 端口：{settings?.proxy_addr || "未开启"}</span>
                </div>
              </div>
            </div>
            {settings?.proxy_ca_available && (
              <button
                type="button"
                onClick={handleDownloadCa}
                className="sg-btn-secondary text-xs shrink-0 self-start md:self-auto"
              >
                <Download className="w-3.5 h-3.5" />
                <span>下载 MITM CA 证书</span>
              </button>
            )}
          </div>

          {/* LLM Model Pool Card */}
          <div className="sg-card p-4 sm:p-5 space-y-4">
            <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
              <div>
                <h2 className="text-base font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
                  <Cpu className="w-4 h-4 text-slate-700 dark:text-slate-200" />
                  <span>大模型配置与负载均衡池 ({profiles.length})</span>
                </h2>
                <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                  支持 OpenAI / Anthropic / Responses 格式；多模型自动按优先级轮询与熔断故障转移。
                </p>
              </div>
              <div className="flex items-center gap-2 flex-wrap">
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await api.post("/llm/health/reset", {});
                      notify("success", "已重置所有模型熔断与健康计数");
                      loadCore();
                    } catch (e) {
                      notify("error", e instanceof Error ? e.message : "重置失败");
                    }
                  }}
                  className="sg-btn-secondary text-xs"
                >
                  <RefreshCw className="w-3.5 h-3.5" />
                  <span>重置熔断</span>
                </button>
                <button type="button" onClick={openNewProfile} className="sg-btn-primary text-xs">
                  <Plus className="w-3.5 h-3.5" />
                  <span>新增模型配置</span>
                </button>
              </div>
            </div>

            {profiles.length === 0 ? (
              <div className="py-10 text-center border border-dashed border-slate-200 dark:border-slate-800 rounded-xl text-xs text-slate-400">
                暂无模型配置，点击“新增模型配置”接入 OpenAI / DeepSeek / Claude / 本地兼容接口
              </div>
            ) : (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                {profiles.map((p) => (
                  <div
                    key={p.id}
                    className={`p-3.5 rounded-xl border transition-colors ${
                      p.is_default
                        ? "border-[#1A1917]/75 bg-[#EEEAE0] dark:border-[#E8E2D6]/60 dark:bg-[#24221F]"
                        : "border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-[#151412]"
                    }`}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className="font-semibold text-sm text-slate-900 dark:text-slate-100 truncate">
                            {p.name}
                          </span>
                          {p.is_default && (
                            <span className="px-1.5 py-0.5 text-[11px] rounded bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]">
                              默认主模型
                            </span>
                          )}
                          <span className="px-1.5 py-0.5 text-[11px] rounded bg-slate-200/70 dark:bg-slate-800 text-slate-600 dark:text-slate-300 font-mono">
                            {p.format}
                          </span>
                        </div>
                        <div className="text-xs font-mono text-slate-600 dark:text-slate-300 mt-1 truncate">
                          {p.model}
                        </div>
                        <div className="text-[11px] text-slate-400 truncate mt-0.5">
                          {p.base_url || "官方默认地址"} · 密钥 {p.api_key_hint || "已设置"} · 优先级{" "}
                          {p.priority}
                        </div>
                      </div>
                    </div>

                    <div className="flex items-center gap-2 mt-3 flex-wrap">
                      {!p.is_default && (
                        <button
                          type="button"
                          onClick={() => handleActivateProfile(p.id)}
                          className="sg-btn-secondary text-xs px-2.5 py-1"
                        >
                          <Check className="w-3 h-3" />
                          <span>设为默认</span>
                        </button>
                      )}
                      <button
                        type="button"
                        disabled={testingProfileId === p.id}
                        onClick={() => handleTestLlmProfile(p.id)}
                        className="sg-btn-secondary text-xs px-2.5 py-1"
                      >
                        <Activity className="w-3 h-3" />
                        <span>{testingProfileId === p.id ? "测试中..." : "测试连通"}</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => openEditProfile(p)}
                        className="sg-btn-secondary text-xs px-2.5 py-1"
                      >
                        编辑
                      </button>
                      <button
                        type="button"
                        onClick={() => handleDeleteProfile(p.id)}
                        className="sg-btn-danger text-xs px-2.5 py-1"
                      >
                        删除
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}

            {/* Daily token budget bar */}
            <div className="pt-3 border-t border-slate-200 dark:border-slate-800 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2 text-xs">
              <div className="text-slate-500 dark:text-slate-400">
                今日已消耗 Token：
                <span className="font-mono font-semibold text-slate-800 dark:text-slate-200 ml-1">
                  {formatNumber(budgetInfo.today_total)}
                </span>
                <span className="ml-2">(设为 0 表示不限制每日预算)</span>
              </div>
              <div className="flex items-center gap-2">
                <input
                  type="number"
                  min={0}
                  className="sg-input py-1 px-2 text-xs w-32 font-mono"
                  value={budgetInput}
                  onChange={(e) => setBudgetInput(e.target.value)}
                />
                <button
                  type="button"
                  onClick={handleSaveBudget}
                  className="sg-btn-secondary text-xs px-2.5 py-1"
                >
                  更新每日预算
                </button>
              </div>
            </div>
          </div>

          {/* Schema-driven Required Field Groups (Network Proxy & Default Agent) */}
          {requiredGroups.length > 0 && (
            <div className="sg-card p-4 sm:p-5 space-y-4">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div>
                  <h2 className="text-base font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
                    <Network className="w-4 h-4 text-slate-700 dark:text-slate-200" />
                    <span>出口网络与默认调度参数</span>
                  </h2>
                  <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                    决定沙箱与扫描工具出站代理链路及默认承接任务的 Agent。
                  </p>
                </div>
                <button
                  type="button"
                  disabled={savingSettings}
                  onClick={() => handleSaveTierFields(requiredGroups)}
                  className="sg-btn-primary text-xs"
                >
                  <Save className="w-3.5 h-3.5" />
                  <span>{savingSettings ? "保存中..." : "保存以上配置"}</span>
                </button>
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                {requiredGroups.flatMap((g) => g.fields).map((f) => renderSchemaField(f))}
              </div>
            </div>
          )}

          {/* Admin Credentials & Session */}
          <div className="sg-card p-4 sm:p-5 space-y-4">
            <div className="flex items-center justify-between gap-2 flex-wrap">
              <div>
                <h2 className="text-base font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
                  <KeyRound className="w-4 h-4 text-slate-700 dark:text-slate-200" />
                  <span>管理员账号与登录安全</span>
                </h2>
                <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                  在线修改管理员用户名或登录密码；支持退出当前会话。
                </p>
              </div>
              <button type="button" onClick={onLogout} className="sg-btn-danger text-xs">
                <LogOut className="w-3.5 h-3.5" />
                <span>退出当前登录</span>
              </button>
            </div>

            <form
              onSubmit={handleChangeCredentials}
              className="grid grid-cols-1 sm:grid-cols-3 gap-3 items-end"
            >
              <div>
                <label className="block text-xs text-slate-500 dark:text-slate-400 mb-1">
                  当前密码 *
                </label>
                <input
                  type="password"
                  className="sg-input"
                  value={oldPassword}
                  onChange={(e) => setOldPassword(e.target.value)}
                  required
                />
              </div>
              <div>
                <label className="block text-xs text-slate-500 dark:text-slate-400 mb-1">
                  新用户名（可选）
                </label>
                <input
                  className="sg-input"
                  placeholder="留空保持不变"
                  value={newUsername}
                  onChange={(e) => setNewUsername(e.target.value)}
                />
              </div>
              <div>
                <label className="block text-xs text-slate-500 dark:text-slate-400 mb-1">
                  新密码（可选，≥8位）
                </label>
                <div className="flex items-center gap-2">
                  <input
                    type="password"
                    className="sg-input flex-1"
                    placeholder="留空保持不变"
                    value={newPassword}
                    onChange={(e) => setNewPassword(e.target.value)}
                  />
                  <button type="submit" disabled={authBusy} className="sg-btn-primary text-xs shrink-0">
                    {authBusy ? "提交中" : "更新凭据"}
                  </button>
                </div>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* =================== ADVANCED TIER =================== */}
      {tier === "advanced" && (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 min-w-0">
          {/* Left Anchor Nav */}
          <div className="lg:col-span-3 sg-card p-2.5 flex lg:flex-col gap-1 overflow-x-auto lg:overflow-visible">
            {[
              { id: "schema" as const, label: "运行、自动化与搜索", icon: Sliders },
              { id: "guard" as const, label: "Guard 防护与黑名单", icon: Shield },
              { id: "mcp" as const, label: "MCP 外部工具服务", icon: Plug },
              { id: "notify" as const, label: "告警通知渠道", icon: Bell },
              { id: "intel" as const, label: "情报测绘源凭证", icon: Globe },
              { id: "ops" as const, label: "定时巡检与运维日志", icon: Terminal },
              { id: "ext" as const, label: "自定义扩展配置 (ext)", icon: Wrench },
            ].map((item) => {
              const Icon = item.icon;
              const active = advSection === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setAdvSection(item.id)}
                  className={`flex items-center gap-2 px-3 py-2 rounded-lg text-xs font-medium whitespace-nowrap transition-colors ${
                    active
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                      : "text-slate-600 dark:text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800/70"
                  }`}
                >
                  <Icon className="w-3.5 h-3.5 shrink-0" />
                  <span>{item.label}</span>
                </button>
              );
            })}
          </div>

          {/* Right Panel */}
          <div className="lg:col-span-9 min-w-0 space-y-4">
            {/* Section 1: Schema-driven advanced groups */}
            {advSection === "schema" && (
              <div className="sg-card p-4 sm:p-5 space-y-5">
                <div className="flex items-center justify-between gap-2 flex-wrap pb-3 border-b border-slate-200 dark:border-slate-800">
                  <div>
                    <h2 className="text-base font-bold text-slate-900 dark:text-slate-100">
                      运行参数、自动化闭环与外部搜索
                    </h2>
                    <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                      由后端 Schema 驱动渲染，支持并发配额、沙箱超时、Python 解释器、MITM 抓包与简报/自进化开关。
                    </p>
                  </div>
                  <button
                    type="button"
                    disabled={savingSettings}
                    onClick={() => handleSaveTierFields(advancedGroups)}
                    className="sg-btn-primary text-xs"
                  >
                    <Save className="w-3.5 h-3.5" />
                    <span>{savingSettings ? "保存中..." : "保存全部高级参数"}</span>
                  </button>
                </div>

                {advancedGroups.map((g) => (
                  <div key={g.key} className="space-y-3">
                    <div>
                      <h3 className="text-sm font-semibold text-slate-800 dark:text-slate-200">
                        {g.label}
                      </h3>
                      {g.description && (
                        <p className="text-xs text-slate-400 mt-0.5">{g.description}</p>
                      )}
                    </div>
                    <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                      {g.fields.map((f) => renderSchemaField(f))}
                    </div>
                  </div>
                ))}
              </div>
            )}

            {/* Section 2: Guard, Approvals, Blacklist */}
            {advSection === "guard" && (
              <div className="space-y-4">
                <div className="sg-card p-4 flex items-center justify-between gap-3 flex-wrap">
                  <div>
                    <h2 className="text-base font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
                      <ShieldAlert className="w-4 h-4 text-amber-500" />
                      <span>命令拦截、AI 裁判与人工审批</span>
                    </h2>
                    <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                      对高危命令 (`shell_command`)、URL 或工具执行规则拦截与人机审批。
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={async () => {
                      try {
                        const res = await api.post<{ enabled: boolean }>("/guard/judge", {
                          enabled: !judgeEnabled,
                        });
                        setJudgeEnabled(Boolean(res.enabled));
                        notify("success", res.enabled ? "已启用 LLM 安全裁判" : "已关闭 LLM 安全裁判");
                      } catch (e) {
                        notify("error", e instanceof Error ? e.message : "切换失败");
                      }
                    }}
                    className={`px-3 py-1.5 rounded-lg text-xs font-semibold border ${
                      judgeEnabled
                        ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-300 border-emerald-500/40"
                        : "sg-btn-secondary"
                    }`}
                  >
                    AI 危险指令裁判：{judgeEnabled ? "已开启" : "已关闭"}
                  </button>
                </div>

                {/* Pending Approvals */}
                {approvals.length > 0 && (
                  <div className="sg-card p-4 space-y-2 border-amber-500/40">
                    <h3 className="text-sm font-semibold text-amber-600 dark:text-amber-300">
                      待人工审批动作 ({approvals.length})
                    </h3>
                    {approvals.map((ap) => (
                      <div
                        key={ap.id}
                        className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#151412] flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2"
                      >
                        <div className="min-w-0">
                          <div className="text-xs font-semibold text-slate-800 dark:text-slate-200">
                            {ap.agent_name} · <span className="font-mono">{ap.tool_name}</span>
                          </div>
                          <pre className="text-[11px] font-mono text-slate-500 dark:text-slate-400 truncate mt-1">
                            {JSON.stringify(ap.tool_input)}
                          </pre>
                        </div>
                        <div className="flex items-center gap-2 shrink-0">
                          <button
                            type="button"
                            onClick={async () => {
                              await api.post(`/guard/approvals/${ap.id}/decide`, { allow: true });
                              notify("success", "已放行该操作");
                              loadAdvancedData("guard");
                            }}
                            className="sg-btn-primary text-xs px-2.5 py-1"
                          >
                            放行
                          </button>
                          <button
                            type="button"
                            onClick={async () => {
                              await api.post(`/guard/approvals/${ap.id}/decide`, { allow: false });
                              notify("info", "已拒绝该操作");
                              loadAdvancedData("guard");
                            }}
                            className="sg-btn-danger text-xs px-2.5 py-1"
                          >
                            拒绝
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                )}

                {/* Intercept Rules */}
                <div className="sg-card p-4 space-y-3">
                  <h3 className="text-sm font-semibold text-slate-800 dark:text-slate-200">
                    拦截规则 ({guardRules.length})
                  </h3>
                  <form
                    onSubmit={async (e) => {
                      e.preventDefault();
                      try {
                        await api.post("/guard/rules", newRule);
                        setNewRule({ ...newRule, name: "", pattern: "", message: "" });
                        notify("success", "已新增拦截规则");
                        loadAdvancedData("guard");
                      } catch (err) {
                        notify("error", err instanceof Error ? err.message : "新增失败");
                      }
                    }}
                    className="grid grid-cols-1 sm:grid-cols-6 gap-2"
                  >
                    <input
                      className="sg-input text-xs sm:col-span-1"
                      placeholder="规则名称"
                      value={newRule.name}
                      onChange={(e) => setNewRule({ ...newRule, name: e.target.value })}
                      required
                    />
                    <select
                      className="sg-input text-xs sm:col-span-1"
                      value={newRule.match_target}
                      onChange={(e) => setNewRule({ ...newRule, match_target: e.target.value })}
                    >
                      <option value="shell_command">shell_command</option>
                      <option value="tool_name">tool_name</option>
                      <option value="url">url</option>
                      <option value="http_method">http_method</option>
                    </select>
                    <select
                      className="sg-input text-xs sm:col-span-1"
                      value={newRule.action}
                      onChange={(e) => setNewRule({ ...newRule, action: e.target.value })}
                    >
                      <option value="ask">人工确认 (ask)</option>
                      <option value="deny">直接拒绝 (deny)</option>
                      <option value="allow">显式放行 (allow)</option>
                    </select>
                    <input
                      className="sg-input text-xs sm:col-span-2 font-mono"
                      placeholder="正则 / 关键词匹配模式"
                      value={newRule.pattern}
                      onChange={(e) => setNewRule({ ...newRule, pattern: e.target.value })}
                      required
                    />
                    <button type="submit" className="sg-btn-primary text-xs sm:col-span-1">
                      添加规则
                    </button>
                  </form>

                  <div className="space-y-1.5 max-h-60 overflow-y-auto">
                    {guardRules.map((r) => (
                      <div
                        key={r.id}
                        className="p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 flex items-center justify-between gap-2 text-xs"
                      >
                        <div className="min-w-0">
                          <div className="flex items-center gap-2 flex-wrap">
                            <span className="font-semibold text-slate-800 dark:text-slate-100">
                              {r.name}
                            </span>
                            <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 font-mono text-[11px]">
                              {r.match_target} · {r.action}
                            </span>
                          </div>
                          <div className="font-mono text-[11px] text-slate-500 truncate mt-0.5">
                            {r.pattern}
                          </div>
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          <button
                            type="button"
                            onClick={async () => {
                              await api.post(`/guard/rules/${r.id}/toggle`, { enabled: !r.enabled });
                              loadAdvancedData("guard");
                            }}
                            className={`px-2 py-1 rounded text-[11px] border ${
                              r.enabled
                                ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-300 border-emerald-500/30"
                                : "bg-slate-100 dark:bg-slate-800 text-slate-400 border-slate-300 dark:border-slate-700"
                            }`}
                          >
                            {r.enabled ? "启用" : "停用"}
                          </button>
                          <button
                            type="button"
                            onClick={async () => {
                              await api.del(`/guard/rules/${r.id}`);
                              loadAdvancedData("guard");
                            }}
                            className="p-1 text-slate-400 hover:text-rose-500"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>

                {/* Global Asset Blacklist */}
                <div className="sg-card p-4 space-y-3">
                  <h3 className="text-sm font-semibold text-slate-800 dark:text-slate-200">
                    全局目标黑名单 ({blacklist.length})
                  </h3>
                  <form
                    onSubmit={async (e) => {
                      e.preventDefault();
                      try {
                        await api.post("/asset-blacklist", newBlack);
                        setNewBlack({ name: "", kind: "domain_suffix", pattern: "", reason: "" });
                        notify("success", "已添加黑名单规则");
                        loadAdvancedData("guard");
                      } catch (err) {
                        notify("error", err instanceof Error ? err.message : "添加失败");
                      }
                    }}
                    className="grid grid-cols-1 sm:grid-cols-5 gap-2"
                  >
                    <input
                      className="sg-input text-xs"
                      placeholder="名称"
                      value={newBlack.name}
                      onChange={(e) => setNewBlack({ ...newBlack, name: e.target.value })}
                      required
                    />
                    <select
                      className="sg-input text-xs"
                      value={newBlack.kind}
                      onChange={(e) => setNewBlack({ ...newBlack, kind: e.target.value })}
                    >
                      <option value="domain_suffix">域名后缀 (domain_suffix)</option>
                      <option value="cidr">网段 (cidr)</option>
                      <option value="exact_host">精确主机 (exact_host)</option>
                      <option value="regex">正则 (regex)</option>
                    </select>
                    <input
                      className="sg-input text-xs font-mono sm:col-span-2"
                      placeholder="例: .gov.cn 或 10.0.0.0/8"
                      value={newBlack.pattern}
                      onChange={(e) => setNewBlack({ ...newBlack, pattern: e.target.value })}
                      required
                    />
                    <button type="submit" className="sg-btn-primary text-xs">
                      添加禁扫
                    </button>
                  </form>
                  <div className="space-y-1.5">
                    {blacklist.map((b) => (
                      <div
                        key={b.id}
                        className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 flex items-center justify-between text-xs"
                      >
                        <div className="min-w-0 truncate">
                          <span className="font-medium text-slate-800 dark:text-slate-200">{b.name}</span>
                          <span className="mx-2 font-mono font-semibold text-slate-900 dark:text-slate-100">{b.pattern}</span>
                          <span className="text-slate-400">({b.kind})</span>
                        </div>
                        <div className="flex items-center gap-2 shrink-0">
                          <button
                            type="button"
                            onClick={async () => {
                              await api.post(`/asset-blacklist/${b.id}/toggle`, { enabled: !b.enabled });
                              loadAdvancedData("guard");
                            }}
                            className="text-xs underline text-slate-500"
                          >
                            {b.enabled ? "已启用" : "已停用"}
                          </button>
                          <button
                            type="button"
                            onClick={async () => {
                              await api.del(`/asset-blacklist/${b.id}`);
                              loadAdvancedData("guard");
                            }}
                            className="text-rose-500"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              </div>
            )}

            {/* Section 3: MCP Servers */}
            {advSection === "mcp" && (
              <div className="sg-card p-4 sm:p-5 space-y-4">
                <div className="flex items-center justify-between gap-2">
                  <div>
                    <h2 className="text-base font-bold text-slate-900 dark:text-slate-100">
                      MCP 外部工具服务 ({mcpServers.length} · 已发现 {mcpToolsCount} 个工具)
                    </h2>
                    <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                      连接任意兼容 HTTP / SSE 的 MCP Server，发现后即可在“Agent 管理”按需插拔挂载。
                    </p>
                  </div>
                </div>

                <form
                  onSubmit={async (e) => {
                    e.preventDefault();
                    try {
                      await api.post("/mcp/servers", newMcp);
                      setNewMcp({ name: "", transport: "http", url: "", headers_json: "{}" });
                      notify("success", "已保存 MCP 服务");
                      loadAdvancedData("mcp");
                    } catch (err) {
                      notify("error", err instanceof Error ? err.message : "保存失败");
                    }
                  }}
                  className="grid grid-cols-1 sm:grid-cols-6 gap-2"
                >
                  <input
                    className="sg-input text-xs sm:col-span-1"
                    placeholder="服务名"
                    value={newMcp.name}
                    onChange={(e) => setNewMcp({ ...newMcp, name: e.target.value })}
                    required
                  />
                  <select
                    className="sg-input text-xs sm:col-span-1"
                    value={newMcp.transport}
                    onChange={(e) => setNewMcp({ ...newMcp, transport: e.target.value })}
                  >
                    <option value="http">HTTP</option>
                    <option value="sse">SSE</option>
                  </select>
                  <input
                    className="sg-input text-xs font-mono sm:col-span-3"
                    placeholder="https://mcp.example.com/sse"
                    value={newMcp.url}
                    onChange={(e) => setNewMcp({ ...newMcp, url: e.target.value })}
                    required
                  />
                  <button type="submit" className="sg-btn-primary text-xs sm:col-span-1">
                    新增服务
                  </button>
                </form>

                <div className="space-y-2">
                  {mcpServers.length === 0 ? (
                    <div className="py-8 text-center text-xs text-slate-400">暂无 MCP 服务</div>
                  ) : (
                    mcpServers.map((s) => (
                      <div
                        key={s.id}
                        className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2 text-xs"
                      >
                        <div className="min-w-0">
                          <div className="font-semibold text-slate-900 dark:text-slate-100">
                            {s.name}{" "}
                            <span className="ml-1 px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 font-mono text-[11px]">
                              {s.transport}
                            </span>
                          </div>
                          <div className="font-mono text-slate-500 truncate mt-0.5">{s.url}</div>
                        </div>
                        <div className="flex items-center gap-2 shrink-0">
                          <button
                            type="button"
                            onClick={async () => {
                              try {
                                const res = await api.post<{ discovered: number }>(
                                  `/mcp/servers/${s.id}/discover`,
                                  {}
                                );
                                notify("success", `已发现 ${res.discovered} 个工具`);
                                loadAdvancedData("mcp");
                              } catch (err) {
                                notify("error", err instanceof Error ? err.message : "发现失败");
                              }
                            }}
                            className="sg-btn-secondary text-xs px-2.5 py-1"
                          >
                            发现工具
                          </button>
                          <button
                            type="button"
                            onClick={async () => {
                              await api.del(`/mcp/servers/${s.id}`);
                              loadAdvancedData("mcp");
                            }}
                            className="sg-btn-danger text-xs px-2 py-1"
                          >
                            删除
                          </button>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            )}

            {/* Section 4: Notify Channels */}
            {advSection === "notify" && (
              <div className="sg-card p-4 sm:p-5 space-y-4">
                <div>
                  <h2 className="text-base font-bold text-slate-900 dark:text-slate-100">
                    消息通知渠道 ({channels.length})
                  </h2>
                  <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                    支持 Webhook / 飞书 / 钉钉 / 企业微信 / Telegram 告警推送。
                  </p>
                </div>

                <form
                  onSubmit={async (e) => {
                    e.preventDefault();
                    try {
                      await api.post("/notify/channels", newChannel);
                      setNewChannel({ ...newChannel, name: "", config_json: '{"url":""}' });
                      notify("success", "已新增通知渠道");
                      loadAdvancedData("notify");
                    } catch (err) {
                      notify("error", err instanceof Error ? err.message : "添加失败");
                    }
                  }}
                  className="grid grid-cols-1 sm:grid-cols-6 gap-2"
                >
                  <input
                    className="sg-input text-xs sm:col-span-1"
                    placeholder="渠道名"
                    value={newChannel.name}
                    onChange={(e) => setNewChannel({ ...newChannel, name: e.target.value })}
                    required
                  />
                  <select
                    className="sg-input text-xs sm:col-span-1"
                    value={newChannel.kind}
                    onChange={(e) => setNewChannel({ ...newChannel, kind: e.target.value })}
                  >
                    <option value="webhook">webhook</option>
                    <option value="feishu">feishu</option>
                    <option value="dingtalk">dingtalk</option>
                    <option value="wecom">wecom</option>
                    <option value="telegram">telegram</option>
                  </select>
                  <select
                    className="sg-input text-xs sm:col-span-1"
                    value={newChannel.min_severity}
                    onChange={(e) => setNewChannel({ ...newChannel, min_severity: e.target.value })}
                  >
                    <option value="critical">严重+</option>
                    <option value="high">高危+</option>
                    <option value="medium">中危+</option>
                    <option value="low">低危+</option>
                    <option value="info">全部</option>
                  </select>
                  <input
                    className="sg-input text-xs font-mono sm:col-span-2"
                    placeholder='{"url":"https://..."}'
                    value={newChannel.config_json}
                    onChange={(e) => setNewChannel({ ...newChannel, config_json: e.target.value })}
                    required
                  />
                  <button type="submit" className="sg-btn-primary text-xs sm:col-span-1">
                    添加渠道
                  </button>
                </form>

                <div className="space-y-2">
                  {channels.length === 0 ? (
                    <div className="py-8 text-center text-xs text-slate-400">暂无通知渠道</div>
                  ) : (
                    channels.map((ch) => (
                      <div
                        key={ch.id}
                        className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 flex items-center justify-between gap-2 text-xs"
                      >
                        <div className="min-w-0">
                          <span className="font-semibold text-slate-900 dark:text-slate-100">
                            {ch.name}
                          </span>
                          <span className="ml-2 font-mono text-slate-600 dark:text-slate-300">
                            {ch.kind} · {ch.min_severity}
                          </span>
                        </div>
                        <div className="flex items-center gap-2 shrink-0">
                          <button
                            type="button"
                            onClick={async () => {
                              try {
                                await api.post(`/notify/channels/${ch.id}/test`, {});
                                notify("success", "测试消息已发送");
                              } catch (err) {
                                notify("error", err instanceof Error ? err.message : "测试失败");
                              }
                            }}
                            className="sg-btn-secondary text-xs px-2.5 py-1"
                          >
                            测试推送
                          </button>
                          <button
                            type="button"
                            onClick={async () => {
                              await api.del(`/notify/channels/${ch.id}`);
                              loadAdvancedData("notify");
                            }}
                            className="sg-btn-danger text-xs px-2 py-1"
                          >
                            删除
                          </button>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            )}

            {/* Section 5: Threat Intel Creds */}
            {advSection === "intel" && (
              <div className="space-y-4">
                <div className="sg-card p-4 space-y-3">
                  <div className="flex items-center justify-between">
                    <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">FOFA 凭证</h3>
                    <span className="text-xs text-slate-400">
                      {fofaCreds.configured
                        ? fofaCreds.reachable
                          ? "已配置且可用"
                          : "已配置（未连通）"
                        : "未配置"}
                    </span>
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
                    <input
                      className="sg-input text-xs"
                      placeholder="FOFA Email"
                      value={fofaCreds.email}
                      onChange={(e) => setFofaCreds({ ...fofaCreds, email: e.target.value })}
                    />
                    <input
                      type="password"
                      className="sg-input text-xs"
                      placeholder="FOFA Key（留空保留）"
                      value={fofaCreds.key}
                      onChange={(e) => setFofaCreds({ ...fofaCreds, key: e.target.value })}
                    />
                    <button
                      type="button"
                      onClick={async () => {
                        await api.post("/sync/fofa/creds", {
                          email: fofaCreds.email,
                          key: fofaCreds.key,
                        });
                        notify("success", "FOFA 凭证已保存");
                        loadAdvancedData("intel");
                      }}
                      className="sg-btn-primary text-xs"
                    >
                      保存 FOFA 凭证
                    </button>
                  </div>
                </div>

                <div className="sg-card p-4 space-y-3">
                  <div className="flex items-center justify-between">
                    <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">Shodan 凭证</h3>
                    <span className="text-xs text-slate-400">
                      {shodanCreds.configured
                        ? `已配置 (${shodanCreds.api_key_hint})`
                        : "未配置"}
                    </span>
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
                    <input
                      className="sg-input text-xs"
                      placeholder="API Base URL"
                      value={shodanCreds.base_url}
                      onChange={(e) => setShodanCreds({ ...shodanCreds, base_url: e.target.value })}
                    />
                    <input
                      type="password"
                      className="sg-input text-xs"
                      placeholder="Shodan API Key"
                      value={shodanCreds.api_key}
                      onChange={(e) => setShodanCreds({ ...shodanCreds, api_key: e.target.value })}
                    />
                    <button
                      type="button"
                      onClick={async () => {
                        await api.post("/sync/shodan/creds", {
                          base_url: shodanCreds.base_url,
                          api_key: shodanCreds.api_key,
                        });
                        notify("success", "Shodan 凭证已保存");
                        loadAdvancedData("intel");
                      }}
                      className="sg-btn-primary text-xs"
                    >
                      保存 Shodan 凭证
                    </button>
                  </div>
                </div>

                <div className="sg-card p-4 space-y-3">
                  <div className="flex items-center justify-between">
                    <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">
                      ScopeSentry 资产同步凭证
                    </h3>
                    <span className="text-xs text-slate-400">
                      {ssCreds.configured ? `已配置 (${ssCreds.api_key_hint})` : "未配置"}
                    </span>
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
                    <input
                      className="sg-input text-xs"
                      placeholder="https://scopesentry.example.com"
                      value={ssCreds.base_url}
                      onChange={(e) => setSsCreds({ ...ssCreds, base_url: e.target.value })}
                    />
                    <input
                      type="password"
                      className="sg-input text-xs"
                      placeholder="ScopeSentry API Key"
                      value={ssCreds.api_key}
                      onChange={(e) => setSsCreds({ ...ssCreds, api_key: e.target.value })}
                    />
                    <button
                      type="button"
                      onClick={async () => {
                        await api.post("/sync/scopesentry/creds", {
                          base_url: ssCreds.base_url,
                          api_key: ssCreds.api_key,
                        });
                        notify("success", "ScopeSentry 凭证已保存");
                        loadAdvancedData("intel");
                      }}
                      className="sg-btn-primary text-xs"
                    >
                      保存 ScopeSentry
                    </button>
                  </div>
                </div>
              </div>
            )}

            {/* Section 6: Ops Metrics, Schedules, Logs */}
            {advSection === "ops" && (
              <div className="space-y-4">
                {/* Sandbox & Metrics */}
                <div className="sg-card p-4 grid grid-cols-2 sm:grid-cols-4 gap-3 text-xs">
                  <div>
                    <div className="text-slate-400">沙箱模式</div>
                    <div className="font-mono font-semibold text-slate-800 dark:text-slate-100 mt-1">
                      {metrics?.sandbox?.mode || "—"}
                    </div>
                  </div>
                  <div>
                    <div className="text-slate-400">活跃命令 / Shell</div>
                    <div className="font-mono font-semibold text-slate-800 dark:text-slate-100 mt-1">
                      {metrics?.sandbox?.active_commands ?? 0} / {metrics?.sandbox?.active_shells ?? 0}
                    </div>
                  </div>
                  <div>
                    <div className="text-slate-400">已累计回收 / 强杀逃逸</div>
                    <div className="font-mono font-semibold text-slate-800 dark:text-slate-100 mt-1">
                      {metrics?.sandbox?.total_reaped ?? 0} /{" "}
                      {metrics?.sandbox?.total_escaped_killed ?? 0}
                    </div>
                  </div>
                  <div>
                    <div className="text-slate-400">服务内存 RSS</div>
                    <div className="font-mono font-semibold text-slate-800 dark:text-slate-100 mt-1">
                      {metrics?.rss_bytes ? formatBytes(metrics.rss_bytes) : "—"}
                    </div>
                  </div>
                </div>

                {/* Scheduled Jobs */}
                <div className="sg-card p-4 space-y-3">
                  <div className="flex items-center justify-between">
                    <h3 className="text-sm font-semibold text-slate-800 dark:text-slate-200 flex items-center gap-2">
                      <Clock className="w-4 h-4 text-slate-700 dark:text-slate-200" />
                      <span>定时巡检计划 ({schedules.length})</span>
                    </h3>
                  </div>
                  <form
                    onSubmit={async (e) => {
                      e.preventDefault();
                      await api.post("/schedules", newSchedule);
                      setNewSchedule({ name: "", title: "", goal: "", interval_minutes: 60 });
                      notify("success", "已创建定时巡检");
                      loadAdvancedData("ops");
                    }}
                    className="grid grid-cols-1 sm:grid-cols-6 gap-2"
                  >
                    <input
                      className="sg-input text-xs sm:col-span-1"
                      placeholder="计划名"
                      value={newSchedule.name}
                      onChange={(e) => setNewSchedule({ ...newSchedule, name: e.target.value })}
                      required
                    />
                    <input
                      className="sg-input text-xs sm:col-span-1"
                      placeholder="任务标题"
                      value={newSchedule.title}
                      onChange={(e) => setNewSchedule({ ...newSchedule, title: e.target.value })}
                      required
                    />
                    <input
                      className="sg-input text-xs sm:col-span-2"
                      placeholder="执行目标..."
                      value={newSchedule.goal}
                      onChange={(e) => setNewSchedule({ ...newSchedule, goal: e.target.value })}
                      required
                    />
                    <input
                      type="number"
                      min={5}
                      className="sg-input text-xs sm:col-span-1"
                      value={newSchedule.interval_minutes}
                      onChange={(e) =>
                        setNewSchedule({ ...newSchedule, interval_minutes: Number(e.target.value) })
                      }
                    />
                    <button type="submit" className="sg-btn-primary text-xs sm:col-span-1">
                      新增计划
                    </button>
                  </form>

                  <div className="space-y-1.5">
                    {schedules.map((sc) => (
                      <div
                        key={sc.id}
                        className="p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 flex items-center justify-between gap-2 text-xs"
                      >
                        <div className="min-w-0">
                          <span className="font-semibold text-slate-800 dark:text-slate-100">
                            {sc.name}
                          </span>
                          <span className="ml-2 text-slate-400">
                            每 {sc.interval_minutes} 分钟 · {sc.title}
                          </span>
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          <button
                            type="button"
                            onClick={async () => {
                              await api.post(`/schedules/${sc.id}/run`, {});
                              notify("success", "已触发立即执行");
                              loadAdvancedData("ops");
                            }}
                            className="sg-btn-secondary text-xs px-2 py-1"
                          >
                            <Play className="w-3 h-3" />
                            <span>立即运行</span>
                          </button>
                          <button
                            type="button"
                            onClick={async () => {
                              await api.del(`/schedules/${sc.id}`);
                              loadAdvancedData("ops");
                            }}
                            className="text-rose-500 p-1"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>

                {/* Live Server Logs */}
                <div className="sg-card p-4 space-y-2">
                  <div className="flex items-center justify-between">
                    <h3 className="text-sm font-semibold text-slate-800 dark:text-slate-200">
                      近期服务运行日志
                    </h3>
                    <button
                      type="button"
                      onClick={() => loadAdvancedData("ops")}
                      className="sg-btn-secondary text-xs px-2.5 py-1"
                    >
                      <RefreshCw className="w-3 h-3" />
                      <span>刷新日志</span>
                    </button>
                  </div>
                  <div className="rounded-xl bg-slate-950 text-slate-200 p-3 font-mono text-[11px] max-h-64 overflow-y-auto space-y-1">
                    {logs.length === 0 ? (
                      <div className="text-slate-500">暂无最近日志</div>
                    ) : (
                      logs.map((l, idx) => (
                        <div key={idx} className="break-all">
                          <span className="text-slate-500">
                            {l.ts ? formatDateTime(l.ts) : ""}
                          </span>{" "}
                          <span
                            className={
                              l.level === "error"
                                ? "text-rose-400"
                                : l.level === "warn"
                                ? "text-amber-400"
                                : "text-stone-300"
                            }
                          >
                            [{(l.level || "info").toUpperCase()}]
                          </span>{" "}
                          <span className="text-slate-400">{l.target}</span> {l.message}
                        </div>
                      ))
                    )}
                  </div>
                </div>
              </div>
            )}

            {/* Section 7: Extensible KV (`ext.*`) */}
            {advSection === "ext" && (
              <div className="sg-card p-4 sm:p-5 space-y-4">
                <div>
                  <h2 className="text-base font-bold text-slate-900 dark:text-slate-100">
                    可扩展自定义配置项 (`ext.*`)
                  </h2>
                  <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
                    用于热插拔未来插件、自定义脚本参数与策略阈值（自动识别布尔/数字/JSON/字符串）。
                  </p>
                </div>

                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    handleSaveExtKey(newExtKey, parseExtValue(newExtVal));
                    setNewExtKey("");
                    setNewExtVal("");
                  }}
                  className="grid grid-cols-1 sm:grid-cols-5 gap-2"
                >
                  <input
                    className="sg-input text-xs font-mono sm:col-span-2"
                    placeholder="键名，如 custom.scan_depth"
                    value={newExtKey}
                    onChange={(e) => setNewExtKey(e.target.value)}
                    required
                  />
                  <input
                    className="sg-input text-xs font-mono sm:col-span-2"
                    placeholder="值，如 3 或 true 或 JSON"
                    value={newExtVal}
                    onChange={(e) => setNewExtVal(e.target.value)}
                    required
                  />
                  <button type="submit" className="sg-btn-primary text-xs sm:col-span-1">
                    <Plus className="w-3.5 h-3.5" />
                    <span>添加配置</span>
                  </button>
                </form>

                <div className="space-y-2">
                  {Object.keys(extEdits).length === 0 ? (
                    <div className="py-8 text-center text-xs text-slate-400 border border-dashed border-slate-200 dark:border-slate-800 rounded-xl">
                      暂无自定义 `ext.*` 配置项，可随时在上方添加扩展。
                    </div>
                  ) : (
                    Object.entries(extEdits).map(([k, val]) => (
                      <div
                        key={k}
                        className="p-2.5 rounded-xl border border-slate-200 dark:border-slate-800 flex flex-col sm:flex-row sm:items-center gap-2"
                      >
                        <div className="font-mono text-xs font-semibold text-slate-900 dark:text-slate-100 sm:w-56 shrink-0 truncate">
                          ext.{k}
                        </div>
                        <input
                          className="sg-input text-xs font-mono flex-1 min-w-0"
                          value={val}
                          onChange={(e) => setExtEdits((p) => ({ ...p, [k]: e.target.value }))}
                        />
                        <div className="flex items-center gap-1.5 shrink-0">
                          <button
                            type="button"
                            onClick={() => handleSaveExtKey(k, parseExtValue(val))}
                            className="sg-btn-secondary text-xs px-2.5 py-1"
                          >
                            保存
                          </button>
                          <button
                            type="button"
                            onClick={() => handleSaveExtKey(k, null)}
                            className="sg-btn-danger text-xs px-2 py-1"
                            aria-label="删除扩展项"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {/* LLM Profile Modal */}
      <Modal
        open={llmModalOpen}
        onClose={() => setLlmModalOpen(false)}
        title={llmForm.id ? `编辑模型配置 · ${llmForm.name}` : "新增大模型配置"}
        subtitle="支持 OpenAI Chat / OpenAI Responses / Anthropic Claude 接口协议"
      >
        <form onSubmit={handleSaveProfile} className="space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                配置名称 *
              </label>
              <input
                className="sg-input"
                placeholder="例: deepseek-v3 或 claude-sonnet"
                value={llmForm.name}
                onChange={(e) => setLlmForm({ ...llmForm, name: e.target.value })}
                required
              />
            </div>
            <div>
              <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                协议格式
              </label>
              <select
                className="sg-input"
                value={llmForm.format}
                onChange={(e) =>
                  setLlmForm({
                    ...llmForm,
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

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                API Base URL
              </label>
              <input
                className="sg-input font-mono text-xs"
                placeholder="https://api.openai.com/v1"
                value={llmForm.base_url}
                onChange={(e) => setLlmForm({ ...llmForm, base_url: e.target.value })}
              />
            </div>
            <div>
              <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                API Key {llmForm.id ? "(留空则保留原密钥)" : ""}
              </label>
              <input
                type="password"
                className="sg-input font-mono text-xs"
                placeholder="sk-..."
                value={llmForm.api_key}
                onChange={(e) => setLlmForm({ ...llmForm, api_key: e.target.value })}
              />
            </div>
          </div>

          <div>
            <div className="flex items-center justify-between gap-2 mb-1">
              <label className="text-xs font-medium text-slate-600 dark:text-slate-300">
                模型标识 (Model ID) *
              </label>
              <button
                type="button"
                disabled={fetchingModels}
                onClick={handleFetchModels}
                className="text-xs text-slate-700 dark:text-slate-300 hover:underline"
              >
                {fetchingModels ? "拉取中..." : "从上游拉取可用模型列表"}
              </button>
            </div>
            <input
              className="sg-input font-mono text-xs"
              placeholder="gpt-4o / claude-sonnet-4-20250514 / deepseek-chat"
              value={llmForm.model}
              onChange={(e) => setLlmForm({ ...llmForm, model: e.target.value })}
              required
            />
            {remoteModels.length > 0 && (
              <div className="flex flex-wrap gap-1.5 mt-2 max-h-24 overflow-y-auto">
                {remoteModels.slice(0, 30).map((m) => (
                  <button
                    key={m}
                    type="button"
                    onClick={() => setLlmForm({ ...llmForm, model: m })}
                    className="px-2 py-0.5 text-[11px] font-mono rounded bg-slate-100 dark:bg-slate-800 hover:bg-slate-200 dark:hover:bg-slate-700 text-slate-800 dark:text-slate-200"
                  >
                    {m}
                  </button>
                ))}
              </div>
            )}
          </div>

          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
            <div>
              <label className="block text-xs text-slate-500 mb-1">上下文 (K)</label>
              <input
                type="number"
                className="sg-input text-xs"
                value={llmForm.context_window_k}
                onChange={(e) =>
                  setLlmForm({ ...llmForm, context_window_k: Number(e.target.value) })
                }
              />
            </div>
            <div>
              <label className="block text-xs text-slate-500 mb-1">最大输出 Token</label>
              <input
                type="number"
                className="sg-input text-xs"
                value={llmForm.max_tokens}
                onChange={(e) => setLlmForm({ ...llmForm, max_tokens: Number(e.target.value) })}
              />
            </div>
            <div>
              <label className="block text-xs text-slate-500 mb-1">优先级</label>
              <input
                type="number"
                className="sg-input text-xs"
                value={llmForm.priority}
                onChange={(e) => setLlmForm({ ...llmForm, priority: Number(e.target.value) })}
              />
            </div>
            <div>
              <label className="block text-xs text-slate-500 mb-1">独立代理 (可选)</label>
              <input
                className="sg-input text-xs font-mono"
                placeholder="直连留空"
                value={llmForm.proxy}
                onChange={(e) => setLlmForm({ ...llmForm, proxy: e.target.value })}
              />
            </div>
          </div>

          <div className="flex items-center gap-4 flex-wrap text-xs pt-1">
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={llmForm.is_default}
                onChange={(e) => setLlmForm({ ...llmForm, is_default: e.target.checked })}
              />
              <span>设为默认模型</span>
            </label>
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={llmForm.streaming}
                onChange={(e) => setLlmForm({ ...llmForm, streaming: e.target.checked })}
              />
              <span>启用流式响应</span>
            </label>
            <label className="inline-flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                checked={llmForm.pool_exclude}
                onChange={(e) => setLlmForm({ ...llmForm, pool_exclude: e.target.checked })}
              />
              <span>不参与负载均衡自动调度</span>
            </label>
          </div>

          <div className="flex items-center justify-between gap-2 pt-3 border-t border-slate-200 dark:border-slate-800">
            <button
              type="button"
              disabled={testingProfileId === "form"}
              onClick={() => handleTestLlmProfile(undefined)}
              className="sg-btn-secondary text-xs"
            >
              <Activity className="w-3.5 h-3.5" />
              <span>{testingProfileId === "form" ? "测试中..." : "测试对话连通"}</span>
            </button>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setLlmModalOpen(false)}
                className="sg-btn-secondary text-xs"
              >
                取消
              </button>
              <button type="submit" disabled={savingProfile} className="sg-btn-primary text-xs">
                {savingProfile ? "保存中..." : "保存配置"}
              </button>
            </div>
          </div>
        </form>
      </Modal>
    </div>
  );
}
