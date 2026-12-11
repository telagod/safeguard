import { t } from "@/i18n";

export {
  priorityTierClass,
  priorityTierForScore,
  SURFACE_CATEGORIES,
  surfaceCategoryMeta,
  triageStatusLabel,
} from "@/lib/asset-triage-meta";
export type { DeepenPlaybook, EngagementMode } from "@/lib/types";

export interface FindingCategoryDef {
  key: string;
  label: string;
  description: string;
  badgeClass: string;
}

export const FINDING_CATEGORIES: FindingCategoryDef[] = [
  {
    key: "ai_llm_keys",
    label: t("AI & LLM Keys"),
    description: t("OpenAI, Anthropic, Gemini, Azure OpenAI and model API keys"),
    badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
  },
  {
    key: "ai_llm_endpoints",
    label: t("AI Gateways & Apps"),
    description: t("Unauthenticated Ollama, vLLM, LiteLLM, Dify, One-API & WebUI gateways"),
    badgeClass: "border-fuchsia-500/35 bg-fuchsia-500/10 text-fuchsia-600 dark:text-fuchsia-300",
  },
  {
    key: "cloud_iam_vcs",
    label: t("Cloud & VCS IAM"),
    description: t("AWS, GCP, Azure, GitHub/GitLab tokens, S3/OSS buckets & K8s configs"),
    badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
  },
  {
    key: "auth_rce_takeover",
    label: t("RCE & Account Takeover"),
    description: t("Remote code execution, auth bypass, IDOR, admin & privilege takeover"),
    badgeClass: "border-red-500/35 bg-red-500/10 text-red-600 dark:text-red-300",
  },
  {
    key: "data_infra_unauth",
    label: t("Data & Infra Exposure"),
    description: t("Unauthenticated Redis, MySQL, PostgreSQL, MongoDB, Elasticsearch & MinIO"),
    badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
  },
  {
    key: "web_api_vulns",
    label: t("Web & API Vulns"),
    description: t("SQLi, SSRF, XSS, XXE, path traversal, file upload, CSRF & CORS flaws"),
    badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
  },
  {
    key: "secrets_config_leak",
    label: t("Secrets & Config Leaks"),
    description: t("Leaked .env files, JWT secrets, DB passwords, source maps & info leaks"),
    badgeClass: "border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300",
  },
  {
    key: "network_other",
    label: t("Config & Network Hardening"),
    description: t("Service misconfigurations, TLS/banner exposure, DoS & transport issues"),
    badgeClass: "border-border bg-muted/60 text-muted-foreground",
  },
];

const CATEGORY_BY_KEY = new Map(FINDING_CATEGORIES.map((c) => [c.key, c]));

export function findingCategoryMeta(key?: string): FindingCategoryDef {
  return CATEGORY_BY_KEY.get(key ?? "") ?? FINDING_CATEGORIES[7];
}

export interface CanonicalVulnClassDef {
  key: string;
  label: string;
  defaultCategory: string;
}

export const CANONICAL_VULNCLASSES: CanonicalVulnClassDef[] = [
  { key: "ai_key_leak", label: t("AI / Model API Key Leak"), defaultCategory: "ai_llm_keys" },
  { key: "ai_endpoint_exposure", label: t("AI Gateway / Endpoint Exposure"), defaultCategory: "ai_llm_endpoints" },
  { key: "cloud_iam_leak", label: t("Cloud / VCS Credential Leak"), defaultCategory: "cloud_iam_vcs" },
  { key: "credential_exposure", label: t("Credential Exposure"), defaultCategory: "secrets_config_leak" },
  { key: "secrets_config_leak", label: t("Secrets & Config Leak"), defaultCategory: "secrets_config_leak" },
  { key: "unauth_access", label: t("Unauthenticated Access"), defaultCategory: "auth_rce_takeover" },
  { key: "auth_bypass", label: t("Authentication Bypass"), defaultCategory: "auth_rce_takeover" },
  { key: "broken_access_control", label: t("Broken Access Control"), defaultCategory: "auth_rce_takeover" },
  { key: "idor", label: t("IDOR / Horizontal Escalation"), defaultCategory: "auth_rce_takeover" },
  { key: "rce", label: t("Remote Code Execution (RCE)"), defaultCategory: "auth_rce_takeover" },
  { key: "sqli", label: t("SQL Injection"), defaultCategory: "web_api_vulns" },
  { key: "ssrf", label: t("Server-Side Request Forgery (SSRF)"), defaultCategory: "web_api_vulns" },
  { key: "xss", label: t("Cross-Site Scripting (XSS)"), defaultCategory: "web_api_vulns" },
  { key: "csrf", label: t("Cross-Site Request Forgery (CSRF)"), defaultCategory: "web_api_vulns" },
  { key: "cors", label: t("CORS Misconfiguration"), defaultCategory: "web_api_vulns" },
  { key: "path_traversal", label: t("Path Traversal / Arbitrary Read"), defaultCategory: "web_api_vulns" },
  { key: "file_upload", label: t("Arbitrary File Upload"), defaultCategory: "web_api_vulns" },
  { key: "xxe", label: t("XML External Entity (XXE)"), defaultCategory: "web_api_vulns" },
  { key: "open_redirect", label: t("Open Redirect"), defaultCategory: "web_api_vulns" },
  { key: "storage_misconfig", label: t("Storage / Bucket Exposure"), defaultCategory: "data_infra_unauth" },
  { key: "info_disclosure", label: t("Information Disclosure"), defaultCategory: "secrets_config_leak" },
  { key: "rate_limit_dos", label: t("Rate Limit / DoS"), defaultCategory: "network_other" },
  { key: "misconfiguration", label: t("Security Misconfiguration"), defaultCategory: "network_other" },
];

const VULN_BY_KEY = new Map(CANONICAL_VULNCLASSES.map((v) => [v.key, v]));

export function vulnClassLabel(vulnclass?: string): string {
  const norm = (vulnclass ?? "").trim().toLowerCase();
  if (!norm) return t("Uncategorized");
  const hit = VULN_BY_KEY.get(norm);
  return hit ? hit.label : (vulnclass ?? t("Uncategorized"));
}

export interface EngagementModeDef {
  key: "hunt" | "deepen" | "audit";
  label: string;
  shortLabel: string;
  description: string;
  badgeClass: string;
}

export const ENGAGEMENT_MODES: EngagementModeDef[] = [
  {
    key: "hunt",
    label: t("Value Hunt"),
    shortLabel: t("Hunt"),
    description: t(
      "EV-prioritized entrypoints, fast dead-end circuit breaking, stop once high-value targets are captured",
    ),
    badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
  },
  {
    key: "deepen",
    label: t("Finding Deep-Dive"),
    shortLabel: t("Deepen"),
    description: t("Locked onto seed findings for permission mapping, escalation, lateral pivot, and PoC proof"),
    badgeClass: "border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300",
  },
  {
    key: "audit",
    label: t("Surface Audit"),
    shortLabel: t("Audit"),
    description: t("Methodical P0-to-P3 attack surface sweep with strict asset coverage reconciliation"),
    badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
  },
];

const MODE_BY_KEY = new Map(ENGAGEMENT_MODES.map((m) => [m.key, m]));

export function engagementModeMeta(mode?: string): EngagementModeDef {
  return MODE_BY_KEY.get((mode ?? "hunt") as "hunt" | "deepen" | "audit") ?? ENGAGEMENT_MODES[0];
}

export interface DeepenPlaybookDef {
  key: "boundary" | "escalate" | "lateral" | "crystallize";
  label: string;
  description: string;
  hint: string;
}

export const DEEPEN_PLAYBOOKS: DeepenPlaybookDef[] = [
  {
    key: "boundary",
    label: t("Permission & Quota Boundary"),
    description: t("Probe accessible models, roles, endpoints, billing/quota limits, and read-vs-write capabilities."),
    hint: t("Ideal for leaked API keys, tokens, or partially restricted sessions."),
  },
  {
    key: "escalate",
    label: t("Privilege Escalation & Impact"),
    description: t("Chain this weakness toward admin takeover, RCE, horizontal/vertical bypass, or core data access."),
    hint: t("Ideal for web/API flaws, IDOR, SSRF, or unauth endpoints."),
  },
  {
    key: "lateral",
    label: t("Cross-Surface Lateral Pivot"),
    description: t("Test whether this credential or flaw unlocks sibling hosts, subdomains, CI/CD, or internal APIs."),
    hint: t("Ideal when issuer domains, org IDs, or sibling assets exist in scope."),
  },
  {
    key: "crystallize",
    label: t("Deterministic PoC & Evidence"),
    description: t(
      "Produce a minimal reproducible curl/python command, bind live HTTP traffic, and refresh finding intel.",
    ),
    hint: t("Ideal when preparing deterministic verification and payout/audit proof."),
  },
];

export function deepenPlaybookMeta(key?: string): DeepenPlaybookDef {
  return DEEPEN_PLAYBOOKS.find((p) => p.key === key) ?? DEEPEN_PLAYBOOKS[1];
}
