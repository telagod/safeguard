import { useMemo, useState } from "react";
import { formatNumber } from "../../lib/format";
import { DailyTokenStat } from "../../types";

export function TokenChart({ data }: { data: DailyTokenStat[] }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const maxTotal = useMemo(() => {
    let m = 1;
    for (const d of data) {
      const tot =
        (d.cache_read_tokens || 0) +
        (d.input_tokens || 0) +
        (d.output_tokens || 0);
      if (tot > m) m = tot;
    }
    return m;
  }, [data]);

  const activeIdx = hoverIdx !== null && data[hoverIdx] ? hoverIdx : data.length - 1;
  const active = data[activeIdx] ?? null;

  if (data.length === 0) {
    return (
      <div className="h-44 rounded-lg border border-dashed border-slate-200 dark:border-slate-800 flex items-center justify-center text-xs text-slate-400">
        近 14 日暂无模型调用数据
      </div>
    );
  }

  const activeTotal = active
    ? (active.cache_read_tokens || 0) +
      (active.input_tokens || 0) +
      (active.output_tokens || 0)
    : 0;
  const activeCachePct =
    active && activeTotal > 0
      ? (((active.cache_read_tokens || 0) / activeTotal) * 100).toFixed(1)
      : "0.0";

  // Chart coordinate system
  const chartW = 360;
  const chartH = 124;
  const padLeft = 36;
  const padRight = 8;
  const padTop = 10;
  const padBottom = 22;
  const plotW = chartW - padLeft - padRight;
  const plotH = chartH - padTop - padBottom;
  const slotW = plotW / Math.max(1, data.length);
  const barW = Math.max(8, Math.min(16, slotW - 6));

  const yTicks = [
    { val: maxTotal, y: padTop },
    { val: Math.round(maxTotal / 2), y: padTop + plotH / 2 },
    { val: 0, y: padTop + plotH },
  ];

  const labelStep = data.length > 10 ? 3 : data.length > 6 ? 2 : 1;

  return (
    <div className="space-y-3">
      {/* Structured Active Day Readout Bar */}
      {active && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px] px-3 py-2 rounded-lg bg-[var(--bg-subtle)]">
          <div className="flex items-center gap-2 font-mono tabular-nums">
            <span className="font-semibold text-slate-900 dark:text-[#F3F1EC]">
              {active.day || "—"}
            </span>
            <span className="text-slate-400">·</span>
            <span className="text-slate-500 dark:text-slate-400">
              {active.calls} 次调用
            </span>
            <span className="px-1.5 py-0.5 rounded bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 text-[10.5px] font-medium">
              KV {activeCachePct}%
            </span>
          </div>
          <div className="flex items-center gap-3 font-mono text-[11px] tabular-nums text-slate-600 dark:text-slate-300">
            <span className="inline-flex items-center gap-1">
              <span className="w-2 h-2 rounded-[2px] bg-emerald-500" />
              缓存 {formatNumber(active.cache_read_tokens)}
            </span>
            <span className="inline-flex items-center gap-1">
              <span className="w-2 h-2 rounded-[2px] bg-slate-500 dark:bg-slate-400" />
              入 {formatNumber(active.input_tokens)}
            </span>
            <span className="inline-flex items-center gap-1">
              <span className="w-2 h-2 rounded-[2px] bg-amber-500" />
              出 {formatNumber(active.output_tokens)}
            </span>
          </div>
        </div>
      )}

      {/* SVG Plot with Gridlines, Y-axis Ticks, X-axis Dates & Active Column Band */}
      <svg
        viewBox={`0 0 ${chartW} ${chartH}`}
        className="w-full h-36 select-none"
        role="img"
        aria-label="近 14 日 Token 消耗趋势图"
        onMouseLeave={() => setHoverIdx(null)}
      >
        {/* Horizontal dashed gridlines & Y ticks */}
        {yTicks.map((t, i) => (
          <g key={i}>
            <line
              x1={padLeft}
              y1={t.y}
              x2={chartW - padRight}
              y2={t.y}
              stroke="currentColor"
              className="text-slate-300/70 dark:text-slate-700/70"
              strokeWidth={i === 2 ? 1 : 0.75}
              strokeDasharray={i === 2 ? undefined : "2.5 2.5"}
            />
            <text
              x={padLeft - 6}
              y={t.y + 3}
              textAnchor="end"
              className="fill-slate-400 dark:fill-slate-500 text-[8.5px] font-mono tabular-nums"
            >
              {formatNumber(t.val)}
            </text>
          </g>
        ))}

        {/* Columns */}
        {data.map((d, idx) => {
          const slotX = padLeft + idx * slotW;
          const x = slotX + (slotW - barW) / 2;
          const isSelected = idx === activeIdx;
          const cacheH = ((d.cache_read_tokens || 0) / maxTotal) * plotH;
          const inputH = ((d.input_tokens || 0) / maxTotal) * plotH;
          const outputH = ((d.output_tokens || 0) / maxTotal) * plotH;
          const baseY = padTop + plotH;
          const yOut = baseY - outputH;
          const yIn = yOut - inputH;
          const yCache = yIn - cacheH;
          const shortDate = (d.day || "").slice(5); // MM-DD
          const showLabel =
            idx === 0 || idx === data.length - 1 || idx % labelStep === 0;

          return (
            <g
              key={d.day || idx}
              className="cursor-pointer"
              onMouseEnter={() => setHoverIdx(idx)}
              onClick={() => setHoverIdx(idx)}
            >
              {/* Active highlight band */}
              <rect
                x={slotX + 1}
                y={padTop - 2}
                width={Math.max(4, slotW - 2)}
                height={plotH + 4}
                rx={3}
                className={
                  isSelected
                    ? "fill-slate-900/[0.05] dark:fill-white/[0.06]"
                    : "fill-transparent"
                }
              />
              {cacheH > 0 && (
                <rect
                  x={x}
                  y={yCache}
                  width={barW}
                  height={Math.max(1.5, cacheH)}
                  rx={1.5}
                  className={isSelected ? "fill-emerald-500" : "fill-emerald-500/75"}
                />
              )}
              {inputH > 0 && (
                <rect
                  x={x}
                  y={yIn}
                  width={barW}
                  height={Math.max(1.5, inputH)}
                  rx={1.5}
                  className={
                    isSelected
                      ? "fill-slate-600 dark:fill-slate-300"
                      : "fill-slate-500/70 dark:fill-slate-500/80"
                  }
                />
              )}
              {outputH > 0 && (
                <rect
                  x={x}
                  y={yOut}
                  width={barW}
                  height={Math.max(1.5, outputH)}
                  rx={1.5}
                  className={isSelected ? "fill-amber-500" : "fill-amber-500/80"}
                />
              )}
              {showLabel && (
                <text
                  x={slotX + slotW / 2}
                  y={chartH - 5}
                  textAnchor="middle"
                  className={
                    isSelected
                      ? "fill-slate-900 dark:fill-slate-100 text-[8.5px] font-mono font-semibold"
                      : "fill-slate-400 dark:fill-slate-500 text-[8.5px] font-mono"
                  }
                >
                  {shortDate}
                </text>
              )}
            </g>
          );
        })}
      </svg>
    </div>
  );
}
