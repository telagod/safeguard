import { useState } from "react";
import { api } from "../../lib/api";
import {
  ConfirmActionRequest,
  NOTIFY_CONFIG_TEMPLATES,
  NotifyChannelItem,
} from "./settingsTypes";

export function NotifySettingsSection({
  channels,
  onReload,
  onRequestConfirm,
  notify,
}: {
  channels: NotifyChannelItem[];
  onReload: () => void;
  onRequestConfirm: (req: ConfirmActionRequest) => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [newChannel, setNewChannel] = useState({
    name: "",
    kind: "webhook",
    mode: "realtime",
    min_severity: "medium",
    config_json: NOTIFY_CONFIG_TEMPLATES.webhook,
  });

  return (
    <div className="sg-card p-4 sm:p-5 space-y-4">
      <div>
        <h2 className="text-base font-bold text-ink-primary">
          消息通知渠道 ({channels.length})
        </h2>
        <p className="text-xs text-ink-muted mt-0.5">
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
              config_json:
                NOTIFY_CONFIG_TEMPLATES[prev.kind] ||
                NOTIFY_CONFIG_TEMPLATES.webhook,
            }));
            notify("success", "已新增通知渠道");
            onReload();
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
          onChange={(e) =>
            setNewChannel({ ...newChannel, name: e.target.value })
          }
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
              config_json:
                NOTIFY_CONFIG_TEMPLATES[nextKind] ||
                NOTIFY_CONFIG_TEMPLATES.webhook,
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
          onChange={(e) =>
            setNewChannel({ ...newChannel, min_severity: e.target.value })
          }
        >
          <option value="critical">严重+</option>
          <option value="high">高危+</option>
          <option value="medium">中危+</option>
          <option value="low">低危+</option>
          <option value="info">全部</option>
        </select>
        <input
          className="sg-input text-xs font-mono sm:col-span-2"
          placeholder={
            NOTIFY_CONFIG_TEMPLATES[newChannel.kind] ||
            '{"webhook_url":"https://..."}'
          }
          value={newChannel.config_json}
          onChange={(e) =>
            setNewChannel({ ...newChannel, config_json: e.target.value })
          }
          required
        />
        <button type="submit" className="sg-btn-primary text-xs sm:col-span-1">
          添加渠道
        </button>
      </form>

      <div className="space-y-2">
        {channels.length === 0 ? (
          <div className="py-8 text-center text-xs text-ink-muted">
            暂无通知渠道
          </div>
        ) : (
          channels.map((ch) => (
            <div
              key={ch.id}
              className="p-3 rounded-xl border border-hairline flex items-center justify-between gap-2 text-xs"
            >
              <div className="min-w-0">
                <span className="font-semibold text-ink-primary">
                  {ch.name}
                </span>
                <span className="ml-2 font-mono text-ink-secondary">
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
                      notify(
                        "error",
                        err instanceof Error ? err.message : "测试失败"
                      );
                    }
                  }}
                  className="sg-btn-secondary text-xs px-2.5 py-1"
                >
                  测试推送
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onRequestConfirm({
                      title: "删除通知渠道",
                      description: `确认删除告警通知渠道「${ch.name}」？`,
                      run: async () => {
                        try {
                          await api.del(`/notify/channels/${ch.id}`);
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
