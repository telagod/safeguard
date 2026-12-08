import { FormEvent, useState } from "react";
import { KeyRound, Lock, ShieldCheck, User } from "lucide-react";
import { api, setToken } from "../lib/api";

export function AuthGate({
  initialized,
  initTokenRequired = false,
  onSuccess,
}: {
  initialized: boolean;
  initTokenRequired?: boolean;
  onSuccess: () => void;
}) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [initToken, setInitToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    const u = username.trim();
    if (!u) {
      setError("请输入管理员用户名");
      return;
    }
    if (!initialized && password.length < 8) {
      setError("初始化密码至少需要 8 位字符");
      return;
    }
    if (!initialized && password !== confirm) {
      setError("两次输入的密码不一致");
      return;
    }

    setBusy(true);
    try {
      const path = initialized ? "/auth/login" : "/auth/init";
      const payload: Record<string, string> = { username: u, password };
      if (!initialized && initToken.trim()) {
        payload.init_token = initToken.trim();
      }
      const res = await api.post<{ token: string }>(
        path,
        payload,
        { skipAuthRedirect: true }
      );
      setToken(res.token);
      onSuccess();
    } catch (err) {
      setError(err instanceof Error ? err.message : "认证失败");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="min-h-screen flex flex-col items-center justify-center p-4 bg-[var(--bg-canvas)]">
      <div className="w-full max-w-[400px] sg-card p-6 sm:p-8 shadow-sm">
        <div className="flex items-center gap-3 pb-6 mb-6 border-b border-[var(--border-hairline)]">
          <div className="w-10 h-10 rounded-xl bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F] flex items-center justify-center shrink-0">
            <ShieldCheck className="w-5 h-5" />
          </div>
          <div>
            <h1 className="text-[17px] font-semibold tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC]">
              Safeguard
            </h1>
            <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
              {initialized
                ? "自主安全运营与攻防指挥控制台"
                : "首次部署 · 初始化管理员凭据"}
            </p>
          </div>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-slate-700 dark:text-slate-300">
              管理员用户名
            </label>
            <div className="relative">
              <User className="w-4 h-4 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                className="sg-input pl-9"
                placeholder={initialized ? "输入用户名" : "2–64 位字母、数字或 ._-@"}
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                autoComplete="username"
                required
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-slate-700 dark:text-slate-300">
              登录密码
            </label>
            <div className="relative">
              <Lock className="w-4 h-4 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="password"
                className="sg-input pl-9"
                placeholder={initialized ? "输入密码" : "至少 8 位强密码"}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                autoComplete={initialized ? "current-password" : "new-password"}
                required
              />
            </div>
          </div>

          {!initialized && (
            <>
              <div className="space-y-1.5">
                <label className="block text-xs font-medium text-slate-700 dark:text-slate-300">
                  确认密码
                </label>
                <div className="relative">
                  <KeyRound className="w-4 h-4 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
                  <input
                    type="password"
                    className="sg-input pl-9"
                    placeholder="再次输入密码"
                    value={confirm}
                    onChange={(e) => setConfirm(e.target.value)}
                    autoComplete="new-password"
                    required
                  />
                </div>
              </div>

              {initTokenRequired && (
                <div className="space-y-1.5">
                  <label className="block text-xs font-medium text-slate-700 dark:text-slate-300">
                    初始化引导令牌
                  </label>
                  <input
                    className="sg-input font-mono text-xs"
                    placeholder="粘贴服务端启动日志中的 bootstrap token"
                    value={initToken}
                    onChange={(e) => setInitToken(e.target.value)}
                    required
                  />
                </div>
              )}
            </>
          )}

          {error && (
            <div className="rounded-lg border border-rose-500/35 bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
              {error}
            </div>
          )}

          <button type="submit" disabled={busy} className="w-full sg-btn-primary py-2">
            {busy ? "正在验证..." : initialized ? "进入控制台" : "完成初始化并登录"}
          </button>
        </form>
      </div>
      <div className="mt-4 text-[11px] font-mono text-slate-400">
        SAFEGUARD AUTONOMOUS SECOPS CONSOLE
      </div>
    </div>
  );
}
