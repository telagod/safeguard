"use client";

import { createContext, type ReactNode, useContext } from "react";

import { usePathname } from "next/navigation";

import { useSnapshot } from "@/hooks/use-snapshot";
import { api } from "@/lib/api";
import type { Snapshot } from "@/lib/snapshot";
import type { InterceptPending, InterceptPreview } from "@/lib/types";

type QueueData = { total: number; pending?: InterceptPending[]; preview?: InterceptPreview[] };
type Queue = Snapshot<QueueData> & {
  total?: number;
  refresh: (invalidate?: boolean) => Promise<void>;
};
const QueueContext = createContext<Queue | null>(null);

function queueMode(path: string) {
  if (path === "/system/intercept/approvals") return "review";
  if (path === "/dashboard") return "preview";
  return "count";
}

// A single owner for the badge and the visible page. Switching views disposes
// the previous reader, so a preview can never be used as the full review queue.
export function ApprovalQueueProvider({ children }: { children: ReactNode }) {
  const path = usePathname().replace(/\/+$/, "");
  const mode = queueMode(path);
  const snapshot = useSnapshot<QueueData>(mode, async (signal) => {
    if (mode !== "review") {
      const { total, pending: preview } = await api.pendingOverview(mode === "preview", signal);
      return { total, preview };
    }
    const pending = await api.interceptPending(signal);
    return { total: pending.length, pending };
  });
  const value = { ...snapshot, total: snapshot.value?.total };
  return <QueueContext.Provider value={value}>{children}</QueueContext.Provider>;
}

export function useApprovalQueue() {
  const queue = useContext(QueueContext);
  if (!queue) throw new Error("Missing approval queue provider");
  return queue;
}
