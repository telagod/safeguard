"use client";

import { type ReactNode, useEffect, useState } from "react";

import { usePathname } from "next/navigation";

import { Moon, Sun } from "lucide-react";

import { AiPlanDialog } from "@/components/batch/ai-plan-dialog";
import { InstallPwaButton } from "@/components/pwa/install-pwa-button";
import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { t } from "@/i18n";
import { persistPreference } from "@/lib/preferences/preferences-storage";
import { cn } from "@/lib/utils";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

import { shouldShowMobileNav } from "./mobile-bottom-nav";
import { SectionSwitcher } from "./section-switcher";
import { SearchDialog } from "./sidebar/search-dialog";

// Task detail pages stay as-is: they bring their own header/Tabs and padding, so no extra global header or padding is stacked here.
function isFullBleed(pathname: string) {
  const p = (() => {
    try {
      return decodeURIComponent(pathname);
    } catch {
      return pathname;
    }
  })();
  // Static export enables trailingSlash, so the list page's own pathname is "/function/tasks/",
  // strip the trailing slash before the prefix test, or the list page would be mistaken for a detail page and lose the global header.
  const normalized = p.replace(/\/+$/, "");
  return normalized.startsWith("/function/tasks/") || normalized === "/function/findings/detail";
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
      className="size-7 text-muted-foreground hover:text-foreground"
    >
      {isDark ? <Sun className="size-3.5" aria-hidden="true" /> : <Moon className="size-3.5" aria-hidden="true" />}
    </Button>
  );
}

export function MainContent({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  const [aiPlanOpen, setAiPlanOpen] = useState(false);
  useEffect(() => {
    const onPlan = () => setAiPlanOpen(true);
    window.addEventListener("safeguard:ai-plan", onPlan);
    return () => window.removeEventListener("safeguard:ai-plan", onPlan);
  }, []);
  if (isFullBleed(pathname)) {
    return (
      <>
        <SearchDialog hideTrigger />
        {children}
        <AiPlanDialog open={aiPlanOpen} onOpenChange={setAiPlanOpen} context={{ page: pathname }} />
      </>
    );
  }

  const showMobileNav = shouldShowMobileNav(pathname);

  return (
    <>
      <header
        className={cn(
          "flex h-12 shrink-0 items-center gap-2 border-b transition-[width,height] ease-linear group-has-data-[collapsible=icon]/sidebar-wrapper:h-12",
          "[html[data-navbar-style=sticky]_&]:sticky [html[data-navbar-style=sticky]_&]:top-0 [html[data-navbar-style=sticky]_&]:z-50 [html[data-navbar-style=sticky]_&]:overflow-hidden [html[data-navbar-style=sticky]_&]:rounded-t-[inherit] [html[data-navbar-style=sticky]_&]:bg-background/50 [html[data-navbar-style=sticky]_&]:backdrop-blur-md",
        )}
      >
        <div className="flex w-full min-w-0 items-center justify-between gap-1 px-3 sm:gap-2 sm:px-4 lg:px-6">
          <div className="flex min-w-0 items-center gap-1 lg:gap-2">
            <SidebarTrigger className="-ml-1" />
            <Separator
              orientation="vertical"
              className="mx-1 data-[orientation=vertical]:h-4 data-[orientation=vertical]:self-center sm:mx-2"
            />
            <SearchDialog />
            <SectionSwitcher pathname={pathname} />
          </div>
          <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
            <InstallPwaButton />
            <ThemeToggleButton />
          </div>
        </div>
      </header>
      <div
        className={cn(
          "min-h-0 min-w-0 flex-1 overflow-x-hidden p-4 has-data-[viewport-lock=true]:flex has-data-[viewport-lock=true]:flex-col has-data-[viewport-lock=true]:overflow-hidden has-data-[content-padding=false]:p-0 md:p-6 md:has-data-[content-padding=false]:p-0",
          showMobileNav && "pb-[calc(4.5rem+env(safe-area-inset-bottom))] md:pb-6",
        )}
      >
        {children}
      </div>
      <AiPlanDialog open={aiPlanOpen} onOpenChange={setAiPlanOpen} context={{ page: pathname }} />
    </>
  );
}
