import { create } from "zustand";
import { PeekDrawerState } from "../components/DetailPeekDrawer";
import { ComposerContextRef, MissionFeedTab } from "../components/MissionTimeline";
import { SteerTargetInfo } from "../components/SwarmPulseStrip";
import { Conversation } from "../types";

export type SidebarThreadFilter = "all" | "running" | "chat" | "task" | "archived";
export type ComposerSendMode = "chat" | "continue";
export type MissionAllViewMode = "lanes" | "timeline";

export interface ConvSendingMeta {
  startedAt: number;
  userContent: string;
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
  dispatchOpen: boolean;
  tasksDrawerOpen: boolean;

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
  setDispatchOpen: (v: boolean) => void;
  setTasksDrawerOpen: (v: boolean) => void;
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
  feedTab: "all",
  dispatchOpen: false,
  tasksDrawerOpen: false,

  threadSearch: "",
  threadFilter: "all",
  selectedTaskId: null,
  activeConvId: null,
  selectedAgentKey: "dispatcher",
  activeConvAgent: "dispatcher",

  taskSendMode: "continue",
  allViewMode: "lanes",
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
  setDispatchOpen: (dispatchOpen) => set({ dispatchOpen }),
  setTasksDrawerOpen: (tasksDrawerOpen) => set({ tasksDrawerOpen }),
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
        delete next[convId];
      } else {
        next[convId] = meta;
      }
      return { sendingByConv: next };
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
      feedTab: "all",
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
      feedTab: "all",
      allViewMode: "lanes",
      dispatchOpen: false,
      tasksDrawerOpen: false,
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
