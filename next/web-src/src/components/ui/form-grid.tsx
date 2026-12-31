import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

const FORM_GRID_COLS: Record<1 | 2 | 3, string> = {
  1: "grid-cols-1",
  2: "grid-cols-1 sm:grid-cols-2",
  3: "grid-cols-1 sm:grid-cols-2 lg:grid-cols-3",
};

/** Responsive form field grid: 1 column on mobile, up to 2 on sm, up to 3 on lg. */
export function FormGrid({
  cols = 2,
  className,
  children,
}: {
  cols?: 1 | 2 | 3;
  className?: string;
  children: ReactNode;
}) {
  return <div className={cn("grid min-w-0 gap-3", FORM_GRID_COLS[cols], className)}>{children}</div>;
}

/** Responsive key/value definition list that stacks vertically on narrow screens. */
export function KeyValueGrid({
  cols = 1,
  className,
  children,
}: {
  cols?: 1 | 2;
  className?: string;
  children: ReactNode;
}) {
  return (
    <dl className={cn("grid min-w-0 gap-2.5", cols === 2 ? "grid-cols-1 sm:grid-cols-2" : "grid-cols-1", className)}>
      {children}
    </dl>
  );
}

export function KeyValueItem({
  label,
  value,
  mono = false,
  className,
}: {
  label: ReactNode;
  value: ReactNode;
  mono?: boolean;
  className?: string;
}) {
  return (
    <div className={cn("grid min-w-0 gap-0.5 sm:grid-cols-[minmax(110px,150px)_minmax(0,1fr)] sm:items-baseline sm:gap-3", className)}>
      <dt className="text-muted-foreground text-xs">{label}</dt>
      <dd className={cn("min-w-0 text-sm break-words", mono && "font-mono text-xs")}>{value}</dd>
    </div>
  );
}
