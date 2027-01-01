"use client";

import * as React from "react";

import Link from "next/link";

import {
  ChevronDownIcon,
  ChevronRightIcon,
  Code2Icon,
  ExternalLinkIcon,
  FileSearchIcon,
  KeyRoundIcon,
  Loader2Icon,
  RefreshCwIcon,
  SaveIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import {
  categoryLabel,
  DISPOSITIONS,
  dispositionBadgeClass,
  dispositionLabel,
  SEVERITIES,
  SeverityBadge,
  severityLabel,
  verdictLabel,
} from "@/components/findings-meta";
import { LootPlaintextBlocks } from "@/components/loot-plaintext-blocks";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import { formatRelativeTime, parseListInput } from "@/lib/time";
import type { FindingsPolicy, Loot, LootScope, LootSummary } from "@/lib/types";
import { cn } from "@/lib/utils";

interface CategoryOption {
  key: string;
  label: string;
}

interface FindingCardProps {
  item: LootSummary;
  scope: LootScope;
  policy?: FindingsPolicy | null;
  categoryOptions: CategoryOption[];
  selected: boolean;
  focused?: boolean;
  detail?: Loot;
  detailLoading: boolean;
  detailError?: string;
  onToggleSelect: (id: number) => void;
  onRequestDetail: (id: number, force?: boolean) => void;
  onUpdated: (updated: Loot) => void;
}

export const FindingCard = React.memo(function FindingCard({
  item,
  scope,
  policy,
  categoryOptions,
  selected,
  focused = false,
  detail,
  detailLoading,
  detailError,
  onToggleSelect,
  onRequestDetail,
  onUpdated,
}: FindingCardProps) {
  const [expanded, setExpanded] = React.useState(focused);
  const [savingSev, setSavingSev] = React.useState(false);
  const [savingCat, setSavingCat] = React.useState(false);
  const [savingTriage, setSavingTriage] = React.useState(false);

  React.useEffect(() => {
    if (focused) {
      setExpanded(true);
      if (!detail && !detailLoading) {
        onRequestDetail(item.id);
      }
    }
  }, [focused, detail, detailLoading, item.id, onRequestDetail]);

  const activeDisp = detail?.disposition ?? item.disposition ?? "open";
  const activeNote = detail?.note ?? item.note ?? "";
  const activeTags = detail?.tags ?? item.tags ?? [];

  const [disposition, setDisposition] = React.useState(activeDisp || "open");
  const [note, setNote] = React.useState(activeNote);
  const [tagsText, setTagsText] = React.useState(activeTags.join(", "));

  React.useEffect(() => {
    setDisposition(activeDisp || "open");
    setNote(activeNote);
    setTagsText(activeTags.join(", "));
  }, [activeDisp, activeNote, activeTags]);

  const triageDirty =
    disposition !== (activeDisp || "open") || note !== activeNote || tagsText !== activeTags.join(", ");

  const isCredentialRow = item.kind === "credential" || item.category === "credential";
  const showInlineSecret = Boolean((scope === "credential" || isCredentialRow) && item.secret?.trim());
  const titleText =
    item.title && item.title.trim() !== "" ? item.title : categoryLabel(item.category, item.kind, policy);
  const normDisp = item.disposition && item.disposition.trim() !== "" ? item.disposition : "open";

  function handleToggleExpand() {
    const next = !expanded;
    setExpanded(next);
    if (next && !detail && !detailLoading) {
      onRequestDetail(item.id);
    }
  }

  async function changeSeverity(sev: string) {
    setSavingSev(true);
    try {
      const updated = await api.patchLoot(item.id, { severity: sev });
      toast.success(t("Rating updated to {severity} (manual)", { severity: severityLabel(sev, policy) }));
      onUpdated(updated);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSavingSev(false);
    }
  }

  async function changeCategory(cat: string) {
    setSavingCat(true);
    try {
      const updated = await api.patchLoot(item.id, { category: cat });
      toast.success(t("Category updated (manual)"));
      onUpdated(updated);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSavingCat(false);
    }
  }

  async function handleSaveTriage() {
    setSavingTriage(true);
    try {
      const updated = await api.patchLoot(item.id, {
        disposition,
        note,
        tags: parseListInput(tagsText),
      });
      toast.success(t("Saved triage for finding #{id}", { id: item.id }));
      onUpdated(updated);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSavingTriage(false);
    }
  }

  const effectiveCatOptions = React.useMemo(() => {
    if (!item.category || categoryOptions.some((c) => c.key === item.category)) return categoryOptions;
    return [...categoryOptions, { key: item.category, label: item.category }];
  }, [categoryOptions, item.category]);

  return (
    <Card
      size="sm"
      className={cn(
        "shadow-none transition-colors",
        (selected || focused) && "border-primary/50 bg-primary/[0.025] ring-primary/20 ring-1",
      )}
    >
      <CardContent className="flex gap-3 px-3.5 py-3 sm:px-4">
        <div className="pt-0.5">
          <Checkbox
            checked={selected}
            onCheckedChange={() => onToggleSelect(item.id)}
            aria-label={t("Select finding #{id}", { id: item.id })}
          />
        </div>

        <div className="grid min-w-0 flex-1 gap-2">
          {/* Header row */}
          <div className="flex flex-wrap items-start justify-between gap-x-3 gap-y-1">
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              <SeverityBadge severity={item.severity || "medium"} policy={policy} />
              <button
                type="button"
                onClick={handleToggleExpand}
                className="hover:text-primary min-w-0 text-left text-sm font-medium transition-colors"
              >
                {titleText}
              </button>
              <Badge
                variant="outline"
                className={cn(
                  "text-[10px]",
                  item.verdict === "verified"
                    ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                    : "text-muted-foreground",
                )}
              >
                {verdictLabel(item.verdict)}
              </Badge>
              {normDisp !== "open" && (
                <Badge variant="outline" className={cn("text-[10px]", dispositionBadgeClass[normDisp])}>
                  {dispositionLabel(normDisp)}
                </Badge>
              )}
              {item.severity_source === "manual" && (
                <Badge variant="secondary" className="text-[10px]">
                  {t("Manual")}
                </Badge>
              )}
              {item.has_poc && (
                <Badge
                  variant="outline"
                  className="gap-1 border-emerald-500/30 bg-emerald-500/5 text-[10px] text-emerald-700 dark:text-emerald-300"
                >
                  <Code2Icon className="size-2.5" />
                  PoC
                </Badge>
              )}
              {item.has_secret && (
                <Badge
                  variant="outline"
                  className="gap-1 border-amber-500/35 bg-amber-500/10 text-[10px] text-amber-700 dark:text-amber-300"
                >
                  <KeyRoundIcon className="size-2.5" />
                  {t("Secret")}
                </Badge>
              )}
              {item.has_evidence && (
                <Badge variant="outline" className="text-muted-foreground gap-1 text-[10px]">
                  <FileSearchIcon className="size-2.5" />
                  {t("Evidence")}
                </Badge>
              )}
              {item.occurrences > 1 && (
                <Badge variant="secondary" className="font-mono text-[10px] tabular-nums">
                  ×{item.occurrences}
                </Badge>
              )}
            </div>
            <span className="text-muted-foreground shrink-0 text-[11px] tabular-nums">
              {formatRelativeTime(item.updated_at)}
            </span>
          </div>

          {/* Summary description */}
          {item.plain && (
            <p className="text-muted-foreground line-clamp-2 text-xs leading-relaxed break-words">{item.plain}</p>
          )}

          {/* Inline plaintext credential secret in credential scope (never masked) */}
          {showInlineSecret && item.secret && (
            <div className="flex items-start gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/5 p-2">
              <KeyRoundIcon className="mt-1 size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
              <code className="bg-background/80 block min-w-0 flex-1 rounded border px-2 py-1 font-mono text-xs break-all whitespace-pre-wrap select-all">
                {item.secret}
              </code>
              <CopyButton text={item.secret} size="xs" />
            </div>
          )}

          {/* Footer actions */}
          <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5 text-xs">
            <Link
              href={`/runs/detail?id=${encodeURIComponent(item.run_id)}`}
              className="text-primary inline-flex max-w-full min-w-0 items-center gap-1 font-mono text-xs hover:underline"
            >
              <span className="truncate">{item.target || item.run_id}</span>
              <ExternalLinkIcon className="size-3 shrink-0" />
            </Link>
            <div className="flex flex-wrap items-center gap-1.5">
              <Select
                value={item.severity || "medium"}
                onValueChange={(v) => void changeSeverity(v)}
                disabled={savingSev}
              >
                <SelectTrigger className="h-7 w-22 text-xs" aria-label={t("Severity")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {SEVERITIES.map((s) => (
                    <SelectItem key={s} value={s} className="text-xs">
                      {severityLabel(s, policy)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select
                value={item.category && item.category.trim() !== "" ? item.category : "other"}
                onValueChange={(v) => void changeCategory(v)}
                disabled={savingCat}
              >
                <SelectTrigger className="h-7 w-32 text-xs sm:w-36" aria-label={t("Category")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {effectiveCatOptions.map((c) => (
                    <SelectItem key={c.key} value={c.key} className="text-xs">
                      {c.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-7 gap-1 px-2 text-xs"
                onClick={handleToggleExpand}
              >
                {expanded ? <ChevronDownIcon className="size-3.5" /> : <ChevronRightIcon className="size-3.5" />}
                {t("Details & evidence")}
              </Button>
            </div>
          </div>

          {/* Expanded lazy-loaded detail panel */}
          {expanded && (
            <div className="bg-muted/35 mt-1 grid gap-3 rounded-md border p-3 text-xs">
              {detailLoading && !detail && (
                <div className="grid gap-2" aria-busy="true">
                  <Skeleton className="h-4 w-3/4" />
                  <Skeleton className="h-20 w-full" />
                  <Skeleton className="h-10 w-full" />
                </div>
              )}
              {!detail && detailError && !detailLoading && (
                <div className="border-destructive/40 bg-destructive/5 flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2">
                  <span className="text-destructive">{detailError}</span>
                  <Button type="button" variant="outline" size="xs" onClick={() => onRequestDetail(item.id, true)}>
                    <RefreshCwIcon />
                    {t("Retry")}
                  </Button>
                </div>
              )}
              {detail && (
                <>
                  {detail.plain && detail.plain !== item.plain && (
                    <div className="grid gap-1">
                      <p className="text-muted-foreground font-medium">{t("Full description")}</p>
                      <p className="leading-relaxed break-words whitespace-pre-wrap">{detail.plain}</p>
                    </div>
                  )}

                  <LootPlaintextBlocks item={detail} hideSecret={showInlineSecret} />

                  {detail.reason && (
                    <div className="rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-2 text-amber-800 dark:text-amber-300">
                      <span className="font-medium">{t("Reason")}: </span>
                      {detail.reason}
                    </div>
                  )}

                  {detail.evidence && (
                    <div className="grid gap-1.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <p className="text-muted-foreground font-medium">{t("Evidence")}</p>
                        <CopyButton text={detail.evidence} label={t("Copy evidence")} size="xs" />
                      </div>
                      <pre className="bg-background/80 max-h-72 overflow-auto rounded-md border p-2.5 font-mono text-[11px] leading-relaxed break-all whitespace-pre-wrap">
                        {detail.evidence}
                      </pre>
                    </div>
                  )}

                  {detail.fix && (
                    <div className="grid gap-1">
                      <p className="text-muted-foreground font-medium">{t("Remediation")}</p>
                      <p className="leading-relaxed break-words whitespace-pre-wrap">{detail.fix}</p>
                    </div>
                  )}

                  {/* Inline triage editor */}
                  <div className="grid gap-3 border-t pt-3">
                    <div className="grid gap-3 sm:grid-cols-[minmax(150px,180px)_minmax(0,1fr)]">
                      <div className="grid gap-1.5">
                        <Label htmlFor={`finding-disp-${item.id}`} className="text-xs">
                          {t("Disposition")}
                        </Label>
                        <Select value={disposition} onValueChange={setDisposition} disabled={savingTriage}>
                          <SelectTrigger id={`finding-disp-${item.id}`} className="h-8 w-full text-xs">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {DISPOSITIONS.map((d) => (
                              <SelectItem key={d} value={d} className="text-xs">
                                {dispositionLabel(d)}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </div>
                      <div className="grid gap-1.5">
                        <Label htmlFor={`finding-tags-${item.id}`} className="text-xs">
                          {t("Tags")}
                        </Label>
                        <Input
                          id={`finding-tags-${item.id}`}
                          value={tagsText}
                          onChange={(e) => setTagsText(e.target.value)}
                          disabled={savingTriage}
                          placeholder={t("auth, high-impact")}
                          className="h-8 font-mono text-xs"
                        />
                      </div>
                    </div>

                    <div className="grid gap-1.5">
                      <Label htmlFor={`finding-note-${item.id}`} className="text-xs">
                        {t("Note")}
                      </Label>
                      <Textarea
                        id={`finding-note-${item.id}`}
                        rows={2}
                        value={note}
                        onChange={(e) => setNote(e.target.value)}
                        disabled={savingTriage}
                        placeholder={t("Add triage notes or reproduction context…")}
                        className="text-xs"
                      />
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="text-muted-foreground flex flex-wrap gap-x-4 gap-y-1 font-mono text-[11px]">
                        {detail.vuln_class && <span>vuln_class: {detail.vuln_class}</span>}
                        <span>#{detail.id}</span>
                        <span>{formatShortDateTime(detail.updated_at, { empty: "—" })}</span>
                      </div>
                      <Button
                        type="button"
                        size="sm"
                        disabled={savingTriage || !triageDirty}
                        onClick={() => void handleSaveTriage()}
                      >
                        {savingTriage ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                        {t("Save triage")}
                      </Button>
                    </div>
                  </div>
                </>
              )}
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  );
});
