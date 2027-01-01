"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";

import { ChevronRight, KeyRound, LogOut, MenuIcon, MessageSquare, Search, UserRound } from "lucide-react";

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

interface NavPendingContextValue {
  pendingHref: string | null;
  markPending: (href: string | null) => void;
}
const NavPendingContext = React.createContext<NavPendingContextValue>({ pendingHref: null, markPending: () => {} });
function useNavPending() {
  return React.useContext(NavPendingContext);
}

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
  const router = useRouter();
  const { isMobile, setOpenMobile } = useSidebar();
  const { pendingHref, markPending } = useNavPending();
  const path = normalizePath(pathname);
  const [pwdOpen, setPwdOpen] = React.useState(false);
  const [user, setUser] = React.useState(() => auth.getCurrentUser());
  React.useEffect(() => {
    setUser(auth.getCurrentUser());
  }, []);

  // Proactively warm RSC payloads and JS chunks for all primary destinations right after
  // shell mount so even an immediate first click never blocks on a network round-trip.
  React.useEffect(() => {
    let cancelled = false;
    const hrefs = sidebarItems.map((i) => i.url);
    const timer = setTimeout(() => {
      hrefs.forEach((href, idx) => {
        setTimeout(() => {
          if (!cancelled) router.prefetch(href);
        }, idx * 120);
      });
    }, 250);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [router]);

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
              <Link href="/" aria-label={APP_CONFIG.name} className="gap-2.5">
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
            asChild
          >
            <Link href="/chat" aria-label={t("Talk to a Bot")}>
              <MessageSquare className="size-4 shrink-0" />
              <span className="group-data-[collapsible=icon]:hidden">{t("指挥总管 Bot")}</span>
            </Link>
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
                    const committed = path === item.url || (item.url !== "/" && path.startsWith(`${item.url}/`));
                    const isPendingTarget = pendingHref !== null && pendingHref === item.url;
                    const isActive = pendingHref ? isPendingTarget : committed;
                    return (
                      <SidebarMenuItem key={item.id}>
                        <SidebarMenuButton asChild isActive={isActive} tooltip={item.title} className="h-9">
                          <Link
                            href={item.url}
                            onClick={() => {
                              if (!committed) markPending(item.url);
                            }}
                            aria-current={isActive ? "page" : undefined}
                            className="font-medium"
                          >
                            <Icon className="size-4" aria-hidden="true" />
                            <span>{item.title}</span>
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
                  <Link href="/settings?tab=account">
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
  const path = normalizePath(pathname);
  const anyActive = mobilePrimaryItems.some((item) => isItemActive(path, item.url));
  const moreActive = openMobile || !anyActive;

  return (
    <nav
      aria-label={t("Primary navigation")}
      className="bg-background/95 fixed inset-x-0 bottom-0 z-40 border-t pb-[env(safe-area-inset-bottom)] backdrop-blur-xl md:hidden"
    >
      <div className="mx-auto grid h-14 max-w-md grid-cols-5">
        {mobilePrimaryItems.map((item) => {
          const Icon = item.icon;
          const active = !openMobile && isItemActive(path, item.url);
          return (
            <Link
              key={item.id}
              href={item.url}
              aria-current={active ? "page" : undefined}
              className={cn(
                "flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors",
                active ? "text-primary" : "text-muted-foreground hover:text-foreground",
              )}
            >
              <span className={cn("flex h-7 w-11 items-center justify-center rounded-full", active && "bg-primary/10")}>
                <Icon className="size-[18px]" aria-hidden="true" />
              </span>
              <span className="max-w-full truncate">{item.title}</span>
            </Link>
          );
        })}
        <button
          type="button"
          onClick={toggleSidebar}
          aria-label={t("More")}
          aria-expanded={openMobile}
          className={cn(
            "flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors",
            moreActive ? "text-primary" : "text-muted-foreground hover:text-foreground",
          )}
        >
          <span
            className={cn(
              "flex h-7 w-11 items-center justify-center rounded-full",
              moreActive && "bg-primary/10",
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
                    <Link href={c.href} className="text-muted-foreground hover:text-foreground">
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
  const { openPalette } = useWorkspace();
  const [pendingHref, setPendingHref] = React.useState<string | null>(null);
  React.useEffect(() => {
    setPendingHref(null);
  }, [pathname]);
  React.useEffect(() => {
    if (!pendingHref) return;
    const timer = setTimeout(() => setPendingHref(null), 6000);
    return () => clearTimeout(timer);
  }, [pendingHref]);
  const markPending = React.useCallback((href: string | null) => setPendingHref(href), []);
  const navPendingValue = React.useMemo(() => ({ pendingHref, markPending }), [pendingHref, markPending]);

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
    <NavPendingContext.Provider value={navPendingValue}>
      {pendingHref && (
        <div className="pointer-events-none fixed inset-x-0 top-0 z-[60] h-0.5 overflow-hidden bg-primary/15">
          <div className="h-full w-2/5 animate-pulse bg-primary" />
        </div>
      )}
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
    </NavPendingContext.Provider>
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
    <div className="mb-3 flex flex-wrap items-start justify-between gap-2.5 sm:mb-5 sm:gap-3">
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
