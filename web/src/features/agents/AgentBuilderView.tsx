import { FormEvent } from "react";
import { Bot, Check, Send, Sparkles } from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import { AgentRecord, CapabilitiesCatalog } from "../../types";

const BUILDER_PROMPTS = [
  "做一个专门审计 Kubernetes / Docker 未授权暴露面和逃逸风险的专家",
  "建一个专注 API 越权 (BOLA/IDOR) 与 JWT 鉴权绕过检测的审计 Agent",
  "做一个只读侦察云存储桶公开读写与敏感密钥泄露的 Specialist",
];

function toggleArr(arr: string[] | undefined, val: string): string[] {
  const cur = arr ? [...arr] : [];
  const idx = cur.indexOf(val);
  if (idx >= 0) cur.splice(idx, 1);
  else cur.push(val);
  return cur;
}

export function AgentBuilderView({
  builderMsgs,
  builderInput,
  builderDraft,
  builderBusy,
  catalog,
  onInputChange,
  onSendChat,
  onDraftChange,
  onCommitDraft,
}: {
  builderMsgs: Array<{ role: "user" | "assistant"; content: string }>;
  builderInput: string;
  builderDraft: Partial<AgentRecord> | null;
  builderBusy: boolean;
  catalog: CapabilitiesCatalog | null;
  onInputChange: (val: string) => void;
  onSendChat: (override?: string) => void;
  onDraftChange: (next: Partial<AgentRecord>) => void;
  onCommitDraft: () => void;
}) {
  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    onSendChat();
  };

  return (
    <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
      {/* Chat Pane */}
      <div className="lg:col-span-6 sg-card flex flex-col h-[580px] overflow-hidden">
        <div className="px-4 py-3 border-b border-hairline flex items-center gap-2 shrink-0">
          <Sparkles className="w-4 h-4 text-amber-500" />
          <span className="text-sm font-semibold text-ink-primary">
            对话式编排工坊
          </span>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
          {builderMsgs.map((m, idx) => (
            <div
              key={idx}
              className={`flex ${m.role === "user" ? "justify-end" : "justify-start"}`}
            >
              <div
                className={`max-w-[85%] rounded-2xl px-3.5 py-2.5 text-xs leading-relaxed whitespace-pre-wrap ${
                  m.role === "user"
                    ? "bg-inverse text-ink-inverse"
                    : "bg-subtle text-ink-primary border border-hairline"
                }`}
              >
                {m.content}
              </div>
            </div>
          ))}

          {builderMsgs.length <= 1 && (
            <div className="pt-2 space-y-1.5">
              <div className="text-[11px] text-ink-muted">快捷模板（点击发送）：</div>
              {BUILDER_PROMPTS.map((p) => (
                <button
                  key={p}
                  type="button"
                  onClick={() => onSendChat(p)}
                  className="block w-full text-left text-xs px-3 py-2 rounded-lg border border-hairline bg-subtle/50 hover:bg-subtle text-ink-secondary hover:text-ink-primary transition-colors"
                >
                  {p}
                </button>
              ))}
            </div>
          )}
        </div>

        <form
          onSubmit={handleSubmit}
          className="p-3 border-t border-hairline bg-subtle/30 flex items-center gap-2 shrink-0"
        >
          <input
            type="text"
            className="sg-input text-xs flex-1"
            placeholder="描述你想创建的专家 Agent 角色、探测能力与输出偏好..."
            value={builderInput}
            onChange={(e) => onInputChange(e.target.value)}
            disabled={builderBusy}
          />
          <button
            type="submit"
            disabled={builderBusy || !builderInput.trim()}
            className="sg-btn-primary text-xs px-3 py-2 shrink-0"
          >
            <Send className="w-3.5 h-3.5" />
            <span>{builderBusy ? "构思中..." : "发送"}</span>
          </button>
        </form>
      </div>

      {/* Live Draft Preview */}
      <div className="lg:col-span-6 sg-card p-5 h-[580px] overflow-y-auto">
        {!builderDraft ? (
          <div className="h-full flex flex-col items-center justify-center text-center text-ink-muted px-6">
            <Bot className="w-10 h-10 mb-2 opacity-50" />
            <div className="text-sm font-medium text-ink-secondary">
              在左侧用自然语言描述需求后，这里会实时生成可插拔 Agent 蓝图
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2.5">
                <AgentAvatar
                  avatar={builderDraft.avatar}
                  color={builderDraft.color}
                  size="md"
                />
                <div>
                  <div className="text-sm font-semibold text-ink-primary">
                    实时 Agent 蓝图预览
                  </div>
                  <div className="text-xs text-ink-muted font-mono">
                    可继续对话微调或直接手动修改后创建
                  </div>
                </div>
              </div>
              <button
                type="button"
                onClick={onCommitDraft}
                className="sg-btn-primary text-xs"
              >
                <Check className="w-3.5 h-3.5" />
                <span>创建并启用</span>
              </button>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs text-ink-muted mb-1">唯一 Key</label>
                <input
                  className="sg-input font-mono text-xs"
                  value={builderDraft.key || ""}
                  onChange={(e) =>
                    onDraftChange({ ...builderDraft, key: e.target.value })
                  }
                />
              </div>
              <div>
                <label className="block text-xs text-ink-muted mb-1">显示名称</label>
                <input
                  className="sg-input text-xs"
                  value={builderDraft.name || ""}
                  onChange={(e) =>
                    onDraftChange({ ...builderDraft, name: e.target.value })
                  }
                />
              </div>
            </div>

            <div>
              <label className="block text-xs text-ink-muted mb-1">一句话职责</label>
              <input
                className="sg-input text-xs"
                value={builderDraft.description || ""}
                onChange={(e) =>
                  onDraftChange({ ...builderDraft, description: e.target.value })
                }
              />
            </div>

            <div>
              <label className="block text-xs text-ink-muted mb-1.5">
                已插拔能力组（点击切换）
              </label>
              <div className="flex flex-wrap gap-1.5">
                {(catalog?.groups ?? []).map((g) => {
                  const active = (builderDraft.tool_groups || []).includes(g.key);
                  return (
                    <button
                      key={g.key}
                      type="button"
                      onClick={() =>
                        onDraftChange({
                          ...builderDraft,
                          tool_groups: toggleArr(builderDraft.tool_groups, g.key),
                        })
                      }
                      className={`text-xs px-2.5 py-1 rounded-lg border transition-colors ${
                        active
                          ? "bg-inverse text-ink-inverse border-transparent font-medium"
                          : "border-hairline text-ink-secondary hover:text-ink-primary"
                      }`}
                    >
                      {g.label}
                    </button>
                  );
                })}
              </div>
            </div>

            <div>
              <label className="block text-xs text-ink-muted mb-1">系统提示词</label>
              <textarea
                rows={5}
                className="sg-input text-xs font-mono"
                value={builderDraft.system_prompt || ""}
                onChange={(e) =>
                  onDraftChange({ ...builderDraft, system_prompt: e.target.value })
                }
              />
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
