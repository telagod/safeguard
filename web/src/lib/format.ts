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
    tone: "bg-[#E9E4DA] text-[#1A1917] dark:bg-[#2E2B27] dark:text-[#F3EFE6] border-[#CFC7B8] dark:border-[#49453E]",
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
    cls: "bg-[#EEEAE0] text-[#3D3A34] dark:bg-[#2A2824] dark:text-[#DDD6C8] border-[#D8D1C4] dark:border-[#413E38]",
  },
  paused: {
    label: "已暂停",
    cls: "bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300 border-amber-300 dark:border-amber-500/30",
  },
  settling: {
    label: "收尾中",
    cls: "bg-stone-200 text-stone-800 dark:bg-stone-700/40 dark:text-stone-200 border-stone-300 dark:border-stone-600",
  },
  completed: {
    label: "已完成",
    cls: "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] border-[#1A1917] dark:border-[#F3EFE6]",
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
  cyan: "bg-slate-900/10 text-slate-900 dark:bg-slate-100/15 dark:text-slate-100 border-slate-900/20 dark:border-slate-100/25",
  emerald: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
  indigo: "bg-stone-800/10 text-stone-800 dark:bg-stone-200/15 dark:text-stone-200 border-stone-500/30",
  amber: "bg-amber-500/15 text-amber-700 dark:text-amber-300 border-amber-500/30",
  rose: "bg-rose-500/15 text-rose-700 dark:text-rose-300 border-rose-500/30",
  violet: "bg-stone-700/15 text-stone-700 dark:text-stone-300 border-stone-500/30",
};

export function isTaskTerminalOrPaused(status: string): boolean {
  return (
    status === "paused" ||
    status === "completed" ||
    status === "stopped" ||
    status === "failed" ||
    status === "timeout"
  );
}

export function extractActivityTargetPreview(detail?: string): string {
  if (!detail) return "";
  const trimmed = detail.trim();
  if (!trimmed) return "";
  if (trimmed.startsWith("{")) {
    try {
      const obj = JSON.parse(trimmed) as Record<string, unknown>;
      if (typeof obj.command === "string" && obj.command.trim()) {
        const cleanedCmd = stripWorkspaceCdPrefix(obj.command.trim());
        return `$ ${cleanedCmd.replace(/\s+/g, " ").slice(0, 140)}`;
      }
      for (const k of ["url", "query", "target", "path", "intent_id", "message"]) {
        const val = obj[k];
        if (typeof val === "string" && val.trim()) {
          return `${k}: ${val.trim().replace(/\s+/g, " ").slice(0, 140)}`;
        }
        if (typeof val === "number") {
          return `${k}: ${val}`;
        }
      }
    } catch {
      // fall through to plain text preview
    }
  }
  const firstLine = stripWorkspaceCdPrefix(trimmed.split(/\r?\n/)[0]?.trim() ?? "");
  return firstLine.slice(0, 140);
}

export function stripWorkspaceCdPrefix(cmd: string): string {
  return cmd.replace(
    /^cd\s+["']?[^\s;&"']*\/workspaces\/task-\d+["']?\s*(?:&&|;)\s*/i,
    ""
  );
}

export function stripMarkdownNoise(text: string): string {
  if (!text) return "";
  return text
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/`([^`\n]+)`/g, "$1")
    .replace(/\*\*([^*\n]+)\*\*/g, "$1")
    .replace(/__([^_\n]+)__/g, "$1")
    .replace(/^\s*#{1,6}\s+/gm, "")
    .replace(/^\s*[-*]\s+/gm, "")
    .replace(/\s+/g, " ")
    .trim();
}

export function formatReadableAction(act: {
  kind?: string;
  tool?: string;
  summary?: string;
  detail?: string;
  is_error?: boolean;
}): { badge: string; headline: string; subline: string } {
  const kind = (act.kind || "").trim();
  const tool = (act.tool || "").trim();
  const rawSummary = stripMarkdownNoise(act.summary || "");
  const preview = extractActivityTargetPreview(act.detail);

  if (kind === "steer_queued") {
    return {
      badge: "定向纠偏 · 待注入",
      headline: rawSummary || preview || "已下发纠偏指令",
      subline: "",
    };
  }
  if (kind === "steer_applied") {
    return {
      badge: "已采纳纠偏",
      headline: rawSummary || "Worker 已将纠偏纳入推理",
      subline: preview && preview !== rawSummary ? preview : "",
    };
  }
  if (kind === "operator_directive" || kind === "continue") {
    return {
      badge: "调度指令",
      headline: rawSummary || preview || "已下发全局指令",
      subline: preview && preview !== rawSummary ? preview : "",
    };
  }
  if (kind === "assistant") {
    const cleanText = stripMarkdownNoise(act.detail || act.summary || "");
    return {
      badge: tool || "思考决策",
      headline: (rawSummary || cleanText || "推理决策").slice(0, 140),
      subline:
        cleanText && cleanText !== rawSummary ? cleanText.slice(0, 140) : "",
    };
  }
  if (act.is_error || kind === "error") {
    return {
      badge: tool ? `${tool} · 异常` : "执行异常",
      headline: (rawSummary || preview || "执行遇到错误").slice(0, 140),
      subline: preview && preview !== rawSummary ? preview : "",
    };
  }

  const badge = tool || kind || "执行";
  const cleanedSummary = stripWorkspaceCdPrefix(rawSummary);
  if (preview && preview.startsWith("$ ")) {
    const isGenericBashSummary =
      !cleanedSummary ||
      cleanedSummary === `call ${tool}` ||
      cleanedSummary === "call Bash" ||
      cleanedSummary.startsWith("{");
    if (isGenericBashSummary) {
      return {
        badge,
        headline: preview,
        subline: "",
      };
    }
  }
  return {
    badge,
    headline: (cleanedSummary || preview || "推进步骤").slice(0, 140),
    subline:
      preview && preview !== cleanedSummary && !preview.startsWith("{")
        ? preview.slice(0, 140)
        : "",
  };
}

export function workerOrderWeight(name: string): number {
  if (name === "planner") return 0;
  if (name.startsWith("worker-")) {
    const n = Number.parseInt(name.slice(7), 10);
    return Number.isFinite(n) ? 1 + n : 50;
  }
  return 100;
}
