import { useState } from "react";
import { api } from "../../lib/api";
import { McpServer } from "../../types";
import { ConfirmActionRequest } from "./settingsTypes";

export function McpSettingsSection({
  mcpServers,
  mcpToolsCount,
  onReload,
  onRequestConfirm,
  notify,
}: {
  mcpServers: McpServer[];
  mcpToolsCount: number;
  onReload: () => void;
  onRequestConfirm: (req: ConfirmActionRequest) => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [newMcp, setNewMcp] = useState({
    name: "",
    transport: "http",
    url: "",
    headers_json: "{}",
  });

  return (
    <div className="sg-card p-4 sm:p-5 space-y-4">
      <div>
        <h2 className="text-base font-bold text-ink-primary">
          MCP 外部工具服务 ({mcpServers.length} · 已发现 {mcpToolsCount} 个工具)
        </h2>
        <p className="text-xs text-ink-muted mt-0.5">
          连接任意兼容 HTTP / SSE 的 MCP Server，发现后即可在“Agent 管理”按需插拔挂载。
        </p>
      </div>

      <form
        onSubmit={async (e) => {
          e.preventDefault();
          try {
            await api.post("/mcp/servers", newMcp);
            setNewMcp({
              name: "",
              transport: "http",
              url: "",
              headers_json: "{}",
            });
            notify("success", "已保存 MCP 服务");
            onReload();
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
          <div className="py-8 text-center text-xs text-ink-muted">
            暂无 MCP 服务
          </div>
        ) : (
          mcpServers.map((s) => (
            <div
              key={s.id}
              className="p-3 rounded-xl border border-hairline flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2 text-xs"
            >
              <div className="min-w-0">
                <div className="font-semibold text-ink-primary">
                  {s.name}{" "}
                  <span className="ml-1 px-1.5 py-0.5 rounded bg-subtle text-ink-secondary font-mono text-[11px]">
                    {s.transport}
                  </span>
                </div>
                <div className="font-mono text-ink-muted truncate mt-0.5">
                  {s.url}
                </div>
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
                      onReload();
                    } catch (err) {
                      notify(
                        "error",
                        err instanceof Error ? err.message : "发现失败"
                      );
                    }
                  }}
                  className="sg-btn-secondary text-xs px-2.5 py-1"
                >
                  发现工具
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onRequestConfirm({
                      title: "删除 MCP 服务",
                      description: `确认删除 MCP 外部工具服务「${s.name}」？`,
                      run: async () => {
                        try {
                          await api.del(`/mcp/servers/${s.id}`);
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
  );
}
