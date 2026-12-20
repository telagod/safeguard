import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

// The leading cell, trailing cell and standalone action share a single width.
// Keep the middle track shrinkable even for long company and account names.
export function NavRowContent({
  icon,
  label,
  description,
  trailing,
}: {
  icon: ReactNode;
  label: string;
  description?: string;
  trailing?: ReactNode;
}) {
  return (
    <>
      <span data-nav-icon="" aria-hidden="true" className="grid place-items-center">
        {icon}
      </span>
      <span className="grid min-w-0 px-1 text-left leading-tight group-data-[collapsible=icon]:hidden">
        <span data-nav-label="" className="truncate" title={label}>
          {label}
        </span>
        {description && <span className="truncate font-normal text-sidebar-foreground/60 text-xs">{description}</span>}
      </span>
      {trailing && (
        <span
          data-nav-end=""
          className="grid w-(--sidebar-slot) place-items-center text-sidebar-foreground/65 group-data-[collapsible=icon]:hidden"
        >
          {trailing}
        </span>
      )}
    </>
  );
}

// Adjacent controls share the row highlight, but their hit areas never overlap.
export function SplitRow({ children, active }: { children: ReactNode; active?: boolean }) {
  return (
    <div
      className={cn(
        "flex min-w-0 items-center rounded-md transition-colors",
        active ? "bg-sidebar-foreground/8 text-sidebar-foreground" : "hover:bg-sidebar-foreground/5",
      )}
    >
      {children}
    </div>
  );
}
