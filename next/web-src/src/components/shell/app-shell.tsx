"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { KeyRound, Languages, LogOut, MenuIcon, Moon, Sun, UserRound } from "lucide-react";

import { ChangePasswordDialog } from "@/components/shell/change-password-dialog";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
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
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { APP_CONFIG } from "@/config/app-config";
import { LOCALES, locale, setLocale, t } from "@/i18n";
import { signOut } from "@/lib/api-fetch";
import { auth, bindSession, isCurrentSession } from "@/lib/auth";
import { activeLink } from "@/lib/nav-links";
import { persistPreference } from "@/lib/preferences/preferences-storage";
import { cn } from "@/lib/utils";
import { mobilePrimaryItems, sidebarItems } from "@/navigation/sidebar-items";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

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

export function ThemeToggleButton() {
  const resolved = usePreferencesStore((s) => s.resolvedThemeMode);
  const setThemeMode = usePreferencesStore((s) => s.setThemeMode);
  const isDark = resolved === "dark";
  const toggle = () => {
    const next = isDark ? "light" : "dark";
    setThemeMode(next);
    void persistPreference("theme_mode", next);
  };
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      onClick={toggle}
      aria-label={isDark ? t("Light") : t("Dark")}
      title={isDark ? t("Light") : t("Dark")}
      className="text-muted-foreground hover:text-foreground size-7"
    >
      {isDark ? <Sun className="size-3.5" aria-hidden="true" /> : <Moon className="size-3.5" aria-hidden="true" />}
    </Button>
  );
}

export function LocaleSwitcher() {
  const other = LOCALES.find((l) => l.code !== locale) ?? LOCALES[0];
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      onClick={() => setLocale(other.code)}
      aria-label={t("Language")}
      title={other.label}
      className="text-muted-foreground hover:text-foreground size-7"
    >
      <Languages className="size-3.5" aria-hidden="true" />
    </Button>
  );
}

function AppSidebar() {
  const pathname = usePathname();
  const { isMobile, setOpenMobile } = useSidebar();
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

  const active = activeLink(sidebarItems, path);

  return (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton asChild size="lg" className="font-semibold tracking-tight">
              <Link prefetch={false} href="/" aria-label={APP_CONFIG.name}>
                <picture>
                  <source srcSet="/logo.webp" type="image/webp" />
                  <img src="/logo.png" alt="" width={28} height={28} className="size-7" />
                </picture>
                <span className="truncate text-sm font-semibold tracking-tight">{APP_CONFIG.name}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup>
          <SidebarGroupLabel>{t("Workspace")}</SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {sidebarItems.map((item) => {
                const Icon = item.icon;
                const isActive = active?.id === item.id;
                return (
                  <SidebarMenuItem key={item.id}>
                    <SidebarMenuButton asChild isActive={isActive} tooltip={item.title}>
                      <Link
                        prefetch={false}
                        href={item.url}
                        aria-current={isActive ? "page" : undefined}
                        className="gap-2"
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
      </SidebarContent>
      <SidebarFooter>
        <SidebarMenu>
          <SidebarMenuItem>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <SidebarMenuButton size="lg" tooltip={user?.username ?? "admin"}>
                  <span className="bg-sidebar-accent text-sidebar-accent-foreground flex size-7 items-center justify-center rounded-md">
                    <UserRound className="size-3.5" aria-hidden="true" />
                  </span>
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
                <DropdownMenuItem onSelect={() => void signOut()}>
                  <LogOut className="size-4" aria-hidden="true" />
                  {t("Sign out")}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
      <ChangePasswordDialog open={pwdOpen} onOpenChange={setPwdOpen} />
    </Sidebar>
  );
}

function MobileBottomNav() {
  const pathname = usePathname();
  const { toggleSidebar, openMobile } = useSidebar();
  const path = normalizePath(pathname);
  const anyActive = mobilePrimaryItems.some((item) => isItemActive(path, item.url));
  return (
    <nav
      aria-label={t("Primary navigation")}
      className="bg-background/90 fixed inset-x-0 bottom-0 z-40 border-t pb-[env(safe-area-inset-bottom)] shadow-[0_-8px_24px_-16px_rgb(0_0_0/0.35)] backdrop-blur-xl md:hidden"
    >
      <div className="mx-auto grid h-14 max-w-md grid-cols-5 pr-[env(safe-area-inset-right)] pl-[env(safe-area-inset-left)]">
        {mobilePrimaryItems.map((item) => {
          const Icon = item.icon;
          const active = isItemActive(path, item.url);
          return (
            <Link
              key={item.id}
              prefetch={false}
              href={item.url}
              aria-current={active ? "page" : undefined}
              className={cn(
                "group active:bg-muted/60 relative flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors",
                active ? "text-primary" : "text-muted-foreground hover:text-foreground",
              )}
            >
              <span
                className={cn(
                  "flex h-7 w-11 items-center justify-center rounded-full transition-colors",
                  active ? "bg-primary/10" : "group-active:bg-muted",
                )}
              >
                <Icon className="size-[18px]" aria-hidden="true" />
              </span>
              <span className={cn("max-w-full truncate", active && "font-semibold")}>{item.title}</span>
            </Link>
          );
        })}
        <button
          type="button"
          onClick={toggleSidebar}
          aria-label={t("More")}
          aria-expanded={openMobile}
          className={cn(
            "group active:bg-muted/60 relative flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors",
            !anyActive || openMobile ? "text-primary" : "text-muted-foreground hover:text-foreground",
          )}
        >
          <span
            className={cn(
              "flex h-7 w-11 items-center justify-center rounded-full transition-colors",
              !anyActive || openMobile ? "bg-primary/10" : "group-active:bg-muted",
            )}
          >
            <MenuIcon className="size-[18px]" aria-hidden="true" />
          </span>
          <span className={cn("max-w-full truncate", (!anyActive || openMobile) && "font-semibold")}>{t("More")}</span>
        </button>
      </div>
    </nav>
  );
}

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const [authed, setAuthed] = React.useState(false);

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
  const isFullBleed = path.startsWith("/runs/detail") || path.startsWith("/chat");

  return (
    <SidebarProvider
      className="has-data-[viewport-lock=true]:h-dvh has-data-[viewport-lock=true]:min-h-0 has-data-[viewport-lock=true]:overflow-hidden"
      style={{ "--sidebar-width": "14.5rem" } as React.CSSProperties}
    >
      <AppSidebar />
      <SidebarInset
        className={cn(
          "[html[data-content-layout=centered]_&>*]:mx-auto",
          "[html[data-content-layout=centered]_&>*]:w-full",
          "[html[data-content-layout=centered]_&>*]:max-w-screen-2xl",
          "min-w-0 overflow-x-hidden",
        )}
      >
        {isFullBleed ? (
          <div className="min-h-0 min-w-0 flex-1">{children}</div>
        ) : (
          <>
            <header
              className={cn(
                "flex h-12 shrink-0 items-center gap-2 border-b transition-[width,height] ease-linear group-has-data-[collapsible=icon]/sidebar-wrapper:h-12",
                "[html[data-navbar-style=sticky]_&]:bg-background/50 [html[data-navbar-style=sticky]_&]:sticky [html[data-navbar-style=sticky]_&]:top-0 [html[data-navbar-style=sticky]_&]:z-50 [html[data-navbar-style=sticky]_&]:overflow-hidden [html[data-navbar-style=sticky]_&]:rounded-t-[inherit] [html[data-navbar-style=sticky]_&]:backdrop-blur-md",
              )}
            >
              <div className="flex w-full min-w-0 items-center justify-between gap-1 px-3 sm:gap-2 sm:px-4 lg:px-6">
                <div className="flex min-w-0 items-center gap-1 lg:gap-2">
                  <SidebarTrigger className="-ml-1" />
                  <Separator
                    orientation="vertical"
                    className="mx-1 data-[orientation=vertical]:h-4 data-[orientation=vertical]:self-center sm:mx-2"
                  />
                  <span className="text-muted-foreground truncate text-sm font-medium">
                    {activeLink(sidebarItems, path)?.title ?? APP_CONFIG.name}
                  </span>
                </div>
                <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
                  <LocaleSwitcher />
                  <ThemeToggleButton />
                </div>
              </div>
            </header>
            <div className="min-h-0 min-w-0 flex-1 overflow-x-hidden p-4 pb-[calc(4.5rem+env(safe-area-inset-bottom))] md:p-6 md:pb-6">
              {children}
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
    <div className="mb-4 flex flex-wrap items-start justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-xl font-semibold tracking-tight">{title}</h1>
        {description && <p className="text-muted-foreground mt-1 text-sm">{description}</p>}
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
