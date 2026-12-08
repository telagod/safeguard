export type SettingsSectionId =
  | "models"
  | "general"
  | "security"
  | "guard"
  | "mcp"
  | "notify"
  | "intel"
  | "ops"
  | "ext";

export interface InterceptRule {
  id: number;
  name: string;
  match_target: string;
  match_type: string;
  pattern: string;
  action: string;
  priority: number;
  enabled: boolean;
  message: string;
}

export interface InterceptApproval {
  id: number;
  task_id: number | null;
  agent_name: string;
  tool_name: string;
  tool_input: unknown;
  reason: string;
  created_at: number;
}

export interface BlacklistRule {
  id: number;
  name: string;
  kind: string;
  pattern: string;
  enabled: boolean;
  reason: string;
}

export interface NotifyChannelItem {
  id: number;
  name: string;
  kind: string;
  enabled: boolean;
  mode: string;
  min_severity: string;
  config_json: string;
}

export const NOTIFY_CONFIG_TEMPLATES: Record<string, string> = {
  webhook: '{"webhook_url":"https://..."}',
  feishu: '{"webhook_url":"https://open.feishu.cn/open-apis/bot/v2/hook/..."}',
  dingtalk: '{"webhook_url":"https://oapi.dingtalk.com/robot/send?access_token=..."}',
  wecom: '{"webhook_url":"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..."}',
  telegram: '{"bot_token":"","chat_id":""}',
  email: '{"smtp_host":"","smtp_port":465,"username":"","password":"","to":""}',
};

export interface ScheduledJob {
  id: number;
  name: string;
  title: string;
  goal: string;
  interval_minutes: number;
  enabled: boolean;
  next_run_at: number | null;
}

export interface ServerLogLine {
  ts?: number;
  level: string;
  target: string;
  message: string;
}

export interface MetricsData {
  uptime_secs: number;
  rss_bytes: number | null;
  sandbox?: {
    mode: string;
    active_commands: number;
    active_shells: number;
    total_reaped: number;
    total_escaped_killed: number;
  };
}

export interface ProxyTestResult {
  ok: boolean;
  status_code?: number;
  latency_ms: number;
  error?: string;
}

export interface ConfirmActionRequest {
  title: string;
  description: string;
  run: () => Promise<void>;
}
