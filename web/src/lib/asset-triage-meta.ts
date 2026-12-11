import { t } from "@/i18n";

export interface SurfaceCategoryDef {
  key: string;
  label: string;
  description: string;
  tier: "P0" | "P1" | "P2" | "P3";
}

export const SURFACE_CATEGORIES: SurfaceCategoryDef[] = [
  {
    key: "ai_llm",
    label: t("AI & Model Gateways"),
    description: t("Ollama, vLLM, LiteLLM, Dify, One-API, Open-WebUI"),
    tier: "P0",
  },
  {
    key: "admin_control",
    label: t("Admin & Ops Control Planes"),
    description: t("Grafana, Kibana, Portainer, Nacos, SSH, RDP, Bastion"),
    tier: "P0",
  },
  {
    key: "data_storage",
    label: t("Datastores & Cache"),
    description: t("MySQL, PostgreSQL, Redis, Elasticsearch, MongoDB, MinIO"),
    tier: "P0",
  },
  {
    key: "identity_auth",
    label: t("Identity & Authentication"),
    description: t("SSO, OAuth, OIDC, LDAP, Keycloak, Login Portals"),
    tier: "P0",
  },
  {
    key: "devops_ci_cloud",
    label: t("DevOps & Cloud Supply Chain"),
    description: t("Jenkins, GitLab, Harbor, Vault, K8s, S3/OSS Buckets"),
    tier: "P1",
  },
  {
    key: "api_graphql",
    label: t("API & Microservices"),
    description: t("Swagger, OpenAPI, GraphQL, Actuator, gRPC Endpoints"),
    tier: "P1",
  },
  {
    key: "iot_mobile",
    label: t("Mobile, App & IoT"),
    description: t("Android/iOS Apps, Mini-programs, MQTT, RTSP, Modbus"),
    tier: "P1",
  },
  {
    key: "general_web",
    label: t("Web Apps & Portals"),
    description: t("Standard web applications, portals, CMS & business sites"),
    tier: "P2",
  },
  {
    key: "edge_static",
    label: t("Network & Edge Infra"),
    description: t("Root domains, subdomains, IPs, CDN/WAF & static edges"),
    tier: "P3",
  },
];

const BY_KEY = new Map(SURFACE_CATEGORIES.map((c) => [c.key, c]));

export function surfaceCategoryMeta(key?: string): SurfaceCategoryDef {
  return BY_KEY.get(key ?? "general_web") ?? SURFACE_CATEGORIES[7];
}

export function priorityTierForScore(tier?: string, score?: number): "P0" | "P1" | "P2" | "P3" {
  if (tier === "P0" || tier === "P1" || tier === "P2" || tier === "P3") return tier;
  const s = score ?? 0;
  if (s >= 85) return "P0";
  if (s >= 70) return "P1";
  if (s >= 45) return "P2";
  return "P3";
}

export function priorityTierClass(tier: "P0" | "P1" | "P2" | "P3"): string {
  switch (tier) {
    case "P0":
      return "border-rose-500/40 bg-rose-500/12 text-rose-600 dark:text-rose-300";
    case "P1":
      return "border-orange-500/40 bg-orange-500/12 text-orange-600 dark:text-orange-300";
    case "P2":
      return "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300";
    default:
      return "border-border bg-muted text-muted-foreground";
  }
}

export function triageStatusLabel(st?: string): string {
  switch (st) {
    case "processing":
      return t("In progress");
    case "done":
      return t("Done");
    case "ignored":
      return t("Ignored");
    default:
      return t("Unprocessed");
  }
}
