import { t } from "@/i18n";
import type { CredentialGroup, CredentialItem, CredentialStatus } from "@/lib/types";

export type ClassTone = "emerald" | "green" | "amber" | "orange" | "red" | "sky" | "slate";

export interface StatusClassMeta {
  labelKey: string;
  shortKey: string;
  tone: ClassTone;
  group: CredentialGroup;
}

export const STATUS_CLASS_META: Record<string, StatusClassMeta> = {
  // available
  live_callable: {
    labelKey: "Model callable · 200",
    shortKey: "Callable",
    tone: "emerald",
    group: "available",
  },
  live: {
    labelKey: "Auth valid",
    shortKey: "Valid",
    tone: "green",
    group: "available",
  },
  region_blocked: {
    labelKey: "Region / egress blocked",
    shortKey: "Region blocked",
    tone: "orange",
    group: "available",
  },
  rate_limited: {
    labelKey: "Rate limited (429)",
    shortKey: "Rate limited",
    tone: "amber",
    group: "available",
  },
  quota_limited: {
    labelKey: "Quota limited",
    shortKey: "Quota limited",
    tone: "amber",
    group: "available",
  },
  permission_403: {
    labelKey: "API permission denied (403)",
    shortKey: "403 restricted",
    tone: "orange",
    group: "available",
  },

  // pending
  unverified: {
    labelKey: "Pending verification",
    shortKey: "Pending check",
    tone: "slate",
    group: "pending",
  },
  network_error: {
    labelKey: "Network unreachable",
    shortKey: "Network error",
    tone: "slate",
    group: "pending",
  },
  proxy_blocked: {
    labelKey: "Egress / compliance blocked",
    shortKey: "Proxy blocked",
    tone: "slate",
    group: "pending",
  },
  server_error: {
    labelKey: "Upstream server error (5xx)",
    shortKey: "5xx error",
    tone: "sky",
    group: "pending",
  },

  // dead
  revoked: {
    labelKey: "Revoked / invalid",
    shortKey: "Revoked",
    tone: "red",
    group: "dead",
  },
  oauth_revoked: {
    labelKey: "OAuth revoked",
    shortKey: "OAuth revoked",
    tone: "red",
    group: "dead",
  },
  billing_depleted: {
    labelKey: "Billing depleted",
    shortKey: "Billing depleted",
    tone: "orange",
    group: "dead",
  },
  malformed_secret: {
    labelKey: "Malformed / truncated",
    shortKey: "Malformed",
    tone: "slate",
    group: "dead",
  },
  incomplete_pair: {
    labelKey: "Missing paired secret",
    shortKey: "Incomplete pair",
    tone: "slate",
    group: "dead",
  },
  unsupported_verifier: {
    labelKey: "No verifier yet",
    shortKey: "No verifier",
    tone: "slate",
    group: "dead",
  },
};

export const STATUS_CLASS_ORDER: string[] = [
  "live_callable",
  "live",
  "region_blocked",
  "rate_limited",
  "quota_limited",
  "permission_403",
  "unverified",
  "network_error",
  "proxy_blocked",
  "server_error",
  "revoked",
  "oauth_revoked",
  "billing_depleted",
  "malformed_secret",
  "incomplete_pair",
  "unsupported_verifier",
];

export interface GroupMeta {
  key: CredentialGroup;
  labelKey: string;
  accentClass: string;
  badgeClass: string;
  defaultOpen: boolean;
  classes: string[];
}

export const GROUP_ORDER: CredentialGroup[] = ["available", "pending", "dead"];

export const GROUP_META: Record<CredentialGroup, GroupMeta> = {
  available: {
    key: "available",
    labelKey: "Available & limited",
    accentClass: "text-emerald-600 dark:text-emerald-400",
    badgeClass: "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
    defaultOpen: true,
    classes: ["live_callable", "live", "region_blocked", "rate_limited", "quota_limited", "permission_403"],
  },
  pending: {
    key: "pending",
    labelKey: "Pending & transport errors",
    accentClass: "text-sky-600 dark:text-sky-400",
    badgeClass: "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300",
    defaultOpen: true,
    classes: ["unverified", "network_error", "proxy_blocked", "server_error"],
  },
  dead: {
    key: "dead",
    labelKey: "Invalid & unverifiable",
    accentClass: "text-red-600 dark:text-red-400",
    badgeClass: "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300",
    defaultOpen: false,
    classes: [
      "revoked",
      "oauth_revoked",
      "billing_depleted",
      "malformed_secret",
      "incomplete_pair",
      "unsupported_verifier",
    ],
  },
};

export interface CategoryTab {
  key: string;
  labelKey: string;
}

export const CATEGORY_TABS: CategoryTab[] = [
  { key: "all", labelKey: "All" },
  { key: "llm_key", labelKey: "LLM Keys" },
  { key: "cloud_iam", labelKey: "Cloud & IAM" },
  { key: "oauth_identity", labelKey: "OAuth Tokens" },
  { key: "dev_platform", labelKey: "Dev Platforms" },
  { key: "app_saas", labelKey: "App & SaaS" },
];

export const HTTP_STATUS_CHIPS = [200, 400, 401, 402, 403, 429] as const;

export function classToneStyle(tone?: ClassTone): string {
  switch (tone) {
    case "emerald":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "green":
      return "border-green-500/30 bg-green-500/10 text-green-700 dark:text-green-300";
    case "amber":
      return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
    case "orange":
      return "border-orange-500/30 bg-orange-500/10 text-orange-700 dark:text-orange-300";
    case "red":
      return "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300";
    case "sky":
      return "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300";
    default:
      return "border-slate-500/30 bg-slate-500/10 text-slate-700 dark:text-slate-300";
  }
}

export function statusBadgeStyle(status: CredentialStatus): string {
  switch (status) {
    case "live":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "invalid":
      return "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300";
    case "error":
      return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
    default:
      return "border-slate-500/30 bg-slate-500/10 text-slate-700 dark:text-slate-300";
  }
}

export function statusLabel(status: CredentialStatus): string {
  switch (status) {
    case "live":
      return t("Usable");
    case "invalid":
      return t("Invalid");
    case "error":
      return t("Probe error");
    default:
      return t("Unverified");
  }
}

export function statusClassLabel(statusClass?: string): string | null {
  if (!statusClass) return null;
  const meta = STATUS_CLASS_META[statusClass];
  return meta ? t(meta.labelKey) : statusClass;
}

export function credBadge(cred: CredentialItem): { text: string; httpSuffix: string; cls: string } {
  const meta = cred.status_class ? STATUS_CLASS_META[cred.status_class] : undefined;
  const showHttp =
    typeof cred.http_status === "number" &&
    cred.http_status > 0 &&
    !((cred.status_class === "live_callable" || cred.status_class === "live") && cred.http_status === 200);
  const httpSuffix = showHttp ? `· ${cred.http_status}` : "";
  if (meta) {
    return {
      text: t(meta.labelKey),
      httpSuffix,
      cls: classToneStyle(meta.tone),
    };
  }
  return {
    text: statusLabel(cred.status),
    httpSuffix,
    cls: statusBadgeStyle(cred.status),
  };
}

export function friendlyTypeLabel(cred: CredentialItem): string | null {
  const rawKind = (cred.kind ?? "").trim().toLowerCase();
  const provider = (cred.provider ?? "").trim().toLowerCase();
  const category = (cred.category ?? "").trim().toLowerCase();

  // Map specific known kinds first.
  if (rawKind === "gcp_service_account" || rawKind === "service_account" || rawKind === "sa_json") {
    return t("GCP Service Account");
  }
  if (rawKind === "oauth" || rawKind === "oauth_token" || rawKind === "oauth_json" || rawKind === "google_oauth") {
    return t("OAuth");
  }
  if (rawKind === "github_pat" || rawKind === "github_token") {
    return t("GitHub PAT");
  }
  if (rawKind === "aws_key" || rawKind === "aws_access_key" || rawKind === "aws_iam") {
    return t("AWS Key");
  }
  if (rawKind === "jwt") return "JWT";
  if (rawKind === "bearer" || rawKind === "bearer_token") return "Bearer";

  if (rawKind === "api_key" || rawKind === "key" || rawKind === "token") {
    if (provider === "aistudio" || provider === "gemini" || provider === "google_ai") return "Gemini Key";
    if (provider === "openai") return "OpenAI Key";
    if (provider === "anthropic") return "Anthropic Key";
    if (provider === "github") return "GitHub PAT";
    if (provider === "gitlab") return "GitLab Token";
    if (provider === "stripe") return "Stripe Key";
    if (provider === "slack") return "Slack Token";
    if (category === "llm_key") return t("LLM Key");
  }

  // Never surface bare meaningless "credential" / "generic" / "unknown" labels.
  if (rawKind && rawKind !== "credential" && rawKind !== "generic" && rawKind !== "unknown" && rawKind !== "other") {
    return cred.kind;
  }

  switch (category) {
    case "llm_key":
      if (provider === "aistudio" || provider === "gemini" || provider === "google_ai") return "Gemini Key";
      if (provider === "openai") return "OpenAI Key";
      if (provider === "anthropic") return "Anthropic Key";
      return t("LLM Key");
    case "cloud_iam":
      return t("Cloud IAM");
    case "oauth_identity":
      return t("OAuth");
    case "dev_platform":
      return t("Dev Platform");
    case "app_saas":
      return t("App & SaaS");
    default:
      return null;
  }
}

export function cleanProviderLabel(provider?: string): string | null {
  const p = (provider ?? "").trim();
  if (!p) return null;
  const lower = p.toLowerCase();
  if (lower === "credential" || lower === "unknown" || lower === "generic") return null;
  return p;
}

export function sourceKindLabel(kind: string): string {
  switch (kind) {
    case "claim":
      return t("CLAIM extraction");
    case "auto_bash":
      return t("Command output");
    case "sandbox_file":
      return t("Sandbox file");
    case "notes":
      return t("Run notes");
    case "manual":
      return t("Manual entry");
    case "loot":
      return t("Finding loot");
    default:
      return kind || t("Unknown");
  }
}

export function formatGroupBreakdown(group: CredentialGroup, classCounts: Record<string, number>): string {
  const meta = GROUP_META[group];
  const parts: string[] = [];
  const sorted = meta.classes
    .map((key) => ({ key, count: classCounts[key] ?? 0 }))
    .filter((x) => x.count > 0)
    .sort((a, b) => b.count - a.count)
    .slice(0, 4);
  for (const item of sorted) {
    const cm = STATUS_CLASS_META[item.key];
    if (cm) parts.push(`${t(cm.shortKey)} ${item.count}`);
  }
  return parts.join(" · ");
}

export function tryFormatJson(secret: string): string | null {
  const trimmed = secret.trimStart();
  if (!trimmed.startsWith("{")) return null;
  try {
    const parsed: unknown = JSON.parse(secret);
    if (parsed !== null && typeof parsed === "object") {
      return JSON.stringify(parsed, null, 2);
    }
    return null;
  } catch {
    return null;
  }
}

export function secretPreviewTitle(secret: string): string {
  if (secret.length <= 120) return secret;
  return `${secret.slice(0, 120)}…`;
}
