import { ShieldAlertIcon } from "lucide-react";

import { t } from "@/i18n";

export function PlaintextNotice({ archive = false }: { archive?: boolean }) {
  return (
    <p className="flex min-w-0 items-start gap-2 rounded-md border bg-muted/30 p-3 text-xs leading-relaxed [overflow-wrap:anywhere]">
      <ShieldAlertIcon className="mt-0.5 size-4 shrink-0" aria-hidden />
      <span>
        {archive
          ? t(
              "All sessions share one administrator account. Archives can contain plaintext credentials and history. Restrict access to archive storage and backups.",
            )
          : t(
              "All sessions share one administrator account. Exports may contain plaintext credentials and evidence. Store them securely and share only with authorized recipients.",
            )}
      </span>
    </p>
  );
}
