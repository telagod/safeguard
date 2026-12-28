import { ApiError, apiFetch, errorMessage } from "@/lib/api-fetch";

/** Trigger a browser download from in-memory text or binary content. */
export function downloadBlob(content: BlobPart, filename: string, mimeType: string): void {
  const blob = new Blob([content], { type: mimeType });
  const objectUrl = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = objectUrl;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
}

/** Fetch an authenticated /api/* URL (sending Bearer token) and return its Blob. */
export async function fetchAuthorizedBlob(apiUrl: string): Promise<Blob> {
  const path = apiUrl.startsWith("/api") ? apiUrl.slice(4) : apiUrl;
  const r = await apiFetch(path, { method: "GET" });
  if (!r.ok) {
    throw new ApiError(await errorMessage(r, `GET ${path}: ${r.status}`), r.status);
  }
  return r.blob();
}

/** Download an authenticated /api/* endpoint directly as a file without leaking credentials in URLs. */
export async function downloadAuthorizedFile(apiUrl: string, filename: string): Promise<void> {
  const blob = await fetchAuthorizedBlob(apiUrl);
  const objectUrl = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = objectUrl;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
}

/** Open an authenticated /api/* text or markdown endpoint in a new browser tab via a Blob URL. */
export async function openAuthorizedBlobInNewTab(
  apiUrl: string,
  fallbackType = "text/plain; charset=utf-8",
): Promise<void> {
  const rawBlob = await fetchAuthorizedBlob(apiUrl);
  const blob = rawBlob.type ? rawBlob : new Blob([await rawBlob.arrayBuffer()], { type: fallbackType });
  const objectUrl = URL.createObjectURL(blob);
  window.open(objectUrl, "_blank", "noopener,noreferrer");
  setTimeout(() => URL.revokeObjectURL(objectUrl), 60_000);
}

/** Format EUR cost cleanly with adaptive decimal places. */
export function formatEur(amount: number | null | undefined): string {
  if (amount == null || !Number.isFinite(amount)) return "€0.00";
  if (amount === 0) return "€0.00";
  if (amount < 0.01) return `€${amount.toFixed(4)}`;
  if (amount < 10) return `€${amount.toFixed(3)}`;
  return `€${amount.toFixed(2)}`;
}

/** Format latency in ms or seconds. */
export function formatLatencyMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return "—";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

/** Format elapsed duration between start and optional end timestamps. */
export function formatRunElapsed(startedAt?: string, endedAt?: string): string {
  if (!startedAt) return "—";
  const start = Date.parse(startedAt);
  if (!Number.isFinite(start)) return "—";
  const end = endedAt ? Date.parse(endedAt) : Date.now();
  if (!Number.isFinite(end) || end < start) return "0s";
  const sec = Math.floor((end - start) / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m ${String(sec % 60).padStart(2, "0")}s`;
  const hr = Math.floor(min / 60);
  return `${hr}h ${String(min % 60).padStart(2, "0")}m`;
}
