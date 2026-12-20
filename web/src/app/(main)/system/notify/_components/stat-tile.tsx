import { ChevronRightIcon } from "lucide-react";

import { Card, CardContent } from "@/components/ui/card";
import { t } from "@/i18n";

export function StatTile({
  label,
  value,
  hint,
  tone,
  action,
}: {
  label: string;
  value: string;
  hint?: string;
  tone?: string;
  action?: () => void;
}) {
  const review = tone === "amber";
  return (
    <Card
      size="sm"
      className={review ? "relative min-w-0 gap-1 border-amber-500/50 bg-amber-500/5" : "relative min-w-0 gap-1"}
    >
      <CardContent>
        {action ? (
          <button
            type="button"
            onClick={action}
            aria-label={`${label} · ${value}`}
            className="flex w-full cursor-pointer items-center justify-between gap-1 text-left font-medium text-xs after:absolute after:inset-0 hover:underline"
          >
            {label}
            <ChevronRightIcon aria-hidden className="size-4 shrink-0" />
          </button>
        ) : (
          <p className="text-muted-foreground text-xs">{label}</p>
        )}
        <p className={`font-semibold text-lg ${tone === "red" ? "text-rose-600" : ""}`}>{value}</p>
        {hint && <p className={`text-xs ${tone === "red" ? "text-rose-600" : "text-muted-foreground"}`}>{hint}</p>}
      </CardContent>
    </Card>
  );
}

// formatBacklog renders backlog milliseconds as a human-readable magnitude.
export function formatBacklog(ms: number): string {
  if (!ms) return "—";
  const seconds = Math.round(ms / 1000);
  if (seconds < 60) return t("{n}s", { n: seconds });
  const minutes = Math.round(ms / 60_000);
  if (minutes < 60) return t("{n}min", { n: minutes });
  return t("{n}h", { n: (ms / 3_600_000).toFixed(1) });
}
