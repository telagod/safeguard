import { t } from "@/i18n";

export type NotifyFieldKind = "text" | "password" | "number" | "select" | "textarea" | "switch" | "kv" | "list";

export interface NotifyFieldDef {
  key: string;
  label: string;
  kind: NotifyFieldKind;
  placeholder?: string;
  help?: string;
  options?: { value: string; label: string }[];
}

export const NOTIFY_EVENT_OPTIONS: { value: string; label: string }[] = [
  { value: "run_done", label: t("Run completed / ended") },
  { value: "loot_verified", label: t("Loot verified") },
  { value: "run_error", label: t("Run error") },
  { value: "run_started", label: t("Run started") },
];

export const NOTIFY_VERDICT_OPTIONS: { value: string; label: string }[] = [
  { value: "__any__", label: t("Any verdict") },
  { value: "verified", label: t("Verified only") },
  { value: "unverified", label: t("Unverified and above") },
];

export const CHANNEL_FIELDS: Record<string, NotifyFieldDef[]> = {
  dingtalk: [
    {
      key: "webhook",
      label: "Webhook URL",
      kind: "text",
      placeholder: "https://oapi.dingtalk.com/robot/send?access_token=...",
    },
    {
      key: "secret",
      label: t("Signing secret"),
      kind: "password",
      help: t("Fill in when the robot uses Sign security; otherwise leave empty."),
    },
  ],
  feishu: [
    {
      key: "webhook",
      label: "Webhook URL",
      kind: "text",
      placeholder: "https://open.feishu.cn/open-apis/bot/v2/hook/...",
    },
    {
      key: "secret",
      label: t("Signature verification secret"),
      kind: "password",
      help: t("Fill in when signature verification is enabled on the bot."),
    },
  ],
  wecom: [
    {
      key: "webhook",
      label: "Webhook URL",
      kind: "text",
      placeholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...",
    },
  ],
  webhook: [
    {
      key: "url",
      label: t("Destination URL"),
      kind: "text",
      placeholder: "https://hooks.example.com/safeguard",
    },
    {
      key: "method",
      label: t("HTTP method"),
      kind: "select",
      options: [
        { value: "POST", label: t("POST (with body)") },
        { value: "PUT", label: t("PUT (with body)") },
        { value: "PATCH", label: t("PATCH (with body)") },
        { value: "GET", label: t("GET (no body)") },
      ],
    },
    {
      key: "headers",
      label: t("Custom headers"),
      kind: "kv",
      placeholder: "Authorization=Bearer token",
      help: t("One KEY=VALUE per line, e.g. Authorization=Bearer xxx"),
    },
    {
      key: "body_template",
      label: t("Body template"),
      kind: "textarea",
      placeholder: '{"title": {{json .Title}}}',
      help: t("Leave empty to use the built-in default JSON payload template."),
    },
  ],
  telegram: [
    { key: "bot_token", label: "Bot Token", kind: "password", placeholder: "123456:ABC-DEF..." },
    { key: "chat_id", label: "Chat ID", kind: "text", placeholder: "-1001234567890" },
    {
      key: "base_url",
      label: "API URL",
      kind: "text",
      placeholder: "https://api.telegram.org",
      help: t("Leave empty for the official Telegram API endpoint."),
    },
  ],
  email: [
    { key: "host", label: t("SMTP server"), kind: "text", placeholder: "smtp.example.com" },
    {
      key: "port",
      label: t("Port"),
      kind: "number",
      placeholder: "587",
      help: t("587 uses STARTTLS; for 465 turn 'Implicit TLS' on"),
    },
    { key: "username", label: t("Account"), kind: "text", placeholder: "alerts@example.com" },
    { key: "password", label: t("Password / auth code"), kind: "password" },
    { key: "from", label: t("From"), kind: "text", placeholder: "safeguard@example.com" },
    { key: "to", label: t("Recipients"), kind: "list", placeholder: "ops@example.com, sec@example.com" },
    {
      key: "tls",
      label: t("Implicit TLS"),
      kind: "switch",
      help: t("On for port 465; keep off for 587 (STARTTLS is automatic)"),
    },
  ],
  slack: [
    {
      key: "webhook",
      label: "Webhook URL",
      kind: "text",
      placeholder: "https://hooks.slack.com/services/...",
      help: t("Incoming Webhook URL created in your Slack app."),
    },
  ],
};

export function isMaskedSecret(value: unknown): value is string {
  return typeof value === "string" && value.startsWith("__masked__:");
}

export function maskedSecretHint(value: string): string {
  return value.slice("__masked__:".length);
}
