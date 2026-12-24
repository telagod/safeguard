import type { LLMCachePolicy, LLMPolicyInput } from "@/lib/types";
// Real backend client. /api/* is proxied to the Go backend (next.config rewrites).
// Returns the domain types in lib/types.ts. Shapes match the backend handlers;
// a few fields the backend serializes differently (e.g. created_at as a unix int)
// are passed through and formatted at the call site.

import { t } from "@/i18n";
import { ApiError, apiFetch, errorMessage, getToken } from "@/lib/api-fetch";
import { clearSession } from "@/lib/auth";
import type { ChatMention } from "@/lib/chat-mentions";
import { reviewReason, validDeliveryRevision } from "@/lib/delivery-review";
import { type DispatchValues, isDispatchRevision } from "@/lib/dispatch-settings";
import { MOCK } from "@/lib/mock/enabled";
import { canLocalizeReport, isReportFindingId } from "@/lib/report-localization";
import { validScheduleRevision } from "@/lib/schedule-review";
import { SSEStream } from "@/lib/sse";
import type {
  ActiveFindingRetest,
  Activity,
  Agent,
  AgentDetail,
  AgentTrigger,
  ArchiveBatchItem,
  Asset,
  AssetInterceptRule,
  AssetInterceptRuleInput,
  AttackPathGraph,
  Audit,
  BatchCategoryItem,
  BatchControlItem,
  ChatAttachment,
  ChatBridge,
  ChatBridgeIdentity,
  CommandRecord,
  Company,
  CompanyScopeMutation,
  CompanyScopeRule,
  Conversation,
  ConversationAskResponse,
  ConversationPageResponse,
  ConversationRecap,
  ConversationResumeItem,
  ConversationSearchHit,
  ConversationTaskDraft,
  ConversationTriageItem,
  ConversationTriageRun,
  ConvTokenSummary,
  CoverageAssetRefs,
  CoverageFrontierReport,
  CoverageGraphData,
  CoverageProfile,
  DailyTokenBucket,
  DeepenFindingInput,
  DeleteTaskOptions,
  DeleteTaskResult,
  DestinationPin,
  Edge,
  EngagementMode,
  EvidenceBodyPreview,
  ExplorationNodePage,
  ExplorationNodeQuery,
  Finding,
  FindingAssetTree,
  FindingDeepenResponse,
  FindingGroupsPage,
  FindingPreview,
  FindingQuery,
  FindingReportState,
  FindingRetest,
  FindingStats,
  FindingStatus,
  FindingsPage,
  FindingTraffic,
  FindingTrafficDetail,
  FrontierKey,
  IntentAsset,
  InterceptApprovalFilter,
  InterceptApprovalRow,
  InterceptDetail,
  InterceptPending,
  InterceptPreview,
  InterceptRule,
  JudgeConfig,
  JudgeUsage,
  LLMPoolStatus,
  LLMProfile,
  LLMRecordDetail,
  LLMRecordItem,
  LLMRetryOverride,
  LLMRetryPolicy,
  LLMTask,
  MCPServer,
  MCPTool,
  MissingSkill,
  ModelTokenStat,
  NotificationChannel,
  NotificationDelivery,
  NotificationFilter,
  NotificationMeta,
  Operation,
  OperationItem,
  OperationPlanResponse,
  OperationPreview,
  OperationRequest,
  PinScope,
  PromptVar,
  PromptVersion,
  ProxyPoolCheckAllResult,
  ProxyPoolCheckResult,
  ProxyPoolEntry,
  ProxyPoolRotateResult,
  ResultDisposition,
  ResultsResponse,
  SessionTokenUsage,
  Settings,
  Severity,
  SharedBrowserAction,
  SharedBrowserInput,
  SharedBrowserStatus,
  SkillCall,
  SkillItem,
  SSProject,
  SSTask,
  Stats,
  SystemMetrics,
  SystemTracesResponse,
  TamperDryRunRequest,
  TamperDryRunResult,
  TamperHook,
  TamperHookInput,
  TamperHooksListResp,
  TamperHookVersion,
  Task,
  TaskArchive,
  TaskArchivePage,
  TaskAssetMutation,
  TaskAssetScopeMutation,
  TaskBlackboardResponse,
  TaskCategory,
  TaskConstraint,
  TaskCredential,
  TaskCredentialInput,
  TaskGoal,
  TaskLLMResolutions,
  TaskNode,
  TaskPreview,
  TaskScopeRow,
  TaskSessionSearchHit,
  TaskTemplate,
  TaskToolAuditResponse,
  TokenTotal,
  TokenUsage,
  TokenUsageOverview,
  TokenUsageRange,
  Tool,
  ToolAuditResponse,
  ToolStat,
  TrafficDetail,
  TrafficEvidenceRef,
  TrafficEvidenceRole,
  TrafficHARExportMeta,
  TrafficHARImportResult,
  TrafficHost,
  TrafficReplayRequest,
  TrafficReplayResult,
  TrafficResp,
  TrafficStreamDirection,
  TrafficStreamPage,
  UsageStats,
  WorkspaceFile,
  WorkspaceListing,
} from "@/lib/types";

// Combined file data per attachment upload; matches maxChatUpload in server/chatupload.go.
const MAX_CHAT_UPLOAD_BYTES = 512 * 1024 * 1024;

export { ApiError, ForbiddenError } from "@/lib/api-fetch";

export const TARGET_GATE_POSTURE_REFRESH_EVENT = "safeguard:target-gate-posture-refresh";

function changesTargetGatePosture(method: string | undefined, path: string): boolean {
  if (method === "POST" && path === "/tasks") return true;
  if (method === "PATCH" && /^\/tasks\/[^/]+$/.test(path)) return true;
  if (method === "DELETE" && /^\/tasks\/[^/]+$/.test(path)) return true;
  if (method === "PATCH" && /^\/tasks\/[^/]+\/goals\/[^/]+$/.test(path)) return true;
  if (method === "POST") {
    return (
      /^\/tasks\/[^/]+\/(?:control|goals)$/.test(path) ||
      /^\/tasks\/[^/]+\/intents\/(?:[^/]+\/rerun|rerun-blocked)$/.test(path) ||
      /^\/(?:exploration\/)?findings\/[^/]+\/deepen$/.test(path)
    );
  }
  return false;
}

export async function http<T>(path: string, init?: RequestInit): Promise<T> {
  if (MOCK) {
    const { mockHandle } = await import("@/lib/mock/handler");
    const result = await mockHandle<T>(
      init?.method ?? "GET",
      path,
      init?.body ?? null,
      init?.headers ? new Headers(init.headers).get("If-Match") : null,
    );
    if (typeof window !== "undefined" && changesTargetGatePosture(init?.method, path)) {
      window.dispatchEvent(new Event(TARGET_GATE_POSTURE_REFRESH_EVENT));
    }
    return result;
  }
  const r = await apiFetch(path, {
    ...init,
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...(init?.headers as Record<string, string> | undefined),
    },
  });
  if (!r.ok) {
    if (r.status === 409) {
      const receipt = await r.json().catch(() => null);
      if (receipt?.saved === true && receipt?.revocation_pending === true) throw new PendingRevocationError();
      if (receipt?.status === "stop_unconfirmed") {
        throw new ApiError(
          [t("Stop unconfirmed"), receipt.stop_error || receipt.error].filter(Boolean).join(" · "),
          409,
        );
      }
      const message =
        typeof receipt?.error === "string" && receipt.error.trim()
          ? receipt.error.trim()
          : `${init?.method ?? "GET"} ${path}: 409`;
      throw new ApiError(message, 409);
    }
    throw new ApiError(await errorMessage(r, `${init?.method ?? "GET"} ${path}: ${r.status}`), r.status);
  }
  // The global posture banner reads the committed state immediately after task
  // changes, including the target-gate switch supplied by the task UI.
  if (typeof window !== "undefined" && changesTargetGatePosture(init?.method, path)) {
    window.dispatchEvent(new Event(TARGET_GATE_POSTURE_REFRESH_EVENT));
  }
  if (r.status === 204) return undefined as T;
  return r.json();
}

// sseUrl builds a URL for Server-Sent Events streams.
//
// Production (static export / Docker): the Go backend serves the web UI *and* the
// SSE streams on the same port, so we default to a same-origin (relative) URL.
// This is what makes reverse-proxy deploys work: a page loaded from
// https://<domain>/ connects to https://<domain>/api/..., which the proxy forwards
// to the backend — no need to expose :8787 publicly. Hardcoding :8787 here used to
// break exactly that (https://<domain>:8787/... is unreachable when only 443 is open).
//
// Dev (next dev): SSE must NOT go through the Next.js `/api` rewrite — that proxy
// buffers the streamed response, so event frames never reach the browser (the
// EventSource opens but receives 0 messages). So in dev only we connect straight
// to the Go backend on :8787, whose CORS is open.
//
// Override either default with NEXT_PUBLIC_SSE_BASE (set it to "" to force same-origin).
// openSSE sends Authorization on both same-origin and direct development streams;
// a reusable session token never becomes part of the URL.
// mockReport returns a canned Markdown report for the demo.
function mockReport(_task?: string): string {
  return `# SAFEGUARD Assessment Report — Acme Corp

## Overview
- Scope: acme.com (incl. www / admin / api / shop / vpn subdomains)
- Confirmed findings: 6 (High 3 · Medium 3 · Low 2)
- Engine mode: exploring

## Key findings
1. **[High] Default admin credentials** admin.acme.com admin/admin123 → full backend takeover.
2. **[High] SQL injection** www.acme.com/search?q= → can read the acme_prod database.
3. **[High] IDOR** api.acme.com/v1/orders?id= → can read other users' orders without authorization (incl. phone numbers/addresses).
4. **[Medium] Reflected XSS**, **exposed .git source**, **login without rate limiting**.

## Recommendations
- Enforce admin password changes + enable MFA and ban default credentials.
- Parameterize search endpoint queries and encode output.
- Add object-level authorization checks to the API (IDOR) and rotate to a strong JWT secret.

> (demo) This report is generated from mock data for UI demonstration only.`;
}

export function sseUrl(path: string): string {
  const base =
    process.env.NEXT_PUBLIC_SSE_BASE ??
    (process.env.NODE_ENV !== "production" && typeof window !== "undefined"
      ? `${window.location.protocol}//${window.location.hostname}:8787`
      : "");
  if (!base) {
    return path;
  }
  return `${base}${path}`;
}

export function openSSE(path: string): SSEStream {
  return new SSEStream(sseUrl(path), getToken, clearSession);
}

export type TriggerPolicySettings = Required<
  Pick<Agent, "trigger_run_mode" | "trigger_merge_mode" | "trigger_max_parallel">
>;
export type TriggerPolicySnapshot = TriggerPolicySettings & Pick<Agent, "id" | "key"> & { revision: string };

function triggerHeaders(revision?: number) {
  if (!revision || !Number.isSafeInteger(revision) || revision < 1) throw new Error(t("Refresh and try again"));
  return { "If-Match": JSON.stringify(String(revision)) };
}

function channelHeaders(revision: string) {
  if (!validScheduleRevision(revision)) throw new Error(t("Refresh and try again"));
  return { "If-Match": JSON.stringify(revision) };
}

function scheduleHeaders(revision: string) {
  if (!validScheduleRevision(revision)) throw new Error(t("Refresh the schedule and review its scope."));
  // Preserve the exact timestamp, including PostgreSQL microseconds.
  return { "If-Match": JSON.stringify(revision) };
}

const get = <T>(p: string, signal?: AbortSignal) => http<T>(p, { signal });
const post = <T>(p: string, body?: unknown, signal?: AbortSignal) =>
  http<T>(p, { method: "POST", signal, body: body ? JSON.stringify(body) : undefined });
const put = <T>(p: string, body?: unknown) =>
  http<T>(p, { method: "PUT", body: body ? JSON.stringify(body) : undefined });
const patch = <T>(p: string, body?: unknown) =>
  http<T>(p, { method: "PATCH", body: body ? JSON.stringify(body) : undefined });
const del = <T>(p: string, body?: unknown) =>
  http<T>(p, { method: "DELETE", body: body ? JSON.stringify(body) : undefined });

// Go serializes nil slices as JSON null — coerce to [].
const arr = <T>(x: T[] | null | undefined): T[] => x ?? [];
const tq = (task?: string, sep: "?" | "&" = "?") => (task ? `${sep}task=${encodeURIComponent(task)}` : "");

async function downloadAuthed(path: string, fallbackName: string) {
  const r = await apiFetch(path);
  if (!r.ok) throw new Error(t("Download failed: {error}", { error: r.status }));
  const blob = await r.blob();
  const disp = r.headers.get("Content-Disposition") ?? "";
  const m = disp.match(/filename="?([^"]+)"?/);
  const filename = m?.[1] ?? fallbackName;
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

function summaryQuery(company?: string) {
  const params = new URLSearchParams({ view: "summary" });
  if (company !== undefined) params.set("company", company);
  return params.toString();
}

// The findings list, groups, asset tree and export share these filters.
function findingFilterParams(q: Omit<FindingQuery, "page" | "pageSize">): URLSearchParams {
  const p = new URLSearchParams();
  if (q.severity && q.severity !== "all") p.set("severity", q.severity);
  if (q.status && q.status !== "all") p.set("status", q.status);
  if (q.reportState && q.reportState !== "all") p.set("report_state", q.reportState);
  if (q.verificationStatus && q.verificationStatus !== "all") p.set("verification_status", q.verificationStatus);
  if (q.findingCategory && q.findingCategory !== "all") p.set("finding_category", q.findingCategory);
  if (q.vulnclass && q.vulnclass !== "all") p.set("vulnclass", q.vulnclass);
  if (q.task && q.task !== "all") p.set("task_id", q.task);
  if (q.query?.trim()) p.set("q", q.query.trim());
  if (q.sort) p.set("sort", q.sort);
  if (q.assetScope) p.set("asset_scope", q.assetScope);
  if (q.company) p.set("company", q.company);
  if (q.includeNoise) p.set("include_noise", "1");
  return p;
}

function interceptPageQuery(page: number, size: number, filter: InterceptApprovalFilter) {
  const query = new URLSearchParams({ page: String(page), size: String(size) });
  if (filter.status) query.set("status", filter.status);
  if (filter.decision_source) query.set("decision_source", filter.decision_source);
  if (filter.decided_by) query.set("decided_by", filter.decided_by);
  return query.toString();
}

// readBodyCapped reads a response body into chunks, or cancels it and returns
// null once it passes maxBytes: a body sent without Content-Length, or a file
// that grew after it was listed, is never loaded whole.
async function readBodyCapped(r: Response, maxBytes: number): Promise<Uint8Array<ArrayBuffer>[] | null> {
  const chunks: Uint8Array<ArrayBuffer>[] = [];
  if (!r.body) return chunks;
  const reader = r.body.getReader();
  let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return chunks;
    total += value.byteLength;
    if (total > maxBytes) {
      await reader.cancel();
      return null;
    }
    chunks.push(value);
  }
}

// Task egress view: the allowlist the per-task proxy enforces and the recent decisions read from its
// audit file. Degraded reads stay 200 (empty entries, scope_error), so every field is optional at runtime.
export type TaskEgressEntry = {
  task_id: string;
  ts: string;
  host: string;
  port: number;
  resolved_ip: string;
  protocol: string;
  decision: string;
  bytes: number;
};

export class PendingRevocationError extends ApiError {
  constructor() {
    super(t("Scope saved. Stop unconfirmed. Retry pause before resuming."), 409);
    this.name = "PendingRevocationError";
  }
}

export type TaskEgressView = {
  revocation_pending?: boolean;
  revocation_confirmed_at?: string;
  sandbox_mode: string;
  allow_public_egress?: boolean;
  deny_rule_count?: number;
  domains: string[] | null;
  exact_domains?: string[] | null;
  cidrs: string[] | null;
  allow_rule_count: number;
  scope_error: string;
  audit_written: boolean;
  audit_size: number;
  audit_mtime: string;
  entries: TaskEgressEntry[] | null;
  entries_truncated: boolean;
};

export const api = {
  previewLLMPolicy: (input: LLMPolicyInput) => post<LLMCachePolicy>("/llm/policy", input),
  // Backend application version (injected via ldflags at release, default "dev").
  // build.commit fills in the source revision for local builds, so the top bar
  // can show `dev (abc1234)` instead of a version that identifies nothing.
  // The startup isolation self-test and the optional update check are shown in System settings.
  health: (signal?: AbortSignal) =>
    get<{
      ok: boolean;
      service: string;
      version: string;
      build?: {
        version: string;
        commit?: string;
        go_version?: string;
        build_time?: string;
        modified?: boolean;
      };
      latest_version?: string;
      isolation?: { mode: "isolated" | "degraded"; reason?: string };
    }>("/health", signal),
  targetGatePosture: (signal?: AbortSignal) =>
    http<{
      ungated_unfinished_tasks: number;
      explicit_opt_out_tasks: number;
      observed_at: string;
    }>("/target-gate/posture", { signal }),

  // ---- auth ----
  authStatus: (signal?: AbortSignal) => get<{ initialized: boolean }>("/auth/status", signal),
  login: (username: string, password: string) => post<{ token: string }>("/auth/login", { username, password }),
  initPassword: (password: string, setupToken: string) =>
    post<{ token: string }>("/auth/init", { password, setup_token: setupToken }),
  changePassword: (oldPassword: string, newPassword: string) =>
    post<{ ok: boolean }>("/auth/change-password", { old_password: oldPassword, new_password: newPassword }),

  // ---- tasks ----
  taskPreview: async (company?: string, signal?: AbortSignal) => {
    const result = await get<{ tasks: TaskPreview[] }>(`/tasks?${summaryQuery(company)}`, signal);
    if (!Array.isArray(result?.tasks)) throw new Error(t("Unavailable"));
    return result;
  },
  tasks: (companyId: number | null = null, signal?: AbortSignal) =>
    get<{ tasks: Task[]; active: string }>(`/tasks${companyId != null ? `?company=${companyId}` : ""}`, signal).then(
      (r) => ({
        tasks: arr(r.tasks),
        active: r.active ?? "",
      }),
    ),
  task: (id: string, signal?: AbortSignal) => get<Task>(`/tasks/${encodeURIComponent(id)}`, signal),
  createTask: (input: {
    name?: string;
    categoryId?: number;
    description: string;
    goal: string;
    llmProfileIds?: number[];
    llmRotate?: boolean;
    sourceTaskIds?: string[];
    companyIds?: number[];
    collectionIds?: number[];
    timeoutSeconds?: number;
    seedFirstIntent?: boolean;
    planHeartbeatSeconds?: number;
    coverageEnabled?: boolean;
    taskMode?: "goal" | "coverage";
    coverageProfile?: CoverageProfile;
    interceptRules?: AssetInterceptRuleInput[];
    credentials?: TaskCredentialInput[];
    targetGate?: boolean; // omitted = backend default (on for scoped tasks); false = explicit opt-out
    engagementMode?: EngagementMode;
    seedFindingIds?: number[];
    sourceConversationId?: number;
  }) =>
    post<Task>("/tasks", {
      name: input.name ?? "",
      category_id: input.categoryId ?? null,
      description: input.description,
      goal: input.goal,
      llm_profile_ids: input.llmProfileIds ?? [],
      llm_rotate: input.llmRotate ?? false,
      source_task_ids: input.sourceTaskIds ?? [],
      company_ids: input.companyIds ?? [],
      collection_ids: input.collectionIds ?? [],
      timeout_seconds: input.timeoutSeconds ?? 0,
      seed_first_intent: input.seedFirstIntent ?? false,
      plan_heartbeat_seconds: input.planHeartbeatSeconds ?? 0, // 0 = the backend normalizes to the default 600 (10min)
      coverage_enabled: input.coverageEnabled ?? true, // on by default; false disables the asset coverage feature
      task_mode: input.taskMode, // undefined is dropped by JSON.stringify: backend defaults to "goal"
      coverage_profile: input.taskMode === "coverage" ? input.coverageProfile : undefined,
      intercept_rules: input.interceptRules ?? [], // task-level asset interception rules
      credentials: input.credentials ?? [], // test accounts declared at creation; an empty password = the agent generates and records it (#3)
      target_gate: input.targetGate, // undefined is dropped by JSON.stringify: the backend then defaults it on for scoped tasks
      ...(input.engagementMode ? { engagement_mode: input.engagementMode } : {}),
      ...(input.seedFindingIds && input.seedFindingIds.length > 0 ? { seed_finding_ids: input.seedFindingIds } : {}),
    }),
  taskCategories: () => get<{ categories: TaskCategory[] }>("/task-categories").then((r) => arr(r.categories)),
  ensureTaskCategoryPresets: () =>
    post<{ items: TaskCategory[] }>("/task-categories/ensure-presets", {}).then((r) => arr(r.items)),
  taskBlackboard: (taskId: string) => get<TaskBlackboardResponse>(`/tasks/${encodeURIComponent(taskId)}/blackboard`),
  updateTask: (id: string, input: { name?: string; pinned?: boolean }) => patch<Task>(`/tasks/${id}`, input),
  setTaskTargetGate: (id: string, targetGate: boolean) => patch<Task>(`/tasks/${id}`, { target_gate: targetGate }),
  renameTask: (id: string, name: string) => patch<Task>(`/tasks/${id}`, { name }),
  pinTask: (id: string, pinned: boolean) => patch<Task>(`/tasks/${id}`, { pinned }),
  createTaskCategory: (name: string) => post<TaskCategory>("/task-categories", { name }),
  taskCredentials: (id: string) => get<TaskCredential[]>(`/tasks/${id}/credentials`).then((r) => arr(r)),
  addTaskCredential: (id: string, input: TaskCredentialInput) =>
    post<TaskCredential>(`/tasks/${id}/credentials`, input),
  deleteTaskCredential: (id: string, cid: number) => del(`/tasks/${id}/credentials/${cid}`),
  renameTaskCategory: (id: number, name: string) => patch<TaskCategory>(`/task-categories/${id}`, { name }),
  deleteTaskCategory: (id: number) => del<{ deleted: number }>(`/task-categories/${id}`),
  updateTaskCategory: (taskId: string, categoryId?: number) =>
    patch<Task>(`/tasks/${taskId}/category`, { category_id: categoryId ?? null }),
  // omitting categoryId / undefined = move out of the category (the backend receives null)
  updateTasksCategory: (taskIds: string[], categoryId?: number) =>
    post<{ items: BatchCategoryItem[]; category: TaskCategory | null }>("/tasks/category/batch", {
      task_ids: taskIds,
      category_id: categoryId ?? null,
    }),
  taskTemplates: () => get<{ templates: TaskTemplate[] }>("/task-templates").then((r) => arr(r.templates)),
  createTaskTemplate: (
    input: Pick<TaskTemplate, "name" | "description" | "goal" | "category_id" | "intercept_rules">,
  ) => post<TaskTemplate>("/task-templates", input),
  updateTaskTemplate: (
    id: number,
    input: Partial<Pick<TaskTemplate, "name" | "description" | "goal" | "category_id" | "intercept_rules">>,
  ) => patch<TaskTemplate>(`/task-templates/${id}`, input),
  deleteTaskTemplate: (id: number) => del<{ deleted: number }>(`/task-templates/${id}`),
  updateTaskLLMProfiles: (id: string, llmProfileIds: number[], activeLLMProfileId?: number, llmRotate?: boolean) =>
    put<{
      id: string;
      llm_profile_ids: number[];
      llm_rotate: boolean;
      active_llm_profile_id?: number;
      llm_failover_state: string;
      reopened_intents: number;
      switch_event?: Activity;
    }>(`/tasks/${id}/llm`, {
      llm_profile_ids: llmProfileIds,
      active_llm_profile_id: activeLLMProfileId ?? null,
      llm_rotate: llmRotate,
    }),
  deleteTask: (id: string, options: DeleteTaskOptions) => del<DeleteTaskResult>(`/tasks/${id}`, options),
  controlTask: (id: string, action: "pause" | "resume" | "resume_planning" | "recover") =>
    post<{ id: string; paused: boolean; queued: boolean; status: string; stop_error?: string }>(
      `/tasks/${id}/control`,
      { action },
      AbortSignal.timeout(30000),
    ),
  extendTask: (id: string, seconds: number) =>
    post<{
      id: string;
      added_seconds: number;
      timeout_seconds: number;
      deadline_at: number;
      remaining_seconds: number;
    }>(`/tasks/${id}/extend`, { seconds }),
  // ---- shared browser (Function → Browser) ----
  browserStatus: () => get<SharedBrowserStatus>("/browser/status").then((s) => ({ ...s, tabs: arr(s.tabs) })),
  browserStart: () => post<SharedBrowserStatus>("/browser/start"),
  browserControl: (action: SharedBrowserAction, destination?: string) =>
    post<SharedBrowserStatus>("/browser/control", { action, target: destination ?? "" }),
  browserInput: (events: SharedBrowserInput[]) => post<void>("/browser/input", { events }),
  controlTasksBatch: (taskIds: string[], action: "pause" | "resume") =>
    post<{ items: BatchControlItem[] }>(
      "/tasks/control/batch",
      { task_ids: taskIds, action },
      AbortSignal.timeout(30000),
    ),
  taskArchives: (input?: { page?: number; size?: number; q?: string; state?: string }) => {
    const query = new URLSearchParams();
    query.set("page", String(input?.page ?? 1));
    query.set("size", String(input?.size ?? 20));
    if (input?.q) query.set("q", input.q);
    if (input?.state) query.set("state", input.state);
    return get<TaskArchivePage>(`/task-archives?${query.toString()}`).then((response) => ({
      ...response,
      items: arr(response.items),
    }));
  },
  taskArchive: (id: number) => get<TaskArchive>(`/task-archives/${id}`),
  archiveTask: (id: string) => post<TaskArchive>(`/tasks/${id}/archive`),
  archiveTasks: (taskIds: string[]) =>
    post<{ items: ArchiveBatchItem[] }>("/tasks/archive/batch", { task_ids: taskIds }),
  restoreTaskArchive: (id: number) => post<TaskArchive>(`/task-archives/${id}/restore`),
  restoreTaskArchives: (archiveIds: number[]) =>
    post<{ items: ArchiveBatchItem[] }>("/task-archives/restore/batch", { archive_ids: archiveIds }),
  deleteTaskArchive: (id: number) => del<TaskArchive>(`/task-archives/${id}`),
  deleteTaskArchives: (archiveIds: number[]) =>
    post<{ items: ArchiveBatchItem[] }>("/task-archives/delete/batch", { archive_ids: archiveIds }),
  controlIntent: (
    taskId: string,
    intentId: string,
    action: "pause" | "resume" | "cancel",
    reason?: string,
    // cancel only: soft (default, soft delete, intent set to deleted + deletion reason recorded) | hard (real delete, cascades to exclusive descendants).
    mode?: "soft" | "hard",
  ) =>
    post<{
      id: number;
      state: "paused" | "open" | "deleted" | "";
      deleted?: { intents: number; facts: number; findings: number; activities: number };
    }>(`/tasks/${taskId}/intents/${intentId}/control`, { action, reason: reason ?? "", mode: mode ?? "soft" }),
  sendWorkerMessage: (taskId: string, intentId: string, message: string, requestId: string) =>
    post<{
      id: number;
      state: "running";
      accepted: true;
      request_id: string;
    }>(`/tasks/${taskId}/intents/${intentId}/messages`, { message, request_id: requestId }),
  taskLLMResolution: (id: string) => get<TaskLLMResolutions>(`/tasks/${id}/llm/resolution`),
  // Rerun an intent that did not succeed (blocked/exhausted/stopped): set back to open, and a worker re-claims and reruns it from scratch.
  rerunIntent: (taskId: string, intentId: string) =>
    post<{ id: string; reopened: number }>(`/tasks/${taskId}/intents/${intentId}/rerun`),
  batchIntentControl: (
    taskId: string,
    input: {
      action: "pause" | "resume" | "cancel" | "rerun";
      intent_ids: number[];
      reason?: string;
      mode?: "soft" | "hard";
    },
  ) =>
    post<{ items: { id: number; ok: boolean; state?: string; error?: string }[]; queued: boolean }>(
      `/tasks/${taskId}/intents/control/batch`,
      input,
    ),
  taskConversations: (taskId: string) =>
    get<{ items: Conversation[] }>(`/tasks/${taskId}/conversations`).then((r) => arr(r.items)),
  searchTaskSessions: (taskId: string, params: { q: string; roles?: string; cursor?: number; limit?: number }) => {
    const q = new URLSearchParams({ q: params.q });
    if (params.roles) q.set("roles", params.roles);
    if (params.cursor) q.set("cursor", String(params.cursor));
    if (params.limit) q.set("limit", String(params.limit));
    return get<{ items: TaskSessionSearchHit[]; next_cursor: number }>(
      `/tasks/${taskId}/sessions/search?${q.toString()}`,
    ).then((r) => ({ items: arr(r.items), next_cursor: r.next_cursor ?? 0 }));
  },
  taskSessionsExportUrl: (taskId: string, params: { format?: "md" | "json"; session?: string } = {}) => {
    const q = new URLSearchParams();
    if (params.format) q.set("format", params.format);
    if (params.session) q.set("session", params.session);
    return `/api/tasks/${taskId}/sessions/export?${q.toString()}`;
  },
  downloadTaskSessions: (taskId: string, params: { format?: "md" | "json"; session?: string } = {}) => {
    const q = new URLSearchParams();
    if (params.format) q.set("format", params.format);
    if (params.session) q.set("session", params.session);
    return downloadAuthed(
      `/tasks/${taskId}/sessions/export?${q.toString()}`,
      `task-${taskId}-sessions.${params.format ?? "md"}`,
    );
  },
  // Batch-rerun every blocked intent of this task (one-click retry all when a single network/LLM outage blocked several).
  rerunBlocked: (taskId: string) => post<{ id: string; reopened: number }>(`/tasks/${taskId}/intents/rerun-blocked`),
  setActive: (id: string) => post<{ active: string }>("/active", { id }),
  // ---- stats ----
  stats: (task?: string, signal?: AbortSignal) => get<Stats>(`/stats${tq(task)}`, signal),
  // Independent operator snapshot. Registered assets, local evidence and run state have separate meanings.
  taskCoverage: (id: string, signal?: AbortSignal) =>
    get<import("@/lib/types").TaskCoverage>(`/tasks/${encodeURIComponent(id)}/coverage`, signal),
  // Asset coverage graph: every in-scope asset + root-domain/company nodes used for connection, with tested/in_scope.
  taskCoverageGraph: (id: string) => get<CoverageGraphData>(`/tasks/${id}/coverage-graph`),
  // Active-SLAM coverage frontier (coverage mode): state counts + top uncovered cells.
  taskCoverageFrontier: (id: string, limit = 50, signal?: AbortSignal) =>
    get<CoverageFrontierReport>(`/tasks/${encodeURIComponent(id)}/coverage/frontier?limit=${limit}`, signal),
  // Operator waiver for open coverage frontier cells (requires a non-empty reason).
  waiveTaskCoverageFrontier: (id: string, cells: FrontierKey[], reason: string) =>
    post<{ waived: number; frontier: CoverageFrontierReport }>(`/tasks/${encodeURIComponent(id)}/coverage/waive`, {
      cells,
      reason,
    }),
  // Global llm_usage aggregate (the dashboard's new token view): totals per profile + daily buckets.
  usageStats: (days = 365) => get<UsageStats>(`/tokens/usage?days=${days}`),
  // Redesigned dashboard token overview sourced exclusively from llm_usage.
  tokenUsageOverview: (range: TokenUsageRange = "7d", profile = "") => {
    const qs = new URLSearchParams({ range });
    if (profile) qs.set("profile", profile);
    return get<TokenUsageOverview>(`/tokens/usage/overview?${qs.toString()}`);
  },
  // ---- Goal management (overview) ----
  // All goals of this task (text/vulnclass/state).
  taskGoals: (id: string) =>
    get<{ goals: TaskGoal[] | null }>(`/tasks/${id}/goals`).then((response) => ({ goals: arr(response.goals) })),
  // Manually add a goal: write it into the graph, notify the planner, revive the task.
  addGoal: (id: string, text: string, vulnclass?: string) =>
    post<TaskGoal>(`/tasks/${id}/goals`, { text, vulnclass: vulnclass ?? "" }),
  // Manually edit goal text (and vulnclass): notify the planner it changed "from old to new", revive the task.
  updateGoal: (id: string, goalId: string, text: string, vulnclass?: string) =>
    patch<TaskGoal>(`/tasks/${id}/goals/${goalId}`, { text, vulnclass: vulnclass ?? "" }),
  // Manually delete a goal (hard delete): notify the planner; deleting does not revive the task.
  deleteGoal: (id: string, goalId: string) => del<{ ok: boolean }>(`/tasks/${id}/goals/${goalId}`),

  // ---- Operation constraints management (overview) ----
  // All operation constraints of this task (allow/deny).
  taskConstraints: (id: string) =>
    get<{ constraints: TaskConstraint[] | null }>(`/tasks/${id}/constraints`).then((response) => ({
      constraints: arr(response.constraints),
    })),
  // Add a constraint (no planner notification; the next planning round reads it naturally).
  addConstraint: (id: string, text: string, kind: TaskConstraint["kind"]) =>
    post<TaskConstraint>(`/tasks/${id}/constraints`, { text, kind }),
  // Edit a constraint (text + allow/deny).
  updateConstraint: (id: string, constraintId: string, text: string, kind: TaskConstraint["kind"]) =>
    patch<TaskConstraint>(`/tasks/${id}/constraints/${constraintId}`, { text, kind }),
  // Delete a constraint.
  deleteConstraint: (id: string, constraintId: string) =>
    del<{ ok: boolean }>(`/tasks/${id}/constraints/${constraintId}`),

  // ---- Task-level asset interception/allow rules (overview) ----
  taskInterceptRules: (id: string) =>
    get<{ rules: AssetInterceptRule[] | null }>(`/tasks/${id}/intercept-rules`).then((r) => arr(r.rules)),
  createTaskInterceptRule: (id: string, rule: AssetInterceptRuleInput) =>
    post<AssetInterceptRule>(`/tasks/${id}/intercept-rules`, rule),
  updateTaskInterceptRule: (id: string, ruleId: number, rule: AssetInterceptRuleInput) =>
    put<AssetInterceptRule>(`/tasks/${id}/intercept-rules/${ruleId}`, rule),
  deleteTaskInterceptRule: (id: string, ruleId: number) =>
    del<{ deleted: boolean }>(`/tasks/${id}/intercept-rules/${ruleId}`),
  toggleTaskInterceptRule: (id: string, ruleId: number, enabled: boolean) =>
    post<{ ok: boolean; enabled: boolean }>(`/tasks/${id}/intercept-rules/${ruleId}/toggle`, { enabled }),

  // Test scope list of this task (including scopes inherited from source tasks).
  taskScope: (id: string, signal?: AbortSignal) => get<{ scope: TaskScopeRow[] }>(`/tasks/${id}/scope`, signal),
  taskScopeReview: (id: string, scopeId: number, signal?: AbortSignal) =>
    get<import("@/lib/types").HistoricalScopeReview>(
      `/tasks/${encodeURIComponent(id)}/scope/${scopeId}/review`,
      signal,
    ),
  decideTaskScopeReview: (
    id: string,
    scopeId: number,
    revision: string,
    decision: "approve" | "reject",
    reason: string,
  ) => {
    const note = reason.trim();
    if (
      typeof revision !== "string" ||
      !/^[1-9][0-9]*$/.test(revision) ||
      !Number.isSafeInteger(scopeId) ||
      scopeId < 1 ||
      (decision !== "approve" && decision !== "reject")
    ) {
      throw new Error(t("Request changed. Review it again."));
    }
    if (!note || new TextEncoder().encode(note).length > 2000) throw new Error(t("Enter a reason of 1–2,000 bytes."));
    return http<{ ok: boolean }>(`/tasks/${encodeURIComponent(id)}/scope/${scopeId}/review`, {
      method: "POST",
      headers: { "If-Match": JSON.stringify(revision) },
      body: JSON.stringify({ decision, reason: note }),
      signal: AbortSignal.timeout(15000),
    });
  },
  grantAfterScopeRejection: (
    id: string,
    kind: TaskScopeRow["kind"],
    value: string,
    revision: string,
    reason: string,
  ) => {
    const note = reason.trim();
    if (typeof revision !== "string" || !/^[1-9][0-9]*$/.test(revision) || !value.trim()) {
      throw new Error(t("Request changed. Review it again."));
    }
    if (!note || new TextEncoder().encode(note).length > 2000) throw new Error(t("Enter a reason of 1–2,000 bytes."));
    return http<TaskScopeRow>(`/tasks/${encodeURIComponent(id)}/scope`, {
      method: "POST",
      headers: { "If-Match": JSON.stringify(revision) },
      body: JSON.stringify({ kind, value, reason: note, grant_after_rejection: true }),
      signal: AbortSignal.timeout(15000),
    });
  },
  // Enforced sandbox egress allowlist + recent proxy decisions of this task (degraded reads stay 200).
  taskEgress: (id: string, signal?: AbortSignal) => get<TaskEgressView>(`/tasks/${id}/egress`, signal),
  // Manually add one test scope row (kind=company/root_domain/subdomain/ip/cidr).
  addTaskScope: (id: string, kind: string, value: string, reason?: string) =>
    post<TaskScopeRow>(`/tasks/${id}/scope`, { kind, value, reason }, AbortSignal.timeout(15000)),
  // Delete one test scope row of this task.
  deleteTaskScope: (id: string, scopeId: number) => del<{ ok: boolean }>(`/tasks/${id}/scope/${scopeId}`),
  // Intents / facts / findings of an asset within this task (for the coverage graph node drawer).
  taskAssetRefs: (id: string, assetId: number) => get<CoverageAssetRefs>(`/tasks/${id}/asset-refs?asset_id=${assetId}`),

  // ---- workspace file manager (workDir) ----
  workspaceList: (path = "") => get<WorkspaceListing>(`/workspace/list?path=${encodeURIComponent(path)}`),
  workspaceRead: (path: string) => get<WorkspaceFile>(`/workspace/read?path=${encodeURIComponent(path)}`),
  workspaceWrite: (path: string, content: string) =>
    post<{ ok: boolean; path: string }>(`/workspace/write`, { path, content }),
  workspaceMkdir: (path: string) => post<{ ok: boolean; path: string }>(`/workspace/mkdir`, { path }),
  workspaceDelete: (path: string) => del<{ ok: boolean }>(`/workspace/delete?path=${encodeURIComponent(path)}`),
  workspaceUpload: async (dir: string, files: File[]) => {
    if (MOCK) return { uploaded: files.length };
    const fd = new FormData();
    for (const f of files) fd.append("file", f);
    const r = await apiFetch(`/workspace/upload?path=${encodeURIComponent(dir)}`, {
      method: "POST",
      body: fd,
    });
    if (!r.ok) throw new Error(t("Upload failed: {error}", { error: r.status }));
    return r.json() as Promise<{ uploaded: number }>;
  },
  workspaceDownload: async (path: string) => {
    let blob: Blob;
    if (MOCK) {
      blob = new Blob([`(demo) Sample download content of ${path}.`], { type: "text/plain" });
    } else {
      const r = await apiFetch(`/workspace/download?path=${encodeURIComponent(path)}`);
      if (!r.ok) throw new Error(t("Download failed: {error}", { error: r.status }));
      blob = await r.blob();
    }
    const objUrl = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = objUrl;
    a.download = path.split("/").pop() || "download";
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(objUrl);
  },
  // Loads a workspace image for the preview sheet, or null when it is larger
  // than maxBytes. The Blob takes `type` from the caller's image allow-list,
  // not the server's guess, so a file that really holds HTML never becomes a
  // same-origin page if its object URL is opened in a tab.
  workspaceImage: async (path: string, type: string, maxBytes: number, signal?: AbortSignal) => {
    if (MOCK) throw new Error(t("Binary file; online preview/editing is not supported."));
    const r = await apiFetch(`/workspace/download?path=${encodeURIComponent(path)}`, { signal });
    if (!r.ok) throw new Error(await errorMessage(r, t("Download failed: {error}", { error: r.status })));
    if (Number(r.headers.get("Content-Length")) > maxBytes) {
      await r.body?.cancel();
      return null;
    }
    const chunks = await readBodyCapped(r, maxBytes);
    return chunks && new Blob(chunks, { type });
  },
  // Loads up to the last maxBytes of a workspace file with a suffix Range
  // request on the download route, or null when the server sent more than
  // that (it ignored the range).
  workspaceTail: async (path: string, maxBytes: number, signal?: AbortSignal) => {
    if (MOCK) throw new Error(t("File too large for online preview/editing."));
    const r = await apiFetch(`/workspace/download?path=${encodeURIComponent(path)}`, {
      signal,
      headers: { Range: `bytes=-${maxBytes}` },
    });
    if (!r.ok) throw new Error(await errorMessage(r, t("Download failed: {error}", { error: r.status })));
    const chunks = await readBodyCapped(r, maxBytes);
    return chunks && new Uint8Array(await new Blob(chunks).arrayBuffer());
  },

  // ---- assets ----
  // Server-side paginated: pass limit/offset, get back the page + full match total.
  assets: (type = "", limit = 50, offset = 0, companyId: number | null = null) =>
    get<{ count: number; total: number; assets: Asset[] }>(
      `/assets?type=${encodeURIComponent(type)}&limit=${limit}&offset=${offset}${companyId != null ? `&company_id=${encodeURIComponent(companyId)}` : ""}`,
    ).then((r) => ({ assets: r?.assets ?? [], total: r?.total ?? r?.count ?? 0 })),
  searchAssets: (dsl: string, type = "", limit = 50, offset = 0, companyId: number | null = null) =>
    get<{ count: number; total: number; assets: Asset[] }>(
      `/assets?dsl=${encodeURIComponent(dsl)}${type ? `&type=${encodeURIComponent(type)}` : ""}&limit=${limit}&offset=${offset}${companyId != null ? `&company_id=${encodeURIComponent(companyId)}` : ""}`,
    ).then((r) => ({ assets: r?.assets ?? [], total: r?.total ?? r?.count ?? 0 })),
  assetCounts: (taskId = "", signal?: AbortSignal, companyId?: number | null) => {
    const filters = new URLSearchParams();
    if (taskId) filters.set("task_id", taskId);
    if (companyId != null) filters.set("company_id", String(companyId));
    return get<Record<string, number>>(`/assets/counts${filters.size ? `?${filters}` : ""}`, signal);
  },
  deleteAssets: (ids: number[]) =>
    http<{ deleted: number }>("/assets", { method: "DELETE", body: JSON.stringify({ ids }) }),
  // task-scoped view of the same endpoint — server-side paginated like `assets`
  taskAssets: (taskId: string, type = "", limit = 50, offset = 0) =>
    get<{ count: number; total: number; assets: Asset[] }>(
      `/assets?task_id=${encodeURIComponent(taskId)}&type=${encodeURIComponent(type)}&limit=${limit}&offset=${offset}`,
    ).then((r) => ({ assets: r?.assets ?? [], total: r?.total ?? r?.count ?? 0 })),
  // DSL search scoped to a task — the backend forces the task_id filter, so it
  // always stays within that task's assets (same DSL grammar as `searchAssets`).
  searchTaskAssets: (taskId: string, dsl: string, type = "", limit = 50, offset = 0) =>
    get<{ count: number; total: number; assets: Asset[] }>(
      `/assets?task_id=${encodeURIComponent(taskId)}&dsl=${encodeURIComponent(dsl)}&type=${encodeURIComponent(type)}&limit=${limit}&offset=${offset}`,
    ).then((r) => ({ assets: r?.assets ?? [], total: r?.total ?? r?.count ?? 0 })),
  attachTaskAssets: (taskId: string, assetIds: number[], sourceSummary: string) =>
    post<TaskAssetMutation>(`/tasks/${taskId}/assets`, {
      asset_ids: assetIds,
      source_summary: sourceSummary,
    }),
  registerTaskAssetScopes: (taskId: string, scope: CompanyScopeRule[]) =>
    post<TaskAssetScopeMutation>(`/tasks/${taskId}/assets`, { scope }),
  detachTaskAsset: (taskId: string, assetId: number) => del<{ detached: number }>(`/tasks/${taskId}/assets/${assetId}`),
  taskIntentAssets: (taskId: string) =>
    get<{ assets: IntentAsset[] }>(`/tasks/${taskId}/intent-assets`).then((r) => arr(r.assets)),

  // ---- companies (company + asset scope; the single source of ownership) ----
  companies: (signal?: AbortSignal) => get<Company[]>("/companies", signal).then(arr),
  createCompany: (name: string, scope: CompanyScopeRule[]) =>
    post<{ id: number; created: boolean; scope_added?: number; scope_invalid?: number; scope_errors?: string[] }>(
      "/companies",
      {
        name,
        scope,
      },
    ),
  addCompanyScope: (id: number, scope: CompanyScopeRule[], reason = "") =>
    post<CompanyScopeMutation>(`/companies/${id}/scope`, {
      scope,
      reason,
    }),
  updateCompanyScope: (id: number, scope: CompanyScopeRule[], reason = "") =>
    post<CompanyScopeMutation>(`/companies/${id}/scope`, {
      scope,
      reason,
      reset: true,
    }),
  deleteCompany: (id: number, deleteAssets = false) =>
    http<{ deleted: number; assets_deleted: number }>(`/companies/${id}`, {
      method: "DELETE",
      body: JSON.stringify({ delete_assets: deleteAssets }),
    }),

  // ---- exploration (per task) ----
  frontier: (task?: string) => get<TaskNode[]>(`/exploration/frontier${tq(task)}`).then(arr),
  findings: (task?: string, company?: string, signal?: AbortSignal) => {
    const p = new URLSearchParams();
    if (task) p.set("task", task);
    if (company) p.set("company", company);
    const qs = p.toString();
    return get<Finding[]>(`/exploration/findings${qs ? `?${qs}` : ""}`, signal).then(arr);
  },
  findingPreview: async (company?: string, signal?: AbortSignal) => {
    const result = await get<{ items: FindingPreview[] }>(`/exploration/findings?${summaryQuery(company)}`, signal);
    if (!Array.isArray(result?.items) || result.items.length > 8 || result.items.some((row) => !row?.finding_id)) {
      throw new Error(t("Unavailable"));
    }
    return result;
  },
  findingsPage: (q: FindingQuery, signal?: AbortSignal) => {
    const p = findingFilterParams(q);
    p.set("page", String(q.page));
    p.set("limit", String(q.pageSize));
    return get<FindingsPage>(`/exploration/findings?${p.toString()}`, signal);
  },
  findingGroups: (q: FindingQuery) => {
    const p = findingFilterParams(q);
    p.set("page", String(q.page));
    p.set("limit", String(q.pageSize));
    return get<FindingGroupsPage>(`/exploration/findings/groups?${p.toString()}`);
  },
  // findingAssetTree fetches the left-side tree of the "by asset" view: only assets with
  // findings and their ancestors, nodes carrying subtree aggregate counts. Not paginated — the tree is a navigation structure, fetched in one go.
  findingAssetTree: (q: Omit<FindingQuery, "page" | "pageSize">) =>
    get<FindingAssetTree>(`/exploration/findings/asset-tree?${findingFilterParams(q).toString()}`),
  findingStats: (company?: string, signal?: AbortSignal) =>
    get<FindingStats>(`/exploration/findings/stats${company ? `?company=${encodeURIComponent(company)}` : ""}`, signal),
  // exportFindings triggers the findings page export and downloads the file. scope=selected
  // sends ids (a finding_id list); scope=filtered sends the current filters (the FindingQuery filter fields); scope=all ignores filters.
  exportFindings: async (opts: {
    format: "md-single" | "md-zip" | "csv" | "json" | "sarif";
    scope: "filtered" | "all" | "selected";
    filters?: Omit<FindingQuery, "page" | "pageSize">;
    ids?: string[];
    lang?: string;
  }) => {
    const p = new URLSearchParams({ format: opts.format, scope: opts.scope });
    if (opts.lang && opts.lang !== "follow") {
      p.set("lang", opts.lang);
    }
    if (opts.scope === "selected") {
      p.set("ids", (opts.ids ?? []).join(","));
    } else if (opts.scope === "filtered" && opts.filters) {
      for (const [k, v] of findingFilterParams(opts.filters)) p.set(k, v);
    }
    const r = await apiFetch(`/exploration/findings/export?${p.toString()}`);
    if (!r.ok) throw new Error(t("Export failed: {error}", { error: r.status }));
    const blob = await r.blob();
    // Prefer the backend's Content-Disposition for the filename; fall back to a default name.
    const disp = r.headers.get("Content-Disposition") ?? "";
    const m = disp.match(/filename="?([^"]+)"?/);
    const filename = m?.[1] ?? `findings-export`;
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  },
  getFinding: (id: string, contextTaskId?: string) =>
    get<Finding>(
      `/exploration/findings/${id}${contextTaskId ? `?context_task=${encodeURIComponent(contextTaskId)}` : ""}`,
    ),
  findingTraffic: (id: string, contextTask?: string) =>
    get<FindingTraffic>(
      `/exploration/findings/${id}/traffic${contextTask ? `?context_task=${encodeURIComponent(contextTask)}` : ""}`,
    ),
  bindFindingTraffic: (id: string, traffic_refs: TrafficEvidenceRef[], contextTask?: string) =>
    post<FindingTraffic>(
      `/exploration/findings/${id}/traffic${contextTask ? `?context_task=${encodeURIComponent(contextTask)}` : ""}`,
      { traffic_refs },
    ),
  editFindingTraffic: (
    id: string,
    bindingId: string,
    version: number,
    fields: { role: TrafficEvidenceRole; note: string },
    contextTask?: string,
  ) =>
    patch<FindingTraffic>(
      `/exploration/findings/${id}/traffic/${bindingId}${contextTask ? `?context_task=${encodeURIComponent(contextTask)}` : ""}`,
      { version, ...fields },
    ),
  removeFindingTraffic: (id: string, bindingId: string, version: number, contextTask?: string) =>
    del<FindingTraffic>(
      `/exploration/findings/${id}/traffic/${bindingId}${contextTask ? `?context_task=${encodeURIComponent(contextTask)}` : ""}`,
      { version },
    ),
  orderFindingTraffic: (id: string, binding_ids: string[], version: number, contextTask?: string) =>
    http<FindingTraffic>(
      `/exploration/findings/${id}/traffic/order${contextTask ? `?context_task=${encodeURIComponent(contextTask)}` : ""}`,
      { method: "PUT", body: JSON.stringify({ binding_ids, version }) },
    ),
  findingTrafficDetail: (id: string, bindingId: string, contextTask?: string) =>
    get<FindingTrafficDetail>(
      `/exploration/findings/${id}/traffic/${bindingId}${contextTask ? `?context_task=${encodeURIComponent(contextTask)}` : ""}`,
    ),
  findingTrafficBody: (
    id: string,
    bindingId: string,
    side: "request" | "response",
    offset: number,
    contextTask?: string,
  ) =>
    get<EvidenceBodyPreview>(
      `/exploration/findings/${id}/traffic/${bindingId}/body?side=${side}&offset=${offset}${contextTask ? `&context_task=${encodeURIComponent(contextTask)}` : ""}`,
    ),
  downloadFindingTrafficBody: async (
    id: string,
    bindingId: string,
    side: "request" | "response",
    contextTask?: string,
  ) => {
    const response = await apiFetch(
      `/exploration/findings/${id}/traffic/${bindingId}/body?side=${side}&download=1${contextTask ? `&context_task=${encodeURIComponent(contextTask)}` : ""}`,
    );
    if (!response.ok) {
      const error = await response.json().catch(() => ({ error: t("Download failed") }));
      throw new Error(error.error ?? t("Download failed"));
    }
    const blob = await response.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `evidence-${bindingId}-${side}.bin`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  },
  // Weakness lineage: the subgraph (nodes + edges) from the weakness node back to the task's initial node.
  findingLineage: (id: string) => get<{ nodes: TaskNode[]; edges: Edge[] }>(`/exploration/findings/${id}/lineage`),
  setFindingStatus: (id: string, status: FindingStatus) => patch<Finding>(`/exploration/findings/${id}`, { status }),
  setFindingReportState: (id: string, report_state: FindingReportState) =>
    patch<Finding>(`/exploration/findings/${id}`, { report_state }),
  // Bulk triage: one transaction server-side, with a per-id result. Unknown ids
  // come back as found=false instead of failing the whole batch.
  bulkSetFindingStatus: (ids: string[], status: FindingStatus) =>
    post<{ updated: number; missing: number; results: { id: number; found: boolean; changed: boolean }[] }>(
      "/exploration/findings/bulk-status",
      { ids: ids.map(Number), status },
    ),
  bulkSetFindingReportState: (ids: string[], report_state: FindingReportState) =>
    post<{ updated: number; missing: number; results: { id: number; found: boolean; changed: boolean }[] }>(
      "/exploration/findings/bulk-report-state",
      { ids: ids.map(Number), report_state },
    ),
  setFindingSeverity: (id: string, severity: Severity) => patch<Finding>(`/exploration/findings/${id}`, { severity }),
  // Save a weakness's name/class/severity in one call (inline edit in the findings list); only present fields are sent.
  updateFinding: (
    id: string,
    fields: {
      name?: string;
      vulnclass?: string;
      severity?: Severity;
      status?: FindingStatus;
      report_state?: FindingReportState;
    },
  ) => patch<Finding>(`/exploration/findings/${id}`, fields),
  // Delete a weakness: removes the findings record + the source exploration node (gone from the findings list, the task findings tab, and the exploration graph together).
  deleteFinding: (id: string) => del<{ deleted: boolean; id: number }>(`/exploration/findings/${id}`),
  findingRetests: (id: string) =>
    get<{ retests: FindingRetest[] }>(`/exploration/findings/${encodeURIComponent(id)}/retests`).then((r) =>
      arr(r.retests),
    ),
  activeFindingRetests: () =>
    get<{ retests: ActiveFindingRetest[] }>("/exploration/findings/retests/active").then((r) => arr(r.retests)),
  startFindingRetest: (id: string, notes: string) =>
    post<{ retest: FindingRetest; created: boolean }>(`/exploration/findings/${encodeURIComponent(id)}/retests`, {
      notes,
    }),
  deepenFinding: (id: string, input: string | DeepenFindingInput) =>
    post<FindingDeepenResponse>(
      `/exploration/findings/${encodeURIComponent(id)}/deepen`,
      typeof input === "string" ? { description: input } : input,
    ),
  intents: (task?: string) => get<TaskNode[]>(`/exploration/intents${tq(task)}`).then(arr),
  tokenStats: (task?: string) =>
    get<{ workers: TokenUsage[]; sessions: SessionTokenUsage[]; total: TokenTotal }>(
      `/exploration/tokens${tq(task)}`,
    ).then((r) => ({
      workers: arr(r.workers),
      sessions: arr(r.sessions),
      total: r.total,
    })),
  tokenDaily: (days = 30) => get<DailyTokenBucket[]>(`/tokens/daily?days=${days}`).then(arr),
  conversationTokens: () =>
    get<ConvTokenSummary[]>("/tokens/conversations")
      .then(arr)
      .catch(() => [] as ConvTokenSummary[]),
  explorationGraph: (task?: string) => get<{ nodes: TaskNode[]; edges: Edge[] }>(`/exploration/graph${tq(task)}`),
  // Broadcast board: exploration nodes paginated by creation order on the server (newest first by default).
  explorationNodes: (task: string, query: ExplorationNodeQuery = {}) => {
    const q = new URLSearchParams();
    if (task) q.set("task", task);
    q.set("page", String(query.page ?? 1));
    q.set("size", String(query.size ?? 20));
    if (query.kinds?.length) q.set("kind", query.kinds.join(","));
    if (query.states?.length) q.set("state", query.states.join(","));
    if (query.q?.trim()) q.set("q", query.q.trim());
    if (query.order === "asc") q.set("order", "asc");
    return get<ExplorationNodePage>(`/exploration/nodes?${q.toString()}`).then((r) => ({
      items: arr(r.items),
      total: r.total ?? 0,
      page: r.page ?? 1,
      size: r.size ?? query.size ?? 20,
      edges: arr(r.edges),
      refs: r.refs ?? {},
      assets: r.assets ?? {},
    }));
  },
  activity: (task?: string, opts?: { intent?: string; since?: number; limit?: number }, signal?: AbortSignal) => {
    const q = new URLSearchParams();
    if (task) q.set("task", task);
    if (opts?.intent) q.set("intent", opts.intent);
    if (opts?.since) q.set("since", String(opts.since));
    if (opts?.limit) q.set("limit", String(opts.limit));
    return get<{ items: Activity[]; cursor: number }>(`/exploration/activity?${q.toString()}`, signal).then((r) => ({
      items: arr(r.items),
      cursor: r.cursor ?? 0,
    }));
  },
  activityDetail: (id: number, task?: string) => get<{ detail: string }>(`/exploration/activity/${id}${tq(task)}`),
  // Reverse-paginated session history. session = "main" | "plan" | "intent:<id>".
  // before=0 → latest page; before=<id> → the older page ending before that id.
  // snapshotCursor is the TASK-level max id at query time — open the task SSE at
  // since=snapshotCursor so history (id≤cursor) and the live tail (id>cursor) meet
  // gap-free. hasMore = still-older steps exist (drives scroll-up loading).
  activityHistory: (task: string, session: string, before = 0, limit = 200) => {
    const q = new URLSearchParams({ session, limit: String(limit) });
    if (task) q.set("task", task);
    if (before > 0) q.set("before", String(before));
    return get<{ items: Activity[]; snapshot_cursor: number; earliest_cursor: number; has_more: boolean }>(
      `/exploration/activity/history?${q.toString()}`,
    ).then((r) => ({
      items: arr(r.items),
      snapshotCursor: r.snapshot_cursor ?? 0,
      earliestCursor: r.earliest_cursor ?? 0,
      hasMore: !!r.has_more,
    }));
  },
  // Paged worker (intent) session list — reaches past the legacy fixed 300 cap.
  // before=0 → newest page; before=<id> → older page. has_more = older intents exist.
  intentsPage: (task: string, before = 0, limit = 300) => {
    const q = new URLSearchParams({ limit: String(limit) });
    if (task) q.set("task", task);
    q.set("before", String(before > 0 ? before : 0));
    q.set("page", "1"); // marker so the backend returns the paged {items,has_more} shape
    return get<{ items: TaskNode[]; has_more: boolean }>(`/exploration/intents?${q.toString()}`).then((r) => ({
      items: arr(r.items),
      hasMore: !!r.has_more,
    }));
  },

  // Main-agent conversation segments of a task. Each segment is a resettable session
  // (clean transcript/context) over the same task; `current` is the writable one.
  mainSessions: (task: string) =>
    get<{ sessions: { seq: number; created_at: string }[]; current: number }>(
      `/exploration/main-sessions${tq(task)}`,
    ).then((r) => ({ sessions: arr(r.sessions), current: r.current ?? 0 })),
  // Start a fresh main-agent session segment (does not touch the task's graph/assets/goal).
  newMainSession: (task: string, handoff = false) =>
    post<{
      seq: number;
      created_at: string;
      current: number;
      handoff?: { from_segment: number; summary: string; suggested_prompt: string };
    }>(`/exploration/main-session/new${tq(task)}${handoff ? (task ? "&" : "?") + "handoff=1" : ""}`),

  // ---- traffic / audit / report / chat ----
  audit: (task?: string) => get<Audit>(`/audit${tq(task)}`),
  traffic: (
    page = 0,
    size = 100,
    host = "",
    method = "",
    q = "",
    opts: {
      body?: string;
      path?: string;
      status?: string;
      rewritten?: string;
      respMin?: string;
      respMax?: string;
      sort?: string;
      order?: string;
      company?: number | null;
    } = {},
    signal?: AbortSignal,
  ) =>
    get<TrafficResp>(
      `/traffic?page=${page}&size=${size}` +
        (host ? `&host=${encodeURIComponent(host)}` : "") +
        (method && method !== "all" ? `&method=${encodeURIComponent(method)}` : "") +
        (q ? `&q=${encodeURIComponent(q)}` : "") +
        (opts.body ? `&body=${encodeURIComponent(opts.body)}` : "") +
        (opts.path ? `&path=${encodeURIComponent(opts.path)}` : "") +
        (opts.status && opts.status !== "all" ? `&status=${encodeURIComponent(opts.status)}` : "") +
        (opts.rewritten && opts.rewritten !== "all" ? `&rewritten=${encodeURIComponent(opts.rewritten)}` : "") +
        (opts.respMin ? `&resp_min=${encodeURIComponent(opts.respMin)}` : "") +
        (opts.respMax ? `&resp_max=${encodeURIComponent(opts.respMax)}` : "") +
        (opts.sort ? `&sort=${encodeURIComponent(opts.sort)}` : "") +
        (opts.order ? `&order=${encodeURIComponent(opts.order)}` : "") +
        (opts.company ? `&company=${opts.company}` : ""),
      signal,
    ),
  trafficExchange: (id: string) => get<TrafficDetail>(`/traffic/exchange?id=${encodeURIComponent(id)}`),
  // One page of a WebSocket/SSE exchange's messages, in order.
  trafficStream: (id: string, offset = 0, limit = 50, direction: TrafficStreamDirection = "") =>
    get<TrafficStreamPage>(
      `/traffic/stream?exchange=${encodeURIComponent(id)}&offset=${offset}&limit=${limit}${direction ? `&direction=${direction}` : ""}`,
    ),
  // Raw bytes of one stored blob (a full message payload or an oversized body).
  // The JSON-only `get` cannot carry binary, hence the direct fetch.
  trafficBlob: async (hash: string) => {
    if (MOCK) throw new Error(t("Blob download is not available in mock mode"));
    const r = await apiFetch(`/traffic/blob?hash=${encodeURIComponent(hash)}`);
    if (!r.ok) throw new Error(t("Blob download failed: {error}", { error: r.status }));
    return new Uint8Array(await r.arrayBuffer());
  },
  // Re-sends an edited request through the proxy (bypasses capture rewrite rules
  // unless req.apply_rules is true). Errors carry the HTTP status (ApiError):
  // 413 body too large, 502 proxy/upstream, 503 capture off, 504 timeout.
  trafficReplay: async (req: TrafficReplayRequest) => {
    if (MOCK) throw new Error(t("Replay is not available in mock mode"));
    return post<TrafficReplayResult>(`/traffic/replay`, {
      ...req,
      apply_rules: Boolean(req.apply_rules),
    });
  },
  // Imports a raw HAR 1.2 JSON document into the traffic store.
  trafficImportHAR: async (rawJSON: string): Promise<TrafficHARImportResult> => {
    if (MOCK) throw new Error(t("HAR import is not available in mock mode"));
    return http<TrafficHARImportResult>(`/traffic/import/har`, {
      method: "POST",
      body: rawJSON,
    });
  },
  // Exports filtered traffic as a HAR 1.2 file download and returns truncation metadata.
  trafficExportHAR: async (
    opts: {
      host?: string;
      method?: string;
      q?: string;
      body?: string;
      path?: string;
      status?: string;
      rewritten?: string;
      respMin?: string;
      respMax?: string;
    } = {},
  ): Promise<TrafficHARExportMeta> => {
    if (MOCK) throw new Error(t("HAR export is not available in mock mode"));
    const qs = new URLSearchParams();
    if (opts.host) qs.set("host", opts.host);
    if (opts.method && opts.method !== "all") qs.set("method", opts.method);
    if (opts.q) qs.set("q", opts.q);
    if (opts.body) qs.set("body", opts.body);
    if (opts.path) qs.set("path", opts.path);
    if (opts.status && opts.status !== "all") qs.set("status", opts.status);
    if (opts.rewritten && opts.rewritten !== "all") qs.set("rewritten", opts.rewritten);
    if (opts.respMin) qs.set("resp_min", opts.respMin);
    if (opts.respMax) qs.set("resp_max", opts.respMax);
    const suffix = qs.toString();
    const r = await apiFetch(`/traffic/export/har${suffix ? `?${suffix}` : ""}`);
    if (!r.ok) {
      let msg = String(r.status);
      try {
        const payload = (await r.json()) as { error?: unknown };
        if (typeof payload.error === "string" && payload.error.trim()) msg = payload.error.trim();
      } catch {
        // Keep status fallback.
      }
      throw new ApiError(t("HAR export failed: {error}", { error: msg }), r.status);
    }
    const blob = await r.blob();
    const exported = Number(r.headers.get("X-SAFEGUARD-HAR-Exported") ?? "0") || 0;
    const matched = Number(r.headers.get("X-SAFEGUARD-HAR-Matched") ?? "0") || 0;
    const truncated = r.headers.get("X-SAFEGUARD-HAR-Truncated") === "true";
    const truncatedReason = r.headers.get("X-SAFEGUARD-HAR-Truncated-Reason") ?? undefined;
    const objectUrl = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = objectUrl;
    a.download = "safeguard-traffic.har";
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(objectUrl);
    return { exported, matched, truncated, truncatedReason };
  },
  trafficHosts: () => get<{ hosts: TrafficHost[] }>(`/traffic/hosts`),
  trafficDeleteHost: (host: string) => del<{ deleted: number }>(`/traffic?host=${encodeURIComponent(host)}`),
  trafficDeleteHosts: (hosts: string[]) => del<{ deleted: number }>(`/traffic/hosts`, { hosts }),
  // Purges every exchange and compacts the index; `reclaimed` is the bytes of
  // index handed back to the filesystem. Evidence bound to findings is kept.
  trafficDeleteAll: () => del<{ deleted: number; reclaimed: number }>(`/traffic/all`),

  // ---- capture-proxy constrained Go tampering hooks (P4.2, admin-only) ----
  trafficHooks: () => get<TamperHooksListResp>(`/traffic/hooks`),
  createTrafficHook: (body: TamperHookInput) => post<TamperHook>(`/traffic/hooks`, { ...body, enabled: false }),
  updateTrafficHook: (id: number, body: TamperHookInput) => put<TamperHook>(`/traffic/hooks/${id}`, body),
  deleteTrafficHook: (id: number) => del<{ deleted: boolean }>(`/traffic/hooks/${id}`),
  toggleTrafficHook: (id: number, enabled: boolean) => post<TamperHook>(`/traffic/hooks/${id}/toggle`, { enabled }),
  trafficHookVersions: (id: number) => get<{ versions: TamperHookVersion[] }>(`/traffic/hooks/${id}/versions`),
  rollbackTrafficHook: (id: number, version: number) => post<TamperHook>(`/traffic/hooks/${id}/rollback`, { version }),
  dryRunTrafficHook: (body: TamperDryRunRequest) => post<TamperDryRunResult>(`/traffic/hooks/dry-run`, body),

  // ---- app settings (runtime toggles) ----
  dnslogSettings: () =>
    get<{ enabled: boolean; server: string; domain: string; token_set: boolean }>(`/settings/dnslog`),
  setDNSLogSettings: (value: { enabled: boolean; server: string; domain: string; token?: string }) =>
    put<{ enabled: boolean; server: string; domain: string; token_set: boolean }>(`/settings/dnslog`, value),
  testDNSLog: () => post<{ ok: boolean }>(`/settings/dnslog/test`, {}),
  settings: (signal?: AbortSignal) => get<Settings>(`/settings`, signal),
  dispatchSettings: (signal?: AbortSignal) => get<Partial<Settings>>("/settings?dispatch=1", signal),
  inspectDispatch: (signal?: AbortSignal) => get<unknown>("/settings?dispatch=repair", signal),
  repairDispatch: async (revision: string, values: DispatchValues) => {
    if (!isDispatchRevision(revision)) throw new Error(t("Refresh and try again"));
    return http<Partial<Settings>>("/settings?dispatch=repair", {
      method: "PUT",
      headers: { "If-Match": JSON.stringify(revision) },
      body: JSON.stringify(values),
    });
  },
  setSettings: (patch: Partial<Settings>) => put<Settings>(`/settings`, patch),
  systemMetrics: (signal?: AbortSignal) => get<SystemMetrics>(`/system/metrics`, signal),
  systemTraces: (limit = 100) => get<SystemTracesResponse>(`/system/traces?limit=${limit}`),
  noiseStatus: () => get<import("@/lib/types").NoiseStatus>(`/settings/noise`),
  // Run a real "test" search with the given (or saved) config to verify it works.
  testWebSearch: (patch: {
    web_search_backend?: string;
    web_search_proxy?: string;
    brave_search_api_key?: string;
    tavily_search_api_key?: string;
    keenable_search_api_key?: string;
  }) => post<{ ok: boolean; error?: string; count?: number; backend?: string }>(`/settings/web-search/test`, patch),
  testShodan: (patch: { shodan_api_key?: string; shodan_proxy?: string }) =>
    post<import("@/lib/types").ShodanTestResult>(`/settings/shodan/test`, patch),
  // Fetch a public endpoint through the given (or, when masked, the saved) global proxy. Saves nothing.
  testGlobalProxy: (global_proxy: string) =>
    post<{ ok: boolean; error?: string; latency_ms?: number; ip?: string }>(`/settings/global-proxy/test`, {
      global_proxy,
    }),

  // ---- proxy pool (multi-IP egress pool & rotation) ----
  proxyPool: () => get<{ entries: ProxyPoolEntry[] }>(`/proxy-pool`),
  createProxyPoolEntry: (body: { label: string; address: string; enabled?: boolean }) =>
    post<ProxyPoolEntry>(`/proxy-pool`, body),
  updateProxyPoolEntry: (id: number, body: { label?: string; address?: string; enabled?: boolean }) =>
    patch<ProxyPoolEntry>(`/proxy-pool/${id}`, body),
  deleteProxyPoolEntry: (id: number) => del<{ deleted: number }>(`/proxy-pool/${id}`),
  activateProxyPoolEntry: (id: number) => post<ProxyPoolEntry>(`/proxy-pool/${id}/activate`),
  checkProxyPoolEntry: (id: number) => post<ProxyPoolCheckResult>(`/proxy-pool/${id}/check`),
  checkAllProxyPoolEntries: () => post<ProxyPoolCheckAllResult>(`/proxy-pool/check-all`),
  rotateProxyPool: () => post<ProxyPoolRotateResult>(`/proxy-pool/rotate`),

  // ---- Weakness IM push ----
  // Channels are multi-instance resources (several bots of the same kind, each with its own
  // filter rules), so they form their own group instead of the flat settings key/value store.
  notifyMeta: () => get<NotificationMeta>(`/notify/meta`),
  notifyChannels: () => get<{ channels: NotificationChannel[] }>(`/notify/channels`).then((r) => arr(r.channels)),
  notifyCreateChannel: (payload: {
    name: string;
    kind: string;
    enabled?: boolean;
    mode?: string;
    config: Record<string, unknown>;
    filter?: NotificationFilter;
    rate_per_min?: number;
  }) => post<{ id: number }>(`/notify/channels`, payload),
  // PATCH semantics: submit only the fields to change. Passing a masked config value back as-is means "keep the current value".
  notifyUpdateChannel: (
    id: number,
    payload: {
      name?: string;
      kind?: string;
      enabled?: boolean;
      mode?: string;
      config?: Record<string, unknown>;
      filter?: NotificationFilter;
      rate_per_min?: number;
    },
    revision: string,
  ) =>
    http<{ id: number }>(`/notify/channels/${id}`, {
      method: "PATCH",
      headers: channelHeaders(revision),
      body: JSON.stringify(payload),
    }),
  notifyDeleteChannel: (id: number, revision: string) =>
    http<{ ok: boolean }>(`/notify/channels/${id}`, {
      method: "DELETE",
      headers: channelHeaders(revision),
    }),
  notifyTestChannel: (id: number, revision: string) =>
    http<{ ok: boolean; latency_ms: number }>(`/notify/channels/${id}/test`, {
      method: "POST",
      headers: channelHeaders(revision),
    }),
  notifyDeliveries: (
    q: { channelId?: number; state?: string; page?: number; pageSize?: number } = {},
    signal?: AbortSignal,
  ) => {
    const p = new URLSearchParams();
    if (q.channelId) p.set("channel_id", String(q.channelId));
    if (q.state === "pending_review") p.set("pending_review", "true");
    else if (q.state) p.set("state", q.state);
    p.set("page", String(q.page ?? 1));
    p.set("page_size", String(q.pageSize ?? 50));
    return get<{ deliveries: NotificationDelivery[]; total: number; page: number; page_size: number }>(
      `/notify/deliveries?${p.toString()}`,
      signal,
    ).then((r) => ({ ...r, deliveries: arr(r.deliveries) }));
  },
  notifyReviewDelivery: (id: number, revision: string, decision: "closed" | "received", reason: string) => {
    if (!validDeliveryRevision(revision)) throw new Error(t("Refresh and try again"));
    const { text, valid } = reviewReason(reason);
    if (!valid) throw new Error(t("Review reason"));
    return http<{ ok: boolean }>(`/notify/deliveries/${id}/review`, {
      method: "POST",
      headers: { "If-Match": JSON.stringify(revision) },
      body: JSON.stringify({ decision, reason: text }),
    });
  },
  notifyRetryDelivery: (id: number) => post<{ ok: boolean }>(`/notify/deliveries/${id}/retry`),

  // ---- Inbound chat bridge ----
  // One bridge per chat app kind. PUT semantics: omitted fields keep their stored value, and a masked
  // config value sent back as-is keeps the stored secret.
  chatBridges: () => get<ChatBridge[]>(`/chat-bridges`).then(arr),
  chatBridgeSave: (
    kind: string,
    payload: {
      enabled?: boolean;
      config?: Record<string, unknown>;
      allowed_chats?: string[];
      allowed_users?: string[];
      share_text?: boolean;
    },
  ) => put<ChatBridge>(`/chat-bridges/${encodeURIComponent(kind)}`, payload),
  // Asks the chat app which bot the stored token belongs to; sends no message.
  chatBridgeTest: (kind: string) =>
    post<{ ok: boolean; bot: ChatBridgeIdentity; latency_ms: number }>(
      `/chat-bridges/${encodeURIComponent(kind)}/test`,
    ),
  report: async (task?: string, lang?: string) => {
    if (MOCK) return mockReport(task);
    const sp = new URLSearchParams();
    if (task) sp.set("task", task);
    if (lang && lang !== "follow") sp.set("lang", lang);
    const qs = sp.toString();
    const r = await apiFetch(`/report${qs ? `?${qs}` : ""}`);
    if (!r.ok) throw new Error(t("Report failed: {error}", { error: r.status }));
    return r.text();
  },
  chatMentions: (kind: string, query: string, signal?: AbortSignal, cursor = "") =>
    http<{ items: ChatMention[]; next_cursor?: string }>(
      `/chat/mentions?${new URLSearchParams({ kind, q: query, cursor })}`,
      { signal },
    ),
  chat: (message: string, task?: string, attachments?: ChatAttachment[], seg?: number) =>
    post<{ reply: string; mode: string }>(`/chat${tq(task)}`, { message, attachments, seg }),
  chatStatus: (taskId: string) => get<{ running: boolean }>(`/tasks/${taskId}/chat/status`),
  // Option 1, file upload: lands in the session/task working directory uploads/, returning a relative path the agent can Read.
  chatUpload: async (scope: "task" | "session" | "staging", id: string, files: File[]) => {
    const totalSize = files.reduce((total, file) => total + file.size, 0);
    if (totalSize > MAX_CHAT_UPLOAD_BYTES) {
      throw new Error(t("Files exceed the 512 MiB upload limit (combined size)."));
    }
    if (MOCK)
      return {
        attachments: files.map((f) => ({
          name: f.name,
          path: `uploads/${f.name}`,
          size: f.size,
          abs: `/mock/${f.name}`,
        })),
      };
    const fd = new FormData();
    for (const f of files) fd.append("file", f);
    const r = await apiFetch(`/chat/upload?scope=${scope}&id=${encodeURIComponent(id)}`, {
      method: "POST",
      body: fd,
    });
    if (!r.ok) throw new Error(t("Upload failed: {error}", { error: `${r.status} ${await r.text()}` }));
    return r.json() as Promise<{ attachments: ChatAttachment[] }>;
  },
  stopChat: (taskId: string) => post<{ status: string }>(`/tasks/${taskId}/chat/stop`, {}),
  gc: (ttl = 86400) => post<{ removed: number }>(`/gc?ttl=${ttl}`, {}),

  // ---- LLM ----
  getLLM: () =>
    get<{
      configured: boolean;
      provider: string;
      model: string;
      base_url: string;
      proxy?: string;
      key_set: boolean;
      rate_per_second?: number;
      rate_per_minute?: number;
      context_window_k?: number;
      thinking_type?: string;
      reasoning_effort?: string;
    }>("/llm"),
  setLLM: (
    provider: string,
    model: string,
    base_url: string,
    api_key: string,
    rate_per_second = 0,
    rate_per_minute = 0,
    proxy = "",
    context_window_k = 0,
  ) => post("/llm", { provider, model, base_url, proxy, api_key, rate_per_second, rate_per_minute, context_window_k }),
  testLLM: (
    provider: string,
    model: string,
    base_url: string,
    api_key: string,
    proxy = "",
    thinking_type = "",
    reasoning_effort = "",
    profile_id?: number,
    streaming = true, // test with the profile's real streaming mode so "streaming works, non-streaming does not" never leaks into conversations
    session_header_key?: string, // omitted keeps the saved setting; explicit empty disables a legacy custom header
    user_agent = "", // non-empty = the test overrides the User-Agent header with this value
    custom_headers = "",
    max_tokens_field?: string, // ""=max_tokens | "max_completion_tokens"; omitted = the stored profile's choice
    affinity?: Pick<LLMProfile, "session_header_mode" | "session_recovery_mode" | "prompt_cache_key_mode">,
  ) =>
    // reply = the model's actual reply (truncated); the backend marks a profile that replies with nothing as failed
    post<{
      ok: boolean;
      error?: string;
      latency_ms?: number;
      model?: string;
      reply?: string;
      policy?: { platform: string; session_header: string; prompt_cache_key: boolean; recover_session: boolean };
    }>("/llm/test", {
      provider,
      model,
      base_url,
      proxy,
      api_key,
      thinking_type,
      reasoning_effort,
      profile_id,
      streaming,
      session_header_key,
      user_agent,
      custom_headers,
      max_tokens_field,
      ...affinity,
    }),
  llmProfiles: (signal?: AbortSignal) =>
    get<{ profiles: LLMProfile[] }>("/llm/profiles", signal).then((r) => arr(r.profiles)),
  saveLLMProfile: (p: {
    id?: number; // omit/0 = create; set = update that profile
    name: string;
    format: string;
    model: string;
    base_url?: string;
    proxy?: string;
    api_key?: string; // blank on update keeps the existing key
    rate_per_second?: number;
    rate_per_minute?: number;
    context_window_k?: number;
    // Cost ledger, EUR per 1M tokens; 0 = unset. Sent on every save, which rewrites all four.
    price_input_per_m?: number;
    price_output_per_m?: number;
    price_cache_read_per_m?: number;
    price_cache_write_per_m?: number;
    thinking_type?: string; // ""(not sent)|"disabled"|"enabled"
    reasoning_effort?: string; // ""(not sent)|"low"|"medium"|"high"|"xhigh"|"max"
    priority?: number; // pool order position; higher is used first
    pool_exclude?: boolean; // true = not a failover destination
    streaming?: boolean; // true (default) = streaming | false = non-streaming
    max_tokens?: number; // output cap per reply; 0 = not sent, the server default decides
    max_tokens_field?: string; // ""=max_tokens (default) | "max_completion_tokens" (openai format only)
    session_header_mode?: LLMProfile["session_header_mode"];
    session_recovery_mode?: LLMProfile["session_recovery_mode"];
    prompt_cache_key_mode?: LLMProfile["prompt_cache_key_mode"];
    session_header_key?: string; // custom name; mode selects automatic/custom/off, legacy explicit empty disables
    user_agent?: string; // non-empty = override the User-Agent header on every request; "" = keep the default UA
    custom_headers?: string; // static Bedrock gateway headers; values are write-only
    clear_custom_headers?: boolean;
    retry?: LLMRetryOverride; // this profile's retry override; all zeros = follow the global retry policy
  }) => post<{ id: number }>("/llm/profiles", p),
  deleteLLMProfile: (id: string) => del<{ deleted: number }>(`/llm/profiles/${id}`),
  activateLLMProfile: (id: string) => post<{ ok: boolean }>("/llm/profiles/active", { id: Number(id) }),
  // The pool chain's actual order + each profile's breaker state.
  llmPool: () => get<LLMPoolStatus>("/llm/pool"),
  // Clear the breaker so the next call retries this profile immediately; no id = clear all.
  resetLLMPool: (id?: string) => post<LLMPoolStatus>("/llm/pool/reset", { id: id ? Number(id) : 0 }),
  // Global retry policy (count + interval for each of the five layers). All zeros = built-in defaults everywhere.
  llmRetryPolicy: () => get<LLMRetryPolicy>("/llm/retry-policy"),
  saveLLMRetryPolicy: (p: LLMRetryPolicy) => post<LLMRetryPolicy>("/llm/retry-policy", p),
  fetchLLMModels: (provider: string, base_url: string, api_key: string, proxy = "", profile_id?: number) =>
    post<{ ok: boolean; error?: string; models?: string[] }>("/llm/models", {
      provider,
      base_url,
      api_key,
      proxy,
      profile_id,
    }),

  // ---- agents ----
  agents: () => get<{ agents: Agent[] }>("/agents").then((r) => arr(r.agents)),
  getAgent: (key: string) => get<AgentDetail>(`/agents/${key}`),
  createAgent: (key: string, name: string, description = "") => post<Agent>("/agents", { key, name, description }),
  updateAgent: (key: string, name: string, description = "") =>
    patch<{ ok: boolean }>(`/agents/${key}`, { name, description }),
  deleteAgent: (key: string) => del<{ deleted: string }>(`/agents/${key}`),

  // ---- batch operations ----
  operationActions: () =>
    get<{
      actions: {
        entity: string;
        action: string;
        key: string;
        label: string;
        risk: string;
        reversible: boolean;
        destructive: boolean;
      }[];
    }>("/operations/actions").then((r) => arr(r.actions)),
  operationPreview: (req: OperationRequest) => post<OperationPreview>("/operations/preview", req),
  createOperation: (req: OperationRequest) =>
    post<{ operation: Operation }>("/operations", req).then((r) => r.operation),
  operations: (params: { limit?: number; before?: number } = {}) => {
    const q = new URLSearchParams();
    if (params.limit) q.set("limit", String(params.limit));
    if (params.before) q.set("before", String(params.before));
    return get<{ items: Operation[] }>(`/operations?${q.toString()}`).then((r) => arr(r.items));
  },
  operation: (id: number) => get<Operation>(`/operations/${id}`),
  operationItems: (id: number, params: { status?: string; before?: number; limit?: number } = {}) => {
    const q = new URLSearchParams();
    if (params.status) q.set("status", params.status);
    if (params.before) q.set("before", String(params.before));
    if (params.limit) q.set("limit", String(params.limit));
    return get<{ items: OperationItem[] }>(`/operations/${id}/items?${q.toString()}`).then((r) => arr(r.items));
  },
  retryOperation: (id: number) => post<{ retried: number; operation: Operation }>(`/operations/${id}/retry-failed`, {}),
  cancelOperation: (id: number) => post<{ status: string }>(`/operations/${id}/cancel`, {}),
  undoOperation: (id: number) =>
    post<{ undone: number; failed: number; errors: string[] }>(`/operations/${id}/undo`, {}),
  operationExportUrl: (id: number, status?: string) =>
    `/api/operations/${id}/export${status ? `?status=${encodeURIComponent(status)}` : ""}`,
  downloadOperation: (id: number, status?: string) =>
    downloadAuthed(
      `/operations/${id}/export${status ? `?status=${encodeURIComponent(status)}` : ""}`,
      `operation-${id}.csv`,
    ),
  planOperation: (input: { utterance: string; context?: Record<string, unknown>; llm_profile_id?: number }) =>
    post<OperationPlanResponse>("/operations/plan", input),
  executePlan: (input: { plan_token: string; idempotency_key?: string; force?: boolean }) =>
    post<{ operation: Operation }>("/operations/execute", input).then((r) => r.operation),
  resolveSelection: (input: { entity: string; filter?: Record<string, unknown>; params?: Record<string, unknown> }) =>
    post<{ total: number; ids: string[]; truncated: boolean }>("/selection/resolve", input),

  // ---- conversations (chat page) ----
  conversations: () => get<{ conversations: Conversation[] }>("/conversations").then((r) => arr(r.conversations)),
  conversationsPage: (
    params: {
      q?: string;
      agent?: string;
      view?: string;
      outcome?: string;
      tag?: string;
      linked?: string;
      sort?: string;
      cursor?: string;
      limit?: number;
    } = {},
  ) => {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(params)) {
      if (v !== undefined && v !== null && v !== "") q.set(k, String(v));
    }
    return get<ConversationPageResponse>(`/conversations?${q.toString()}`).then((r) => ({
      ...r,
      conversations: arr(r.conversations),
      items: arr(r.items ?? r.conversations),
    }));
  },
  conversationChanges: (since: string) =>
    get<{ items: Conversation[]; server_time: string }>(
      `/conversations/changes?since=${encodeURIComponent(since)}`,
    ).then((r) => ({ items: arr(r.items), server_time: r.server_time ?? "" })),
  conversationRunning: () => get<{ ids: number[] }>("/conversations/running").then((r) => r.ids ?? []),
  markConversationRead: (id: number, activityId = 0) =>
    post<{ ok: boolean }>("/conversations/read", { id, activity_id: activityId }),
  batchConversations: (input: {
    action: string;
    ids?: number[];
    scope?: { mode: "ids" | "filter"; ids?: string[]; filter?: Record<string, unknown>; excluded?: string[] };
    filter?: Record<string, unknown>;
    params?: Record<string, unknown>;
  }) =>
    post<{ items: { id: number; ok: boolean; error?: string }[]; action: string; matched: number }>(
      "/conversations/batch",
      input,
    ),
  forkConversation: (id: number, input: { activity_id?: number; title?: string; agent_key?: string; label?: string }) =>
    post<Conversation>(`/conversations/${id}/fork`, input),
  conversationBranches: (id: number) =>
    get<{ items: Conversation[]; root_id: number }>(`/conversations/${id}/branches`).then((r) => ({
      items: arr(r.items),
      root_id: r.root_id ?? id,
    })),
  conversationRecap: (id: number, refresh = false) =>
    post<ConversationRecap>(`/conversations/${id}/recap`, { refresh }),
  snoozeConversation: (id: number, hours: number) => post<Conversation>(`/conversations/${id}/snooze`, { hours }),
  conversationExportUrl: (id: number, format: "md" | "json" = "md") =>
    `/api/conversations/${id}/export?format=${format}`,
  downloadConversation: (id: number, format: "md" | "json" = "md") =>
    downloadAuthed(`/conversations/${id}/export?format=${format}`, `conversation-${id}.${format}`),
  conversationTaskDraft: (id: number) =>
    post<{ draft: ConversationTaskDraft; model: string; source_conversation_id: number }>(
      `/conversations/${id}/task-draft`,
      {},
    ),
  promoteConversation: (
    id: number,
    input: {
      kind: "task" | "memory";
      task_id?: number;
      title?: string;
      content?: string;
      category?: string;
      company_id?: number;
    },
  ) => post<Record<string, unknown>>(`/conversations/${id}/promote`, input),
  conversationSearch: (params: {
    q: string;
    agent?: string;
    from?: string;
    to?: string;
    cursor?: number;
    limit?: number;
  }) => {
    const q = new URLSearchParams({ q: params.q });
    if (params.agent) q.set("agent", params.agent);
    if (params.from) q.set("from", params.from);
    if (params.to) q.set("to", params.to);
    if (params.cursor) q.set("cursor", String(params.cursor));
    if (params.limit) q.set("limit", String(params.limit));
    return get<{ items: ConversationSearchHit[]; next_cursor: number }>(`/conversations/search?${q.toString()}`).then(
      (r) => ({ items: arr(r.items), next_cursor: r.next_cursor ?? 0 }),
    );
  },
  askConversations: (input: { question: string; agent?: string; limit?: number }) =>
    post<ConversationAskResponse>("/conversations/ask", input),
  conversationResumeQueue: () =>
    get<{ items: ConversationResumeItem[] }>("/conversations/resume-queue").then((r) => arr(r.items)),
  triagePropose: (input: { filter?: Record<string, unknown>; max_items?: number; llm_profile_id?: number }) =>
    post<ConversationTriageRun>("/conversations/triage/propose", input),
  triageGet: (id: number) =>
    get<{ run: ConversationTriageRun; items: ConversationTriageItem[] }>(`/conversations/triage/runs/${id}`).then(
      (r) => ({
        run: r.run,
        items: arr(r.items),
      }),
    ),
  triageApply: (id: number, input: { item_ids?: number[]; apply_all?: boolean }) =>
    post<{
      applied: number;
      results: { id: number; conversation_id: number; action: string; ok: boolean; error?: string }[];
    }>(`/conversations/triage/runs/${id}/apply`, input),
  createConversation: (agent_key: string, title = "", llm_profile_id?: number | null) =>
    post<Conversation>("/conversations", { agent_key, title, llm_profile_id: llm_profile_id ?? null }),
  updateConversation: (id: number, input: { title?: string; pinned?: boolean }) =>
    patch<Conversation>(`/conversations/${id}`, input),
  renameConversation: (id: number, title: string) => patch<Conversation>(`/conversations/${id}`, { title }),
  pinConversation: (id: number, pinned: boolean) => patch<Conversation>(`/conversations/${id}`, { pinned }),
  updateConversationProfile: (id: number, llm_profile_id: number | null) =>
    patch<{ ok: boolean }>(`/conversations/${id}/profile`, { llm_profile_id }),
  deleteConversation: (id: number) => del<{ deleted: number }>(`/conversations/${id}`),
  deleteConversations: (ids: number[]) =>
    post<{ items: { id: number; ok: boolean; error?: string }[] }>("/conversations/delete/batch", { ids }),
  // Incremental tail: steps after `since` (id ASC) — live poll + post-send fetch.
  conversationMessages: (id: number, since = 0) =>
    get<{ items: Activity[]; cursor: number; running: boolean }>(`/conversations/${id}/messages?since=${since}`).then(
      (r) => ({ items: arr(r.items), cursor: r.cursor ?? 0, running: !!r.running }),
    ),
  // Reverse pagination: the latest `limit` steps (before=0) or the page of older
  // steps ending before id `before`. hasMore = still-older steps exist.
  conversationHistory: (id: number, before = 0, limit = 200) => {
    const q = new URLSearchParams({ limit: String(limit) });
    if (before > 0) q.set("before", String(before));
    return get<{ items: Activity[]; cursor: number; running: boolean; hasMore: boolean }>(
      `/conversations/${id}/messages?${q.toString()}`,
    ).then((r) => ({ items: arr(r.items), cursor: r.cursor ?? 0, running: !!r.running, hasMore: !!r.hasMore }));
  },
  conversationMsgDetail: (id: number, seq: number) =>
    get<{ detail: string }>(`/conversations/${id}/messages/${seq}`).then((r) => r.detail ?? ""),
  sendConversationMessage: (id: number, message: string, attachments?: ChatAttachment[]) =>
    post<{ status: string }>(`/conversations/${id}/messages`, { message, attachments }),
  stopConversation: (id: number) => post<{ status: string }>(`/conversations/${id}/stop`, {}),
  saveAgentPrompt: (key: string, template: string, note = "") =>
    put<{ version: number }>(`/agents/${key}/prompt`, { template, note }),
  resetAgentPrompt: (key: string) => post<{ version: number }>(`/agents/${key}/prompt/reset`, {}),
  // Wrap-up prompt (the settlement prompt for timeout/step exhaustion); an empty prompt
  // clears the override and uses the built-in default; omitting max_turns leaves it untouched, passing 0 uses the built-in default turn count
  saveAgentWrapup: (key: string, prompt: string, maxTurns?: number) =>
    put<{ ok: boolean }>(`/agents/${key}/wrapup`, { prompt, max_turns: maxTurns }),
  resetAgentWrapup: (key: string) =>
    post<{ ok: boolean; wrapup_default: string; wrapup_max_turns_default: number }>(`/agents/${key}/wrapup/reset`, {}),
  // Task-level timeout wrap-up prompt (worker/planner only); an empty prompt clears the override and uses the built-in default
  saveAgentTaskTimeoutWrapup: (key: string, prompt: string, maxTurns?: number) =>
    put<{ ok: boolean }>(`/agents/${key}/wrapup/task-timeout`, { prompt, max_turns: maxTurns }),
  resetAgentTaskTimeoutWrapup: (key: string) =>
    post<{ ok: boolean; task_timeout_wrapup_default: string; task_timeout_wrapup_max_turns_default: number }>(
      `/agents/${key}/wrapup/task-timeout/reset`,
      {},
    ),
  // P3 triggers (custom agents only)
  agentTriggers: (key: string, before = 0, signal?: AbortSignal) =>
    get<{
      triggers: AgentTrigger[];
      deliveries?: import("@/lib/types").TriggerDelivery[];
      before_delivery_id?: number;
    }>(`/agents/${encodeURIComponent(key)}/triggers${before > 0 ? `?before_delivery_id=${before}` : ""}`, signal).then(
      (r) => ({
        triggers: arr(r.triggers),
        deliveries: arr(r.deliveries),
        before: r.before_delivery_id ?? 0,
      }),
    ),
  createTrigger: (key: string, t: Omit<AgentTrigger, "id" | "agent_key" | "last_fire">) =>
    post<AgentTrigger>(`/agents/${key}/triggers`, t),
  updateTrigger: (id: number, t: Omit<AgentTrigger, "id" | "agent_key" | "last_fire">, revision?: number) =>
    http<{ ok: boolean }>(`/triggers/${id}`, {
      method: "PATCH",
      body: JSON.stringify(t),
      headers: triggerHeaders(revision),
    }),
  deleteTrigger: (id: number, revision?: number) =>
    http<{ deleted: number }>(`/triggers/${id}`, { method: "DELETE", headers: triggerHeaders(revision) }),
  agentTriggerPolicy: (key: string, signal?: AbortSignal) =>
    get<TriggerPolicySnapshot>(`/agents/${encodeURIComponent(key)}?trigger_policy=1`, signal),
  saveAgentTriggerPolicy: (
    key: string,
    revision: string,
    settings: TriggerPolicySettings,
    confirmUnlimited = false,
  ) => {
    if (!revision || typeof revision !== "string" || (settings.trigger_max_parallel === 0 && !confirmUnlimited))
      throw new Error(t("Refresh and try again"));
    return http<TriggerPolicySnapshot>(`/agents/${encodeURIComponent(key)}/config`, {
      method: "PUT",
      headers: { "If-Match": JSON.stringify(revision) },
      body: JSON.stringify({ ...settings, confirm_unlimited: confirmUnlimited }),
    });
  },
  saveAgentConfig: (
    key: string,
    patch: {
      llm_profile_id?: number | null; // number = bound; null = unbound (follow task/global); omitted = untouched
      max_turns?: number;
      run_seconds?: number;
      web_search?: boolean;
      interactive_shell?: boolean;
    },
  ) => put<{ ok: boolean }>(`/agents/${key}/config`, patch),
  agentPromptVersions: (key: string) =>
    get<{ versions: PromptVersion[] }>(`/agents/${key}/prompts`).then((r) => arr(r.versions)),
  agentVariables: (key: string) =>
    get<{ variables: PromptVar[] }>(`/agents/${key}/variables`).then((r) => arr(r.variables)),
  previewAgentPrompt: (key: string, template: string, sample?: Record<string, string>) =>
    post<{ rendered: string; error?: string }>(`/agents/${key}/prompt/preview`, { template, sample }),
  getAgentVisibility: (key: string) => get<{ mcp: number[]; skill: string[] }>(`/agents/${key}/visibility`),
  setAgentVisibility: (key: string, mcp: number[], skill: string[]) =>
    put<{ ok: boolean }>(`/agents/${key}/visibility`, { mcp, skill }),

  // ---- tools (built-in tool catalog) ----
  tools: () => get<{ tools: Tool[] }>("/tools").then((r) => arr(r.tools)),
  toolAudit: (days = 30) => get<ToolAuditResponse>(`/tools/audit?days=${days}`),
  taskToolAudit: (taskId: string | number) => get<TaskToolAuditResponse>(`/tasks/${taskId}/tool-audit`),
  taskAttackPaths: (taskId: string | number, limit = 20) =>
    get<AttackPathGraph>(`/tasks/${taskId}/attack-paths?limit=${limit}`),
  saveTool: (key: string, patch: Pick<Tool, "description" | "schema" | "agents" | "enabled">) =>
    put<{ ok: boolean }>(`/tools/${key}`, patch),
  resetTool: (key: string) => post<{ ok: boolean }>(`/tools/${key}/reset`, {}),
  // custom tools
  createCustomTool: (
    t: Pick<Tool, "key" | "description" | "schema" | "agents" | "enabled" | "kind" | "exec" | "deferred">,
  ) => post<{ key: string }>("/tools/custom", t),
  updateCustomTool: (
    key: string,
    t: Pick<Tool, "description" | "schema" | "agents" | "enabled" | "kind" | "exec" | "deferred">,
  ) => put<{ ok: boolean }>(`/tools/custom/${key}`, t),
  deleteCustomTool: (key: string) => del<{ deleted: string }>(`/tools/custom/${key}`),
  testCustomTool: (body: {
    key?: string;
    kind: string;
    exec: Record<string, unknown>;
    params: Record<string, unknown>;
  }) => post<{ output: string; is_error: boolean }>("/tools/custom/test", body),
  detectPython: () => post<{ python_interpreter: string }>("/settings/python/detect", {}),

  // ---- mcp ----
  mcpServers: () => get<{ servers: MCPServer[] }>("/mcp").then((r) => arr(r.servers)),
  saveMcpServer: (m: Partial<MCPServer>) => post<{ id: number }>("/mcp", m),
  deleteMcpServer: (id: number) => del<{ deleted: number }>(`/mcp/${id}`),
  mcpTools: (id: number) => get<{ tools: MCPTool[] }>(`/mcp/${id}/tools`).then((r) => arr(r.tools)),
  refreshMcpServer: (id: number) => post<{ tools: MCPTool[] }>(`/mcp/${id}/refresh`, {}).then((r) => arr(r.tools)),

  // ---- asset sync (ScopeSentry data source) ----
  ssStatus: () =>
    get<{ exists: boolean; configured: boolean; enabled: boolean; reachable: boolean; url?: string; tools: string[] }>(
      "/sync/scopesentry/status",
    ),
  ssDatasource: (body: { url?: string; api_key?: string }) =>
    post<{ id: number; enabled: boolean }>("/sync/scopesentry/datasource", body),
  ssProjects: (page = 1, size = 50, search = "") =>
    get<{ projects: SSProject[]; tag: Record<string, number> }>(
      `/sync/scopesentry/projects?page=${page}&size=${size}${search ? `&search=${encodeURIComponent(search)}` : ""}`,
    ).then((r) => ({ projects: arr(r.projects), tag: r.tag ?? {} })),
  ssTasks: (page = 1, size = 50, search = "") =>
    get<{ tasks: SSTask[] }>(
      `/sync/scopesentry/tasks?page=${page}&size=${size}${search ? `&search=${encodeURIComponent(search)}` : ""}`,
    ).then((r) => arr(r.tasks)),
  ssSync: (body: {
    dimension: "project" | "task";
    targets: string[];
    asset_types: string[];
    create_company?: boolean;
    page_size?: number;
  }) =>
    post<{
      synced: Record<string, number>;
      companies: string[] | null;
      warnings: string[] | null;
      errors: string[] | null;
    }>("/sync/scopesentry/sync", body),

  // ---- asset sync (Shodan data source) ----
  shodanStatus: () => get<import("@/lib/types").ShodanStatus>("/sync/shodan/status"),
  shodanConfig: (body: { enabled?: boolean; api_key?: string; proxy?: string }) =>
    post<import("@/lib/types").ShodanStatus>("/sync/shodan/config", body),
  shodanSearch: (body: { query: string; page?: number; facets?: string }) =>
    post<import("@/lib/types").ShodanSearchResult>("/sync/shodan/search", body),
  shodanSync: (body: { query: string; max_results?: number; company_name?: string; create_company?: boolean }) =>
    post<import("@/lib/types").ShodanSyncResult>("/sync/shodan/sync", body),

  // ---- skills (file system) ----
  skills: () => get<{ skills: SkillItem[] }>("/skills").then((r) => arr(r.skills)),
  createSkill: (s: {
    name: string;
    description: string;
    license?: string;
    compatibility?: string;
    mcps?: string[];
    instructions?: string;
  }) => post<{ name: string }>("/skills", s),
  // uploadSkill installs a skill from a .zip (multipart). Surfaces the backend
  // error text (e.g. already exists / missing SKILL.md) so the UI can show a precise message.
  uploadSkill: async (file: File, overwrite = false): Promise<{ name: string; files: number }> => {
    if (MOCK) return { name: file.name.replace(/\.zip$/i, ""), files: 1 };
    const fd = new FormData();
    fd.append("file", file);
    const r = await apiFetch(`/skills/upload${overwrite ? "?overwrite=true" : ""}`, {
      method: "POST",
      body: fd,
    });
    const body = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(body?.error || t("Upload failed ({status})", { status: r.status }));
    return body;
  },
  deleteSkill: (name: string) => del<{ deleted: string }>(`/skills/${name}`),
  updateSkillMeta: (
    name: string,
    meta: { mcps?: string[]; description?: string; license?: string; compatibility?: string },
  ) => put<{ ok: boolean }>(`/skills/${name}/meta`, meta),
  createSkillDir: (skill: string, path: string) => post<{ dir: string }>(`/skills/${skill}/dirs`, { path }),
  skillFiles: (name: string) => get<{ files: string[] }>(`/skills/${name}/files`).then((r) => r.files),
  readSkillFile: (name: string, file: string) =>
    get<{ content: string; file: string }>(`/skills/${name}/files/${file}`).then((r) => r.content),
  writeSkillFile: (name: string, file: string, content: string) =>
    put<{ ok: boolean }>(`/skills/${name}/files/${file}`, { content }),
  deleteSkillPath: (skill: string, path: string) => del<{ deleted: string }>(`/skills/${skill}/files/${path}`),
  skillUsage: (name: string, limit = 50) =>
    get<{ calls: SkillCall[] }>(`/skills/${name}/usage?limit=${limit}`).then((r) => arr(r.calls)),
  missingSkills: (limit = 20) =>
    get<{ missing: MissingSkill[] }>(`/skills/missing?limit=${limit}`).then((r) => arr(r.missing)),

  // ---- visibility (MCP resource side) ---- (agent ids are strings per spec)
  resourceVisibility: (kind: string, id: number) =>
    get<{ agents: string[] }>(`/visibility/${kind}/${id}`).then((r) => arr(r.agents)),
  toggleVisibility: (agentId: string, kind: string, resourceId: number, visible: boolean) =>
    post<{ ok: boolean }>("/visibility/toggle", { agent_id: agentId, kind, resource_id: resourceId, visible }),

  // ---- visibility (Skill, by name) ----
  skillVisibility: (name: string) => get<{ agents: string[] }>(`/visibility/skill/${name}`).then((r) => arr(r.agents)),
  toggleSkillVisibility: (agentId: string, skillName: string, visible: boolean) =>
    post<{ ok: boolean }>("/visibility/skill/toggle", { agent_id: agentId, skill_name: skillName, visible }),

  // ---- intercept rules ----
  interceptRules: () => get<{ rules: InterceptRule[] }>("/intercept/rules").then((r) => arr(r.rules)),
  createInterceptRule: (rule: Omit<InterceptRule, "id" | "created_at" | "updated_at">) =>
    post<InterceptRule>("/intercept/rules", rule),
  updateInterceptRule: (id: number, rule: Omit<InterceptRule, "id" | "created_at" | "updated_at">) =>
    put<InterceptRule>(`/intercept/rules/${id}`, rule),
  deleteInterceptRule: (id: number) => del<{ deleted: number }>(`/intercept/rules/${id}`),
  toggleInterceptRule: (id: number, enabled: boolean) =>
    post<{ ok: boolean; enabled: boolean }>(`/intercept/rules/${id}/toggle`, { enabled }),

  // ---- asset intercept rules (asset interception: global blocklist) ----
  assetInterceptRules: () => get<{ rules: AssetInterceptRule[] }>("/asset-intercept/rules").then((r) => arr(r.rules)),
  createAssetInterceptRule: (rule: Pick<AssetInterceptRule, "enabled" | "kind" | "pattern" | "note">) =>
    post<AssetInterceptRule>("/asset-intercept/rules", rule),
  updateAssetInterceptRule: (id: number, rule: Pick<AssetInterceptRule, "enabled" | "kind" | "pattern" | "note">) =>
    put<AssetInterceptRule>(`/asset-intercept/rules/${id}`, rule),
  deleteAssetInterceptRule: (id: number) => del<{ deleted: number }>(`/asset-intercept/rules/${id}`),
  toggleAssetInterceptRule: (id: number, enabled: boolean) =>
    post<{ ok: boolean; enabled: boolean }>(`/asset-intercept/rules/${id}/toggle`, { enabled }),

  // ---- intercept pending (ask) ----
  destinationPins: (scope: PinScope, signal?: AbortSignal) =>
    get<{ pins: DestinationPin[] | null }>(
      `/${scope.kind}/${encodeURIComponent(scope.id)}/destination-pins`,
      signal,
    ).then((r) => arr(r.pins)),
  revokeDestinationPin: (scope: PinScope, pin: number) =>
    http<DestinationPin>(`/${scope.kind}/${encodeURIComponent(scope.id)}/destination-pins/${pin}/revoke`, {
      method: "POST",
      signal: AbortSignal.timeout(15000),
    }),
  pendingOverview: async (preview: boolean, signal?: AbortSignal) => {
    const result = await get<{ total: number; pending?: InterceptPreview[] }>(
      preview ? "/intercept/pending-summary?preview=1" : "/intercept/pending-summary",
      signal,
    );
    if (
      !Number.isSafeInteger(result.total) ||
      result.total < 0 ||
      (preview &&
        (!Array.isArray(result.pending) ||
          result.pending.length !== Math.min(result.total, 3) ||
          result.pending.some((row) => !Number.isSafeInteger(row?.id) || row.id <= 0 || row.status !== "pending")))
    ) {
      throw new Error(t("Unavailable"));
    }
    return { total: result.total, pending: preview ? result.pending : undefined };
  },
  interceptPending: async (signal?: AbortSignal, taskId?: string) => {
    const scope = taskId !== undefined ? `?task_id=${encodeURIComponent(taskId)}` : "";
    const result = await get<{ pending: InterceptPending[] }>(`/intercept/pending${scope}`, signal);
    if (
      !Array.isArray(result.pending) ||
      (taskId !== undefined && result.pending.some((row) => row.task_id !== taskId))
    ) {
      throw new Error(t("Unavailable"));
    }
    return result.pending;
  },
  interceptGetOne: (id: number, signal?: AbortSignal) => get<InterceptPending>(`/intercept/pending/${id}`, signal),
  interceptDecide: (id: number, decision: "allowed" | "denied", revision?: string) =>
    post<{ ok: boolean; sandbox_egress_note?: string }>(
      `/intercept/pending/${id}/decide`,
      { decision, review_revision: revision },
      AbortSignal.timeout(15000),
    ),
  // 200 even on partial failure: each id carries its own ok/error.
  interceptBatchDecide: (ids: number[], decision: "allowed" | "denied", revisions?: Record<number, string>) =>
    post<import("@/lib/types").InterceptBatchDecideResult>(
      "/intercept/pending/batch-decide",
      { ids, decision, review_revisions: revisions },
      AbortSignal.timeout(30000),
    ),
  // No body: the server derives the rule from the stored request, which stays pending.
  interceptAlwaysAllow: (id: number, revision?: string) =>
    http<{ rule: InterceptRule; created: boolean }>(`/intercept/pending/${id}/always-allow`, {
      method: "POST",
      headers: revision ? { "If-Match": JSON.stringify(revision) } : undefined,
      signal: AbortSignal.timeout(15000),
    }),
  interceptExecution: (id: number, conversationId?: number) =>
    get<import("@/lib/types").InterceptExecution>(
      `/intercept/history/${id}/execution${conversationId ? `?conversation=${conversationId}` : ""}`,
    ),
  interceptDetail: (id: number, signal?: AbortSignal) => get<InterceptDetail>(`/intercept/history/${id}`, signal),
  interceptHistory: () => get<{ items: InterceptApprovalRow[] }>("/intercept/history").then((r) => arr(r.items)),
  interceptHistoryPage: (page = 1, size = 20, filter: InterceptApprovalFilter = {}, signal?: AbortSignal) =>
    get<{ items: InterceptApprovalRow[]; total?: number }>(
      `/intercept/history?${interceptPageQuery(page, size, filter)}`,
      signal,
    ).then((r) => ({
      items: arr(r.items),
      total: r.total ?? r.items?.length ?? 0,
    })),
  interceptTaskPendingSummary: (taskId: string, signal?: AbortSignal) =>
    http<import("@/lib/types").InterceptPendingSummary>(
      `/intercept/task/${encodeURIComponent(taskId)}/pending-summary`,
      { signal },
    ),
  interceptTask: (taskId: string) =>
    get<{ items: InterceptApprovalRow[] }>(`/intercept/task/${taskId}`).then((r) => arr(r.items)),
  interceptTaskPage: (
    taskId: string,
    page = 1,
    size = 20,
    filter: InterceptApprovalFilter = {},
    signal?: AbortSignal,
  ) =>
    get<{ items: InterceptApprovalRow[]; total?: number }>(
      `/intercept/task/${encodeURIComponent(taskId)}?${interceptPageQuery(page, size, filter)}`,
      signal,
    ).then((r) => ({
      items: arr(r.items),
      total: r.total ?? r.items?.length ?? 0,
    })),

  // ---- intercept tool-config (global tool interception scope) ----
  interceptGetToolConfig: async (): Promise<{ enabled_tools: string[] }> => {
    if (MOCK) return { enabled_tools: ["bash"] };
    const r = await apiFetch("/intercept/tool-config");
    if (!r.ok) throw new Error(await r.text());
    return r.json();
  },
  interceptSetToolConfig: async (enabledTools: string[]): Promise<void> => {
    if (MOCK) return;
    const r = await apiFetch("/intercept/tool-config", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ enabled_tools: enabledTools }),
    });
    if (!r.ok) throw new Error(await r.text());
  },

  // ---- intercept LLM judge (model fallback approval, global config) ----
  interceptGetJudgeConfig: () => get<JudgeConfig>("/intercept/judge"),
  interceptSetJudgeConfig: (cfg: JudgeConfig) => put<{ ok: boolean }>("/intercept/judge", cfg),
  interceptJudgeUsage: (days = 30) => get<JudgeUsage>(`/intercept/judge/usage?days=${days}`),

  // ---- commands (tool execution history, any tool) ----
  commands: (params?: { task?: string; q?: string; page?: number; size?: number }) => {
    const sp = new URLSearchParams();
    if (params?.task) sp.set("task", params.task);
    if (params?.q) sp.set("q", params.q);
    sp.set("page", String(params?.page ?? 0));
    sp.set("size", String(params?.size ?? 50));
    return get<{ commands: CommandRecord[]; total: number }>(`/commands?${sp}`);
  },
  // Per-tool call counts; reuses the list's task/q filters and stats the whole result set, not the current page.
  commandStats: (params?: { task?: string; q?: string }) => {
    const sp = new URLSearchParams();
    if (params?.task) sp.set("task", params.task);
    if (params?.q) sp.set("q", params.q);
    return get<{ stats: ToolStat[] }>(`/commands/stats?${sp}`);
  },

  // ---- LLM records ----
  llmRecords: (params?: { model?: string; session?: string; task?: string; page?: number; size?: number }) => {
    const sp = new URLSearchParams();
    if (params?.model) sp.set("model", params.model);
    if (params?.session) sp.set("session", params.session);
    if (params?.task) sp.set("task", params.task);
    if (params?.page !== undefined) sp.set("page", String(params.page));
    sp.set("size", String(params?.size ?? 50));
    return get<{ records: LLMRecordItem[]; total: number }>(`/llm/records?${sp}`);
  },
  llmRecordDetail: (id: number) => get<LLMRecordDetail>(`/llm/records/${id}`),
  llmTasks: () => get<{ tasks: LLMTask[] }>(`/llm/records/tasks`),
  llmRecordsDeleteTask: (task: string) => del<{ deleted: number }>(`/llm/records?task=${encodeURIComponent(task)}`),
  // Token usage of this task aggregated per model (from the always-on llm_usage metering
  // ledger, exact per call, covering per-agent bindings / pooling / interrupted spend).
  tokensByModel: (task: string) =>
    get<{ models: ModelTokenStat[] }>(`/llm/records/by-model?task=${encodeURIComponent(task)}`),

  // ---- Collections & FOFA Sync ----
  collections: () =>
    get<{ collections: import("@/lib/types").AssetCollection[] }>("/collections").then((r) => arr(r.collections)),
  createCollection: (body: { name: string; query?: string; source?: string }) =>
    post<import("@/lib/types").AssetCollection>("/collections", body),
  deleteCollection: (id: number) => del<{ deleted: boolean }>(`/collections/${id}`),
  fofaStatus: () => get<import("@/lib/types").FofaStatus>("/sync/fofa/status"),
  fofaConfig: (body: { enabled?: boolean; email?: string; api_key?: string; proxy?: string }) =>
    post<import("@/lib/types").FofaStatus>("/sync/fofa/config", body),
  fofaPreview: (body: { query: string; page?: number; size?: number }) =>
    post<import("@/lib/types").FofaSearchResult>("/sync/fofa/preview", body),
  fofaSync: (body: {
    query: string;
    size?: number;
    company_name?: string;
    save_collection?: boolean;
    collection_name?: string;
  }) => post<import("@/lib/types").FofaSyncResult>("/sync/fofa/sync", body),
  testFofa: (patch: { fofa_email?: string; fofa_api_key?: string; fofa_proxy?: string }) =>
    post<import("@/lib/types").FofaTestResult>("/settings/fofa/test", patch),

  // ---- V2 Verification Funnel & Verifiers ----
  funnelStats: (taskId?: string) =>
    get<import("@/lib/types").FunnelStats>(`/funnels/stats${taskId ? `?task_id=${encodeURIComponent(taskId)}` : ""}`),
  funnelRuns: (params?: { task_id?: string; finding_id?: string; verdict?: string; limit?: number }) => {
    const sp = new URLSearchParams();
    if (params?.task_id) sp.set("task_id", params.task_id);
    if (params?.finding_id) sp.set("finding_id", params.finding_id);
    if (params?.verdict) sp.set("verdict", params.verdict);
    if (params?.limit) sp.set("limit", String(params.limit));
    return get<{ runs: import("@/lib/types").VerificationRun[]; count: number }>(`/funnels/runs?${sp}`);
  },
  funnelSweep: (body?: { task_id?: number; include_inconclusive?: boolean; limit?: number }) =>
    post<{ queued: number; candidates: number }>("/funnels/sweep", body ?? { include_inconclusive: true, limit: 100 }),
  verifyFinding: (id: string | number, verifierKey?: string) =>
    post<{ run: import("@/lib/types").VerificationRun; finding: Finding }>(`/findings/${id}/verify`, {
      verifier_key: verifierKey ?? "",
    }),
  verifiers: (category?: string) =>
    get<{ verifiers: import("@/lib/types").VerifierRow[]; count: number }>(
      `/verifiers${category ? `?category=${encodeURIComponent(category)}` : ""}`,
    ).then((r) => arr(r.verifiers)),
  saveVerifier: (body: {
    key?: string;
    name?: string;
    category?: string;
    yaml_body?: string;
    enabled?: boolean;
    timeout_ms?: number;
    description?: string;
  }) => post<import("@/lib/types").VerifierRow>("/verifiers", body),
  updateVerifier: (
    key: string,
    body: {
      name?: string;
      category?: string;
      yaml_body?: string;
      enabled?: boolean;
      timeout_ms?: number;
      description?: string;
    },
  ) => put<import("@/lib/types").VerifierRow>(`/verifiers/${encodeURIComponent(key)}`, body),
  deleteVerifier: (key: string) => del<{ deleted: boolean }>(`/verifiers/${encodeURIComponent(key)}`),
  testVerifier: (
    key: string,
    body: { target_url?: string; secret?: string; secondary?: string; summary?: string; yaml_body?: string },
  ) =>
    post<{ outcome: Record<string, unknown>; gate1: Record<string, unknown> }>(
      `/verifiers/${encodeURIComponent(key)}/test`,
      body,
    ),

  // ---- Asset Triage, Drift & Scheduled Sweeps ----
  batchTriageAssets: (body?: { company_id?: number; include_overridden?: boolean; limit?: number }) =>
    post<{ triaged: number }>("/assets/triage", body ?? {}),
  overrideAssetTriage: (id: number, body: { triage_category: string; triage_score: number; triage_reason?: string }) =>
    put<{ ok: boolean }>(`/assets/${id}/triage`, body),
  updateAssetTriage: (
    id: number,
    body: {
      triage_category?: string;
      triage_score?: number;
      triage_reason?: string;
      triage_status?: "unprocessed" | "processing" | "done" | "ignored";
    },
  ) => put<{ ok: boolean }>(`/assets/${id}/triage`, body),
  assetCategories: (companyId?: number, taskId?: number, signal?: AbortSignal) => {
    const sp = new URLSearchParams();
    if (companyId != null) sp.set("company_id", String(companyId));
    if (taskId != null) sp.set("task_id", String(taskId));
    const qs = sp.toString();
    return get<import("@/lib/types").AssetCategoriesResponse>(`/assets/categories${qs ? `?${qs}` : ""}`, signal);
  },
  assetCategorySummary: (companyId?: number | null, signal?: AbortSignal) => {
    const sp = new URLSearchParams({ view: "summary" });
    if (companyId != null) sp.set("company_id", String(companyId));
    return get<import("@/lib/types").AssetPrioritySummary>(`/assets/categories?${sp}`, signal);
  },
  surfaceAssets: (params: {
    type?: string;
    category?: string;
    priority?: string;
    triage_status?: string;
    q?: string;
    company_id?: number;
    task_id?: number;
    limit?: number;
    offset?: number;
  }) => {
    const sp = new URLSearchParams();
    sp.set("type", params.type ?? "surface");
    if (params.category && params.category !== "all") sp.set("category", params.category);
    if (params.priority && params.priority !== "all") sp.set("priority", params.priority);
    if (params.triage_status && params.triage_status !== "all") sp.set("triage_status", params.triage_status);
    if (params.q) sp.set("q", params.q);
    if (params.company_id != null) sp.set("company_id", String(params.company_id));
    if (params.task_id != null) sp.set("task_id", String(params.task_id));
    if (params.limit) sp.set("limit", String(params.limit));
    if (params.offset) sp.set("offset", String(params.offset));
    return get<{ count: number; total: number; assets: import("@/lib/types").Asset[] }>(`/assets?${sp}`).then((r) => ({
      count: r.count ?? 0,
      total: r.total ?? 0,
      assets: arr(r.assets),
    }));
  },
  assetDrift: (
    params?: { company_id?: number; unacknowledged_only?: boolean; limit?: number },
    signal?: AbortSignal,
  ) => {
    const sp = new URLSearchParams();
    if (params?.company_id != null) sp.set("company_id", String(params.company_id));
    if (params?.unacknowledged_only) sp.set("unacknowledged_only", "true");
    if (params?.limit) sp.set("limit", String(params.limit));
    return get<{ events: import("@/lib/types").AssetDriftEvent[]; count: number }>(`/assets/drift?${sp}`, signal).then(
      (r) => arr(r.events),
    );
  },
  ackAssetDrift: (id: number) => post<{ acknowledged: boolean }>(`/assets/drift/${id}/ack`, {}),
  schedules: (signal?: AbortSignal) =>
    get<{ schedules: import("@/lib/types").ScheduledJob[] }>("/schedules", signal).then((r) => arr(r.schedules)),
  createSchedule: (body: {
    name: string;
    enabled?: boolean;
    cron_expr?: string;
    interval_minutes?: number;
    collection_id?: number | null;
    company_id?: number | null;
    agent_key?: string;
    goal_template: string;
    verify_funnel?: boolean;
  }) => post<import("@/lib/types").ScheduledJob>("/schedules", body),
  updateSchedule: (id: number, body: Record<string, unknown>, revision: string) =>
    http<import("@/lib/types").ScheduledJob>(`/schedules/${id}`, {
      method: "PUT",
      body: JSON.stringify(body),
      headers: scheduleHeaders(revision),
    }),
  deleteSchedule: (id: number, revision: string) =>
    http<{ deleted: boolean }>(`/schedules/${id}`, { method: "DELETE", headers: scheduleHeaders(revision) }),
  runScheduleNow: (id: number, revision: string) =>
    http<import("@/lib/types").ScheduledJobRun>(`/schedules/${id}/run`, {
      method: "POST",
      body: "{}",
      headers: scheduleHeaders(revision),
    }),
  scheduleRuns: (id: number, limit = 20, signal?: AbortSignal) =>
    get<{ runs: import("@/lib/types").ScheduledJobRun[] }>(`/schedules/${id}/runs?limit=${limit}`, signal).then((r) =>
      arr(r.runs),
    ),

  // ---- Unified Results model ----
  results: (params?: { kind?: string; state?: string; q?: string; task_id?: number; include_closed?: boolean }) => {
    const sp = new URLSearchParams();
    if (params?.kind) sp.set("kind", params.kind);
    if (params?.state) sp.set("state", params.state);
    if (params?.q) sp.set("q", params.q);
    if (params?.task_id != null) sp.set("task_id", String(params.task_id));
    if (params?.include_closed !== undefined) sp.set("include_closed", params.include_closed ? "true" : "false");
    const qs = sp.toString();
    return get<ResultsResponse>(`/results${qs ? `?${qs}` : ""}`).then((r) => ({
      summary: r.summary ?? { open: 0, confirmed: 0, reported: 0, closed: 0, total: 0 },
      results: arr(r.results).map((row) => ({ ...row, tags: arr(row.tags) })),
    }));
  },
  markResult: (id: number, body: { disposition?: ResultDisposition; note?: string; tags?: string[] }) =>
    patch<import("@/lib/types").ResultRow>(`/results/${id}`, body),

  // ---- Action Reports, Categorized Loot Funnel, Evolution Radar & Delegations ----
  lootFunnel: (params?: {
    task_id?: number;
    finding_id?: number;
    stage?: string;
    category?: string;
    provider?: string;
    origin?: string;
    q?: string;
  }) => {
    const sp = new URLSearchParams();
    if (params?.task_id) sp.set("task_id", String(params.task_id));
    if (params?.finding_id) sp.set("finding_id", String(params.finding_id));
    if (params?.stage) sp.set("stage", params.stage);
    if (params?.category && params.category !== "all") sp.set("category", params.category);
    if (params?.provider && params.provider !== "all") sp.set("provider", params.provider);
    if (params?.origin && params.origin !== "all") sp.set("origin", params.origin);
    if (params?.q) sp.set("q", params.q);
    const qs = sp.toString();
    return get<import("@/lib/types").LootFunnelResponse>(`/loot/funnel${qs ? `?${qs}` : ""}`);
  },
  briefingCards: (params?: {
    task_id?: number;
    finding_id?: number;
    kind?: string;
    value?: string;
    verdict?: string;
    q?: string;
    include_excluded?: boolean;
  }) => {
    const sp = new URLSearchParams();
    if (params?.task_id) sp.set("task_id", String(params.task_id));
    if (params?.finding_id) sp.set("finding_id", String(params.finding_id));
    if (params?.kind && params.kind !== "all") sp.set("kind", params.kind);
    if (params?.value && params.value !== "all") sp.set("value", params.value);
    if (params?.verdict && params.verdict !== "all") sp.set("verdict", params.verdict);
    if (params?.q) sp.set("q", params.q);
    if (params?.include_excluded) sp.set("include_excluded", "true");
    const qs = sp.toString();
    return get<import("@/lib/types").BriefingCardResponse>(`/briefings/cards${qs ? `?${qs}` : ""}`);
  },
  curateBriefings: (body?: { task_id?: number; finding_id?: number; limit?: number }) =>
    post<{ status: string; queue?: import("@/lib/types").BriefingCurationQueueStatus }>(
      "/briefings/curate",
      body ?? {},
    ),
  verifyLootItem: (body: { finding_id: number; secret_sha16?: string; dedup_key?: string; mode?: "agent" | "fast" }) =>
    post<{
      status: string;
      mode: string;
      dedup_key?: string;
      conversation_id?: number;
      agent_queue?: import("@/lib/types").LootAgentQueueStatus;
    }>("/loot/verify", body),
  sweepLootWithAgent: (body?: {
    task_id?: number;
    stage?: string;
    category?: string;
    provider?: string;
    limit?: number;
    include_reverify?: boolean;
  }) =>
    post<{
      queued: number;
      already_active: number;
      candidates: number;
      agent_queue?: import("@/lib/types").LootAgentQueueStatus;
    }>("/loot/sweep", body ?? {}),
  startFindingChat: (
    findingId: string | number,
    body?: {
      secret_sha16?: string;
      dedup_key?: string;
      agent_key?: string;
      llm_profile_id?: number;
      reuse_existing?: boolean;
      force_new?: boolean;
      initial_message?: string;
    },
  ) =>
    post<import("@/lib/types").StartFindingChatResponse>(
      `/findings/${encodeURIComponent(String(findingId))}/chat`,
      body ?? {},
    ),
  findingChats: (findingId: string | number) =>
    get<{ conversations: import("@/lib/types").Conversation[] }>(
      `/findings/${encodeURIComponent(String(findingId))}/chats`,
    ).then((r) => arr(r.conversations)),
  actionReports: async (findingId?: string | number, signal?: AbortSignal) => {
    if (findingId !== undefined && !isReportFindingId(findingId)) throw new Error(t("Invalid finding ID"));
    const response = await get<{ reports: import("@/lib/types").ActionReport[] | null }>(
      `/action-reports${findingId ? `?finding_id=${encodeURIComponent(String(findingId))}` : ""}`,
      signal,
    );
    const { reports } = response;
    if (
      !Array.isArray(reports) ||
      (findingId !== undefined && reports.some((report) => String(report?.finding_id) !== String(findingId)))
    ) {
      throw new Error(t("Could not confirm the report scope."));
    }
    return reports;
  },
  listActionReports: (params?: {
    finding_id?: number;
    task_id?: number;
    status?: string;
    risk_level?: string;
    limit?: number;
  }) => {
    const sp = new URLSearchParams();
    if (params?.finding_id) sp.set("finding_id", String(params.finding_id));
    if (params?.task_id) sp.set("task_id", String(params.task_id));
    if (params?.status && params.status !== "all") sp.set("status", params.status);
    if (params?.risk_level && params.risk_level !== "all") sp.set("risk_level", params.risk_level);
    if (params?.limit) sp.set("limit", String(params.limit));
    const qs = sp.toString();
    return get<{
      reports: import("@/lib/types").ActionReport[];
      count: number;
      counts?: { total: number; unread: number; read: number; archived: number };
    }>(`/action-reports${qs ? `?${qs}` : ""}`).then((r) => ({
      reports: arr(r.reports),
      count: r.count ?? 0,
      counts: r.counts ?? { total: 0, unread: 0, read: 0, archived: 0 },
    }));
  },
  generateLivingBriefing: (body: {
    global?: boolean;
    task_id?: number;
    company_id?: number;
    finding_ids?: number[];
    title?: string;
    audience?: "bug_bounty" | "blue_team" | "executive";
    language?: string;
    use_llm?: boolean;
  }) =>
    post<
      import("@/lib/types").ActionReport & {
        scope_stats?: { total: number; excluded: number; truncated: number };
      }
    >("/action-reports/generate", body),
  setActionReportStatus: (id: number, status: "unread" | "read" | "archived") =>
    patch<import("@/lib/types").ActionReport>(`/action-reports/${id}/status`, { status }),
  generateActionReport: async (
    findingId: string | number,
    audience: "bug_bounty" | "blue_team" | "executive",
    language?: string,
    useLLM = false,
  ) => {
    if (!isReportFindingId(findingId)) throw new Error(t("Invalid finding ID"));
    const created = await post<import("@/lib/types").ActionReport>(`/findings/${findingId}/action-report`, {
      audience,
      ...(language && language !== "follow" ? { language } : {}),
      use_llm: useLLM === true && canLocalizeReport(language),
    });
    if (String(created?.finding_id) !== String(findingId)) throw new Error(t("Could not confirm the report scope."));
    return created;
  },
  deleteActionReport: (id: number) => del<{ deleted: boolean }>(`/action-reports/${id}`),
  evolutionRadar: (limit = 30) => get<import("@/lib/types").EvolutionRadar>(`/evolution/radar?limit=${limit}`),
  createCapabilityGap: (body: {
    category: string;
    title: string;
    detail?: string;
    suggested_tool_or_verifier?: string;
  }) => post<import("@/lib/types").CapabilityGap>("/evolution/gaps", body),
  updateCapabilityGapStatus: (id: number, status: "open" | "planned" | "resolved" | "ignored") =>
    patch<import("@/lib/types").CapabilityGap>(`/evolution/gaps/${id}`, { status }),
  taskDelegations: (taskId: string) =>
    get<{ spans: import("@/lib/types").DelegationSpan[] }>(`/tasks/${encodeURIComponent(taskId)}/delegations`).then(
      (r) => arr(r.spans),
    ),

  // ---- Chat Retry & Rollback ----
  rollbackConversation: (id: number, messageId: number) =>
    post<{ rolled_back: boolean; deleted_activities: number; remaining_user_turns: number }>(
      `/conversations/${id}/rollback`,
      { message_id: messageId },
    ),
  retryConversation: (id: number) => post<{ status: string; message: string }>(`/conversations/${id}/retry`, {}),

  // ---- System Self-Update ----
  systemUpdateStatus: () => get<import("@/lib/types").SystemUpdateStatus>("/system/update/status"),
  checkSystemUpdate: () => post<import("@/lib/types").SystemUpdateStatus>("/system/update/check", {}),
  applySystemUpdate: () => post<import("@/lib/types").SystemUpdateStatus>("/system/update/apply", {}),
  rollbackSystemUpdate: () => post<import("@/lib/types").SystemUpdateStatus>("/system/update/rollback", {}),
};
