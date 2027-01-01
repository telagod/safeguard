// API client for safeguard-next. Every call goes through apiFetch (Bearer token,
// 401 → /login). Platform LLM channel secrets are never sent back (profiles return
// has_key/key_hint and settings return *_set/*_hint); target credentials discovered
// during runs are returned in full plaintext by /api/credentials.

import { t } from "@/i18n";
import { ApiError, apiFetch, errorMessage, isCurrentSession, publicFetch } from "@/lib/api-fetch";
import { auth, clearSession } from "@/lib/auth";
import type {
  ActivityResponse,
  AgentItem,
  AgentItemEvent,
  AgentMemory,
  AgentsSettings,
  AssetItem,
  AttachmentRef,
  AuditEntry,
  AuthMe,
  AuthStatus,
  AutoscaleSettings,
  BotInfo,
  BotMail,
  BotTemplate,
  BriefCardData,
  ChatInfo,
  ChatMessage,
  CreateBotInput,
  CreateCredentialInput,
  CreateRunInput,
  CreateRunResult,
  CredentialItem,
  CredentialsQuery,
  CredentialsResponse,
  DefaultsSettings,
  EgressRule,
  EgressSettings,
  FindingsPolicy,
  GroupChatView,
  HealthResponse,
  HttpRecord,
  IntelSettings,
  IntelTestResult,
  LLMListModelsResult,
  LLMPoolSettings,
  LLMPoolStatus,
  LLMProfile,
  LLMProfileInput,
  LLMTestRequest,
  LLMTestResult,
  LLMUsage,
  LoginResponse,
  Loot,
  LootBatchPatchBody,
  LootBatchPatchResult,
  LootListResponse,
  LootQueryParams,
  MetricsSnapshot,
  NotifyChannel,
  NotifyChannelInput,
  NotifyDelivery,
  NotifyMetaResponse,
  NotifySettings,
  ProxyCheckResult,
  ProxyEntry,
  ProxyTestResult,
  PublicSettings,
  RetentionSettings,
  RetryPolicy,
  Run,
  RunCard,
  RunDepth,
  RunEgressEvent,
  RunEvent,
  RunFileContent,
  RunFileEntry,
  RunStats,
  SandboxResponse,
  SchedulerInfo,
  SettingsResponse,
  SkillSummary,
  StorageGuardResult,
  StorageStats,
  SupervisorStatus,
  SupervisorWakeup,
  UpdateBotPatch,
  UsageSummary,
  UsageTotals,
} from "@/lib/types";

export { ApiError, ForbiddenError } from "@/lib/api-fetch";

export const API_BASE = "/api";

async function parseJSON<T>(r: Response): Promise<T> {
  if (r.status === 204) return undefined as T;
  const text = await r.text();
  if (!text) return undefined as T;
  return JSON.parse(text) as T;
}

export async function http<T>(path: string, init?: RequestInit): Promise<T> {
  const r = await apiFetch(path, {
    ...init,
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...(init?.headers as Record<string, string> | undefined),
    },
  });
  if (!r.ok) {
    throw new ApiError(await errorMessage(r, `${init?.method ?? "GET"} ${path}: ${r.status}`), r.status);
  }
  return parseJSON<T>(r);
}

const get = <T>(path: string, signal?: AbortSignal) => http<T>(path, { signal });
const post = <T>(path: string, body?: unknown) =>
  http<T>(path, { method: "POST", body: body === undefined ? undefined : JSON.stringify(body) });
const put = <T>(path: string, body: unknown) => http<T>(path, { method: "PUT", body: JSON.stringify(body) });
const patch = <T>(path: string, body: unknown) => http<T>(path, { method: "PATCH", body: JSON.stringify(body) });
const del = <T>(path: string) => http<T>(path, { method: "DELETE" });

function qs(params: Record<string, string | number | boolean | undefined | null>): string {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === "") continue;
    sp.set(k, String(v));
  }
  const s = sp.toString();
  return s ? `?${s}` : "";
}

// sseUrl builds a same-origin URL for the run event stream. The token is sent
// as an Authorization header by SSEStream (fetch-based), never in the URL.
export function sseUrl(runId: string, after = 0): string {
  return `${API_BASE}/runs/${encodeURIComponent(runId)}/stream${after > 0 ? `?after=${after}` : ""}`;
}

export function activityStreamUrl(botId?: string, kind?: string): string {
  const qs = new URLSearchParams();
  if (botId) qs.set("bot_id", botId);
  if (kind) qs.set("kind", kind);
  const q = qs.toString();
  return `${API_BASE}/activity/stream${q ? `?${q}` : ""}`;
}

export function chatStreamUrl(chatId: string): string {
  return `${API_BASE}/chats/${encodeURIComponent(chatId)}/stream`;
}

export function streamToken(): string | null {
  return auth.getToken();
}

export function streamUnauthorized(token: string | null): void {
  if (isCurrentSession(token)) clearSession(token);
}

// --- public auth (no session required) ---

export const authApi = {
  async status(signal?: AbortSignal): Promise<AuthStatus> {
    const r = await publicFetch("/auth/status", { signal });
    if (!r.ok) throw new ApiError(await errorMessage(r, `GET /auth/status: ${r.status}`), r.status);
    return r.json();
  },
  async init(password: string, setupToken: string): Promise<{ ok: boolean }> {
    const r = await publicFetch("/auth/init", {
      method: "POST",
      body: JSON.stringify({ password, setup_token: setupToken }),
    });
    if (!r.ok) throw new ApiError(await errorMessage(r, `POST /auth/init: ${r.status}`), r.status);
    return r.json();
  },
  async login(username: string, password: string): Promise<LoginResponse> {
    const r = await publicFetch("/auth/login", {
      method: "POST",
      body: JSON.stringify({ username, password }),
    });
    if (!r.ok) throw new ApiError(await errorMessage(r, t("Invalid username or password")), r.status);
    return r.json();
  },
};

export const api = {
  health: (signal?: AbortSignal) => publicGet<HealthResponse>("/health", signal),

  // --- auth (session required) ---
  me: (signal?: AbortSignal) => get<AuthMe>("/auth/me", signal),
  logout: () => post<{ ok: boolean }>("/auth/logout"),
  changePassword: (oldPassword: string, newPassword: string) =>
    post<LoginResponse>("/auth/change-password", { old_password: oldPassword, new_password: newPassword }),

  // --- llm profiles / pool / retry ---
  llmProfiles: (signal?: AbortSignal) => get<{ profiles: LLMProfile[]; items: LLMProfile[] }>("/llm/profiles", signal),
  saveLLMProfile: (input: LLMProfileInput) => post<{ id: number; profile: LLMProfile }>("/llm/profiles", input),
  deleteLLMProfile: (id: number) => del<{ ok: boolean }>(`/llm/profiles/${id}`),
  activateLLMProfile: (id: number) => post<{ ok: boolean }>("/llm/profiles/active", { id }),
  testLLM: (req: LLMTestRequest) => post<LLMTestResult>("/llm/test", req),
  listLLMModels: (req: {
    provider: string;
    base_url?: string;
    api_key?: string;
    proxy?: string;
    profile_id?: number;
  }) => post<LLMListModelsResult>("/llm/models", req),
  llmPool: (signal?: AbortSignal) => get<LLMPoolStatus>("/llm/pool", signal),
  resetLLMPool: (id?: number) => post<LLMPoolStatus>("/llm/pool/reset", id ? { id } : {}),
  retryPolicy: (signal?: AbortSignal) => get<RetryPolicy>("/llm/retry-policy", signal),
  saveRetryPolicy: (p: RetryPolicy) => post<RetryPolicy>("/llm/retry-policy", p),

  // --- runs ---
  runs: (signal?: AbortSignal, limit?: number) => get<{ items: RunCard[] }>(`/runs${qs({ limit })}`, signal),
  runStats: (signal?: AbortSignal) => get<RunStats>("/runs/stats", signal),
  createRun: (input: CreateRunInput) => post<CreateRunResult>("/runs", input),
  run: (id: string, signal?: AbortSignal) =>
    get<{
      run: Run;
      user_deny_rules?: EgressRule[];
      brief?: BriefCardData;
      item_number?: number;
      item_title?: string;
      verified: Loot[];
      excluded: Loot[];
    }>(`/runs/${encodeURIComponent(id)}`, signal),
  runDepth: (id: string, signal?: AbortSignal) => get<RunDepth>(`/runs/${encodeURIComponent(id)}/depth`, signal),
  deleteRun: (id: string) => del<{ ok: boolean }>(`/runs/${encodeURIComponent(id)}`),
  stopRun: (id: string) => post<{ ok: boolean }>(`/runs/${encodeURIComponent(id)}/stop`),
  steerRun: (id: string, text: string) => post<{ ok: boolean }>(`/runs/${encodeURIComponent(id)}/steer`, { text }),
  extendRun: (id: string, seconds: number) => post<Run>(`/runs/${encodeURIComponent(id)}/extend`, { seconds }),
  addScope: (id: string, body: { domains?: string[]; cidrs?: string[]; allow_public_egress?: boolean }) =>
    post<Run>(`/runs/${encodeURIComponent(id)}/scope`, body),
  setDenyRules: (id: string, rules: EgressRule[]) => post<Run>(`/runs/${encodeURIComponent(id)}/deny-rules`, { rules }),
  setRunProfiles: (id: string, profile_ids: number[], rotate: boolean) =>
    post<Run>(`/runs/${encodeURIComponent(id)}/profiles`, { profile_ids, rotate }),
  rerun: (id: string, overrides?: { max_rounds?: number; max_duration_sec?: number }) =>
    post<Run>(`/runs/${encodeURIComponent(id)}/rerun`, overrides ?? {}),
  runLoot: (id: string, signal?: AbortSignal) => get<{ items: Loot[] }>(`/runs/${encodeURIComponent(id)}/loot`, signal),
  runReport: (id: string, signal?: AbortSignal) =>
    get<{ report_md: string; open_leads_md: string }>(`/runs/${encodeURIComponent(id)}/report?format=json`, signal),
  runEvents: (id: string, after = 0, signal?: AbortSignal) =>
    get<{ items: RunEvent[] }>(`/runs/${encodeURIComponent(id)}/events${qs({ after })}`, signal),
  runEgress: (id: string, after = 0, limit = 500, signal?: AbortSignal) =>
    get<{ items: RunEgressEvent[] }>(`/runs/${encodeURIComponent(id)}/egress${qs({ after, limit })}`, signal),
  runUsage: (id: string, limit = 200, signal?: AbortSignal) =>
    get<{ totals: UsageTotals; items: LLMUsage[] }>(`/runs/${encodeURIComponent(id)}/usage${qs({ limit })}`, signal),
  runFiles: (id: string, signal?: AbortSignal) =>
    get<{ items: RunFileEntry[]; work_dir_bytes: number; archive_bytes: number }>(
      `/runs/${encodeURIComponent(id)}/files`,
      signal,
    ),
  runFileContent: (id: string, path: string, signal?: AbortSignal) =>
    get<RunFileContent>(`/runs/${encodeURIComponent(id)}/files/content${qs({ path })}`, signal),

  // --- credentials ---
  credentials: (params: CredentialsQuery | AbortSignal = {}, maybeSignal?: AbortSignal) => {
    const query: CredentialsQuery = params instanceof AbortSignal ? {} : params;
    const signal: AbortSignal | undefined = params instanceof AbortSignal ? params : maybeSignal;
    return get<CredentialsResponse>(
      `/credentials${qs({
        status: query.status && query.status !== "all" ? query.status : undefined,
        status_class: query.statusClass && query.statusClass !== "all" ? query.statusClass : undefined,
        group: query.group && query.group !== "all" ? query.group : undefined,
        category: query.category && query.category !== "all" ? query.category : undefined,
        provider: query.provider && query.provider !== "all" ? query.provider : undefined,
        http_status: query.httpStatus && query.httpStatus > 0 ? query.httpStatus : undefined,
        q: query.q || undefined,
        limit: query.limit,
        offset: query.offset,
      })}`,
      signal,
    );
  },
  createCredential: (body: CreateCredentialInput) => post<{ item: CredentialItem }>("/credentials", body),
  probeCredential: (id: number) => post<{ item: CredentialItem }>(`/credentials/${id}/probe`),
  deleteCredential: (id: number) => del<{ ok: boolean }>(`/credentials/${id}`),

  // --- storage ---
  storageStats: (signal?: AbortSignal) => get<StorageStats>("/storage/stats", signal),
  runStorageGuard: (mode: "compress" | "hard") => post<StorageGuardResult>("/storage/guard", { mode }),

  // --- loot ---
  loot: (params: LootQueryParams = {}, signal?: AbortSignal) =>
    get<LootListResponse>(`/loot${qs({ ...params })}`, signal),
  lootDetailPath: (id: number) => `/loot/${id}`,
  getLoot: (id: number, signal?: AbortSignal) => get<Loot>(`/loot/${id}`, signal),
  batchPatchLoot: (body: LootBatchPatchBody) => post<LootBatchPatchResult>("/loot/batch", body),
  lootExportUrl: (params: Omit<LootQueryParams, "limit" | "offset"> = {}) =>
    `${API_BASE}/loot/export${qs({ ...params })}`,
  patchLoot: (
    id: number,
    body: {
      disposition?: string;
      note?: string;
      tags?: string[];
      severity?: string;
      category?: string;
      title?: string;
    },
  ) => patch<Loot>(`/loot/${id}`, body),
  findingsPolicy: (signal?: AbortSignal) =>
    get<{ policy: FindingsPolicy; presets: Record<string, FindingsPolicy> }>("/findings/policy", signal),
  saveFindingsPolicy: (policy: FindingsPolicy) => put<{ policy: FindingsPolicy }>("/findings/policy", policy),
  applyFindingsPreset: (preset: string, reclassifyAll = false) =>
    post<{ policy: FindingsPolicy }>("/findings/policy/preset", { preset, reclassify_all: reclassifyAll }),
  reclassifyFindings: () => post<{ ok: boolean; processed: number }>("/findings/reclassify", {}),

  // --- skills ---
  assets: (
    params: {
      type?: string;
      q?: string;
      triage_category?: string;
      root_domain?: string;
      min_score?: number;
      triage_status?: string;
      limit?: number;
      offset?: number;
    } = {},
    signal?: AbortSignal,
  ) => get<{ items: AssetItem[]; total: number; type_counts?: Record<string, number> }>(`/assets${qs(params)}`, signal),
  assetsExportUrl: (
    params: {
      type?: string;
      q?: string;
      triage_category?: string;
      root_domain?: string;
      min_score?: number;
      triage_status?: string;
    } = {},
  ) => `${API_BASE}/assets${qs({ ...params, format: "csv" })}`,
  createAssets: (assets: Array<Record<string, string | number | undefined>>) =>
    post<{ items: AssetItem[]; count: number }>("/assets", { assets }),
  patchAsset: (id: number, body: { notes?: string; triage_status?: string; tags?: string[] }) =>
    patch<AssetItem>(`/assets/${id}`, body),
  deleteAsset: (id: number) => del<{ ok: boolean }>(`/assets/${id}`),
  traffic: (
    params: { q?: string; host?: string; method?: string; run_id?: string; status?: number; limit?: number } = {},
    signal?: AbortSignal,
  ) => get<{ items: HttpRecord[] }>(`/traffic${qs(params)}`, signal),
  trafficRecord: (id: number, signal?: AbortSignal) => get<HttpRecord>(`/traffic/${id}`, signal),

  skills: (signal?: AbortSignal) => get<{ items: SkillSummary[] }>("/skills", signal),
  createSkill: (body: { name: string; description: string; instructions?: string }) =>
    post<{ ok: boolean; name: string }>("/skills", body),
  updateSkillMeta: (name: string, body: { enabled?: boolean; description?: string }) =>
    patch<{ ok: boolean }>(`/skills/${encodeURIComponent(name)}/meta`, body),
  deleteSkill: (name: string) => del<{ ok: boolean }>(`/skills/${encodeURIComponent(name)}`),
  skillFiles: (name: string, signal?: AbortSignal) =>
    get<{ files: string[] }>(`/skills/${encodeURIComponent(name)}/files`, signal),
  skillFile: (name: string, path: string, signal?: AbortSignal) =>
    get<{ path: string; content: string }>(`/skills/${encodeURIComponent(name)}/file${qs({ path })}`, signal),
  saveSkillFile: (name: string, path: string, content: string) =>
    put<{ ok: boolean }>(`/skills/${encodeURIComponent(name)}/file`, { path, content }),
  createSkillDir: (name: string, path: string) =>
    post<{ ok: boolean }>(`/skills/${encodeURIComponent(name)}/dirs`, { path }),
  deleteSkillPath: (name: string, path: string) =>
    del<{ ok: boolean }>(`/skills/${encodeURIComponent(name)}/file${qs({ path })}`),
  uploadSkillZip: async (file: File, overwrite: boolean) => {
    const form = new FormData();
    form.append("file", file);
    form.append("overwrite", overwrite ? "true" : "false");
    const r = await apiFetch("/skills/upload", { method: "POST", body: form });
    if (!r.ok) throw new ApiError(await errorMessage(r, `upload: ${r.status}`), r.status);
    return parseJSON<{ ok: boolean; name: string }>(r);
  },

  // --- usage analytics ---
  usageSummary: (days = 30, signal?: AbortSignal) =>
    get<{ totals: UsageTotals; by_day: UsageSummary[] }>(`/usage/summary${qs({ days })}`, signal),
  usageByProfile: (days = 30, signal?: AbortSignal) =>
    get<{ items: UsageSummary[] }>(`/usage/by-profile${qs({ days })}`, signal),
  usageByRun: (days = 30, signal?: AbortSignal) =>
    get<{ items: UsageSummary[] }>(`/usage/by-run${qs({ days })}`, signal),
  usageRecent: (limit = 100, signal?: AbortSignal) =>
    get<{ items: LLMUsage[] }>(`/usage/recent${qs({ limit })}`, signal),

  // --- settings ---
  settings: (signal?: AbortSignal) => get<SettingsResponse>("/settings", signal),
  putSettings: (patchBody: Partial<PublicSettings> & Record<string, unknown>) =>
    put<{ settings: PublicSettings }>("/settings", patchBody),
  testIntel: (provider: string, settings?: Record<string, unknown>) =>
    post<IntelTestResult>("/settings/intel/test", { provider, settings }),
  testProxy: (proxy: string) => post<ProxyTestResult>("/settings/proxy/test", { proxy }),

  // --- proxy pool ---
  proxyPool: (signal?: AbortSignal) =>
    get<{ items: ProxyEntry[]; status: { pushed: boolean; last_push_at?: string; last_error?: string } }>(
      "/proxy-pool",
      signal,
    ),
  addProxy: (label: string, address: string, enabled = true) =>
    post<ProxyEntry>("/proxy-pool", { label, address, enabled }),
  updateProxy: (id: number, body: { label?: string; address?: string; enabled?: boolean }) =>
    patch<ProxyEntry>(`/proxy-pool/${id}`, body),
  deleteProxy: (id: number) => del<{ ok: boolean }>(`/proxy-pool/${id}`),
  checkProxy: (id: number) => post<ProxyCheckResult>(`/proxy-pool/${id}/check`),
  checkAllProxies: () =>
    post<{ results: ProxyCheckResult[]; checked: number; ok_count: number; failed_count: number }>(
      "/proxy-pool/check-all",
    ),
  rotateProxy: () => post<{ ok: boolean; entry?: ProxyEntry; error?: string }>("/proxy-pool/rotate"),

  // --- notify ---
  notifyMeta: (signal?: AbortSignal) => get<NotifyMetaResponse>("/notify/meta", signal),
  notifyChannels: (signal?: AbortSignal) => get<{ channels: NotifyChannel[] }>("/notify/channels", signal),
  createNotifyChannel: (input: NotifyChannelInput) =>
    post<{ id: number; channel: NotifyChannel }>("/notify/channels", input),
  updateNotifyChannel: (id: number, input: NotifyChannelInput) =>
    patch<{ id: number; channel: NotifyChannel }>(`/notify/channels/${id}`, input),
  deleteNotifyChannel: (id: number) => del<{ ok: boolean }>(`/notify/channels/${id}`),
  testNotifyChannel: (id: number) =>
    post<{ ok: boolean; latency_ms?: number; error?: string }>(`/notify/channels/${id}/test`),
  notifyDeliveries: (channel?: number, limit = 100, signal?: AbortSignal) =>
    get<{ items: NotifyDelivery[] }>(`/notify/deliveries${qs({ channel, limit })}`, signal),

  // --- system ---
  systemMetrics: (signal?: AbortSignal) => get<MetricsSnapshot>("/system/metrics", signal),
  systemSandbox: (signal?: AbortSignal) => get<SandboxResponse>("/system/sandbox", signal),
  systemQueue: (signal?: AbortSignal) => get<SchedulerInfo>("/system/queue", signal),
  auditLog: (limit = 200, signal?: AbortSignal) => get<{ items: AuditEntry[] }>(`/audit${qs({ limit })}`, signal),
  purgeEgress: () => del<{ deleted: number }>("/egress-events"),
  activity: (params?: { limit?: number; bot_id?: string; kind?: string }, signal?: AbortSignal) =>
    get<ActivityResponse>(`/activity${qs(params ?? {})}`, signal),

  // --- bots ---
  bots: (signal?: AbortSignal, opts?: { lite?: boolean }) =>
    get<{ items: BotInfo[]; chief_id: string }>(`/bots${qs({ lite: opts?.lite ? 1 : undefined })}`, signal),
  chatBootstrap: (signal?: AbortSignal) =>
    get<{ bots: BotInfo[]; groups: GroupChatView[]; chief_id: string }>("/chat/bootstrap", signal),
  botTemplates: (signal?: AbortSignal) => get<{ items: BotTemplate[] }>("/bots/templates", signal),
  createBot: (input: CreateBotInput) => post<BotInfo>("/bots", input),
  botDetail: (ref: string, signal?: AbortSignal) =>
    get<{ bot: BotInfo; memories: AgentMemory[]; items: AgentItem[]; chats: ChatInfo[]; runs: Run[] }>(
      `/bots/${encodeURIComponent(ref)}`,
      signal,
    ),
  updateBot: (ref: string, patchBody: UpdateBotPatch) => patch<BotInfo>(`/bots/${encodeURIComponent(ref)}`, patchBody),
  deleteBot: (ref: string) => del<{ ok: boolean }>(`/bots/${encodeURIComponent(ref)}`),
  botChats: (ref: string, signal?: AbortSignal) =>
    get<{ items: ChatInfo[]; home_chat_id: string }>(`/bots/${encodeURIComponent(ref)}/chats`, signal),
  sendBotMessage: (
    botRef: string,
    text: string,
    chatId?: string,
    extra?: { run_ids?: string[]; attachments?: AttachmentRef[] },
  ) =>
    post<{ turn_id: string; chat_id: string; status: string }>(`/bots/${encodeURIComponent(botRef)}/messages`, {
      text,
      ...(chatId ? { chat_id: chatId } : {}),
      ...(extra?.run_ids?.length ? { run_ids: extra.run_ids } : {}),
      ...(extra?.attachments?.length ? { attachments: extra.attachments } : {}),
    }),
  instructBot: (botRef: string, text: string, runIds?: string[]) =>
    post<{ wakeup_id: number; status: string }>(`/bots/${encodeURIComponent(botRef)}/instruct`, {
      text,
      ...(runIds?.length ? { run_ids: runIds } : {}),
    }),
  groups: (signal?: AbortSignal) => get<{ items: GroupChatView[] }>("/groups", signal),
  createGroup: (input: { title: string; bot_ids: string[]; ensure_roles?: string[] }) =>
    post<ChatInfo>("/groups", input),
  addGroupMember: (groupId: string, botId: string) =>
    post<{ ok: boolean }>(`/groups/${encodeURIComponent(groupId)}/members`, { bot_id: botId }),
  removeGroupMember: (groupId: string, botId: string) =>
    del<{ ok: boolean }>(`/groups/${encodeURIComponent(groupId)}/members/${encodeURIComponent(botId)}`),
  sendGroupMessage: (
    groupId: string,
    text: string,
    extra?: { run_ids?: string[]; attachments?: AttachmentRef[]; bot_id?: string },
  ) =>
    post<{ turn_id: string; chat_id: string; status: string }>(`/groups/${encodeURIComponent(groupId)}/messages`, {
      text,
      ...(extra?.run_ids?.length ? { run_ids: extra.run_ids } : {}),
      ...(extra?.attachments?.length ? { attachments: extra.attachments } : {}),
      ...(extra?.bot_id ? { bot_id: extra.bot_id } : {}),
    }),
  uploadChatFiles: async (files: File[]) => {
    const form = new FormData();
    for (const f of files) form.append("files", f, f.name);
    const r = await apiFetch("/chat/uploads", { method: "POST", body: form });
    if (!r.ok) {
      const err = (await r.json().catch(() => ({}))) as { error?: string };
      throw new Error(err.error ?? `Upload failed (${r.status})`);
    }
    return (await r.json()) as { items: AttachmentRef[] };
  },
  botMails: (botRef: string, signal?: AbortSignal) =>
    get<{ items: BotMail[] }>(`/bots/${encodeURIComponent(botRef)}/mails`, signal),
  botMemories: (botRef: string, signal?: AbortSignal) =>
    get<{ items: AgentMemory[] }>(`/bots/${encodeURIComponent(botRef)}/memories`, signal),
  addBotMemory: (botRef: string, fact: string) =>
    post<{ ok: boolean }>(`/bots/${encodeURIComponent(botRef)}/memories`, { fact }),
  deleteBotMemory: (botRef: string, id: number) =>
    del<{ ok: boolean }>(`/bots/${encodeURIComponent(botRef)}/memories/${id}`),

  // --- chat / items / supervisor ---
  chats: (signal?: AbortSignal) => get<{ items: ChatInfo[]; home_chat_id: string }>("/chats", signal),
  createChat: (title: string, botId?: string) =>
    post<ChatInfo>("/chats", { title, ...(botId ? { bot_id: botId } : {}) }),
  chat: (id: string, after = 0, limit = 30, signal?: AbortSignal, before?: number) =>
    get<{ chat: ChatInfo; messages: ChatMessage[]; has_more?: boolean }>(
      `/chats/${encodeURIComponent(id)}${qs({
        after: after > 0 ? after : undefined,
        before: before && before > 0 ? before : undefined,
        limit,
      })}`,
      signal,
    ),
  sendChatMessage: (id: string, text: string, botId?: string) =>
    post<{ turn_id: string; chat_id: string; status: string }>(`/chats/${encodeURIComponent(id)}/messages`, {
      text,
      ...(botId ? { bot_id: botId } : {}),
    }),
  resetChat: (id: string) => post<ChatInfo>(`/chats/${encodeURIComponent(id)}/reset`),
  items: (status = "open", botId?: string, signal?: AbortSignal) =>
    get<{ items: AgentItem[] }>(`/items${qs({ status, bot_id: botId })}`, signal),
  itemsByIds: (ids: number[], signal?: AbortSignal) =>
    get<{ items: AgentItem[] }>(`/items${qs({ ids: ids.join(",") })}`, signal),
  createItem: (input: {
    title: string;
    done_means?: string;
    chat_id?: string;
    bot_id?: string;
    instruction?: string;
  }) => post<AgentItem>("/items", input),
  item: (ref: string, signal?: AbortSignal) =>
    get<{ item: AgentItem; events: AgentItemEvent[] }>(`/items/${encodeURIComponent(ref)}`, signal),
  answerItem: (ref: string, body: { answer?: string; approve?: boolean }) =>
    post<AgentItem>(`/items/${encodeURIComponent(ref)}/answer`, body),
  setItemStatus: (ref: string, status: string, note?: string) =>
    post<AgentItem>(`/items/${encodeURIComponent(ref)}/status`, { status, ...(note ? { note } : {}) }),
  supervisor: (signal?: AbortSignal) =>
    get<{ supervisor: SupervisorStatus; recent_wakeups: SupervisorWakeup[]; settings: AgentsSettings }>(
      "/supervisor",
      signal,
    ),
  instructSupervisor: (text: string, run_ids?: string[]) =>
    post<{ wakeup_id: number; status: string }>("/supervisor/instruct", {
      text,
      ...(run_ids?.length ? { run_ids } : {}),
    }),

  // --- exports ---
  usageExportUrl: (limit = 1000, days?: number) => `${API_BASE}/usage/export.csv${qs({ limit, days })}`,
  runReportUrl: (id: string) => `${API_BASE}/runs/${encodeURIComponent(id)}/report`,
};

function parseContentDispositionFilename(header: string | null): string | null {
  if (!header) return null;
  const starMatch = /filename\*\s*=\s*UTF-8''([^;\n]+)/i.exec(header);
  if (starMatch?.[1]) {
    try {
      return decodeURIComponent(starMatch[1].trim());
    } catch {
      return starMatch[1].trim();
    }
  }
  const plainMatch = /filename\s*=\s*"?([^";\n]+)"?/i.exec(header);
  return plainMatch?.[1]?.trim() || null;
}

export async function downloadRunFile(id: string, path?: string): Promise<void> {
  const cleanPath = path?.trim() ?? "";
  const endpoint = cleanPath
    ? `/runs/${encodeURIComponent(id)}/files/download${qs({ path: cleanPath })}`
    : `/runs/${encodeURIComponent(id)}/export-zip`;
  const r = await apiFetch(endpoint, { method: "GET" });
  if (!r.ok) {
    throw new ApiError(await errorMessage(r, `GET ${endpoint}: ${r.status}`), r.status);
  }
  const blob = await r.blob();
  const fallbackName = cleanPath ? cleanPath.split("/").pop() || "file" : `run-${id}-bundle.zip`;
  const filename = parseContentDispositionFilename(r.headers.get("content-disposition")) || fallbackName;
  const objectUrl = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = objectUrl;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
}

async function publicGet<T>(path: string, signal?: AbortSignal): Promise<T> {
  const r = await publicFetch(path, { signal });
  if (!r.ok) throw new ApiError(await errorMessage(r, `GET ${path}: ${r.status}`), r.status);
  return r.json() as Promise<T>;
}

// Convenience for editable settings sections (helps the settings page keep
// explicit types when sending partial updates).
export type SettingsPatch = {
  egress?: Partial<EgressSettings>;
  intel?: Partial<IntelSettings>;
  autoscale?: Partial<AutoscaleSettings>;
  retention?: Partial<RetentionSettings>;
  notify?: Partial<NotifySettings>;
  llm_pool?: Partial<LLMPoolSettings>;
  defaults?: Partial<DefaultsSettings>;
  agents?: Partial<AgentsSettings>;
};
