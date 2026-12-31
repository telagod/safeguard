"use client";

import type { ReactNode } from "react";
import { RefreshCwIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/**
 * Responsive list toolbar:
 * - Mobile (<md): search spans full width, filter capsules scroll horizontally without overflowing the page,
 *   actions wrap cleanly onto a compact row.
 * - Desktop (md+): single horizontal row with flexible search, filters, and right-aligned actions.
 */
export function DataToolbar({
  search,
  filters,
  actions,
  onRefresh,
  refreshing = false,
  className,
}: {
  search?: ReactNode;
  filters?: ReactNode;
  actions?: ReactNode;
  onRefresh?: () => void;
  refreshing?: boolean;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex min-w-0 flex-col gap-2.5 md:flex-row md:flex-wrap md:items-center md:justify-between",
        className,
      )}
    >
      <div className="flex min-w-0 flex-1 flex-col gap-2 md:flex-row md:flex-wrap md:items-center">
        {search && <div className="w-full min-w-0 md:w-auto md:min-w-52 md:flex-1 md:max-w-sm">{search}</div>}
        {filters && (
          <div className="flex min-w-0 items-center gap-2 overflow-x-auto pb-0.5 [scrollbar-width:none] md:flex-wrap md:overflow-visible md:pb-0 [&::-webkit-scrollbar]:hidden">
            {filters}
          </div>
        )}
      </div>
      {(actions || onRefresh) && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 md:justify-end">
          {actions}
          {onRefresh && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onRefresh}
              disabled={refreshing}
              aria-label={t("Refresh")}
            >
              <RefreshCwIcon className={cn(refreshing && "animate-spin")} />
              <span className="hidden sm:inline">{t("Refresh")}</span>
            </Button>
          )}
        </div>
      )}
    </div>
  );
}
