import { AgentRecord } from "../types";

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

export function formatDurationMs(ms: number): string {
  const safe = Math.max(0, Math.round(ms || 0));
  if (safe < 1000) return `${safe}ms`;
  const totalSec = safe / 1000;
  if (totalSec < 60) return `${totalSec.toFixed(1)}s`;
  const mins = Math.floor(totalSec / 60);
  const secs = Math.round(totalSec % 60);
  if (secs === 60) return `${mins + 1}m 0s`;
  return `${mins}m ${secs}s`;
}

export function formatElapsedSec(sec: number): string {
  const safe = Math.max(0, Math.floor(sec || 0));
  if (safe < 60) return `${safe}s`;
  const mins = Math.floor(safe / 60);
  const rem = safe % 60;
  return `${mins}m ${String(rem).padStart(2, "0")}s`;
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
    tone: "bg-subtle text-ink-primary border-edge",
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
    cls: "bg-subtle text-ink-secondary border-hairline",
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
    cls: "bg-inverse text-ink-inverse border-transparent",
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

const TOOL_LABEL_ZH: Record<string, string> = {
  query_assets: "检索资产",
  list_untested_assets: "待测资产",
  insert_assets: "入库资产",
  update_asset_triage: "更新资产状态",
  spawn_intent: "派发意图",
  record_fact: "记录事实",
  report_finding: "上报战果",
  run_verifier: "Stage 2 验活",
  js_harvest: "JS 静态测绘",
  mpa_spider: "同源爬虫",
  route_extract: "路由解析",
  web_fetch: "HTTP 探测",
  tcp_probe: "端口探测",
  Bash: "执行命令",
  shell_open: "交互终端",
  shell_send: "终端输入",
  shell_read: "终端读取",
  shell_close: "关闭终端",
  read_skill: "查阅手册",
  list_skills: "技能列表",
  read_skill_file: "读取手册附件",
  list_skill_files: "手册附件",
  traffic_search: "检索流量",
  traffic_get: "查看流量",
  traffic_blob: "读取流量正文",
  bind_finding_traffic: "绑定流量证据",
  graph_overview: "态势同步",
  list_goals: "目标进度",
  prove_goal: "目标已达成",
  set_goals: "设定目标",
  set_constraints: "更新约束",
  add_hint: "注入提示",
  todo_read: "查看计划",
  todo_write: "更新计划",
  list_findings: "查看战果",
  node_detail: "节点详情",
  expand_digest: "展开摘要",
  search_worker_traces: "检索轨迹",
  get_worker_trace: "查看轨迹",
  shodan_host_lookup: "Shodan 测绘",
  lookup_secret_provenance: "凭据溯源反查",
  wayback_cdx: "历史归档检索",
  compute_totp: "TOTP 动态算码",
  workspace_list: "工作区目录",
  workspace_read: "读取文件",
  workspace_write: "写入文件",
  list_scripts: "检索脚本库",
  save_reusable_script: "沉淀脚本",
  report_capability_gap: "上报能力缺口",
  retest_finding: "漏洞复测",
  submit_retest_verdict: "提交复测结论",
  dispatch_task: "派发任务",
  list_tasks: "查看任务",
  continue_task: "唤醒续跑任务",
  control_task: "任务启停控制",
  list_agents: "查看 Agent 列表",
  save_skill: "更新 Skill 手册",
  list_reports: "查看简报列表",
  generate_action_report: "生成行动简报",
  update_finding_intel: "回写战果状态与估值",
  sync_task_briefing: "同步活体简报",
  analyze_evolution: "进化诊断分析",
  propose_evolution: "提交进化提案",
  list_companies: "查看企业范围",
  add_company_scope: "添加企业范围",
  add_task_scope: "追加任务范围",
  list_running_workers: "查看活跃 Worker",
  steer_worker: "纠偏 Worker",
  kill_worker: "终止 Worker",
  delegate_agent: "联动专家",
  delegate_parallel: "并行联动专家",
};

export function toolDisplayLabel(tool?: string, kind?: string): string {
  const t = (tool || "").trim();
  if (t && TOOL_LABEL_ZH[t]) return TOOL_LABEL_ZH[t];
  if (t.startsWith("custom__")) return `脚本 · ${t.slice(8)}`;
  if (t.startsWith("mcp__")) return `MCP · ${t.slice(5).replace(/__/g, "/")}`;
  if (t) return t;
  if (kind === "assistant") return "推理决策";
  if (kind === "error") return "执行异常";
  return kind || "执行";
}

function stripToolPrefix(text: string, tool: string): string {
  const t = text.trim();
  if (tool && t.toLowerCase().startsWith(`${tool.toLowerCase()}:`)) {
    return t.slice(tool.length + 1).trim();
  }
  return t;
}

function looksLikeRawJson(s: string): boolean {
  const t = s.trim();
  return t.startsWith("{") || t.startsWith("[");
}

function tryParseJson(s: string): unknown | null {
  const t = s.trim();
  if (!looksLikeRawJson(t)) return null;
  try {
    return JSON.parse(t);
  } catch {
    return null;
  }
}

function extractRegexValues(raw: string, key: string, max = 4): string[] {
  const out: string[] = [];
  const re = new RegExp(`"${key}"\\s*:\\s*"([^"\\\\]{1,120})"`, "g");
  let m: RegExpExecArray | null;
  while ((m = re.exec(raw)) !== null) {
    const v = m[1].trim();
    if (v && !out.includes(v)) {
      out.push(v);
      if (out.length >= max) break;
    }
  }
  return out;
}

function extractNumberField(raw: string, key: string): number | null {
  const re = new RegExp(`"${key}"\\s*:\\s*(-?\\d+(?:\\.\\d+)?)`);
  const m = re.exec(raw);
  return m ? Number(m[1]) : null;
}

function summarizeStructuredPayload(
  tool: string,
  kind: string,
  payloadRaw: string,
  callInputRaw?: string
): string | null {
  const body = stripToolPrefix(payloadRaw, tool);
  const callBody = callInputRaw ? stripToolPrefix(callInputRaw, tool) : "";
  const parsed = tryParseJson(body);
  const callParsed = tryParseJson(callBody);

  // 1. Asset queries (handles both full JSON and truncated JSON arrays!)
  if (tool === "query_assets" || tool === "list_untested_assets") {
    if (Array.isArray(parsed)) {
      if (parsed.length === 0) return "未命中匹配资产";
      const hosts = Array.from(
        new Set(
          parsed
            .map((x) =>
              x && typeof x === "object"
                ? String((x as Record<string, unknown>).host || (x as Record<string, unknown>).ip || "")
                : ""
            )
            .filter(Boolean)
        )
      );
      const preview = hosts.slice(0, 3).join("、");
      return `命中 ${parsed.length} 条资产${preview ? `（${preview}${hosts.length > 3 ? " 等" : ""}）` : ""}`;
    }
    if (looksLikeRawJson(body)) {
      const hosts = extractRegexValues(body, "host", 3);
      const idMatches = body.match(/"id"\s*:\s*\d+/g);
      const count = idMatches ? idMatches.length : hosts.length;
      if (hosts.length > 0) {
        return `检索到 ${count > 1 ? `${count}+` : "1"} 条资产（${hosts.join("、")}${body.endsWith("]") ? "" : " 等"}）`;
      }
      if (kind === "tool_use" || callParsed) {
        const src = (callParsed || parsed) as Record<string, unknown> | null;
        if (src) {
          const parts = [
            src.category ? `分类=${src.category}` : "",
            src.query ? `关键词="${src.query}"` : "",
            src.kind ? `类型=${src.kind}` : "",
            src.limit ? `上限 ${src.limit}` : "",
          ].filter(Boolean);
          if (parts.length > 0) return `按条件检索资产（${parts.join("，")}）`;
        }
      }
      return "拉取任务范围资产列表";
    }
  }

  // 2. Spawn intent
  if (tool === "spawn_intent") {
    const obj = (parsed || callParsed) as Record<string, unknown> | null;
    const sum =
      (obj && typeof obj.summary === "string" && obj.summary) ||
      extractRegexValues(body || callBody, "summary", 1)[0];
    const iid =
      (obj && typeof obj.intent_id === "number" && obj.intent_id) ||
      extractNumberField(body, "intent_id");
    if (sum) return `${iid ? `意图 #${iid} · ` : ""}${sum.slice(0, 110)}`;
  }

  // 3. Record fact
  if (tool === "record_fact") {
    const obj = (parsed || callParsed) as Record<string, unknown> | null;
    const sum =
      (obj && typeof obj.summary === "string" && obj.summary) ||
      extractRegexValues(body || callBody, "summary", 1)[0];
    if (sum) return sum.slice(0, 120);
  }

  // 4. Report finding
  if (tool === "report_finding") {
    const obj = (parsed || callParsed) as Record<string, unknown> | null;
    if (obj && obj.gate1_rejected) {
      return `Gate 1 拦截无效候选：${String(obj.reason || obj.code || "占位符/黑名单")}`;
    }
    const title =
      (obj && typeof obj.title === "string" && obj.title) ||
      extractRegexValues(callBody || body, "title", 1)[0];
    const sev =
      (obj && typeof obj.severity === "string" && obj.severity) ||
      extractRegexValues(body || callBody, "severity", 1)[0];
    const fid = extractNumberField(body, "finding_id");
    if (title || fid) {
      return `${fid ? `战果 #${fid}` : "候选战果"}${sev ? ` [${sev}]` : ""}${title ? ` · ${title}` : ""}`;
    }
  }

  // 5. Stage 2 Verifier & Agent Collaboration
  if (tool === "run_verifier") {
    const obj = parsed as Record<string, unknown> | null;
    if (obj) {
      const vid = String(obj.verifier_id || "auto");
      const lv = String(obj.liveness || "unverified").toUpperCase();
      const tier = String(obj.value_tier || "");
      const sum = String(obj.summary || "");
      return `${vid} → ${lv}${tier ? ` ${tier}` : ""}${sum ? ` · ${sum.slice(0, 80)}` : ""}`;
    }
  }
  if (tool === "delegate_agent") {
    const outObj = parsed as Record<string, unknown> | null;
    const inObj = callParsed as Record<string, unknown> | null;
    if (outObj && (outObj.agent_name || outObj.agent_key)) {
      const who = String(outObj.agent_name || outObj.agent_key);
      const callsN = Number(outObj.tool_calls_count || 0);
      const sum = String(outObj.summary || "").replace(/\s+/g, " ").trim();
      return `${who}${callsN > 0 ? ` · ${callsN} 步` : ""}${sum ? ` · ${sum.slice(0, 90)}` : ""}`;
    }
    if (inObj && (inObj.agent_key || inObj.task)) {
      const ak = String(inObj.agent_key || "专家");
      const taskTxt = String(inObj.task || "").replace(/\s+/g, " ").trim();
      return `@${ak}${taskTxt ? ` · ${taskTxt.slice(0, 95)}` : ""}`;
    }
  }
  if (tool === "delegate_parallel") {
    const outObj = parsed as Record<string, unknown> | null;
    const inObj = callParsed as Record<string, unknown> | null;
    if (outObj && Array.isArray(outObj.results)) {
      const total = Number(outObj.total || outObj.results.length);
      const okN = Number(outObj.succeeded || 0);
      const names = Array.from(
        new Set(
          outObj.results
            .map((r) =>
              r && typeof r === "object"
                ? String((r as Record<string, unknown>).agent_key || "")
                : ""
            )
            .filter(Boolean)
        )
      ).join("、");
      return `并行联动 ${total} 位专家${names ? `（${names}）` : ""} · ${okN}/${total} 成功`;
    }
    if (inObj && Array.isArray(inObj.tasks)) {
      const names = Array.from(
        new Set(
          inObj.tasks
            .map((t) =>
              t && typeof t === "object"
                ? String((t as Record<string, unknown>).agent_key || "")
                : ""
            )
            .filter(Boolean)
        )
      ).join("、");
      return `并行委派 ${inObj.tasks.length} 项子任务${names ? `（${names}）` : ""}`;
    }
  }

  // 6. Native Rust web recon tools
  if (tool === "js_harvest") {
    const obj = parsed as Record<string, unknown> | null;
    if (obj) {
      const target = String(obj.target || "");
      const routes = Array.isArray(obj.api_routes) ? obj.api_routes.length : 0;
      const secs = Array.isArray(obj.candidate_secrets) ? obj.candidate_secrets.length : 0;
      const bundles = Array.isArray(obj.bundles_scanned) ? obj.bundles_scanned.length : 0;
      return `${target} · 扫描 ${bundles} 个 JS，发现 ${routes} 条路由 / ${secs} 个候选凭据`;
    }
  }
  if (tool === "mpa_spider") {
    const obj = parsed as Record<string, unknown> | null;
    if (obj) {
      return `${String(obj.start_url || "")} · 爬取 ${Number(obj.pages_crawled || 0)} 页`;
    }
  }
  if (tool === "route_extract") {
    const obj = parsed as Record<string, unknown> | null;
    if (obj) {
      return `提取 ${Number(obj.total_endpoints || 0)} 个接口端点（${String(obj.format || "static")}）`;
    }
  }

  // 7. HTTP fetch / TCP probe / Bash
  if (tool === "web_fetch") {
    const url =
      (callParsed && typeof (callParsed as Record<string, unknown>).url === "string"
        ? String((callParsed as Record<string, unknown>).url)
        : extractRegexValues(callBody || body, "url", 1)[0]) || "";
    const status = extractNumberField(body, "status");
    if (url) return `${url.slice(0, 95)}${status ? ` → HTTP ${status}` : ""}`;
  }
  if (tool === "tcp_probe") {
    const host = extractRegexValues(callBody || body, "host", 1)[0];
    if (host) return `扫描目标 ${host} 端口与服务 Banner`;
  }
  if (tool === "Bash") {
    const cmdObj = (callParsed || parsed) as Record<string, unknown> | null;
    if (cmdObj && typeof cmdObj.command === "string" && cmdObj.command.trim()) {
      return `$ ${stripWorkspaceCdPrefix(cmdObj.command.trim()).replace(/\s+/g, " ").slice(0, 120)}`;
    }
  }
  if (tool === "read_skill" || tool === "list_skill_files" || tool === "read_skill_file") {
    const name = extractRegexValues(callBody || body, "name", 1)[0];
    if (name) return `加载领域手册：${name}`;
  }
  if (tool === "graph_overview") {
    const round = extractNumberField(body, "round_no");
    const cov = extractNumberField(body, "coverage_pct");
    if (round !== null) {
      return `同步态势 · 第 ${round} 轮${cov !== null ? `，资产覆盖率 ${Math.round(cov)}%` : ""}`;
    }
    return "同步当前探索图与覆盖率";
  }
  if (tool === "list_goals") {
    if (Array.isArray(parsed)) return `检查 ${parsed.length} 项任务目标进度`;
    if (looksLikeRawJson(body)) return "检查任务目标进度";
  }
  if (tool === "list_findings") {
    if (Array.isArray(parsed)) return `已汇总 ${parsed.length} 条漏洞/候选记录`;
    if (looksLikeRawJson(body)) return "查看当前已发现漏洞列表";
  }
  if (tool === "todo_write" || tool === "todo_read") {
    const items = extractRegexValues(callBody || body, "content", 2);
    if (items.length > 0) return items.join(" · ").slice(0, 120);
    return "更新执行清单";
  }

  // Generic JSON sanitizer: NEVER return raw JSON blobs!
  if (looksLikeRawJson(body)) {
    if (Array.isArray(parsed)) {
      const hosts = extractRegexValues(body, "host", 2);
      const titles = extractRegexValues(body, "title", 2);
      const preview = [...hosts, ...titles].slice(0, 2).join("、");
      return `返回 ${parsed.length} 项数据${preview ? `（${preview}）` : ""}`;
    }
    if (parsed && typeof parsed === "object") {
      const o = parsed as Record<string, unknown>;
      for (const k of ["summary", "title", "message", "error", "url", "command", "host", "target", "path", "query", "name"]) {
        const v = o[k];
        if (typeof v === "string" && v.trim()) {
          const clean = k === "command" ? `$ ${stripWorkspaceCdPrefix(v.trim())}` : v.trim();
          return clean.replace(/\s+/g, " ").slice(0, 120);
        }
      }
      const keys = Object.keys(o).slice(0, 4);
      return keys.length > 0 ? `完成（${keys.join(", ")}）` : "执行完成";
    }
    // Truncated JSON fallback
    for (const k of ["summary", "title", "message", "command", "url", "host", "name", "query"]) {
      const vals = extractRegexValues(body, k, 2);
      if (vals.length > 0) {
        const txt = vals.join("、");
        return k === "command" ? `$ ${stripWorkspaceCdPrefix(txt)}` : txt.slice(0, 120);
      }
    }
    return `${toolDisplayLabel(tool, kind)}完成`;
  }

  return null;
}

export function formatReadableAction(act: {
  kind?: string;
  tool?: string;
  summary?: string;
  detail?: string;
  is_error?: boolean;
  callInput?: string;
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
  if (kind === "handoff_start" || kind === "handoff_done") {
    return {
      badge: kind === "handoff_start" ? "专家委派 · 启动" : "专家委派 · 返回",
      headline: rawSummary || preview || "Agent 间委派联动",
      subline: preview && preview !== rawSummary ? preview : "",
    };
  }
  if (kind === "verification") {
    return {
      badge: "Stage 2 验活",
      headline: rawSummary || "执行确定性凭据/服务验活",
      subline: preview && preview !== rawSummary ? preview : "",
    };
  }
  if (kind === "planner_idle") {
    return {
      badge: "调度空转提醒",
      headline: rawSummary || "Planner 未生成新意图",
      subline: "",
    };
  }
  if (kind === "assistant") {
    const cleanText = stripMarkdownNoise(act.detail || act.summary || "");
    const isTurnOnly = /^turn\s+\d+$/i.test(cleanText) || /^turn\s+\d+$/i.test(rawSummary);
    return {
      badge: "推理决策",
      headline: isTurnOnly
        ? "分析当前态势并规划下一步行动"
        : (cleanText || rawSummary || "分析态势").slice(0, 140),
      subline: "",
    };
  }

  const label = toolDisplayLabel(tool, kind);

  // Try structured semantic summary first (eliminates raw JSON vomit!)
  const semanticFromSummary = summarizeStructuredPayload(
    tool,
    kind,
    act.summary || "",
    act.callInput || (kind === "tool_use" ? act.detail : undefined)
  );
  const semanticFromDetail =
    !semanticFromSummary && act.detail
      ? summarizeStructuredPayload(tool, kind, act.detail, act.callInput)
      : null;
  const semantic = semanticFromSummary || semanticFromDetail;

  if (act.is_error || kind === "error") {
    return {
      badge: `${label} · 异常`,
      headline: (semantic || rawSummary || preview || "执行遇到错误").slice(0, 140),
      subline: "",
    };
  }

  if (semantic) {
    return {
      badge: label,
      headline: semantic.slice(0, 140),
      subline: "",
    };
  }

  const cleanedSummary = stripWorkspaceCdPrefix(stripToolPrefix(rawSummary, tool));
  if (preview && preview.startsWith("$ ")) {
    const isGenericBashSummary =
      !cleanedSummary ||
      cleanedSummary === `call ${tool}` ||
      cleanedSummary === "call Bash" ||
      looksLikeRawJson(cleanedSummary);
    if (isGenericBashSummary) {
      return {
        badge: label,
        headline: preview,
        subline: "",
      };
    }
  }

  const isGenericCall =
    !cleanedSummary ||
    cleanedSummary.toLowerCase() === `call ${tool.toLowerCase()}` ||
    looksLikeRawJson(cleanedSummary);

  return {
    badge: label,
    headline: isGenericCall
      ? preview && !looksLikeRawJson(preview)
        ? preview.slice(0, 140)
        : `执行${label}`
      : cleanedSummary.slice(0, 140),
    subline: "",
  };
}

export interface CondensedActivityStep<T> {
  key: string;
  badge: string;
  headline: string;
  isError: boolean;
  ts: number;
  durationMs: number;
  spanId?: string;
  agentKey?: string;
  primaryStep: T;
  callInput?: string;
}

/**
 * Condense raw execution logs for clean human display:
 * 1) Filters out empty `turn N` assistant bookkeeping rows.
 * 2) Pairs `tool_use` + `tool_result` (or `handoff_start` + `handoff_done`) by `span_id`
 *    when present, or adjacent matching tool fallback, preserving `duration_ms`.
 */
export function condenseActivitySteps<
  T extends {
    id?: number;
    kind: string;
    tool: string;
    summary: string;
    detail?: string;
    is_error?: boolean;
    span_id?: string;
    agent_key?: string;
    duration_ms?: number;
    created_at: number;
  }
>(items: T[], groupKey: string): Array<CondensedActivityStep<T>> {
  const out: Array<CondensedActivityStep<T>> = [];
  const consumed = new Set<number>();

  for (let i = 0; i < items.length; i++) {
    if (consumed.has(i)) continue;
    const cur = items[i];
    const kind = (cur.kind || "").trim();
    const sumTrim = (cur.summary || "").trim();
    const detTrim = (cur.detail || "").trim();

    // Hide empty "turn N" assistant bookkeeping noise
    if (
      kind === "assistant" &&
      (/^turn\s+\d+$/i.test(sumTrim) || !sumTrim) &&
      (!detTrim || /^turn\s+\d+$/i.test(detTrim))
    ) {
      continue;
    }

    if (kind === "tool_use" || kind === "handoff_start") {
      const expectedPairKind = kind === "tool_use" ? "tool_result" : "handoff_done";
      let matchIdx = -1;
      if (cur.span_id) {
        for (let j = i + 1; j < Math.min(items.length, i + 24); j++) {
          if (consumed.has(j)) continue;
          const cand = items[j];
          if (cand.kind === expectedPairKind && cand.span_id === cur.span_id) {
            matchIdx = j;
            break;
          }
        }
      }
      if (matchIdx < 0 && i + 1 < items.length && !consumed.has(i + 1)) {
        const next = items[i + 1];
        if (next.kind === expectedPairKind && next.tool === cur.tool) {
          matchIdx = i + 1;
        }
      }
      if (matchIdx >= 0) {
        const next = items[matchIdx];
        consumed.add(matchIdx);
        const readable = formatReadableAction({
          ...next,
          callInput: cur.detail || cur.summary,
        });
        out.push({
          key: String(next.id ?? `${groupKey}-m-${i}`),
          badge: readable.badge,
          headline: readable.headline,
          isError: Boolean(next.is_error || cur.is_error),
          ts: Number(next.created_at || cur.created_at || 0),
          durationMs: Number(next.duration_ms ?? cur.duration_ms ?? 0),
          spanId: next.span_id || cur.span_id,
          agentKey: next.agent_key || cur.agent_key,
          primaryStep: next,
          callInput: cur.detail,
        });
        continue;
      }
    }

    const readable = formatReadableAction(cur);
    out.push({
      key: String(cur.id ?? `${groupKey}-s-${i}`),
      badge: readable.badge,
      headline: readable.headline,
      isError: Boolean(cur.is_error),
      ts: Number(cur.created_at || 0),
      durationMs: Number(cur.duration_ms ?? 0),
      spanId: cur.span_id,
      agentKey: cur.agent_key,
      primaryStep: cur,
    });
  }

  // Fallback if all items were bare `turn N` rows (e.g. currently mid-thinking)
  if (out.length === 0 && items.length > 0) {
    const last = items[items.length - 1];
    out.push({
      key: String(last.id ?? `${groupKey}-thinking`),
      badge: "思考规划",
      headline: "正在分析当前态势并决策下一步动作...",
      isError: false,
      ts: Number(last.created_at || 0),
      durationMs: Number(last.duration_ms ?? 0),
      spanId: last.span_id,
      agentKey: last.agent_key,
      primaryStep: last,
    });
  }

  return out;
}

export interface ParsedWorkerIdentity {
  raw: string;
  slotId: string;
  personaKey: string;
  displaySlot: string;
  personaName: string;
  avatar: string;
  color: string;
  isPlanner: boolean;
  isVerifier: boolean;
  isRetester: boolean;
  isOperator: boolean;
}

const SLOT_COLORS = ["emerald", "cyan", "indigo", "amber", "violet", "rose"];

function pickSlotColor(slotId: string): string {
  const s = slotId.toLowerCase();
  if (s === "planner") return "amber";
  if (s === "verifier") return "emerald";
  if (s === "retester") return "cyan";
  if (s.startsWith("worker-")) {
    const n = Number.parseInt(s.slice(7), 10);
    if (Number.isFinite(n) && n > 0) {
      return SLOT_COLORS[(n - 1) % SLOT_COLORS.length];
    }
  }
  let h = 0;
  for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0;
  return SLOT_COLORS[h % SLOT_COLORS.length];
}

export function parseWorkerIdentity(
  rawWorker: string,
  agentKeyHint?: string,
  agents?: AgentRecord[]
): ParsedWorkerIdentity {
  const raw = (rawWorker || "worker").trim() || "worker";
  const lower = raw.toLowerCase();

  let slotId = raw;
  let personaKey = (agentKeyHint || "").trim();

  if (lower === "planner") {
    slotId = "planner";
    personaKey = personaKey || "planner";
  } else if (lower === "verifier") {
    slotId = "verifier";
    personaKey = personaKey || "verifier";
  } else if (lower === "retester" || lower.startsWith("retester-")) {
    slotId = "retester";
    personaKey = personaKey || "retester";
  } else if (lower === "operator") {
    slotId = "operator";
    personaKey = "operator";
  } else if (raw.includes("@")) {
    const [slotPart, personaPart] = raw.split("@", 2);
    slotId = slotPart.trim() || "worker";
    personaKey = personaKey || personaPart.trim() || "worker";
  } else {
    slotId = raw;
    if (!personaKey) {
      personaKey = lower.startsWith("worker") ? "worker" : raw;
    }
  }

  const isPlanner = slotId === "planner";
  const isVerifier = slotId === "verifier";
  const isRetester = slotId === "retester";
  const isOperator = slotId === "operator";

  const matchedAgent = agents?.find(
    (a) => a.key.toLowerCase() === personaKey.toLowerCase()
  );

  const displaySlot = isPlanner
    ? "Planner"
    : isVerifier
    ? "Verifier"
    : isRetester
    ? "Retester"
    : isOperator
    ? "Operator"
    : slotId;

  const fallbackPersonaName = isPlanner
    ? "编排中枢"
    : isVerifier
    ? "Stage 2 验活引擎"
    : isRetester
    ? "漏洞复测专家"
    : isOperator
    ? "操作员"
    : personaKey === "worker" || personaKey === "agent"
    ? "通用排查员"
    : personaKey;

  const personaName = matchedAgent?.name || fallbackPersonaName;
  const avatar =
    matchedAgent?.avatar ||
    (isPlanner ? "compass" : isVerifier ? "shield" : isRetester ? "zap" : "cpu");
  const color = matchedAgent?.color || pickSlotColor(slotId);

  return {
    raw,
    slotId,
    personaKey,
    displaySlot,
    personaName,
    avatar,
    color,
    isPlanner,
    isVerifier,
    isRetester,
    isOperator,
  };
}

export function workerOrderWeight(name: string): number {
  const slot = (name || "").trim().split("@", 1)[0].toLowerCase();
  if (slot === "planner") return 0;
  if (slot.startsWith("worker-")) {
    const n = Number.parseInt(slot.slice(7), 10);
    return Number.isFinite(n) ? 1 + n : 50;
  }
  if (slot === "verifier") return 80;
  if (slot === "retester") return 81;
  return 100;
}

export interface WorkerAccent {
  dot: string;
  badge: string;
  borderLeft: string;
  roleLabel: string;
}

const WORKER_PALETTE: Array<{ dot: string; badge: string; borderLeft: string }> = [
  {
    dot: "bg-emerald-500",
    badge: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
    borderLeft: "border-l-emerald-500",
  },
  {
    dot: "bg-sky-500",
    badge: "bg-sky-500/12 text-sky-700 dark:text-sky-300 border-sky-500/30",
    borderLeft: "border-l-sky-500",
  },
  {
    dot: "bg-violet-500",
    badge: "bg-violet-500/12 text-violet-700 dark:text-violet-300 border-violet-500/30",
    borderLeft: "border-l-violet-500",
  },
  {
    dot: "bg-orange-500",
    badge: "bg-orange-500/12 text-orange-700 dark:text-orange-300 border-orange-500/30",
    borderLeft: "border-l-orange-500",
  },
  {
    dot: "bg-teal-500",
    badge: "bg-teal-500/12 text-teal-700 dark:text-teal-300 border-teal-500/30",
    borderLeft: "border-l-teal-500",
  },
  {
    dot: "bg-pink-500",
    badge: "bg-pink-500/12 text-pink-700 dark:text-pink-300 border-pink-500/30",
    borderLeft: "border-l-pink-500",
  },
];

export function getWorkerAccent(worker: string): WorkerAccent {
  const slot = (worker || "agent").trim().split("@", 1)[0].toLowerCase();
  const persona = (worker || "").includes("@")
    ? worker.split("@", 2)[1].trim()
    : "";
  if (slot === "planner") {
    return {
      dot: "bg-amber-500",
      badge: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30",
      borderLeft: "border-l-amber-500",
      roleLabel: "编排中枢",
    };
  }
  if (slot === "retester" || slot === "verifier" || slot.startsWith("retester-")) {
    return {
      dot: "bg-cyan-500",
      badge: "bg-cyan-500/12 text-cyan-700 dark:text-cyan-300 border-cyan-500/30",
      borderLeft: "border-l-cyan-500",
      roleLabel: slot === "verifier" ? "Stage 2 验活" : "Stage 3 复测",
    };
  }
  let idx = 0;
  if (slot.startsWith("worker-")) {
    const n = Number.parseInt(slot.slice(7), 10);
    if (Number.isFinite(n) && n > 0) idx = (n - 1) % WORKER_PALETTE.length;
  } else {
    let hash = 0;
    for (let i = 0; i < slot.length; i++) hash = (hash * 31 + slot.charCodeAt(i)) >>> 0;
    idx = hash % WORKER_PALETTE.length;
  }
  const p = WORKER_PALETTE[idx];
  return {
    ...p,
    roleLabel: persona
      ? persona
      : slot.startsWith("worker")
      ? "执行节点"
      : "专家 Agent",
  };
}

export function summarizeToolTrace(
  tool: string,
  inputPreview?: string,
  outputPreview?: string,
  isError?: boolean
): { label: string; summary: string } {
  const label = toolDisplayLabel(tool, "tool_result");
  const readable = formatReadableAction({
    kind: "tool_result",
    tool,
    summary: outputPreview || inputPreview || "",
    detail: outputPreview || inputPreview || "",
    callInput: inputPreview,
    is_error: isError,
  });
  return {
    label,
    summary: readable.headline,
  };
}
