import { memo, useEffect, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Sparkles,
  Wrench,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import { MarkdownContent } from "../../components/MarkdownContent";
import { formatDateTime, summarizeToolTrace } from "../../lib/format";
import { AgentRecord, ConversationMessage } from "../../types";

export const ChatMessageItem = memo(function ChatMessageItem({
  message,
  agent,
  agentFallbackName,
  onCopy,
  copied,
}: {
  message: ConversationMessage;
  agent?: AgentRecord;
  agentFallbackName: string;
  onCopy: (content: string) => void;
  copied: boolean;
}) {
  const [traceOpen, setTraceOpen] = useState(false);
  const [rawTraceIdx, setRawTraceIdx] = useState<Record<number, boolean>>({});
  const isUser = message.role === "user";

  if (isUser) {
    return (
      <div className="flex flex-col items-end min-w-0">
        <div className="max-w-[85%] sm:max-w-[78%] rounded-2xl rounded-br-md px-4 py-2.5 bg-subtle text-ink-primary text-[14px] leading-relaxed whitespace-pre-wrap break-words">
          {message.content}
        </div>
        <span className="text-[10.5px] text-ink-muted mt-1 px-1">
          {formatDateTime(message.created_at)}
        </span>
      </div>
    );
  }

  const traces = message.tool_calls || [];
  const totalMs = traces.reduce((sum, t) => sum + (t.duration_ms || 0), 0);
  const hasErr = traces.some((t) => t.is_error);

  return (
    <div className="w-full space-y-2 min-w-0 group">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <AgentAvatar
            avatar={agent?.avatar}
            color={agent?.color}
            size="sm"
          />
          <span className="text-xs font-semibold text-ink-primary truncate">
            {agent?.name || agentFallbackName}
          </span>
          <span className="text-[11px] text-ink-muted shrink-0">
            {formatDateTime(message.created_at)}
          </span>
        </div>
        <button
          type="button"
          onClick={() => onCopy(message.content)}
          className="opacity-0 group-hover:opacity-100 focus:opacity-100 inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] text-ink-muted hover:text-ink-primary hover:bg-subtle transition-opacity"
          title="复制回复"
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-emerald-500" />
              <span>已复制</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3" />
              <span>复制</span>
            </>
          )}
        </button>
      </div>

      {traces.length > 0 && (
        <div className="space-y-2">
          <button
            type="button"
            onClick={() => setTraceOpen((o) => !o)}
            className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border border-hairline bg-surface hover:bg-subtle text-[11.5px] text-ink-secondary transition-colors"
          >
            <span
              className={`w-1.5 h-1.5 rounded-full ${
                hasErr ? "bg-rose-500" : "bg-emerald-500"
              }`}
            />
            <Wrench className="w-3 h-3 text-ink-muted" />
            <span>
              已调用 {traces.length} 个工具 · {totalMs}ms
            </span>
            {traceOpen ? (
              <ChevronDown className="w-3 h-3 text-ink-muted" />
            ) : (
              <ChevronRight className="w-3 h-3 text-ink-muted" />
            )}
          </button>

          {traceOpen && (
            <div className="border-l border-hairline pl-3 ml-1.5 divide-y divide-hairline">
              {traces.map((tr, idx) => {
                const { label, summary } = summarizeToolTrace(
                  tr.tool,
                  tr.input_preview,
                  tr.output_preview,
                  tr.is_error
                );
                const rawOpen = Boolean(rawTraceIdx[idx]);
                const hasRaw = Boolean(tr.input_preview || tr.output_preview);
                return (
                  <div
                    key={idx}
                    className="py-1.5 first:pt-0.5 last:pb-0 text-xs space-y-1 min-w-0"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="flex items-start gap-2 min-w-0 flex-1">
                        <span
                          className={`mt-1.5 w-1.5 h-1.5 rounded-full shrink-0 ${
                            tr.is_error ? "bg-rose-500" : "bg-emerald-500/80"
                          }`}
                        />
                        <div className="min-w-0 text-[12px] leading-relaxed">
                          <span
                            className={`font-medium mr-1.5 ${
                              tr.is_error
                                ? "text-rose-600 dark:text-rose-400"
                                : "text-ink-primary"
                            }`}
                          >
                            {label}
                          </span>
                          <span className="text-ink-secondary break-words">
                            {summary}
                          </span>
                        </div>
                      </div>
                      <div className="flex items-center gap-2 shrink-0 text-[10.5px] text-ink-muted tabular-nums pt-0.5">
                        <span>{tr.duration_ms}ms</span>
                        {hasRaw && (
                          <button
                            type="button"
                            onClick={() =>
                              setRawTraceIdx((p) => ({ ...p, [idx]: !rawOpen }))
                            }
                            className="text-ink-secondary hover:text-ink-primary hover:underline"
                          >
                            {rawOpen ? "收起载荷" : "原始载荷"}
                          </button>
                        )}
                      </div>
                    </div>
                    {rawOpen && hasRaw && (
                      <div className="ml-3.5 p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] space-y-1.5 max-h-48 overflow-y-auto">
                        {tr.input_preview && (
                          <div className="text-slate-400 break-all">
                            IN: {tr.input_preview}
                          </div>
                        )}
                        {tr.output_preview && (
                          <div className="whitespace-pre-wrap break-all">
                            OUT: {tr.output_preview}
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}

      <div className="pl-0.5 min-w-0">
        <MarkdownContent content={message.content} />
      </div>
    </div>
  );
});

export const ThinkingBanner = memo(function ThinkingBanner({
  agent,
  agentFallbackName,
  startedAt,
}: {
  agent?: AgentRecord;
  agentFallbackName: string;
  startedAt: number | null;
}) {
  const [elapsedSec, setElapsedSec] = useState(() =>
    startedAt ? Math.max(0, Math.floor((Date.now() - startedAt) / 1000)) : 0
  );

  useEffect(() => {
    if (!startedAt) {
      setElapsedSec(0);
      return;
    }
    const tick = () =>
      setElapsedSec(Math.max(0, Math.floor((Date.now() - startedAt) / 1000)));
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [startedAt]);

  return (
    <div className="rounded-xl border border-hairline bg-surface px-3.5 py-2.5 space-y-2">
      <div className="flex items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-2 min-w-0">
          <AgentAvatar
            avatar={agent?.avatar}
            color={agent?.color}
            size="sm"
          />
          <span className="font-medium text-ink-primary truncate">
            {agent?.name || agentFallbackName}
          </span>
          <span className="inline-flex items-center gap-1 text-ink-secondary">
            <Sparkles className="w-3.5 h-3.5 animate-pulse text-emerald-500" />
            <span>正在分析上下文并执行工具...</span>
          </span>
        </div>
        <span className="text-[11px] font-mono tabular-nums text-ink-muted shrink-0">
          {startedAt ? `已耗时 ${elapsedSec}s · 切页不中断` : "同步中..."}
        </span>
      </div>
      <div className="h-1 w-full rounded-full bg-subtle overflow-hidden">
        <div className="h-full w-1/3 rounded-full bg-emerald-500/75 animate-pulse" />
      </div>
    </div>
  );
});
