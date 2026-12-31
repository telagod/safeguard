"use client";

import type { ReactNode } from "react";
import { AlertCircleIcon, RefreshCwIcon } from "lucide-react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

export function ListSkeleton({ rows = 5, className }: { rows?: number; className?: string }) {
  return (
    <div className={cn("grid gap-2", className)} aria-busy="true" aria-live="polite">
      {Array.from({ length: rows }).map((_, i) => (
        <div
          // biome-ignore lint/suspicious/noArrayIndexKey: static skeleton rows have no identity
          key={i}
          className="bg-card grid gap-2 rounded-lg border p-3 sm:flex sm:items-center sm:justify-between sm:gap-4"
        >
          <div className="min-w-0 flex-1 space-y-2">
            <Skeleton className="h-4 w-2/5 min-w-28" />
            <Skeleton className="h-3 w-3/4 max-w-md" />
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <Skeleton className="h-5 w-16 rounded-full" />
            <Skeleton className="h-4 w-20" />
          </div>
        </div>
      ))}
    </div>
  );
}

export function ListEmpty({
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
    <Empty className={cn("border py-10", className)}>
      <EmptyHeader>
        {icon && <EmptyMedia variant="icon">{icon}</EmptyMedia>}
        <EmptyTitle>{title}</EmptyTitle>
        {description && <EmptyDescription>{description}</EmptyDescription>}
      </EmptyHeader>
      {action && <EmptyContent>{action}</EmptyContent>}
    </Empty>
  );
}

export function ListError({
  error,
  title,
  onRetry,
  className,
}: {
  error: string | Error | null | undefined;
  title?: ReactNode;
  onRetry?: () => void;
  className?: string;
}) {
  const message = error instanceof Error ? error.message : error || t("Failed to load data.");
  return (
    <Alert variant="destructive" className={cn("items-start", className)}>
      <AlertCircleIcon />
      <div className="flex min-w-0 flex-1 flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <div className="min-w-0">
          {title && <AlertTitle>{title}</AlertTitle>}
          <AlertDescription className="break-words">{message}</AlertDescription>
        </div>
        {onRetry && (
          <Button type="button" variant="outline" size="xs" onClick={onRetry} className="shrink-0 self-start sm:self-center">
            <RefreshCwIcon />
            {t("Retry")}
          </Button>
        )}
      </div>
    </Alert>
  );
}
