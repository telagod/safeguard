import { FormEvent } from "react";
import { Code2, Play, Trash2 } from "lucide-react";
import { CodeBlock } from "../../components/CodeBlock";
import { Modal } from "../../components/Modal";
import { CATEGORY_LABELS } from "../../lib/format";
import { CustomScript } from "../../types";

export function ScriptsLibraryView({
  scripts,
  editingScript,
  testScript,
  testArgsJson,
  testOutput,
  testingScript,
  onEditScript,
  onChangeEditingScript,
  onSaveScript,
  onOpenTest,
  onCloseTest,
  onChangeTestArgs,
  onRunTest,
  onDeleteScript,
}: {
  scripts: CustomScript[];
  editingScript: Partial<CustomScript> | null;
  testScript: CustomScript | null;
  testArgsJson: string;
  testOutput: string | null;
  testingScript: boolean;
  onEditScript: (sc: Partial<CustomScript> | null) => void;
  onChangeEditingScript: (sc: Partial<CustomScript>) => void;
  onSaveScript: (e: FormEvent) => void;
  onOpenTest: (sc: CustomScript) => void;
  onCloseTest: () => void;
  onChangeTestArgs: (val: string) => void;
  onRunTest: () => void;
  onDeleteScript: (sc: CustomScript) => void;
}) {
  return (
    <>
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        {scripts.map((sc) => {
          const rate =
            sc.use_count > 0
              ? Math.round((sc.success_count / sc.use_count) * 100)
              : 100;
          return (
            <div key={sc.key} className="sg-card p-4 space-y-3">
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <Code2 className="w-4 h-4 text-ink-secondary shrink-0" />
                    <h4 className="text-sm font-semibold text-ink-primary truncate">
                      {sc.name}
                    </h4>
                    <span className="text-[10px] px-1.5 py-0.5 rounded bg-subtle text-ink-secondary font-mono">
                      {sc.language}
                    </span>
                  </div>
                  <div className="text-[11px] font-mono text-ink-muted mt-0.5">
                    custom__{sc.key} · {CATEGORY_LABELS[sc.category] || sc.category} ·
                    来源: {sc.source}
                  </div>
                </div>
                <span className="text-xs font-mono text-emerald-500 tabular-nums shrink-0">
                  复用 {sc.use_count} 次 ({rate}%)
                </span>
              </div>

              <p className="text-xs text-ink-secondary">
                {sc.description || "无说明"}
              </p>

              <div className="flex items-center justify-between pt-2 border-t border-hairline">
                <span className="text-[11px] text-ink-muted tabular-nums">
                  平均耗时 {sc.avg_duration_ms}ms · 超时 {sc.timeout_seconds}s
                </span>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => onOpenTest(sc)}
                    className="sg-btn-secondary text-xs py-1 px-2.5"
                  >
                    <Play className="w-3 h-3" />
                    <span>试跑</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onEditScript({ ...sc })}
                    className="sg-btn-secondary text-xs py-1 px-2.5"
                  >
                    编辑
                  </button>
                  <button
                    type="button"
                    onClick={() => onDeleteScript(sc)}
                    className="sg-btn-danger text-xs py-1 px-2"
                    title="删除脚本"
                  >
                    <Trash2 className="w-3 h-3" />
                  </button>
                </div>
              </div>
            </div>
          );
        })}
      </div>

      {/* Script Editor Modal */}
      <Modal
        open={!!editingScript}
        onClose={() => onEditScript(null)}
        title={
          editingScript?.key ? `编辑脚本 · ${editingScript.key}` : "新建可复用脚本"
        }
      >
        {editingScript && (
          <form onSubmit={onSaveScript} className="space-y-3">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs text-ink-muted mb-1">脚本 Key</label>
                <input
                  className="sg-input font-mono text-xs"
                  value={editingScript.key || ""}
                  onChange={(e) =>
                    onChangeEditingScript({ ...editingScript, key: e.target.value })
                  }
                  required
                />
              </div>
              <div>
                <label className="block text-xs text-ink-muted mb-1">名称</label>
                <input
                  className="sg-input text-xs"
                  value={editingScript.name || ""}
                  onChange={(e) =>
                    onChangeEditingScript({ ...editingScript, name: e.target.value })
                  }
                  required
                />
              </div>
              <div>
                <label className="block text-xs text-ink-muted mb-1">执行语言</label>
                <select
                  className="sg-input text-xs"
                  value={editingScript.language || "bash"}
                  onChange={(e) =>
                    onChangeEditingScript({
                      ...editingScript,
                      language: e.target.value,
                    })
                  }
                >
                  <option value="bash">bash</option>
                  <option value="python">python</option>
                  <option value="sh">sh</option>
                </select>
              </div>
              <div>
                <label className="block text-xs text-ink-muted mb-1">
                  适用资产类别
                </label>
                <select
                  className="sg-input text-xs"
                  value={editingScript.category || "general"}
                  onChange={(e) =>
                    onChangeEditingScript({
                      ...editingScript,
                      category: e.target.value,
                    })
                  }
                >
                  <option value="general">通用 (general)</option>
                  {Object.entries(CATEGORY_LABELS).map(([k, lbl]) => (
                    <option key={k} value={k}>
                      {lbl}
                    </option>
                  ))}
                </select>
              </div>
            </div>
            <div>
              <label className="block text-xs text-ink-muted mb-1">说明</label>
              <input
                className="sg-input text-xs"
                value={editingScript.description || ""}
                onChange={(e) =>
                  onChangeEditingScript({
                    ...editingScript,
                    description: e.target.value,
                  })
                }
              />
            </div>
            <div>
              <label className="block text-xs text-ink-muted mb-1">
                脚本内容 (通过环境变量 $SG_ARG_* 接收参数)
              </label>
              <textarea
                rows={7}
                className="sg-input font-mono text-xs"
                value={editingScript.script_body || ""}
                onChange={(e) =>
                  onChangeEditingScript({
                    ...editingScript,
                    script_body: e.target.value,
                  })
                }
              />
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => onEditScript(null)}
                className="sg-btn-secondary"
              >
                取消
              </button>
              <button type="submit" className="sg-btn-primary">
                保存脚本
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Script Dry-Run Modal */}
      <Modal
        open={!!testScript}
        onClose={onCloseTest}
        title={testScript ? `在线试跑 · ${testScript.name}` : ""}
      >
        {testScript && (
          <div className="space-y-3">
            <div>
              <label className="block text-xs text-ink-muted mb-1">入参 JSON</label>
              <textarea
                rows={3}
                className="sg-input font-mono text-xs"
                value={testArgsJson}
                onChange={(e) => onChangeTestArgs(e.target.value)}
              />
            </div>
            <button
              type="button"
              onClick={onRunTest}
              disabled={testingScript}
              className="sg-btn-primary text-xs"
            >
              <Play className="w-3.5 h-3.5" />
              <span>{testingScript ? "沙箱运行中..." : "立即在沙箱运行"}</span>
            </button>
            {testOutput !== null && <CodeBlock code={testOutput} label="执行输出" />}
          </div>
        )}
      </Modal>
    </>
  );
}
