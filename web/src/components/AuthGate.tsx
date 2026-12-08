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
      setError("请输入用户名");
      return;
    }
    if (!initialized && password.length < 8) {
      setError("初始化密码至少需要 8 位");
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
    <div className="min-h-screen flex items-center justify-center p-4 bg-[#F6F3EC] dark:bg-[#11100F]">
      <div className="w-full max-w-md sg-card p-6 sm:p-8 shadow-xl">
        <div className="flex items-center gap-3 mb-6">
          <div className="w-11 h-11 rounded-xl bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] flex items-center justify-center shadow-sm">
            <ShieldCheck className="w-6 h-6" />
          </div>
          <div>
            <h1 className="text-lg font-bold tracking-tight text-slate-900 dark:text-slate-100">
              Safeguard 安全指挥台
            </h1>
            <p className="text-xs text-slate-500 dark:text-slate-400">
              {initialized
                ? "请输入管理员用户名与密码进入控制台"
                : "首次运行：请设置您的管理员用户名和强密码"}
            </p>
          </div>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1.5">
              管理员用户名
            </label>
            <div className="relative">
              <User className="w-4 h-4 text-slate-400 absolute left-3 top-2.5" />
              <input
                className="sg-input pl-9"
                placeholder={initialized ? "输入用户名" : "2-64位字母/数字/._-@"}
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                autoComplete="username"
                required
              />
            </div>
          </div>

          <div>
            <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1.5">
              密码
            </label>
            <div className="relative">
              <Lock className="w-4 h-4 text-slate-400 absolute left-3 top-2.5" />
              <input
                type="password"
                className="sg-input pl-9"
                placeholder={initialized ? "输入登录密码" : "至少 8 位强密码"}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                autoComplete={initialized ? "current-password" : "new-password"}
                required
              />
            </div>
          </div>

          {!initialized && (
            <>
              <div>
                <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1.5">
                  确认密码
                </label>
                <div className="relative">
                  <KeyRound className="w-4 h-4 text-slate-400 absolute left-3 top-2.5" />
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
                <div>
                  <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1.5">
                    初始化引导令牌 (查看服务端启动日志)
                  </label>
                  <input
                    className="sg-input font-mono text-xs"
                    placeholder="粘贴 SAFEGUARD_INIT_TOKEN 或启动日志中的 bootstrap token"
                    value={initToken}
                    onChange={(e) => setInitToken(e.target.value)}
                    required
                  />
                </div>
              )}
            </>
          )}

          {error && (
            <div className="rounded-lg border border-rose-300 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
              {error}
            </div>
          )}

          <button type="submit" disabled={busy} className="w-full sg-btn-primary py-2.5">
            {busy ? "正在验证..." : initialized ? "登录控制台" : "初始化并进入"}
          </button>
        </form>
      </div>
    </div>
  );
}
