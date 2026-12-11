export type OutputLanguageCode = "en" | "zh-CN" | "zh-TW" | "ja" | "ko" | "tr" | "fr" | "pt-BR" | "vi";

export type ReportLanguageSetting = "follow" | OutputLanguageCode;

export const OUTPUT_LANGUAGE_OPTIONS: { code: OutputLanguageCode; label: string }[] = [
  { code: "zh-CN", label: "简体中文 (zh-CN)" },
  { code: "en", label: "English (en)" },
  { code: "zh-TW", label: "繁體中文 (zh-TW)" },
  { code: "ja", label: "日本語 (ja)" },
  { code: "ko", label: "한국어 (ko)" },
  { code: "tr", label: "Türkçe (tr)" },
  { code: "fr", label: "Français (fr)" },
  { code: "pt-BR", label: "Português (pt-BR)" },
  { code: "vi", label: "Tiếng Việt (vi)" },
];

const VALID_CODES = new Set<OutputLanguageCode>(OUTPUT_LANGUAGE_OPTIONS.map((o) => o.code));

export function isOutputLanguageCode(v: unknown): v is OutputLanguageCode {
  return typeof v === "string" && VALID_CODES.has(v as OutputLanguageCode);
}

export function normalizeOutputLanguage(v: unknown): OutputLanguageCode {
  return isOutputLanguageCode(v) ? v : "en";
}

export function normalizeReportLanguage(v: unknown): ReportLanguageSetting {
  if (v === "follow") return "follow";
  return isOutputLanguageCode(v) ? v : "follow";
}
