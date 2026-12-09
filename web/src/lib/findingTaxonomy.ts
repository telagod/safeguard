import { Finding } from "../types";

export type FindingCategoryId =
  | "ai_llm_keys"
  | "ai_llm_endpoints"
  | "cloud_iam_vcs"
  | "auth_rce_takeover"
  | "data_infra_unauth"
  | "web_api_vulns"
  | "secrets_config_leak"
  | "network_other";

export interface FindingCategoryMeta {
  id: FindingCategoryId;
  label: string;
  shortLabel: string;
  description: string;
  tone: string;
}

export const FINDING_CATEGORIES: FindingCategoryMeta[] = [
  {
    id: "ai_llm_keys",
    label: "AI 密钥与额度",
    shortLabel: "AI 密钥",
    description: "OpenAI / Anthropic / DeepSeek / OpenRouter / Gemini / Azure API Key",
    tone: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
  },
  {
    id: "ai_llm_endpoints",
    label: "AI 推理面与网关",
    shortLabel: "AI 推理面",
    description: "Ollama / vLLM / LiteLLM / One-API / Open-WebUI / MCP / ComfyUI",
    tone: "bg-teal-500/12 text-teal-700 dark:text-teal-300 border-teal-500/30",
  },
  {
    id: "cloud_iam_vcs",
    label: "云凭据 / 代码库 / Webhook",
    shortLabel: "云与代码库",
    description: "AWS / 阿里云 / GitHub / GitLab PAT / Slack / 飞书 / S3 / OSS",
    tone: "bg-sky-500/12 text-sky-700 dark:text-sky-300 border-sky-500/30",
  },
  {
    id: "auth_rce_takeover",
    label: "高危越权 / 认证绕过 / RCE",
    shortLabel: "越权 / RCE",
    description: "命令执行、SSRF、SQL 注入、后台接管、认证绕过、账号接管",
    tone: "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/30",
  },
  {
    id: "data_infra_unauth",
    label: "数据库与基础设施暴露",
    shortLabel: "数据与基建",
    description: "Redis / ES / MongoDB / K8s / Docker / Grafana / Prometheus / MinIO",
    tone: "bg-orange-500/12 text-orange-700 dark:text-orange-300 border-orange-500/30",
  },
  {
    id: "web_api_vulns",
    label: "Web / API 接口漏洞",
    shortLabel: "Web / API",
    description: "IDOR / BOLA / GraphQL / Swagger / 文件上传 / 路径遍历 / CORS",
    tone: "bg-violet-500/12 text-violet-700 dark:text-violet-300 border-violet-500/30",
  },
  {
    id: "secrets_config_leak",
    label: "配置 / 源码 / JS 泄密",
    shortLabel: "配置与泄密",
    description: ".env / Actuator / Heapdump / .git / SourceMap / 备份与敏感信息泄露",
    tone: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30",
  },
  {
    id: "network_other",
    label: "网络服务与其他",
    shortLabel: "网络与其他",
    description: "端口暴露、网络设备、IoT、通用安全发现",
    tone: "bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/25",
  },
];

const CATEGORY_MAP = new Map<FindingCategoryId, FindingCategoryMeta>(
  FINDING_CATEGORIES.map((c) => [c.id, c])
);

export function getFindingCategoryMeta(id: FindingCategoryId): FindingCategoryMeta {
  return CATEGORY_MAP.get(id) ?? FINDING_CATEGORIES[FINDING_CATEGORIES.length - 1];
}

export function classifyFinding(f: Pick<Finding, "domain" | "verifier_id" | "vuln_type" | "title" | "summary">): FindingCategoryMeta {
  const vid = (f.verifier_id || "").toLowerCase();
  const domain = (f.domain || "").toLowerCase();
  const blob = `${f.title || ""} ${f.vuln_type || ""} ${f.summary || ""} ${vid}`.toLowerCase();

  // 1. AI/LLM Keys (highest-value specific keys)
  if (
    /(openai|anthropic|claude|openrouter|deepseek|gemini|google_ai|azure_openai|groq|mistral|cohere|moonshot|zhipu|dashscope|siliconflow|perplexity).*key|sk-[a-z0-9_-]{8,}|ai_key|llm_key|api_key.*(openai|claude|deepseek|openrouter|gemini)/.test(
      blob
    ) ||
    /^(openai|anthropic|openrouter|deepseek|gemini|azure_openai)_key$/.test(vid)
  ) {
    return getFindingCategoryMeta("ai_llm_keys");
  }

  // 2. AI/LLM Inference Endpoints & Gateways
  if (
    domain === "ai-llm" ||
    /(ollama|vllm|litellm|one-api|new-api|open-webui|comfyui|dify|fastgpt|ragflow|mcp_server|model.*endpoint|inference|llm.*gateway|\/v1\/models|\/api\/tags)/.test(
      blob
    ) ||
    vid.includes("ollama") ||
    vid.includes("litellm") ||
    vid.includes("vllm")
  ) {
    return getFindingCategoryMeta("ai_llm_endpoints");
  }

  // 3. Cloud / IAM / VCS / Webhooks
  if (
    domain === "cloud-iam" ||
    /(aws|akia|aliyun|alibaba|tencent|gcp|azure|github|gitlab|ghp_|glpat|slack|feishu|lark|dingtalk|discord|webhook|s3|oss|cos|iam|sts|docker_registry|harbor|npm_token|pypi)/.test(
      blob
    ) ||
    /^(github_pat|gitlab_pat|aws|slack|feishu|docker_registry)/.test(vid)
  ) {
    return getFindingCategoryMeta("cloud_iam_vcs");
  }

  // 4. High-Impact Auth Bypass / Takeover / RCE / Injection
  if (
    /(rce|remote code|command injection|cmd_inj|sqli|sql injection|ssrf|xxe|ssti|deserializ|auth_bypass|auth bypass|authentication bypass|account takeover|privilege escalation|jwt.*forge|jwt.*none|admin.*bypass|unauth.*admin|default.*password|weak.*password|arbitrary.*file.*read|lfi|rfi)/.test(
      blob
    )
  ) {
    return getFindingCategoryMeta("auth_rce_takeover");
  }

  // 5. Database & Infra Unauth / Exposure
  if (
    domain === "data-infra" ||
    /(redis|elasticsearch|kibana|mongodb|postgres|mysql|clickhouse|memcached|etcd|consul|zookeeper|kubelet|kubernetes|k8s|docker.*api|grafana|prometheus|minio|rabbitmq|kafka|nacos|druid|phpmyadmin|adminer)/.test(
      blob
    ) ||
    /^(redis|elasticsearch|kubelet|grafana|minio)/.test(vid)
  ) {
    return getFindingCategoryMeta("data_infra_unauth");
  }

  // 6. Secrets / Config / Source Leak
  if (
    /(secret|credential|password|token|apikey|api_key|\.env|dotenv|actuator|heapdump|env_leak|\.git|sourcemap|\.map|js_secret|hardcoded|backup|config.*leak|phpinfo|debug.*mode|pprof|private.*key|ssh.*key)/.test(
      blob
    )
  ) {
    return getFindingCategoryMeta("secrets_config_leak");
  }

  // 7. Web / API Vulnerabilities
  if (
    domain === "web-api" ||
    /(idor|bola|bfla|graphql|swagger|openapi|cors|xss|csrf|upload|traversal|redirect|api|web|http|endpoint|unauth|disclosure|exposure|directory listing)/.test(
      blob
    )
  ) {
    return getFindingCategoryMeta("web_api_vulns");
  }

  // 8. Network / IoT / Other
  return getFindingCategoryMeta("network_other");
}

export type FunnelBucket = "live" | "review" | "dead";

export function findingFunnelBucket(f: Pick<Finding, "stage" | "liveness">): FunnelBucket {
  if (f.liveness === "live" || f.liveness === "limited") return "live";
  if (
    f.stage === "archived_dead" ||
    f.liveness === "revoked" ||
    f.liveness === "exhausted" ||
    f.liveness === "unreachable"
  ) {
    return "dead";
  }
  return "review";
}

export interface ValuationChip {
  label: string;
  tone: "emerald" | "amber" | "sky" | "neutral";
}

export function extractValuationChips(f: Finding): ValuationChip[] {
  const chips: ValuationChip[] = [];
  const val = f.valuation && typeof f.valuation === "object" ? f.valuation : null;

  if (val) {
    if (typeof val.quota_summary === "string" && val.quota_summary.trim()) {
      chips.push({ label: val.quota_summary.slice(0, 26), tone: "amber" });
    }
    if (typeof val.related_resources_count === "number" && val.related_resources_count > 0) {
      chips.push({ label: `${val.related_resources_count} 关联资源`, tone: "sky" });
    }
    const balUsd =
      typeof val.balance_usd === "number"
        ? val.balance_usd
        : typeof val.remaining_usd === "number"
        ? val.remaining_usd
        : typeof val.credits_usd === "number"
        ? val.credits_usd
        : null;
    if (balUsd !== null) {
      chips.push({
        label: `余额 $${balUsd.toFixed(2)}`,
        tone: balUsd > 0 ? "emerald" : "amber",
      });
    }

    const balCny =
      typeof val.balance_cny === "number"
        ? val.balance_cny
        : typeof val.cny_balance === "number"
        ? val.cny_balance
        : null;
    if (balCny !== null) {
      chips.push({
        label: `余额 ¥${balCny.toFixed(2)}`,
        tone: balCny > 0 ? "emerald" : "amber",
      });
    }

    const modelsCount =
      typeof val.model_count === "number"
        ? val.model_count
        : Array.isArray(val.models)
        ? val.models.length
        : null;
    if (modelsCount !== null && modelsCount > 0) {
      chips.push({ label: `${modelsCount} 模型`, tone: "sky" });
    }

    if (typeof val.scopes === "string" && val.scopes.trim()) {
      chips.push({ label: `权限: ${val.scopes.slice(0, 26)}`, tone: "sky" });
    } else if (Array.isArray(val.scopes) && val.scopes.length > 0) {
      chips.push({ label: `权限: ${val.scopes.slice(0, 3).join(",")}`, tone: "sky" });
    }

    if (typeof val.user === "string" && val.user.trim()) {
      chips.push({ label: `@${val.user.slice(0, 22)}`, tone: "neutral" });
    } else if (typeof val.account === "string" && val.account.trim()) {
      chips.push({ label: val.account.slice(0, 24), tone: "neutral" });
    }

    if (typeof val.db_keys === "number" && val.db_keys >= 0) {
      chips.push({ label: `${val.db_keys} keys`, tone: "amber" });
    }
    if (typeof val.indices_count === "number" && val.indices_count >= 0) {
      chips.push({ label: `${val.indices_count} 索引`, tone: "amber" });
    }
  }

  if (f.proof_traffic_id) {
    chips.push({ label: `流量 #${f.proof_traffic_id}`, tone: "neutral" });
  }
  if (f.verifier_id) {
    chips.push({ label: f.verifier_id, tone: "neutral" });
  }

  return chips.slice(0, 4);
}

export function buildFindingSessionTitle(findings: Finding[]): string {
  if (findings.length === 0) return "战果专项对话";
  if (findings.length === 1) {
    const f = findings[0];
    return `战果深挖 · #${f.id} ${f.title.slice(0, 28)}`;
  }
  const cats = Array.from(new Set(findings.map((f) => classifyFinding(f).shortLabel)));
  const prefix = cats.length === 1 ? cats[0] : "战果专项";
  return `${prefix} · ${findings.length} 条战果`;
}

const VALUATION_KEY_ZH: Record<string, string> = {
  account: "归属账号",
  user: "归属用户",
  username: "归属用户",
  login: "归属账号",
  provider: "服务商",
  high_privilege: "高危权限",
  is_admin: "管理员权限",
  balance_usd: "可用余额",
  remaining_usd: "剩余额度",
  credits_usd: "可用额度",
  balance_cny: "可用余额",
  cny_balance: "可用余额",
  model_count: "可用模型",
  tier: "账户等级",
  org: "所属组织",
  organization: "所属组织",
  db_keys: "键值数量",
  indices_count: "索引数量",
  status_code: "HTTP 状态",
  endpoint: "接口地址",
  region: "区域",
  role: "角色",
  quota_summary: "配额边界",
  capability_summary: "能力结论",
  related_resources_count: "关联资源数",
};

const VALUATION_LIST_KEY_ZH: Record<string, string> = {
  permissions: "权限范围",
  scopes: "权限范围",
  models: "可用模型",
  roles: "关联角色",
  indices: "索引列表",
  related_resources: "关联资源清单",
};

const STAGE_ZH: Record<string, string> = {
  candidate: "候选",
  verifying: "验活中",
  verified: "已实测验证",
  reported: "已入简报",
  needs_review: "待复核",
  archived_dead: "已过滤失效",
};

export function formatStageLabel(stage?: string): string {
  if (!stage) return "候选";
  return STAGE_ZH[stage] || stage;
}

export interface FormattedValuation {
  scalars: Array<{ key: string; label: string; value: string; highlight?: "emerald" | "rose" | "amber" }>;
  lists: Array<{ key: string; label: string; items: string[] }>;
}

export function formatValuationDisplay(val?: Record<string, unknown> | null): FormattedValuation {
  const scalars: FormattedValuation["scalars"] = [];
  const lists: FormattedValuation["lists"] = [];
  if (!val || typeof val !== "object") return { scalars, lists };

  for (const [k, raw] of Object.entries(val)) {
    if (k === "raw" || raw === null || raw === undefined || raw === "") continue;

    if (Array.isArray(raw)) {
      const items = raw
        .map((x) => (typeof x === "string" ? x.trim() : String(x)))
        .filter(Boolean);
      if (items.length > 0) {
        lists.push({
          key: k,
          label: VALUATION_LIST_KEY_ZH[k] || VALUATION_KEY_ZH[k] || k,
          items,
        });
      }
      continue;
    }

    if (typeof raw === "string" && (k === "scopes" || k === "permissions")) {
      const items = raw
        .split(/[,\s]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      if (items.length > 1) {
        lists.push({ key: k, label: VALUATION_LIST_KEY_ZH[k] || "权限范围", items });
        continue;
      }
    }

    const label = VALUATION_KEY_ZH[k] || k;
    if (typeof raw === "boolean") {
      scalars.push({
        key: k,
        label,
        value: raw ? "是" : "否",
        highlight: raw && (k === "high_privilege" || k === "is_admin") ? "rose" : undefined,
      });
    } else if (typeof raw === "number") {
      if (k === "balance_usd" || k === "remaining_usd" || k === "credits_usd") {
        scalars.push({
          key: k,
          label,
          value: `$${raw.toFixed(2)}`,
          highlight: raw > 0 ? "emerald" : "amber",
        });
      } else if (k === "balance_cny" || k === "cny_balance") {
        scalars.push({
          key: k,
          label,
          value: `¥${raw.toFixed(2)}`,
          highlight: raw > 0 ? "emerald" : "amber",
        });
      } else {
        scalars.push({ key: k, label, value: String(raw) });
      }
    } else if (typeof raw === "object") {
      continue;
    } else {
      scalars.push({ key: k, label, value: String(raw) });
    }
  }

  return { scalars, lists };
}

export function extractPrimaryHighlightChip(f: Finding): string | null {
  const chips = extractValuationChips(f);
  const meaningful = chips.find(
    (c) => !c.label.startsWith("流量 #") && c.label !== f.verifier_id
  );
  return meaningful ? meaningful.label : null;
}

const SEVERITY_DOT_CLS: Record<string, string> = {
  critical: "bg-rose-500",
  high: "bg-orange-500",
  medium: "bg-amber-500",
  low: "bg-sky-500",
  info: "bg-slate-400",
};

export function severityDotClass(severity?: string): string {
  return SEVERITY_DOT_CLS[(severity || "info").toLowerCase()] || SEVERITY_DOT_CLS.info;
}

/** Strip noisy agent investigation process diary from legacy summaries, keeping key facts only. */
export function distillKeySummary(raw?: string): string {
  if (!raw) return "";
  let s = raw.trim();
  // Drop appended raw verifier suffix "| Live GitHub token for ..." (already rendered cleanly in valuation grid)
  const pipeIdx = s.indexOf(" | ");
  if (pipeIdx > 20) {
    s = s.slice(0, pipeIdx).trim();
  }
  // Remove process-diary sentences like "此前 intent 17581 记录..." or "验证控制在 <=1 次"
  s = s
    .replace(/此前\s*intent\s*#?\d+[^。；\n]*[。；]?/gi, "")
    .replace(/[（(][^()（）]*(?:未进一步枚举|验证控制在|≤\s*\d+\s*次|首次入库|从未入\s*finding)[^()（）]*[）)]/gi, "")
    .replace(/20\d{2}-\d{2}-\d{2}T[\dx:.-]+Z?\s*本次\s*(?:GET|POST|PUT|HEAD)\s+https?:\/\/\S+\s*实测\s*HTTP\s*\d+[，,。；]?/gi, "")
    .replace(/\s{2,}/g, " ")
    .replace(/[；;]\s*[。]/g, "。")
    .trim();
  return s || raw.trim();
}

const SECRET_PATTERNS: Array<{ label: string; re: RegExp }> = [
  { label: "GitHub PAT", re: /\b(gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})\b/ },
  { label: "GitLab PAT", re: /\b(glpat-[A-Za-z0-9_-]{16,})\b/ },
  { label: "OpenAI / LLM Key", re: /\b(sk-(?:proj-|or-v1-|ant-api\d+-|svcacct-)?[A-Za-z0-9_-]{20,})\b/ },
  { label: "AWS Access Key", re: /\b(AKIA[0-9A-Z]{16})\b/ },
  { label: "Google / Gemini Key", re: /\b(AIza[0-9A-Za-z_-]{30,})\b/ },
  { label: "Slack Token", re: /\b(xox[baprs]-[0-9A-Za-z-]{16,})\b/ },
];

export function extractKeyCredential(f?: Finding | null): { label: string; value: string } | null {
  if (!f) return null;
  const hay = `${f.summary || ""}\n${typeof f.evidence === "string" ? f.evidence : JSON.stringify(f.evidence ?? {})}`;
  for (const p of SECRET_PATTERNS) {
    const m = p.re.exec(hay);
    if (m && m[1]) {
      return { label: p.label, value: m[1] };
    }
  }
  return null;
}


