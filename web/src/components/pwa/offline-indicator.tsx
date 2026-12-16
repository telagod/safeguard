"use client";

import { useEffect, useState } from "react";

import { WifiOffIcon } from "lucide-react";

import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** Compact offline chip shown in the shell header when the browser has no network. */
export function OfflineIndicator({ className }: { className?: string }) {
  const [offline, setOffline] = useState(false);

  useEffect(() => {
    const update = () => setOffline(!navigator.onLine);
    update();
    window.addEventListener("online", update);
    window.addEventListener("offline", update);
    return () => {
      window.removeEventListener("online", update);
      window.removeEventListener("offline", update);
    };
  }, []);

  if (!offline) return null;

  return (
    <span
      role="status"
      aria-label={t("You are offline")}
      title={t("You are offline")}
      className={cn(
        "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 px-2 text-xs font-medium text-amber-900 dark:text-amber-200",
        className,
      )}
    >
      <WifiOffIcon className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
      <span>{t("Offline")}</span>
    </span>
  );
}
