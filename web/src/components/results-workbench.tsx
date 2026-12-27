"use client";

import * as React from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import {
  ArrowUpRightIcon,
  BugIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  DatabaseIcon,
  FileTextIcon,
  KeyRoundIcon,
  ListChecksIcon,
  Loader2Icon,
  LogInIcon,
  type LucideIcon,
  RefreshCwIcon,
  SearchIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { lootProviderMeta } from "@/lib/loot-providers";
import { statusMeta, type Tone, toneClasses } from "@/lib/status";
import type { ResultDisposition, ResultEvidenceState, ResultRow, ResultsResponse, Task } from "@/lib/types";
import { cn } from "@/lib/utils";

const KIND_META: Record<string, { label: () => string; Icon: LucideIcon }> = {
  credential: { label: () => t("Credential"), Icon: KeyRoundIcon },
  access: { label: () => t("Access"), Icon: LogInIcon },
  data: { label: () => t("Data"), Icon: DatabaseIcon },
  vulnerability: { label: () => t("Vulnerability"), Icon: BugIcon },
};

const DEFAULT_KIND: { label: () => string; Icon: LucideIcon } = {
  label: () => t("Other"),
  Icon: ListChecksIcon,
};

const EVIDENCE_META: Record<ResultEvidenceState, { label: () => string; tone: Tone }> = {
  unverified: { label: () => t("Unverified"), tone: "amber" },
  verified: { label: () => t("Verified"), tone: "green" },
  disproven: { label: () => t("Disproven"), tone: "red" },
};

const DISPOSITION_META: Record<ResultDisposition, { label: () => string; tone: Tone }> = {
  open: { label: () => t("Pending"), tone: "amber" },
  confirmed: { label: () => t("Confirmed"), tone: "blue" },
  reported: { label: () => t("Submitted"), tone: "green" },
  accepted: { label: () => t("Accepted"), tone: "green" },
  rejected: { label: () => t("Rejected"), tone: "red" },
  fixed: { label: () => t("Fixed"), tone: "green" },
  ignored: { label: () => t("Ignored"), tone: "slate" },
  duplicate: { label: () => t("Duplicate"), tone: "slate" },
  sealed: { label: () => t("Sealed"), tone: "slate" },
};

const ACTIONS: { disposition: ResultDisposition; label: () => string }[] = [
  { disposition: "confirmed", label: () => t("Confirm") },
  { disposition: "reported", label: () => t("Mark reported") },
  { disposition: "ignored", label: () => t("Ignore") },
  { disposition: "duplicate", label: () => t("Mark duplicate") },
  { disposition: "fixed", label: () => t("Mark fixed") },
  { disposition: "accepted", label: () => t("Accept") },
  { disposition: "rejected", label: () => t("Reject") },
  { disposition: "sealed", label: () => t("Sealed") },
];

const STATE_FILTERS: { value: "open" | "confirmed" | "reported" | "closed"; label: () => string }[] = [
  { value: "open", label: () => t("Pending") },
  { value: "confirmed", label: () => t("Confirmed") },
  { value: "reported", label: () => t("Submitted") },
  { value: "closed", label: () => t("Closed") },
];

const VALID_KINDS = new Set(["credential", "access", "data", "vulnerability"]);
const VALID_STATES = new Set(["open", "confirmed", "reported", "closed"]);

export function ResultsWorkbench() {
  const searchParams = useSearchParams();
  const rawKind = searchParams.get("kind") ?? "";
  const rawState = searchParams.get("state") ?? "";
  const rawTask = searchParams.get("task_id") ?? "";
  const rawQuery = searchParams.get("q") ?? "";
  const initKind = VALID_KINDS.has(rawKind) ? rawKind : "all";
  const initState = VALID_STATES.has(rawState) ? rawState : "all";
  const initTask = /^\d+$/.test(rawTask) ? rawTask : "all";

  const [data, setData] = React.useState<ResultsResponse | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [kindFilter, setKindFilter] = React.useState(initKind);
  const [stateFilter, setStateFilter] = React.useState(initState);
  const [taskFilter, setTaskFilter] = React.useState(initTask);
  const [searchInput, setSearchInput] = React.useState(rawQuery);
  const [debouncedQuery, setDebouncedQuery] = React.useState(rawQuery.trim());
  const [includeClosed, setIncludeClosed] = React.useState(false);
  const [expandedIds, setExpandedIds] = React.useState<Set<number>>(() => new Set());
  const [pendingId, setPendingId] = React.useState<number | null>(null);
  const [noteDrafts, setNoteDrafts] = React.useState<Record<number, string>>({});
  const [tagDrafts, setTagDrafts] = React.useState<Record<number, string>>({});

  React.useEffect(() => {
    const id = setTimeout(() => setDebouncedQuery(searchInput.trim()), 250);
    return () => clearTimeout(id);
  }, [searchInput]);

  React.useEffect(() => {
    api
      .tasks()
      .then((r) => setTasks(r.tasks ?? []))
      .catch(() => setTasks([]));
  }, []);

  const includeClosedEffective = includeClosed || stateFilter === "closed";

  const load = React.useCallback(
    (silent = false) => {
      if (!silent) setLoading(true);
      api
        .results({
          kind: kindFilter !== "all" ? kindFilter : undefined,
          state: stateFilter !== "all" ? stateFilter : undefined,
          q: debouncedQuery || undefined,
          task_id: taskFilter !== "all" && Number.isFinite(Number(taskFilter)) ? Number(taskFilter) : undefined,
          include_closed: includeClosedEffective,
        })
        .then((res) => setData(res))
        .catch((e) => toast.error((e as Error).message))
        .finally(() => {
          if (!silent) setLoading(false);
        });
    },
    [kindFilter, stateFilter, debouncedQuery, taskFilter, includeClosedEffective],
  );

  React.useEffect(() => {
    load(false);
  }, [load]);

  async function patchResult(id: number, body: { disposition?: ResultDisposition; note?: string; tags?: string[] }) {
    setPendingId(id);
    try {
      await api.markResult(id, body);
      if ("note" in body) {
        setNoteDrafts((prev) => {
          const next = { ...prev };
          delete next[id];
          return next;
        });
      }
      if ("tags" in body) {
        setTagDrafts((prev) => {
          const next = { ...prev };
          delete next[id];
          return next;
        });
      }
      load(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setPendingId(null);
    }
  }

  function toggleExpanded(id: number) {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  function addTag(row: ResultRow) {
    const raw = (tagDrafts[row.id] ?? "").trim();
    if (!raw) return;
    const additions = raw
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (additions.length === 0) return;
    const next = Array.from(new Set([...row.tags, ...additions]));
    void patchResult(row.id, { tags: next });
  }

  function removeTag(row: ResultRow, tag: string) {
    void patchResult(row.id, { tags: row.tags.filter((x) => x !== tag) });
  }

  const summary = data?.summary;
  const taskOptions = React.useMemo(() => tasks.filter((tk) => /^\d+$/.test(String(tk.id ?? "").trim())), [tasks]);

  function renderList() {
    if (loading && !data) {
      return (
        <Card className="p-8 text-center text-muted-foreground text-sm">
          <Loader2Icon className="mx-auto mb-2 size-5 animate-spin" />
          {t("Loading results...")}
        </Card>
      );
    }
    const results = data?.results ?? [];
    if (results.length === 0) {
      return <Card className="p-8 text-center text-muted-foreground text-sm">{t("No results")}</Card>;
    }
    return (
      <Card className="overflow-hidden p-0">
        <ul className="divide-y">
          {results.map((row) => {
            const km = KIND_META[row.kind] ?? DEFAULT_KIND;
            const KindIcon = km.Icon;
            const em = EVIDENCE_META[row.evidence_state] ?? {
              label: () => row.evidence_state,
              tone: "slate" as Tone,
            };
            const dm = DISPOSITION_META[row.disposition] ?? {
              label: () => row.disposition,
              tone: "slate" as Tone,
            };
            const expanded = expandedIds.has(row.id);
            const busy = pendingId === row.id;
            const sev = row.severity ? statusMeta("severity", row.severity) : null;
            const noteValue = noteDrafts[row.id] ?? row.note;
            const tagDraft = tagDrafts[row.id] ?? "";
            return (
              <li key={row.id}>
                <button
                  type="button"
                  onClick={() => toggleExpanded(row.id)}
                  aria-expanded={expanded}
                  className="flex w-full items-center gap-2 px-3 py-2 text-left transition-colors hover:bg-muted/40"
                >
                  {expanded ? (
                    <ChevronDownIcon className="size-3.5 shrink-0 text-muted-foreground" />
                  ) : (
                    <ChevronRightIcon className="size-3.5 shrink-0 text-muted-foreground" />
                  )}
                  <KindIcon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate font-medium text-sm [overflow-wrap:anywhere]">
                      {row.title || `#${row.finding_id}`}
                    </span>
                    {row.target && (
                      <span className="truncate font-mono text-[11px] text-muted-foreground">{row.target}</span>
                    )}
                  </span>
                  {busy && <Loader2Icon className="size-3.5 shrink-0 animate-spin text-muted-foreground" />}
                  <Badge variant="outline" className={cn("shrink-0 text-[10px]", toneClasses[em.tone])}>
                    {em.label()}
                  </Badge>
                  <Badge variant="outline" className={cn("shrink-0 text-[10px]", toneClasses[dm.tone])}>
                    {dm.label()}
                  </Badge>
                </button>
                {expanded && (
                  <div className="space-y-3 border-t bg-muted/20 px-4 py-3 text-xs">
                    {(sev || row.provider) && (
                      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted-foreground">
                        {sev && (
                          <span className="inline-flex items-center gap-1.5">
                            <span>{t("Severity")}:</span>
                            <Badge variant="outline" className={cn("text-[10px]", toneClasses[sev.tone])}>
                              {sev.label}
                            </Badge>
                          </span>
                        )}
                        {row.provider && (
                          <span className="inline-flex items-center gap-1.5">
                            <span>{t("Provider")}:</span>
                            <span className="font-mono text-[11px] text-foreground">
                              {lootProviderMeta(row.provider).label}
                            </span>
                          </span>
                        )}
                      </div>
                    )}

                    <div className="space-y-1.5">
                      {(row.tags ?? []).length > 0 && (
                        <div className="flex flex-wrap items-center gap-1">
                          {row.tags.map((tag) => (
                            <Badge key={tag} variant="secondary" className="gap-1 pr-1 text-[10px]">
                              {tag}
                              <button
                                type="button"
                                disabled={busy}
                                onClick={() => removeTag(row, tag)}
                                aria-label={`${t("Remove tag")}: ${tag}`}
                                className="rounded-sm opacity-70 hover:opacity-100"
                              >
                                <XIcon className="size-2.5" />
                              </button>
                            </Badge>
                          ))}
                        </div>
                      )}
                      <div className="flex items-center gap-1.5">
                        <Input
                          value={tagDraft}
                          onChange={(e) => setTagDrafts((prev) => ({ ...prev, [row.id]: e.target.value }))}
                          onKeyDown={(e) => {
                            if (e.key === "Enter") {
                              e.preventDefault();
                              addTag(row);
                            }
                          }}
                          placeholder={t("Add tag")}
                          aria-label={t("Tags")}
                          className="h-7 max-w-56 text-xs"
                          disabled={busy}
                        />
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busy || !tagDraft.trim()}
                          onClick={() => addTag(row)}
                        >
                          {t("Add")}
                        </Button>
                      </div>
                    </div>

                    <div className="space-y-1.5">
                      <div className="font-medium text-[10px] text-muted-foreground uppercase tracking-wide">
                        {t("Note")}
                      </div>
                      <Textarea
                        value={noteValue}
                        onChange={(e) => setNoteDrafts((prev) => ({ ...prev, [row.id]: e.target.value }))}
                        placeholder={t("Add a note...")}
                        className="min-h-16 text-xs"
                        disabled={busy}
                      />
                      <Button
                        type="button"
                        size="sm"
                        variant="secondary"
                        disabled={busy || noteValue === row.note}
                        onClick={() => patchResult(row.id, { note: noteValue })}
                      >
                        {t("Save note")}
                      </Button>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5">
                      {ACTIONS.map((action) => (
                        <Button
                          key={action.disposition}
                          type="button"
                          size="sm"
                          variant={row.disposition === action.disposition ? "default" : "outline"}
                          disabled={busy}
                          onClick={() => patchResult(row.id, { disposition: action.disposition })}
                        >
                          {action.label()}
                        </Button>
                      ))}
                      {row.has_report && (
                        <Link
                          href={`/function/findings/detail?id=${row.finding_id}`}
                          className="ml-1 inline-flex items-center gap-0.5 px-1.5 py-1 font-medium text-primary text-xs hover:underline"
                        >
                          {t("View report")}
                          <ArrowUpRightIcon className="size-3" />
                        </Link>
                      )}
                    </div>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      </Card>
    );
  }

  return (
    <div className="space-y-4 pb-8">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="flex items-center gap-2 font-semibold text-xl">
          <FileTextIcon className="size-5 text-emerald-500" />
          {t("Results")}
        </h1>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={() => load(false)}
          disabled={loading}
          title={t("Refresh")}
          aria-label={t("Refresh")}
        >
          <RefreshCwIcon className={cn("size-3.5", loading && "animate-spin")} />
        </Button>
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        {STATE_FILTERS.map((filter) => {
          const active = stateFilter === filter.value;
          const count = summary ? summary[filter.value] : 0;
          return (
            <button
              key={filter.value}
              type="button"
              aria-pressed={active}
              onClick={() => setStateFilter((prev) => (prev === filter.value ? "all" : filter.value))}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 font-medium text-xs transition-colors",
                active
                  ? "border-primary bg-primary text-primary-foreground"
                  : "border-border bg-card text-muted-foreground hover:bg-muted/60",
              )}
            >
              {filter.label()}
              <span className="font-mono text-[11px] tabular-nums opacity-80">{count}</span>
            </button>
          );
        })}
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative w-56">
          <SearchIcon className="pointer-events-none absolute top-2.5 left-2.5 size-3.5 text-muted-foreground" />
          <Input
            type="search"
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            placeholder={t("Search results...")}
            className="h-8 pl-8 text-xs"
          />
        </div>

        <Select value={kindFilter} onValueChange={setKindFilter}>
          <SelectTrigger className="h-8 w-36 text-xs">
            <SelectValue placeholder={t("All types")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t("All types")}</SelectItem>
            <SelectItem value="credential">{t("Credential")}</SelectItem>
            <SelectItem value="access">{t("Access")}</SelectItem>
            <SelectItem value="data">{t("Data")}</SelectItem>
            <SelectItem value="vulnerability">{t("Vulnerability")}</SelectItem>
          </SelectContent>
        </Select>

        <Select value={taskFilter} onValueChange={setTaskFilter}>
          <SelectTrigger className="h-8 w-44 text-xs">
            <SelectValue placeholder={t("All tasks")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t("All tasks")}</SelectItem>
            {taskOptions.map((tk) => (
              <SelectItem key={tk.id} value={String(tk.id)}>
                #{tk.id} {tk.name || tk.description}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <label htmlFor="results-show-closed" className="inline-flex h-8 cursor-pointer items-center gap-1.5 text-xs">
          <Checkbox
            id="results-show-closed"
            checked={includeClosedEffective}
            disabled={stateFilter === "closed"}
            onCheckedChange={(checked) => setIncludeClosed(checked === true)}
          />
          {t("Show closed")}
        </label>
      </div>

      {renderList()}
    </div>
  );
}
