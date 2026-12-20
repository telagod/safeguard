"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { ChevronRight, type LucideIcon, ScrollText } from "lucide-react";

import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  SidebarGroup,
  SidebarMenu,
  SidebarMenuAction,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  useSidebar,
} from "@/components/ui/sidebar";
import { useApprovalQueue } from "@/hooks/use-approval-queue";
import { snapshotLabel } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { activeLink } from "@/navigation/sidebar/links";
import {
  auditItems,
  auditTitle,
  type NavItem,
  primaryItems,
  relatedItems,
  settingsItems,
  sidebarItems,
} from "@/navigation/sidebar/sidebar-items";

import { NavRowContent, SplitRow } from "./nav-row";

export function NavMain() {
  const { isMobile, setOpenMobile } = useSidebar();
  const active = activeLink(sidebarItems, usePathname());
  const onNavigate = () => {
    if (isMobile) setOpenMobile(false);
  };

  return (
    <nav
      className="flex flex-1 flex-col justify-between gap-2 text-sidebar-foreground/80 md:gap-4"
      aria-label={t("Primary navigation")}
    >
      <SidebarGroup className="pb-0 md:pb-2">
        <SidebarMenu className="gap-0.5 md:gap-1">
          {primaryItems.map((item) => (
            <PrimaryLink key={item.id} item={item} active={active} onNavigate={onNavigate} />
          ))}
        </SidebarMenu>
      </SidebarGroup>
      <SidebarGroup className="pt-0 md:pt-2">
        <SidebarMenu className="gap-0.5 md:gap-1">
          <SectionMenu
            label={auditTitle}
            icon={ScrollText}
            items={auditItems}
            active={active}
            onNavigate={onNavigate}
          />
          <SectionMenu
            label={settingsItems[0].title}
            icon={settingsItems[0].icon}
            items={settingsItems}
            active={active}
            onNavigate={onNavigate}
          />
        </SidebarMenu>
      </SidebarGroup>
    </nav>
  );
}

type LinkProps = {
  active?: NavItem;
  onNavigate: () => void;
};

function currentPage(selected: boolean, exact: boolean) {
  if (!selected) return undefined;
  return exact ? "page" : "location";
}

function PrimaryLink({ item, active, onNavigate }: LinkProps & { item: NavItem }) {
  const { state, isMobile } = useSidebar();
  const iconsOnly = state === "collapsed" && !isMobile;
  const related = relatedItems.find((child) => child.parent === item.id);
  const current = active?.id === item.id;
  const childActive = active?.parent === item.id;
  const preference = `safeguard-sidebar-expanded-${item.id}`;
  const [expanded, setExpanded] = React.useState(childActive);

  // Persist disclosure choices, while revealing a page entered via a deep link.
  React.useEffect(() => {
    if (related) setExpanded(childActive || getLocalStorageValue(preference) === "true");
  }, [childActive, preference, related]);

  const selected = current || (childActive && (iconsOnly || !expanded));
  const link = (
    <SidebarMenuButton asChild variant={related ? "split" : "default"} isActive={selected} tooltip={item.title}>
      <Link
        prefetch={false}
        href={item.url}
        aria-label={item.title}
        aria-current={currentPage(selected, current)}
        onClick={onNavigate}
      >
        <NavRowContent
          icon={<item.icon />}
          label={item.title}
          trailing={item.id === "approvals" && <InterceptPendingBadge />}
        />
      </Link>
    </SidebarMenuButton>
  );

  if (!related) {
    return <SidebarMenuItem>{link}</SidebarMenuItem>;
  }

  return (
    <Collapsible
      asChild
      open={expanded && !iconsOnly}
      onOpenChange={(open) => {
        setExpanded(open);
        setLocalStorageValue(preference, String(open));
      }}
    >
      <SidebarMenuItem>
        <SplitRow active={selected}>
          {link}
          <CollapsibleTrigger asChild>
            <SidebarMenuAction title={related.title} aria-label={related.title}>
              <ChevronRight
                aria-hidden="true"
                className="transition-transform group-data-[state=open]/menu-item:rotate-90"
              />
            </SidebarMenuAction>
          </CollapsibleTrigger>
        </SplitRow>
        <CollapsibleContent>
          <SidebarMenuSub>
            <SidebarMenuSubItem>
              <SidebarMenuSubButton asChild isActive={childActive}>
                <Link
                  prefetch={false}
                  href={related.url}
                  aria-current={childActive ? "page" : undefined}
                  onClick={onNavigate}
                >
                  <related.icon aria-hidden="true" />
                  <span title={related.title}>{related.title}</span>
                </Link>
              </SidebarMenuSubButton>
            </SidebarMenuSubItem>
          </SidebarMenuSub>
        </CollapsibleContent>
      </SidebarMenuItem>
    </Collapsible>
  );
}

function SectionMenu({
  label,
  icon: Icon,
  items,
  active,
  onNavigate,
}: LinkProps & { label: string; icon: LucideIcon; items: NavItem[] }) {
  const { isMobile, state } = useSidebar();
  const iconsOnly = state === "collapsed" && !isMobile;
  const first = items[0];
  const current = items.some((item) => item.id === active?.id) && active?.id !== "approvals";

  function renderLink(item: NavItem) {
    const selected = active?.id === item.id;
    return (
      <DropdownMenuItem key={item.id} asChild>
        <Link
          prefetch={false}
          href={item.url}
          aria-current={selected ? "page" : undefined}
          onClick={onNavigate}
          className="flex min-h-9 gap-2 px-2 aria-[current=page]:bg-muted aria-[current=page]:font-medium md:min-h-8"
        >
          <item.icon aria-hidden="true" className="text-muted-foreground" />
          <span>{item.title}</span>
        </Link>
      </DropdownMenuItem>
    );
  }

  return (
    <SidebarMenuItem>
      <DropdownMenu>
        {iconsOnly ? (
          <DropdownMenuTrigger asChild>
            <SidebarMenuButton isActive={current} tooltip={label} aria-label={label}>
              <NavRowContent icon={<Icon />} label={label} />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
        ) : (
          <SplitRow active={current}>
            <SidebarMenuButton asChild variant="split" isActive={current}>
              <Link
                prefetch={false}
                href={first.url}
                aria-current={currentPage(current, active?.id === first.id)}
                onClick={onNavigate}
              >
                <NavRowContent icon={<Icon />} label={label} />
              </Link>
            </SidebarMenuButton>
            <DropdownMenuTrigger asChild>
              <SidebarMenuAction aria-label={`${label} · ${t("More")}`}>
                <ChevronRight aria-hidden="true" />
              </SidebarMenuAction>
            </DropdownMenuTrigger>
          </SplitRow>
        )}
        <DropdownMenuContent
          side={isMobile ? "top" : "right"}
          align={isMobile ? "start" : "end"}
          sideOffset={8}
          collisionPadding={8}
          className="w-56 max-w-[calc(100vw-1rem)]"
        >
          <DropdownMenuGroup>
            <DropdownMenuLabel>{label}</DropdownMenuLabel>
            {items.map(renderLink)}
          </DropdownMenuGroup>
          {iconsOnly && items === auditItems && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuLabel>{t("Engagements")}</DropdownMenuLabel>
                {relatedItems.map(renderLink)}
              </DropdownMenuGroup>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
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
