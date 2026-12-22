import { createList, isListAction, type ListAction, type ListState, listReducer } from "@/lib/reducers/list";
import {
  createRequests,
  isRequestAction,
  type RequestAction,
  type Requests,
  requestReducer,
} from "@/lib/reducers/request";
import { isSelectionAction, type SelectionAction, selectionReducer } from "@/lib/reducers/selection";
import { mergePatch, setSlice } from "@/lib/reducers/slice";
import type {
  Agent,
  ChatAttachment,
  Conversation,
  ConversationCounts,
  ConversationView,
  LLMProfile,
} from "@/lib/types";

export const CONVERSATION_LIST_PAGE = 100;

export type ChatPageRequest = "bulkDelete";

export type PendingHandoff = { input?: string; attachments?: ChatAttachment[] };

export type ChatCatalog = {
  agents: Agent[];
  profiles: LLMProfile[];
};

export type ChatSidebar = {
  /** null = all agents. */
  agentFilter: string | null;
  /** Inbox view: active, archived, trash, pinned, unread, needs_attention, running, all. */
  view: ConversationView;
  /** Server-side title/preview search query. */
  query: string;
  visibleCount: number;
  /**
   * Agent groups the user collapsed. Persisted to localStorage by the page and hydrated
   * after mount (not in the initial state) so the server and client render the same first pass.
   */
  collapsedAgents: Set<string>;
};

export type ChatRename = {
  id: number | null;
  text: string;
};

export type ChatPageState = {
  catalog: ChatCatalog;
  list: ListState<Conversation>;
  nextCursor: string;
  counts: ConversationCounts | null;
  sidebar: ChatSidebar;
  rename: ChatRename;
  selectionMode: boolean;
  selection: Set<number>;
  bulkDeleteOpen: boolean;
  requests: Requests<ChatPageRequest>;
  /**
   * Handoffs keyed by the new conversation id, consumed once by ChatView on mount
   * (ids never repeat, so leftover entries are harmless).
   */
  pendingByConv: Record<number, PendingHandoff>;
};

export type ChatPageAction =
  | ListAction<Conversation>
  | SelectionAction<number>
  | RequestAction<ChatPageRequest>
  | { type: "catalogChanged"; patch: Partial<ChatCatalog> }
  // The selected conversation lives in the URL (?c=); these keep the list in step with it.
  | { type: "conversationStarted"; conversation: Conversation; pending?: PendingHandoff }
  | { type: "conversationDeleted"; id: number }
  | { type: "conversationPatched"; conversation: Conversation }
  | { type: "listMetaChanged"; nextCursor?: string; counts?: ConversationCounts | null; total?: number }
  | { type: "listAppended"; items: Conversation[]; nextCursor: string }
  | { type: "listDeltaApplied"; items: Conversation[] }
  // sidebar
  | { type: "agentFilterChanged"; agentFilter: string | null }
  | { type: "viewChanged"; view: ConversationView }
  | { type: "queryChanged"; query: string }
  | { type: "moreConversationsShown" }
  | { type: "agentGroupToggled"; key: string }
  | { type: "collapsedAgentsRestored"; keys: string[] }
  // rename
  | { type: "renameChanged"; patch: Partial<ChatRename> }
  // multi-select + bulk delete
  | { type: "selectionModeEntered" }
  | { type: "selectionModeExited" }
  | { type: "conversationCheckedChanged"; id: number; checked: boolean }
  | { type: "bulkDeleteOpenChanged"; open: boolean }
  | { type: "bulkDeleteSettled"; deleted: number[]; allSucceeded: boolean };

export function initChatPageState(): ChatPageState {
  return {
    catalog: { agents: [], profiles: [] },
    list: createList(),
    nextCursor: "",
    counts: null,
    sidebar: {
      agentFilter: null,
      view: "active",
      query: "",
      visibleCount: CONVERSATION_LIST_PAGE,
      collapsedAgents: new Set(),
    },
    rename: { id: null, text: "" },
    selectionMode: false,
    selection: new Set(),
    bulkDeleteOpen: false,
    requests: createRequests<ChatPageRequest>(["bulkDelete"]),
    pendingByConv: {},
  };
}

export function conversationIsPinned(conversation: Conversation): boolean {
  return conversation.pinned ?? Boolean(conversation.pinned_at);
}

function withoutIds(selection: Set<number>, ids: Iterable<number>): Set<number> {
  const next = new Set(selection);
  for (const id of ids) next.delete(id);
  return next.size === selection.size ? selection : next;
}

// A different agent filter starts a fresh view of the rail: first page, nothing
// checked, no open bulk-delete dialog and no rename in progress.
function changeAgentFilter(state: ChatPageState, agentFilter: string | null): ChatPageState {
  return {
    ...state,
    nextCursor: "",
    sidebar: { ...state.sidebar, agentFilter, visibleCount: CONVERSATION_LIST_PAGE },
    selection: state.selection.size === 0 ? state.selection : new Set(),
    bulkDeleteOpen: false,
    rename: state.rename.id === null ? state.rename : { ...state.rename, id: null },
  };
}

function conversationsEqual(a: Conversation[], b: Conversation[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const x = a[i];
    const y = b[i];
    if (
      x.id !== y.id ||
      x.agent_key !== y.agent_key ||
      x.title !== y.title ||
      x.llm_profile_id !== y.llm_profile_id ||
      Boolean(x.pinned) !== Boolean(y.pinned) ||
      (x.pinned_at ?? null) !== (y.pinned_at ?? null) ||
      x.created_at !== y.created_at ||
      x.updated_at !== y.updated_at ||
      Boolean(x.running) !== Boolean(y.running) ||
      (x.finding_id ?? null) !== (y.finding_id ?? null) ||
      (x.finding_context_key ?? "") !== (y.finding_context_key ?? "") ||
      (x.last_activity_at ?? null) !== (y.last_activity_at ?? null) ||
      (x.last_message_preview ?? "") !== (y.last_message_preview ?? "") ||
      (x.last_read_activity_id ?? 0) !== (y.last_read_activity_id ?? 0) ||
      (x.outcome ?? "") !== (y.outcome ?? "") ||
      (x.archived_at ?? null) !== (y.archived_at ?? null) ||
      (x.deleted_at ?? null) !== (y.deleted_at ?? null) ||
      (x.cost_micros ?? 0) !== (y.cost_micros ?? 0) ||
      (x.task_id ?? null) !== (y.task_id ?? null) ||
      (x.branch_label ?? "") !== (y.branch_label ?? "") ||
      (x.outcome_tags ?? []).join(",") !== (y.outcome_tags ?? []).join(",")
    ) {
      return false;
    }
  }
  return true;
}

export function chatPageReducer(state: ChatPageState, action: ChatPageAction): ChatPageState {
  if (isListAction<Conversation>(action)) {
    if (action.type === "list/loaded" && conversationsEqual(action.items, state.list.items)) return state;
    return setSlice(state, "list", listReducer(state.list, action));
  }
  if (isSelectionAction<number>(action)) return setSlice(state, "selection", selectionReducer(state.selection, action));
  if (isRequestAction<ChatPageRequest>(action)) {
    return setSlice(state, "requests", requestReducer(state.requests, action));
  }
  switch (action.type) {
    case "catalogChanged":
      return setSlice(state, "catalog", mergePatch(state.catalog, action.patch));

    case "conversationStarted": {
      const c = action.conversation;
      const next =
        state.sidebar.agentFilter !== null && state.sidebar.agentFilter !== c.agent_key
          ? changeAgentFilter(state, null)
          : state;
      // Insert the new conversation right away (above the first unpinned row) so the
      // pane switches to it before the next list poll reconciles titles etc.
      let list = next.list;
      if (!list.items.some((item) => item.id === c.id)) {
        const firstUnpinned = list.items.findIndex((item) => !conversationIsPinned(item));
        const insertAt = firstUnpinned < 0 ? list.items.length : firstUnpinned;
        const items = [...list.items.slice(0, insertAt), c, ...list.items.slice(insertAt)];
        list = { ...list, items, total: list.total + 1 };
      }
      return {
        ...next,
        list,
        pendingByConv: action.pending ? { ...next.pendingByConv, [c.id]: action.pending } : next.pendingByConv,
      };
    }
    case "conversationDeleted":
      return setSlice(state, "selection", withoutIds(state.selection, [action.id]));
    case "conversationPatched": {
      const c = action.conversation;
      const exists = state.list.items.some((item) => item.id === c.id);
      if (!exists) return state;
      return {
        ...state,
        list: { ...state.list, items: state.list.items.map((item) => (item.id === c.id ? c : item)) },
      };
    }
    case "listMetaChanged":
      return {
        ...state,
        nextCursor: action.nextCursor ?? state.nextCursor,
        counts: action.counts ?? state.counts,
        list: action.total !== undefined ? { ...state.list, total: action.total } : state.list,
      };
    case "listAppended": {
      const seen = new Set(state.list.items.map((item) => item.id));
      const fresh = action.items.filter((item) => !seen.has(item.id));
      return {
        ...state,
        nextCursor: action.nextCursor,
        list: fresh.length ? { ...state.list, items: [...state.list.items, ...fresh] } : state.list,
      };
    }
    case "listDeltaApplied": {
      if (action.items.length === 0) return state;
      const byID = new Map(action.items.map((item) => [item.id, item]));
      let changed = false;
      const items = state.list.items.map((item) => {
        const next = byID.get(item.id);
        if (!next) return item;
        changed = true;
        return { ...item, ...next };
      });
      return changed ? { ...state, list: { ...state.list, items } } : state;
    }

    case "agentFilterChanged":
      return changeAgentFilter(state, action.agentFilter);
    case "viewChanged":
      if (action.view === state.sidebar.view) return state;
      return {
        ...state,
        nextCursor: "",
        selection: state.selection.size === 0 ? state.selection : new Set(),
        sidebar: { ...state.sidebar, view: action.view, visibleCount: CONVERSATION_LIST_PAGE },
      };
    case "queryChanged":
      if (action.query === state.sidebar.query) return state;
      return {
        ...state,
        nextCursor: "",
        sidebar: { ...state.sidebar, query: action.query, visibleCount: CONVERSATION_LIST_PAGE },
      };
    case "moreConversationsShown":
      return {
        ...state,
        sidebar: { ...state.sidebar, visibleCount: state.sidebar.visibleCount + CONVERSATION_LIST_PAGE },
      };
    case "agentGroupToggled": {
      const collapsedAgents = new Set(state.sidebar.collapsedAgents);
      if (!collapsedAgents.delete(action.key)) collapsedAgents.add(action.key);
      return { ...state, sidebar: { ...state.sidebar, collapsedAgents } };
    }
    case "collapsedAgentsRestored":
      return { ...state, sidebar: { ...state.sidebar, collapsedAgents: new Set(action.keys) } };

    case "renameChanged":
      return setSlice(state, "rename", mergePatch(state.rename, action.patch));

    case "selectionModeEntered":
      return state.selectionMode ? state : { ...state, selectionMode: true };
    case "selectionModeExited":
      return { ...state, selectionMode: false, selection: state.selection.size === 0 ? state.selection : new Set() };
    case "conversationCheckedChanged":
      return setSlice(
        state,
        "selection",
        selectionReducer(state.selection, { type: "selection/changed", ids: [action.id], selected: action.checked }),
      );
    case "bulkDeleteOpenChanged":
      if (action.open === state.bulkDeleteOpen) return state;
      return { ...state, bulkDeleteOpen: action.open };
    case "bulkDeleteSettled":
      // Fully successful → back to the clean list; keep selection mode on if some
      // failed so the user can retry the remaining ones.
      return {
        ...state,
        selection: withoutIds(state.selection, action.deleted),
        bulkDeleteOpen: false,
        selectionMode: action.allSucceeded ? false : state.selectionMode,
      };
  }
}
