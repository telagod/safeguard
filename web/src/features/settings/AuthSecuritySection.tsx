import { FormEvent, useState } from "react";
import { KeyRound, LogOut } from "lucide-react";
import { api, setToken } from "../../lib/api";

export function AuthSecuritySection({
  onLogout,
  notify,
}: {
  onLogout: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [oldPassword, setOldPassword] = useState("");
  const [newUsername, setNewUsername] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [authBusy, setAuthBusy] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setAuthBusy(true);
    try {
      const res = await api.post<{ ok: boolean; token?: string | null }>(
        "/auth/change-password",
        {
          old_password: oldPassword,
          new_username: newUsername.trim() || undefined,
          new_password: newPassword || undefined,
        },
        { skipAuthRedirect: true }
      );
      if (res?.token) {
        setToken(res.token);
      }
      setOldPassword("");
      setNewPassword("");
      notify("success", "管理员凭据已更新（旧会话已自动失效）");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新失败");
    } finally {
      setAuthBusy(false);
    }
  };

  return (
    <div className="sg-card p-4 sm:p-5 space-y-4">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h2 className="text-base font-bold text-ink-primary flex items-center gap-2">
            <KeyRound className="w-4 h-4 text-ink-secondary" />
            <span>管理员账号与登录安全</span>
          </h2>
          <p className="text-xs text-ink-muted mt-0.5">
            在线修改管理员用户名或登录密码；支持退出当前会话。
          </p>
        </div>
        <button type="button" onClick={onLogout} className="sg-btn-danger text-xs">
          <LogOut className="w-3.5 h-3.5" />
          <span>退出当前登录</span>
        </button>
      </div>

      <form
        onSubmit={(e) => void handleSubmit(e)}
        className="grid grid-cols-1 sm:grid-cols-3 gap-3 items-end"
      >
        <div>
          <label className="block text-xs text-ink-muted mb-1">当前密码 *</label>
          <input
            type="password"
            className="sg-input text-xs"
            value={oldPassword}
            onChange={(e) => setOldPassword(e.target.value)}
            required
          />
        </div>
        <div>
          <label className="block text-xs text-ink-muted mb-1">
            新用户名（可选）
          </label>
          <input
            className="sg-input text-xs"
            placeholder="留空保持不变"
            value={newUsername}
            onChange={(e) => setNewUsername(e.target.value)}
          />
        </div>
        <div>
          <label className="block text-xs text-ink-muted mb-1">
            新密码（可选，≥8位）
          </label>
          <input
            type="password"
            className="sg-input text-xs"
            placeholder="留空保持不变"
            value={newPassword}
            onChange={(e) => setNewPassword(e.target.value)}
          />
        </div>
        <div className="sm:col-span-3 flex justify-end">
          <button
            type="submit"
            disabled={authBusy}
            className="sg-btn-primary text-xs"
          >
            {authBusy ? "更新中..." : "保存账号凭据"}
          </button>
        </div>
      </form>
    </div>
  );
}
