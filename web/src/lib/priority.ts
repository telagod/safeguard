import { api } from "./api";
import { Asset } from "../types";

export type AssetPriorityTier = "P0" | "P1" | "P2" | "P3";

export interface AssetPriorityAssessment {
  tier: AssetPriorityTier;
  score: number;
  reasons: string[];
  label: string;
}

export const HIGH_PRIORITY_CATEGORIES = [
  "remote_admin",
  "database_cache",
  "identity_auth",
  "api_service",
  "cloud_supply",
] as const;

export const P0_CATEGORIES = new Set(["remote_admin", "database_cache", "identity_auth"]);
export const P1_CATEGORIES = new Set(["api_service", "cloud_supply", "network_infra"]);

const CRITICAL_PORTS = new Set([
  22, 23, 2375, 2376, 3306, 3389, 5432, 5900, 6379, 6443, 8080, 8443, 9000, 9001, 9200, 9300,
  11211, 11434, 27017,
]);

const HIGH_RISK_TECH_RE =
  /swagger|openapi|graphql|actuator|spring|jenkins|gitlab|harbor|nacos|k8s|kubernetes|minio|redis|elastic|kibana|grafana|prometheus|keycloak|cas|oauth|ollama|vllm|litellm|triton|jupyter|mlflow|airflow|nexus|sonarqube|phpmyadmin|adminer|shiro|weblogic|ruoyi|jeecg|n8n|dify|open-webui|comfyui/i;

const HIGH_RISK_PATH_RE =
  /\/(admin|manage|console|dashboard|swagger|api-docs|openapi|graphql|actuator|v1|v2|auth|login|oauth|sso|graphql|metrics|debug|env|config|internal|upload|proxy|chat\/completions|models)\b/i;

const HIGH_RISK_TITLE_RE =
  /后台|管理|登录|认证|控制台|网关|接口|swagger|api|admin|console|dashboard|portal|jenkins|gitlab|grafana|kibana|minio|nacos|jupyter|ollama|litellm|dify|webui|keycloak|sso/i;

export const PRIORITY_BADGE: Record<
  AssetPriorityTier,
  { label: string; short: string; cls: string; dot: string }
> = {
  P0: {
    label: "P0 关键暴露",
    short: "P0",
    cls: "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/35",
    dot: "bg-rose-500",
  },
  P1: {
    label: "P1 高价值面",
    short: "P1",
    cls: "bg-orange-500/12 text-orange-700 dark:text-orange-300 border-orange-500/35",
    dot: "bg-orange-500",
  },
  P2: {
    label: "P2 常规关注",
    short: "P2",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30",
    dot: "bg-amber-500",
  },
  P3: {
    label: "P3 低优先级",
    short: "P3",
    cls: "bg-slate-500/10 text-slate-600 dark:text-slate-400 border-slate-500/20",
    dot: "bg-slate-400",
  },
};

export function assessAssetPriority(a: Asset): AssetPriorityAssessment {
  let score = 0;
  const reasons: string[] = [];

  // 1. Category base weight
  if (a.category === "remote_admin") {
    score += 55;
    reasons.push("运维管理面");
  } else if (a.category === "database_cache") {
    score += 55;
    reasons.push("数据存储暴露");
  } else if (a.category === "identity_auth") {
    score += 50;
    reasons.push("认证身份入口");
  } else if (a.category === "api_service") {
    score += 36;
    reasons.push("API / 微服务");
  } else if (a.category === "cloud_supply") {
    score += 36;
    reasons.push("云/供应链");
  } else if (a.category === "network_infra") {
    score += 24;
    reasons.push("边界设施");
  } else if (a.category === "iot_mobile_client") {
    score += 18;
  } else {
    score += 12;
  }

  // 2. Kind bonus (concrete live service/endpoint > bare domain)
  if (a.kind === "endpoint") {
    score += 14;
  } else if (a.kind === "service") {
    score += 10;
  }

  // 3. Technology fingerprints
  const techs = a.props?.technologies ?? [];
  const hitTech = techs.find((t) => HIGH_RISK_TECH_RE.test(t));
  if (hitTech) {
    score += 24;
    reasons.push(hitTech.slice(0, 18));
  }

  // 4. Sensitive path or title
  if (a.path && HIGH_RISK_PATH_RE.test(a.path)) {
    score += 18;
    if (reasons.length < 3) reasons.push("敏感路径");
  } else if (a.title && HIGH_RISK_TITLE_RE.test(a.title)) {
    score += 14;
    if (reasons.length < 3) reasons.push("高敏标题");
  }

  // 5. Sensitive non-standard port
  if (a.port > 0 && CRITICAL_PORTS.has(a.port)) {
    score += 14;
    if (reasons.length < 3) reasons.push(`端口 ${a.port}`);
  }

  // 6. Live HTTP response bonus
  if (a.status_code >= 200 && a.status_code < 300) {
    score += 10;
  } else if (a.status_code === 401 || a.status_code === 403) {
    score += 12;
    if (reasons.length < 3) reasons.push(`HTTP ${a.status_code}`);
  } else if (a.status_code >= 500) {
    score += 8;
    if (reasons.length < 3) reasons.push(`HTTP ${a.status_code}`);
  }

  // 7. Triage urgency modifier
  if (a.triage_status === "unprocessed") {
    score += 12;
  } else if (a.triage_status === "processing") {
    score += 4;
  } else if (a.triage_status === "done") {
    score -= 22;
  } else if (a.triage_status === "ignored") {
    score -= 50;
  }

  // 8. Real-time verification funnel feedback (live loot elevates, dead-only demotes)
  if ((a.live_findings_count ?? 0) > 0) {
    if (a.verified_tier === "P0") {
      score += 120;
      reasons.unshift(`实测活体 P0 ×${a.live_findings_count}`);
    } else if (a.verified_tier === "P1") {
      score += 80;
      reasons.unshift(`实测活体 P1 ×${a.live_findings_count}`);
    } else {
      score += 45;
      reasons.unshift(`实测活体 ×${a.live_findings_count}`);
    }
  } else if ((a.dead_findings_count ?? 0) > 0 && a.verified_tier === "P3") {
    score = Math.max(0, score - 45);
    reasons.unshift(`已过滤死链 ×${a.dead_findings_count}`);
  }

  let tier: AssetPriorityTier;
  if (score >= 70) tier = "P0";
  else if (score >= 46) tier = "P1";
  else if (score >= 24) tier = "P2";
  else tier = "P3";

  return {
    tier,
    score,
    reasons: reasons.slice(0, 3),
    label: PRIORITY_BADGE[tier].label,
  };
}

export function formatAssetTarget(a: Asset): string {
  const host = a.host || a.ip || `#${a.id}`;
  const hasExplicitPort = a.port > 0 && a.port !== 80 && a.port !== 443;
  const portPart = hasExplicitPort || (a.port > 0 && !a.proto_or_method?.startsWith("http"))
    ? `:${a.port}`
    : "";
  const pathPart = a.path && a.path !== "/" ? a.path : "";
  return `${host}${portPart}${pathPart}`;
}

export function httpStatusBadgeClass(code: number): string {
  if (code >= 200 && code < 300) {
    return "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30";
  }
  if (code >= 300 && code < 400) {
    return "bg-sky-500/12 text-sky-700 dark:text-sky-300 border-sky-500/30";
  }
  if (code === 401 || code === 403) {
    return "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30";
  }
  if (code >= 500) {
    return "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/30";
  }
  return "bg-slate-500/10 text-slate-600 dark:text-slate-400 border-slate-500/20";
}

export interface ScoredAsset {
  asset: Asset;
  priority: AssetPriorityAssessment;
}

/**
 * Fetches high-priority assets across critical attack-surface categories in parallel
 * so P0/P1 targets are never drowned out by bulk web_app imports.
 */
export async function fetchHighPriorityAssets(opts?: {
  onlyUnprocessed?: boolean;
  perCategoryLimit?: number;
  signal?: AbortSignal;
}): Promise<ScoredAsset[]> {
  const limit = opts?.perCategoryLimit ?? 35;
  const triageQs = opts?.onlyUnprocessed ? "&triage_status=unprocessed" : "";
  const queries = [
    ...HIGH_PRIORITY_CATEGORIES.map(
      (cat) => `/assets?category=${cat}&limit=${limit}${triageQs}`
    ),
    `/assets?category=web_app&limit=30${triageQs}`,
  ];
  const results = await Promise.allSettled(
    queries.map((path) => api.get<{ items: Asset[] }>(path, opts?.signal))
  );
  const byId = new Map<number, Asset>();
  for (const r of results) {
    if (r.status === "fulfilled") {
      for (const a of r.value.items || []) {
        byId.set(a.id, a);
      }
    }
  }
  const scored: ScoredAsset[] = Array.from(byId.values()).map((asset) => ({
    asset,
    priority: assessAssetPriority(asset),
  }));
  scored.sort(
    (a, b) =>
      b.priority.score - a.priority.score ||
      (b.asset.last_seen || 0) - (a.asset.last_seen || 0)
  );
  return scored;
}
