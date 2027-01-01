"use client";

import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

/**
 * Two-pane responsive master-detail layout:
 * - Desktop (lg+): side-by-side grid with independently scrollable sidebar and detail panes.
 * - Mobile (<lg): shows sidebar when `active` is false, or detail when `active` is true.
 */
export function MasterDetailLayout({
  sidebar,
  detail,
  sidebarHeader,
  detailHeader,
  emptyDetail,
  active,
  hasSelection,
  sidebarWidthClass = "lg:grid-cols-[minmax(240px,300px)_minmax(0,1fr)]",
  className,
  sidebarClassName,
  detailClassName,
}: {
  sidebar: ReactNode;
  detail: ReactNode;
  sidebarHeader?: ReactNode;
  detailHeader?: ReactNode;
  emptyDetail?: ReactNode;
  active: boolean;
  /** Whether a detail item is selected on desktop (defaults to `active` for backward compatibility). */
  hasSelection?: boolean;
  sidebarWidthClass?: string;
  className?: string;
  sidebarClassName?: string;
  detailClassName?: string;
}) {
  const showDetailContent = hasSelection ?? active;
  return (
    <div
      className={cn(
        "grid min-h-0 min-w-0 gap-4 lg:h-[calc(100dvh-10rem)] lg:overflow-hidden",
        sidebarWidthClass,
        className,
      )}
    >
      <aside
        className={cn(
          "bg-card flex min-h-0 min-w-0 flex-col overflow-hidden rounded-xl border",
          active ? "hidden lg:flex" : "flex",
          sidebarClassName,
        )}
      >
        {sidebarHeader && <div className="shrink-0 border-b px-3 py-2.5">{sidebarHeader}</div>}
        <div className="min-h-0 flex-1 overflow-y-auto">{sidebar}</div>
      </aside>

      <section
        className={cn(
          "bg-card flex min-h-0 min-w-0 flex-col overflow-hidden rounded-xl border",
          active ? "flex" : "hidden lg:flex",
          detailClassName,
        )}
      >
        {detailHeader && <div className="shrink-0 border-b px-3 py-2.5">{detailHeader}</div>}
        <div className="min-h-0 flex-1 overflow-y-auto">{showDetailContent ? detail : (emptyDetail ?? detail)}</div>
      </section>
    </div>
  );
}

/** Convenience wrapper for mobile-only back/header rows inside MasterDetailLayout. */
export function MasterDetailMobilePane({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  return <div className={cn("min-w-0 lg:hidden", className)}>{children}</div>;
}
