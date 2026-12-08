import { useState } from "react";
import { ShieldAlert, Trash2 } from "lucide-react";
import { api } from "../../lib/api";
import {
  BlacklistRule,
  ConfirmActionRequest,
  InterceptApproval,
  InterceptRule,
} from "./settingsTypes";

export function GuardSettingsSection({
  judgeEnabled,
  approvals,
  guardRules,
  blacklist,
  onSetJudgeEnabled,
  onReload,
  onRequestConfirm,
  notify,
}: {
  judgeEnabled: boolean;
  approvals: InterceptApproval[];
  guardRules: InterceptRule[];
  blacklist: BlacklistRule[];
  onSetJudgeEnabled: (val: boolean) => void;
  onReload: () => void;
  onRequestConfirm: (req: ConfirmActionRequest) => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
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

  return (
    <div className="space-y-4">
      <div className="sg-card p-4 flex items-center justify-between gap-3 flex-wrap">
        <div>
          <h2 className="text-base font-bold text-ink-primary flex items-center gap-2">
            <ShieldAlert className="w-4 h-4 text-amber-500" />
            <span>命令拦截、AI 裁判与人工审批</span>
          </h2>
          <p className="text-xs text-ink-muted mt-0.5">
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
              onSetJudgeEnabled(Boolean(res.enabled));
              notify(
                "success",
                res.enabled ? "已启用 LLM 安全裁判" : "已关闭 LLM 安全裁判"
              );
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

      {approvals.length > 0 && (
        <div className="sg-card p-4 space-y-2 border-amber-500/40">
          <h3 className="text-sm font-semibold text-amber-600 dark:text-amber-300">
            待人工审批动作 ({approvals.length})
          </h3>
          {approvals.map((ap) => (
            <div
              key={ap.id}
              className="p-3 rounded-xl border border-hairline bg-surface space-y-2"
            >
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
                <div className="min-w-0">
                  <div className="text-xs font-semibold text-ink-primary">
                    #{ap.id} · {ap.agent_name} ·{" "}
                    <span className="font-mono">{ap.tool_name}</span>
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
                        await api.post(`/guard/approvals/${ap.id}/decide`, {
                          allow: true,
                        });
                        notify("success", "已放行该操作");
                        onReload();
                      } catch (err) {
                        notify(
                          "error",
                          err instanceof Error ? err.message : "放行失败"
                        );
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
                        await api.post(`/guard/approvals/${ap.id}/decide`, {
                          allow: false,
                        });
                        notify("info", "已拒绝该操作");
                        onReload();
                      } catch (err) {
                        notify(
                          "error",
                          err instanceof Error ? err.message : "拒绝失败"
                        );
                      }
                    }}
                    className="sg-btn-danger text-xs px-2.5 py-1"
                  >
                    拒绝
                  </button>
                </div>
              </div>
              <pre className="p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 text-[11px] font-mono whitespace-pre-wrap break-all overflow-x-auto max-h-48">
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
        <h3 className="text-sm font-semibold text-ink-primary">
          拦截规则 ({guardRules.length})
        </h3>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            try {
              await api.post("/guard/rules", newRule);
              setNewRule({ ...newRule, name: "", pattern: "", message: "" });
              notify("success", "已新增拦截规则");
              onReload();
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
            onChange={(e) =>
              setNewRule({ ...newRule, match_target: e.target.value })
            }
          >
            <option value="shell_command">shell_command</option>
            <option value="tool_name">tool_name</option>
            <option value="tool_input">tool_input</option>
          </select>
          <select
            className="sg-input text-xs sm:col-span-1"
            value={newRule.match_type}
            onChange={(e) =>
              setNewRule({ ...newRule, match_type: e.target.value })
            }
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
            onChange={(e) =>
              setNewRule({ ...newRule, pattern: e.target.value })
            }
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
              className="p-2.5 rounded-lg border border-hairline flex items-center justify-between gap-2 text-xs"
            >
              <div className="min-w-0">
                <div className="flex items-center gap-2 flex-wrap">
                  <span className="font-semibold text-ink-primary">
                    {r.name}
                  </span>
                  <span className="px-1.5 py-0.5 rounded bg-subtle text-ink-secondary font-mono text-[11px]">
                    {r.match_target} · {r.action}
                  </span>
                </div>
                <div className="font-mono text-[11px] text-ink-muted truncate mt-0.5">
                  {r.pattern}
                </div>
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await api.post(`/guard/rules/${r.id}/toggle`, {
                        enabled: !r.enabled,
                      });
                      onReload();
                    } catch (err) {
                      notify(
                        "error",
                        err instanceof Error ? err.message : "切换规则失败"
                      );
                    }
                  }}
                  className={`px-2 py-1 rounded text-[11px] border ${
                    r.enabled
                      ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-300 border-emerald-500/30"
                      : "bg-subtle text-ink-muted border-hairline"
                  }`}
                >
                  {r.enabled ? "启用" : "停用"}
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onRequestConfirm({
                      title: "删除拦截规则",
                      description: `确认删除 Guard 拦截规则「${r.name}」？`,
                      run: async () => {
                        try {
                          await api.del(`/guard/rules/${r.id}`);
                          onReload();
                        } catch (err) {
                          notify(
                            "error",
                            err instanceof Error ? err.message : "删除规则失败"
                          );
                        }
                      },
                    })
                  }
                  className="p-1 text-ink-muted hover:text-rose-500"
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
        <h3 className="text-sm font-semibold text-ink-primary">
          全局目标黑名单 ({blacklist.length})
        </h3>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            try {
              await api.post("/asset-blacklist", newBlack);
              setNewBlack({ name: "", kind: "domain", pattern: "", reason: "" });
              notify("success", "已添加黑名单规则");
              onReload();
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
            placeholder="例: gov.cn / *.internal.corp / 10.0.0.0/8"
            value={newBlack.pattern}
            onChange={(e) =>
              setNewBlack({ ...newBlack, pattern: e.target.value })
            }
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
              className="p-2 rounded-lg border border-hairline flex items-center justify-between text-xs"
            >
              <div className="min-w-0 truncate">
                <span className="font-medium text-ink-primary">{b.name}</span>
                <span className="mx-2 font-mono font-semibold text-ink-primary">
                  {b.pattern}
                </span>
                <span className="text-ink-muted">({b.kind})</span>
              </div>
              <div className="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await api.post(`/asset-blacklist/${b.id}/toggle`, {
                        enabled: !b.enabled,
                      });
                      onReload();
                    } catch (err) {
                      notify(
                        "error",
                        err instanceof Error ? err.message : "切换失败"
                      );
                    }
                  }}
                  className="text-xs underline text-ink-muted hover:text-ink-primary"
                >
                  {b.enabled ? "已启用" : "已停用"}
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onRequestConfirm({
                      title: "删除资产黑名单规则",
                      description: `确认删除黑名单规则「${b.name}」？删除后该目标将不再受全局硬阻断保护。`,
                      run: async () => {
                        try {
                          await api.del(`/asset-blacklist/${b.id}`);
                          onReload();
                        } catch (err) {
                          notify(
                            "error",
                            err instanceof Error ? err.message : "删除失败"
                          );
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
  );
}
