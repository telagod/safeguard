"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { Bug, LayoutDashboard, MenuIcon, MessageSquareIcon, Target } from "lucide-react";

import { useSidebar } from "@/components/ui/sidebar";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

function normalizePath(pathname: string) {
  let decoded = pathname;
  try {
    decoded = decodeURIComponent(pathname);
  } catch {
    // keep the raw pathname when it is not valid UTF-8 percent encoding
  }
  return decoded.replace(/\/+$/, "") || "/";
}

/**
 * Full-viewport workspaces (chat composer, task/finding detail action bars and
 * split skills IDE) manage their own bottom chrome, so the compact tab bar is
 * hidden there to keep the working area unobstructed.
 */
export function shouldShowMobileNav(pathname: string) {
  const path = normalizePath(pathname);
  if (path === "/chat" || path.startsWith("/chat/")) return false;
  if (path.startsWith("/function/tasks/detail")) return false;
  if (path.startsWith("/function/findings/detail")) return false;
  if (path === "/function/browser" || path.startsWith("/function/browser/")) return false;
  if (path === "/system/skills" || path.startsWith("/system/skills/")) return false;
  return true;
}

const PRIMARY_ITEMS = [
  { id: "dashboard", href: "/dashboard", label: "Dashboard", icon: LayoutDashboard },
  { id: "tasks", href: "/function/tasks", label: "Tasks", icon: Target },
  { id: "chat", href: "/chat", label: "Chat", icon: MessageSquareIcon },
  { id: "findings", href: "/function/findings", label: "Findings", icon: Bug },
] as const;

function isItemActive(path: string, href: string) {
  return path === href || path.startsWith(`${href}/`);
}

/** App-like bottom tab bar for phones; the "More" tab opens the full sidebar sheet. */
export function MobileBottomNav() {
  const pathname = usePathname();
  const { toggleSidebar, openMobile } = useSidebar();
  if (!shouldShowMobileNav(pathname)) return null;

  const path = normalizePath(pathname);
  const anyPrimaryActive = PRIMARY_ITEMS.some((item) => isItemActive(path, item.href));

  return (
    <nav
      aria-label={t("Primary navigation")}
      className="bg-background/90 fixed inset-x-0 bottom-0 z-40 border-t pb-[env(safe-area-inset-bottom)] shadow-[0_-8px_24px_-16px_rgb(0_0_0/0.35)] backdrop-blur-xl md:hidden"
    >
      <div className="mx-auto grid h-14 max-w-md grid-cols-5 pl-[env(safe-area-inset-left)] pr-[env(safe-area-inset-right)]">
        {PRIMARY_ITEMS.map((item) => {
          const Icon = item.icon;
          const active = isItemActive(path, item.href);
          return (
            <Link
              key={item.id}
              prefetch={false}
              href={item.href}
              aria-current={active ? "page" : undefined}
              className={cn(
                "group relative flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors active:bg-muted/60",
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
              <span className={cn("max-w-full truncate", active && "font-semibold")}>{t(item.label)}</span>
            </Link>
          );
        })}
        <button
          type="button"
          onClick={toggleSidebar}
          aria-label={t("More")}
          aria-expanded={openMobile}
          className={cn(
            "group relative flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 text-[10px] font-medium transition-colors active:bg-muted/60",
            !anyPrimaryActive || openMobile ? "text-primary" : "text-muted-foreground hover:text-foreground",
          )}
        >
          <span
            className={cn(
              "flex h-7 w-11 items-center justify-center rounded-full transition-colors",
              !anyPrimaryActive || openMobile ? "bg-primary/10" : "group-active:bg-muted",
            )}
          >
            <MenuIcon className="size-[18px]" aria-hidden="true" />
          </span>
          <span className={cn("max-w-full truncate", (!anyPrimaryActive || openMobile) && "font-semibold")}>
            {t("More")}
          </span>
        </button>
      </div>
    </nav>
  );
}
