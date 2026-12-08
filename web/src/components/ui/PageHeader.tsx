import { ReactNode } from "react";
import { cn } from "../../lib/cn";

/** Compact single-row page header with optional badge, subtitle, and right actions. */
export function PageHeader({
  title,
  subtitle,
  badge,
  actions,
  bottomSlot,
  compact = false,
  className,
}: {
  title: ReactNode;
  subtitle?: ReactNode;
  badge?: ReactNode;
  actions?: ReactNode;
  bottomSlot?: ReactNode;
  compact?: boolean;
  className?: string;
}) {
  return (
    <div className={cn("space-y-3", className)}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2.5 flex-wrap">
            <h1
              className={cn(
                "font-semibold tracking-[-0.02em] text-ink-primary",
                compact ? "text-[16px]" : "text-[19px] sm:text-[21px]"
              )}
            >
              {title}
            </h1>
            {badge}
          </div>
          {subtitle && (
            <p className="text-xs text-ink-muted mt-0.5 truncate">{subtitle}</p>
          )}
        </div>

        {actions && (
          <div className="flex flex-wrap items-center gap-2 shrink-0">
            {actions}
          </div>
        )}
      </div>

      {bottomSlot}
    </div>
  );
}
