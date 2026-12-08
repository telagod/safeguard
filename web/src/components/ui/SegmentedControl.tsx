import { ReactNode } from "react";
import { cn } from "../../lib/cn";

export interface SegmentedOption<T extends string> {
  value: T;
  label: ReactNode;
  count?: number;
  icon?: ReactNode;
  title?: string;
  testId?: string;
  accentClass?: string;
}

/** Canonical segmented tab/filter control used across all console workspaces. */
export function SegmentedControl<T extends string>({
  value,
  onChange,
  options,
  size = "sm",
  tone = "surface",
  className,
  ariaLabel,
}: {
  value: T;
  onChange: (next: T) => void;
  options: ReadonlyArray<SegmentedOption<T>>;
  size?: "xs" | "sm";
  tone?: "surface" | "inverse";
  className?: string;
  ariaLabel?: string;
}) {
  return (
    <div
      role="tablist"
      aria-label={ariaLabel}
      className={cn(
        "inline-flex items-center gap-0.5 p-0.5 rounded-lg bg-subtle border border-hairline max-w-full overflow-x-auto no-scrollbar",
        className
      )}
    >
      {options.map((opt) => {
        const active = value === opt.value;
        return (
          <button
            key={opt.value}
            type="button"
            role="tab"
            aria-selected={active}
            title={opt.title}
            data-testid={opt.testId}
            onClick={() => onChange(opt.value)}
            className={cn(
              "inline-flex items-center justify-center gap-1.5 rounded-md font-medium whitespace-nowrap transition-colors shrink-0",
              size === "xs" ? "h-6 px-2 text-[11.5px]" : "h-7 px-2.5 text-xs",
              active
                ? tone === "inverse"
                  ? "bg-inverse text-ink-inverse shadow-sm"
                  : "bg-surface text-ink-primary shadow-sm"
                : cn(
                    "text-ink-muted hover:text-ink-primary hover:bg-surface/50",
                    opt.accentClass
                  )
            )}
          >
            {opt.icon}
            <span>{opt.label}</span>
            {opt.count !== undefined && (
              <span
                className={cn(
                  "font-mono text-[10.5px] tabular-nums",
                  active ? "opacity-80" : "text-ink-muted"
                )}
              >
                {opt.count}
              </span>
            )}
          </button>
        );
      })}
    </div>
  );
}
