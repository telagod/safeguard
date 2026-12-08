import { Download, Network, Save, Sliders } from "lucide-react";
import {
  AgentRecord,
  SchemaGroup,
  SettingsData,
  SettingsSchema,
} from "../../types";
import { SchemaFieldRenderer } from "./SchemaFieldRenderer";
import { ProxyTestResult } from "./settingsTypes";

export function GeneralSettingsSection({
  schema,
  settings,
  draft,
  agents,
  secretInputs,
  savingSettings,
  proxyTesting,
  proxyResult,
  onChangeField,
  onChangeSecret,
  onSaveGroups,
  onTestProxy,
  onDetectPython,
  onDownloadCa,
}: {
  schema: SettingsSchema | null;
  settings: SettingsData | null;
  draft: Record<string, unknown>;
  agents: AgentRecord[];
  secretInputs: Record<string, string>;
  savingSettings: boolean;
  proxyTesting: boolean;
  proxyResult: ProxyTestResult | null;
  onChangeField: (key: string, val: unknown) => void;
  onChangeSecret: (key: string, val: string) => void;
  onSaveGroups: (groups: SchemaGroup[]) => void;
  onTestProxy: () => void;
  onDetectPython: () => void;
  onDownloadCa: () => void;
}) {
  const requiredGroups =
    schema?.tiers
      ?.find((t) => t.key === "required")
      ?.groups.filter((g) => (g.fields || []).length > 0) ?? [];

  const advancedGroups =
    schema?.tiers
      ?.find((t) => t.key === "advanced")
      ?.groups.filter((g) => (g.fields || []).length > 0) ?? [];

  const allFieldGroups = [...requiredGroups, ...advancedGroups];

  return (
    <div className="space-y-4">
      {/* Core Network & Dispatch Defaults */}
      {requiredGroups.length > 0 && (
        <div className="sg-card p-4 sm:p-5 space-y-4">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div>
              <h2 className="text-base font-bold text-ink-primary flex items-center gap-2">
                <Network className="w-4 h-4 text-ink-secondary" />
                <span>出口网络、容灾池与默认调度参数</span>
              </h2>
              <p className="text-xs text-ink-muted mt-0.5">
                决定沙箱与扫描工具出站代理链路、故障转移开关以及默认承接任务的 Agent。
              </p>
            </div>
            <button
              type="button"
              disabled={savingSettings}
              onClick={() => onSaveGroups(requiredGroups)}
              className="sg-btn-primary text-xs"
            >
              <Save className="w-3.5 h-3.5" />
              <span>{savingSettings ? "保存中..." : "保存核心配置"}</span>
            </button>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {requiredGroups
              .flatMap((g) => g.fields)
              .map((f) => (
                <SchemaFieldRenderer
                  key={f.key}
                  field={f}
                  draft={draft}
                  settings={settings}
                  agents={agents}
                  secretInputs={secretInputs}
                  proxyTesting={proxyTesting}
                  onChangeField={onChangeField}
                  onChangeSecret={onChangeSecret}
                  onTestProxy={onTestProxy}
                  onDetectPython={onDetectPython}
                />
              ))}
          </div>

          {proxyResult && (
            <div
              className={`p-2.5 rounded-lg border text-xs font-mono ${
                proxyResult.ok
                  ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                  : "border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-300"
              }`}
            >
              {proxyResult.ok
                ? `代理连通成功 · HTTP ${proxyResult.status_code ?? 204} · ${proxyResult.latency_ms}ms`
                : `代理连接失败：${proxyResult.error || "超时或拒绝连接"}`}
            </div>
          )}
        </div>
      )}

      {/* Runtime, Automation, MITM & Search Parameters */}
      {advancedGroups.length > 0 && (
        <div className="sg-card p-4 sm:p-5 space-y-5">
          <div className="flex items-center justify-between gap-2 flex-wrap border-b border-hairline pb-3">
            <div>
              <h2 className="text-base font-bold text-ink-primary flex items-center gap-2">
                <Sliders className="w-4 h-4 text-ink-secondary" />
                <span>运行引擎、自动化策略与搜索后端</span>
              </h2>
              <p className="text-xs text-ink-muted mt-0.5">
                调优并发 Worker、KV 缓存、流量录制、在线搜索及摘要推送参数。
              </p>
            </div>
            <button
              type="button"
              disabled={savingSettings}
              onClick={() => onSaveGroups(allFieldGroups)}
              className="sg-btn-primary text-xs"
            >
              <Save className="w-3.5 h-3.5" />
              <span>{savingSettings ? "保存中..." : "保存全部运行参数"}</span>
            </button>
          </div>

          {advancedGroups.map((g) => (
            <div key={g.key} className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h3 className="text-sm font-semibold text-ink-primary">
                    {g.label}
                  </h3>
                  {g.description && (
                    <p className="text-xs text-ink-muted mt-0.5">
                      {g.description}
                    </p>
                  )}
                </div>
                {g.panel === "mitm_ca" && (
                  <button
                    type="button"
                    onClick={onDownloadCa}
                    className="sg-btn-secondary text-xs"
                  >
                    <Download className="w-3.5 h-3.5" />
                    <span>下载 MITM CA 证书</span>
                  </button>
                )}
              </div>
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                {g.fields.map((f) => (
                  <SchemaFieldRenderer
                    key={f.key}
                    field={f}
                    draft={draft}
                    settings={settings}
                    agents={agents}
                    secretInputs={secretInputs}
                    proxyTesting={proxyTesting}
                    onChangeField={onChangeField}
                    onChangeSecret={onChangeSecret}
                    onTestProxy={onTestProxy}
                    onDetectPython={onDetectPython}
                  />
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
