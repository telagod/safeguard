"use client";

import * as React from "react";

import {
  CheckIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CopyIcon,
  Loader2Icon,
  RadioIcon,
  SearchIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ScrollToEndArea } from "@/components/scroll-to-bottom-button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useRecordHistory } from "@/hooks/use-record-history";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime, formatTokens } from "@/lib/format";
import type { LLMRecordItem } from "@/lib/types";
import { cn, copyText } from "@/lib/utils";

import { formatRecordRequest, parseRecordResponse, RecordTraceNote } from "./_components/record-trace";
import { initialLLMRecordsPageState, llmRecordsPageReducer } from "./_state/llm-records-page.reducer";

function fmtLatency(ms: number) {
  if (ms < 1000) return `${ms}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

// Small button that copies the text in the current pane. Shows a brief checkmark after copying. Disabled when text is empty/only placeholders.
function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = React.useState(false);
  const timer = React.useRef<ReturnType<typeof setTimeout> | null>(null);
  React.useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current);
    },
    [],
  );

  const disabled = !text;
  const copy = async () => {
    if (disabled) return;
    if (!(await copyText(text))) {
      setCopied(false);
      toast.error(t("Copy failed. Select the text and copy it manually."));
      return;
    }
    setCopied(true);
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(false), 1500);
  };

  return (
    <Button
      variant="ghost"
      size="icon"
      className="size-7 shrink-0 sm:size-5"
      aria-label={copied ? t("Copied") : t("Copy content")}
      disabled={disabled}
      title={copied ? t("Copied") : t("Copy content")}
      onClick={copy}
    >
      {copied ? <CheckIcon className="size-3 text-emerald-600" /> : <CopyIcon className="size-3" />}
    </Button>
  );
}

const PAGE_SIZES = [25, 50, 100];

export default function LLMRecordsPage() {
  const [state, dispatch] = React.useReducer(llmRecordsPageReducer, initialLLMRecordsPageState);
  const { filters, tasks } = state;
  const { session, model, task: pickedTask } = filters;
  const { page, size } = state.pagination;
  const { items: records, total, loading } = state.list;
  const { reloadTick } = state;

  // Recording on/off toggle (settings.llm_record; default off). When off the
  // backend records nothing.
  // recKnown flips once the settings call resolves, so the empty state does not
  // claim "recording is off" while the answer is still in flight.
  const { enabled: recEnabled, known: recKnown, busy: recBusy } = state.recording;

  // The URL also drives the inspector on back and forward navigation.
  const [urlSelected, setUrlSelected] = useRecordHistory<LLMRecordItem>("record", records);
  React.useEffect(() => {
    dispatch({ type: "recordSelected", record: urlSelected });
  }, [urlSelected]);
  const selected = urlSelected;
  const inspector = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    const panel = inspector.current;
    if (!panel || selected?.id == null) return;
    // The list shrinks as the inspector opens. Follow its actual height
    // through layout changes without a timer or a fixed navigation offset.
    const observer = new ResizeObserver(() => panel.scrollIntoView({ block: "nearest" }));
    observer.observe(panel);
    return () => observer.disconnect();
  }, [selected?.id]);
  const selectRecord = React.useCallback(
    (record: LLMRecordItem | null) => {
      setUrlSelected(record);
      dispatch({ type: "recordSelected", record });
    },
    [setUrlSelected],
  );
  // Avoid showing the previous call's payload or diagnostics while the selection changes.
  const { data, loading: detailLoading, rawView } = state.detail;
  const detail = data?.id === selected?.id ? data : null;
  const hasRaw = !!(detail?.raw_request || detail?.raw_response);
  // The toggle keeps the user's choice, but switching to an old record without raw data falls back to the parsed view instead of showing blank.
  const showRaw = rawView && hasRaw;
  const requestBody = showRaw ? detail?.raw_request : detail?.request_body;
  const reqText = React.useMemo(() => formatRecordRequest(requestBody, showRaw), [requestBody, showRaw]);
  const response = React.useMemo(() => parseRecordResponse(detail?.response_body), [detail?.response_body]);
  const hasTraceNote = !!(response.truncated || response.repaired || response.unconfirmed);
  const rawViewHint = hasTraceNote
    ? t("View recorded HTTP data")
    : t("View the raw HTTP actually exchanged with the provider");
  // Raw responses can contain SSE frames. Keep their exact recorded text for both display and copy.
  const respText = showRaw ? detail?.raw_response : response.text;

  // Per-task delete (task picker + confirm dialog)
  const deleteOpen = state.deleteDialogOpen;
  const deleting = state.requests.deleteTask.pending;

  // Load recording toggle state on mount.
  React.useEffect(() => {
    let alive = true;
    api
      .settings()
      .then((s) => {
        if (!alive) return;
        dispatch({ type: "recordingLoaded", enabled: !!s.llm_record });
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);

  const toggleRecording = async (on: boolean) => {
    dispatch({ type: "recordingToggleStarted", on }); // optimistic
    try {
      const s = await api.setSettings({ llm_record: on });
      dispatch({ type: "recordingSaved", enabled: !!s.llm_record });
    } catch {
      dispatch({ type: "recordingSaveFailed", on }); // revert on failure
    } finally {
      dispatch({ type: "recordingToggleFinished" });
    }
  };

  // Debounce session filter.
  // biome-ignore lint/correctness/useExhaustiveDependencies: the reducer reads the latest session; re-arm on every keystroke.
  React.useEffect(() => {
    const t = setTimeout(() => dispatch({ type: "sessionDebounced" }), 300);
    return () => clearTimeout(t);
  }, [session]);

  // Load list. Filter changes reset the page inside the reducer, so this runs once per change.
  // biome-ignore lint/correctness/useExhaustiveDependencies: reloadTick intentionally retriggers the fetch.
  React.useEffect(() => {
    let alive = true;
    dispatch({ type: "list/loadStarted" });
    api
      .llmRecords({
        model: model || undefined,
        session: filters.debouncedSession || undefined,
        task: pickedTask || undefined,
        page,
        size,
      })
      .then((r) => {
        if (!alive) return;
        dispatch({ type: "list/loaded", items: r.records ?? [], total: r.total ?? 0 });
      })
      .catch(() => undefined)
      .finally(() => alive && dispatch({ type: "list/loadFinished" }));
    api
      .llmTasks()
      .then((r) => {
        if (alive) dispatch({ type: "tasksLoaded", tasks: r.tasks ?? [] });
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [page, size, filters.debouncedSession, model, pickedTask, reloadTick]);

  // Delete every LLM record for the picked task, then refetch.
  const confirmDelete = () => {
    dispatch({ type: "request/started", key: "deleteTask" });
    api
      .llmRecordsDeleteTask(pickedTask)
      .then(() => {
        setUrlSelected(null);
        dispatch({ type: "taskRecordsDeleted" });
      })
      .catch(() => undefined)
      .finally(() => dispatch({ type: "request/finished", key: "deleteTask" }));
  };

  // Lazy-load full request/response when a row is selected.
  React.useEffect(() => {
    if (!selected) {
      dispatch({ type: "detailCleared" });
      return;
    }
    let alive = true;
    dispatch({ type: "detailLoadStarted" });
    api
      .llmRecordDetail(selected.id)
      .then((d) => {
        if (alive) dispatch({ type: "detailLoaded", detail: d });
      })
      .catch(() => undefined)
      .finally(() => {
        if (alive) dispatch({ type: "detailLoadFinished" });
      });
    return () => {
      alive = false;
    };
  }, [selected]);

  const totalPages = Math.max(1, Math.ceil(total / size));
  const rangeStart = total === 0 ? 0 : page * size + 1;
  const rangeEnd = page * size + records.length;
  const emptyMessage =
    !recKnown || recEnabled
      ? t("No LLM call records yet")
      : t("LLM call recording is off. Turn on the Recording toggle above to start capturing calls.");

  return (
    <div data-viewport-lock="true" className="flex min-h-0 flex-1 flex-col gap-2.5 overflow-y-auto p-px">
      {/* Header + Toolbar */}
      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
        <div className="mr-1 flex shrink-0 items-center gap-1.5">
          <RadioIcon className="size-4 text-muted-foreground" />
          <h1 className="font-semibold text-[15px] tracking-tight">{t("LLM recording")}</h1>
          <Badge variant="secondary" className="h-4.5 px-1.5 text-[10.5px] tabular-nums">
            {total}
          </Badge>
        </div>
        <div className="relative min-w-40 max-w-xs flex-1">
          <SearchIcon className="absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
          <Input
            aria-label={t("Search Session ID...")}
            placeholder={t("Search Session ID...")}
            value={session}
            onChange={(e) => dispatch({ type: "sessionChanged", session: e.target.value })}
            className="h-7 pl-8 text-xs"
          />
        </div>
        <Input
          aria-label={t("Model")}
          placeholder={t("Model")}
          className="h-7 w-[36%] font-mono text-xs sm:w-40"
          value={model}
          onChange={(e) => dispatch({ type: "modelFilterChanged", model: e.target.value })}
        />
        <Select value={pickedTask} onValueChange={(task) => dispatch({ type: "taskFilterChanged", task })}>
          <SelectTrigger size="sm" className="h-7 w-44 text-xs">
            <SelectValue placeholder={t("Select a task…")} />
          </SelectTrigger>
          <SelectContent>
            {tasks.length === 0 ? (
              <SelectItem value="__none__" disabled>
                {t("No task records yet")}
              </SelectItem>
            ) : (
              tasks.map((t) => (
                <SelectItem key={t.task_id} value={t.task_id}>
                  <span className="font-mono">#{t.task_id}</span>
                  <span className="ml-2 text-muted-foreground"> ({t.count})</span>
                </SelectItem>
              ))
            )}
          </SelectContent>
        </Select>
        <Button
          variant={pickedTask ? "destructive" : "outline"}
          size="sm"
          className="h-7 text-xs"
          disabled={!pickedTask || deleting}
          title={pickedTask ? undefined : t("Select a task above first")}
          onClick={() => dispatch({ type: "deleteDialogOpenChanged", open: true })}
        >
          <Trash2Icon className="size-3.5" />
          {t("Delete task conversations")}
        </Button>
        <Select
          value={String(size)}
          onValueChange={(v) => dispatch({ type: "pagination/sizeChanged", size: Number(v) })}
        >
          <SelectTrigger size="sm" className="h-7 w-24 text-xs">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {PAGE_SIZES.map((n) => (
              <SelectItem key={n} value={String(n)}>
                {t("{count} / page", { count: n })}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        {/* Recording on/off — off means no LLM calls are recorded */}
        <div className="flex items-center gap-2 rounded-md border px-2.5 py-1">
          <Switch
            id="llm-rec-toggle"
            size="sm"
            checked={recEnabled}
            onCheckedChange={toggleRecording}
            disabled={recBusy}
          />
          <label
            htmlFor="llm-rec-toggle"
            className={cn(
              "cursor-pointer select-none font-medium text-xs",
              recEnabled ? "text-foreground" : "text-muted-foreground",
            )}
          >
            {recEnabled ? t("Recording") : t("Off")}
          </label>
        </div>

        <div className="ml-auto flex items-center gap-1.5 text-[11px] text-muted-foreground">
          <span className="tabular-nums">
            {rangeStart}–{rangeEnd} / {total}
          </span>
          <Button
            variant="outline"
            size="icon-sm"
            className="size-7"
            aria-label={t("Previous page")}
            disabled={page <= 0}
            onClick={() => dispatch({ type: "pagination/pageChanged", page: page - 1 })}
          >
            <ChevronLeftIcon className="size-3.5" />
          </Button>
          <span className="tabular-nums">
            {page + 1} / {totalPages}
          </span>
          <Button
            variant="outline"
            size="icon-sm"
            className="size-7"
            aria-label={t("Next page")}
            disabled={page + 1 >= totalPages}
            onClick={() => dispatch({ type: "pagination/pageChanged", page: Math.min(totalPages - 1, page + 1) })}
          >
            <ChevronRightIcon className="size-3.5" />
          </Button>
        </div>
      </div>

      {/* Keep the inspector above the mobile navigation as filters wrap. */}
      <div className={cn("flex min-h-80 flex-1 flex-col gap-3", selected && "max-sm:min-h-[32rem]")}>
        <Card
          className={cn(
            "flex min-h-0 flex-1 flex-col overflow-hidden py-0",
            selected && "max-sm:h-32 max-sm:flex-none",
          )}
        >
          <div className="min-h-0 flex-1 overflow-auto">
            <Table>
              <TableHeader className="sticky top-0 z-10 bg-[var(--surface-header)] backdrop-blur-md">
                <TableRow>
                  <TableHead className="w-[130px]">{t("Time")}</TableHead>
                  <TableHead className="w-[60px]">{t("Task")}</TableHead>
                  <TableHead className="w-[90px]">{t("Worker")}</TableHead>
                  <TableHead className="w-[100px]">{t("Profile")}</TableHead>
                  <TableHead className="w-[140px]">{t("Model")}</TableHead>
                  <TableHead className="w-[70px]">{t("Latency")}</TableHead>
                  <TableHead className="w-[90px]">{t("Tokens")}</TableHead>
                  <TableHead className="w-[60px]">{t("Status")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {records.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={8} className="py-12 text-center text-muted-foreground text-sm">
                      {loading ? (
                        <Loader2Icon aria-label={t("Loading…")} className="mx-auto size-5 animate-spin" />
                      ) : (
                        emptyMessage
                      )}
                    </TableCell>
                  </TableRow>
                ) : (
                  records.map((rec) => (
                    <TableRow
                      key={rec.id}
                      className={cn("cv-row-sm cursor-pointer", selected?.id === rec.id && "bg-accent hover:bg-accent")}
                      onClick={() => selectRecord(rec)}
                    >
                      <TableCell className="text-muted-foreground text-xs tabular-nums">
                        <button
                          type="button"
                          aria-expanded={selected?.id === rec.id}
                          className="cursor-pointer rounded-sm text-left focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          {formatShortDateTime(rec.ts)}
                        </button>
                      </TableCell>
                      <TableCell className="font-mono text-muted-foreground text-xs">
                        {rec.task_id ? `#${rec.task_id}` : "-"}
                      </TableCell>
                      <TableCell>
                        <Badge variant="outline" className="font-mono text-xs">
                          {rec.worker || "-"}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <span className="text-xs">{rec.profile_name || "-"}</span>
                      </TableCell>
                      <TableCell>
                        <span className="font-mono text-xs">{rec.model || "-"}</span>
                      </TableCell>
                      <TableCell>
                        <span className={cn("text-xs", rec.latency_ms > 30000 && "text-amber-500")}>
                          {fmtLatency(rec.latency_ms)}
                        </span>
                      </TableCell>
                      <TableCell>
                        <span className="text-xs">
                          {formatTokens(rec.input_tokens)} / {formatTokens(rec.output_tokens)}
                        </span>
                      </TableCell>
                      <TableCell>
                        {rec.status === "ok" ? (
                          <Badge variant="secondary" className="text-emerald-600 text-xs">
                            {t("OK")}
                          </Badge>
                        ) : (
                          <Badge variant="destructive" className="text-xs">
                            {t("Error")}
                          </Badge>
                        )}
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </div>
        </Card>

        {/* Inline detail panel */}
        {selected && (
          <Card
            ref={inspector}
            className={cn(
              "flex min-h-0 min-w-0 flex-col gap-0 overflow-hidden py-0 max-sm:flex-1 sm:h-[45%]",
              hasTraceNote && "sm:min-h-52",
            )}
          >
            {/* Detail header */}
            <div className="flex min-w-0 shrink-0 items-center gap-2 border-b px-3 py-2">
              <div className="flex min-w-0 flex-1 items-center gap-2 overflow-x-auto whitespace-nowrap">
                <span className="truncate font-mono text-xs lg:hidden" title={selected.model}>
                  #{selected.id} · {selected.model || "-"}
                </span>
                <div className="hidden items-center gap-2 lg:flex">
                  <Badge variant="outline" className="font-mono text-xs">
                    #{selected.id}
                  </Badge>
                  <Badge variant="outline" className="font-mono text-xs">
                    {selected.profile_name || "-"}
                  </Badge>
                  <Badge variant="outline" className="font-mono text-xs">
                    {selected.model || "-"}
                  </Badge>
                  {selected.task_id && (
                    <Badge variant="outline" className="font-mono text-xs">
                      {t("Task #{id}", { id: selected.task_id })}
                    </Badge>
                  )}
                  <span className="text-muted-foreground text-xs">{formatShortDateTime(selected.ts)}</span>
                  <span className={cn("text-xs", selected.latency_ms > 30000 && "text-amber-500")}>
                    {fmtLatency(selected.latency_ms)}
                  </span>
                </div>
              </div>
              {hasTraceNote && (
                <span className="sr-only shrink-0 text-muted-foreground text-xs sm:not-sr-only">
                  {t("Call status")}
                </span>
              )}
              {selected.status === "ok" ? (
                <Badge variant="secondary" className="text-emerald-600 text-xs">
                  {t("OK")}
                </Badge>
              ) : (
                <Badge variant="destructive" className="text-xs">
                  {t("Error")}
                </Badge>
              )}
              {/* Raw view toggle. Old records have no raw data; disable it rather than silently
                  falling back, to avoid looking like "raw matches parsed". */}
              <Button
                variant={showRaw ? "secondary" : "ghost"}
                size="sm"
                className="h-7 shrink-0 text-xs"
                aria-pressed={showRaw}
                disabled={!hasRaw}
                title={hasRaw ? rawViewHint : t("This record was captured before the feature launched; no raw data")}
                onClick={() => dispatch({ type: "rawViewToggled" })}
              >
                {t("Raw")}
              </Button>
              <Button
                variant="ghost"
                size="icon"
                className="size-7 shrink-0"
                aria-label={t("Close")}
                onClick={() => selectRecord(null)}
              >
                <XIcon />
              </Button>
            </div>
            <RecordTraceNote
              truncated={response.truncated}
              repaired={response.repaired}
              unconfirmed={response.unconfirmed}
            />
            {/* Request / Response split */}
            <div className="grid min-h-0 flex-1 grid-rows-2 divide-y sm:grid-cols-2 sm:grid-rows-1 sm:divide-x sm:divide-y-0">
              <div className="flex min-h-0 min-w-0 flex-col">
                <div className="flex items-center gap-2 border-b py-0.5 pr-1.5 pl-3 font-medium text-[11px] text-muted-foreground">
                  <span>{showRaw ? t("Request · raw") : t("Request")}</span>
                  <CopyButton key={`request-${selected.id}-${showRaw}`} text={reqText} />
                </div>
                <ScrollToEndArea contentKey={reqText} className="min-h-0 flex-1">
                  {detailLoading ? (
                    <div className="flex items-center gap-2 p-3 text-muted-foreground text-xs">
                      <Loader2Icon className="size-3.5 animate-spin" />
                      {t("Loading…")}
                    </div>
                  ) : (
                    <pre className="whitespace-pre-wrap break-all p-3 font-mono text-xs">{reqText || t("(empty)")}</pre>
                  )}
                </ScrollToEndArea>
              </div>
              <div className="flex min-h-0 min-w-0 flex-col">
                <div className="flex items-center gap-2 border-b py-0.5 pr-1.5 pl-3 font-medium text-[11px] text-muted-foreground">
                  <span>{showRaw ? t("Response · raw (SSE)") : t("Response")}</span>
                  <CopyButton key={`response-${selected.id}-${showRaw}`} text={respText || ""} />
                </div>
                <ScrollToEndArea contentKey={respText} className="min-h-0 flex-1">
                  {detailLoading ? (
                    <div className="flex items-center gap-2 p-3 text-muted-foreground text-xs">
                      <Loader2Icon className="size-3.5 animate-spin" />
                      {t("Loading…")}
                    </div>
                  ) : (
                    <pre
                      className={cn(
                        "whitespace-pre-wrap break-all p-3 font-mono text-xs",
                        selected.status !== "ok" && "text-red-600 dark:text-red-400",
                      )}
                    >
                      {respText || t("(empty)")}
                    </pre>
                  )}
                </ScrollToEndArea>
              </div>
            </div>
          </Card>
        )}
      </div>

      <AlertDialog open={deleteOpen} onOpenChange={(open) => dispatch({ type: "deleteDialogOpenChanged", open })}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t('Delete all LLM conversations for task "{task}"?', { task: pickedTask })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                "This will permanently delete all LLM call records for this task (including raw requests/responses). This action cannot be undone.",
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault();
                confirmDelete();
              }}
              disabled={deleting}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {deleting ? t("Deleting…") : t("Confirm delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
