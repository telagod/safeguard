export function formatTimeAgo(tsSecs: number): string {
  if (!tsSecs) return "—";
  const now = Math.floor(Date.now() / 1000);
  const diff = Math.max(0, now - tsSecs);
  if (diff < 60) return `${diff}秒前`;
  if (diff < 3600) return `${Math.floor(diff / 60)}分钟前`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}小时前`;
  return `${Math.floor(diff / 86400)}天前`;
}

export function formatDateTime(tsSecs: number): string {
  if (!tsSecs) return "—";
  return new Date(tsSecs * 1000).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function formatNumber(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(n);
}

export function formatBytes(bytes: number): string {
  if (!bytes) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB"];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val.toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
}

export const CATEGORY_LABELS: Record<string, string> = {
  web_app: "Web 应用与门户",
  api_service: "API 与微服务",
  network_infra: "网络与边界设施",
  database_cache: "数据与存储服务",
  remote_admin: "远程管理与运维面",
  identity_auth: "认证与身份系统",
  iot_mobile_client: "终端、移动与 IoT",
  cloud_supply: "云资源与供应链",
};

export const TRIAGE_LABELS: Record<string, { label: string; tone: string }> = {
  unprocessed: {
    label: "待处理",
    tone: "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300 border-slate-200 dark:border-slate-700",
  },
  processing: {
    label: "处理中",
    tone: "bg-cyan-50 text-cyan-700 dark:bg-cyan-500/15 dark:text-cyan-300 border-cyan-200 dark:border-cyan-500/30",
  },
  done: {
    label: "已处理",
    tone: "bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300 border-emerald-200 dark:border-emerald-500/30",
  },
  ignored: {
    label: "已忽略",
    tone: "bg-zinc-100 text-zinc-500 dark:bg-zinc-800/70 dark:text-zinc-400 border-zinc-200 dark:border-zinc-700",
  },
};

export const RISK_BADGE: Record<string, { label: string; cls: string }> = {
  critical: {
    label: "严重",
    cls: "bg-rose-100 text-rose-800 dark:bg-rose-500/20 dark:text-rose-300 border-rose-300 dark:border-rose-500/40",
  },
  high: {
    label: "高危",
    cls: "bg-orange-100 text-orange-800 dark:bg-orange-500/20 dark:text-orange-300 border-orange-300 dark:border-orange-500/40",
  },
  medium: {
    label: "中危",
    cls: "bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300 border-amber-300 dark:border-amber-500/40",
  },
  low: {
    label: "低危",
    cls: "bg-sky-100 text-sky-800 dark:bg-sky-500/20 dark:text-sky-300 border-sky-300 dark:border-sky-500/40",
  },
  info: {
    label: "信息",
    cls: "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300 border-slate-200 dark:border-slate-700",
  },
};

export const TASK_STATUS_BADGE: Record<string, { label: string; cls: string }> = {
  running: {
    label: "运行中",
    cls: "bg-emerald-100 text-emerald-800 dark:bg-emerald-500/20 dark:text-emerald-300 border-emerald-300 dark:border-emerald-500/30",
  },
  queued: {
    label: "排队中",
    cls: "bg-indigo-100 text-indigo-800 dark:bg-indigo-500/20 dark:text-indigo-300 border-indigo-300 dark:border-indigo-500/30",
  },
  paused: {
    label: "已暂停",
    cls: "bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300 border-amber-300 dark:border-amber-500/30",
  },
  settling: {
    label: "收尾中",
    cls: "bg-cyan-100 text-cyan-800 dark:bg-cyan-500/20 dark:text-cyan-300 border-cyan-300 dark:border-cyan-500/30",
  },
  completed: {
    label: "已完成",
    cls: "bg-cyan-50 text-cyan-700 dark:bg-cyan-500/15 dark:text-cyan-300 border-cyan-200 dark:border-cyan-500/30",
  },
  stopped: {
    label: "已停止",
    cls: "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300 border-slate-200 dark:border-slate-700",
  },
  failed: {
    label: "失败",
    cls: "bg-rose-100 text-rose-800 dark:bg-rose-500/20 dark:text-rose-300 border-rose-300 dark:border-rose-500/30",
  },
  timeout: {
    label: "超时",
    cls: "bg-orange-100 text-orange-800 dark:bg-orange-500/20 dark:text-orange-300 border-orange-300 dark:border-orange-500/30",
  },
};

export const AGENT_COLOR_STYLE: Record<string, string> = {
  cyan: "bg-cyan-500/15 text-cyan-600 dark:text-cyan-300 border-cyan-500/30",
  emerald: "bg-emerald-500/15 text-emerald-600 dark:text-emerald-300 border-emerald-500/30",
  indigo: "bg-indigo-500/15 text-indigo-600 dark:text-indigo-300 border-indigo-500/30",
  amber: "bg-amber-500/15 text-amber-600 dark:text-amber-300 border-amber-500/30",
  rose: "bg-rose-500/15 text-rose-600 dark:text-rose-300 border-rose-500/30",
  violet: "bg-violet-500/15 text-violet-600 dark:text-violet-300 border-violet-500/30",
};
