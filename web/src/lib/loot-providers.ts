import { t } from "@/i18n";
import { vulnClassLabel } from "@/lib/finding-taxonomy-meta";

export interface LootProviderDef {
  key: string;
  label: string;
  badgeClass: string;
  order: number;
}

const PROVIDER_DEFS = new Map<string, Omit<LootProviderDef, "key">>([
  // ── AI & LLM Keys ──
  [
    "aistudio",
    {
      label: "Google AI Studio",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 1,
    },
  ],
  [
    "vertex_ai",
    {
      label: "Google Vertex AI",
      badgeClass: "border-indigo-500/35 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300",
      order: 2,
    },
  ],
  [
    "claude",
    {
      label: "Anthropic Claude",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 3,
    },
  ],
  [
    "openai",
    {
      label: "OpenAI",
      badgeClass: "border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300",
      order: 4,
    },
  ],
  [
    "azure_openai",
    {
      label: "Azure OpenAI",
      badgeClass: "border-cyan-500/35 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300",
      order: 5,
    },
  ],
  [
    "aws_bedrock",
    {
      label: "AWS Bedrock",
      badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
      order: 6,
    },
  ],
  [
    "openrouter",
    {
      label: "OpenRouter",
      badgeClass: "border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300",
      order: 7,
    },
  ],
  [
    "deepseek",
    {
      label: "DeepSeek",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 8,
    },
  ],
  [
    "groq",
    {
      label: "Groq",
      badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
      order: 9,
    },
  ],
  [
    "xai",
    {
      label: "xAI (Grok)",
      badgeClass: "border-zinc-500/35 bg-zinc-500/10 text-zinc-700 dark:text-zinc-300",
      order: 10,
    },
  ],
  [
    "huggingface",
    {
      label: "HuggingFace",
      badgeClass: "border-yellow-500/35 bg-yellow-500/10 text-yellow-700 dark:text-yellow-300",
      order: 11,
    },
  ],
  [
    "dashscope",
    {
      label: "Alibaba DashScope",
      badgeClass: "border-purple-500/35 bg-purple-500/10 text-purple-600 dark:text-purple-300",
      order: 12,
    },
  ],
  [
    "mistral",
    {
      label: "Mistral",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 13,
    },
  ],
  [
    "cohere",
    {
      label: "Cohere",
      badgeClass: "border-teal-500/35 bg-teal-500/10 text-teal-600 dark:text-teal-300",
      order: 14,
    },
  ],
  [
    "together",
    {
      label: "Together AI",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 15,
    },
  ],
  [
    "perplexity",
    {
      label: "Perplexity",
      badgeClass: "border-cyan-500/35 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300",
      order: 16,
    },
  ],
  [
    "other_llm",
    {
      label: t("Other LLM"),
      badgeClass: "border-border bg-muted/60 text-muted-foreground",
      order: 99,
    },
  ],

  [
    "fireworks",
    {
      label: "Fireworks AI",
      badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
      order: 17,
    },
  ],
  [
    "deepinfra",
    {
      label: "DeepInfra",
      badgeClass: "border-cyan-500/35 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300",
      order: 17,
    },
  ],
  [
    "cerebras",
    {
      label: "Cerebras",
      badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
      order: 17,
    },
  ],
  [
    "sambanova",
    {
      label: "SambaNova",
      badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
      order: 17,
    },
  ],
  [
    "moonshot",
    {
      label: "Moonshot / Kimi",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 18,
    },
  ],
  [
    "zhipu",
    {
      label: "Zhipu AI",
      badgeClass: "border-indigo-500/35 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300",
      order: 18,
    },
  ],
  [
    "siliconflow",
    {
      label: "SiliconFlow",
      badgeClass: "border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300",
      order: 18,
    },
  ],
  [
    "volcengine",
    {
      label: "Volcengine Ark",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 18,
    },
  ],
  [
    "qianfan",
    {
      label: "Baidu Qianfan",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 18,
    },
  ],
  [
    "minimax",
    {
      label: "MiniMax",
      badgeClass: "border-purple-500/35 bg-purple-500/10 text-purple-600 dark:text-purple-300",
      order: 18,
    },
  ],
  [
    "nvidia",
    {
      label: "NVIDIA NIM",
      badgeClass: "border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300",
      order: 18,
    },
  ],
  [
    "replicate",
    {
      label: "Replicate",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 18,
    },
  ],
  [
    "tavily",
    {
      label: "Tavily",
      badgeClass: "border-teal-500/35 bg-teal-500/10 text-teal-600 dark:text-teal-300",
      order: 18,
    },
  ],
  [
    "pinecone",
    {
      label: "Pinecone",
      badgeClass: "border-lime-500/35 bg-lime-500/10 text-lime-600 dark:text-lime-300",
      order: 18,
    },
  ],

  // ── AI Gateways & Apps ──
  [
    "ollama",
    {
      label: "Ollama",
      badgeClass: "border-fuchsia-500/35 bg-fuchsia-500/10 text-fuchsia-600 dark:text-fuchsia-300",
      order: 20,
    },
  ],
  [
    "vllm",
    {
      label: "vLLM",
      badgeClass: "border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300",
      order: 21,
    },
  ],
  [
    "litellm",
    {
      label: "LiteLLM",
      badgeClass: "border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300",
      order: 22,
    },
  ],
  [
    "one_api",
    {
      label: "One-API / New-API",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 23,
    },
  ],
  [
    "dify",
    {
      label: "Dify",
      badgeClass: "border-indigo-500/35 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300",
      order: 24,
    },
  ],
  [
    "open_webui",
    {
      label: "Open WebUI",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 25,
    },
  ],
  [
    "vertex_proxy",
    {
      label: "Vertex Proxy",
      badgeClass: "border-indigo-500/35 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300",
      order: 26,
    },
  ],
  [
    "comfyui",
    {
      label: "ComfyUI",
      badgeClass: "border-pink-500/35 bg-pink-500/10 text-pink-600 dark:text-pink-300",
      order: 27,
    },
  ],
  [
    "gradio",
    {
      label: "Gradio",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 28,
    },
  ],
  [
    "new_api",
    {
      label: "New-API",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 23,
    },
  ],
  [
    "localai",
    {
      label: "LocalAI",
      badgeClass: "border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300",
      order: 29,
    },
  ],
  [
    "fastgpt",
    {
      label: "FastGPT",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 29,
    },
  ],
  [
    "langflow",
    {
      label: "Langflow",
      badgeClass: "border-indigo-500/35 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300",
      order: 29,
    },
  ],
  [
    "flowise",
    {
      label: "Flowise",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 29,
    },
  ],
  [
    "n8n",
    {
      label: "n8n",
      badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
      order: 29,
    },
  ],
  [
    "coze",
    {
      label: "Coze",
      badgeClass: "border-cyan-500/35 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300",
      order: 29,
    },
  ],
  [
    "lobechat",
    {
      label: "LobeChat",
      badgeClass: "border-teal-500/35 bg-teal-500/10 text-teal-600 dark:text-teal-300",
      order: 29,
    },
  ],
  [
    "librechat",
    {
      label: "LibreChat",
      badgeClass: "border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300",
      order: 29,
    },
  ],
  [
    "anythingllm",
    {
      label: "AnythingLLM",
      badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
      order: 29,
    },
  ],
  [
    "agentgoat",
    {
      label: "AgentGoat",
      badgeClass: "border-fuchsia-500/35 bg-fuchsia-500/10 text-fuchsia-600 dark:text-fuchsia-300",
      order: 29,
    },
  ],
  [
    "chatnio",
    {
      label: "ChatNio",
      badgeClass: "border-purple-500/35 bg-purple-500/10 text-purple-600 dark:text-purple-300",
      order: 29,
    },
  ],
  [
    "ai_gateway",
    {
      label: t("AI Gateway"),
      badgeClass: "border-border bg-muted/60 text-muted-foreground",
      order: 99,
    },
  ],

  // ── Cloud & VCS IAM ──
  [
    "aws_iam",
    {
      label: "AWS IAM",
      badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
      order: 30,
    },
  ],
  [
    "gcp_iam",
    {
      label: "GCP IAM",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 31,
    },
  ],
  [
    "azure_cloud",
    {
      label: "Azure Cloud",
      badgeClass: "border-cyan-500/35 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300",
      order: 32,
    },
  ],
  [
    "google_oauth",
    {
      label: "Google OAuth",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 33,
    },
  ],
  [
    "cloudflare",
    {
      label: "Cloudflare",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 33,
    },
  ],
  [
    "digitalocean",
    {
      label: "DigitalOcean",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 33,
    },
  ],
  [
    "alibaba_cloud",
    {
      label: "Alibaba Cloud",
      badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
      order: 33,
    },
  ],
  [
    "sendgrid",
    {
      label: "SendGrid",
      badgeClass: "border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300",
      order: 33,
    },
  ],
  [
    "datadog",
    {
      label: "Datadog",
      badgeClass: "border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300",
      order: 33,
    },
  ],
  [
    "sentry",
    {
      label: "Sentry",
      badgeClass: "border-fuchsia-500/35 bg-fuchsia-500/10 text-fuchsia-600 dark:text-fuchsia-300",
      order: 33,
    },
  ],
  [
    "npm",
    {
      label: "npm",
      badgeClass: "border-red-500/35 bg-red-500/10 text-red-600 dark:text-red-300",
      order: 33,
    },
  ],
  [
    "pypi",
    {
      label: "PyPI",
      badgeClass: "border-yellow-500/35 bg-yellow-500/10 text-yellow-700 dark:text-yellow-300",
      order: 33,
    },
  ],
  [
    "grafana",
    {
      label: "Grafana",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 33,
    },
  ],
  [
    "github",
    {
      label: "GitHub",
      badgeClass: "border-zinc-500/35 bg-zinc-500/10 text-zinc-700 dark:text-zinc-300",
      order: 34,
    },
  ],
  [
    "gitlab",
    {
      label: "GitLab",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 35,
    },
  ],
  [
    "stripe",
    {
      label: "Stripe",
      badgeClass: "border-indigo-500/35 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300",
      order: 36,
    },
  ],
  [
    "slack",
    {
      label: "Slack",
      badgeClass: "border-fuchsia-500/35 bg-fuchsia-500/10 text-fuchsia-600 dark:text-fuchsia-300",
      order: 37,
    },
  ],
  [
    "twilio",
    {
      label: "Twilio",
      badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
      order: 38,
    },
  ],
  [
    "firebase",
    {
      label: "Firebase",
      badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
      order: 39,
    },
  ],
  [
    "cloud_other",
    {
      label: t("Cloud / IAM"),
      badgeClass: "border-border bg-muted/60 text-muted-foreground",
      order: 99,
    },
  ],

  // ── Data & Infra ──
  [
    "redis",
    {
      label: "Redis",
      badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
      order: 40,
    },
  ],
  [
    "elasticsearch",
    {
      label: "Elasticsearch",
      badgeClass: "border-teal-500/35 bg-teal-500/10 text-teal-600 dark:text-teal-300",
      order: 41,
    },
  ],
  [
    "mongodb",
    {
      label: "MongoDB",
      badgeClass: "border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300",
      order: 42,
    },
  ],
  [
    "postgresql",
    {
      label: "PostgreSQL",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 43,
    },
  ],
  [
    "mysql",
    {
      label: "MySQL",
      badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
      order: 44,
    },
  ],
  [
    "firestore",
    {
      label: "Firestore",
      badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
      order: 45,
    },
  ],
  [
    "minio_s3",
    {
      label: "MinIO / S3 Bucket",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 46,
    },
  ],
  [
    "k8s_docker",
    {
      label: "K8s / Docker",
      badgeClass: "border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-300",
      order: 47,
    },
  ],
  [
    "grafana_prom",
    {
      label: "Grafana / Prometheus",
      badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
      order: 48,
    },
  ],
  [
    "infra_other",
    {
      label: t("Data / Infra"),
      badgeClass: "border-border bg-muted/60 text-muted-foreground",
      order: 99,
    },
  ],
]);

export function lootProviderMeta(provider: string | null | undefined, category?: string): LootProviderDef {
  const norm = (provider ?? "").trim().toLowerCase();
  const hit = PROVIDER_DEFS.get(norm);
  if (hit) {
    return { key: norm, ...hit };
  }
  const fallbackLabel =
    category && !["ai_llm_keys", "ai_llm_endpoints", "cloud_iam_vcs", "data_infra_unauth"].includes(category)
      ? vulnClassLabel(norm)
      : norm || t("Other");
  return {
    key: norm,
    label: fallbackLabel,
    badgeClass: "border-border bg-muted/60 text-muted-foreground",
    order: 90,
  };
}
