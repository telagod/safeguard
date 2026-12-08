import { Activity, Cpu } from "lucide-react";
import { AgentRecord, SchemaField, SettingsData } from "../../types";

export function SchemaFieldRenderer({
  field,
  draft,
  settings,
  agents,
  secretInputs,
  proxyTesting,
  onChangeField,
  onChangeSecret,
  onTestProxy,
  onDetectPython,
}: {
  field: SchemaField;
  draft: Record<string, unknown>;
  settings: SettingsData | null;
  agents: AgentRecord[];
  secretInputs: Record<string, string>;
  proxyTesting: boolean;
  onChangeField: (key: string, val: unknown) => void;
  onChangeSecret: (key: string, val: string) => void;
  onTestProxy: () => void;
  onDetectPython: () => void;
}) {
  const rawVal = draft[field.key];

  if (field.type === "boolean") {
    const checked = Boolean(rawVal);
    return (
      <div
        key={field.key}
        className="flex items-center justify-between gap-3 p-3 rounded-xl border border-hairline bg-surface"
      >
        <div className="min-w-0">
          <div className="text-sm font-medium text-ink-primary">
            {field.label}
          </div>
          <div className="text-[11px] font-mono text-ink-muted">
            {field.key}
          </div>
        </div>
        <button
          type="button"
          onClick={() => onChangeField(field.key, !checked)}
          className={`px-3 py-1 rounded-full text-xs font-semibold border transition-colors shrink-0 ${
            checked
              ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-300 border-emerald-500/40"
              : "bg-subtle text-ink-muted border-edge"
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
        <label className="block text-xs font-medium text-ink-secondary">
          {field.label}{" "}
          <span className="font-mono text-ink-muted">({field.key})</span>
        </label>
        <select
          className="sg-input text-xs"
          value={String(rawVal ?? "dispatcher")}
          onChange={(e) => onChangeField(field.key, e.target.value)}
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
        <label className="block text-xs font-medium text-ink-secondary">
          {field.label}{" "}
          <span className="font-mono text-ink-muted">({field.key})</span>
        </label>
        <select
          className="sg-input text-xs"
          value={String(rawVal ?? "")}
          onChange={(e) => onChangeField(field.key, e.target.value)}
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
          className="block text-xs font-medium text-ink-secondary"
          title={field.key}
        >
          {field.label}
        </label>
        <input
          type="number"
          min={field.min}
          max={field.max}
          className="sg-input text-xs font-mono tabular-nums"
          value={Number(rawVal ?? field.default ?? 0)}
          onChange={(e) => onChangeField(field.key, Number(e.target.value))}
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
          <label className="text-xs font-medium text-ink-secondary">
            {field.label}
          </label>
          <span
            className={`text-[11px] px-1.5 py-0.5 rounded ${
              isSet
                ? "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300"
                : "bg-subtle text-ink-muted"
            }`}
          >
            {isSet ? "已保存密钥" : "未配置"}
          </span>
        </div>
        <input
          type="password"
          autoComplete="new-password"
          className="sg-input font-mono text-xs"
          placeholder={isSet ? "已保存密钥（留空保持不变）" : "输入密钥..."}
          value={secretInputs[field.key] || ""}
          onChange={(e) => onChangeSecret(field.key, e.target.value)}
        />
      </div>
    );
  }

  if (field.type === "python_path") {
    return (
      <div key={field.key} className="space-y-1.5">
        <label className="block text-xs font-medium text-ink-secondary">
          {field.label}
        </label>
        <div className="flex items-center gap-2">
          <input
            className="sg-input font-mono text-xs flex-1 min-w-0"
            placeholder={field.placeholder || "python3"}
            value={String(rawVal ?? "")}
            onChange={(e) => onChangeField(field.key, e.target.value)}
          />
          <button
            type="button"
            onClick={onDetectPython}
            className="sg-btn-secondary text-xs shrink-0 px-2.5"
          >
            <Cpu className="w-3.5 h-3.5" />
            <span>自动检测</span>
          </button>
        </div>
      </div>
    );
  }

  return (
    <div key={field.key} className="space-y-1.5">
      <label className="block text-xs font-medium text-ink-secondary">
        {field.label}{" "}
        <span className="font-mono text-ink-muted">({field.key})</span>
      </label>
      <div className="flex items-center gap-2">
        <input
          className="sg-input font-mono text-xs flex-1 min-w-0"
          placeholder={field.placeholder || ""}
          value={String(rawVal ?? "")}
          onChange={(e) => onChangeField(field.key, e.target.value)}
        />
        {field.key === "global_proxy" && (
          <button
            type="button"
            disabled={proxyTesting}
            onClick={onTestProxy}
            className="sg-btn-secondary text-xs shrink-0 px-2.5"
          >
            <Activity className="w-3.5 h-3.5" />
            <span>{proxyTesting ? "探测中..." : "测试代理"}</span>
          </button>
        )}
      </div>
    </div>
  );
}
