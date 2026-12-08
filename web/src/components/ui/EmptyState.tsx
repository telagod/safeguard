import { ReactNode } from "react";
import { cn } from "../../lib/cn";

/** Consistent empty state container with icon, message, and optional CTA. */
export function EmptyState({
  icon,
  title,
  description,
  action,
  className,
}: {
  icon?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center text-center py-12 px-4 space-y-2",
        className
      )}
    >
      {icon && <div className="text-ink-subtle mb-1">{icon}</div>}
      <div className="text-[13px] font-medium text-ink-secondary">{title}</div>
      {description && (
        <p className="text-xs text-ink-muted max-w-sm leading-relaxed">
          {description}
        </p>
      )}
      {action && <div className="pt-2">{action}</div>}
    </div>
  );
}
