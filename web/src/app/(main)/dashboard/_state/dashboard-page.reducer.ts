import type {
  Activity,
  Agent,
  Finding,
  InterceptPending,
  LLMProfile,
  MCPServer,
  Settings,
  SkillItem,
  Stats,
  Task,
  Tool,
  TrafficExchange,
} from "@/lib/types";

/** Fast-poll sources (every 5s), fetched together and applied in one dispatch. */
export type DashboardLive = {
  findings: Finding[];
  stats: Stats | null;
  settings: Settings | null;
  pending: InterceptPending[];
  activity: Activity[];
};

/** Slow-poll sources (every 15s): traffic, assets and mostly static system config. */
export type DashboardSystem = {
  traffic: TrafficExchange[];
  assetCounts: Record<string, number>;
  agents: Agent[];
  mcpServers: MCPServer[];
  skills: SkillItem[];
  tools: Tool[];
  llmProfiles: LLMProfile[];
};

export type DashboardPageState = {
  /** Polled on its own: the task list is the most expensive source. */
  tasks: Task[];
  live: DashboardLive;
  system: DashboardSystem;
};

export type DashboardPageAction =
  | { type: "tasksLoaded"; tasks: Task[] }
  | { type: "liveLoaded"; live: DashboardLive }
  | { type: "systemLoaded"; system: DashboardSystem };

export const initialDashboardPageState: DashboardPageState = {
  tasks: [],
  live: {
    findings: [],
    stats: null,
    settings: null,
    pending: [],
    activity: [],
  },
  system: {
    traffic: [],
    assetCounts: {},
    agents: [],
    mcpServers: [],
    skills: [],
    tools: [],
    llmProfiles: [],
  },
};

export function dashboardPageReducer(state: DashboardPageState, action: DashboardPageAction): DashboardPageState {
  switch (action.type) {
    case "tasksLoaded":
      return action.tasks === state.tasks ? state : { ...state, tasks: action.tasks };
    case "liveLoaded":
      return JSON.stringify(action.live) === JSON.stringify(state.live) ? state : { ...state, live: action.live };
    case "systemLoaded":
      return JSON.stringify(action.system) === JSON.stringify(state.system)
        ? state
        : { ...state, system: action.system };
  }
}
