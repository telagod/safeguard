"use client";

import { cn } from "@/lib/utils";

/** Lightweight inline SVG sparkline for host CPU/memory/load trends. */
export function Sparkline({
  values,
  max = 100,
  className,
  strokeClassName = "text-primary",
  label,
}: {
  values: number[];
  max?: number;
  className?: string;
  strokeClassName?: string;
  label: string;
}) {
  const width = 160;
  const height = 36;
  const pad = 2;

  if (values.length < 2) {
    return (
      <div className={cn("bg-muted/30 flex h-9 w-full items-center justify-center rounded text-[10px]", className)}>
        —
      </div>
    );
  }

  const ceiling = Math.max(max, ...values, 1);
  const step = (width - pad * 2) / (values.length - 1);
  const points = values.map((v, idx) => {
    const x = pad + idx * step;
    const clamped = Math.max(0, Math.min(ceiling, v));
    const y = height - pad - (clamped / ceiling) * (height - pad * 2);
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });

  const areaPoints = `${pad},${height - pad} ${points.join(" ")} ${(width - pad).toFixed(1)},${height - pad}`;

  return (
    <svg
      viewBox={`0 0 ${width} ${height}`}
      preserveAspectRatio="none"
      role="img"
      aria-label={label}
      className={cn("h-9 w-full overflow-visible", strokeClassName, className)}
    >
      <polygon points={areaPoints} fill="currentColor" fillOpacity={0.12} />
      <polyline
        points={points.join(" ")}
        fill="none"
        stroke="currentColor"
        strokeWidth={1.75}
        strokeLinecap="round"
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}
