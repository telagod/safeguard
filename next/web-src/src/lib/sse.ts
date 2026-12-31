// Fetch-based SSE keeps bearer credentials in headers, including across origins.
// Native EventSource cannot set Authorization and would put the session in a URL.
const MAX_EVENT_CHARS = 8 * 1024 * 1024;

export class SSEParser {
  private line: string;
  private skipLF: boolean;
  private data: string;
  private event: string;
  private id: string;

  constructor(
    lastEventID: string,
    private emit: (event: MessageEvent) => void,
    private cursor: (id: string) => void,
    private retry: (delay: number) => void,
  ) {
    this.line = "";
    this.skipLF = false;
    this.data = "";
    this.event = "";
    this.id = lastEventID;
  }

  feed(chunk: string): void {
    for (const char of chunk) {
      if (this.skipLF) {
        this.skipLF = false;
        if (char === "\n") continue;
      }
      if (char === "\r" || char === "\n") {
        this.consumeLine();
        this.skipLF = char === "\r";
      } else {
        this.line += char;
        if (this.line.length + this.data.length > MAX_EVENT_CHARS) throw new Error("SSE event too large");
      }
    }
  }

  private consumeLine(): void {
    const line = this.line;
    this.line = "";
    if (line === "") {
      this.cursor(this.id);
      if (this.data !== "") {
        this.emit(new MessageEvent(this.event || "message", { data: this.data.slice(0, -1), lastEventId: this.id }));
      }
      this.data = "";
      this.event = "";
      return;
    }
    if (line.startsWith(":")) return;
    const colon = line.indexOf(":");
    const field = colon < 0 ? line : line.slice(0, colon);
    let value = colon < 0 ? "" : line.slice(colon + 1);
    if (value.startsWith(" ")) value = value.slice(1);
    switch (field) {
      case "data":
        this.data += `${value}\n`;
        break;
      case "event":
        this.event = value;
        break;
      case "id":
        if (!value.includes("\0")) this.id = value;
        break;
      case "retry":
        if (/^\d+$/.test(value)) this.retry(Math.max(100, Math.min(60000, Number(value))));
        break;
    }
  }
}

const BASE_RETRY_MS = 3000;
const MAX_RETRY_MS = 30000;
const STABLE_CONNECTION_MS = 30000;

export class SSEStream extends EventTarget {
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  private controller = new AbortController();
  private timer: ReturnType<typeof setTimeout> | undefined;
  private stableTimer: ReturnType<typeof setTimeout> | undefined;
  private lastEventID: string;
  private serverRetryMs: number | null = null;
  private attempt = 0;
  private openedAt: number | null = null;

  constructor(
    private url: string,
    private getToken: () => string | null,
    private unauthorized: (token: string | null) => void,
  ) {
    super();
    this.lastEventID = "";
    void this.connect();
  }

  close(): void {
    this.controller.abort();
    clearTimeout(this.timer);
    clearTimeout(this.stableTimer);
  }

  private resetBackoff(): void {
    this.attempt = 0;
  }

  private nextRetryDelay(): number {
    const base = this.serverRetryMs ?? BASE_RETRY_MS;
    const expDelay = Math.min(MAX_RETRY_MS, base * 2 ** this.attempt);
    this.attempt = Math.min(this.attempt + 1, 10);
    // ±20% jitter avoids reconnect storms across tabs, capped at 30s.
    const jittered = Math.round(expDelay * (0.8 + Math.random() * 0.4));
    return Math.min(MAX_RETRY_MS, Math.max(100, jittered));
  }

  private event(event: Event): void {
    if (this.controller.signal.aborted) return;
    if (event.type === "open") this.onopen?.(event);
    else if (event.type === "error") this.onerror?.(event);
    else if (event.type === "message") this.onmessage?.(event as MessageEvent);
    this.dispatchEvent(event);
  }

  private async connect(): Promise<void> {
    let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
    try {
      const headers: Record<string, string> = { Accept: "text/event-stream" };
      const token = this.getToken();
      if (token) headers.Authorization = `Bearer ${token}`;
      if (this.lastEventID) headers["Last-Event-ID"] = this.lastEventID;
      const response = await fetch(this.url, {
        headers,
        signal: this.controller.signal,
        credentials: "same-origin",
        cache: "no-store",
        redirect: "error",
      });
      if (response.status === 401 || response.status === 403 || response.status === 204) {
        if (response.status !== 204) this.event(new Event("error"));
        this.close();
        if (response.status === 401) this.unauthorized(token);
        return;
      }
      if (
        !response.ok ||
        !response.headers.get("Content-Type")?.toLowerCase().startsWith("text/event-stream") ||
        !response.body
      ) {
        await response.body?.cancel();
        throw new Error("SSE connection failed");
      }
      this.openedAt = Date.now();
      clearTimeout(this.stableTimer);
      this.stableTimer = setTimeout(() => {
        if (!this.controller.signal.aborted) this.resetBackoff();
      }, STABLE_CONNECTION_MS);
      this.event(new Event("open"));
      const parser = new SSEParser(
        this.lastEventID,
        (event) => {
          this.resetBackoff();
          this.event(event);
        },
        (id) => {
          this.lastEventID = id;
        },
        (delay) => {
          this.serverRetryMs = delay;
        },
      );
      const decoder = new TextDecoder();
      reader = response.body.getReader();
      while (!this.controller.signal.aborted) {
        const { done, value } = await reader.read();
        if (done) break;
        parser.feed(decoder.decode(value, { stream: true }));
      }
    } catch {
      // Network loss and malformed responses retry; close/401 abort permanently.
    } finally {
      clearTimeout(this.stableTimer);
      this.stableTimer = undefined;
      if (this.openedAt !== null && Date.now() - this.openedAt >= STABLE_CONNECTION_MS) {
        this.resetBackoff();
      }
      this.openedAt = null;
      await reader?.cancel().catch(() => {
        // An already-failed reader may reject cancellation too.
      });
      reader?.releaseLock();
      if (!this.controller.signal.aborted) {
        this.event(new Event("error"));
        if (!this.controller.signal.aborted) {
          this.timer = setTimeout(() => void this.connect(), this.nextRetryDelay());
        }
      }
    }
  }
}
