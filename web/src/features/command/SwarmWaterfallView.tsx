import { memo, useMemo, useState } from "react";
import {
  CheckCircle2,
  Clock,
  Coins,
  Crosshair,
  Gem,
  GitBranch,
  Radio,
  Zap,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import { formatDurationMs, formatNumber, formatTimeAgo } from "../../lib/format";
import {
  AgentRecord,
  Finding,
  Task,
  TaskActivityItem,
  TaskGraphOverview,
} from "../../types";
import {
  buildSwarmWaterfallModel,
  IntentEpochModel,
  SteerTargetInfo,
  WaterfallSpanItem,
} from "./timelineModel";

type TimeWindowMode = "all" | "5m" | "1m";

function pct(tsOrMs: number, minMs: number, spanMs: number): number {
  if (spanMs <= 0) return 0;
  return Math.max(0, Math.min(100, ((tsOrMs - minMs) / spanMs) * 100));
}

function spanFillClass(sp: WaterfallSpanItem): string {
  if (sp.isError || sp.kind === "anomaly") {
    return "bg-rose-500/80 border-rose-400/80 text-white";
  }
  if (sp.kind === "llm") {
    return "bg-amber-500/75 border-amber-400/70";
  }
  if (sp.kind === "handoff") {
    return "bg-cyan-500/80 border-cyan-400/80";
  }
  if (sp.kind === "verification") {
    return "bg-emerald-500/85 border-emerald-400/80";
  }
  return "bg-sky-500/75 border-sky-400/70";
}

function epochStateStyle(state: string): string {
  if (state === "running") {
    return "border-emerald-500/55 bg-emerald-500/[0.09] dark:bg-emerald-500/[0.14]";
  }
  if (state === "blocked" || state === "failed") {
    return "border-rose-500/45 bg-rose-500/[0.08]";
  }
  return "border-hairline bg-elevated/90 hover:border-edge-strong";
}

/** Shared-time-axis Multi-Agent Gantt / Waterfall execution view. */
export const SwarmWaterfallView = memo(function SwarmWaterfallView({
  selectedTask,
  overview,
  activities,
  taskFindings,
  agents,
  workerFilter,
  onInspectWorker,
  onInspectNode,
  onTargetWorker,
}: {
  selectedTask: Task;
  overview: TaskGraphOverview | null;
  activities: TaskActivityItem[];
  taskFindings: Finding[];
  agents: AgentRecord[];
  workerFilter: string;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onInspectNode: (nodeId: number) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
}) {
  const [windowMode, setWindowMode] = useState<TimeWindowMode>("all");
  const [showIdleTracks, setShowIdleTracks] = useState(false);
  const [hoveredSpan, setHoveredSpan] = useState<{
    trackSlot: string;
    title: string;
    detail: string;
    durationMs: number;
    tokens: number;
    ts: number;
    isError: boolean;
  } | null>(null);

  const model = useMemo(
    () =>
      buildSwarmWaterfallModel({
        activities,
        overview,
        taskFindings,
        agents,
        taskStatus: selectedTask.status,
        workerFilter,
      }),
    [activities, overview, taskFindings, agents, selectedTask.status, workerFilter]
  );

  const { viewMinMs, viewMaxMs, viewSpanMs, ticks } = useMemo(() => {
    const absMaxMs = model.maxTs * 1000 + 2000;
    const absMinMs = model.minTs * 1000;
    let vMin = absMinMs;
    if (windowMode === "5m") {
      vMin = Math.max(absMinMs, absMaxMs - 5 * 60 * 1000);
    } else if (windowMode === "1m") {
      vMin = Math.max(absMinMs, absMaxMs - 60 * 1000);
    }
    const span = Math.max(5000, absMaxMs - vMin);
    const tickList: Array<{ label: string; leftPct: number }> = [];
    for (let i = 0; i <= 4; i++) {
      const tMs = vMin + (span * i) / 4;
      const dt = new Date(tMs);
      tickList.push({
        label: dt.toLocaleTimeString("zh-CN", {
          hour: "2-digit",
          minute: "2-digit",
          second: "2-digit",
        }),
        leftPct: (i / 4) * 100,
      });
    }
    return {
      viewMinMs: vMin,
      viewMaxMs: absMaxMs,
      viewSpanMs: span,
      ticks: tickList,
    };
  }, [model.minTs, model.maxTs, windowMode]);

  const { visibleTracks, idleTracks } = useMemo(() => {
    const active: typeof model.tracks = [];
    const idle: typeof model.tracks = [];
    for (const tr of model.tracks) {
      const hasVisibleSpan = tr.epochs.some((ep) =>
        ep.spans.some((sp) => sp.endMs >= viewMinMs)
      );
      const hasVisibleEpoch = tr.epochs.some(
        (ep) => ep.endedAt * 1000 + 2000 >= viewMinMs && ep.spans.length > 0
      );
      const hasVisiblePin = tr.findingPins.some((p) => {
        const ms = p.ts * 1000;
        return ms >= viewMinMs && ms <= viewMaxMs;
      });
      const hasVisibleSteer = tr.steers.some((s) => {
        const ms = s.ts * 1000;
        return ms >= viewMinMs && ms <= viewMaxMs;
      });
      if (
        workerFilter !== "all" ||
        showIdleTracks ||
        tr.lane.isRunning ||
        hasVisibleSpan ||
        hasVisibleEpoch ||
        hasVisiblePin ||
        hasVisibleSteer
      ) {
        active.push(tr);
      } else {
        idle.push(tr);
      }
    }
    return { visibleTracks: active, idleTracks: idle };
  }, [model.tracks, viewMinMs, viewMaxMs, workerFilter, showIdleTracks]);

  if (model.tracks.length === 0) {
    return (
      <div className="sg-card p-8 text-center space-y-2">
        <div className="text-xs font-semibold text-ink-primary">
          #{selectedTask.id} {selectedTask.title} · 正在初始化蜂群时序轨道
        </div>
        <p className="text-[11.5px] text-ink-muted">
          Planner 与 Worker 上报意图与工具 span 后，将在此实时绘制多智能体并行甘特瀑布图。
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-2.5">
      {/* Toolbar & Legend */}
      <div className="flex items-center justify-between gap-2 flex-wrap px-0.5">
        <div className="flex items-center gap-2 flex-wrap">
          <span className="sg-kicker inline-flex items-center gap-1.5">
            <Clock className="w-3.5 h-3.5" />
            <span>
              蜂群执行时序瀑布 ({model.tracks.length} 轨道 · 跨度{" "}
              {formatDurationMs(model.totalSpanSecs * 1000)})
            </span>
          </span>
          <div className="inline-flex items-center rounded-lg border border-hairline bg-surface p-0.5 text-[11px]">
            {(
              [
                { id: "all", label: "全局" },
                { id: "5m", label: "近 5 分钟" },
                { id: "1m", label: "近 1 分钟" },
              ] as const
            ).map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => setWindowMode(opt.id)}
                className={`px-2 py-0.5 rounded-md transition-colors ${
                  windowMode === opt.id
                    ? "bg-inverse text-ink-inverse font-medium"
                    : "text-ink-muted hover:text-ink-primary"
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>

        {/* Span Legend */}
        <div className="flex items-center gap-3 text-[10.5px] text-ink-muted flex-wrap">
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2 rounded-sm bg-amber-500/80" />
            LLM 推理
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2 rounded-sm bg-sky-500/80" />
            工具调用
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2 rounded-sm bg-cyan-500/80" />
            专家委派
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2 rounded-sm bg-emerald-500/85" />
            验活 / LIVE
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="w-2.5 h-2 rounded-sm bg-rose-500/80" />
            异常 / 熔断
          </span>
        </div>
      </div>

      {/* Main Timeline Container */}
      <div className="rounded-xl border border-hairline bg-surface overflow-x-auto">
        <div className="min-w-[680px]">
          {/* Time Ruler Row */}
          <div className="flex border-b border-hairline bg-subtle/40 h-7 text-[10px] font-mono text-ink-muted">
            <div className="w-[184px] sm:w-[216px] shrink-0 px-3 flex items-center border-r border-hairline font-sans font-medium text-ink-secondary">
              Agent 轨道 / 画像
            </div>
            <div className="flex-1 relative">
              <div className="absolute inset-y-0 left-3 right-3">
                {ticks.map((tk, idx) => (
                  <div
                    key={idx}
                    style={{ left: `${tk.leftPct}%` }}
                    className={`absolute top-0 bottom-0 flex items-center ${
                      idx === ticks.length - 1
                        ? "-translate-x-full pr-1"
                        : idx > 0
                        ? "-translate-x-1/2"
                        : "pl-1"
                    }`}
                  >
                    <span className="tabular-nums">{tk.label}</span>
                  </div>
                ))}
              </div>
            </div>
          </div>

          {/* Tracks */}
          <div className="divide-y divide-hairline">
            {visibleTracks.map((track) => {
              const id = track.identity;
              const isPlanner = track.slotId === "planner";
              const lane = track.lane;
              const visibleEpochs = track.epochs.filter(
                (ep) => ep.endedAt * 1000 + 2000 >= viewMinMs
              );

              return (
                <div
                  key={track.slotId}
                  className="flex min-h-[68px] hover:bg-subtle/20 transition-colors"
                >
                  {/* Sticky Track Header */}
                  <div className="w-[184px] sm:w-[216px] shrink-0 px-3 py-2 border-r border-hairline flex flex-col justify-between gap-1 bg-surface">
                    <div className="flex items-center justify-between gap-1.5 min-w-0">
                      <button
                        type="button"
                        onClick={() =>
                          onInspectWorker(track.slotId, lane.latestNodeId)
                        }
                        className="inline-flex items-center gap-1.5 min-w-0 text-left hover:underline"
                      >
                        {isPlanner ? (
                          <Zap
                            className={`w-3.5 h-3.5 shrink-0 ${
                              lane.isRunning
                                ? "text-amber-500 animate-pulse"
                                : "text-amber-500"
                            }`}
                          />
                        ) : (
                          <AgentAvatar
                            avatar={id.avatar}
                            color={id.color}
                            size="xs"
                          />
                        )}
                        <span className="font-mono font-semibold text-xs text-ink-primary truncate">
                          {id.displaySlot}
                        </span>
                        {lane.isRunning && (
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                        )}
                      </button>

                      {lane.activeIntent &&
                        lane.activeIntent.state === "running" &&
                        !isPlanner && (
                          <button
                            type="button"
                            onClick={() =>
                              onTargetWorker({
                                intentId: lane.activeIntent!.id,
                                worker: track.slotId,
                                summary: lane.activeIntent!.summary,
                              })
                            }
                            title={`纠偏 ${id.displaySlot}`}
                            className="p-1 rounded border border-hairline bg-canvas hover:border-emerald-500 text-ink-muted hover:text-emerald-600 shrink-0"
                          >
                            <Crosshair className="w-3 h-3" />
                          </button>
                        )}
                    </div>

                    <div className="flex items-center justify-between gap-1 text-[10px] text-ink-muted">
                      <span className="truncate">{id.personaName}</span>
                      <span className="font-mono tabular-nums shrink-0 flex items-center gap-1">
                        {lane.hasAnomaly && (
                          <span className="text-amber-600 dark:text-amber-300 font-semibold">
                            异常
                          </span>
                        )}
                        <span>{lane.rawCount}步</span>
                        {lane.totalTokens > 0 && (
                          <span className="inline-flex items-center gap-0.5">
                            <Coins className="w-2.5 h-2.5" />
                            {formatNumber(lane.totalTokens)}
                          </span>
                        )}
                      </span>
                    </div>
                  </div>

                  {/* Waterfall Span Lane */}
                  <div className="flex-1 relative py-2 overflow-hidden">
                    <div className="relative w-full h-full px-3">
                      <div className="relative w-full h-full">
                    {/* Vertical Subtle Grid Lines */}
                    {ticks.slice(1, 4).map((tk, idx) => (
                      <div
                        key={idx}
                        style={{ left: `${tk.leftPct}%` }}
                        className="absolute top-0 bottom-0 w-px bg-hairline/40 pointer-events-none"
                      />
                    ))}

                    {isPlanner || track.slotId === "verifier" || track.slotId === "retester" ? (
                      /* Planner / Verifier Direct Spans */
                      <div className="relative h-11 flex items-center">
                        <div className="absolute inset-x-0 top-1/2 h-px bg-hairline/70" />
                        {track.epochs.flatMap((ep) => ep.spans).map((sp) => {
                          if (sp.endMs < viewMinMs) return null;
                          const left = pct(sp.startMs, viewMinMs, viewSpanMs);
                          const right = pct(sp.endMs, viewMinMs, viewSpanMs);
                          const widthPct = Math.max(0.8, right - left);
                          return (
                            <button
                              key={sp.key}
                              type="button"
                              style={{
                                left: `${left}%`,
                                width: `${widthPct}%`,
                                minWidth: sp.kind === "anomaly" ? "14px" : "8px",
                              }}
                              onMouseEnter={() =>
                                setHoveredSpan({
                                  trackSlot: id.displaySlot,
                                  title: sp.label,
                                  detail: sp.headline,
                                  durationMs: sp.durationMs,
                                  tokens: sp.tokens,
                                  ts: Math.round(sp.endMs / 1000),
                                  isError: sp.isError,
                                })
                              }
                              onMouseLeave={() => setHoveredSpan(null)}
                              onClick={() =>
                                onInspectWorker(track.slotId, sp.nodeId)
                              }
                              className={`absolute top-1.5 h-6 rounded border px-1 text-[9.5px] font-medium truncate shadow-xs transition-transform hover:scale-y-110 hover:z-10 ${spanFillClass(
                                sp
                              )} text-white`}
                              title={`${sp.label}: ${sp.headline}`}
                            >
                              {widthPct > 5 ? sp.label : ""}
                            </button>
                          );
                        })}
                        {track.findingPins.map((pin) => {
                          const pinMs = pin.ts * 1000;
                          if (pinMs < viewMinMs || pinMs > viewMaxMs) return null;
                          const left = pct(pinMs, viewMinMs, viewSpanMs);
                          const isLive = pin.finding.liveness === "live";
                          return (
                            <button
                              key={`pin-${pin.finding.id}`}
                              type="button"
                              style={{ left: `${left}%` }}
                              onClick={() => {
                                if (pin.nodeId) onInspectNode(pin.nodeId);
                              }}
                              className={`absolute bottom-0 -translate-x-1/2 w-5 h-5 rounded-full border flex items-center justify-center shadow-sm z-10 ${
                                isLive
                                  ? "bg-emerald-500 border-emerald-200 text-white"
                                  : "bg-amber-500 border-amber-200 text-white"
                              }`}
                              title={`#${pin.finding.id} ${pin.finding.title} (${pin.finding.liveness || "unverified"})`}
                            >
                              {isLive ? (
                                <CheckCircle2 className="w-3 h-3" />
                              ) : (
                                <Gem className="w-3 h-3" />
                              )}
                            </button>
                          );
                        })}
                      </div>
                    ) : (
                      /* Worker Slot: Intent Epoch Containers + Nested Spans */
                      <div className="relative h-12">
                        {visibleEpochs.map((ep: IntentEpochModel) => {
                          const sMs = Math.max(viewMinMs, ep.startedAt * 1000);
                          const eMs = Math.max(
                            sMs + 2000,
                            ep.state === "running"
                              ? viewMaxMs
                              : ep.endedAt * 1000 + 1500
                          );
                          const left = pct(sMs, viewMinMs, viewSpanMs);
                          const right = pct(eMs, viewMinMs, viewSpanMs);
                          const widthPct = Math.max(3.5, right - left);
                          const showPersona =
                            ep.identity.personaKey !== "worker" &&
                            ep.identity.personaKey !== track.slotId;

                          return (
                            <div
                              key={ep.key}
                              style={{ left: `${left}%`, width: `${widthPct}%` }}
                              className={`absolute top-0 bottom-0 rounded-lg border px-1.5 py-0.5 flex flex-col justify-between overflow-hidden transition-colors ${epochStateStyle(
                                ep.state
                              )}`}
                            >
                              {/* Epoch Top Label Row */}
                              <button
                                type="button"
                                onClick={() =>
                                  ep.nodeId
                                    ? onInspectNode(ep.nodeId)
                                    : onInspectWorker(track.slotId, null)
                                }
                                onMouseEnter={() =>
                                  setHoveredSpan({
                                    trackSlot: id.displaySlot,
                                    title: ep.nodeId
                                      ? `意图 #${ep.nodeId} · ${ep.identity.personaName}`
                                      : `${id.displaySlot} 任务片`,
                                    detail: ep.summary,
                                    durationMs: ep.durationMs,
                                    tokens: ep.tokens,
                                    ts: ep.endedAt,
                                    isError: ep.errorCount > 0,
                                  })
                                }
                                onMouseLeave={() => setHoveredSpan(null)}
                                className="flex items-center gap-1 min-w-0 text-left text-[10px] hover:underline"
                              >
                                {ep.state === "running" && (
                                  <Radio className="w-2.5 h-2.5 text-emerald-500 animate-pulse shrink-0" />
                                )}
                                {ep.nodeId && (
                                  <span className="font-mono font-semibold text-ink-primary shrink-0">
                                    #{ep.nodeId}
                                  </span>
                                )}
                                {showPersona && (
                                  <span className="px-1 rounded bg-subtle text-[9px] text-ink-secondary shrink-0">
                                    @{ep.identity.personaName}
                                  </span>
                                )}
                                <span className="truncate text-ink-secondary">
                                  {ep.summary}
                                </span>
                                {ep.anchors[0] && (
                                  <span className="hidden xl:inline font-mono text-[9px] text-ink-muted shrink-0">
                                    [{ep.anchors[0].host}]
                                  </span>
                                )}
                              </button>

                              {/* Inner Sub-Spans Row */}
                              <div className="relative h-4 rounded bg-surface/60 border border-hairline/50 overflow-hidden">
                                {ep.spans.map((sp) => {
                                  const spDur = Math.max(ep.endedAt * 1000 - ep.startedAt * 1000, 3000);
                                  const spLeft = Math.max(
                                    0,
                                    Math.min(
                                      96,
                                      ((sp.startMs - ep.startedAt * 1000) / spDur) * 100
                                    )
                                  );
                                  const spRight = Math.max(
                                    spLeft + 2,
                                    Math.min(
                                      100,
                                      ((sp.endMs - ep.startedAt * 1000) / spDur) * 100
                                    )
                                  );
                                  return (
                                    <button
                                      key={sp.key}
                                      type="button"
                                      style={{
                                        left: `${spLeft}%`,
                                        width: `${Math.max(2, spRight - spLeft)}%`,
                                        minWidth: "5px",
                                      }}
                                      onMouseEnter={() =>
                                        setHoveredSpan({
                                          trackSlot: id.displaySlot,
                                          title: sp.label,
                                          detail: sp.headline,
                                          durationMs: sp.durationMs,
                                          tokens: sp.tokens,
                                          ts: Math.round(sp.endMs / 1000),
                                          isError: sp.isError,
                                        })
                                      }
                                      onMouseLeave={() => setHoveredSpan(null)}
                                      onClick={() =>
                                        onInspectWorker(track.slotId, ep.nodeId)
                                      }
                                      className={`absolute top-0.5 bottom-0.5 rounded-[3px] border ${spanFillClass(
                                        sp
                                      )} opacity-90 hover:opacity-100 hover:z-10`}
                                      title={`${sp.label}: ${sp.headline}`}
                                    />
                                  );
                                })}
                              </div>
                            </div>
                          );
                        })}

                        {/* Steer Injection Pins */}
                        {track.steers.map((sr) => {
                          const srMs = sr.ts * 1000;
                          if (srMs < viewMinMs || srMs > viewMaxMs) return null;
                          const left = pct(srMs, viewMinMs, viewSpanMs);
                          const adopted = sr.applied !== null;
                          return (
                            <button
                              key={sr.key}
                              type="button"
                              style={{ left: `${left}%` }}
                              onMouseEnter={() =>
                                setHoveredSpan({
                                  trackSlot: id.displaySlot,
                                  title: adopted
                                    ? `纠偏已采纳${sr.appliedTurn ? ` (第 ${sr.appliedTurn} 轮)` : ""}`
                                    : "纠偏排队中",
                                  detail: sr.instruction,
                                  durationMs: 0,
                                  tokens: 0,
                                  ts: sr.ts,
                                  isError: false,
                                })
                              }
                              onMouseLeave={() => setHoveredSpan(null)}
                              onClick={() =>
                                sr.nodeId
                                  ? onInspectNode(sr.nodeId)
                                  : onInspectWorker(track.slotId, null)
                              }
                              className={`absolute top-0 -translate-x-1/2 w-4 h-4 rounded-full border flex items-center justify-center z-20 shadow-sm ${
                                adopted
                                  ? "bg-emerald-500 border-white text-white"
                                  : "bg-amber-500 border-white text-white animate-pulse"
                              }`}
                            >
                              <Crosshair className="w-2.5 h-2.5" />
                            </button>
                          );
                        })}

                        {/* Finding Pins on Worker Epoch */}
                        {track.findingPins.map((pin) => {
                          const pMs = pin.ts * 1000;
                          if (pMs < viewMinMs || pMs > viewMaxMs) return null;
                          const left = pct(pMs, viewMinMs, viewSpanMs);
                          const isLive = pin.finding.liveness === "live";
                          return (
                            <button
                              key={`wpin-${pin.finding.id}`}
                              type="button"
                              style={{ left: `${left}%` }}
                              onMouseEnter={() =>
                                setHoveredSpan({
                                  trackSlot: id.displaySlot,
                                  title: `战果 #${pin.finding.id} · ${pin.finding.severity.toUpperCase()}`,
                                  detail: pin.finding.title,
                                  durationMs: 0,
                                  tokens: 0,
                                  ts: pin.ts,
                                  isError: false,
                                })
                              }
                              onMouseLeave={() => setHoveredSpan(null)}
                              onClick={() =>
                                pin.nodeId
                                  ? onInspectNode(pin.nodeId)
                                  : onInspectWorker(track.slotId, null)
                              }
                              className={`absolute bottom-0 -translate-x-1/2 w-4 h-4 rounded-full border flex items-center justify-center z-20 shadow-sm ${
                                isLive
                                  ? "bg-emerald-600 border-white text-white"
                                  : "bg-amber-500 border-white text-white"
                              }`}
                            >
                              <Gem className="w-2.5 h-2.5" />
                            </button>
                          );
                        })}
                      </div>
                    )}
                      </div>
                    </div>
                  </div>
                </div>
              );
            })}

            {idleTracks.length > 0 && (
              <div className="px-3 py-2 bg-subtle/35 flex items-center justify-between gap-2 text-[11px] text-ink-muted flex-wrap">
                <span>
                  已折叠 {idleTracks.length} 个当前时间窗无近期活动的槽位（
                  {idleTracks.map((t) => t.identity.displaySlot).join(" / ")}）
                </span>
                <button
                  type="button"
                  onClick={() => setShowIdleTracks(true)}
                  className="text-ink-secondary hover:text-ink-primary underline font-medium"
                >
                  展开查看历史轨道
                </button>
              </div>
            )}
            {showIdleTracks && workerFilter === "all" && (
              <div className="px-3 py-1.5 bg-subtle/35 flex justify-end text-[11px]">
                <button
                  type="button"
                  onClick={() => setShowIdleTracks(false)}
                  className="text-ink-secondary hover:text-ink-primary underline"
                >
                  折叠当前窗口无活动槽位
                </button>
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Live Hover Telemetry Readout Bar */}
      <div className="min-h-[34px] px-3 py-1.5 rounded-lg border border-hairline bg-subtle/40 text-[11px] flex items-center justify-between gap-3">
        {hoveredSpan ? (
          <>
            <div className="flex items-center gap-2 min-w-0 flex-1">
              <span className="font-mono font-semibold text-ink-primary shrink-0">
                {hoveredSpan.trackSlot}
              </span>
              <span
                className={`px-1.5 py-0.5 rounded text-[10px] font-medium shrink-0 ${
                  hoveredSpan.isError
                    ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                    : "bg-surface border border-hairline text-ink-secondary"
                }`}
              >
                {hoveredSpan.title}
              </span>
              <span className="text-ink-secondary truncate">
                {hoveredSpan.detail}
              </span>
            </div>
            <div className="flex items-center gap-2.5 shrink-0 font-mono text-[10.5px] text-ink-muted tabular-nums">
              {hoveredSpan.durationMs > 0 && (
                <span>耗时 {formatDurationMs(hoveredSpan.durationMs)}</span>
              )}
              {hoveredSpan.tokens > 0 && (
                <span>{formatNumber(hoveredSpan.tokens)} tok</span>
              )}
              <span>{formatTimeAgo(hoveredSpan.ts)}</span>
            </div>
          </>
        ) : (
          <div className="text-ink-muted flex items-center gap-2">
            <GitBranch className="w-3.5 h-3.5 shrink-0" />
            <span>
              悬停任意时间片/工具跨度查看耗时与详情，点击意图条带可在右侧打开因果节点检查器。
            </span>
          </div>
        )}
      </div>
    </div>
  );
});
