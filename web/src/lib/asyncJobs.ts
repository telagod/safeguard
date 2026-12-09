import { ApiError, api } from "./api";
import { ActionReport, FindingRetest } from "../types";

export interface ReportJobStatus {
  job_id: string;
  status: "running" | "completed" | "failed" | string;
  phase: string;
  message: string;
  task_id?: number | null;
  started_at: number;
  finished_at?: number | null;
  report_id?: number | null;
  report?: ActionReport | null;
  error?: string | null;
}

export interface EvolutionJobStatus {
  running: boolean;
  job_kind: string;
  phase: string;
  progress_pct: number;
  message: string;
  started_at?: number | null;
  finished_at?: number | null;
  created_count: number;
  created_ids?: number[];
  noisy_signals_pruned: number;
  hollow_skills_detected: number;
  zombie_scripts_detected: number;
  error?: string | null;
}

export interface GenerateReportPayload {
  task_id?: number;
  asset_ids?: number[];
  title?: string;
  retest_candidates?: boolean;
  max_retests?: number;
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException("Aborted", "AbortError"));
      return;
    }
    const timer = window.setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      window.clearTimeout(timer);
      reject(new DOMException("Aborted", "AbortError"));
    };
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

function isNonRetryableApiError(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 401 || err.status === 403 || err.status === 404);
}

export async function generateReportAsync(
  payload: GenerateReportPayload,
  opts?: { onProgress?: (job: ReportJobStatus) => void; signal?: AbortSignal }
): Promise<ActionReport> {
  const startRes = await api.post<{ started: boolean; job: ReportJobStatus }>(
    "/reports/generate/start",
    payload,
    { signal: opts?.signal }
  );
  let job = startRes.job;
  opts?.onProgress?.(job);

  const deadline = Date.now() + 600_000;
  let transientErrors = 0;

  while (job.status === "running") {
    if (Date.now() >= deadline) {
      throw new Error("后台简报生成超时，请稍后前往报告中心查看结果");
    }
    await sleep(2000, opts?.signal);
    try {
      job = await api.get<ReportJobStatus>(
        `/reports/generate/jobs/${encodeURIComponent(job.job_id)}`,
        opts?.signal
      );
      transientErrors = 0;
      opts?.onProgress?.(job);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") throw err;
      if (isNonRetryableApiError(err)) throw err;
      transientErrors += 1;
      if (transientErrors >= 3) {
        throw err instanceof Error ? err : new Error("查询简报生成进度失败");
      }
    }
  }

  if (job.status === "failed") {
    throw new Error(job.error || job.message || "生成简报失败");
  }
  if (job.report) {
    return job.report;
  }
  if (job.report_id) {
    return api.get<ActionReport>(`/reports/${job.report_id}`, opts?.signal);
  }
  throw new Error("简报生成完成但未返回报告内容");
}

export async function retestFindingAsync(
  findingId: number,
  note: string,
  opts?: { signal?: AbortSignal }
): Promise<FindingRetest> {
  const startRes = await api.post<{ started: boolean; retest: FindingRetest }>(
    `/findings/${findingId}/retests/start`,
    { note },
    { signal: opts?.signal }
  );
  let retest = startRes.retest;

  const deadline = Date.now() + 300_000;
  let transientErrors = 0;

  while (retest.status === "running") {
    if (Date.now() >= deadline) {
      throw new Error("后台复测超时，请稍后刷新查看复测记录");
    }
    await sleep(2000, opts?.signal);
    try {
      retest = await api.get<FindingRetest>(
        `/findings/${findingId}/retests/${retest.id}`,
        opts?.signal
      );
      transientErrors = 0;
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") throw err;
      if (isNonRetryableApiError(err)) throw err;
      transientErrors += 1;
      if (transientErrors >= 3) {
        throw err instanceof Error ? err : new Error("查询复测进度失败");
      }
    }
  }

  if (retest.status === "failed") {
    throw new Error(retest.summary || "复测执行失败");
  }
  return retest;
}

export async function analyzeEvolutionAsync(
  taskId?: number,
  opts?: { signal?: AbortSignal }
): Promise<EvolutionJobStatus> {
  const startRes = await api.post<{ started: boolean; status: EvolutionJobStatus }>(
    "/evolution/analyze/start",
    taskId !== undefined ? { task_id: taskId } : {},
    { signal: opts?.signal }
  );
  let status = startRes.status;

  const deadline = Date.now() + 300_000;
  let transientErrors = 0;

  while (status.running) {
    if (Date.now() >= deadline) {
      throw new Error("进化诊断仍在后台运行，请稍后刷新查看提案");
    }
    await sleep(1500, opts?.signal);
    try {
      status = await api.get<EvolutionJobStatus>(
        "/evolution/analyze/status",
        opts?.signal
      );
      transientErrors = 0;
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") throw err;
      if (isNonRetryableApiError(err)) throw err;
      transientErrors += 1;
      if (transientErrors >= 3) {
        throw err instanceof Error ? err : new Error("查询进化诊断进度失败");
      }
    }
  }

  if (status.phase === "failed") {
    throw new Error(status.error || status.message || "智能诊断失败");
  }
  return status;
}
