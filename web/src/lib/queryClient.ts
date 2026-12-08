import { QueryClient } from "@tanstack/react-query";

/** Shared TanStack Query client for the console UI. */
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 10_000,
      gcTime: 5 * 60_000,
      retry: 1,
      refetchOnWindowFocus: false,
    },
  },
});

/** Centralized cache keys for tasks, conversations, and command center views. */
export const qk = {
  tasks: ["tasks"] as const,
  globalConversations: ["conversations", "global"] as const,
  collections: ["collections"] as const,
  taskOverview: (tid: number | null) => ["task", tid, "overview"] as const,
  taskActivity: (tid: number | null) => ["task", tid, "activity"] as const,
  taskLoot: (tid: number | null) => ["task", tid, "loot"] as const,
  taskConversation: (tid: number | null) =>
    ["task", tid, "conversation"] as const,
  convMessages: (cid: number | null) => ["conversation", cid, "messages"] as const,
  convFindings: (idsKey: string) => ["conversation", "findings", idsKey] as const,
};
