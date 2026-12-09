import { memo, useCallback, useMemo, useRef, useState } from "react";
import {
  CheckCircle2,
  Crosshair,
  FolderOpen,
  Gem,
  GitFork,
  Lightbulb,
  Maximize2,
  Minus,
  Plus,
  Radio,
  Search,
  Target,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import { RISK_BADGE } from "../../lib/format";
import {
  AgentRecord,
  ExplorationNodeItem,
  Finding,
  TaskGraphOverview,
} from "../../types";
import {
  buildExplorationGraphLayout,
  computeLineageSet,
  GraphFilterMode,
  PositionedGraphNode,
} from "./graphLayout";
import { SteerTargetInfo } from "./timelineModel";

function edgeStroke(rel: string, isAnimated: boolean): string {
  if (rel === "proves") return "#10b981";
  if (rel === "yields" || rel === "derived_from") return "#0ea5e9";
  if (rel === "covers") return "#94a3b8";
  return isAnimated ? "#34d399" : "#64748b";
}

function nodeCardClasses(
  node: PositionedGraphNode,
  isSelected: boolean,
  isDimmed: boolean
): string {
  const base =
    "absolute rounded-xl border p-2.5 text-left transition-all select-none flex flex-col justify-between gap-1.5 shadow-sm";
  const dim = isDimmed ? "opacity-25 hover:opacity-80" : "opacity-100";
  const ring = isSelected ? "ring-2 ring-emerald-500 border-emerald-500" : "";

  if (node.kind === "fact_cluster") {
    return `${base} ${dim} ${ring} border-dashed border-sky-500/50 bg-sky-500/[0.06] hover:bg-sky-500/[0.12] cursor-pointer`;
  }
  if (node.kind === "goal" || node.kind === "hint") {
    const achieved = node.state === "achieved" || node.state === "done";
    return `${base} ${dim} ${ring} ${
      achieved
        ? "border-emerald-500/45 bg-emerald-500/[0.06]"
        : "border-hairline bg-surface hover:border-edge-strong"
    } cursor-pointer`;
  }
  if (node.kind === "finding") {
    const isLive = node.finding?.liveness === "live";
    return `${base} ${dim} ${ring} ${
      isLive
        ? "border-emerald-500/60 bg-emerald-500/[0.09] dark:bg-emerald-500/[0.14]"
        : "border-amber-500/45 bg-amber-500/[0.06]"
    } cursor-pointer`;
  }
  if (node.kind === "intent") {
    if (node.state === "running") {
      return `${base} ${dim} ${ring} border-emerald-500/60 bg-emerald-500/[0.08] cursor-pointer`;
    }
    if (node.state === "blocked" || node.state === "failed") {
      return `${base} ${dim} ${ring} border-rose-500/45 bg-rose-500/[0.06] cursor-pointer`;
    }
    return `${base} ${dim} ${ring} border-hairline bg-surface hover:border-edge-strong cursor-pointer`;
  }
  return `${base} ${dim} ${ring} border-sky-500/30 bg-sky-500/[0.04] hover:border-sky-500/60 cursor-pointer`;
}

/** Interactive causal DAG visualization of exploration goals, intents, facts, and verified loot. */
export const ExplorationGraphView = memo(function ExplorationGraphView({
  overview,
  taskFindings,
  agents,
  selectedNodeId,
  onInspectNode,
  onTargetWorker,
  onJumpLootTab,
}: {
  overview: TaskGraphOverview | null;
  taskFindings: Finding[];
  agents: AgentRecord[];
  selectedNodeId?: number | null;
  onInspectNode: (nodeId: number, hint?: ExplorationNodeItem | null) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onJumpLootTab: () => void;
}) {
  const [filterMode, setFilterMode] = useState<GraphFilterMode>("all");
  const [searchQuery, setSearchQuery] = useState("");
  const [expandedClusters, setExpandedClusters] = useState<Record<string, boolean>>({});
  const [hoveredKey, setHoveredKey] = useState<string | null>(null);
  const [scale, setScale] = useState(0.95);
  const [pan, setPan] = useState({ x: 16, y: 12 });
  const dragRef = useRef<{
    active: boolean;
    startX: number;
    startY: number;
    origX: number;
    origY: number;
  }>({ active: false, startX: 0, startY: 0, origX: 0, origY: 0 });
  const viewportRef = useRef<HTMLDivElement | null>(null);

  const layout = useMemo(
    () =>
      buildExplorationGraphLayout({
        overview,
        findings: taskFindings,
        agents,
        filterMode,
        expandedClusterIds: expandedClusters,
        searchQuery,
      }),
    [overview, taskFindings, agents, filterMode, expandedClusters, searchQuery]
  );

  const selectedKey =
    selectedNodeId != null ? `n-${selectedNodeId}` : null;
  const focusKey = hoveredKey || selectedKey;

  const lineageSet = useMemo(
    () => computeLineageSet(focusKey, layout.edges),
    [focusKey, layout.edges]
  );

  const nodeByKey = useMemo(() => {
    const map = new Map<string, PositionedGraphNode>();
    for (const n of layout.nodes) map.set(n.id, n);
    return map;
  }, [layout.nodes]);

  const handleFitView = useCallback(() => {
    const el = viewportRef.current;
    if (!el || layout.width <= 0 || layout.height <= 0) {
      setScale(1);
      setPan({ x: 12, y: 12 });
      return;
    }
    const vw = el.clientWidth;
    const vh = el.clientHeight;
    const fitScale = Math.max(
      0.45,
      Math.min(1.08, Math.min((vw - 24) / layout.width, (vh - 24) / layout.height))
    );
    setScale(Number(fitScale.toFixed(2)));
    setPan({
      x: Math.max(8, Math.round((vw - layout.width * fitScale) / 2)),
      y: Math.max(8, Math.round((vh - layout.height * fitScale) / 2)),
    });
  }, [layout.width, layout.height]);

  return (
    <div className="space-y-2.5">
      {/* Top Toolbar */}
      <div className="flex items-center justify-between gap-2 flex-wrap px-0.5">
        <div className="flex items-center gap-2 flex-wrap">
          <span className="sg-kicker inline-flex items-center gap-1.5">
            <GitFork className="w-3.5 h-3.5" />
            <span>
              探索因果图谱 ({layout.stats.goals} 目标 · {layout.stats.intents} 意图 ·{" "}
              {layout.stats.facts} 事实 · {layout.stats.findings} 战果)
            </span>
          </span>

          <div className="inline-flex items-center rounded-lg border border-hairline bg-surface p-0.5 text-[11px]">
            {(
              [
                { id: "all", label: "全景拓扑" },
                { id: "active", label: "活跃路径" },
                { id: "loot_lineage", label: "战果溯源" },
              ] as const
            ).map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => setFilterMode(opt.id)}
                className={`px-2 py-0.5 rounded-md transition-colors ${
                  filterMode === opt.id
                    ? "bg-inverse text-ink-inverse font-medium"
                    : "text-ink-muted hover:text-ink-primary"
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>

        <div className="flex items-center gap-1.5 flex-wrap">
          <div className="relative">
            <Search className="w-3 h-3 text-ink-muted absolute left-2 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="text"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder="搜索节点 / Host / #ID"
              className="sg-input h-7 pl-6 pr-2 text-[11px] w-40 sm:w-48"
            />
          </div>

          <div className="inline-flex items-center rounded-lg border border-hairline bg-surface text-[11px]">
            <button
              type="button"
              onClick={() => setScale((s) => Math.max(0.4, Number((s - 0.1).toFixed(2))))}
              className="p-1.5 text-ink-muted hover:text-ink-primary"
              title="缩小"
            >
              <Minus className="w-3 h-3" />
            </button>
            <button
              type="button"
              onClick={() => {
                setScale(1);
                setPan({ x: 16, y: 12 });
              }}
              className="px-1.5 font-mono text-[10.5px] text-ink-secondary hover:text-ink-primary tabular-nums"
              title="重置为 100%"
            >
              {Math.round(scale * 100)}%
            </button>
            <button
              type="button"
              onClick={() => setScale((s) => Math.min(1.6, Number((s + 0.1).toFixed(2))))}
              className="p-1.5 text-ink-muted hover:text-ink-primary"
              title="放大"
            >
              <Plus className="w-3 h-3" />
            </button>
            <button
              type="button"
              onClick={handleFitView}
              className="p-1.5 border-l border-hairline text-ink-muted hover:text-ink-primary"
              title="自适应画布"
            >
              <Maximize2 className="w-3 h-3" />
            </button>
          </div>
        </div>
      </div>

      {/* Interactive DAG Viewport */}
      {layout.nodes.length === 0 ? (
        <div className="sg-card p-10 text-center space-y-2">
          <div className="text-xs font-semibold text-ink-primary">
            当前筛选条件下暂无探索图谱节点
          </div>
          <p className="text-[11px] text-ink-muted">
            {filterMode !== "all"
              ? "可切换回「全景拓扑」查看完整 Goal → Intent → Fact → Finding 因果链。"
              : "任务启动并写入探索节点后将自动绘制结构化 DAG。"}
          </p>
        </div>
      ) : (
        <div
          ref={viewportRef}
          onPointerDown={(e) => {
            if ((e.target as HTMLElement).closest("[data-graph-node]")) return;
            dragRef.current = {
              active: true,
              startX: e.clientX,
              startY: e.clientY,
              origX: pan.x,
              origY: pan.y,
            };
            (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
          }}
          onPointerMove={(e) => {
            if (!dragRef.current.active) return;
            const dx = e.clientX - dragRef.current.startX;
            const dy = e.clientY - dragRef.current.startY;
            setPan({
              x: dragRef.current.origX + dx,
              y: dragRef.current.origY + dy,
            });
          }}
          onPointerUp={() => {
            dragRef.current.active = false;
          }}
          onWheel={(e) => {
            if (!e.ctrlKey && !e.metaKey) return;
            e.preventDefault();
            const delta = e.deltaY < 0 ? 0.08 : -0.08;
            setScale((s) =>
              Math.max(0.4, Math.min(1.6, Number((s + delta).toFixed(2))))
            );
          }}
          className="relative h-[520px] xl:h-[600px] rounded-xl border border-hairline bg-surface overflow-hidden cursor-grab active:cursor-grabbing"
          style={{
            backgroundImage:
              "radial-gradient(circle, rgba(148,163,184,0.18) 1px, transparent 1px)",
            backgroundSize: "20px 20px",
          }}
        >
          {/* Pan / Zoom Transform Plane */}
          <div
            style={{
              width: layout.width,
              height: layout.height,
              transform: `translate(${pan.x}px, ${pan.y}px) scale(${scale})`,
              transformOrigin: "0 0",
            }}
            className="relative"
          >
            {/* SVG Cubic Bezier Edge Layer */}
            <svg
              width={layout.width}
              height={layout.height}
              className="absolute inset-0 pointer-events-none"
            >
              {layout.edges.map((edge) => {
                const src = nodeByKey.get(edge.srcKey);
                const dst = nodeByKey.get(edge.dstKey);
                if (!src || !dst) return null;
                const sx = src.x + src.width;
                const sy = src.y + src.height / 2;
                const tx = dst.x;
                const ty = dst.y + dst.height / 2;
                const dx = Math.max(36, Math.abs(tx - sx) * 0.5);
                const d = `M ${sx} ${sy} C ${sx + dx} ${sy}, ${tx - dx} ${ty}, ${tx} ${ty}`;
                const inLineage =
                  !lineageSet ||
                  (lineageSet.has(edge.srcKey) && lineageSet.has(edge.dstKey));
                const color = edgeStroke(edge.rel, edge.isAnimated);

                return (
                  <g
                    key={edge.key}
                    opacity={lineageSet ? (inLineage ? 0.92 : 0.16) : 0.65}
                  >
                    <path
                      d={d}
                      fill="none"
                      stroke={color}
                      strokeWidth={inLineage && lineageSet ? 2.2 : 1.5}
                      strokeDasharray={
                        edge.rel === "covers" || edge.isAnimated ? "6 4" : undefined
                      }
                    >
                      {edge.isAnimated && (
                        <animate
                          attributeName="stroke-dashoffset"
                          from="20"
                          to="0"
                          dur="1.1s"
                          repeatCount="indefinite"
                        />
                      )}
                    </path>
                    <circle cx={tx} cy={ty} r={2.8} fill={color} />
                  </g>
                );
              })}
            </svg>

            {/* Positioned Node Cards */}
            {layout.nodes.map((node) => {
              const isSelected = selectedKey === node.id;
              const isDimmed = Boolean(lineageSet && !lineageSet.has(node.id));
              const sev = node.finding
                ? RISK_BADGE[node.finding.severity] || RISK_BADGE.info
                : null;

              return (
                <div
                  key={node.id}
                  data-graph-node="1"
                  style={{
                    left: node.x,
                    top: node.y,
                    width: node.width,
                    height: node.height,
                  }}
                  onMouseEnter={() => setHoveredKey(node.id)}
                  onMouseLeave={() => setHoveredKey(null)}
                  onClick={() => {
                    if (node.kind === "fact_cluster") {
                      setExpandedClusters((prev) => ({
                        ...prev,
                        [node.id]: true,
                      }));
                      return;
                    }
                    if (node.numericId != null) {
                      onInspectNode(node.numericId, {
                        id: node.numericId,
                        kind: node.rawKind,
                        state: node.state,
                        priority: node.priority,
                        summary: node.summary,
                        owner: node.owner,
                        created_at: 0,
                      });
                    } else if (node.kind === "finding") {
                      if (node.finding?.node_id) {
                        onInspectNode(node.finding.node_id);
                      } else {
                        onJumpLootTab();
                      }
                    }
                  }}
                  className={nodeCardClasses(node, isSelected, isDimmed)}
                >
                  {/* Node Card Header */}
                  <div className="flex items-center justify-between gap-1.5 min-w-0">
                    <div className="flex items-center gap-1.5 min-w-0">
                      {node.kind === "goal" && (
                        <Target className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
                      )}
                      {node.kind === "hint" && (
                        <Lightbulb className="w-3.5 h-3.5 text-amber-500 shrink-0" />
                      )}
                      {node.kind === "intent" && node.identity && (
                        <AgentAvatar
                          avatar={node.identity.avatar}
                          color={node.identity.color}
                          size="xs"
                          className="!w-4 !h-4 !rounded"
                        />
                      )}
                      {node.kind === "fact_cluster" && (
                        <FolderOpen className="w-3.5 h-3.5 text-sky-600 dark:text-sky-400 shrink-0" />
                      )}
                      {node.kind === "finding" &&
                        (node.finding?.liveness === "live" ? (
                          <CheckCircle2 className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
                        ) : (
                          <Gem className="w-3.5 h-3.5 text-amber-500 shrink-0" />
                        ))}

                      <span className="font-mono text-[10.5px] font-semibold text-ink-primary truncate">
                        {node.kind === "fact_cluster"
                          ? "事实聚合簇"
                          : node.finding
                          ? `战果 #${node.finding.id}`
                          : node.numericId != null
                          ? `#${node.numericId}`
                          : node.rawKind}
                      </span>

                      {node.kind === "intent" && node.identity && (
                        <span className="text-[10px] text-ink-muted truncate">
                          {node.identity.displaySlot}
                        </span>
                      )}
                    </div>

                    <div className="flex items-center gap-1 shrink-0">
                      {sev && (
                        <span
                          className={`px-1 py-0 rounded border text-[9.5px] font-medium ${sev.cls}`}
                        >
                          {sev.label}
                        </span>
                      )}
                      {node.finding?.liveness === "live" && (
                        <span className="px-1 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[9.5px] font-mono font-semibold">
                          LIVE {node.finding.value_tier || "P1"}
                        </span>
                      )}
                      {node.kind !== "fact_cluster" && !node.finding && (
                        <span
                          className={`inline-flex items-center gap-0.5 px-1.5 py-0 rounded text-[9.5px] font-mono ${
                            node.state === "running"
                              ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 font-semibold"
                              : node.state === "blocked" || node.state === "failed"
                              ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                              : "bg-subtle text-ink-muted"
                          }`}
                        >
                          {node.state === "running" && (
                            <Radio className="w-2.5 h-2.5 animate-pulse" />
                          )}
                          <span>{node.state}</span>
                        </span>
                      )}
                    </div>
                  </div>

                  {/* Node Summary */}
                  <div className="text-[11px] text-ink-primary leading-snug line-clamp-2 break-words">
                    {node.summary}
                  </div>

                  {/* Node Footer: Anchor Host + Inline Quick Steer */}
                  {(node.anchors.length > 0 ||
                    (node.kind === "intent" &&
                      node.state === "running" &&
                      node.numericId != null)) && (
                    <div className="flex items-center justify-between gap-1.5 pt-0.5">
                      <span className="font-mono text-[9.5px] text-ink-muted truncate">
                        {node.anchors[0]
                          ? `${node.anchors[0].host}${
                              node.anchors[0].port ? `:${node.anchors[0].port}` : ""
                            }`
                          : ""}
                        {node.anchors.length > 1 ? ` +${node.anchors.length - 1}` : ""}
                      </span>
                      {node.kind === "intent" &&
                        node.state === "running" &&
                        node.numericId != null && (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              onTargetWorker({
                                intentId: node.numericId!,
                                worker:
                                  node.identity?.slotId || node.owner || "worker",
                                summary: node.summary,
                              });
                            }}
                            className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded bg-surface border border-hairline hover:border-emerald-500 text-[9.5px] text-ink-primary shrink-0"
                            title="定向纠偏此运行中意图"
                          >
                            <Crosshair className="w-2.5 h-2.5 text-emerald-600" />
                            <span>纠偏</span>
                          </button>
                        )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>

          {/* Floating Bottom-Right Legend + Quick Controls */}
          <div className="absolute bottom-2.5 left-3 right-3 flex items-center justify-between gap-2 pointer-events-none">
            <div className="pointer-events-auto inline-flex items-center gap-3 px-2.5 py-1 rounded-lg border border-hairline bg-surface/90 backdrop-blur-sm text-[10px] text-ink-muted">
              <span className="inline-flex items-center gap-1">
                <span className="w-2.5 h-0.5 bg-slate-500" />
                拆解派发
              </span>
              <span className="inline-flex items-center gap-1">
                <span className="w-2.5 h-0.5 bg-sky-500" />
                产出事实
              </span>
              <span className="inline-flex items-center gap-1">
                <span className="w-2.5 h-0.5 bg-emerald-500" />
                实证战果
              </span>
              {Object.keys(expandedClusters).length > 0 && (
                <button
                  type="button"
                  onClick={() => setExpandedClusters({})}
                  className="text-sky-600 dark:text-sky-400 hover:underline font-medium"
                >
                  折叠全部事实簇
                </button>
              )}
            </div>

            <div className="hidden sm:block text-[10px] px-2 py-1 rounded-lg bg-surface/85 border border-hairline text-ink-muted">
              拖拽画布平移 · Ctrl/Cmd+滚轮缩放 · 悬停高亮血缘
            </div>
          </div>
        </div>
      )}
    </div>
  );
});
