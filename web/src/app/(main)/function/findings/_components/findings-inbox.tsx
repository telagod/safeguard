"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowLeftIcon,
  ArrowUpRightIcon,
  ChevronDownIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  ChevronUpIcon,
  PencilIcon,
} from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Kbd } from "@/components/ui/kbd";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { t } from "@/i18n";
import { findingCategoryMeta, vulnClassLabel } from "@/lib/finding-taxonomy-meta";
import { formatShortDateTime } from "@/lib/format";
import { statusMeta } from "@/lib/status";
import type { Finding } from "@/lib/types";
import { cn } from "@/lib/utils";

import { type InboxSelection, inboxDestination, inboxIndex, reviewStep } from "../_state/findings-inbox";
import {
  FindingActions,
  FindingEditor,
  FindingReportControl,
  FindingStatusControl,
  type FindingsTableProps,
  findingRowKey,
  pageSelection,
  VerificationBadge,
} from "./findings-table";

type InboxProps = Omit<FindingsTableProps, "reports" | "selectAllLabel"> & {
  page: number;
  pageSize: number;
  total: number;
  onPageChange: (page: number) => void;
  onPageSizeChange: (size: number) => void;
  fallback: React.ReactNode;
};

function trimmedEvidence(evidence?: string | null) {
  return evidence?.trim();
}

function titleOf(finding: Finding) {
  return finding.name?.trim() ? finding.name : vulnClassLabel(finding.vulnclass);
}

function nextStep(finding: Finding) {
  switch (reviewStep(finding)) {
    case "changed":
      return t("Review the latest evidence before relying on the previous verification.");
    case "conflict":
      return t("Triage and automated verification disagree. Review the evidence and counterevidence.");
    case "closed":
      return t("Check the recorded decision against any new evidence before reopening.");
    case "confirmed":
      return t("Triage is confirmed, but independent verification is still missing. Review the supporting evidence.");
    case "unassessed":
      return t("Review the available evidence and record an initial assessment.");
    case "review":
      return t("Review the evidence and counterevidence before confirming this finding.");
    case "triage":
      return t("Confirm the affected assets and record the remediation decision.");
  }
}

// This preview uses the current list snapshot, including verification and evidence.
// The full report, traffic and history remain behind the existing detail link.
function FindingPreview({ finding: f, controls }: { finding: Finding; controls: InboxProps }) {
  const editing = controls.expandedKey === findingRowKey(f);
  const taskId = f.inherited && f.source_task_id ? f.source_task_id : f.task_id;
  const context = f.inherited && f.task_id ? `&context_task=${encodeURIComponent(f.task_id)}` : "";
  function taskLabel(id: string) {
    if (f.inherited) {
      return t("Source task #{id} · read-only", { id });
    }
    if (f.task_description?.trim()) {
      return f.task_description;
    }
    return t("Task #{id}", { id });
  }

  return (
    <div className="min-w-0 space-y-5 p-4 text-sm [overflow-wrap:anywhere] sm:p-5">
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center gap-2 text-muted-foreground text-xs">
          <StatusBadge domain="severity" value={f.severity} />
          {f.finding_category && <span>{findingCategoryMeta(f.finding_category).label}</span>}
          {f.vulnclass && <span>{vulnClassLabel(f.vulnclass)}</span>}
          <time className="ml-auto tabular-nums" dateTime={f.ts}>
            {formatShortDateTime(f.ts, { year: true, seconds: false })}
          </time>
        </div>
        <h2 className="font-semibold text-lg leading-snug tracking-tight">{titleOf(f)}</h2>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground text-xs">
          <span className="font-mono">#{f.finding_id ?? f.id}</span>
          {taskId ? (
            <Link
              prefetch={false}
              href={`/function/tasks/detail?id=${encodeURIComponent(taskId)}&tab=findings`}
              className="inline-flex min-w-0 items-center gap-1 text-primary hover:underline"
              title={f.task_description}
            >
              <span className="truncate">{taskLabel(taskId)}</span>
              <ArrowUpRightIcon className="size-3 shrink-0" />
            </Link>
          ) : (
            t("Unlinked / task deleted")
          )}
          {f.finding_id && (
            <Link
              prefetch={false}
              href={`/function/findings/detail?id=${encodeURIComponent(f.finding_id)}${context}`}
              className="inline-flex items-center gap-1 text-primary hover:underline"
            >
              {t("View finding details")}
              <ArrowUpRightIcon className="size-3.5" />
            </Link>
          )}
        </div>
        <p className="whitespace-pre-wrap leading-relaxed">{f.summary || t("(no digest)")}</p>
      </div>

      <div className="space-y-2.5 border-y py-3">
        <dl className="flex flex-wrap gap-x-6 gap-y-3">
          <div className="space-y-1">
            <dt className="text-muted-foreground text-xs">{t("Verification")}</dt>
            <dd className="flex min-h-7 items-center">
              <VerificationBadge finding={f} showMissing />
            </dd>
          </div>
          <div className="space-y-1">
            <dt className="text-muted-foreground text-xs">{t("Triage status")}</dt>
            <dd>
              <FindingStatusControl
                finding={f}
                pendingIds={controls.pendingIds}
                onStatusChange={controls.onStatusChange}
              />
            </dd>
          </div>
          <div className="space-y-1">
            <dt className="text-muted-foreground text-xs">{t("Report stage")}</dt>
            <dd>
              <FindingReportControl
                finding={f}
                pendingIds={controls.pendingIds}
                onReportStateChange={controls.onReportStateChange}
              />
            </dd>
          </div>
        </dl>
        {(f.evidence_version != null || f.verification_evidence_version != null) && (
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground text-xs">
            {f.evidence_version != null && (
              <span>
                {t("Evidence version")} · {f.evidence_version}
              </span>
            )}
            {f.verification_evidence_version != null && (
              <span>
                {t("Evidence version at verification")} · {f.verification_evidence_version}
              </span>
            )}
          </div>
        )}
        {f.verification_note?.trim() && (
          <p className="whitespace-pre-wrap text-muted-foreground text-sm">{f.verification_note}</p>
        )}
        {f.finding_id && (
          <FindingActions finding={f} {...controls}>
            {!f.inherited && (
              <Button size="sm" variant="ghost" aria-expanded={editing} onClick={() => controls.onToggleRow(f)}>
                <PencilIcon /> {editing ? t("Cancel") : t("Edit")}
              </Button>
            )}
          </FindingActions>
        )}
        {editing && <FindingEditor finding={f} {...controls} />}
      </div>

      <section className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-1">
          <h3 className="font-medium">{t("Evidence")}</h3>
          <span className="text-muted-foreground text-xs">
            {t("Traffic evidence: {count}", { count: f.traffic_count ?? 0 })}
          </span>
        </div>
        {f.assets?.length || f.param_id ? (
          <div className="flex flex-wrap items-center gap-1.5 font-mono text-xs">
            {f.assets?.map((asset) => (
              <span key={asset.id} className="rounded border px-1.5 py-0.5" title={asset.type}>
                {asset.label}
              </span>
            ))}
            {f.param_id && <span className="text-muted-foreground">{f.param_id}</span>}
          </div>
        ) : null}
        {trimmedEvidence(f.evidence) ? (
          <pre className="max-h-64 overflow-auto whitespace-pre-wrap rounded-md bg-muted/60 p-3 font-mono text-xs leading-relaxed">
            {f.evidence}
          </pre>
        ) : (
          <p className="text-muted-foreground">{t("(no evidence)")}</p>
        )}
        {f.counterevidence?.trim() && (
          <>
            <h4 className="font-medium text-xs">{t("Counterevidence")}</h4>
            <p className="whitespace-pre-wrap">{f.counterevidence}</p>
          </>
        )}
        {f.confidence_rationale?.trim() && (
          <>
            <h4 className="font-medium text-xs">{t("Confidence rationale")}</h4>
            <p className="whitespace-pre-wrap">{f.confidence_rationale}</p>
          </>
        )}
      </section>

      <section className="space-y-1 border-primary/50 border-l-2 pl-3 leading-relaxed">
        <h3 className="font-medium">{t("Next steps")}</h3>
        <p>{nextStep(f)}</p>
        {f.report_stale && (
          <p className="text-amber-700 dark:text-amber-400">
            {t("Traffic evidence has changed; the detailed report is pending an update.")}
          </p>
        )}
      </section>
    </div>
  );
}

export function FindingsInbox(props: InboxProps) {
  const { items, total, page, pageSize, onPageChange, onPageSizeChange, selectedIds } = props;
  const { selectableIds, headerChecked } = pageSelection(items, selectedIds);
  const [selection, setSelection] = React.useState<InboxSelection | null>(null);
  const [previewOpen, setPreviewOpen] = React.useState(false);
  const list = React.useRef<HTMLDivElement>(null);
  const rows = React.useRef<HTMLUListElement>(null);
  const savedScroll = React.useRef(0);
  const preview = React.useRef<HTMLElement>(null);
  const focusAfterLoad = React.useRef<"preview" | "row" | null>(null);
  const keys = React.useMemo(() => items.map(findingRowKey), [items]);
  const index = inboxIndex(keys, selection);
  const current = items[index];
  const currentKey = keys[index];
  const from = (page - 1) * pageSize + 1;
  const hasNext = page * pageSize < total;

  // A page turn temporarily empties the list. Only explicit navigation
  // should take focus once the requested page arrives.
  React.useEffect(() => {
    if (!currentKey) return;
    if (selection?.key !== currentKey || selection.index !== index) setSelection({ key: currentKey, index });
    if (focusAfterLoad.current) {
      const active = list.current?.querySelector<HTMLButtonElement>('[aria-current="true"]');
      if (focusAfterLoad.current === "row" && list.current?.offsetWidth) active?.focus();
      else preview.current?.focus();
      active?.scrollIntoView({ block: "nearest" });
      focusAfterLoad.current = null;
    }
  }, [currentKey, index, selection]);

  const backToList = React.useCallback(() => {
    const wasHidden = !list.current?.offsetWidth;
    setPreviewOpen(false);
    requestAnimationFrame(() => {
      if (wasHidden && rows.current) rows.current.scrollTop = savedScroll.current;
      const active = list.current?.querySelector<HTMLButtonElement>('[aria-current="true"]');
      active?.focus({ preventScroll: true });
      active?.scrollIntoView({ block: "nearest" });
    });
  }, []);

  const moveTo = React.useCallback(
    (next: number, focus: "row" | "preview" | "auto") => {
      if (!keys.length) return;
      if (next < 0 || next >= keys.length) {
        if ((next < 0 && page <= 1) || (next >= keys.length && !hasNext)) return;
        savedScroll.current = 0;
        focusAfterLoad.current = focus === "preview" ? "preview" : "row";
        setSelection({ key: "", index: next < 0 ? pageSize - 1 : 0 });
        onPageChange(page + (next < 0 ? -1 : 1));
        return;
      }
      if (list.current?.offsetWidth && rows.current) savedScroll.current = rows.current.scrollTop;
      setSelection({ key: keys[next], index: next });
      if (focus !== "row") setPreviewOpen(true);
      requestAnimationFrame(() => {
        if (!list.current?.offsetWidth) {
          preview.current?.focus({ preventScroll: true });
          preview.current?.scrollIntoView({ block: "nearest" });
          return;
        }
        if (focus === "preview") preview.current?.focus({ preventScroll: true });
        const row = list.current?.querySelector<HTMLButtonElement>('[aria-current="true"]');
        if (focus === "row") row?.focus({ preventScroll: true });
        row?.scrollIntoView({ block: "nearest" });
      });
    },
    [hasNext, keys, onPageChange, page, pageSize],
  );

  // Limit letter shortcuts to this inbox or an otherwise unfocused page.
  // Keep the browser's own behavior in text fields, menus, dialogs and links.
  React.useEffect(() => {
    if (index < 0) return;
    function navigate(event: KeyboardEvent) {
      if (
        event.defaultPrevented ||
        event.altKey ||
        event.ctrlKey ||
        event.metaKey ||
        event.shiftKey ||
        event.isComposing
      )
        return;
      const target = event.target;
      if (!(target instanceof HTMLElement)) return;
      if (target !== document.body && !list.current?.contains(target) && !preview.current?.contains(target)) return;
      if (document.querySelector('[role="dialog"],[role="alertdialog"],[role="listbox"],[role="menu"]')) return;
      if (target.closest("input,textarea,select,[contenteditable],[role=combobox]")) return;
      const inPreview = preview.current?.contains(target);
      if (event.key === "Escape" && inPreview) {
        event.preventDefault();
        backToList();
        return;
      }
      const row = target.closest<HTMLElement>("[data-inbox-row]");
      if (!row && target.closest("button,a")) return;
      const next = inboxDestination(event.key, index, row ? Number(row.dataset.inboxRow) : undefined);
      if (next === null) return;
      event.preventDefault();
      moveTo(next, inPreview ? "preview" : "row");
    }
    document.addEventListener("keydown", navigate);
    return () => document.removeEventListener("keydown", navigate);
  }, [backToList, index, moveTo]);

  if (!current) return props.fallback;

  return (
    <div className="@container min-h-80 min-w-0 flex-1 overflow-hidden rounded-lg border border-border bg-card text-card-foreground">
      <section
        aria-label={t("All findings")}
        className="grid h-full min-h-0 @2xl:grid-cols-[minmax(18rem,34%)_minmax(0,1fr)] grid-cols-1 grid-rows-[minmax(0,1fr)]"
      >
        <div
          ref={list}
          className={cn(
            "@2xl:flex min-h-0 min-w-0 flex-col border-border/80 @2xl:border-r",
            previewOpen ? "hidden" : "flex",
          )}
        >
          <div className="flex h-9 shrink-0 items-center gap-2.5 border-border/75 border-b bg-muted/25 px-3 text-muted-foreground text-xs">
            <Checkbox
              checked={headerChecked}
              disabled={!selectableIds.length}
              onCheckedChange={(checked) => props.onToggleSelectedPage(selectableIds, checked === true)}
              aria-label={t("Select all on this page")}
            />
            <span className="font-medium text-foreground tabular-nums">
              {t("Filtered results ({total})", { total })}
            </span>
            <span className="ml-auto @2xl:inline-flex hidden gap-1">
              <Kbd title={t("Previous finding")}>K</Kbd>
              <Kbd title={t("Next finding")}>J</Kbd>
            </span>
          </div>
          <ul ref={rows} className="min-h-0 flex-1 divide-y divide-border/60 overflow-y-auto">
            {items.map((item, i) => {
              const firstAsset = item.assets?.[0];
              const findingId = item.finding_id;
              const active = i === index;
              return (
                <li
                  key={keys[i]}
                  className={cn(
                    "cv-row flex min-w-0 items-start gap-1 border-l-2 pl-2.5 transition-colors",
                    active ? "border-l-primary bg-accent/60" : "border-l-transparent hover:bg-muted/40",
                  )}
                >
                  {findingId && !item.inherited ? (
                    <Checkbox
                      className="mt-2.5"
                      checked={selectedIds.has(findingId)}
                      onCheckedChange={(checked) => props.onToggleSelected(findingId, checked === true)}
                      aria-label={t("Select this weakness")}
                    />
                  ) : (
                    <span className="size-4 shrink-0" />
                  )}
                  <button
                    type="button"
                    data-inbox-row={i}
                    aria-current={active}
                    aria-keyshortcuts="j k ArrowUp ArrowDown"
                    className="flex min-w-0 flex-1 flex-col gap-1 px-2 py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
                    onClick={(event) => moveTo(i, event.detail === 0 ? "preview" : "auto")}
                  >
                    <span className="flex w-full flex-wrap items-center gap-1.5">
                      <StatusBadge domain="severity" value={item.severity} />
                      <VerificationBadge finding={item} showMissing />
                      <span className="ml-auto text-[11px] text-muted-foreground">
                        {statusMeta("finding", item.status).label}
                      </span>
                    </span>
                    <span className="line-clamp-2 w-full font-medium text-[13px] leading-snug [overflow-wrap:anywhere]">
                      {titleOf(item)}
                    </span>
                    <span className="flex w-full items-center gap-2 text-[11px] text-muted-foreground">
                      <span
                        className="min-w-0 flex-1 truncate font-mono"
                        title={firstAsset?.label || item.task_description}
                      >
                        {firstAsset?.label || item.task_description || item.summary || `#${item.id}`}
                      </span>
                      <time className="shrink-0 tabular-nums" dateTime={item.ts}>
                        {formatShortDateTime(item.ts, { seconds: false })}
                      </time>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
          <div className="flex shrink-0 flex-wrap items-center gap-1 border-border/75 border-t bg-muted/20 px-2.5 py-1.5 text-muted-foreground text-xs tabular-nums">
            <Select
              value={String(pageSize)}
              onValueChange={(value) => {
                setSelection(null);
                onPageSizeChange(Number(value));
              }}
            >
              <SelectTrigger size="sm" aria-label={t("per page")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {[10, 20, 50, 100].map((size) => (
                  <SelectItem key={size} value={String(size)}>
                    {size}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <span className="ml-1">
              {t("{from}–{to} / {total} total", { from, to: from + items.length - 1, total })}
            </span>
            <Button
              size="icon-sm"
              variant="ghost"
              className="ml-auto"
              disabled={page <= 1}
              onClick={() => moveTo(-1, "row")}
              aria-label={t("Previous page")}
            >
              <ChevronLeftIcon />
            </Button>
            <Button
              size="icon-sm"
              variant="ghost"
              disabled={!hasNext}
              onClick={() => moveTo(items.length, "row")}
              aria-label={t("Next page")}
            >
              <ChevronRightIcon />
            </Button>
          </div>
        </div>
        <section
          ref={preview}
          aria-label={t("View finding details")}
          tabIndex={-1}
          className={cn(
            "@2xl:flex min-h-0 min-w-0 flex-col outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
            previewOpen ? "flex" : "hidden",
          )}
        >
          <div className="flex min-h-11 shrink-0 items-center gap-1.5 border-b px-3">
            <Button className="@2xl:hidden max-w-1/2" variant="ghost" size="sm" onClick={backToList}>
              <ArrowLeftIcon /> <span className="truncate">{t("Back to findings")}</span>
            </Button>
            <span className="min-w-0 flex-1 truncate text-muted-foreground text-xs tabular-nums" aria-live="polite">
              {from + index} / {total}
              <span className="sr-only"> {titleOf(current)}</span>
            </span>
            <Button
              size="icon-sm"
              variant="ghost"
              disabled={index === 0 && page <= 1}
              onClick={() => moveTo(index - 1, "preview")}
              title={t("Previous finding")}
              aria-label={t("Previous finding")}
            >
              <ChevronUpIcon />
            </Button>
            <Button
              size="icon-sm"
              variant="ghost"
              disabled={index === items.length - 1 && !hasNext}
              onClick={() => moveTo(index + 1, "preview")}
              title={t("Next finding")}
              aria-label={t("Next finding")}
            >
              <ChevronDownIcon />
            </Button>
          </div>
          <div key={currentKey} className="min-h-0 flex-1 overflow-y-auto">
            <FindingPreview finding={current} controls={props} />
          </div>
        </section>
      </section>
    </div>
  );
}
