import type { TriggerPolicySettings, TriggerPolicySnapshot } from "@/lib/api";
import {
  createRequests,
  isRequestAction,
  type RequestAction,
  type Requests,
  requestReducer,
} from "@/lib/reducers/request";
import { mergePatch, setSlice } from "@/lib/reducers/slice";
import type { Snapshot } from "@/lib/snapshot";
import type { Agent, AgentTrigger, Tool } from "@/lib/types";

export type TriggerRunMode = "serial" | "parallel";
export type TriggerMergeMode = "by_task" | "all" | "none";

export type TriggerBehavior = {
  runMode: TriggerRunMode;
  mergeMode: TriggerMergeMode;
  /** Keep incomplete input until the operator saves or discards the draft. */
  maxParallel: string;
};

export type TriggerForm = {
  onInterval: boolean;
  intervalSec: string;
  onFinding: boolean;
  onGoalMet: boolean;
  onTaskTimeout: boolean;
  onToolCall: boolean;
  onTaskCreate: boolean;
  onAssetDrift: boolean;
  intervalMsg: string;
  findingMsg: string;
  goalMsg: string;
  taskTimeoutMsg: string;
  toolCallMsg: string;
  taskCreateMsg: string;
  assetDriftMsg: string;
  toolNames: string[];
};

export type TriggerEditor = {
  /** null = create mode; otherwise the id of the trigger being edited. */
  editingId: number | null;
  revision?: number;
  form: TriggerForm;
};

// The version belongs to the draft. Neither pagination nor a refreshed list
// may silently change it while the operator is editing.
export function reviewedTrigger(
  editor: TriggerEditor,
  history: Snapshot<{ triggers: AgentTrigger[] }>,
): AgentTrigger | undefined {
  if (editor.editingId === null || history.refreshing || history.error) return;
  if (!Number.isSafeInteger(editor.revision) || (editor.revision ?? 0) < 1) return;
  return history.value?.triggers.find(
    (item) => item.id === editor.editingId && item.subscription_revision === editor.revision,
  );
}

export type AgentTriggersTabRequest = "save";

export type TriggerPolicy = Pick<Agent, "trigger_run_mode" | "trigger_merge_mode" | "trigger_max_parallel">;

export type AgentTriggersTabState = {
  tools: Tool[];
  behavior: TriggerBehavior;
  editor: TriggerEditor;
  requests: Requests<AgentTriggersTabRequest>;
};

export type AgentTriggersTabAction =
  | RequestAction<AgentTriggersTabRequest>
  | { type: "toolsLoaded"; tools: Tool[] }
  /** The agent's saved policy changed (new agent or reload); replaces the local values. */
  | { type: "behaviorSynced"; policy: TriggerPolicy }
  | { type: "behaviorChanged"; patch: Partial<TriggerBehavior> }
  | { type: "formFieldChanged"; patch: Partial<TriggerForm> }
  | { type: "toolNameToggled"; key: string }
  | { type: "formReset"; submitted?: TriggerEditor }
  | { type: "editStarted"; trigger: AgentTrigger };

export const emptyTriggerForm: TriggerForm = {
  onInterval: false,
  intervalSec: "60",
  onFinding: false,
  onGoalMet: false,
  onTaskTimeout: false,
  onToolCall: false,
  onTaskCreate: false,
  onAssetDrift: false,
  intervalMsg: "",
  findingMsg: "",
  goalMsg: "",
  taskTimeoutMsg: "",
  toolCallMsg: "",
  taskCreateMsg: "",
  assetDriftMsg: "",
  toolNames: [],
};

// PostgreSQL INTEGER bounds both counters. An incomplete numeric field
// is not consent to one-second intervals or unlimited concurrency.
export function triggerCount(raw: string, minimum: 0 | 1) {
  if (!/^\d+$/.test(raw)) return undefined;
  const n = Number(raw);
  return Number.isInteger(n) && n >= minimum && n <= 2147483647 ? n : undefined;
}

// Omit unchanged limits, especially a previously unlimited value that may
// now have a cap in another editor. Only an explicit change can remove one.
export function changedRunLimits(turns: string, seconds: string, current?: Pick<Agent, "max_turns" | "run_seconds">) {
  const count = triggerCount(turns, 0);
  const duration = triggerCount(seconds, 0);
  if (!current || count === undefined || duration === undefined) return;
  const changes: Pick<Agent, "max_turns" | "run_seconds"> = {};
  if (count !== current.max_turns) changes.max_turns = count;
  if (duration !== current.run_seconds) changes.run_seconds = duration;
  return changes;
}

export function validPolicySnapshot(policy: TriggerPolicySnapshot, agentKey: string, id?: string) {
  return (
    !!policy &&
    !!id &&
    policy.id === id &&
    policy.key === agentKey &&
    typeof policy.revision === "string" &&
    !!policy.revision &&
    (policy.trigger_run_mode === "serial" || policy.trigger_run_mode === "parallel") &&
    ["none", "by_task", "all"].includes(policy.trigger_merge_mode) &&
    Number.isInteger(policy.trigger_max_parallel) &&
    policy.trigger_max_parallel >= 0 &&
    policy.trigger_max_parallel <= 2147483647
  );
}

export function reviewedPolicy(
  draft: TriggerBehavior,
  reviewed: string | undefined,
  live?: TriggerPolicySnapshot,
): TriggerPolicySettings | undefined {
  const limit = triggerCount(draft.maxParallel, 0);
  if (!live || !reviewed || live.revision !== reviewed || limit === undefined) return;
  return { trigger_run_mode: draft.runMode, trigger_merge_mode: draft.mergeMode, trigger_max_parallel: limit };
}

export function policyReceiptMatches(
  current: TriggerPolicySnapshot,
  request: TriggerPolicySettings,
  receipt: TriggerPolicySnapshot,
) {
  return (
    validPolicySnapshot(receipt, current.key, current.id) &&
    receipt.revision !== current.revision &&
    receipt.trigger_run_mode === request.trigger_run_mode &&
    receipt.trigger_merge_mode === request.trigger_merge_mode &&
    receipt.trigger_max_parallel === request.trigger_max_parallel
  );
}

export function behaviorOf(agent?: TriggerPolicy): TriggerBehavior {
  return {
    runMode: agent?.trigger_run_mode ?? "serial",
    mergeMode: agent?.trigger_merge_mode === "none" ? "none" : "by_task",
    maxParallel: String(agent?.trigger_max_parallel ?? 5),
  };
}

export function createAgentTriggersTabState(agent?: TriggerPolicy): AgentTriggersTabState {
  return {
    tools: [],
    behavior: behaviorOf(agent),
    editor: { editingId: null, form: emptyTriggerForm },
    requests: createRequests(["save"]),
  };
}

function formOf(trg: AgentTrigger): TriggerForm {
  return {
    onInterval: trg.interval_sec > 0,
    intervalSec: trg.interval_sec > 0 ? String(trg.interval_sec) : "60",
    onFinding: trg.on_finding,
    onGoalMet: trg.on_goal_met,
    onTaskTimeout: trg.on_task_timeout,
    onToolCall: trg.on_tool_call,
    onTaskCreate: trg.on_task_create,
    onAssetDrift: Boolean(trg.on_asset_drift),
    intervalMsg: trg.interval_message,
    findingMsg: trg.finding_message,
    goalMsg: trg.goal_message,
    taskTimeoutMsg: trg.task_timeout_message,
    toolCallMsg: trg.tool_call_message,
    taskCreateMsg: trg.task_create_message,
    assetDriftMsg: trg.asset_drift_message ?? "",
    // biome-ignore lint/suspicious/noUnnecessaryConditions: the backend may send null for a nil slice.
    toolNames: trg.tool_names ?? [],
  };
}

function setForm(state: AgentTriggersTabState, form: TriggerForm): AgentTriggersTabState {
  return form === state.editor.form ? state : { ...state, editor: { ...state.editor, form } };
}

export function agentTriggersTabReducer(
  state: AgentTriggersTabState,
  action: AgentTriggersTabAction,
): AgentTriggersTabState {
  if (isRequestAction<AgentTriggersTabRequest>(action)) {
    return setSlice(state, "requests", requestReducer(state.requests, action));
  }
  switch (action.type) {
    case "toolsLoaded":
      return { ...state, tools: action.tools };
    case "behaviorSynced":
      return setSlice(state, "behavior", mergePatch(state.behavior, behaviorOf(action.policy)));
    case "behaviorChanged":
      return setSlice(state, "behavior", mergePatch(state.behavior, action.patch));
    case "formFieldChanged":
      return setForm(state, mergePatch(state.editor.form, action.patch));
    case "toolNameToggled": {
      const { toolNames } = state.editor.form;
      const next = toolNames.includes(action.key)
        ? toolNames.filter((k) => k !== action.key)
        : [...toolNames, action.key];
      return setForm(state, { ...state.editor.form, toolNames: next });
    }
    case "formReset":
      // A late save or deletion must not erase subsequent edits.
      if (action.submitted && action.submitted !== state.editor) return state;
      if (state.editor.editingId === null && state.editor.form === emptyTriggerForm) return state;
      return { ...state, editor: { editingId: null, form: emptyTriggerForm } };
    case "editStarted":
      return {
        ...state,
        editor: {
          editingId: action.trigger.id,
          revision: action.trigger.subscription_revision,
          form: formOf(action.trigger),
        },
      };
  }
}
