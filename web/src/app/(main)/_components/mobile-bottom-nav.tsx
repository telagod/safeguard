"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { MenuIcon } from "lucide-react";

import { useSidebar } from "@/components/ui/sidebar";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { primaryItems } from "@/navigation/sidebar/sidebar-items";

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

const PRIMARY_ITEMS = primaryItems.filter((item) => ["dashboard", "tasks", "findings", "approvals"].includes(item.id));

function isItemActive(path: string, href: string) {
  return path === href || path.startsWith(`${href}/`);
}

/** App-like bottom tab bar for phones; the "More" tab opens the full sidebar sheet. */
export function MobileBottomNav() {
  const pathname = usePathname();
  const { toggleSidebar, openMobile } = useSidebar();
  if (!shouldShowMobileNav(pathname)) return null;

  const path = normalizePath(pathname);
  const anyPrimaryActive = PRIMARY_ITEMS.some((item) => isItemActive(path, item.url));

  return (
    <nav
      aria-label={t("Primary navigation")}
      className="fixed inset-x-0 bottom-0 z-40 border-t bg-background/90 pb-[env(safe-area-inset-bottom)] shadow-[0_-8px_24px_-16px_rgb(0_0_0/0.35)] backdrop-blur-xl md:hidden"
    >
      <div className="mx-auto grid h-14 max-w-md grid-cols-5 pr-[env(safe-area-inset-right)] pl-[env(safe-area-inset-left)]">
        {PRIMARY_ITEMS.map((item) => {
          const Icon = item.icon;
          const active = isItemActive(path, item.url);
          let label = item.title;
          if (item.id === "dashboard") label = t("Home");
          else if (item.id === "approvals") label = t("Reviews");
          return (
            <Link
              key={item.id}
              prefetch={false}
              href={item.url}
              aria-label={label === item.title ? label : `${label} · ${item.title}`}
              aria-current={active ? "page" : undefined}
              className={cn(
                "group relative flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 font-medium text-[10px] transition-colors active:bg-muted/60",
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
              <span className={cn("max-w-full truncate", active && "font-semibold")}>{label}</span>
            </Link>
          );
        })}
        <button
          type="button"
          onClick={toggleSidebar}
          aria-label={t("More")}
          aria-expanded={openMobile}
          className={cn(
            "group relative flex min-w-0 touch-manipulation flex-col items-center justify-center gap-0.5 px-1 font-medium text-[10px] transition-colors active:bg-muted/60",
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
