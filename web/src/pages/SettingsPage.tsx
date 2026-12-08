import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  Bell,
  CheckCircle2,
  Clock,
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
import { ModelSettingsSection } from "../components/ModelSettingsSection";
import { SystemUpdateCard } from "../components/SystemUpdateCard";
import { ConfirmDialog } from "../components/ui/ConfirmDialog";
import { api, downloadBlob, setToken } from "../lib/api";
import { formatBytes, formatDateTime } from "../lib/format";
import {
  AgentRecord,
  LlmProfile,
  LlmProfilesResponse,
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

const NOTIFY_CONFIG_TEMPLATES: Record<string, string> = {
  webhook: '{"webhook_url":"https://..."}',
  feishu: '{"webhook_url":"https://open.feishu.cn/open-apis/bot/v2/hook/..."}',
  dingtalk: '{"webhook_url":"https://oapi.dingtalk.com/robot/send?access_token=...","secret":""}',
  wecom: '{"webhook_url":"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..."}',
  telegram: '{"bot_token":"123456:ABC...","chat_id":"-1001234567890"}',
  email: '{"smtp_host":"smtp.example.com","smtp_port":587,"username":"","password":"","from":"safeguard@example.com","to":"sec@example.com","starttls":true}',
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
  const [confirmAction, setConfirmAction] = useState<{
    title: string;
    description: string;
    run: () => Promise<void>;
  } | null>(null);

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

  // LLM Pool overview
  const [profiles, setProfiles] = useState<LlmProfile[]>([]);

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
    priority: 100,
    message: "",
  });
  const [newBlack, setNewBlack] = useState({
    name: "",
    kind: "domain",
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
    config_json: NOTIFY_CONFIG_TEMPLATES.webhook,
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
      const [sRes, schRes, pRes, aRes] = await Promise.all([
        api.get<SettingsData>("/settings"),
        api.get<SettingsSchema>("/settings/schema"),
        api.get<LlmProfilesResponse>("/llm/profiles"),
        api.get<{ items: AgentRecord[] }>("/agents"),
      ]);
      setSettings(sRes);
      setDraft({ ...(sRes as unknown as Record<string, unknown>) });
      setSchema(schRes);
      setProfiles(pRes.items || []);
      setAgents(aRes.items || []);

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
      await downloadBlob("/proxy/ca.pem", "safeguard-ca.pem");
      notify("success", "已下载 MITM CA 证书");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "证书下载失败");
    }
  };

  const handleChangeCredentials = async (e: FormEvent) => {
    e.preventDefault();
    setAuthBusy(true);
    try {
      const res = await api.post<{ ok: boolean; token?: string | null }>(
        "/auth/change-password",
        {
          old_password: oldPassword,
          new_username: newUsername.trim() || undefined,
          new_password: newPassword || undefined,
        },
        { skipAuthRedirect: true }
      );
      if (res?.token) {
        setToken(res.token);
      }
      setOldPassword("");
      setNewPassword("");
      notify("success", "管理员凭据已更新（旧会话已自动失效）");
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
          <label
            className="block text-xs font-medium text-slate-700 dark:text-slate-300"
            title={field.key}
          >
            {field.label}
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
          <label
            className="block text-xs font-medium text-slate-700 dark:text-slate-300"
            title={field.key}
          >
            {field.label}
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
        <label
          className="block text-xs font-medium text-slate-700 dark:text-slate-300"
          title={field.key}
        >
          {field.label}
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
    <div className="space-y-5 min-w-0">
      {/* Compact Header + Tier Switcher (No duplicate boxed card) */}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="min-w-0">
          <div className="sg-kicker">PLATFORM CONFIGURATION</div>
          <h1 className="text-[20px] sm:text-[22px] font-semibold tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC] mt-0.5">
            平台设置与运维
          </h1>
        </div>

        <div className="inline-flex rounded-lg border border-[var(--border-hairline)] p-0.5 bg-[var(--bg-subtle)] self-start sm:self-auto">
          <button
            type="button"
            onClick={() => setTier("required")}
            className={`px-3 py-1 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors ${
              tier === "required"
                ? "bg-[var(--bg-surface)] text-slate-900 dark:text-[#F3F1EC] shadow-sm"
                : "text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
            }`}
          >
            <Sparkles className="w-3.5 h-3.5" />
            <span>基础核心</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setTier("advanced");
              setAdvSection("ops");
            }}
            className={`px-3 py-1 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors ${
              tier === "advanced" && advSection === "ops"
                ? "bg-[var(--bg-surface)] text-slate-900 dark:text-[#F3F1EC] shadow-sm"
                : "text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
            }`}
          >
            <RefreshCw className="w-3.5 h-3.5" />
            <span>版本与热更新</span>
          </button>
          <button
            type="button"
            onClick={() => setTier("advanced")}
            className={`px-3 py-1 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors ${
              tier === "advanced"
                ? "bg-[var(--bg-surface)] text-slate-900 dark:text-[#F3F1EC] shadow-sm"
                : "text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
            }`}
          >
            <Sliders className="w-3.5 h-3.5" />
            <span>防护、集成与高级参数</span>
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

          {/* Inline DeepSeek-Harness Style Model Settings Section */}
          <ModelSettingsSection
            onRefreshGlobal={() => {
              void loadCore();
              onRefreshGlobal();
            }}
            notify={notify}
          />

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
              { id: "ops" as const, label: "版本热更新与运维", icon: Terminal },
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
                        className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#151412] space-y-2"
                      >
                        <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
                          <div className="min-w-0">
                            <div className="text-xs font-semibold text-slate-800 dark:text-slate-200">
                              #{ap.id} · {ap.agent_name} · <span className="font-mono">{ap.tool_name}</span>
                            </div>
                            {ap.reason && (
                              <div className="text-[11px] text-amber-600 dark:text-amber-300 mt-0.5 break-words">
                                原因：{ap.reason}
                              </div>
                            )}
                          </div>
                          <div className="flex items-center gap-2 shrink-0">
                            <button
                              type="button"
                              onClick={async () => {
                                try {
                                  await api.post(`/guard/approvals/${ap.id}/decide`, { allow: true });
                                  notify("success", "已放行该操作");
                                  loadAdvancedData("guard");
                                } catch (err) {
                                  notify("error", err instanceof Error ? err.message : "放行失败");
                                }
                              }}
                              className="sg-btn-primary text-xs px-2.5 py-1"
                            >
                              放行
                            </button>
                            <button
                              type="button"
                              onClick={async () => {
                                try {
                                  await api.post(`/guard/approvals/${ap.id}/decide`, { allow: false });
                                  notify("info", "已拒绝该操作");
                                  loadAdvancedData("guard");
                                } catch (err) {
                                  notify("error", err instanceof Error ? err.message : "拒绝失败");
                                }
                              }}
                              className="sg-btn-danger text-xs px-2.5 py-1"
                            >
                              拒绝
                            </button>
                          </div>
                        </div>
                        <pre className="p-2 rounded-lg bg-[#161513] text-[#F2EFE9] border border-[#2C2924] text-[11px] font-mono whitespace-pre-wrap break-all overflow-x-auto max-h-48">
                          {typeof ap.tool_input === "string"
                            ? ap.tool_input
                            : JSON.stringify(ap.tool_input, null, 2)}
                        </pre>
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
                      <option value="tool_input">tool_input</option>
                    </select>
                    <select
                      className="sg-input text-xs sm:col-span-1"
                      value={newRule.match_type}
                      onChange={(e) => setNewRule({ ...newRule, match_type: e.target.value })}
                    >
                      <option value="regex">正则 (regex)</option>
                      <option value="string">子串 (string)</option>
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
                      className="sg-input text-xs sm:col-span-1 font-mono"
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
                              try {
                                await api.post(`/guard/rules/${r.id}/toggle`, { enabled: !r.enabled });
                                loadAdvancedData("guard");
                              } catch (err) {
                                notify("error", err instanceof Error ? err.message : "切换规则失败");
                              }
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
                            onClick={() =>
                              setConfirmAction({
                                title: "删除拦截规则",
                                description: `确认删除 Guard 拦截规则「${r.name}」？`,
                                run: async () => {
                                  try {
                                    await api.del(`/guard/rules/${r.id}`);
                                    loadAdvancedData("guard");
                                  } catch (err) {
                                    notify("error", err instanceof Error ? err.message : "删除规则失败");
                                  }
                                },
                              })
                            }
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
                        setNewBlack({ name: "", kind: "domain", pattern: "", reason: "" });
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
                      <option value="domain">域名 / 后缀 (domain)</option>
                      <option value="ip">精确 IP (ip)</option>
                      <option value="cidr">网段 (cidr)</option>
                      <option value="url">URL 前缀 (url)</option>
                    </select>
                    <input
                      className="sg-input text-xs font-mono sm:col-span-2"
                      placeholder="例: gov.cn / *.internal.corp / 10.0.0.0/8 / https://admin.example.com/pay"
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
                              try {
                                await api.post(`/asset-blacklist/${b.id}/toggle`, { enabled: !b.enabled });
                                loadAdvancedData("guard");
                              } catch (err) {
                                notify("error", err instanceof Error ? err.message : "切换失败");
                              }
                            }}
                            className="text-xs underline text-slate-500"
                          >
                            {b.enabled ? "已启用" : "已停用"}
                          </button>
                          <button
                            type="button"
                            onClick={() =>
                              setConfirmAction({
                                title: "删除资产黑名单规则",
                                description: `确认删除黑名单规则「${b.name}」？删除后该目标将不再受全局硬阻断保护。`,
                                run: async () => {
                                  try {
                                    await api.del(`/asset-blacklist/${b.id}`);
                                    loadAdvancedData("guard");
                                  } catch (err) {
                                    notify("error", err instanceof Error ? err.message : "删除失败");
                                  }
                                },
                              })
                            }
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
                            onClick={() =>
                              setConfirmAction({
                                title: "删除 MCP 服务",
                                description: `确认删除 MCP 外部工具服务「${s.name}」？`,
                                run: async () => {
                                  try {
                                    await api.del(`/mcp/servers/${s.id}`);
                                    loadAdvancedData("mcp");
                                  } catch (err) {
                                    notify("error", err instanceof Error ? err.message : "删除失败");
                                  }
                                },
                              })
                            }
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
                    支持 Webhook / 飞书 / 钉钉 / 企业微信 / Telegram / Email 告警推送。
                  </p>
                </div>

                <form
                  onSubmit={async (e) => {
                    e.preventDefault();
                    try {
                      await api.post("/notify/channels", newChannel);
                      setNewChannel((prev) => ({
                        ...prev,
                        name: "",
                        config_json: NOTIFY_CONFIG_TEMPLATES[prev.kind] || NOTIFY_CONFIG_TEMPLATES.webhook,
                      }));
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
                    onChange={(e) => {
                      const nextKind = e.target.value;
                      setNewChannel({
                        ...newChannel,
                        kind: nextKind,
                        config_json: NOTIFY_CONFIG_TEMPLATES[nextKind] || NOTIFY_CONFIG_TEMPLATES.webhook,
                      });
                    }}
                  >
                    <option value="webhook">webhook</option>
                    <option value="feishu">feishu</option>
                    <option value="dingtalk">dingtalk</option>
                    <option value="wecom">wecom</option>
                    <option value="telegram">telegram</option>
                    <option value="email">email</option>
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
                    placeholder={NOTIFY_CONFIG_TEMPLATES[newChannel.kind] || '{"webhook_url":"https://..."}'}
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
                            onClick={() =>
                              setConfirmAction({
                                title: "删除通知渠道",
                                description: `确认删除告警通知渠道「${ch.name}」？`,
                                run: async () => {
                                  try {
                                    await api.del(`/notify/channels/${ch.id}`);
                                    loadAdvancedData("notify");
                                  } catch (err) {
                                    notify("error", err instanceof Error ? err.message : "删除失败");
                                  }
                                },
                              })
                            }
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
                        try {
                          await api.post("/sync/fofa/creds", {
                            email: fofaCreds.email,
                            key: fofaCreds.key,
                          });
                          setFofaCreds((prev) => ({ ...prev, key: "" }));
                          notify("success", "FOFA 凭证已保存");
                          loadAdvancedData("intel");
                        } catch (err) {
                          notify("error", err instanceof Error ? err.message : "保存 FOFA 凭证失败");
                        }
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
                        try {
                          await api.post("/sync/shodan/creds", {
                            base_url: shodanCreds.base_url,
                            api_key: shodanCreds.api_key,
                          });
                          setShodanCreds((prev) => ({ ...prev, api_key: "" }));
                          notify("success", "Shodan 凭证已保存");
                          loadAdvancedData("intel");
                        } catch (err) {
                          notify("error", err instanceof Error ? err.message : "保存 Shodan 凭证失败");
                        }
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
                        try {
                          await api.post("/sync/scopesentry/creds", {
                            base_url: ssCreds.base_url,
                            api_key: ssCreds.api_key,
                          });
                          setSsCreds((prev) => ({ ...prev, api_key: "" }));
                          notify("success", "ScopeSentry 凭证已保存");
                          loadAdvancedData("intel");
                        } catch (err) {
                          notify("error", err instanceof Error ? err.message : "保存 ScopeSentry 凭证失败");
                        }
                      }}
                      className="sg-btn-primary text-xs"
                    >
                      保存 ScopeSentry
                    </button>
                  </div>
                </div>
              </div>
            )}

            {/* Section 6: Ops Metrics, Hot Update, Schedules, Logs */}
            {advSection === "ops" && (
              <div className="space-y-4">
                <SystemUpdateCard notify={notify} />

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
                      try {
                        await api.post("/schedules", newSchedule);
                        setNewSchedule({ name: "", title: "", goal: "", interval_minutes: 60 });
                        notify("success", "已创建定时巡检");
                        loadAdvancedData("ops");
                      } catch (err) {
                        notify("error", err instanceof Error ? err.message : "创建定时巡检失败");
                      }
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
                              try {
                                await api.post(`/schedules/${sc.id}/run`, {});
                                notify("success", "已触发立即执行");
                                loadAdvancedData("ops");
                              } catch (err) {
                                notify("error", err instanceof Error ? err.message : "触发运行失败");
                              }
                            }}
                            className="sg-btn-secondary text-xs px-2 py-1"
                          >
                            <Play className="w-3 h-3" />
                            <span>立即运行</span>
                          </button>
                          <button
                            type="button"
                            onClick={() =>
                              setConfirmAction({
                                title: "删除定时巡检计划",
                                description: `确认删除定时巡检计划「${sc.name}」？`,
                                run: async () => {
                                  try {
                                    await api.del(`/schedules/${sc.id}`);
                                    loadAdvancedData("ops");
                                  } catch (err) {
                                    notify("error", err instanceof Error ? err.message : "删除失败");
                                  }
                                },
                              })
                            }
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

      <ConfirmDialog
        open={!!confirmAction}
        title={confirmAction?.title || "确认操作"}
        description={confirmAction?.description || ""}
        confirmLabel="确认删除"
        onConfirm={async () => {
          const act = confirmAction;
          setConfirmAction(null);
          if (act) await act.run();
        }}
        onCancel={() => setConfirmAction(null)}
      />
    </div>
  );
}
