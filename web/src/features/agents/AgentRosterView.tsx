import { FormEvent } from "react";
import { History, Sliders, Trash2 } from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import { Drawer } from "../../components/Modal";
import { formatTimeAgo } from "../../lib/format";
import { AgentRecord, CapabilitiesCatalog } from "../../types";

export interface PromptVersionRow {
  id: number;
  version_no?: number;
  system_prompt: string;
  wrapup_prompt: string;
  note: string;
  created_at: number;
}

const AVATARS = [
  "bot",
  "compass",
  "terminal",
  "shield",
  "radar",
  "database",
  "cpu",
  "file-text",
];
const COLORS = ["cyan", "emerald", "indigo", "amber", "rose", "violet"];

function toggleArr(arr: string[] | undefined, val: string): string[] {
  const cur = arr ? [...arr] : [];
  const idx = cur.indexOf(val);
  if (idx >= 0) cur.splice(idx, 1);
  else cur.push(val);
  return cur;
}

function toggleWildcardArr(
  arr: string[] | undefined,
  val: string,
  allKeys: string[]
): string[] {
  const cur = arr ?? [];
  if (cur.includes("*")) {
    return allKeys.filter((k) => k !== val);
  }
  return toggleArr(cur, val);
}

export function AgentRosterView({
  agents,
  catalog,
  editingAgent,
  editingIsNew,
  versions,
  savingAgent,
  onOpenEditor,
  onCloseEditor,
  onChangeEditingAgent,
  onSaveAgent,
  onDeleteAgent,
}: {
  agents: AgentRecord[];
  catalog: CapabilitiesCatalog | null;
  editingAgent: Partial<AgentRecord> | null;
  editingIsNew: boolean;
  versions: PromptVersionRow[];
  savingAgent: boolean;
  onOpenEditor: (ag: AgentRecord) => void;
  onCloseEditor: () => void;
  onChangeEditingAgent: (next: Partial<AgentRecord>) => void;
  onSaveAgent: (e: FormEvent) => void;
  onDeleteAgent: (key: string) => void;
}) {
  return (
    <>
      <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
        {agents.map((ag) => (
          <div
            key={ag.key}
            className={`sg-card p-4 flex flex-col justify-between gap-3 ${
              !ag.enabled ? "opacity-65" : ""
            }`}
          >
            <div className="space-y-2.5">
              <div className="flex items-start justify-between gap-2">
                <div className="flex items-center gap-2.5 min-w-0">
                  <AgentAvatar avatar={ag.avatar} color={ag.color} size="md" />
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      <h4 className="text-sm font-semibold text-ink-primary truncate">
                        {ag.name}
                      </h4>
                      <span className="text-[10px] px-1.5 py-0.5 rounded bg-subtle text-ink-secondary font-mono">
                        {ag.role}
                      </span>
                      {((ag.tool_groups || []).some((g) =>
                        ["dispatch", "collaboration", "explore_work", "report"].includes(g)
                      ) ||
                        (ag.tools || []).some((t) =>
                          ["delegate_agent", "delegate_parallel"].includes(t)
                        )) && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded bg-cyan-500/12 text-cyan-700 dark:text-cyan-300 font-medium">
                          可联动
                        </span>
                      )}
                      {!ag.enabled && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded bg-rose-500/12 text-rose-600 dark:text-rose-300">
                          已停用
                        </span>
                      )}
                    </div>
                    <div className="text-[11px] font-mono text-ink-muted truncate">
                      {ag.key}
                    </div>
                  </div>
                </div>
                {!ag.is_builtin && (
                  <button
                    type="button"
                    onClick={() => onDeleteAgent(ag.key)}
                    className="text-ink-muted hover:text-rose-500 p-1 rounded"
                    title="删除自定义 Agent"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>

              <p className="text-xs text-ink-secondary line-clamp-2 min-h-[2rem]">
                {ag.description || "暂无描述"}
              </p>

              <div className="flex flex-wrap gap-1.5 text-[10.5px] font-mono text-ink-muted">
                <span className="px-1.5 py-0.5 rounded bg-subtle border border-hairline">
                  能力组 {(ag.tool_groups || []).length}
                </span>
                <span className="px-1.5 py-0.5 rounded bg-subtle border border-hairline">
                  脚本{" "}
                  {(ag.scripts || []).includes("*")
                    ? "全部"
                    : (ag.scripts || []).length}
                </span>
                <span className="px-1.5 py-0.5 rounded bg-subtle border border-hairline">
                  Skills{" "}
                  {(ag.skills || []).includes("*")
                    ? "全部"
                    : (ag.skills || []).length}
                </span>
                <span className="px-1.5 py-0.5 rounded bg-subtle border border-hairline">
                  {ag.max_turns} 轮
                </span>
              </div>
            </div>

            <div className="pt-2.5 border-t border-hairline flex items-center justify-between gap-2">
              <span className="text-[11px] text-ink-muted font-mono truncate">
                {ag.is_builtin ? "系统内置" : "自定义编排"}
              </span>
              <button
                type="button"
                onClick={() => onOpenEditor(ag)}
                className="sg-btn-secondary text-xs py-1 px-2.5"
              >
                <Sliders className="w-3 h-3" />
                <span>能力编排</span>
              </button>
            </div>
          </div>
        ))}
      </div>

      {/* Agent Pluggable Capability Drawer */}
      <Drawer
        open={!!editingAgent}
        onClose={onCloseEditor}
        title={
          editingAgent
            ? editingIsNew
              ? "新建自定义 Agent"
              : `能力编排 · ${editingAgent.name || editingAgent.key}`
            : ""
        }
        subtitle="勾选插拔该 Agent 可使用的能力组、复用脚本、Skills、MCP 与系统提示词"
        width="max-w-3xl"
      >
        {editingAgent && (
          <form onSubmit={onSaveAgent} className="space-y-5">
            {editingIsNew && (
              <div>
                <label className="block text-xs text-ink-muted mb-1">
                  唯一 Key（snake_case，如 cloud_auditor）
                </label>
                <input
                  className="sg-input font-mono text-xs"
                  value={editingAgent.key || ""}
                  onChange={(e) =>
                    onChangeEditingAgent({ ...editingAgent, key: e.target.value })
                  }
                  placeholder="custom_agent"
                  required
                />
              </div>
            )}

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div>
                <label className="block text-xs text-ink-muted mb-1">显示名称</label>
                <input
                  className="sg-input text-xs"
                  value={editingAgent.name || ""}
                  onChange={(e) =>
                    onChangeEditingAgent({ ...editingAgent, name: e.target.value })
                  }
                />
              </div>
              <div>
                <label className="block text-xs text-ink-muted mb-1">角色定位</label>
                <select
                  className="sg-input text-xs"
                  value={editingAgent.role || "specialist"}
                  onChange={(e) =>
                    onChangeEditingAgent({ ...editingAgent, role: e.target.value })
                  }
                >
                  <option value="dispatcher">dispatcher (总调度)</option>
                  <option value="planner">planner (规划)</option>
                  <option value="worker">worker (执行)</option>
                  <option value="specialist">specialist (专项)</option>
                  <option value="retester">retester (复测)</option>
                  <option value="reporter">reporter (简报)</option>
                </select>
              </div>
              <div>
                <label className="block text-xs text-ink-muted mb-1">专属 LLM</label>
                <select
                  className="sg-input text-xs"
                  value={editingAgent.llm_profile_id ?? ""}
                  onChange={(e) =>
                    onChangeEditingAgent({
                      ...editingAgent,
                      llm_profile_id: e.target.value
                        ? Number(e.target.value)
                        : null,
                    })
                  }
                >
                  <option value="">跟随系统默认池</option>
                  {(catalog?.llm_profiles ?? []).map((lp) => (
                    <option key={lp.id} value={lp.id}>
                      {lp.name} ({lp.model})
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <div>
              <label className="block text-xs text-ink-muted mb-1">职责说明</label>
              <input
                className="sg-input text-xs"
                value={editingAgent.description || ""}
                onChange={(e) =>
                  onChangeEditingAgent({
                    ...editingAgent,
                    description: e.target.value,
                  })
                }
              />
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs text-ink-muted mb-1">图标与色系</label>
                <div className="flex flex-wrap gap-1.5">
                  {AVATARS.map((av) => (
                    <button
                      key={av}
                      type="button"
                      onClick={() =>
                        onChangeEditingAgent({ ...editingAgent, avatar: av })
                      }
                      className={`p-1 rounded-lg border ${
                        editingAgent.avatar === av
                          ? "border-edge-strong ring-1 ring-edge-strong"
                          : "border-transparent"
                      }`}
                    >
                      <AgentAvatar
                        avatar={av}
                        color={editingAgent.color}
                        size="sm"
                      />
                    </button>
                  ))}
                  {COLORS.map((co) => (
                    <button
                      key={co}
                      type="button"
                      onClick={() =>
                        onChangeEditingAgent({ ...editingAgent, color: co })
                      }
                      className={`text-[11px] px-2 py-1 rounded border ${
                        editingAgent.color === co
                          ? "border-edge-strong text-ink-primary font-semibold bg-subtle"
                          : "border-hairline text-ink-secondary"
                      }`}
                    >
                      {co}
                    </button>
                  ))}
                </div>
              </div>
              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="block text-xs text-ink-muted mb-1">最大轮次</label>
                  <input
                    type="number"
                    className="sg-input text-xs"
                    min={1}
                    max={64}
                    value={editingAgent.max_turns || 20}
                    onChange={(e) =>
                      onChangeEditingAgent({
                        ...editingAgent,
                        max_turns: Number(e.target.value) || 20,
                      })
                    }
                  />
                </div>
                <div>
                  <label className="block text-xs text-ink-muted mb-1">启用状态</label>
                  <label className="flex items-center gap-2 mt-2 text-xs text-ink-primary cursor-pointer">
                    <input
                      type="checkbox"
                      checked={editingAgent.enabled ?? true}
                      onChange={(e) =>
                        onChangeEditingAgent({
                          ...editingAgent,
                          enabled: e.target.checked,
                        })
                      }
                    />
                    <span>启用该 Agent</span>
                  </label>
                </div>
              </div>
            </div>

            {/* Pluggable Capability Groups */}
            <div>
              <label className="block text-xs font-semibold text-ink-secondary mb-2">
                1. 可插拔能力模块组 (tool_groups)
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                {(catalog?.groups ?? []).map((g) => {
                  const checked = (editingAgent.tool_groups || []).includes(g.key);
                  return (
                    <label
                      key={g.key}
                      className={`p-2.5 rounded-xl border cursor-pointer flex items-start gap-2.5 transition-colors ${
                        checked
                          ? "border-edge-strong bg-subtle"
                          : "border-hairline hover:bg-subtle/40"
                      }`}
                    >
                      <input
                        type="checkbox"
                        className="mt-0.5"
                        checked={checked}
                        onChange={() =>
                          onChangeEditingAgent({
                            ...editingAgent,
                            tool_groups: toggleArr(editingAgent.tool_groups, g.key),
                          })
                        }
                      />
                      <div className="min-w-0">
                        <div className="text-xs font-medium text-ink-primary">
                          {g.label}
                        </div>
                        <div className="text-[11px] text-ink-muted line-clamp-1">
                          {g.description}
                        </div>
                      </div>
                    </label>
                  );
                })}
              </div>
            </div>

            {/* Pluggable Scripts & Skills */}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <div className="flex items-center justify-between mb-1.5">
                  <label className="text-xs font-semibold text-ink-secondary">
                    2. 绑定复用脚本
                  </label>
                  <button
                    type="button"
                    onClick={() =>
                      onChangeEditingAgent({
                        ...editingAgent,
                        scripts: (editingAgent.scripts || []).includes("*")
                          ? []
                          : ["*"],
                      })
                    }
                    className="text-[11px] text-ink-secondary hover:text-ink-primary underline-offset-2 hover:underline"
                  >
                    {(editingAgent.scripts || []).includes("*")
                      ? "取消全选"
                      : "全选 (*)"}
                  </button>
                </div>
                <div className="max-h-36 overflow-y-auto space-y-1 border border-hairline rounded-xl p-2 bg-canvas/40">
                  {(catalog?.scripts ?? []).map((s) => (
                    <label
                      key={s.key}
                      className="flex items-center gap-2 text-xs text-ink-primary cursor-pointer"
                    >
                      <input
                        type="checkbox"
                        checked={
                          (editingAgent.scripts || []).includes("*") ||
                          (editingAgent.scripts || []).includes(s.key)
                        }
                        onChange={() =>
                          onChangeEditingAgent({
                            ...editingAgent,
                            scripts: toggleWildcardArr(
                              editingAgent.scripts,
                              s.key,
                              (catalog?.scripts ?? []).map((x) => x.key)
                            ),
                          })
                        }
                      />
                      <span className="truncate">{s.name}</span>
                    </label>
                  ))}
                </div>
              </div>

              <div>
                <div className="flex items-center justify-between mb-1.5">
                  <label className="text-xs font-semibold text-ink-secondary">
                    3. 绑定 Skills 指南
                  </label>
                  <button
                    type="button"
                    onClick={() =>
                      onChangeEditingAgent({
                        ...editingAgent,
                        skills: (editingAgent.skills || []).includes("*")
                          ? []
                          : ["*"],
                      })
                    }
                    className="text-[11px] text-ink-secondary hover:text-ink-primary underline-offset-2 hover:underline"
                  >
                    {(editingAgent.skills || []).includes("*")
                      ? "取消全选"
                      : "全选 (*)"}
                  </button>
                </div>
                <div className="max-h-36 overflow-y-auto space-y-1 border border-hairline rounded-xl p-2 bg-canvas/40">
                  {(catalog?.skills ?? []).map((s) => (
                    <label
                      key={s.name}
                      className="flex items-center gap-2 text-xs text-ink-primary cursor-pointer"
                    >
                      <input
                        type="checkbox"
                        checked={
                          (editingAgent.skills || []).includes("*") ||
                          (editingAgent.skills || []).includes(s.name)
                        }
                        onChange={() =>
                          onChangeEditingAgent({
                            ...editingAgent,
                            skills: toggleWildcardArr(
                              editingAgent.skills,
                              s.name,
                              (catalog?.skills ?? []).map((x) => x.name)
                            ),
                          })
                        }
                      />
                      <span className="truncate font-mono">{s.name}</span>
                    </label>
                  ))}
                </div>
              </div>
            </div>

            <div>
              <label className="block text-xs font-semibold text-ink-secondary mb-1">
                专属系统提示词（留空则仅使用动态角色基底）
              </label>
              <textarea
                rows={4}
                className="sg-input text-xs font-mono"
                value={editingAgent.system_prompt || ""}
                onChange={(e) =>
                  onChangeEditingAgent({
                    ...editingAgent,
                    system_prompt: e.target.value,
                  })
                }
              />
            </div>

            {versions.length > 0 && (
              <div>
                <div className="flex items-center gap-1.5 text-xs text-ink-muted mb-1.5">
                  <History className="w-3.5 h-3.5" />
                  <span>提示词修改历史</span>
                </div>
                <div className="max-h-28 overflow-y-auto space-y-1">
                  {versions.slice(0, 6).map((v) => (
                    <div
                      key={v.id}
                      className="flex items-center justify-between text-[11px] px-2.5 py-1 rounded bg-subtle"
                    >
                      <span className="truncate text-ink-secondary">
                        {v.note || "更新"} ({formatTimeAgo(v.created_at)})
                      </span>
                      <button
                        type="button"
                        onClick={() =>
                          onChangeEditingAgent({
                            ...editingAgent,
                            system_prompt: v.system_prompt,
                            wrapup_prompt: v.wrapup_prompt,
                          })
                        }
                        className="text-ink-primary hover:underline shrink-0 ml-2"
                      >
                        恢复此版
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            )}

            <div className="flex justify-end gap-2 pt-3 border-t border-hairline">
              <button
                type="button"
                onClick={onCloseEditor}
                className="sg-btn-secondary"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={savingAgent}
                className="sg-btn-primary"
              >
                {savingAgent ? "保存中..." : "保存能力配置"}
              </button>
            </div>
          </form>
        )}
      </Drawer>
    </>
  );
}
