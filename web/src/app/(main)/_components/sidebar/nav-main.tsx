"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { ChevronRight } from "lucide-react";

import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarSeparator,
  useSidebar,
} from "@/components/ui/sidebar";
import { useApprovalQueue } from "@/hooks/use-approval-queue";
import { snapshotLabel } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { cn } from "@/lib/utils";
import { activeLink } from "@/navigation/sidebar/links";
import { type NavGroup, type NavItem, navGroups, sidebarItems } from "@/navigation/sidebar/sidebar-items";

import { NavRowContent } from "./nav-row";

export function NavMain() {
  const { isMobile, setOpenMobile, state } = useSidebar();
  const iconsOnly = state === "collapsed" && !isMobile;
  const active = activeLink(sidebarItems, usePathname());
  const onNavigate = () => {
    if (isMobile) setOpenMobile(false);
  };

  return (
    <nav className="flex flex-1 flex-col gap-0.5 py-1 text-sidebar-foreground/85" aria-label={t("Primary navigation")}>
      {navGroups.map((group, index) => (
        <React.Fragment key={group.id}>
          {iconsOnly && index > 0 && <SidebarSeparator className="my-1" />}
          <NavGroupSection group={group} active={active} iconsOnly={iconsOnly} onNavigate={onNavigate} />
        </React.Fragment>
      ))}
    </nav>
  );
}

function NavGroupSection({
  group,
  active,
  iconsOnly,
  onNavigate,
}: {
  group: NavGroup;
  active?: NavItem;
  iconsOnly: boolean;
  onNavigate: () => void;
}) {
  const hasActive = group.items.some((item) => item.id === active?.id);
  const preference = `safeguard-sidebar-group-${group.id}`;
  const [open, setOpen] = React.useState(() => (group.collapsible ? (group.defaultOpen ?? false) || hasActive : true));

  React.useEffect(() => {
    if (!group.collapsible) return;
    const saved = getLocalStorageValue(preference);
    if (hasActive) {
      setOpen(true);
    } else if (saved === "true" || saved === "false") {
      setOpen(saved === "true");
    }
  }, [group.collapsible, hasActive, preference]);

  const handleOpenChange = (next: boolean) => {
    setOpen(next);
    setLocalStorageValue(preference, String(next));
  };

  const menu = (
    <SidebarMenu className="gap-0.5">
      {group.items.map((item) => {
        const selected = active?.id === item.id;
        return (
          <SidebarMenuItem key={item.id}>
            <SidebarMenuButton asChild isActive={selected} tooltip={item.title} className="h-8 md:h-[30px]">
              <Link
                prefetch={false}
                href={item.url}
                aria-label={item.title}
                aria-current={selected ? "page" : undefined}
                onClick={onNavigate}
              >
                <NavRowContent
                  icon={<item.icon />}
                  label={item.title}
                  trailing={item.id === "approvals" && <InterceptPendingBadge />}
                />
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        );
      })}
    </SidebarMenu>
  );

  // In icon-only rail mode, keep items directly clickable (no hidden flyout bags).
  if (iconsOnly || !group.collapsible) {
    return (
      <SidebarGroup className="py-1">
        {!iconsOnly && (
          <SidebarGroupLabel className="h-6 px-2 font-medium text-[11px] text-sidebar-foreground/50 tracking-wide">
            {group.label}
          </SidebarGroupLabel>
        )}
        <SidebarGroupContent>{menu}</SidebarGroupContent>
      </SidebarGroup>
    );
  }

  return (
    <Collapsible open={open} onOpenChange={handleOpenChange} className="group/nav-group">
      <SidebarGroup className="py-1">
        <SidebarGroupLabel asChild className="h-6 px-2">
          <CollapsibleTrigger className="flex w-full cursor-pointer items-center justify-between rounded-md font-medium text-[11px] text-sidebar-foreground/55 tracking-wide transition-colors hover:bg-sidebar-accent/60 hover:text-sidebar-foreground">
            <span className="truncate">{group.label}</span>
            <span className="flex items-center gap-1.5">
              {!open && hasActive && <span className="size-1.5 rounded-full bg-sidebar-primary" aria-hidden="true" />}
              <ChevronRight
                aria-hidden="true"
                className={cn(
                  "size-3 shrink-0 opacity-60 transition-transform duration-150",
                  open && "rotate-90 opacity-85",
                )}
              />
            </span>
          </CollapsibleTrigger>
        </SidebarGroupLabel>
        <CollapsibleContent>
          <SidebarGroupContent className="pt-0.5">{menu}</SidebarGroupContent>
        </CollapsibleContent>
      </SidebarGroup>
    </Collapsible>
  );
}

function InterceptPendingBadge() {
  const pending = useApprovalQueue();
  const count = pending.error ? undefined : pending.total;
  if (count === 0) return null;
  const unavailable = pending.error ? "?" : "…";
  const display = count !== undefined && count > 99 ? "99+" : count;
  return (
    <SidebarMenuBadge
      aria-label={`${t("Pending approval")} · ${count ?? snapshotLabel(pending)}`}
      title={snapshotLabel(pending)}
      className="bg-amber-500/15 text-amber-800 dark:text-amber-300"
    >
      {display ?? unavailable}
    </SidebarMenuBadge>
  );
}
