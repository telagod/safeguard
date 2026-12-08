import { useCallback, useEffect, useState } from "react";
import {
  Bell,
  Cpu,
  Globe,
  KeyRound,
  Plug,
  RefreshCw,
  Shield,
  Sliders,
  Terminal,
  Wrench,
} from "lucide-react";
import { ConfirmDialog } from "../components/ui/ConfirmDialog";
import { AuthSecuritySection } from "../features/settings/AuthSecuritySection";
import { ExtSettingsSection } from "../features/settings/ExtSettingsSection";
import { GeneralSettingsSection } from "../features/settings/GeneralSettingsSection";
import { GuardSettingsSection } from "../features/settings/GuardSettingsSection";
import {
  FofaCredsState,
  IntelSettingsSection,
  ScopeSentryCredsState,
  ShodanCredsState,
} from "../features/settings/IntelSettingsSection";
import { McpSettingsSection } from "../features/settings/McpSettingsSection";
import { ModelSettingsSection } from "../features/settings/models/ModelSettingsSection";
import { NotifySettingsSection } from "../features/settings/NotifySettingsSection";
import { OpsSettingsSection } from "../features/settings/OpsSettingsSection";
import {
  BlacklistRule,
  ConfirmActionRequest,
  InterceptApproval,
  InterceptRule,
  MetricsData,
  NotifyChannelItem,
  ProxyTestResult,
  ScheduledJob,
  ServerLogLine,
  SettingsSectionId,
} from "../features/settings/settingsTypes";
import { api, downloadBlob } from "../lib/api";
import { qk, queryClient } from "../lib/queryClient";
import { useRoute } from "../lib/router";
import {
  AgentRecord,
  McpServer,
  SchemaGroup,
  SettingsData,
  SettingsSchema,
} from "../types";

const VALID_SECTIONS = new Set<SettingsSectionId>([
  "models",
  "general",
  "security",
  "guard",
  "mcp",
  "notify",
  "intel",
  "ops",
  "ext",
]);

const SECTION_META: Record<
  SettingsSectionId,
  { title: string; subtitle: string }
> = {
  models: {
    title: "模型与网关",
    subtitle: "管理多协议大模型配置、负载均衡容灾池、推理思考档位与每日预算",
  },
  general: {
    title: "常规与运行参数",
    subtitle: "配置出网代理、默认调度 Agent、并发与 KV 缓存、MITM 录制与在线搜索",
  },
  security: {
    title: "账号与安全",
    subtitle: "修改控制台管理员用户名、登录密码与注销当前会话",
  },
  guard: {
    title: "Guard 防护与黑名单",
    subtitle: "LLM 危险操作裁判、待审批队列、正则拦截规则与全局禁扫黑名单",
  },
  mcp: {
    title: "MCP 工具服务",
    subtitle: "注册 HTTP / SSE 外部工具服务并自动发现工具供 Agent 挂载",
  },
  notify: {
    title: "告警通知渠道",
    subtitle: "配置 Webhook / 飞书 / 钉钉 / 企业微信 / Telegram / Email 实时告警",
  },
  intel: {
    title: "情报测绘源凭证",
    subtitle: "配置 FOFA、Shodan 与 ScopeSentry 测绘平台连接凭据",
  },
  ops: {
    title: "版本热更新与运维",
    subtitle: "在线检查并升级服务端版本、查看沙箱进程状态、定时巡检与实时日志",
  },
  ext: {
    title: "自定义扩展 (ext)",
    subtitle: "动态维护扩展键值对参数（支持布尔、数字、JSON 与字符串）",
  },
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
  const { params, setParam } = useRoute();
  const rawSection = params.get("section") as SettingsSectionId | null;
  const section: SettingsSectionId =
    rawSection && VALID_SECTIONS.has(rawSection) ? rawSection : "models";

  const selectSection = (next: SettingsSectionId) => {
    setParam("section", next, { replace: true });
  };

  const [confirmAction, setConfirmAction] =
    useState<ConfirmActionRequest | null>(null);

  // Core settings + schema
  const [settings, setSettings] = useState<SettingsData | null>(null);
  const [draft, setDraft] = useState<Record<string, unknown>>({});
  const [secretInputs, setSecretInputs] = useState<Record<string, string>>({});
  const [schema, setSchema] = useState<SettingsSchema | null>(null);
  const [agents, setAgents] = useState<AgentRecord[]>([]);
  const [savingSettings, setSavingSettings] = useState(false);

  // Proxy probe
  const [proxyTesting, setProxyTesting] = useState(false);
  const [proxyResult, setProxyResult] = useState<ProxyTestResult | null>(null);

  // Guard + Blacklist + Approvals
  const [guardRules, setGuardRules] = useState<InterceptRule[]>([]);
  const [approvals, setApprovals] = useState<InterceptApproval[]>([]);
  const [blacklist, setBlacklist] = useState<BlacklistRule[]>([]);
  const [judgeEnabled, setJudgeEnabled] = useState(false);

  // MCP
  const [mcpServers, setMcpServers] = useState<McpServer[]>([]);
  const [mcpToolsCount, setMcpToolsCount] = useState(0);

  // Notify
  const [channels, setChannels] = useState<NotifyChannelItem[]>([]);

  // Intel creds
  const [fofaCreds, setFofaCreds] = useState<FofaCredsState>({
    email: "",
    key: "",
    configured: false,
    reachable: false,
  });
  const [shodanCreds, setShodanCreds] = useState<ShodanCredsState>({
    api_key: "",
    base_url: "https://api.shodan.io",
    configured: false,
    reachable: false,
    api_key_hint: "",
  });
  const [ssCreds, setSsCreds] = useState<ScopeSentryCredsState>({
    base_url: "",
    api_key: "",
    configured: false,
    api_key_hint: "",
  });

  // Ops
  const [metrics, setMetrics] = useState<MetricsData | null>(null);
  const [schedules, setSchedules] = useState<ScheduledJob[]>([]);
  const [logs, setLogs] = useState<ServerLogLine[]>([]);

  // Ext KV
  const [extEdits, setExtEdits] = useState<Record<string, string>>({});
  const [loadingSection, setLoadingSection] = useState(false);

  const loadCore = useCallback(async () => {
    try {
      const [sRes, schRes, aRes] = await Promise.all([
        api.get<SettingsData>("/settings"),
        api.get<SettingsSchema>("/settings/schema"),
        api.get<{ items: AgentRecord[] }>("/agents"),
      ]);
      setSettings(sRes);
      setDraft({ ...(sRes as unknown as Record<string, unknown>) });
      setSchema(schRes);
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

  const loadSectionData = useCallback(
    async (sec: SettingsSectionId) => {
      if (
        sec !== "guard" &&
        sec !== "mcp" &&
        sec !== "notify" &&
        sec !== "intel" &&
        sec !== "ops"
      ) {
        return;
      }
      setLoadingSection(true);
      try {
        if (sec === "guard") {
          const [r, ap, bl, j] = await Promise.all([
            api.get<{ items: InterceptRule[] }>("/guard/rules"),
            api.get<{ items: InterceptApproval[] }>(
              "/guard/approvals?status=pending&limit=50"
            ),
            api.get<{ items: BlacklistRule[] }>("/asset-blacklist"),
            api.get<{ enabled?: boolean }>("/guard/judge"),
          ]);
          setGuardRules(r.items || []);
          setApprovals(ap.items || []);
          setBlacklist(bl.items || []);
          setJudgeEnabled(Boolean(j.enabled));
        } else if (sec === "mcp") {
          const [srv, tools] = await Promise.all([
            api.get<{ items: McpServer[] }>("/mcp/servers"),
            api.get<{ items: unknown[] }>("/mcp/tools"),
          ]);
          setMcpServers(srv.items || []);
          setMcpToolsCount((tools.items || []).length);
        } else if (sec === "notify") {
          const res = await api.get<{ items: NotifyChannelItem[] }>(
            "/notify/channels"
          );
          setChannels(res.items || []);
        } else if (sec === "intel") {
          const [fofa, shodan, ss] = await Promise.all([
            api.get<{
              email?: string;
              configured?: boolean;
              reachable?: boolean;
            }>("/sync/fofa/status"),
            api.get<{
              base_url?: string;
              configured?: boolean;
              reachable?: boolean;
              api_key_hint?: string;
            }>("/sync/shodan/status"),
            api.get<{
              base_url?: string;
              configured?: boolean;
              api_key_hint?: string;
            }>("/sync/scopesentry/status"),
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
        } else if (sec === "ops") {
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
        notify("error", e instanceof Error ? e.message : "加载模块数据失败");
      } finally {
        setLoadingSection(false);
      }
    },
    [notify]
  );

  useEffect(() => {
    void loadCore();
  }, [loadCore]);

  useEffect(() => {
    void loadSectionData(section);
  }, [section, loadSectionData]);

  const refreshAll = () => {
    void loadCore();
    void loadSectionData(section);
    void queryClient.invalidateQueries({ queryKey: qk.summaryRoot });
    onRefreshGlobal();
  };

  const setDraftField = (key: string, val: unknown) => {
    setDraft((prev) => ({ ...prev, [key]: val }));
  };

  const handleSaveGroups = async (groups: SchemaGroup[]) => {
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
      void queryClient.invalidateQueries({ queryKey: qk.summaryRoot });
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
      const res = await api.post<ProxyTestResult>("/settings/proxy-test", {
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
      const res = await api.post<{ python_interpreter: string }>(
        "/settings/detect-python",
        {}
      );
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
      notify(
        "success",
        val === null ? `已删除扩展项 ${cleanKey}` : `已保存扩展项 ${cleanKey}`
      );
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新扩展配置失败");
    }
  };

  const navGroups: Array<{
    group: string;
    items: Array<{
      id: SettingsSectionId;
      label: string;
      icon: React.ComponentType<{ className?: string }>;
      badge?: number;
    }>;
  }> = [
    {
      group: "核心配置",
      items: [
        { id: "models", label: "模型与网关", icon: Cpu },
        { id: "general", label: "常规与运行参数", icon: Sliders },
        { id: "security", label: "账号与安全", icon: KeyRound },
      ],
    },
    {
      group: "防护与集成",
      items: [
        {
          id: "guard",
          label: "Guard 防护与黑名单",
          icon: Shield,
          badge: approvals.length > 0 ? approvals.length : undefined,
        },
        { id: "mcp", label: "MCP 工具服务", icon: Plug },
        { id: "notify", label: "告警通知渠道", icon: Bell },
        { id: "intel", label: "情报测绘源凭证", icon: Globe },
      ],
    },
    {
      group: "运维与扩展",
      items: [
        { id: "ops", label: "版本热更新与运维", icon: Terminal },
        { id: "ext", label: "自定义扩展 (ext)", icon: Wrench },
      ],
    },
  ];

  const allNavItems = navGroups.flatMap((g) => g.items);
  const activeMeta = SECTION_META[section];

  return (
    <div className="flex-1 min-h-0 flex flex-col lg:flex-row overflow-hidden bg-canvas">
      {/* Desktop Single-Level Grouped Rail */}
      <aside className="hidden lg:flex w-[228px] shrink-0 flex-col border-r border-hairline bg-surface p-3 overflow-y-auto gap-5">
        {navGroups.map((grp) => (
          <div key={grp.group} className="space-y-1">
            <div className="sg-kicker px-2.5 pb-1">{grp.group}</div>
            {grp.items.map((item) => {
              const Icon = item.icon;
              const active = section === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => selectSection(item.id)}
                  className={`w-full px-2.5 py-2 rounded-lg text-xs flex items-center justify-between gap-2 transition-colors ${
                    active
                      ? "bg-subtle text-ink-primary font-semibold"
                      : "text-ink-secondary hover:bg-subtle/60 hover:text-ink-primary"
                  }`}
                >
                  <span className="inline-flex items-center gap-2 min-w-0 truncate">
                    <Icon className="w-3.5 h-3.5 shrink-0" />
                    <span className="truncate">{item.label}</span>
                  </span>
                  {item.badge !== undefined && (
                    <span className="px-1.5 py-0.5 rounded-full text-[10px] font-mono tabular-nums bg-amber-500/15 text-amber-600 dark:text-amber-300 font-semibold">
                      {item.badge}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        ))}
      </aside>

      {/* Mobile Compact Section Bar */}
      <div className="lg:hidden shrink-0 border-b border-hairline bg-surface px-3 py-2 flex items-center gap-1.5 overflow-x-auto">
        {allNavItems.map((item) => {
          const active = section === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => selectSection(item.id)}
              className={`shrink-0 px-2.5 py-1.5 rounded-lg text-xs inline-flex items-center gap-1.5 ${
                active
                  ? "bg-inverse text-ink-inverse font-medium"
                  : "bg-subtle text-ink-secondary"
              }`}
            >
              <span>{item.label}</span>
              {item.badge !== undefined && (
                <span className="text-[10px] font-mono">{item.badge}</span>
              )}
            </button>
          );
        })}
      </div>

      {/* Right Content Workspace */}
      <div className="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden">
        <header className="h-12 shrink-0 border-b border-hairline bg-surface px-4 lg:px-6 flex items-center justify-between gap-3">
          <div className="flex items-center gap-2.5 min-w-0">
            <h1 className="text-[13px] font-semibold text-ink-primary shrink-0">
              {activeMeta.title}
            </h1>
            <span className="hidden md:inline text-xs text-ink-muted truncate">
              {activeMeta.subtitle}
            </span>
          </div>
          <button
            type="button"
            onClick={refreshAll}
            className="sg-btn-ghost h-8 px-2 text-xs shrink-0"
            title="刷新当前设置"
          >
            <RefreshCw
              className={`w-3.5 h-3.5 ${loadingSection ? "animate-spin" : ""}`}
            />
          </button>
        </header>

        <div className="flex-1 min-h-0 overflow-y-auto px-4 lg:px-6 py-5">
          <div className="max-w-4xl mx-auto">
            {section === "models" && (
              <ModelSettingsSection
                onRefreshGlobal={() => {
                  void queryClient.invalidateQueries({ queryKey: qk.summaryRoot });
                  onRefreshGlobal();
                }}
                notify={notify}
              />
            )}

            {section === "general" && (
              <GeneralSettingsSection
                schema={schema}
                settings={settings}
                draft={draft}
                agents={agents}
                secretInputs={secretInputs}
                savingSettings={savingSettings}
                proxyTesting={proxyTesting}
                proxyResult={proxyResult}
                onChangeField={setDraftField}
                onChangeSecret={(k, v) =>
                  setSecretInputs((p) => ({ ...p, [k]: v }))
                }
                onSaveGroups={(groups) => void handleSaveGroups(groups)}
                onTestProxy={() => void handleTestProxy()}
                onDetectPython={() => void handleDetectPython()}
                onDownloadCa={() => void handleDownloadCa()}
              />
            )}

            {section === "security" && (
              <AuthSecuritySection onLogout={onLogout} notify={notify} />
            )}

            {section === "guard" && (
              <GuardSettingsSection
                judgeEnabled={judgeEnabled}
                approvals={approvals}
                guardRules={guardRules}
                blacklist={blacklist}
                onSetJudgeEnabled={setJudgeEnabled}
                onReload={() => void loadSectionData("guard")}
                onRequestConfirm={setConfirmAction}
                notify={notify}
              />
            )}

            {section === "mcp" && (
              <McpSettingsSection
                mcpServers={mcpServers}
                mcpToolsCount={mcpToolsCount}
                onReload={() => void loadSectionData("mcp")}
                onRequestConfirm={setConfirmAction}
                notify={notify}
              />
            )}

            {section === "notify" && (
              <NotifySettingsSection
                channels={channels}
                onReload={() => void loadSectionData("notify")}
                onRequestConfirm={setConfirmAction}
                notify={notify}
              />
            )}

            {section === "intel" && (
              <IntelSettingsSection
                fofaCreds={fofaCreds}
                shodanCreds={shodanCreds}
                ssCreds={ssCreds}
                onChangeFofa={setFofaCreds}
                onChangeShodan={setShodanCreds}
                onChangeSs={setSsCreds}
                onReload={() => void loadSectionData("intel")}
                notify={notify}
              />
            )}

            {section === "ops" && (
              <OpsSettingsSection
                metrics={metrics}
                schedules={schedules}
                logs={logs}
                onReload={() => void loadSectionData("ops")}
                onRequestConfirm={setConfirmAction}
                notify={notify}
              />
            )}

            {section === "ext" && (
              <ExtSettingsSection
                extEdits={extEdits}
                onChangeExtEdit={(k, v) =>
                  setExtEdits((p) => ({ ...p, [k]: v }))
                }
                onSaveExtKey={(k, v) => void handleSaveExtKey(k, v)}
              />
            )}
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={!!confirmAction}
        title={confirmAction?.title || "确认操作"}
        description={confirmAction?.description || ""}
        confirmLabel="确认删除"
        tone="danger"
        onConfirm={() => {
          const act = confirmAction;
          setConfirmAction(null);
          if (act) void act.run();
        }}
        onCancel={() => setConfirmAction(null)}
      />
    </div>
  );
}
