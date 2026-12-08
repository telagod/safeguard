import { useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowUpCircle,
  Check,
  CheckCircle2,
  ClipboardCopy,
  Container,
  ExternalLink,
  RefreshCw,
  Server,
  ShieldCheck,
} from "lucide-react";
import { api } from "../lib/api";
import { formatBytes, formatDateTime } from "../lib/format";

export interface UpdateSnapshot {
  current_version: string;
  platform: string;
  asset_name: string;
  repo: string;
  in_container: boolean;
  can_self_update: boolean;
  cannot_update_reason: string;
  executable_path: string;
  phase:
    | "idle"
    | "checking"
    | "available"
    | "up_to_date"
    | "downloading"
    | "verifying"
    | "installing"
    | "restarting"
    | "error"
    | string;
  progress_pct: number;
  downloaded_bytes: number;
  total_bytes: number;
  message: string;
  latest_version: string | null;
  has_update: boolean;
  release_url: string | null;
  release_notes: string;
  published_at: string | null;
  download_url: string | null;
  checksums_url: string | null;
  last_checked_at: number;
  error: string | null;
}

const ACTIVE_PHASES = new Set(["downloading", "verifying", "installing", "restarting"]);

export function SystemUpdateCard({
  notify,
}: {
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [snap, setSnap] = useState<UpdateSnapshot | null>(null);
  const [repoDraft, setRepoDraft] = useState("");
  const [editingRepo, setEditingRepo] = useState(false);
  const [checking, setChecking] = useState(false);
  const [applying, setApplying] = useState(false);
  const [notesOpen, setNotesOpen] = useState(false);
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const reconnectTimerRef = useRef<number | null>(null);

  const loadStatus = useCallback(async () => {
    try {
      const data = await api.get<UpdateSnapshot>("/system/update/status");
      setSnap(data);
      setRepoDraft((prev) => (prev ? prev : data.repo));
    } catch {
      // ignore transient error while restarting
    }
  }, []);

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  // Poll live download / verification / install progress
  useEffect(() => {
    if (!snap || !ACTIVE_PHASES.has(snap.phase)) return;
    if (snap.phase === "restarting") {
      setReconnecting(true);
      return;
    }
    const timer = window.setInterval(() => {
      void loadStatus();
    }, 900);
    return () => window.clearInterval(timer);
  }, [snap?.phase, loadStatus]);

  // Poll /api/v1/health after hot-restart until updated process comes back online
  useEffect(() => {
    if (!reconnecting) return;
    const targetVer = snap?.latest_version;
    let attempts = 0;
    const poll = async () => {
      attempts += 1;
      try {
        const res = await fetch("/api/v1/health", { cache: "no-store" });
        if (res.ok) {
          const data = (await res.json()) as { version?: string };
          if (attempts >= 2 && (!targetVer || data.version === targetVer || attempts >= 8)) {
            if (reconnectTimerRef.current) window.clearInterval(reconnectTimerRef.current);
            setReconnecting(false);
            notify(
              "success",
              `热更新完成，当前已运行 v${data.version || targetVer || "latest"}，正在刷新界面...`
            );
            window.setTimeout(() => window.location.reload(), 900);
            return;
          }
        }
      } catch {
        // expected briefly during execv handoff
      }
      if (attempts > 45) {
        if (reconnectTimerRef.current) window.clearInterval(reconnectTimerRef.current);
        setReconnecting(false);
        notify("info", "热重启耗时较长，请手动刷新页面确认服务状态");
      }
    };
    reconnectTimerRef.current = window.setInterval(() => void poll(), 1500);
    return () => {
      if (reconnectTimerRef.current) {
        window.clearInterval(reconnectTimerRef.current);
        reconnectTimerRef.current = null;
      }
    };
  }, [reconnecting, snap?.latest_version, notify]);

  const handleCheck = async () => {
    setChecking(true);
    try {
      const data = await api.post<UpdateSnapshot>("/system/update/check", {});
      setSnap(data);
      if (data.has_update && data.latest_version) {
        notify("info", `发现新版本 v${data.latest_version}`);
      } else {
        notify("success", data.message || "已完成版本检查");
      }
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "检查更新失败");
      void loadStatus();
    } finally {
      setChecking(false);
    }
  };

  const handleApply = async () => {
    setApplying(true);
    try {
      const data = await api.post<UpdateSnapshot>("/system/update/apply", {});
      setSnap(data);
      notify("info", "已启动后台热更新任务（下载 → SHA-256 校验 → 自检 → 原子替换）");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "触发热更新失败");
    } finally {
      setApplying(false);
    }
  };

  const handleSaveRepo = async () => {
    const clean = repoDraft.trim();
    if (!clean) return;
    try {
      const data = await api.patch<UpdateSnapshot>("/system/update/config", {
        repo: clean,
      });
      setSnap(data);
      setEditingRepo(false);
      notify("success", `已更新发布源为 ${data.repo}`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存发布源失败");
    }
  };

  const isBusy = Boolean(snap && ACTIVE_PHASES.has(snap.phase));
  const dockerUpgradeCmd = "docker compose pull && docker compose up -d";

  return (
    <div className="sg-card p-4 space-y-3.5">
      <div className="flex flex-col sm:flex-row sm:items-start sm:justify-between gap-3">
        <div className="min-w-0 space-y-1">
          <div className="flex items-center gap-2 flex-wrap">
            <h3 className="text-sm font-semibold text-slate-900 dark:text-[#F3F1EC] flex items-center gap-1.5">
              <ArrowUpCircle className="w-4 h-4 text-emerald-600 dark:text-emerald-400" />
              <span>版本管理与应用内热更新</span>
            </h3>
            <span className="px-2 py-0.5 rounded-md bg-[var(--bg-subtle)] border border-[var(--border-hairline)] font-mono text-[11px] font-semibold text-slate-800 dark:text-slate-100">
              v{snap?.current_version || "0.1.0"}
            </span>
            {snap && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-[var(--bg-subtle)] text-[11px] font-mono text-slate-500 dark:text-slate-400">
                {snap.in_container ? (
                  <Container className="w-3 h-3 text-sky-500" />
                ) : (
                  <Server className="w-3 h-3 text-emerald-500" />
                )}
                <span>
                  {snap.in_container ? "容器模式" : "原生二进制"} · {snap.platform}
                </span>
              </span>
            )}
            {snap?.has_update && snap.latest_version && (
              <span className="px-2 py-0.5 rounded-md bg-emerald-500/12 border border-emerald-500/35 text-emerald-700 dark:text-emerald-300 font-mono text-[11px] font-semibold">
                可升级至 v{snap.latest_version}
              </span>
            )}
          </div>
          <p className="text-xs text-slate-500 dark:text-slate-400">
            {snap?.message || "支持从 GitHub Releases 自动校验 SHA-256、自检并原子热重启更新。"}
          </p>
        </div>

        <div className="flex items-center gap-2 flex-wrap shrink-0">
          <button
            type="button"
            disabled={checking || isBusy}
            onClick={() => void handleCheck()}
            className="sg-btn-secondary text-xs px-2.5 py-1.5"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${checking ? "animate-spin" : ""}`} />
            <span>{checking ? "检查中..." : "检查更新"}</span>
          </button>

          {snap?.has_update && snap.can_self_update && snap.download_url && (
            <button
              type="button"
              disabled={applying || isBusy}
              onClick={() => void handleApply()}
              className="sg-btn-primary text-xs px-3 py-1.5"
            >
              <ShieldCheck className="w-3.5 h-3.5" />
              <span>
                {isBusy
                  ? "热更新进行中..."
                  : `一键热更新至 v${snap.latest_version}`}
              </span>
            </button>
          )}
        </div>
      </div>

      {/* Live Progress Bar during download / verify / install / restart */}
      {snap && (isBusy || reconnecting) && (
        <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/[0.04] dark:bg-emerald-500/[0.08] p-3 space-y-2">
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="font-medium text-emerald-800 dark:text-emerald-200 flex items-center gap-1.5">
              <RefreshCw className="w-3.5 h-3.5 animate-spin" />
              <span>
                {reconnecting
                  ? "服务正在平滑热重启，等待新版本上线并自动刷新..."
                  : snap.message}
              </span>
            </span>
            <span className="font-mono text-[11px] text-emerald-700 dark:text-emerald-300 tabular-nums shrink-0">
              {snap.total_bytes > 0 && snap.phase === "downloading"
                ? `${formatBytes(snap.downloaded_bytes)} / ${formatBytes(snap.total_bytes)} · `
                : ""}
              {snap.progress_pct}%
            </span>
          </div>
          <div className="h-1.5 w-full rounded-full bg-emerald-500/15 overflow-hidden">
            <div
              className="h-full rounded-full bg-emerald-600 dark:bg-emerald-400 transition-all duration-300"
              style={{ width: `${Math.max(6, snap.progress_pct)}%` }}
            />
          </div>
        </div>
      )}

      {/* Error Box */}
      {snap?.phase === "error" && snap.error && (
        <div className="rounded-xl border border-rose-500/35 bg-rose-500/5 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
          更新失败：{snap.error}
        </div>
      )}

      {/* Container or Non-Writable Guidance */}
      {snap && !snap.can_self_update && snap.cannot_update_reason && (
        <div className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/50 p-3 space-y-2 text-xs">
          <div className="text-slate-600 dark:text-slate-300">
            {snap.cannot_update_reason}
          </div>
          {snap.in_container && (
            <div className="flex items-center justify-between gap-2 p-2 rounded-lg bg-[#161513] text-[#F2EFE9] font-mono text-[11px]">
              <span className="truncate select-all">{dockerUpgradeCmd}</span>
              <button
                type="button"
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(dockerUpgradeCmd);
                    setCopiedCmd(true);
                    setTimeout(() => setCopiedCmd(false), 1600);
                    notify("success", "已复制容器升级命令");
                  } catch {
                    notify("error", "复制失败");
                  }
                }}
                className="shrink-0 inline-flex items-center gap-1 px-2 py-0.5 rounded bg-[#2B2925] hover:bg-[#3A3732] text-[10.5px]"
              >
                {copiedCmd ? (
                  <Check className="w-3 h-3 text-emerald-400" />
                ) : (
                  <ClipboardCopy className="w-3 h-3" />
                )}
                <span>{copiedCmd ? "已复制" : "复制"}</span>
              </button>
            </div>
          )}
        </div>
      )}

      {/* Release Notes & Metadata Footer */}
      {snap && (
        <div className="pt-2 border-t border-[var(--border-hairline)] flex flex-col gap-2 text-[11.5px]">
          <div className="flex items-center justify-between gap-2 flex-wrap text-slate-500 dark:text-slate-400">
            <div className="flex items-center gap-2 flex-wrap">
              {editingRepo ? (
                <div className="inline-flex items-center gap-1.5">
                  <input
                    className="sg-input py-0.5 px-2 text-xs font-mono w-48"
                    value={repoDraft}
                    onChange={(e) => setRepoDraft(e.target.value)}
                    placeholder="owner/repo"
                  />
                  <button
                    type="button"
                    onClick={() => void handleSaveRepo()}
                    className="sg-btn-primary text-[11px] py-0.5 px-2"
                  >
                    保存
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setRepoDraft(snap.repo);
                      setEditingRepo(false);
                    }}
                    className="sg-btn-secondary text-[11px] py-0.5 px-2"
                  >
                    取消
                  </button>
                </div>
              ) : (
                <>
                  <span className="font-mono">
                    发布源：{snap.repo}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setRepoDraft(snap.repo);
                      setEditingRepo(true);
                    }}
                    className="text-[11px] underline hover:text-slate-800 dark:hover:text-slate-200"
                  >
                    修改
                  </button>
                </>
              )}
              {snap.last_checked_at > 0 && (
                <span>· 上次检查：{formatDateTime(snap.last_checked_at)}</span>
              )}
            </div>

            <div className="flex items-center gap-2.5">
              {snap.release_notes && (
                <button
                  type="button"
                  onClick={() => setNotesOpen((o) => !o)}
                  className="text-slate-600 dark:text-slate-300 hover:underline"
                >
                  {notesOpen ? "收起更新日志" : "查看更新日志"}
                </button>
              )}
              {snap.release_url && (
                <a
                  href={snap.release_url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 text-slate-600 dark:text-slate-300 hover:underline"
                >
                  <span>GitHub Release</span>
                  <ExternalLink className="w-3 h-3" />
                </a>
              )}
              {snap.phase === "up_to_date" && (
                <span className="inline-flex items-center gap-1 text-emerald-600 dark:text-emerald-400 font-medium">
                  <CheckCircle2 className="w-3.5 h-3.5" />
                  <span>已是最新</span>
                </span>
              )}
            </div>
          </div>

          {notesOpen && snap.release_notes && (
            <pre className="p-3 rounded-lg bg-[var(--bg-subtle)]/70 border border-[var(--border-hairline)] text-xs text-slate-700 dark:text-slate-200 whitespace-pre-wrap break-words max-h-56 overflow-y-auto font-sans leading-relaxed">
              {snap.release_notes}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}
