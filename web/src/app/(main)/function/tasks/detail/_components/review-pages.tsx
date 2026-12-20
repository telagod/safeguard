"use client";

import { type ReactNode, useState } from "react";

import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

// Keep the DOM bounded even for a large ledger or frozen company snapshot.
export function ReviewPages<T>({
  items,
  render,
  limit = 12,
}: {
  items: readonly T[];
  render: (item: T, index: number) => ReactNode;
  limit?: number;
}) {
  const [page, setPage] = useState(0);
  const last = Math.max(0, Math.ceil(items.length / limit) - 1);
  const current = Math.min(page, last);
  const first = current * limit;
  return (
    <div className="min-w-0 space-y-2">
      {last > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-1 text-xs">
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={current === 0}
            onClick={() => setPage(current - 1)}
          >
            {t("Previous")}
          </Button>
          <span role="status" className="tabular-nums">
            {first + 1}–{Math.min(first + limit, items.length)} / {items.length}
          </span>
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={current === last}
            onClick={() => setPage(current + 1)}
          >
            {t("Next")}
          </Button>
        </div>
      )}
      <ul className="min-w-0 divide-y rounded-md border text-xs leading-relaxed [overflow-wrap:anywhere]">
        {items.slice(first, first + limit).map((item, index) => render(item, first + index))}
      </ul>
    </div>
  );
}
