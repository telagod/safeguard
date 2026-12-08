import { create } from "zustand";

interface UiState {
  dispatchOpen: boolean;
  tasksDrawerOpen: boolean;
  approvalsOpen: boolean;
  paletteOpen: boolean;

  openDispatch: () => void;
  closeDispatch: () => void;
  setDispatchOpen: (v: boolean) => void;

  openTasksDrawer: () => void;
  closeTasksDrawer: () => void;
  setTasksDrawerOpen: (v: boolean) => void;

  setApprovalsOpen: (v: boolean) => void;
  setPaletteOpen: (v: boolean) => void;
  resetOverlays: () => void;
}

/** Global singleton UI overlay store (modals, drawers, command palette). */
export const useUiStore = create<UiState>((set) => ({
  dispatchOpen: false,
  tasksDrawerOpen: false,
  approvalsOpen: false,
  paletteOpen: false,

  openDispatch: () => set({ dispatchOpen: true }),
  closeDispatch: () => set({ dispatchOpen: false }),
  setDispatchOpen: (dispatchOpen) => set({ dispatchOpen }),

  openTasksDrawer: () => set({ tasksDrawerOpen: true }),
  closeTasksDrawer: () => set({ tasksDrawerOpen: false }),
  setTasksDrawerOpen: (tasksDrawerOpen) => set({ tasksDrawerOpen }),

  setApprovalsOpen: (approvalsOpen) => set({ approvalsOpen }),
  setPaletteOpen: (paletteOpen) => set({ paletteOpen }),
  resetOverlays: () =>
    set({
      dispatchOpen: false,
      tasksDrawerOpen: false,
      approvalsOpen: false,
      paletteOpen: false,
    }),
}));
