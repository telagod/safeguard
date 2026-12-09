const HTML_MARKER_RE =
  /^\s*(<!doctype\s+html|<html\b|<head\b|<body\b|<div\b|<section\b|<script\b)|<\/(html|body|script|div|span|p|title|style)\s*>|\bcf-error|\berrorcode_5\d{2}\b/i;

const CF_524_RE = /\berrorcode_524\b|\berror\s*524\b|524:\s*a timeout occurred|\ba timeout occurred\b/i;
const CF_502_RE = /\berrorcode_502\b|\berror\s*502\b|502:\s*bad gateway|\bbad gateway\b/i;
const CF_504_RE = /\berrorcode_504\b|\berror\s*504\b|504:\s*gateway time-?out\b|\bgateway time-?out\b/i;

function truncateText(text: string, maxChars: number): string {
  const clean = text.replace(/\s+/g, " ").trim();
  if (!clean) return "";
  if (clean.length <= maxChars) return clean;
  return `${clean.slice(0, Math.max(1, maxChars - 1)).trimEnd()}…`;
}

export function looksLikeHtml(raw: string): boolean {
  if (!raw) return false;
  if (HTML_MARKER_RE.test(raw)) return true;
  return /<([a-z][a-z0-9-]*)\b[^>]*>[\s\S]*<\/\1\s*>/i.test(raw);
}

function stripHtmlToSummary(raw: string, maxChars: number): string {
  const titleMatch = raw.match(/<title[^>]*>([\s\S]*?)<\/title>/i);
  const titleRaw = titleMatch?.[1]?.replace(/\s+/g, " ").trim() ?? "";

  if (CF_524_RE.test(raw) || /\b524:\s*a timeout occurred\b/i.test(titleRaw)) {
    return "请求超时（Cloudflare 524：源站响应超过网关 100 秒上限），后台可能仍在处理，请稍后刷新查看";
  }
  if (CF_504_RE.test(raw) || /\b504:\s*gateway time-?out\b/i.test(titleRaw)) {
    return "网关超时（HTTP 504），后台可能仍在处理，请稍后刷新查看";
  }
  if (CF_502_RE.test(raw) || /\b502:\s*bad gateway\b/i.test(titleRaw)) {
    return "网关错误（HTTP 502：后端服务可能正在重启或暂时不可达），请稍后重试";
  }

  const cleanedTitle = titleRaw
    .replace(/\s*\|\s*Cloudflare.*$/i, "")
    .replace(/\s*-\s*Cloudflare.*$/i, "")
    .trim();

  const stripped = raw
    .replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, " ")
    .replace(/<style\b[^>]*>[\s\S]*?<\/style>/gi, " ")
    .replace(/<!--[\s\S]*?-->/g, " ")
    .replace(/<[^>]+>/g, " ")
    .replace(/&nbsp;/gi, " ")
    .replace(/&amp;/gi, "&")
    .replace(/&lt;/gi, "<")
    .replace(/&gt;/gi, ">")
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/\s+/g, " ")
    .trim();

  const candidate =
    cleanedTitle && cleanedTitle.length >= 4 && !/^just a moment/i.test(cleanedTitle)
      ? cleanedTitle
      : stripped;

  return truncateText(candidate, maxChars);
}

export function sanitizeToastMessage(message: string, maxChars = 240): string {
  const raw = (message ?? "").trim();
  if (!raw) return "";
  if (looksLikeHtml(raw)) {
    const summary = stripHtmlToSummary(raw, maxChars);
    return summary || "请求返回了异常网页响应，请稍后重试";
  }
  return truncateText(raw, maxChars);
}

export function formatHttpErrorMessage(
  status: number,
  bodyText: string,
  parsed?: Record<string, unknown> | null,
  contentType?: string | null
): string {
  if (parsed && typeof parsed.error === "string" && parsed.error.trim()) {
    return sanitizeToastMessage(parsed.error);
  }

  const isHtml =
    Boolean(contentType && contentType.toLowerCase().includes("text/html")) ||
    looksLikeHtml(bodyText);

  if (status === 524) {
    return "请求超时（HTTP 524：源站响应超过网关 100 秒上限），后台可能仍在处理，请稍后刷新查看";
  }
  if (status === 504) {
    return "网关超时（HTTP 504），后台可能仍在处理，请稍后刷新查看";
  }
  if (status === 502) {
    return "网关错误（HTTP 502：后端服务可能正在重启或暂时不可达），请稍后重试";
  }
  if (status === 503) {
    return "服务暂不可用（HTTP 503），请稍后重试";
  }
  if (status >= 520 && status <= 526) {
    return `网关连接源站异常（HTTP ${status}），请稍后重试`;
  }
  if (status === 413) {
    return "请求体过大（HTTP 413），请减小上传或提交内容";
  }
  if (status === 429) {
    return "请求过于频繁（HTTP 429），请稍后再试";
  }

  if (isHtml) {
    const sanitized = stripHtmlToSummary(bodyText, 240);
    return sanitized || `HTTP ${status} 请求失败`;
  }

  const sanitized = sanitizeToastMessage(bodyText);
  return sanitized || `HTTP ${status}`;
}
