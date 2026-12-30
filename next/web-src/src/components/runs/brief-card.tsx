"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  BookOpenIcon,
  ChevronRightIcon,
  FileTextIcon,
  InfoIcon,
  ListChecksIcon,
  ShieldAlertIcon,
  TargetIcon,
} from "lucide-react";

import { CopyButton } from "@/components/copy-button";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { t } from "@/i18n";
import type { BriefCardData } from "@/lib/types";
import { cn } from "@/lib/utils";

const FALLBACK_PREVIEW_LIMIT = 280;
const KNOWN_FACTS_PREVIEW_COUNT = 2;

interface KeyedText {
  key: string;
  text: string;
}

function normalizeList(items: string[] | null | undefined): string[] {
  if (!Array.isArray(items)) return [];
  return items.map((item) => (typeof item === "string" ? item.trim() : "")).filter(Boolean);
}

function toKeyedList(items: string[]): KeyedText[] {
  const seen = new Map<string, number>();
  return items.map((text) => {
    const count = (seen.get(text) ?? 0) + 1;
    seen.set(text, count);
    return {
      key: count === 1 ? text : `${text}#${count}`,
      text,
    };
  });
}

function normalizeSkillName(raw: string): string {
  return raw.replace(/^(?:\.\.\/)?skills-ro\//, "").trim();
}

export function truncateText(text: string, maxChars: number): string {
  const cleaned = text.trim();
  if (cleaned.length <= maxChars) return cleaned;
  return `${cleaned.slice(0, maxChars).trimEnd()}…`;
}

export function firstLinePreview(text: string, maxChars = 60): string {
  const line = text
    .split(/\r?\n/)
    .map((segment) => segment.replace(/\s+/g, " ").trim())
    .find(Boolean);
  if (!line) return "";
  return truncateText(line, maxChars);
}

export function BriefCard({
  brief,
  objective,
  target,
  compact = false,
  className,
}: {
  brief?: BriefCardData;
  objective?: string;
  target?: string;
  compact?: boolean;
  className?: string;
}) {
  const [rawOpen, setRawOpen] = React.useState(false);
  const [knownFactsExpanded, setKnownFactsExpanded] = React.useState(false);

  const headline = brief?.headline?.trim() ?? "";
  const summary = brief?.summary?.trim() ?? "";
  const targetHint = brief?.target_hint?.trim() ?? "";
  const showTargetHint = Boolean(targetHint && targetHint !== (target?.trim() ?? ""));

  const goals = React.useMemo(() => toKeyedList(normalizeList(brief?.goals)), [brief?.goals]);
  const constraints = React.useMemo(() => toKeyedList(normalizeList(brief?.constraints)), [brief?.constraints]);
  const knownFacts = React.useMemo(() => toKeyedList(normalizeList(brief?.known_facts)), [brief?.known_facts]);
  const skills = React.useMemo(
    () => toKeyedList(normalizeList(brief?.skills).map(normalizeSkillName).filter(Boolean)),
    [brief?.skills],
  );

  const rawText = brief?.raw?.trim() || objective?.trim() || "";
  const hasSummary = summary.length > 30;
  const hasStructuredSections = goals.length > 0 || constraints.length > 0 || knownFacts.length > 0;
  const isFallback = !brief || (!hasStructuredSections && !hasSummary && !showTargetHint && skills.length === 0);

  if (!brief && !objective?.trim()) {
    return null;
  }

  if (isFallback) {
    const fallbackSource = headline || objective?.trim() || rawText;
    if (!fallbackSource) return null;

    const normalizedPreview = fallbackSource.replace(/\s+/g, " ").trim();
    const isTruncated = normalizedPreview.length > FALLBACK_PREVIEW_LIMIT;
    const previewText = isTruncated ? truncateText(normalizedPreview, FALLBACK_PREVIEW_LIMIT) : normalizedPreview;
    const expandableRaw = rawText || fallbackSource;
    const canExpandRaw = Boolean(expandableRaw && (isTruncated || expandableRaw !== previewText));

    return (
      <Card size="sm" className={cn("overflow-hidden", className)}>
        <CardContent className="grid gap-2.5">
          <div className="flex items-start gap-2.5">
            <span className="bg-primary/10 text-primary mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-md">
              <FileTextIcon className="size-3.5" aria-hidden="true" />
            </span>
            <div className="min-w-0 flex-1 space-y-1">
              <p className="text-muted-foreground text-[11px] font-medium tracking-wide uppercase">{t("Task brief")}</p>
              <p className="text-foreground/90 text-sm leading-relaxed [overflow-wrap:anywhere] break-words">
                {previewText}
              </p>
            </div>
          </div>

          {canExpandRaw && (
            <div className="border-t pt-2">
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => setRawOpen((prev) => !prev)}
                  className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-xs transition-colors"
                  aria-expanded={rawOpen}
                >
                  <ChevronRightIcon
                    className={cn("size-3.5 shrink-0 transition-transform duration-150", rawOpen && "rotate-90")}
                    aria-hidden="true"
                  />
                  <span>{t("View raw task instruction (incl. full regex / params)")}</span>
                </button>
                {rawOpen && (
                  <CopyButton text={expandableRaw} size="xs" variant="ghost" className="ml-auto h-6 text-xs" />
                )}
              </div>
              {rawOpen && (
                <pre className="bg-muted/50 mt-2 max-h-72 overflow-y-auto rounded-lg border p-3 font-mono text-xs leading-5 break-words whitespace-pre-wrap">
                  {expandableRaw}
                </pre>
              )}
            </div>
          )}
        </CardContent>
      </Card>
    );
  }

  const displayHeadline = truncateText(headline || firstLinePreview(rawText, 80), FALLBACK_PREVIEW_LIMIT);
  const hasBothGoalsAndConstraints = goals.length > 0 && constraints.length > 0;
  const visibleKnownFacts = knownFactsExpanded ? knownFacts : knownFacts.slice(0, KNOWN_FACTS_PREVIEW_COUNT);
  const hiddenKnownFactsCount = Math.max(0, knownFacts.length - KNOWN_FACTS_PREVIEW_COUNT);

  return (
    <Card size={compact ? "sm" : "default"} className={cn("overflow-hidden", className)}>
      <CardContent className={cn("grid", compact ? "gap-3" : "gap-3.5")}>
        {/* Top block: headline + target_hint & skill chips + optional summary */}
        <div className="min-w-0 space-y-2">
          <div className="flex items-start gap-2.5">
            <span className="bg-primary/10 text-primary mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-md">
              <FileTextIcon className="size-3.5" aria-hidden="true" />
            </span>
            <div className="min-w-0 flex-1 space-y-1.5">
              {displayHeadline && (
                <h2
                  className={cn(
                    "text-foreground leading-snug font-medium [overflow-wrap:anywhere] break-words",
                    compact ? "text-sm" : "text-sm sm:text-base",
                  )}
                >
                  {displayHeadline}
                </h2>
              )}

              {(showTargetHint || skills.length > 0) && (
                <div className="flex flex-wrap items-center gap-1.5">
                  {showTargetHint && (
                    <Badge
                      variant="secondary"
                      className="border-border/60 bg-muted/60 max-w-full gap-1 border font-mono text-[11px]"
                      title={targetHint}
                    >
                      <TargetIcon className="text-primary size-3 shrink-0" aria-hidden="true" />
                      <span className="truncate">{t("Target: {target}", { target: targetHint })}</span>
                    </Badge>
                  )}
                  {skills.map((skill) => (
                    <Badge
                      key={skill.key}
                      variant="outline"
                      className="text-muted-foreground max-w-full gap-1 font-mono text-[11px]"
                      title={`../skills-ro/${skill.text}`}
                    >
                      <BookOpenIcon className="size-3 shrink-0" aria-hidden="true" />
                      <span className="truncate">{skill.text}</span>
                    </Badge>
                  ))}
                </div>
              )}
            </div>
          </div>

          {hasSummary && <p className="text-muted-foreground pl-8.5 text-sm leading-relaxed">{summary}</p>}
        </div>

        {/* Compact summary chips when rendered in OverviewTab */}
        {compact && hasStructuredSections && (
          <div className="flex flex-wrap items-center gap-1.5 pl-8.5">
            {goals.length > 0 && (
              <Badge variant="secondary" className="gap-1 text-[11px]">
                <ListChecksIcon className="text-primary size-3 shrink-0" aria-hidden="true" />
                {t("{count} goals", { count: goals.length })}
              </Badge>
            )}
            {constraints.length > 0 && (
              <Badge
                variant="outline"
                className="gap-1 border-amber-500/30 bg-amber-500/10 text-[11px] text-amber-800 dark:text-amber-300"
              >
                <ShieldAlertIcon className="size-3 shrink-0" aria-hidden="true" />
                {t("{count} constraints", { count: constraints.length })}
              </Badge>
            )}
            {knownFacts.length > 0 && (
              <Badge variant="outline" className="text-muted-foreground gap-1 text-[11px]">
                <InfoIcon className="size-3 shrink-0" aria-hidden="true" />
                {t("{count} known facts", { count: knownFacts.length })}
              </Badge>
            )}
          </div>
        )}

        {/* Full mode: structured Goals (2/3) + Constraints (1/3) grid */}
        {!compact && (goals.length > 0 || constraints.length > 0) && (
          <div
            className={cn("grid min-w-0 grid-cols-1 gap-3", hasBothGoalsAndConstraints ? "lg:grid-cols-3" : undefined)}
          >
            {goals.length > 0 && (
              <div
                className={cn(
                  "bg-muted/20 min-w-0 rounded-lg border p-3.5",
                  hasBothGoalsAndConstraints ? "lg:col-span-2" : undefined,
                )}
              >
                <div className="mb-2.5 flex items-center gap-1.5 text-xs font-medium">
                  <ListChecksIcon className="text-primary size-3.5 shrink-0" aria-hidden="true" />
                  <span>{t("Task goals")}</span>
                  <Badge variant="secondary" className="ml-auto font-mono text-[10px]">
                    {goals.length}
                  </Badge>
                </div>
                <ol className="space-y-2">
                  {goals.map((goal, idx) => (
                    <li key={goal.key} className="flex items-start gap-2.5">
                      <span className="bg-primary/10 text-primary mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full font-mono text-[11px] font-medium">
                        {idx + 1}
                      </span>
                      <span className="text-foreground/90 min-w-0 flex-1 text-sm leading-relaxed [overflow-wrap:anywhere] break-words">
                        {goal.text}
                      </span>
                    </li>
                  ))}
                </ol>
              </div>
            )}

            {constraints.length > 0 && (
              <div
                className={cn(
                  "min-w-0 rounded-lg border border-amber-500/25 bg-amber-500/[0.05] p-3.5 dark:bg-amber-500/[0.08]",
                  hasBothGoalsAndConstraints ? "lg:col-span-1" : undefined,
                )}
              >
                <div className="mb-2.5 flex items-center gap-1.5 text-xs font-medium text-amber-800 dark:text-amber-300">
                  <ShieldAlertIcon className="size-3.5 shrink-0" aria-hidden="true" />
                  <span>{t("Boundaries & constraints")}</span>
                  <Badge
                    variant="outline"
                    className="ml-auto border-amber-500/30 bg-amber-500/10 font-mono text-[10px] text-amber-800 dark:text-amber-300"
                  >
                    {constraints.length}
                  </Badge>
                </div>
                <ul className="space-y-2">
                  {constraints.map((constraint) => (
                    <li key={constraint.key} className="flex items-start gap-2">
                      <AlertCircleIcon
                        className="mt-0.5 size-3.5 shrink-0 text-amber-600 dark:text-amber-400"
                        aria-hidden="true"
                      />
                      <span className="text-foreground/90 min-w-0 flex-1 text-xs leading-relaxed [overflow-wrap:anywhere] break-words sm:text-[13px]">
                        {constraint.text}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
        )}

        {/* Full mode: Known intel (reference) with expand/collapse */}
        {!compact && knownFacts.length > 0 && (
          <div className="border-border/70 bg-muted/25 min-w-0 rounded-lg border p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="text-muted-foreground flex items-center gap-1.5 text-xs font-medium">
                <InfoIcon className="size-3.5 shrink-0" aria-hidden="true" />
                <span>{t("Known intel (for reference)")}</span>
                <Badge variant="secondary" className="font-mono text-[10px]">
                  {knownFacts.length}
                </Badge>
              </div>
              {hiddenKnownFactsCount > 0 && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="text-muted-foreground h-6 px-2 text-xs"
                  onClick={() => setKnownFactsExpanded((prev) => !prev)}
                >
                  {knownFactsExpanded
                    ? t("Collapse")
                    : t("Expand all {count} known facts", { count: knownFacts.length })}
                </Button>
              )}
            </div>
            <ul className="mt-2 space-y-1.5">
              {visibleKnownFacts.map((fact) => (
                <li key={fact.key} className="text-muted-foreground flex items-start gap-2 text-xs leading-relaxed">
                  <span className="bg-muted-foreground/45 mt-1.5 size-1 shrink-0 rounded-full" aria-hidden="true" />
                  <span className="min-w-0 flex-1 overflow-x-auto [overflow-wrap:anywhere] break-words">
                    {fact.text}
                  </span>
                </li>
              ))}
            </ul>
          </div>
        )}

        {/* Collapsed raw task instruction footer */}
        {rawText && (
          <div className="border-t pt-2.5">
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setRawOpen((prev) => !prev)}
                className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-xs transition-colors"
                aria-expanded={rawOpen}
              >
                <ChevronRightIcon
                  className={cn("size-3.5 shrink-0 transition-transform duration-150", rawOpen && "rotate-90")}
                  aria-hidden="true"
                />
                <span>{t("View raw task instruction (incl. full regex / params)")}</span>
              </button>
              {rawOpen && <CopyButton text={rawText} size="xs" variant="ghost" className="ml-auto h-6 text-xs" />}
            </div>
            {rawOpen && (
              <pre className="bg-muted/50 mt-2 max-h-72 overflow-y-auto rounded-lg border p-3 font-mono text-xs leading-5 break-words whitespace-pre-wrap">
                {rawText}
              </pre>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
