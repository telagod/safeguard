import { HTMLAttributes, ReactNode } from "react";
import { cn } from "../../lib/cn";

export type BadgeTone =
  | "neutral"
  | "emerald"
  | "rose"
  | "orange"
  | "amber"
  | "sky"
  | "inverse";

const BADGE_TONE_CLS: Record<BadgeTone, string> = {
  neutral: "bg-subtle text-ink-secondary border-hairline",
  emerald:
    "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
  rose: "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/30",
  orange:
    "bg-orange-500/12 text-orange-700 dark:text-orange-300 border-orange-500/30",
  amber:
    "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30",
  sky: "bg-sky-500/12 text-sky-700 dark:text-sky-300 border-sky-500/30",
  inverse: "bg-inverse text-ink-inverse border-transparent",
};

const DOT_TONE_CLS: Record<BadgeTone, string> = {
  neutral: "bg-ink-muted",
  emerald: "bg-emerald-500",
  rose: "bg-rose-500",
  orange: "bg-orange-500",
  amber: "bg-amber-500",
  sky: "bg-sky-500",
  inverse: "bg-inverse",
};

export interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  tone?: BadgeTone;
  mono?: boolean;
  children: ReactNode;
}

/** Compact status pill with uniform padding and semantic coloring. */
export function Badge({
  tone = "neutral",
  mono = false,
  className,
  children,
  ...props
}: BadgeProps) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 px-1.5 py-0.5 rounded border text-[11px] font-medium leading-none whitespace-nowrap",
        mono && "font-mono tabular-nums",
        BADGE_TONE_CLS[tone],
        className
      )}
      {...props}
    >
      {children}
    </span>
  );
}

/** Minimal status indicator dot with optional pulse animation. */
export function StatusDot({
  tone = "neutral",
  pulse = false,
  className,
}: {
  tone?: BadgeTone;
  pulse?: boolean;
  className?: string;
}) {
  return (
    <span
      className={cn(
        "inline-block w-1.5 h-1.5 rounded-full shrink-0",
        DOT_TONE_CLS[tone],
        pulse && "animate-pulse",
        className
      )}
    />
  );
}
