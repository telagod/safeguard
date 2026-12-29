"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { ChevronRight, KeyRound, LogOut, MenuIcon, Plus, Search, ShieldCheck, UserRound } from "lucide-react";

import { ChangePasswordDialog } from "@/components/shell/change-password-dialog";
import { LocaleSwitcher, ThemeToggleButton } from "@/components/shell/theme-controls";
import { useWorkspace } from "@/components/shell/workspace-provider";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Kbd } from "@/components/ui/kbd";
import { Separator } from "@/components/ui/separator";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarSeparator,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { APP_CONFIG } from "@/config/app-config";
import { t } from "@/i18n";
import { signOut } from "@/lib/api-fetch";
import { auth, bindSession, isCurrentSession } from "@/lib/auth";
import { activeLink } from "@/lib/nav-links";
import { cn } from "@/lib/utils";
import {
  mobilePrimaryItems,
  navGroups,
  SETTINGS_TAB_LABELS,
  sectionLabels,
  sidebarItems,
} from "@/navigation/sidebar-items";

function normalizePath(pathname: string) {
  try {
    return decodeURIComponent(pathname).replace(/\/+$/, "") || "/";
  } catch {
    return pathname.replace(/\/+$/, "") || "/";
  }
}

function isItemActive(path: string, url: string) {
  if (url === "/") return path === "/";
  return path === url || path.startsWith(`${url}/`);
}

function readWindowSearch() {
  return window.location.search;
}
function subscribeWindowSearch(cb: () => void) {
  window.addEventListener("popstate", cb);
  window.addEventListener("safeguard:navigation", cb);
  return () => {
    window.removeEventListener("popstate", cb);
    window.removeEventListener("safeguard:navigation", cb);
  };
}

function AppSidebar() {
  const pathname = usePathname();
  const { isMobile, setOpenMobile } = useSidebar();
  const { approvalsCount, openNewRun, openApprovals } = useWorkspace();
  const path = normalizePath(pathname);
  const [pwdOpen, setPwdOpen] = React.useState(false);
  const [user, setUser] = React.useState(() => auth.getCurrentUser());
  React.useEffect(() => {
    setUser(auth.getCurrentUser());
  }, []);

  // biome-ignore lint/correctness/useExhaustiveDependencies: close the mobile sheet on navigation
  React.useEffect(() => {
    if (isMobile) setOpenMobile(false);
  }, [isMobile, pathname, setOpenMobile]);

  return (
    <Sidebar collapsible="icon" variant="sidebar">
      <SidebarHeader className="gap-3 pb-2">
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton asChild size="lg" tooltip={APP_CONFIG.name} className="h-11">
              <Link prefetch={false} href="/" aria-label={APP_CONFIG.name} className="gap-2.5">
                <picture className="bg-primary text-primary-foreground flex size-8 shrink-0 items-center justify-center overflow-hidden rounded-lg">
                  <source srcSet="/logo.webp" type="image/webp" />
                  <img src="/logo.png" alt="" width={24} height={24} className="size-6 object-contain" />
                </picture>
                <span className="grid min-w-0 flex-1 text-left leading-tight">
                  <span className="truncate text-sm font-semibold tracking-tight">{APP_CONFIG.name}</span>
                  <span className="text-muted-foreground truncate text-[11px] font-normal">
                    {t("Autonomous Console")}
                  </span>
                </span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
        <div className="px-1 group-data-[collapsible=icon]:px-0">
          <Button
            type="button"
            size="sm"
            className="w-full justify-start gap-2 group-data-[collapsible=icon]:size-8! group-data-[collapsible=icon]:justify-center! group-data-[collapsible=icon]:p-0!"
            onClick={openNewRun}
            aria-label={t("New run")}
          >
            <Plus className="size-4 shrink-0" />
            <span className="group-data-[collapsible=icon]:hidden">{t("New run")}</span>
          </Button>
        </div>
      </SidebarHeader>

      <SidebarContent>
        {navGroups.map((group, idx) => (
          <React.Fragment key={group.id}>
            {idx > 0 && <SidebarSeparator />}
            <SidebarGroup className="py-2">
              <SidebarGroupLabel className="text-[11px] font-medium tracking-wide">{group.label}</SidebarGroupLabel>
              <SidebarGroupContent>
                <SidebarMenu>
                  {group.items.map((item) => {
                    const Icon = item.icon;
                    const isActive = path === item.url || (item.url !== "/" && path.startsWith(`${item.url}/`));
                    const showApprovalsBadge = item.id === "chat" && approvalsCount > 0;
                    return (
                      <SidebarMenuItem key={item.id}>
                        <SidebarMenuButton asChild isActive={isActive} tooltip={item.title} className="h-9">
                          <Link
                            prefetch={false}
                            href={showApprovalsBadge ? `/chat?items=approvals` : item.url}
                            aria-current={isActive ? "page" : undefined}
                            onClick={() => {
                              if (showApprovalsBadge && isMobile) setOpenMobile(false);
                            }}
                            className="font-medium"
                          >
                            <Icon className="size-4" aria-hidden="true" />
                            <span>{item.title}</span>
                            {showApprovalsBadge && (
                              <span className="ml-auto inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-amber-500/15 px-1.5 font-mono text-[10px] font-semibold text-amber-700 group-data-[collapsible=icon]:hidden dark:text-amber-400">
                                {approvalsCount > 99 ? "99+" : approvalsCount}
                              </span>
                            )}
                          </Link>
                        </SidebarMenuButton>
                      </SidebarMenuItem>
                    );
                  })}
                </SidebarMenu>
              </SidebarGroupContent>
            </SidebarGroup>
          </React.Fragment>
        ))}
      </SidebarContent>

      <SidebarFooter className="gap-2">
        {approvalsCount > 0 && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={openApprovals}
            className="border-amber-500/30 bg-amber-500/10 text-amber-800 hover:bg-amber-500/20 dark:text-amber-300 group-data-[collapsible=icon]:size-8! group-data-[collapsible=icon]:justify-center! group-data-[collapsible=icon]:p-0!"
          >
            <ShieldCheck className="size-4 shrink-0 text-amber-500" />
            <span className="flex-1 truncate text-left group-data-[collapsible=icon]:hidden">
              {t("{count} pending approvals", { count: approvalsCount })}
            </span>
          </Button>
        )}
        <SidebarSeparator />
        <SidebarMenu>
          <SidebarMenuItem>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <SidebarMenuButton size="lg" tooltip={user?.username ?? "admin"} className="h-11">
                  <Avatar className="size-7 rounded-md">
                    <AvatarFallback className="bg-muted rounded-md">
                      <UserRound className="size-3.5" aria-hidden="true" />
                    </AvatarFallback>
                  </Avatar>
                  <span className="grid min-w-0 text-left leading-tight">
                    <span className="truncate text-sm font-medium">{user?.username ?? "admin"}</span>
                    <span className="text-muted-foreground truncate text-xs">{t("Administrator")}</span>
                  </span>
                </SidebarMenuButton>
              </DropdownMenuTrigger>
              <DropdownMenuContent side="top" align="start" className="w-56">
                <DropdownMenuLabel>{user?.username ?? "admin"}</DropdownMenuLabel>
                <DropdownMenuSeparator />
                <DropdownMenuItem onSelect={() => setPwdOpen(true)}>
                  <KeyRound className="size-4" aria-hidden="true" />
                  {t("Change password")}
                </DropdownMenuItem>
                <DropdownMenuItem asChild>
                  <Link prefetch={false} href="/settings?tab=account">
                    <UserRound className="size-4" aria-hidden="true" />
                    {t("Account settings")}
                  </Link>
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => void signOut()}>
                  <LogOut className="size-4" aria-hidden="true" />
                  {t("Sign out")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
      <SidebarRail />
      <ChangePasswordDialog open={pwdOpen} onOpenChange={setPwdOpen} />
    </Sidebar>
  );
}

function MobileBottomNav() {
  const pathname = usePathname();
  const { toggleSidebar, openMobile } = useSidebar();
  const { approvalsCount, openNewRun } = useWorkspace();
  const path = normalizePath(pathname);
  const anyActive = mobilePrimaryItems.some((item) => isItemActive(path, item.url));

  // 5-slot bar: Overview · Chat (badge) · New (+ action) · Runs · More
  const overview = mobilePrimaryItems.find((i) => i.id === "overview");
  const chat = mobilePrimaryItems.find((i) => i.id === "chat");
  const runs = mobilePrimaryItems.find((i) => i.id === "runs");
  const leftItems = [overview, chat].filter((x): x is NonNullable<typeof x> => Boolean(x));

  return (
    <nav
      aria-label={t("Primary navigation")}
      className="bg-background/95 fixed inset-x-0 bottom-0 z-40 border-t pb-[env(safe-area-inset-bottom)] backdrop-blur-xl md:hidden"
    >
      <div className="mx-auto grid h-14 max-w-md grid-cols-5">
        {leftItems.map((item) => {
          const Icon = item.icon;
          const active = isItemActive(path, item.url);
          return (
            <Link
              key={item.id}
              prefetch={false}
              href={item.url}
              aria-current={active ? "page" : undefined}
              className={cn(
                "relative flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors",
                active ? "text-primary" : "text-muted-foreground hover:text-foreground",
              )}
            >
              <span
                className={cn(
                  "relative flex h-7 w-11 items-center justify-center rounded-full transition-colors",
                  active && "bg-primary/10",
                )}
              >
                <Icon className="size-[18px]" aria-hidden="true" />
                {item.id === "chat" && approvalsCount > 0 && (
                  <span className="absolute -top-0.5 right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-amber-500 px-1 text-[9px] font-bold text-white">
                    {approvalsCount > 9 ? "9+" : approvalsCount}
                  </span>
                )}
              </span>
              <span className="max-w-full truncate">{item.title}</span>
            </Link>
          );
        })}

        <div className="flex flex-col items-center justify-center">
          <button
            type="button"
            onClick={openNewRun}
            aria-label={t("New run")}
            className="bg-primary text-primary-foreground -mt-3 flex size-11 items-center justify-center rounded-full shadow-md transition-transform active:scale-95"
          >
            <Plus className="size-5" />
          </button>
        </div>

        {runs &&
          (() => {
            const Icon = runs.icon;
            const active = isItemActive(path, runs.url);
            return (
              <Link
                prefetch={false}
                href={runs.url}
                aria-current={active ? "page" : undefined}
                className={cn(
                  "flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium",
                  active ? "text-primary" : "text-muted-foreground hover:text-foreground",
                )}
              >
                <span
                  className={cn("flex h-7 w-11 items-center justify-center rounded-full", active && "bg-primary/10")}
                >
                  <Icon className="size-[18px]" aria-hidden="true" />
                </span>
                <span className="max-w-full truncate">{runs.title}</span>
              </Link>
            );
          })()}

        <button
          type="button"
          onClick={toggleSidebar}
          aria-label={t("More")}
          aria-expanded={openMobile}
          className={cn(
            "flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors",
            !anyActive || openMobile ? "text-primary" : "text-muted-foreground hover:text-foreground",
          )}
        >
          <span
            className={cn(
              "flex h-7 w-11 items-center justify-center rounded-full",
              (!anyActive || openMobile) && "bg-primary/10",
            )}
          >
            <MenuIcon className="size-[18px]" aria-hidden="true" />
          </span>
          <span className="max-w-full truncate">{t("More")}</span>
        </button>
      </div>
    </nav>
  );
}

interface Crumb {
  label: string;
  href?: string;
}

function AppHeaderBreadcrumbs({ path }: { path: string }) {
  const search = React.useSyncExternalStore(subscribeWindowSearch, readWindowSearch, () => "");

  const params = new URLSearchParams(search);
  const crumbs: Crumb[] = [];
  const active = activeLink(sidebarItems, path);

  if (path === "/") {
    crumbs.push({ label: t("Overview") });
  } else if (path.startsWith("/runs/detail")) {
    const runId = params.get("id");
    crumbs.push({ label: t("Runs"), href: "/runs" });
    crumbs.push({ label: runId ? `#${runId}` : t("Run details") });
  } else if (active) {
    crumbs.push({ label: sectionLabels[active.url] ?? active.title });
    if (path === "/settings") {
      const st = params.get("tab") || "overview";
      if (st !== "overview" && SETTINGS_TAB_LABELS[st]) {
        crumbs.push({ label: SETTINGS_TAB_LABELS[st] });
      }
    }
    if (path === "/system") {
      const st = params.get("tab");
      const map: Record<string, string> = {
        sandbox: t("Runner & sandbox"),
        queue: t("Scheduler & queue"),
        audit: t("Audit log"),
      };
      if (st && map[st]) crumbs.push({ label: map[st] });
    }
  } else {
    crumbs.push({ label: APP_CONFIG.name });
  }

  return (
    <Breadcrumb>
      <BreadcrumbList className="flex-nowrap gap-1 sm:gap-1.5">
        {crumbs.map((c, i) => {
          const last = i === crumbs.length - 1;
          return (
            <React.Fragment key={c.href ?? c.label}>
              {i > 0 && (
                <BreadcrumbSeparator>
                  <ChevronRight className="size-3.5" />
                </BreadcrumbSeparator>
              )}
              <BreadcrumbItem className="min-w-0">
                {last || !c.href ? (
                  <BreadcrumbPage className="max-w-40 truncate font-medium sm:max-w-64">{c.label}</BreadcrumbPage>
                ) : (
                  <BreadcrumbLink asChild>
                    <Link prefetch={false} href={c.href} className="text-muted-foreground hover:text-foreground">
                      {c.label}
                    </Link>
                  </BreadcrumbLink>
                )}
              </BreadcrumbItem>
            </React.Fragment>
          );
        })}
      </BreadcrumbList>
    </Breadcrumb>
  );
}

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const [authed, setAuthed] = React.useState(false);
  const { approvalsCount, openPalette, openApprovals } = useWorkspace();

  React.useEffect(() => {
    const token = auth.getToken();
    if (!token) {
      auth.clearToken();
      window.location.replace("/login/");
      return;
    }
    bindSession(token);
    const checkSession = () => {
      const current = auth.getToken();
      if (isCurrentSession(current)) return;
      setAuthed(false);
      window.location.replace(current ? "/" : "/login/");
    };
    window.addEventListener("storage", checkSession);
    window.addEventListener("pageshow", checkSession);
    setAuthed(true);
    checkSession();
    return () => {
      window.removeEventListener("storage", checkSession);
      window.removeEventListener("pageshow", checkSession);
    };
  }, []);

  if (!authed) return null;

  const path = normalizePath(pathname);
  const isFullBleed = path.startsWith("/chat") || path.startsWith("/runs/detail");

  return (
    <SidebarProvider
      className="has-data-[viewport-lock=true]:h-dvh has-data-[viewport-lock=true]:min-h-0 has-data-[viewport-lock=true]:overflow-hidden"
      style={{ "--sidebar-width": "15rem" } as React.CSSProperties}
    >
      <AppSidebar />
      <SidebarInset
        className={cn(
          "bg-background min-w-0 overflow-x-hidden",
          "[html[data-content-layout=centered]_&>*]:mx-auto",
          "[html[data-content-layout=centered]_&>*]:w-full",
          "[html[data-content-layout=centered]_&>*]:max-w-screen-2xl",
        )}
      >
        {isFullBleed ? (
          <div className="min-h-0 min-w-0 flex-1">{children}</div>
        ) : (
          <>
            <header className="bg-background/80 supports-[backdrop-filter]:bg-background/75 sticky top-0 z-30 flex h-12 shrink-0 items-center border-b backdrop-blur-md transition-[width,height] ease-linear">
              <div className="flex w-full min-w-0 items-center justify-between gap-2 px-3 sm:px-4 lg:px-6">
                <div className="flex min-w-0 items-center gap-1.5 sm:gap-2">
                  <SidebarTrigger className="-ml-1 shrink-0" />
                  <Separator orientation="vertical" className="mx-0.5 h-4 data-[orientation=vertical]:h-4" />
                  <AppHeaderBreadcrumbs path={path} />
                </div>

                <div className="flex shrink-0 items-center gap-1 sm:gap-1.5">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={openPalette}
                    className="text-muted-foreground hidden h-8 w-56 justify-start gap-2 px-2.5 font-normal shadow-none lg:flex xl:w-64"
                  >
                    <Search className="size-3.5" />
                    <span className="flex-1 truncate text-left text-xs">{t("Search or jump to…")}</span>
                    <Kbd className="pointer-events-none">⌘K</Kbd>
                  </Button>
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        onClick={openPalette}
                        aria-label={t("Command Palette")}
                        className="lg:hidden"
                      >
                        <Search className="size-4" />
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent>{t("Command Palette")}</TooltipContent>
                  </Tooltip>

                  {approvalsCount > 0 && (
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          onClick={openApprovals}
                          className="h-8 gap-1.5 border-amber-500/30 bg-amber-500/10 px-2 text-xs text-amber-700 hover:bg-amber-500/20 dark:text-amber-300"
                        >
                          <ShieldCheck className="size-3.5 text-amber-500" />
                          <span className="hidden sm:inline">{t("Approvals")}</span>
                          <Badge className="h-4 min-w-4 bg-amber-500 px-1 font-mono text-[10px] text-white hover:bg-amber-500">
                            {approvalsCount > 99 ? "99+" : approvalsCount}
                          </Badge>
                        </Button>
                      </TooltipTrigger>
                      <TooltipContent>{t("Review pending approvals")}</TooltipContent>
                    </Tooltip>
                  )}

                  <LocaleSwitcher />
                  <ThemeToggleButton />
                </div>
              </div>
            </header>
            <div className="min-h-0 min-w-0 flex-1 overflow-x-hidden p-4 pb-[calc(4.5rem+env(safe-area-inset-bottom))] sm:p-5 md:p-6 md:pb-6">
              <div className="mx-auto w-full max-w-[1600px]">{children}</div>
            </div>
          </>
        )}
      </SidebarInset>
      <MobileBottomNav />
    </SidebarProvider>
  );
}

export function PageHeader({
  title,
  description,
  actions,
}: {
  title: string;
  description?: string;
  actions?: React.ReactNode;
}) {
  return (
    <div className="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div className="min-w-0 space-y-1">
        <h1 className="text-xl font-semibold tracking-tight sm:text-2xl">{title}</h1>
        {description && <p className="text-muted-foreground max-w-3xl text-sm">{description}</p>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

export function IconTip({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}
