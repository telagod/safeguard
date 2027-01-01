"use client";

import * as React from "react";

import { ChevronDownIcon, ChevronRightIcon, Code2Icon, DatabaseIcon, KeyRoundIcon } from "lucide-react";

import { CopyButton } from "@/components/copy-button";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import type { Loot } from "@/lib/types";

export function LootPlaintextBlocks({ item, hideSecret = false }: { item: Loot; hideSecret?: boolean }) {
  const [pocOpen, setPocOpen] = React.useState(false);
  const [baselineOpen, setBaselineOpen] = React.useState(false);

  const hasSecret = !hideSecret && Boolean(item.secret?.trim());
  const hasPoc = Boolean(item.poc_content?.trim());
  const hasBaseline = Boolean(item.baseline_content?.trim());

  if (!hasSecret && !hasPoc && !hasBaseline) return null;

  return (
    <div className="grid gap-2.5">
      {hasSecret && (
        <div className="grid gap-1.5 rounded-md border border-emerald-500/30 bg-emerald-500/5 p-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-xs font-medium text-emerald-700 dark:text-emerald-300">
              <KeyRoundIcon className="size-3.5" />
              {t("Plaintext credential")}
            </span>
            <Badge
              variant="outline"
              className="border-emerald-500/30 bg-emerald-500/10 text-[10px] text-emerald-700 dark:text-emerald-300"
            >
              {t("L0 permanent")}
            </Badge>
          </div>
          <div className="flex items-start gap-2">
            <code className="bg-background/80 block min-w-0 flex-1 rounded border px-2 py-1.5 font-mono text-sm break-all whitespace-pre-wrap select-all">
              {item.secret}
            </code>
            <CopyButton text={item.secret} size="sm" />
          </div>
        </div>
      )}

      {hasPoc && (
        <div className="grid gap-2">
          <div>
            <Button
              type="button"
              size="xs"
              variant="outline"
              className="gap-1.5"
              onClick={() => setPocOpen((v) => !v)}
            >
              {pocOpen ? <ChevronDownIcon className="size-3.5" /> : <ChevronRightIcon className="size-3.5" />}
              <Code2Icon className="size-3.5 text-emerald-600 dark:text-emerald-400" />
              {t("View PoC script (archived permanently)")}
            </Button>
          </div>
          {pocOpen && (
            <div className="bg-muted/40 grid gap-2 rounded-md border p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-muted-foreground inline-flex items-center gap-1.5 text-[11px]">
                  <DatabaseIcon className="size-3 text-emerald-600 dark:text-emerald-400" />
                  {t("Stored directly in the database; unaffected by sandbox cleanup.")}
                </span>
                <CopyButton text={item.poc_content} label={t("Copy PoC")} size="xs" />
              </div>
              <pre className="bg-muted/60 max-h-80 overflow-auto rounded-md border p-3 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap">
                {item.poc_content}
              </pre>
            </div>
          )}
        </div>
      )}

      {hasBaseline && (
        <div className="grid gap-2">
          <div>
            <Button
              type="button"
              size="xs"
              variant="outline"
              className="gap-1.5"
              onClick={() => setBaselineOpen((v) => !v)}
            >
              {baselineOpen ? <ChevronDownIcon className="size-3.5" /> : <ChevronRightIcon className="size-3.5" />}
              <Code2Icon className="text-muted-foreground size-3.5" />
              {t("View baseline script (archived permanently)")}
            </Button>
          </div>
          {baselineOpen && (
            <div className="bg-muted/40 grid gap-2 rounded-md border p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-muted-foreground inline-flex items-center gap-1.5 text-[11px]">
                  <DatabaseIcon className="size-3" />
                  {t("Stored directly in the database; unaffected by sandbox cleanup.")}
                </span>
                <CopyButton text={item.baseline_content} label={t("Copy baseline")} size="xs" />
              </div>
              <pre className="bg-muted/60 max-h-80 overflow-auto rounded-md border p-3 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap">
                {item.baseline_content}
              </pre>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
