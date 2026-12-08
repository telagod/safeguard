import { LlmProfile } from "../../../types";

export type Modality = "text" | "image";
export type ReasoningLevel =
  | "off"
  | "minimal"
  | "low"
  | "medium"
  | "high"
  | "xhigh"
  | "max";

export interface ReasoningRow {
  level: ReasoningLevel;
  wire: string;
}

export interface ModelEditorDraft {
  id?: number;
  name: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url: string;
  api_key: string;
  api_key_hint: string;
  model: string;
  context_window_k: number;
  max_tokens: number;
  input_modalities: Modality[];
  reasoning_enabled: boolean;
  reasoning_effort: string;
  reasoning_rows: ReasoningRow[];
  proxy: string;
  is_default: boolean;
  streaming: boolean;
}

export interface ProviderPreset {
  key: string;
  label: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url: string;
  suggested_model: string;
  context_window_k: number;
  max_tokens: number;
  input_modalities: Modality[];
  reasoning_enabled: boolean;
  reasoning_effort: string;
}

export const ALL_REASONING_LEVELS: ReasoningLevel[] = [
  "off",
  "minimal",
  "low",
  "medium",
  "high",
  "xhigh",
  "max",
];

export const INITIAL_REASONING_ROWS: ReasoningRow[] = [
  { level: "off", wire: "" },
  { level: "low", wire: "low" },
  { level: "medium", wire: "medium" },
  { level: "high", wire: "high" },
];

export const PROVIDER_PRESETS: ProviderPreset[] = [
  {
    key: "openai",
    label: "OpenAI",
    format: "openai",
    base_url: "https://api.openai.com/v1",
    suggested_model: "gpt-4o",
    context_window_k: 128,
    max_tokens: 4096,
    input_modalities: ["text", "image"],
    reasoning_enabled: false,
    reasoning_effort: "",
  },
  {
    key: "anthropic",
    label: "Claude",
    format: "anthropic",
    base_url: "https://api.anthropic.com",
    suggested_model: "claude-sonnet-4-20250514",
    context_window_k: 200,
    max_tokens: 8192,
    input_modalities: ["text", "image"],
    reasoning_enabled: true,
    reasoning_effort: "medium",
  },
  {
    key: "deepseek",
    label: "DeepSeek",
    format: "openai",
    base_url: "https://api.deepseek.com/v1",
    suggested_model: "deepseek-chat",
    context_window_k: 128,
    max_tokens: 8192,
    input_modalities: ["text"],
    reasoning_enabled: true,
    reasoning_effort: "high",
  },
  {
    key: "gemini",
    label: "Gemini",
    format: "openai",
    base_url: "https://generativelanguage.googleapis.com/v1beta/openai",
    suggested_model: "gemini-2.5-pro",
    context_window_k: 1000,
    max_tokens: 8192,
    input_modalities: ["text", "image"],
    reasoning_enabled: true,
    reasoning_effort: "medium",
  },
  {
    key: "qwen",
    label: "阿里百炼 Qwen",
    format: "openai",
    base_url: "https://dashscope.aliyuncs.com/compatible-mode/v1",
    suggested_model: "qwen-max-latest",
    context_window_k: 128,
    max_tokens: 8192,
    input_modalities: ["text"],
    reasoning_enabled: false,
    reasoning_effort: "",
  },
  {
    key: "ollama",
    label: "Ollama 本地",
    format: "openai",
    base_url: "http://127.0.0.1:11434/v1",
    suggested_model: "qwen2.5-coder:32b",
    context_window_k: 32,
    max_tokens: 4096,
    input_modalities: ["text"],
    reasoning_enabled: false,
    reasoning_effort: "",
  },
];

export const PROTOCOL_LABELS: Record<string, string> = {
  openai: "OpenAI Chat",
  anthropic: "Anthropic Messages",
  "openai-responses": "OpenAI Responses",
};

export function parseModalities(raw?: string): Modality[] {
  if (!raw) return ["text"];
  try {
    const arr = JSON.parse(raw);
    if (!Array.isArray(arr)) return ["text"];
    const out: Modality[] = [];
    for (const v of arr) {
      const s = String(v).trim().toLowerCase();
      if ((s === "text" || s === "image") && !out.includes(s)) out.push(s);
    }
    return out.length > 0 ? out : ["text"];
  } catch {
    return ["text"];
  }
}

export function parseEfforts(raw?: string): ReasoningRow[] | null {
  if (!raw || !raw.trim()) return null;
  try {
    const obj = JSON.parse(raw);
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) return null;
    const rows: ReasoningRow[] = [];
    for (const [k, v] of Object.entries(obj)) {
      const lk = k.trim().toLowerCase() as ReasoningLevel;
      if (!ALL_REASONING_LEVELS.includes(lk)) continue;
      rows.push({
        level: lk,
        wire: lk === "off" ? (typeof v === "string" ? v : "") : String(v ?? ""),
      });
    }
    return rows.length > 0 ? rows : null;
  } catch {
    return null;
  }
}

export function serializeEfforts(rows: ReasoningRow[]): string {
  const out: Record<string, string | null> = {};
  for (const r of rows) {
    out[r.level] =
      r.level === "off"
        ? r.wire.trim()
          ? r.wire.trim()
          : null
        : r.wire.trim();
  }
  return JSON.stringify(out);
}

export function profileToDraft(p: LlmProfile): ModelEditorDraft {
  const efforts = parseEfforts(p.reasoning_efforts_json);
  const legacyEff = (p.reasoning_effort || "").trim().toLowerCase();
  const hasEffort =
    efforts !== null || (legacyEff !== "" && legacyEff !== "off");
  const rows =
    efforts ??
    (hasEffort ? INITIAL_REASONING_ROWS.map((r) => ({ ...r })) : []);
  return {
    id: p.id,
    name: p.name,
    format: p.format,
    base_url: p.base_url,
    api_key: "",
    api_key_hint: p.api_key_hint || "",
    model: p.model,
    context_window_k: p.context_window_k || 128,
    max_tokens: p.max_tokens ?? 0,
    input_modalities: parseModalities(p.input_modalities_json),
    reasoning_enabled: hasEffort,
    reasoning_effort: legacyEff || (hasEffort ? "medium" : ""),
    reasoning_rows: rows,
    proxy: p.proxy || "",
    is_default: Boolean(p.is_default),
    streaming: Boolean(p.streaming),
  };
}

export function emptyDraft(isDefault: boolean): ModelEditorDraft {
  return {
    id: undefined,
    name: "",
    format: "openai",
    base_url: "https://api.openai.com/v1",
    api_key: "",
    api_key_hint: "",
    model: "",
    context_window_k: 128,
    max_tokens: 4096,
    input_modalities: ["text"],
    reasoning_enabled: false,
    reasoning_effort: "",
    reasoning_rows: [],
    proxy: "",
    is_default: isDefault,
    streaming: true,
  };
}

export function baseUrlPlaceholder(
  fmt: "openai" | "anthropic" | "openai-responses"
): string {
  if (fmt === "anthropic") return "https://api.anthropic.com";
  return "https://api.openai.com/v1";
}

export function resolveEndpointPreview(
  format: "openai" | "anthropic" | "openai-responses",
  baseUrl: string
): string {
  let b = baseUrl.trim().replace(/\/+$/, "");
  if (format === "anthropic") {
    if (!b) return "https://api.anthropic.com/v1/messages";
    if (b.endsWith("/v1/messages"))
      b = b.slice(0, -"/v1/messages".length).replace(/\/+$/, "");
    else if (b.endsWith("/messages"))
      b = b.slice(0, -"/messages".length).replace(/\/+$/, "");
    return b.endsWith("/v1") ? `${b}/messages` : `${b}/v1/messages`;
  }
  if (format === "openai-responses") {
    if (!b) return "https://api.openai.com/v1/responses";
    if (b.endsWith("/responses"))
      b = b.slice(0, -"/responses".length).replace(/\/+$/, "");
    return `${b}/responses`;
  }
  if (!b) return "https://api.openai.com/v1/chat/completions";
  if (b.endsWith("/chat/completions")) {
    b = b.slice(0, -"/chat/completions".length).replace(/\/+$/, "");
  }
  return `${b}/chat/completions`;
}
