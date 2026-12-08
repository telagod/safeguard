import { cn } from "../../lib/cn";

export function Skeleton({ className }: { className?: string }) {
  return (
    <div
      className={cn(
        "animate-pulse rounded-md bg-slate-200/80 dark:bg-slate-800/80",
        className
      )}
    />
  );
}

export function SkeletonTable({ rows = 6, cols = 5 }: { rows?: number; cols?: number }) {
  return (
    <div className="divide-y divide-slate-200/70 dark:divide-slate-800/70">
      {Array.from({ length: rows }).map((_, rIdx) => (
        <div key={rIdx} className="px-4 py-3 flex items-center gap-4">
          <Skeleton className="h-4 w-4 rounded shrink-0" />
          <Skeleton className="h-5 w-11 rounded shrink-0" />
          <div className="flex-1 min-w-0 space-y-1.5">
            <Skeleton className="h-3.5 w-2/3 max-w-[260px]" />
            <Skeleton className="h-2.5 w-1/3 max-w-[140px]" />
          </div>
          {Array.from({ length: Math.max(0, cols - 3) }).map((__, cIdx) => (
            <Skeleton key={cIdx} className="hidden sm:block h-4 w-20 shrink-0" />
          ))}
        </div>
      ))}
    </div>
  );
}

export function SkeletonList({ rows = 4 }: { rows?: number }) {
  return (
    <div className="divide-y divide-slate-200/70 dark:divide-slate-800/70">
      {Array.from({ length: rows }).map((_, idx) => (
        <div key={idx} className="py-3 flex items-center justify-between gap-3">
          <div className="flex-1 min-w-0 space-y-1.5">
            <Skeleton className="h-3.5 w-3/4" />
            <Skeleton className="h-2.5 w-1/2" />
          </div>
          <Skeleton className="h-6 w-16 rounded-md shrink-0" />
        </div>
      ))}
    </div>
  );
}
