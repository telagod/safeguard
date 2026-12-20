"use client";

import { ApprovalRecords } from "@/components/approval-records";

export function InterceptTab({
  taskId,
  onRefresh,
}: {
  taskId: string;
  onRefresh?: (invalidate?: boolean) => Promise<void>;
}) {
  return <ApprovalRecords key={taskId} taskId={taskId} onRefresh={onRefresh} />;
}
