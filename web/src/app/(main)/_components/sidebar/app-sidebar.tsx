"use client";

import { useEffect } from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { XIcon } from "lucide-react";
import { useShallow } from "zustand/react/shallow";

import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuAction,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarSeparator,
  useSidebar,
} from "@/components/ui/sidebar";
import { APP_CONFIG } from "@/config/app-config";
import { useCurrentUser } from "@/hooks/use-current-user";
import { t } from "@/i18n";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

import { CompanySwitcher } from "./company-switcher";
import { NavMain } from "./nav-main";
import { NavRowContent, SplitRow } from "./nav-row";
import { NavUser } from "./nav-user";

export function AppSidebar({ ...props }: React.ComponentProps<typeof Sidebar>) {
  const currentUser = useCurrentUser();
  const pathname = usePathname();
  const { isMobile, setOpenMobile } = useSidebar();
  const { sidebarVariant, sidebarCollapsible, isSynced } = usePreferencesStore(
    useShallow((s) => ({
      sidebarVariant: s.sidebarVariant,
      sidebarCollapsible: s.sidebarCollapsible,
      isSynced: s.isSynced,
    })),
  );

  const variant = isSynced ? sidebarVariant : props.variant;
  const collapsible = isSynced ? sidebarCollapsible : props.collapsible;

  // The mobile sidebar is a modal sheet: navigating to a new route should reveal
  // the destination instead of leaving the sheet open over the page.
  // biome-ignore lint/correctness/useExhaustiveDependencies: pathname re-runs the close on every navigation
  useEffect(() => {
    if (isMobile) setOpenMobile(false);
  }, [isMobile, pathname, setOpenMobile]);

  return (
    <Sidebar {...props} variant={variant} collapsible={collapsible}>
      <SidebarHeader className="gap-1 group-data-[variant=floating]:pt-0.5">
        <SidebarMenu>
          <SidebarMenuItem>
            <SplitRow>
              <SidebarMenuButton
                asChild
                variant="split"
                className="font-semibold tracking-tight group-data-[variant=floating]:h-7 md:h-8"
              >
                <Link
                  prefetch={false}
                  href="/dashboard"
                  aria-label={APP_CONFIG.name}
                  onClick={() => isMobile && setOpenMobile(false)}
                >
                  <NavRowContent
                    label={APP_CONFIG.name}
                    icon={
                      <picture>
                        <source srcSet="/logo.webp" type="image/webp" />
                        <img src="/logo.png" alt="" width={28} height={28} className="size-7" />
                      </picture>
                    }
                  />
                </Link>
              </SidebarMenuButton>
              {isMobile && (
                <SidebarMenuAction type="button" aria-label={t("Close")} onClick={() => setOpenMobile(false)}>
                  <XIcon aria-hidden="true" />
                </SidebarMenuAction>
              )}
            </SplitRow>
          </SidebarMenuItem>
        </SidebarMenu>
        <CompanySwitcher />
      </SidebarHeader>
      <SidebarSeparator />
      <SidebarContent>
        <NavMain />
      </SidebarContent>
      <SidebarSeparator />
      <SidebarFooter>
        <NavUser user={currentUser} />
      </SidebarFooter>
    </Sidebar>
  );
}
