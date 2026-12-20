import {
  createRequests,
  isRequestAction,
  type RequestAction,
  type Requests,
  requestReducer,
} from "@/lib/reducers/request";
import { setSlice } from "@/lib/reducers/slice";
import type {
  AssetCollection,
  AssetInterceptRuleInput,
  Company,
  CoverageProfile,
  EngagementMode,
  LLMProfile,
  TaskCredentialInput,
  TaskMode,
} from "@/lib/types";

// UPLOAD_MARKER labels the auto-appended block of uploaded-file paths inside the task
// description, so re-uploads append under the same block instead of adding a new header.
const UPLOAD_MARKER = "[Uploaded Files (Absolute Paths)]";

// appendUploads folds newly-uploaded files' ABSOLUTE paths into the description as a
// Read/Bash-friendly manifest — the worker opens them by path. Keeps one marked block:
// first upload adds the header, later uploads append bullets under it. Each file comes
// in as an already-rendered "- <path> (<size>)" line, so this file needs no formatter.
export function appendUploads(desc: string, lines: string[]): string {
  const bullets = lines.join("\n");
  if (desc.includes(UPLOAD_MARKER)) {
    return `${desc.replace(/\s*$/, "")}\n${bullets}\n`;
  }
  const head = desc.trim() ? `${desc.replace(/\s*$/, "")}\n\n` : "";
  return `${head}${UPLOAD_MARKER} worker can open them by path with Read/Bash:\n${bullets}\n`;
}

export type CreateTaskForm = {
  name: string;
  categoryID: number | undefined;
  engagementMode: EngagementMode;
  description: string;
  goal: string;
  selectedTemplateID: number | null;
  sourceTaskIDs: string[];
  companyIDs: number[];
  collectionIDs: number[];
  llmProfileIDs: string[];
  llmRotate: boolean;
  /** Task-level timeout (minutes); empty/0 = no limit. */
  timeoutMin: string;
  /** Planner heartbeat (minutes); default 10, minimum 10 (matching the backend). */
  heartbeatMin: string;
  /** Dispatch a seed intent at creation so the worker starts without waiting for the first planner round; off by default, standard plan-then-execute. */
  seedFirstIntent: boolean;
  /** Asset coverage feature; on by default. Off = no coverage computed/displayed, no scope accumulation, scope-related tools hidden (company links unaffected). */
  coverageEnabled: boolean;
  /** Execution mode: "goal" (default) stops once goals are proven; "coverage" exhausts the surface x risk frontier. */
  taskMode: TaskMode;
  /** Curated risk-class profile used when taskMode is "coverage". */
  coverageProfile: CoverageProfile;
  /** Task-level asset intercept rules (this task only, never entering the global table). */
  interceptRules: AssetInterceptRuleInput[];
  /**
   * Target gate: the switch that decides whether the block rules above are matched against outbound network
   * endpoints at all. "auto" sends nothing, so the backend keeps its default (on for scoped tasks, off otherwise).
   */
  targetGateMode: "auto" | "on" | "off";
  /** Test accounts declared at creation (#3); an empty password = the agent registers that account and records it. */
  credentials: TaskCredentialInput[];
  /** Quick multi-line paste buffer for credentials / Authorization headers / cookies / raw tokens. */
  rawCredentials: string;
};

export type CreateTaskOptions = {
  profiles: LLMProfile[];
  companies: Company[];
  collections: AssetCollection[];
};

/** File upload (method 1): files are staged under drafts/<draftId>/uploads/ before the task is created. */
export type CreateTaskUpload = {
  count: number;
};

export type CreateTaskRequest = "upload" | "create";

export type CreateTaskSheetState = {
  open: boolean;
  form: CreateTaskForm;
  // Local row IDs stay separate from the form and never contain input values.
  credentialKeys: number[];
  nextCredentialKey: number;
  options: CreateTaskOptions;
  upload: CreateTaskUpload;
  requests: Requests<CreateTaskRequest>;
};

export type CreateTaskTemplate = Pick<CreateTaskForm, "description" | "goal" | "categoryID" | "interceptRules">;

export type CreateTaskSheetAction =
  | RequestAction<CreateTaskRequest>
  | { type: "openChanged"; open: boolean; companyId?: number | null }
  | { type: "formFieldChanged"; patch: Partial<CreateTaskForm> }
  | { type: "templateApplied"; template: CreateTaskTemplate }
  | { type: "credentialAdded" }
  | { type: "credentialChanged"; index: number; patch: Partial<TaskCredentialInput> }
  | { type: "credentialRemoved"; index: number }
  | { type: "profilesLoaded"; profiles: LLMProfile[] }
  | { type: "companiesLoaded"; companies: Company[] }
  | { type: "collectionsLoaded"; collections: AssetCollection[] }
  | { type: "filesUploaded"; manifestLines: string[] }
  | { type: "taskCreated" };

export const initialCreateTaskForm: CreateTaskForm = {
  name: "",
  categoryID: undefined,
  engagementMode: "hunt",
  description: "",
  goal: "",
  selectedTemplateID: null,
  sourceTaskIDs: [],
  companyIDs: [],
  collectionIDs: [],
  llmProfileIDs: [],
  llmRotate: false,
  timeoutMin: "",
  heartbeatMin: "10",
  seedFirstIntent: false,
  coverageEnabled: true,
  taskMode: "goal",
  coverageProfile: "web_api",
  interceptRules: [],
  targetGateMode: "auto",
  credentials: [],
  rawCredentials: "",
};

export const initialCreateTaskSheetState: CreateTaskSheetState = {
  open: false,
  form: initialCreateTaskForm,
  credentialKeys: [],
  nextCredentialKey: 0,
  options: { profiles: [], companies: [], collections: [] },
  upload: { count: 0 },
  requests: createRequests(["upload", "create"]),
};

function withForm(state: CreateTaskSheetState, patch: Partial<CreateTaskForm>): CreateTaskSheetState {
  return { ...state, form: { ...state.form, ...patch } };
}

export function createTaskSheetReducer(
  state: CreateTaskSheetState,
  action: CreateTaskSheetAction,
): CreateTaskSheetState {
  if (isRequestAction<CreateTaskRequest>(action))
    return setSlice(state, "requests", requestReducer(state.requests, action));
  switch (action.type) {
    case "openChanged":
      if (action.open === state.open) return state;
      if (!action.open) {
        // Only the current draft holds credentials. Keep the non-secret form fields.
        return { ...withForm(state, { rawCredentials: "", credentials: [] }), credentialKeys: [], open: false };
      }
      return {
        ...state,
        open: true,
        form:
          state.form === initialCreateTaskForm && action.companyId
            ? { ...state.form, companyIDs: [action.companyId] }
            : state.form,
      };
    case "formFieldChanged": {
      const next = { ...state.form, ...action.patch };
      if (action.patch.taskMode === "coverage") {
        next.coverageEnabled = true;
      } else if (action.patch.coverageEnabled === false) {
        next.taskMode = "goal";
      }
      if (next.credentials === state.form.credentials) return { ...state, form: next };
      let nextCredentialKey = state.nextCredentialKey;
      const credentialKeys = next.credentials.map(() => nextCredentialKey++);
      return { ...state, form: next, credentialKeys, nextCredentialKey };
    }
    case "templateApplied":
      // A template replaces the description, so the uploaded-files note no longer applies.
      return { ...withForm(state, action.template), upload: { ...state.upload, count: 0 } };
    case "credentialAdded":
      return {
        ...withForm(state, {
          credentials: [...state.form.credentials, { domain: "", username: "", password: "", note: "" }],
        }),
        credentialKeys: [...state.credentialKeys, state.nextCredentialKey],
        nextCredentialKey: state.nextCredentialKey + 1,
      };
    case "credentialChanged":
      return withForm(state, {
        credentials: state.form.credentials.map((credential, i) =>
          i === action.index ? { ...credential, ...action.patch } : credential,
        ),
      });
    case "credentialRemoved":
      return {
        ...withForm(state, { credentials: state.form.credentials.filter((_, i) => i !== action.index) }),
        credentialKeys: state.credentialKeys.filter((_, i) => i !== action.index),
      };
    case "profilesLoaded":
      return { ...state, options: { ...state.options, profiles: action.profiles } };
    case "companiesLoaded":
      return { ...state, options: { ...state.options, companies: action.companies } };
    case "collectionsLoaded":
      return { ...state, options: { ...state.options, collections: action.collections } };
    case "filesUploaded":
      return {
        ...withForm(state, { description: appendUploads(state.form.description, action.manifestLines) }),
        upload: { ...state.upload, count: state.upload.count + action.manifestLines.length },
      };
    case "taskCreated":
      return {
        ...state,
        open: false,
        form: initialCreateTaskForm,
        credentialKeys: [],
        upload: { ...state.upload, count: 0 },
      };
  }
}

function extractDomainFromToken(raw: string): string {
  const t = raw.trim();
  if (!t) return "";
  try {
    if (/^https?:\/\//i.test(t)) {
      return new URL(t).hostname.toLowerCase();
    }
  } catch {
    // fall through
  }
  return t
    .replace(/^https?:\/\//i, "")
    .split("/")[0]
    .toLowerCase();
}

export function inferCredentialDomainHint(...texts: string[]): string {
  for (const txt of texts) {
    if (!txt) continue;
    const urlMatch = /https?:\/\/([^\s/:?#"'<>]+)/i.exec(txt);
    if (urlMatch?.[1]) return urlMatch[1].toLowerCase();
  }
  return "";
}

/**
 * mergeRawCredentials parses multi-line quick-pasted credentials (`user:pass`,
 * `host | user:pass`, `Authorization: ...`, `Cookie: ...`, or raw API tokens) and
 * merges them with structured `TaskCredentialInput[]` rows without violating the
 * backend's non-empty `(domain, username)` requirement. Structured entries win on
 * duplicate `(domain, username)`.
 */
export function mergeRawCredentials(
  raw: string,
  structured: TaskCredentialInput[],
  fallbackDomain = "",
): TaskCredentialInput[] {
  const defaultDomain = fallbackDomain.trim() || "*";
  const merged: TaskCredentialInput[] = [];
  const seen = new Set<string>();
  for (const c of structured) {
    const domain = c.domain.trim();
    const username = c.username.trim();
    if (!domain || !username) continue;
    const key = `${domain.toLowerCase()}\0${username}`;
    if (seen.has(key)) continue;
    seen.add(key);
    merged.push({
      domain,
      username,
      password: c.password,
      note: c.note?.trim() ?? "",
    });
  }

  const nextUniqueUsername = (domain: string, base: string): string => {
    const domKey = domain.toLowerCase();
    if (!seen.has(`${domKey}\0${base}`)) return base;
    for (let i = 2; ; i++) {
      const cand = `${base}#${i}`;
      if (!seen.has(`${domKey}\0${cand}`)) return cand;
    }
  };

  for (const rawLine of raw.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;

    let domain = defaultDomain;
    let body = line;
    let explicitUser: string | null = null;
    let explicitPass: string | null = null;
    const explicitNote = "quick paste";

    const urlPrefix = /^(https?:\/\/[^\s/]+(?:\/\S*)?)\s+(.+)$/i.exec(line);
    if (urlPrefix) {
      const host = extractDomainFromToken(urlPrefix[1]);
      if (host) domain = host;
      body = urlPrefix[2].trim();
    } else if (line.includes("|")) {
      const bar = line.indexOf("|");
      const lhs = extractDomainFromToken(line.slice(0, bar));
      const rhs = line.slice(bar + 1).trim();
      if (lhs && rhs) {
        domain = lhs;
        body = rhs;
      }
    } else if (line.includes("\t")) {
      const cols = line
        .split("\t")
        .map((s) => s.trim())
        .filter((s) => s !== "");
      if (cols.length >= 3) {
        domain = extractDomainFromToken(cols[0]) || defaultDomain;
        explicitUser = cols[1];
        explicitPass = cols.slice(2).join("\t");
      } else if (cols.length === 2) {
        const hostLike = extractDomainFromToken(cols[0]);
        if (hostLike.includes(".") && cols[1].includes(":")) {
          domain = hostLike;
          body = cols[1];
        } else {
          explicitUser = cols[0];
          explicitPass = cols[1];
        }
      }
    } else {
      const hostPair = /^([a-z0-9.-]+\.[a-z]{2,})\s+([^\s:]+:\S.*)$/i.exec(line);
      if (hostPair) {
        domain = hostPair[1].toLowerCase();
        body = hostPair[2].trim();
      }
    }

    let username = "";
    let password = "";
    let note = explicitNote;

    if (explicitUser !== null && explicitPass !== null) {
      username = explicitUser;
      password = explicitPass;
    } else {
      const headerMatch = /^(authorization|cookie|set-cookie|x-[a-z0-9-]+|api-key|token)\s*:\s*(.+)$/i.exec(body);
      if (headerMatch) {
        username = nextUniqueUsername(domain, headerMatch[1].trim());
        password = headerMatch[2].trim();
        note = "quick paste (header)";
      } else if (!/^[a-z]+:\/\//i.test(body) && body.includes(":")) {
        const colon = body.indexOf(":");
        const u = body.slice(0, colon).trim();
        const p = body.slice(colon + 1).trim();
        if (u) {
          username = u;
          password = p;
        } else {
          username = nextUniqueUsername(domain, "token");
          password = body;
          note = "quick paste (token)";
        }
      } else {
        username = nextUniqueUsername(domain, "token");
        password = body;
        note = "quick paste (token)";
      }
    }

    if (!domain || !username) continue;
    const key = `${domain.toLowerCase()}\0${username}`;
    if (seen.has(key)) continue;
    seen.add(key);
    merged.push({ domain, username, password, note });
  }
  return merged;
}
