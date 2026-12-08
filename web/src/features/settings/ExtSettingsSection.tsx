import { useState } from "react";
import { Plus, Trash2 } from "lucide-react";

function parseExtValue(raw: string): unknown {
  const t = raw.trim();
  if (t === "true") return true;
  if (t === "false") return false;
  if (t !== "" && !Number.isNaN(Number(t)) && /^-?\d+(\.\d+)?$/.test(t))
    return Number(t);
  if (
    (t.startsWith("{") && t.endsWith("}")) ||
    (t.startsWith("[") && t.endsWith("]"))
  ) {
    try {
      return JSON.parse(t);
    } catch {
      return raw;
    }
  }
  return raw;
}

export function ExtSettingsSection({
  extEdits,
  onChangeExtEdit,
  onSaveExtKey,
}: {
  extEdits: Record<string, string>;
  onChangeExtEdit: (key: string, val: string) => void;
  onSaveExtKey: (key: string, val: unknown) => void;
}) {
  const [newExtKey, setNewExtKey] = useState("");
  const [newExtVal, setNewExtVal] = useState("");

  return (
    <div className="sg-card p-4 sm:p-5 space-y-4">
      <div>
        <h2 className="text-base font-bold text-ink-primary">
          可扩展自定义配置项 (`ext.*`)
        </h2>
        <p className="text-xs text-ink-muted mt-0.5">
          用于热插拔未来插件、自定义脚本参数与策略阈值（自动识别布尔/数字/JSON/字符串）。
        </p>
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          onSaveExtKey(newExtKey, parseExtValue(newExtVal));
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
          <div className="py-8 text-center text-xs text-ink-muted border border-dashed border-hairline rounded-xl">
            暂无自定义 `ext.*` 配置项，可随时在上方添加扩展。
          </div>
        ) : (
          Object.entries(extEdits).map(([k, val]) => (
            <div
              key={k}
              className="p-2.5 rounded-xl border border-hairline flex flex-col sm:flex-row sm:items-center gap-2"
            >
              <div className="font-mono text-xs font-semibold text-ink-primary sm:w-56 shrink-0 truncate">
                ext.{k}
              </div>
              <input
                className="sg-input text-xs font-mono flex-1 min-w-0"
                value={val}
                onChange={(e) => onChangeExtEdit(k, e.target.value)}
              />
              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  onClick={() => onSaveExtKey(k, parseExtValue(val))}
                  className="sg-btn-secondary text-xs px-2.5 py-1"
                >
                  保存
                </button>
                <button
                  type="button"
                  onClick={() => onSaveExtKey(k, null)}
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
  );
}
