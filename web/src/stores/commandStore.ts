import { create } from "zustand";
import { PeekDrawerState } from "../components/DetailPeekDrawer";
import { ComposerContextRef, MissionFeedTab } from "../components/MissionTimeline";
import { SteerTargetInfo } from "../components/SwarmPulseStrip";
import { ActiveConversationRun, Conversation, LiveConvStep } from "../types";

export type SidebarThreadFilter = "all" | "running" | "chat" | "task" | "archived";
export type ComposerSendMode = "chat" | "continue";
export type MissionAllViewMode = "waterfall" | "graph" | "lanes";
export type SwarmViewMode = MissionAllViewMode;

export interface ConvSendingMeta {
  startedAt: number;
  userContent: string;
  agentKey?: string;
  phase?: string;
  turn?: number;
  steps: LiveConvStep[];
  stopping?: boolean;
  pendingPost?: boolean;
}

export interface LiveTaskTicker {
  worker: string;
  tool: string;
  kind: string;
  summary: string;
  detail: string;
  is_error: boolean;
  ts: number;
}

interface CommandState {
  desktopSidebarOpen: boolean;
  mobileSidebarOpen: boolean;
  peekDrawer: PeekDrawerState | null;
  feedTab: MissionFeedTab;

  threadSearch: string;
  threadFilter: SidebarThreadFilter;
  selectedTaskId: number | null;
  activeConvId: number | null;
  selectedAgentKey: string;
  activeConvAgent: string;

  taskSendMode: ComposerSendMode;
  allViewMode: MissionAllViewMode;
  steerTarget: SteerTargetInfo | null;
  contextRef: ComposerContextRef | null;
  workerFilter: string;
  liveStreamPaused: boolean;
  liveTaskTicker: Record<number, LiveTaskTicker>;
  sendingByConv: Record<number, ConvSendingMeta>;
  scrollTriggerToken: number;

  setDesktopSidebarOpen: (v: boolean | ((p: boolean) => boolean)) => void;
  setMobileSidebarOpen: (v: boolean | ((p: boolean) => boolean)) => void;
  toggleSidebar: () => void;
  setPeekDrawer: (
    v:
      | PeekDrawerState
      | null
      | ((p: PeekDrawerState | null) => PeekDrawerState | null)
  ) => void;
  setFeedTab: (tab: MissionFeedTab) => void;
  setAllViewMode: (mode: MissionAllViewMode) => void;
  setThreadSearch: (s: string) => void;
  setThreadFilter: (f: SidebarThreadFilter) => void;
  setActiveConvId: (id: number | null) => void;
  setSelectedAgentKey: (k: string) => void;
  setActiveConvAgent: (k: string) => void;
  setTaskSendMode: (m: ComposerSendMode) => void;
  setSteerTarget: (t: SteerTargetInfo | null) => void;
  setContextRef: (c: ComposerContextRef | null) => void;
  setWorkerFilter: (w: string) => void;
  setLiveStreamPaused: (v: boolean | ((p: boolean) => boolean)) => void;
  setConvSending: (convId: number, meta: ConvSendingMeta | null) => void;
  appendConvStep: (convId: number, step: LiveConvStep, agentKey?: string) => void;
  hydrateConvRun: (convId: number, run: ActiveConversationRun | null) => void;
  setConvStopping: (convId: number, stopping: boolean) => void;
  mergeLiveTickers: (incoming: Record<number, LiveTaskTicker>) => void;
  pruneLiveTicker: (tid: number) => void;
  bumpScroll: () => void;
  selectTask: (tid: number, statusHint?: string) => void;
  selectGlobalConv: (conv: Conversation) => void;
  startNewGlobalChat: () => void;
  reset: () => void;
}

/** Zustand store for Command Center layout, selection, filters, and live UI state. */
export const useCommandStore = create<CommandState>((set) => ({
  desktopSidebarOpen: true,
  mobileSidebarOpen: false,
  peekDrawer: null,
  feedTab: "swarm",

  threadSearch: "",
  threadFilter: "all",
  selectedTaskId: null,
  activeConvId: null,
  selectedAgentKey: "dispatcher",
  activeConvAgent: "dispatcher",

  taskSendMode: "continue",
  allViewMode: "waterfall",
  steerTarget: null,
  contextRef: null,
  workerFilter: "all",
  liveStreamPaused: false,
  liveTaskTicker: {},
  sendingByConv: {},
  scrollTriggerToken: 0,

  setDesktopSidebarOpen: (v) =>
    set((s) => ({
      desktopSidebarOpen: typeof v === "function" ? v(s.desktopSidebarOpen) : v,
    })),
  setMobileSidebarOpen: (v) =>
    set((s) => ({
      mobileSidebarOpen: typeof v === "function" ? v(s.mobileSidebarOpen) : v,
    })),
  toggleSidebar: () =>
    set((s) => {
      if (typeof window !== "undefined" && window.innerWidth >= 1024) {
        return { desktopSidebarOpen: !s.desktopSidebarOpen };
      }
      return { mobileSidebarOpen: !s.mobileSidebarOpen };
    }),
  setPeekDrawer: (v) =>
    set((s) => ({
      peekDrawer: typeof v === "function" ? v(s.peekDrawer) : v,
    })),
  setFeedTab: (feedTab) => set({ feedTab }),
  setAllViewMode: (allViewMode) => set({ allViewMode }),
  setThreadSearch: (threadSearch) => set({ threadSearch }),
  setThreadFilter: (threadFilter) => set({ threadFilter }),
  setActiveConvId: (activeConvId) => set({ activeConvId }),
  setSelectedAgentKey: (selectedAgentKey) => set({ selectedAgentKey }),
  setActiveConvAgent: (activeConvAgent) => set({ activeConvAgent }),
  setTaskSendMode: (taskSendMode) => set({ taskSendMode }),
  setSteerTarget: (steerTarget) => set({ steerTarget }),
  setContextRef: (contextRef) => set({ contextRef }),
  setWorkerFilter: (workerFilter) => set({ workerFilter }),
  setLiveStreamPaused: (v) =>
    set((s) => ({
      liveStreamPaused: typeof v === "function" ? v(s.liveStreamPaused) : v,
    })),
  setConvSending: (convId, meta) =>
    set((s) => {
      const next = { ...s.sendingByConv };
      if (meta === null) {
        if (!(convId in next)) return s;
        delete next[convId];
      } else {
        next[convId] = {
          ...meta,
          steps: meta.steps ?? [],
        };
      }
      return { sendingByConv: next };
    }),
  appendConvStep: (convId, step, agentKey) =>
    set((s) => {
      const cur: ConvSendingMeta = s.sendingByConv[convId] ?? {
        startedAt: Date.now(),
        userContent: "",
        agentKey,
        steps: [],
      };
      let nextSteps = cur.steps;
      if (step.phase && step.phase !== "thinking") {
        nextSteps = [...cur.steps];
        const donePair: Record<string, string> = {
          tool_done: "tool_start",
          handoff_done: "handoff_start",
        };
        const targetStart = donePair[step.phase];
        if (targetStart) {
          let matchIdx = -1;
          if (step.call_id) {
            for (let i = nextSteps.length - 1; i >= 0; i--) {
              if (
                nextSteps[i].phase === targetStart &&
                nextSteps[i].call_id === step.call_id
              ) {
                matchIdx = i;
                break;
              }
            }
          }
          if (matchIdx < 0 && step.phase === "tool_done") {
            for (let i = nextSteps.length - 1; i >= 0; i--) {
              if (
                nextSteps[i].phase === "tool_start" &&
                nextSteps[i].tool === step.tool &&
                nextSteps[i].turn === step.turn &&
                (nextSteps[i].agent_key || "") === (step.agent_key || "")
              ) {
                matchIdx = i;
                break;
              }
            }
          }
          if (matchIdx >= 0) {
            nextSteps[matchIdx] = step;
          } else {
            nextSteps.push(step);
          }
        } else {
          const prevLast = nextSteps[nextSteps.length - 1];
          const isDup =
            prevLast &&
            (prevLast.agent_key || "") === (step.agent_key || "") &&
            prevLast.phase === step.phase &&
            prevLast.turn === step.turn &&
            prevLast.tool === step.tool &&
            prevLast.call_id === step.call_id &&
            prevLast.summary === step.summary &&
            prevLast.input_preview === step.input_preview;
          if (!isDup) {
            nextSteps.push(step);
          }
        }
        if (nextSteps.length > 200) {
          nextSteps = nextSteps.slice(-200);
        }
      }
      return {
        sendingByConv: {
          ...s.sendingByConv,
          [convId]: {
            ...cur,
            agentKey: agentKey || cur.agentKey,
            phase: step.phase || cur.phase,
            turn: step.turn || cur.turn,
            steps: nextSteps,
          },
        },
      };
    }),
  hydrateConvRun: (convId, run) =>
    set((s) => {
      const existing = s.sendingByConv[convId];
      if (!run) {
        if (!existing || existing.pendingPost) return s;
        const next = { ...s.sendingByConv };
        delete next[convId];
        return { sendingByConv: next };
      }
      const startedAt =
        run.started_at < 1e12 ? run.started_at * 1000 : run.started_at;
      const runSteps = Array.isArray(run.steps) ? run.steps : [];
      const keepExistingSteps =
        existing &&
        existing.steps.length > runSteps.length &&
        Math.abs(existing.startedAt - startedAt) < 10_000;
      const mergedSteps = keepExistingSteps ? existing.steps : runSteps;
      const lastStep = mergedSteps[mergedSteps.length - 1];
      return {
        sendingByConv: {
          ...s.sendingByConv,
          [convId]: {
            startedAt,
            userContent: run.user_content || existing?.userContent || "",
            agentKey: run.agent_key || existing?.agentKey,
            phase: lastStep?.phase || existing?.phase || "thinking",
            turn: lastStep?.turn || existing?.turn || 1,
            steps: mergedSteps,
            stopping: existing?.stopping,
            pendingPost: false,
          },
        },
      };
    }),
  setConvStopping: (convId, stopping) =>
    set((s) => {
      const cur = s.sendingByConv[convId];
      if (!cur) return s;
      return {
        sendingByConv: {
          ...s.sendingByConv,
          [convId]: { ...cur, stopping },
        },
      };
    }),
  mergeLiveTickers: (incoming) =>
    set((s) => ({
      liveTaskTicker: { ...s.liveTaskTicker, ...incoming },
    })),
  pruneLiveTicker: (tid) =>
    set((s) => {
      if (!(tid in s.liveTaskTicker)) return s;
      const next = { ...s.liveTaskTicker };
      delete next[tid];
      return { liveTaskTicker: next };
    }),
  bumpScroll: () =>
    set((s) => ({ scrollTriggerToken: s.scrollTriggerToken + 1 })),

  selectTask: (tid, _statusHint) => {
    set({
      selectedTaskId: tid,
      activeConvId: null,
      mobileSidebarOpen: false,
      peekDrawer: null,
      steerTarget: null,
      contextRef: null,
      workerFilter: "all",
      taskSendMode: "continue",
      feedTab: "swarm",
    });
  },

  selectGlobalConv: (conv) =>
    set({
      selectedTaskId: null,
      activeConvId: conv.id,
      selectedAgentKey: conv.agent_key || "dispatcher",
      peekDrawer: null,
      steerTarget: null,
      contextRef: null,
      mobileSidebarOpen: false,
      taskSendMode: "chat",
    }),

  startNewGlobalChat: () =>
    set({
      selectedTaskId: null,
      activeConvId: null,
      peekDrawer: null,
      steerTarget: null,
      contextRef: null,
      mobileSidebarOpen: false,
      taskSendMode: "chat",
    }),

  reset: () =>
    set({
      mobileSidebarOpen: false,
      peekDrawer: null,
      feedTab: "swarm",
      allViewMode: "waterfall",
      threadSearch: "",
      threadFilter: "all",
      selectedTaskId: null,
      activeConvId: null,
      selectedAgentKey: "dispatcher",
      activeConvAgent: "dispatcher",
      taskSendMode: "continue",
      steerTarget: null,
      contextRef: null,
      workerFilter: "all",
      liveStreamPaused: false,
      liveTaskTicker: {},
      sendingByConv: {},
      scrollTriggerToken: 0,
    }),
}));
