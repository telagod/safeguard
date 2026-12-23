"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter } from "next/navigation";

import {
  ArrowUpRightIcon,
  ChevronRightIcon,
  DownloadIcon,
  InboxIcon,
  ListChecksIcon,
  RotateCcwIcon,
  ShieldCheckIcon,
  SparklesIcon,
  TableIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { AiPlanDialog } from "@/components/batch/ai-plan-dialog";
import {
  BatchPreviewDialog,
  OperationsDrawer,
  showOperationToast,
  useOperationWatcher,
} from "@/components/batch/operation-ui";
import { FindingDeepenDialog } from "@/components/finding-deepen-dialog";
import { FindingRetestDialog } from "@/components/finding-retest-dialog";
import { StatusBadge } from "@/components/status-badge";
import { TablePagination } from "@/components/table-pagination";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { FINDING_CATEGORIES } from "@/lib/finding-taxonomy-meta";
import { formatShortDateTime } from "@/lib/format";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { updateQuery } from "@/lib/navigation";
import { OUTPUT_LANGUAGE_OPTIONS, type ReportLanguageSetting } from "@/lib/output-languages";
import { setVisibleInterval } from "@/lib/polling";
import { statusMeta } from "@/lib/status";
import type {
  ActiveFindingRetest,
  Finding,
  FindingGroup,
  FindingReportState,
  FindingStatus,
  Operation,
  OperationRequest,
  Severity,
  VerificationStatus,
} from "@/lib/types";
import { cn } from "@/lib/utils";
import { useActiveCompany } from "@/stores/company/company-store";

import { AssetTree, assetPathOf } from "./_components/asset-tree";
import { FindingsInbox } from "./_components/findings-inbox";
import {
  FINDING_REPORT_STATES,
  FINDING_STATUSES,
  FindingsTable,
  findingRowKey,
  isSameFinding,
  REPORT_STATE_META,
  SEVERITIES,
  UNASSIGNED_TASK,
  VERIFICATION_STATUSES,
} from "./_components/findings-table";
import { FindingsToolbar } from "./_components/findings-toolbar";
import {
  createInitialFindingsPageState,
  type ExportFormat,
  type ExportScope,
  FINDING_VIEWS,
  type FindingEditUpdate,
  type FindingLinks,
  type FindingListPreferences,
  type FindingsFilters,
  type FindingView,
  findingsPageReducer,
  linkedFilterChanges,
} from "./_state/findings-page.reducer";
import { useFindingWrites } from "./_state/use-finding-writes";

const FINDING_LIST_PREFERENCE_KEY = "safeguard_finding_list_preferences";

function findingGroupKey(group: FindingGroup) {
  return group.task_id === null ? UNASSIGNED_TASK : String(group.task_id);
}

function LoadNotice({ failed, stale, retry }: { failed: boolean; stale?: boolean; retry: () => void }) {
  return (
    <div
      role="status"
      className={cn(
        "flex flex-wrap items-center justify-center gap-2 text-muted-foreground text-sm",
        stale ? "py-1" : "min-h-36 flex-1",
      )}
    >
      {failed ? (
        <>
          {stale ? t("Refresh failed. Showing the last successful results.") : t("Failed to load findings.")}
          <Button variant="outline" size="sm" onClick={retry}>
            {t("Retry")}
          </Button>
        </>
      ) : (
        <>
          <Spinner /> {t("Loading…")}
        </>
      )}
    </div>
  );
}

export default function FindingsPage() {
  const company = useActiveCompany();
  // Keep all snapshots, edits, requests and selections within one company.
  // Responses from a previous mount cannot write into this instance, even on A → B → A.
  return <CompanyFindings key={company ?? "all"} company={company} />;
}

function CompanyFindings({ company }: { company?: string }) {
  const [urlView, setUrlView] = useQueryState("view", "inbox", FINDING_VIEWS);
  const [noiseParam, setNoiseParam] = useQueryState("noise", "0");
  const includeNoise = noiseParam === "1";
  const [linkedTask] = useQueryState("task", "");
  const [linkedStatus] = useQueryState("status", "", FINDING_STATUSES);
  const [linkedSort] = useQueryState("sort", "", ["severity", "time"]);
  const preferenceKey = company ? [FINDING_LIST_PREFERENCE_KEY, company].join(":") : FINDING_LIST_PREFERENCE_KEY;
  const mounted = React.useRef(true);
  React.useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const [state, dispatch] = React.useReducer(findingsPageReducer, urlView as FindingView, (initialView) => ({
    ...createInitialFindingsPageState(),
    view: initialView,
    company,
  }));
  if (state.view !== urlView) dispatch({ type: "viewChanged", view: urlView as FindingView });
  const links: FindingLinks = {
    task: linkedTask,
    status: linkedStatus as FindingLinks["status"],
    sort: linkedSort as FindingLinks["sort"],
  };
  const [previousLinks, setPreviousLinks] = React.useState(links);
  const linkChanges = linkedFilterChanges(previousLinks, links);
  if (linkChanges) {
    setPreviousLinks(links);
    dispatch({ type: "filterChanged", patch: linkChanges });
  }
  const view = state.view;
  const listMode = view === "inbox" ? "flat" : view;
  const { filters, flat, asset, grouped, exportDialog, deepen, retest, expandedRow, reports, requests } = state;
  const { severity, status, reportState, verificationStatus, findingCategory, vulnclass, task, sort, search, query } =
    filters;
  const { page: flatPage, size: flatPageSize } = state.pagination;
  const { tree: assetTree, scope: assetScope } = asset;
  const { groups, groupTotal, expanded: expandedGroups, findings: groupFindings } = grouped;
  const { page, size: pageSize } = state.groupPagination;
  const { data: stats, loaded: statsLoaded } = state.stats;
  const { preferencesHydrated } = state;
  const selectedIds = state.selection;
  const bulkBusy = requests.bulkUpdate.pending;
  const { pendingIds, beginWrite } = useFindingWrites();
  const [selectionScope, setSelectionScope] = React.useState<{ matched: number } | null>(null);
  const [previewOpen, setPreviewOpen] = React.useState(false);
  const [previewRequest, setPreviewRequest] = React.useState<OperationRequest | null>(null);
  const [watchOpId, setWatchOpId] = React.useState<number | null>(null);
  const [operationsOpen, setOperationsOpen] = React.useState(false);
  const [aiPlanOpen, setAiPlanOpen] = React.useState(false);
  const bulkDisabled = bulkBusy || [...selectedIds].some((id) => pendingIds.has(id));
  const { key: expanded, edit } = expandedRow;
  const saving = requests.save.pending;
  const exporting = requests.export.pending;
  const deepenFinding = deepen.finding;
  const retestFinding = retest.finding;
  const activeRetests = retest.active;
  const activeRetestsRef = React.useRef(activeRetests);
  activeRetestsRef.current = activeRetests;
  const [retestCompletion, setRetestCompletion] = React.useState(0);
  const retestRefreshVersion = React.useRef(0);
  const filterFingerprint = JSON.stringify([
    severity,
    status,
    reportState,
    verificationStatus,
    findingCategory,
    vulnclass,
    task,
    sort,
    query,
    company,
    includeNoise,
  ]);
  const activeFilterFingerprint = React.useRef(filterFingerprint);
  activeFilterFingerprint.current = filterFingerprint;

  // One lightweight request covers all rows/views, avoiding per-row fetches of full retest history; wait for the previous round to finish before polling again.
  React.useEffect(() => {
    let disposed = false;
    let failed = false;
    let refreshing = false;
    async function refreshRetests() {
      if (refreshing) return;
      refreshing = true;
      const version = retestRefreshVersion.current;
      try {
        const rows = await api.activeFindingRetests();
        if (disposed || version !== retestRefreshVersion.current) return;
        const active = Object.fromEntries(rows.map((item) => [item.finding_id, item]));
        if (Object.values(activeRetestsRef.current).some((item) => active[item.finding_id]?.id !== item.id)) {
          setRetestCompletion((version) => version + 1);
        }
        dispatch({ type: "activeRetestsLoaded", active });
        failed = false;
      } catch (error) {
        if (!disposed && !failed)
          toast.error(t("Failed to load retest status: {error}", { error: (error as Error).message }));
        failed = true;
      } finally {
        refreshing = false;
      }
    }
    void refreshRetests();
    const stopPolling = setVisibleInterval(refreshRetests, 3000);
    return () => {
      disposed = true;
      stopPolling();
    };
  }, []);

  React.useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const taskLink = params.get("task");
    const statusLink = params.get("status") as FindingStatus;
    const hasStatusLink = FINDING_STATUSES.includes(statusLink);
    const sortLink = params.get("sort");
    const hasSortLink = sortLink === "time" || sortLink === "severity";
    const raw = taskLink || hasStatusLink || hasSortLink ? null : getLocalStorageValue(preferenceKey);
    let restoredView: FindingView | undefined;
    const restored: Partial<FindingListPreferences> = taskLink ? { task: taskLink } : {};
    if (hasStatusLink) restored.status = statusLink;
    if (hasSortLink) restored.sort = sortLink;
    if (raw) {
      try {
        const parsed = JSON.parse(raw) as {
          view?: unknown;
          layoutVersion?: unknown;
          severity?: unknown;
          status?: unknown;
          reportState?: unknown;
          verificationStatus?: unknown;
          findingCategory?: unknown;
          vulnclass?: unknown;
          task?: unknown;
          sort?: unknown;
        };
        // Older builds persisted "flat" on every visit, including the default landing page.
        if (
          FINDING_VIEWS.includes(parsed.view as FindingView) &&
          (parsed.view !== "flat" || parsed.layoutVersion === 2)
        ) {
          restoredView = parsed.view as FindingView;
        }
        if (parsed.severity === "all" || SEVERITIES.includes(parsed.severity as Severity)) {
          restored.severity = parsed.severity as "all" | Severity;
        }
        if (parsed.status === "all" || FINDING_STATUSES.includes(parsed.status as FindingStatus)) {
          restored.status = parsed.status as "all" | FindingStatus;
        }
        if (parsed.reportState === "all" || FINDING_REPORT_STATES.includes(parsed.reportState as FindingReportState)) {
          restored.reportState = parsed.reportState as "all" | FindingReportState;
        }
        if (
          parsed.verificationStatus === "all" ||
          VERIFICATION_STATUSES.includes(parsed.verificationStatus as VerificationStatus)
        ) {
          restored.verificationStatus = parsed.verificationStatus as "all" | VerificationStatus;
        }
        if (
          parsed.findingCategory === "all" ||
          (typeof parsed.findingCategory === "string" &&
            FINDING_CATEGORIES.some((cat) => cat.key === parsed.findingCategory))
        ) {
          restored.findingCategory = parsed.findingCategory as string;
        }
        if (typeof parsed.vulnclass === "string" && parsed.vulnclass) restored.vulnclass = parsed.vulnclass;
        if (typeof parsed.task === "string" && parsed.task) restored.task = parsed.task;
        if (parsed.sort === "severity" || parsed.sort === "time") restored.sort = parsed.sort;
      } catch {
        // Ignore malformed or legacy preferences and retain the defaults.
      }
    }
    const hasExplicitView = params.has("view");
    if (!hasExplicitView) {
      const nextView: FindingView = restoredView ?? "inbox";
      updateQuery({ view: nextView }, "replace");
      dispatch({ type: "preferencesRestored", view: nextView, filters: restored });
    } else {
      dispatch({ type: "preferencesRestored", filters: restored });
    }
  }, [preferenceKey]);

  React.useEffect(() => {
    if (!preferencesHydrated || linkedTask || linkedStatus || linkedSort) return;
    setLocalStorageValue(
      preferenceKey,
      JSON.stringify({
        layoutVersion: 2,
        view,
        severity,
        status,
        reportState,
        verificationStatus,
        findingCategory,
        vulnclass,
        task,
        sort,
      }),
    );
  }, [
    linkedSort,
    linkedStatus,
    linkedTask,
    preferenceKey,
    preferencesHydrated,
    reportState,
    severity,
    sort,
    status,
    task,
    verificationStatus,
    findingCategory,
    view,
    vulnclass,
  ]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: the reducer reads the latest search; re-arm on every keystroke.
  React.useEffect(() => {
    const timer = window.setTimeout(() => dispatch({ type: "searchDebounced" }), 300);
    return () => window.clearTimeout(timer);
  }, [search]);

  // setFindings rewrites the same finding in both view caches at once, so switching views never shows stale state.
  const setFindings = React.useCallback((update: (current: Finding[]) => Finding[]) => {
    dispatch({ type: "findingsUpdated", update });
  }, []);

  const toggleSelected = React.useCallback((id: string, checked: boolean) => {
    dispatch({ type: "selectionToggled", ids: [id], checked });
  }, []);

  const toggleSelectedPage = React.useCallback((ids: string[], checked: boolean) => {
    dispatch({ type: "selectionToggled", ids, checked });
  }, []);

  // When opening the export dialog, default the scope to "Selected" if any rows are checked, else "Current filter".

  async function doExport() {
    dispatch({ type: "request/started", key: "export" });
    try {
      await api.exportFindings({
        format: exportDialog.format,
        scope: exportDialog.scope,
        filters: {
          severity,
          status,
          reportState,
          verificationStatus,
          findingCategory,
          vulnclass,
          task,
          query,
          sort,
          assetScope: activeAssetScope ?? undefined,
          company,
        },
        ids: [...selectedIds],
        lang: exportDialog.lang,
      });
      if (!mounted.current) return;
      dispatch({ type: "exportDialogChanged", patch: { open: false } });
      toast.success(t("Export download started"));
    } catch (e) {
      if (!mounted.current) return;
      toast.error(t("Export failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "export" });
    }
  }

  const flatRequest = React.useRef(0);
  const assetTreeRequest = React.useRef(0);
  const groupRequests = React.useRef<Record<string, number>>({});
  const groupsRequest = React.useRef(0);
  const groupsLoading = React.useRef(false);
  const flatStateRef = React.useRef(flat);
  const expandedGroupsRef = React.useRef(expandedGroups);
  const groupFindingsRef = React.useRef(groupFindings);
  const visibleGroupKeysRef = React.useRef<Set<string>>(new Set());
  flatStateRef.current = flat;
  expandedGroupsRef.current = expandedGroups;
  groupFindingsRef.current = groupFindings;
  visibleGroupKeysRef.current = new Set(groups.map(findingGroupKey));

  // The asset view's right-hand list = the flat list + a filter for the selected subtree, so both views share one list state.
  const activeAssetScope = view === "asset" ? assetScope : null;
  const flatFingerprint = JSON.stringify([filterFingerprint, flatPage, flatPageSize, activeAssetScope]);
  const activeFlatFingerprint = React.useRef(flatFingerprint);
  activeFlatFingerprint.current = flatFingerprint;
  const groupFingerprint = JSON.stringify([filterFingerprint, page, pageSize]);
  const activeGroupFingerprint = React.useRef(groupFingerprint);
  activeGroupFingerprint.current = groupFingerprint;

  // loadFlat fetches the flat view's current page; the task filter goes to the backend, sharing the same filter set as the grouped view.
  const loadFlat = React.useCallback(async () => {
    const requestFilter = flatFingerprint;
    if (activeFlatFingerprint.current !== requestFilter) return;
    const request = ++flatRequest.current;
    dispatch({ type: "list/loadStarted" });
    try {
      const result = await api.findingsPage({
        page: flatPage,
        pageSize: flatPageSize,
        severity,
        status,
        reportState,
        verificationStatus,
        findingCategory,
        vulnclass,
        task,
        query,
        sort,
        assetScope: activeAssetScope ?? undefined,
        company,
        includeNoise,
      });
      if (request !== flatRequest.current || activeFlatFingerprint.current !== requestFilter) return;
      dispatch({ type: "list/loaded", items: result.items ?? [], total: result.total });
      dispatch({ type: "list/loadFinished" });
    } catch {
      if (request !== flatRequest.current || activeFlatFingerprint.current !== requestFilter) return;
      dispatch({ type: "list/loadFailed" });
    }
  }, [
    activeAssetScope,
    company,
    includeNoise,
    flatFingerprint,
    findingCategory,
    flatPage,
    flatPageSize,
    severity,
    status,
    reportState,
    verificationStatus,
    vulnclass,
    task,
    query,
    sort,
  ]);

  // loadAssetTree fetches the whole asset tree. The tree doesn't change with the selected node (otherwise
  // picking one would collapse it into a single chain), so no picked node here — only the active company.
  const loadAssetTree = React.useCallback(async () => {
    const requestFilter = filterFingerprint;
    if (activeFilterFingerprint.current !== requestFilter) return;
    const request = ++assetTreeRequest.current;
    dispatch({ type: "assetTreeLoadStarted" });
    try {
      const result = await api.findingAssetTree({
        severity,
        status,
        reportState,
        verificationStatus,
        findingCategory,
        vulnclass,
        task,
        query,
        sort,
        company,
        includeNoise,
      });
      if (request !== assetTreeRequest.current || activeFilterFingerprint.current !== requestFilter) return;
      dispatch({
        type: "assetTreeLoaded",
        nodes: result.nodes ?? [],
        findingTotal: result.finding_total ?? 0,
        truncated: Boolean(result.truncated),
        droppedKinds: result.dropped_kinds ?? [],
      });
    } catch (e) {
      if (request !== assetTreeRequest.current || activeFilterFingerprint.current !== requestFilter) return;
      dispatch({ type: "assetTreeLoadFailed" });
      if (!mounted.current) return;
      toast.error(t("Failed to load the asset tree: {error}", { error: (e as Error).message }));
    }
  }, [
    company,
    includeNoise,
    filterFingerprint,
    findingCategory,
    reportState,
    severity,
    status,
    verificationStatus,
    vulnclass,
    task,
    query,
    sort,
  ]);

  const refreshGroups = React.useCallback(async () => {
    const requestFilter = groupFingerprint;
    if (activeGroupFingerprint.current !== requestFilter) return;
    const request = ++groupsRequest.current;
    groupsLoading.current = true;
    try {
      const result = await api.findingGroups({
        page,
        pageSize,
        severity,
        status,
        reportState,
        verificationStatus,
        findingCategory,
        vulnclass,
        task,
        query,
        sort,
        company,
      });
      if (request !== groupsRequest.current || activeGroupFingerprint.current !== requestFilter) return;
      dispatch({
        type: "groupsLoaded",
        groups: result.items ?? [],
        groupTotal: result.total,
        findingTotal: result.finding_total,
      });
    } catch {
      if (request === groupsRequest.current && activeGroupFingerprint.current === requestFilter) {
        dispatch({ type: "groupsLoadFailed" });
      }
    } finally {
      if (request === groupsRequest.current) groupsLoading.current = false;
    }
  }, [
    company,
    groupFingerprint,
    findingCategory,
    page,
    pageSize,
    reportState,
    severity,
    status,
    verificationStatus,
    vulnclass,
    task,
    query,
    sort,
  ]);

  const loadGroup = React.useCallback(
    async (key: string, groupPage: number, groupPageSize: number) => {
      const request = (groupRequests.current[key] ?? 0) + 1;
      const requestFilter = filterFingerprint;
      if (activeFilterFingerprint.current !== requestFilter) return;
      groupRequests.current[key] = request;
      const previous = groupFindingsRef.current[key];
      dispatch({
        type: "groupLoadStarted",
        key,
        page: groupPage,
        pageSize: groupPageSize,
        replacePage: previous?.page !== groupPage || previous.pageSize !== groupPageSize,
      });
      try {
        const result = await api.findingsPage({
          page: groupPage,
          pageSize: groupPageSize,
          severity,
          status,
          reportState,
          verificationStatus,
          findingCategory,
          vulnclass,
          task: key,
          query,
          sort,
          company,
          includeNoise,
        });
        if (groupRequests.current[key] !== request || activeFilterFingerprint.current !== requestFilter) return;
        dispatch({
          type: "groupLoaded",
          key,
          items: result.items ?? [],
          total: result.total,
          page: result.page,
          pageSize: result.page_size,
        });
      } catch {
        if (groupRequests.current[key] !== request || activeFilterFingerprint.current !== requestFilter) return;
        dispatch({ type: "groupLoadFailed", key, page: groupPage, pageSize: groupPageSize });
      }
    },
    [
      company,
      includeNoise,
      filterFingerprint,
      findingCategory,
      reportState,
      severity,
      status,
      verificationStatus,
      vulnclass,
      query,
      sort,
    ],
  );

  React.useEffect(() => {
    if (view !== "grouped") return;
    for (const [key, state] of Object.entries(groupFindings)) {
      if (!state.loaded || state.loading) continue;
      const lastPage = Math.max(1, Math.ceil(state.total / state.pageSize));
      if (state.page > lastPage) void loadGroup(key, lastPage, state.pageSize);
    }
  }, [groupFindings, loadGroup, view]);

  const toggleGroup = React.useCallback(
    (key: string) => {
      const opening = !expandedGroups.has(key);
      dispatch({ type: "groupToggled", key, open: opening });
      const state = groupFindings[key];
      if (opening && !state?.loaded && !state?.loading) {
        void loadGroup(key, state?.page ?? 1, state?.pageSize ?? 10);
      }
    },
    [expandedGroups, groupFindings, loadGroup],
  );

  // Only poll the visible view. The inbox and table use the same page and
  // switching between them does not fetch a second copy.
  const refreshView = React.useCallback(
    async (polling = false) => {
      if (!mounted.current) return;
      if (listMode !== "grouped") {
        if (!polling || !flatStateRef.current.loading) await loadFlat();
        return;
      }
      const pending: Promise<void>[] = [];
      if (!polling || !groupsLoading.current) pending.push(refreshGroups());
      for (const key of expandedGroupsRef.current) {
        if (!visibleGroupKeysRef.current.has(key)) continue;
        const group = groupFindingsRef.current[key];
        if (group && (polling ? group.loaded && !group.loading : group.loaded || group.loading)) {
          pending.push(loadGroup(key, group.page, group.pageSize));
        }
      }
      await Promise.all(pending);
    },
    [listMode, loadFlat, loadGroup, refreshGroups],
  );

  // A finished retest may change counts and triage. Starting a retest and
  // switching between rows need no extra list requests.
  React.useEffect(() => {
    if (!preferencesHydrated || listMode !== "asset") return;
    void retestCompletion;
    void loadAssetTree();
  }, [retestCompletion, loadAssetTree, preferencesHydrated, listMode]);

  React.useEffect(() => {
    if (!preferencesHydrated) return;
    void retestCompletion;
    void refreshView();
    if (listMode === "asset") return;
    return setVisibleInterval(() => refreshView(true), 5000);
  }, [retestCompletion, preferencesHydrated, refreshView, listMode]);

  React.useEffect(() => {
    if (!grouped.loaded) return;
    const lastPage = Math.max(1, Math.ceil(groupTotal / pageSize));
    if (page > lastPage)
      dispatch({ type: "groupPagination", action: { type: "pagination/pageChanged", page: lastPage } });
  }, [grouped.loaded, groupTotal, page, pageSize]);

  React.useEffect(() => {
    if (!flat.loaded) return;
    const lastPage = Math.max(1, Math.ceil(flat.total / flatPageSize));
    if (flatPage > lastPage) dispatch({ type: "pagination/pageChanged", page: lastPage });
  }, [flat.loaded, flat.total, flatPage, flatPageSize]);

  const statsRequest = React.useRef<AbortController | null>(null);
  const [statsFailed, setStatsFailed] = React.useState(false);
  const loadStats = React.useCallback(
    async (force = false) => {
      if (!mounted.current || (statsRequest.current && !force)) return;
      statsRequest.current?.abort();
      const request = new AbortController();
      statsRequest.current = request;
      try {
        const result = await api.findingStats(company, request.signal);
        if (request.signal.aborted) return;
        dispatch({ type: "statsLoaded", stats: result });
        setStatsFailed(false);
      } catch {
        if (!request.signal.aborted) setStatsFailed(true);
      } finally {
        if (statsRequest.current === request) statsRequest.current = null;
      }
    },
    [company],
  );

  React.useEffect(() => {
    void loadStats();
    const stopPolling = setVisibleInterval(loadStats, 5000);
    return () => {
      statsRequest.current?.abort();
      statsRequest.current = null;
      stopPolling();
    };
  }, [loadStats]);

  // Mutations can finish after a filter, page or view change. Refresh the
  // current scope and never re-run an obsolete query.
  const refreshCurrent = React.useRef(refreshView);
  refreshCurrent.current = async () => {
    if (!mounted.current) return;
    void loadStats(true);
    if (listMode === "asset") void loadAssetTree();
    await refreshView();
  };
  const refreshAfterMutation = React.useCallback(() => void refreshCurrent.current(), []);

  const onOperationDone = React.useCallback((op: Operation) => {
    showOperationToast(op, () => void refreshCurrent.current());
    setWatchOpId(null);
    dispatch({ type: "selection/cleared" });
    setSelectionScope(null);
    void refreshCurrent.current();
  }, []);
  useOperationWatcher(watchOpId, onOperationDone);

  const buildFindingFilter = React.useCallback((): Record<string, unknown> => {
    const f: Record<string, unknown> = { include_deleted: includeNoise, exclude_noise: !includeNoise };
    if (severity !== "all") f.severity = severity;
    if (status !== "all") f.status = status;
    if (reportState !== "all") f.report_state = reportState;
    if (verificationStatus !== "all") f.verification_status = verificationStatus;
    if (findingCategory !== "all") f.finding_category = findingCategory;
    if (vulnclass !== "all") f.vulnclass = vulnclass;
    if (task !== "all") f.task_id = task === UNASSIGNED_TASK ? "__unassigned__" : task;
    if (query.trim()) f.q = query.trim();
    if (company) f.company = company;
    return f;
  }, [
    severity,
    status,
    reportState,
    verificationStatus,
    findingCategory,
    vulnclass,
    task,
    query,
    company,
    includeNoise,
  ]);

  const selectAllMatching = React.useCallback(async () => {
    try {
      const r = await api.resolveSelection({ entity: "findings", filter: buildFindingFilter() });
      setSelectionScope({ matched: r.total });
    } catch (e) {
      toast.error(t("Could not resolve selection: {error}", { error: (e as Error).message }));
    }
  }, [buildFindingFilter]);

  const bulkOperation = React.useCallback(
    (action: string, params?: Record<string, unknown>) => {
      const scope: OperationRequest["scope"] = selectionScope
        ? { mode: "filter", filter: buildFindingFilter() }
        : { mode: "ids", ids: [...selectedIds] };
      if (scope.mode === "ids" && (scope.ids?.length ?? 0) === 0) {
        toast.error(t("Select at least one finding"));
        return;
      }
      setPreviewRequest({ entity: "findings", action, scope, params });
      setPreviewOpen(true);
    },
    [selectionScope, buildFindingFilter, selectedIds],
  );

  React.useEffect(() => {
    if (!statsLoaded) return;
    if (vulnclass !== "all" && !(stats.vulnclasses ?? []).includes(vulnclass)) {
      dispatch({ type: "filterChanged", patch: { vulnclass: "all" } });
    }
    if (
      !linkedTask &&
      task !== "all" &&
      task !== UNASSIGNED_TASK &&
      !(stats.tasks ?? []).some((option) => String(option.id) === task)
    ) {
      dispatch({ type: "filterChanged", patch: { task: "all" } });
    }
  }, [linkedTask, stats, statsLoaded, task, vulnclass]);

  // Keep the last confirmed value until the server accepts a change. A failed
  // request must never roll back a newer poll or a different page's snapshot.
  const updateStatus = React.useCallback(
    async (f: Finding, next: FindingStatus) => {
      const id = f.finding_id;
      if (!id || f.inherited || next === f.status) return;
      const finish = beginWrite([id]);
      if (!finish) return;
      try {
        const updated = await api.setFindingStatus(id, next);
        if (!mounted.current) return;
        dispatch({ type: "decisionSaved", ids: [id], patch: { status: updated.status } });
        toast.success(t('Marked as "{label}"', { label: statusMeta("finding", updated.status).label }));
      } catch (e) {
        if (mounted.current) toast.error(t("Update failed: {error}", { error: (e as Error).message }));
      } finally {
        finish();
        refreshAfterMutation();
      }
    },
    [beginWrite, refreshAfterMutation],
  );

  const updateReportState = React.useCallback(
    async (f: Finding, next: FindingReportState) => {
      const id = f.finding_id;
      if (!id || f.inherited || next === (f.report_state ?? "none")) return;
      const finish = beginWrite([id]);
      if (!finish) return;
      try {
        const updated = await api.setFindingReportState(id, next);
        if (!mounted.current) return;
        const stage = updated.report_state ?? "none";
        dispatch({ type: "decisionSaved", ids: [id], patch: { report_state: stage } });
        toast.success(t('Report stage set to "{label}"', { label: REPORT_STATE_META[stage].label }));
      } catch (e) {
        if (mounted.current) toast.error(t("Update failed: {error}", { error: (e as Error).message }));
      } finally {
        finish();
        refreshAfterMutation();
      }
    },
    [beginWrite, refreshAfterMutation],
  );

  // applyBulkStatus sets the same triage status on every selected finding, then
  // reloads the current view so rows hidden by the status filter disappear.
  const applyBulkStatus = React.useCallback(
    async (next: FindingStatus) => {
      if (selectedIds.size === 0 || bulkBusy) return;
      const ids = [...selectedIds];
      const finish = beginWrite(ids);
      if (!finish) return;
      dispatch({ type: "request/started", key: "bulkUpdate" });
      try {
        const r = await api.bulkSetFindingStatus(ids, next);
        if (!mounted.current) return;
        const saved = r.results?.filter((result) => result.found).map((result) => String(result.id)) ?? [];
        if (saved.length) dispatch({ type: "decisionSaved", ids: saved, patch: { status: next } });
        dispatch({ type: "selectionToggled", ids, checked: false });
        const label = statusMeta("finding", next).label;
        toast.success(t('Marked {count} findings as "{label}"', { count: r.updated, label }));
      } catch (e) {
        if (!mounted.current) return;
        toast.error(t("Bulk update failed: {error}", { error: (e as Error).message }));
      } finally {
        finish();
        dispatch({ type: "request/finished", key: "bulkUpdate" });
        refreshAfterMutation();
      }
    },
    [beginWrite, bulkBusy, refreshAfterMutation, selectedIds],
  );

  const applyBulkReportState = React.useCallback(
    async (next: FindingReportState) => {
      if (selectedIds.size === 0 || bulkBusy) return;
      const ids = [...selectedIds];
      const finish = beginWrite(ids);
      if (!finish) return;
      dispatch({ type: "request/started", key: "bulkUpdate" });
      try {
        const r = await api.bulkSetFindingReportState(ids, next);
        if (!mounted.current) return;
        const saved = r.results?.filter((result) => result.found).map((result) => String(result.id)) ?? [];
        if (saved.length) dispatch({ type: "decisionSaved", ids: saved, patch: { report_state: next } });
        dispatch({ type: "selectionToggled", ids, checked: false });
        const label = REPORT_STATE_META[next].label;
        toast.success(t('Set report stage of {count} findings to "{label}"', { count: r.updated, label }));
      } catch (e) {
        if (!mounted.current) return;
        toast.error(t("Bulk update failed: {error}", { error: (e as Error).message }));
      } finally {
        finish();
        dispatch({ type: "request/finished", key: "bulkUpdate" });
        refreshAfterMutation();
      }
    },
    [beginWrite, bulkBusy, refreshAfterMutation, selectedIds],
  );

  // The inline expanded detailed-report cache is keyed by the globally stable row key. report is long-form
  // Markdown the list query doesn't include, so it is fetched once by finding_id on expand; done with empty text = no report yet.
  // Inline editable buffer: the expanded row's name/category/severity, initialized from the row on expand and cleared on collapse.
  // Only one row expands at a time, so one buffer suffices.
  // FindingsTable's onEditChange takes a SetStateAction (it uses functional updates); the reducer applies it to the current buffer.
  const setEdit = React.useCallback((next: FindingEditUpdate) => dispatch({ type: "editChanged", edit: next }), []);

  // toggle expands/collapses a row; a fresh expand initializes the edit buffer and (if not yet fetched) pulls the report cache once by finding_id.
  const toggleRow = React.useCallback(
    (f: Finding) => {
      const key = findingRowKey(f);
      const willOpen = expanded !== key;
      if (!willOpen) {
        dispatch({ type: "rowCollapsed" });
        return;
      }
      dispatch({
        type: "rowExpanded",
        key,
        edit: { name: f.name ?? "", vulnclass: f.vulnclass, severity: f.severity },
      });
      if (view === "inbox" || !f.finding_id || (reports[key] && reports[key].status !== "error")) return;
      const fid = f.finding_id;
      dispatch({ type: "reportLoadStarted", key });
      api
        .getFinding(fid)
        .then((full) => dispatch({ type: "reportLoaded", key, text: full.report ?? "" }))
        .catch(() => dispatch({ type: "reportLoadFailed", key }));
    },
    [expanded, reports, view],
  );

  // saveEdit saves the expanded row's name/category/severity, writes back to the local list and refreshes stats (the category dropdown / severity counts may change).
  const saveEdit = React.useCallback(
    async (f: Finding) => {
      if (!f.finding_id || f.inherited || !edit) return;
      dispatch({ type: "request/started", key: "save" });
      try {
        const updated = await api.updateFinding(f.finding_id, {
          name: edit.name.trim(),
          vulnclass: edit.vulnclass.trim(),
          severity: edit.severity,
        });
        if (!mounted.current) return;
        setFindings((cur) =>
          cur.map((x) =>
            isSameFinding(x, f)
              ? {
                  ...x,
                  name: updated.name,
                  vulnclass: updated.vulnclass,
                  finding_category: updated.finding_category,
                  severity: updated.severity,
                }
              : x,
          ),
        );
        if (view === "inbox") dispatch({ type: "editSaved", key: findingRowKey(f), edit });
        toast.success(t("Saved"));
        refreshAfterMutation();
      } catch (e) {
        if (!mounted.current) return;
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
      } finally {
        dispatch({ type: "request/finished", key: "save" });
      }
    },
    [edit, refreshAfterMutation, setFindings, view],
  );

  // deleteFinding deletes one weakness (with confirmation): on success it removes it from the list, collapses the row, and refreshes stats.
  const deleteFinding = React.useCallback(
    async (f: Finding) => {
      if (!f.finding_id || f.inherited) return;
      try {
        await api.deleteFinding(f.finding_id);
        if (!mounted.current) return;
        setFindings((cur) => cur.filter((x) => !isSameFinding(x, f)));
        const rowKey = findingRowKey(f);
        dispatch({ type: "findingDeleted", findingId: f.finding_id as string, rowKey });
        toast.success(t("Weakness deleted"));
        refreshAfterMutation();
      } catch (e) {
        if (!mounted.current) return;
        toast.error(t("Delete failed: {error}", { error: (e as Error).message }));
      }
    },
    [refreshAfterMutation, setFindings],
  );

  const router = useRouter();
  const openDeepen = React.useCallback((f: Finding) => {
    dispatch({ type: "deepenOpened", finding: f });
  }, []);

  const openChat = React.useCallback(
    async (f: Finding) => {
      if (!f.finding_id) return;
      try {
        const res = await api.startFindingChat(f.finding_id);
        if (!mounted.current) return;
        router.push(`/chat?c=${res.conversation.id}`);
      } catch (e) {
        if (!mounted.current) return;
        toast.error((e as Error).message);
      }
    },
    [router],
  );

  const setRetestFinding = React.useCallback((finding: Finding | null) => {
    dispatch({ type: "retestTargetChanged", finding });
  }, []);

  const setAssetScope = React.useCallback((scope: string | null) => {
    dispatch({ type: "assetScopeSelected", scope });
  }, []);

  const hasFilters =
    Boolean(search || activeAssetScope) ||
    [severity, status, reportState, verificationStatus, findingCategory, vulnclass, task].some(
      (value) => value !== "all",
    );
  function changeFilter(patch: Partial<FindingsFilters>) {
    const updates: Record<string, string | null> = {};
    if (linkedTask && patch.task) updates.task = patch.task === "all" ? null : patch.task;
    if (linkedStatus && patch.status) updates.status = patch.status === "all" ? null : patch.status;
    if (linkedSort && patch.sort) updates.sort = patch.sort;
    if (Object.keys(updates).length) updateQuery(updates, "replace");
    dispatch({ type: "filterChanged", patch });
  }
  function clearFilters() {
    changeFilter({ ...createInitialFindingsPageState().filters, sort });
    if (activeAssetScope) setAssetScope(null);
  }

  // The "current filter" count in the export dialog: both views share the same filters, only the counting source differs.
  // The flat and asset views share the flat list state; the grouped view's figure comes from the group API's finding_total.
  const loaded = view === "grouped" ? grouped.loaded : flat.loaded;
  const filteredTotal = view === "grouped" ? grouped.findingTotal : flat.total;
  const assetPath = React.useMemo(
    () => (view === "asset" ? assetPathOf(assetTree.nodes, assetScope) : []),
    [assetScope, assetTree.nodes, view],
  );

  const rowProps = {
    selectedIds,
    pendingIds,
    onToggleSelected: toggleSelected,
    onToggleSelectedPage: toggleSelectedPage,
    expandedKey: expanded,
    onToggleRow: toggleRow,
    reports,
    edit,
    onEditChange: setEdit,
    saving,
    onSave: saveEdit,
    onStatusChange: updateStatus,
    onReportStateChange: updateReportState,
    onRetest: setRetestFinding,
    activeRetests,
    onChat: openChat,
    onDeepen: openDeepen,
    onDelete: deleteFinding,
  };

  const pagination = {
    page: flatPage,
    pageSize: flatPageSize,
    total: flat.total,
    onPageChange: (nextPage: number) => dispatch({ type: "pagination/pageChanged", page: nextPage }),
    onPageSizeChange: (size: number) => dispatch({ type: "pagination/sizeChanged", size }),
  };
  const empty = (
    <div className="flex min-h-36 flex-1 flex-col items-center justify-center gap-3 text-muted-foreground text-sm">
      {t("No matching findings.")}
      {hasFilters && (
        <Button variant="outline" size="sm" onClick={clearFilters}>
          {t("Clear filters")}
        </Button>
      )}
    </div>
  );
  const flatPending = !flat.loaded || (!flat.items.length && (flat.total > 0 || flatPage > 1));
  const flatFallback =
    flatPending || state.flatFailed ? <LoadNotice failed={state.flatFailed} retry={() => void loadFlat()} /> : empty;
  const flatListCard = (
    <Card className="min-w-0 gap-0 py-0">
      <CardContent className="px-0">
        {flatPending || (state.flatFailed && !flat.items.length) ? (
          flatFallback
        ) : (
          <>
            <FindingsTable items={flat.items} selectAllLabel={t("Select all on this page")} {...rowProps} />
            <TablePagination {...pagination} pageSizeOptions={[10, 20, 50, 100]} />
          </>
        )}
      </CardContent>
    </Card>
  );

  return (
    <div
      data-viewport-lock={view === "inbox" ? "true" : undefined}
      className={cn(
        "@container/findings flex min-h-0 min-w-0 flex-1 flex-col gap-2 p-px",
        view === "inbox" && "overflow-y-auto",
      )}
    >
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1.5">
        <h1 className="font-semibold text-[15px] tracking-tight">{t("Findings")}</h1>
        <Tabs
          value={view}
          onValueChange={setUrlView}
          className="@3xl/findings:order-none order-last min-w-0 max-w-full @3xl/findings:basis-auto basis-full overflow-x-auto"
        >
          <TabsList
            aria-label={t("Findings")}
            className="@max-md/findings:[&_[role=tab]]:px-1 @max-md/findings:[&_[role=tab]]:text-xs"
          >
            <TabsTrigger value="inbox">
              <InboxIcon className="hidden sm:block" />
              {t("All findings")}
            </TabsTrigger>
            <TabsTrigger value="flat">
              <TableIcon className="hidden sm:block" />
              {t("Table")}
            </TabsTrigger>
            <TabsTrigger value="grouped">{t("By task")}</TabsTrigger>
            <TabsTrigger value="asset">{t("By asset")}</TabsTrigger>
          </TabsList>
        </Tabs>
        <Button
          className="ml-auto"
          size="sm"
          variant={includeNoise ? "secondary" : "outline"}
          onClick={() => setNoiseParam(includeNoise ? "0" : "1")}
          title={t("Include false positives and findings that lost value")}
        >
          {includeNoise ? t("Hide dismissed") : t("Show dismissed")}
        </Button>
        <Button size="sm" variant="outline" onClick={() => dispatch({ type: "exportOpened" })}>
          <DownloadIcon /> {t("Export")}
        </Button>
        <Button size="sm" variant="ghost" onClick={() => setOperationsOpen(true)}>
          <ListChecksIcon /> {t("Operations")}
        </Button>
        <Button size="sm" variant="ghost" onClick={() => setAiPlanOpen(true)}>
          <SparklesIcon /> {t("Ask AI to batch")}
        </Button>
      </div>
      <FindingsToolbar
        filters={filters}
        stats={stats}
        loaded={statsLoaded}
        hasFilters={hasFilters}
        onChange={changeFilter}
        onClear={clearFilters}
      />
      {statsFailed && (
        <div role="status" className="flex items-center gap-2 text-muted-foreground text-xs">
          {t("Cross-task weakness overview")} · {t("Unavailable")}
          <Button variant="ghost" size="xs" onClick={() => void loadStats(true)}>
            {t("Retry")}
          </Button>
        </div>
      )}
      <div className={cn("flex min-w-0 flex-1 flex-col gap-3", view === "inbox" && "min-h-80")}>
        {(selectedIds.size > 0 || selectionScope) && (
          <div className="flex shrink-0 flex-wrap items-center gap-2 rounded-lg bg-muted/50 px-3 py-2">
            <span className="text-muted-foreground text-xs tabular-nums">
              {selectionScope
                ? t("{count} matching selected", { count: selectionScope.matched })
                : t("{count} selected", { count: selectedIds.size })}
            </span>
            {!selectionScope &&
              flat.items.length > 0 &&
              selectedIds.size >= flat.items.length &&
              flat.total > flat.items.length && (
                <Button size="sm" variant="secondary" onClick={() => void selectAllMatching()}>
                  {t("Select all {count} matching", { count: flat.total })}
                </Button>
              )}
            <Select
              value=""
              onValueChange={(v) => {
                if (v) void applyBulkStatus(v as FindingStatus);
              }}
              disabled={bulkDisabled}
            >
              <SelectTrigger size="sm" className="w-40" aria-label={t("Set the status of the selected findings")}>
                <SelectValue placeholder={bulkBusy ? t("Updating…") : t("Set status")} />
              </SelectTrigger>
              <SelectContent>
                {FINDING_STATUSES.map((st) => (
                  <SelectItem key={st} value={st}>
                    {statusMeta("finding", st).label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select
              value=""
              onValueChange={(v) => {
                if (v) void applyBulkReportState(v as FindingReportState);
              }}
              disabled={bulkDisabled}
            >
              <SelectTrigger size="sm" className="w-44" aria-label={t("Set the report stage of the selected findings")}>
                <SelectValue placeholder={bulkBusy ? t("Updating…") : t("Set report stage")} />
              </SelectTrigger>
              <SelectContent>
                {FINDING_REPORT_STATES.map((st) => (
                  <SelectItem key={st} value={st}>
                    {REPORT_STATE_META[st].label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select
              value=""
              onValueChange={(v) => {
                if (v) bulkOperation("severity", { severity: v });
              }}
              disabled={bulkDisabled}
            >
              <SelectTrigger size="sm" className="w-36" aria-label={t("Set severity of the selected findings")}>
                <SelectValue placeholder={t("Set severity")} />
              </SelectTrigger>
              <SelectContent>
                {SEVERITIES.map((sev) => (
                  <SelectItem key={sev} value={sev}>
                    {sev}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button size="sm" variant="outline" onClick={() => bulkOperation("retest")}>
              <RotateCcwIcon /> {t("Retest")}
            </Button>
            <Button size="sm" variant="outline" onClick={() => bulkOperation("verify")}>
              <ShieldCheckIcon /> {t("Verify")}
            </Button>
            {includeNoise && (
              <Button size="sm" variant="outline" onClick={() => bulkOperation("restore")}>
                {t("Restore")}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={() => bulkOperation("delete")}>
              <Trash2Icon /> {t("Move to Trash")}
            </Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={bulkBusy}
              onClick={() => {
                setSelectionScope(null);
                dispatch({ type: "selection/cleared" });
              }}
            >
              {t("Clear selection")}
            </Button>
          </div>
        )}
        {view !== "grouped" && state.flatFailed && flat.items.length > 0 && (
          <LoadNotice failed stale retry={() => void loadFlat()} />
        )}
        {view === "inbox" && (
          <FindingsInbox
            key={filterFingerprint}
            items={flat.items}
            fallback={flatFallback}
            {...pagination}
            {...rowProps}
          />
        )}
        {view === "flat" && flatListCard}

        {view === "asset" && (
          <div className="grid min-h-0 items-start gap-4 lg:grid-cols-[20rem_minmax(0,1fr)] xl:grid-cols-[24rem_minmax(0,1fr)]">
            <Card className="gap-0 py-3 lg:sticky lg:top-4">
              <CardContent className="flex flex-col px-3">
                {assetTree.loaded && assetTree.failed && <LoadNotice failed stale retry={() => void loadAssetTree()} />}
                {!assetTree.loaded ? (
                  <LoadNotice failed={assetTree.failed} retry={() => void loadAssetTree()} />
                ) : (
                  <AssetTree
                    nodes={assetTree.nodes}
                    selected={assetScope}
                    onSelect={setAssetScope}
                    loading={assetTree.loading}
                    truncated={assetTree.truncated}
                    droppedKinds={assetTree.droppedKinds}
                    findingTotal={assetTree.findingTotal}
                    onRefresh={() => void loadAssetTree()}
                  />
                )}
              </CardContent>
            </Card>
            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex min-w-0 flex-wrap items-center gap-1 text-muted-foreground text-sm">
                <button
                  type="button"
                  className={cn("hover:text-foreground", assetScope === null && "font-medium text-foreground")}
                  onClick={() => setAssetScope(null)}
                >
                  {t("All assets")}
                </button>
                {assetPath.map((node) => (
                  <React.Fragment key={node.key}>
                    <ChevronRightIcon className="size-3.5 shrink-0" aria-hidden="true" />
                    <button
                      type="button"
                      className={cn(
                        "max-w-[16rem] truncate hover:text-foreground",
                        node.key === assetScope && "font-medium text-foreground",
                      )}
                      title={node.label}
                      onClick={() => setAssetScope(node.key)}
                    >
                      {node.display}
                    </button>
                  </React.Fragment>
                ))}
                <span className="ml-auto shrink-0 text-xs tabular-nums">
                  {flat.loaded ? t("{count} in total", { count: flat.total }) : "—"}
                </span>
              </div>
              {flatListCard}
            </div>
          </div>
        )}

        {view === "grouped" && (
          <div className="flex flex-col gap-3">
            {(!grouped.loaded || grouped.failed) && (
              <LoadNotice failed={grouped.failed} stale={grouped.loaded} retry={() => void refreshGroups()} />
            )}
            {groups.map((group) => {
              const key = findingGroupKey(group);
              const groupOpen = expandedGroups.has(key);
              const state = groupFindings[key] ?? {
                items: [],
                total: group.count,
                page: 1,
                pageSize: 10,
                loaded: false,
                loading: false,
                refreshFailed: false,
              };
              return (
                <Card key={key} className="gap-0 py-0">
                  <CardHeader className="px-4 py-3">
                    <div className="flex min-w-0 flex-wrap items-center gap-3">
                      <button
                        type="button"
                        className="flex min-w-0 flex-1 items-center gap-3 text-left"
                        aria-expanded={groupOpen}
                        onClick={() => toggleGroup(key)}
                      >
                        <ChevronRightIcon
                          className={cn(
                            "size-4 shrink-0 text-muted-foreground transition-transform",
                            groupOpen && "rotate-90",
                          )}
                        />
                        <div className="flex min-w-0 flex-col gap-1">
                          <CardTitle className="truncate text-sm">
                            {(function groupTitle() {
                              if (group.task_id === null) {
                                return t("Unlinked / task deleted");
                              }
                              if (group.task_name) {
                                return t("{name} (task #{id})", { name: group.task_name, id: group.task_id });
                              }
                              return t("Task #{id}", { id: group.task_id });
                            })()}
                          </CardTitle>
                          <CardDescription className="truncate" title={group.task_description}>
                            {group.task_description || t("Source task unavailable")}
                          </CardDescription>
                        </div>
                      </button>

                      <div className="flex flex-wrap items-center gap-2">
                        {group.task_status && <StatusBadge domain="task" value={group.task_status} dot />}
                        {SEVERITIES.map((level) => {
                          const count = group[level];
                          if (count === 0) return null;
                          return (
                            <span key={level} className="inline-flex items-center gap-1">
                              <StatusBadge domain="severity" value={level} dot />
                              <span className="text-muted-foreground text-xs tabular-nums">{count}</span>
                            </span>
                          );
                        })}
                        <span className="text-muted-foreground text-xs tabular-nums">
                          {formatShortDateTime(group.last_found_at, { seconds: false })}
                        </span>
                        {group.task_id !== null && (
                          <Button size="icon-sm" variant="ghost" asChild>
                            <Link
                              href={`/function/tasks/detail?id=${group.task_id}`}
                              aria-label={t("View task #{id}", { id: group.task_id })}
                            >
                              <ArrowUpRightIcon />
                            </Link>
                          </Button>
                        )}
                      </div>
                    </div>
                  </CardHeader>
                  {groupOpen && (
                    <CardContent className="px-0">
                      {state.refreshFailed && (
                        <LoadNotice failed stale retry={() => void loadGroup(key, state.page, state.pageSize)} />
                      )}
                      {!state.loaded ? (
                        <LoadNotice
                          failed={!state.loading}
                          retry={() => void loadGroup(key, state.page, state.pageSize)}
                        />
                      ) : (
                        <>
                          <FindingsTable
                            items={state.items}
                            selectAllLabel={t("Select all on this page in this group")}
                            {...rowProps}
                          />
                          <TablePagination
                            page={state.page}
                            pageSize={state.pageSize}
                            total={state.total}
                            onPageChange={(nextPage) => void loadGroup(key, nextPage, state.pageSize)}
                            onPageSizeChange={(nextSize) => void loadGroup(key, 1, nextSize)}
                          />
                        </>
                      )}
                    </CardContent>
                  )}
                </Card>
              );
            })}
            {grouped.loaded && !grouped.failed && groups.length === 0 && empty}
            {grouped.loaded && (
              <TablePagination
                page={page}
                pageSize={pageSize}
                total={groupTotal}
                onPageChange={(nextPage) =>
                  dispatch({ type: "groupPagination", action: { type: "pagination/pageChanged", page: nextPage } })
                }
                onPageSizeChange={(nextPageSize) => {
                  dispatch({ type: "groupPagination", action: { type: "pagination/sizeChanged", size: nextPageSize } });
                }}
                pageSizeOptions={[5, 10, 20]}
              />
            )}
          </div>
        )}
      </div>

      {retestFinding?.finding_id ? (
        <FindingRetestDialog
          key={retestFinding.finding_id}
          findingId={retestFinding.finding_id}
          findingName={retestFinding.name || retestFinding.vulnclass || retestFinding.summary}
          onStarted={(retest) => {
            const findingId = retestFinding.finding_id;
            if (!findingId || retest.conversation_id == null || !["pending", "running"].includes(retest.status)) return;
            retestRefreshVersion.current++;
            const active: ActiveFindingRetest = {
              id: retest.id,
              finding_id: findingId,
              conversation_id: retest.conversation_id,
              status: retest.status === "pending" ? "pending" : "running",
            };
            dispatch({ type: "retestStarted", retest: active });
          }}
          onClose={() => setRetestFinding(null)}
        />
      ) : null}

      <FindingDeepenDialog
        open={deepenFinding !== null && Boolean(deepenFinding.finding_id)}
        finding={
          deepenFinding?.finding_id
            ? {
                finding_id: deepenFinding.finding_id,
                task_id: deepenFinding.task_id,
                name: deepenFinding.name,
                vulnclass: deepenFinding.vulnclass,
                finding_category: deepenFinding.finding_category,
                severity: deepenFinding.severity,
                summary: deepenFinding.summary,
              }
            : null
        }
        onOpenChange={(open) => {
          if (!open) dispatch({ type: "deepenClosed" });
        }}
        onSuccess={() => {
          if (deepenFinding) refreshAfterMutation();
        }}
      />

      <Dialog
        open={exportDialog.open}
        onOpenChange={(open) => dispatch({ type: "exportDialogChanged", patch: { open } })}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("Export findings")}</DialogTitle>
            <DialogDescription>
              {t("Choose the export scope and format; the browser downloads the file automatically once generated.")}
            </DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-5 py-1">
            <div className="flex flex-col gap-2">
              <span className="text-muted-foreground text-xs">{t("Export scope")}</span>
              <RadioGroup
                value={exportDialog.scope}
                onValueChange={(v) => dispatch({ type: "exportDialogChanged", patch: { scope: v as ExportScope } })}
              >
                <label htmlFor="export-scope-filtered" className="flex items-center gap-2 text-sm">
                  <RadioGroupItem id="export-scope-filtered" value="filtered" />{" "}
                  {t("Export the current filter results ({count} items)", { count: loaded ? filteredTotal : "—" })}
                </label>
                <label htmlFor="export-scope-all" className="flex items-center gap-2 text-sm">
                  <RadioGroupItem id="export-scope-all" value="all" /> {t("Export all")}
                </label>
                <label
                  htmlFor="export-scope-selected"
                  className={cn("flex items-center gap-2 text-sm", selectedIds.size === 0 && "text-muted-foreground")}
                >
                  <RadioGroupItem id="export-scope-selected" value="selected" disabled={selectedIds.size === 0} />
                  {t("Export the {count} selected items", { count: selectedIds.size })}
                </label>
              </RadioGroup>
            </div>

            <div className="flex flex-col gap-2">
              <span className="text-muted-foreground text-xs">{t("Export format")}</span>
              <RadioGroup
                value={exportDialog.format}
                onValueChange={(v) => dispatch({ type: "exportDialogChanged", patch: { format: v as ExportFormat } })}
              >
                <label htmlFor="export-format-md-single" className="flex items-center gap-2 text-sm">
                  <RadioGroupItem id="export-format-md-single" value="md-single" />{" "}
                  {t("Markdown summary report (a single .md file)")}
                </label>
                <label htmlFor="export-format-md-zip" className="flex items-center gap-2 text-sm">
                  <RadioGroupItem id="export-format-md-zip" value="md-zip" />{" "}
                  {t("Markdown per finding (one .md per weakness, packaged as .zip)")}
                </label>
                <label htmlFor="export-format-csv" className="flex items-center gap-2 text-sm">
                  <RadioGroupItem id="export-format-csv" value="csv" /> {t("CSV table (.csv)")}
                </label>
                <label htmlFor="export-format-json" className="flex items-center gap-2 text-sm">
                  <RadioGroupItem id="export-format-json" value="json" /> JSON (.json)
                </label>
                <label htmlFor="export-format-sarif" className="flex items-center gap-2 text-sm">
                  <RadioGroupItem id="export-format-sarif" value="sarif" /> SARIF 2.1.0 (.sarif.json)
                </label>
              </RadioGroup>
            </div>

            {exportDialog.format !== "json" && exportDialog.format !== "sarif" && (
              <div className="flex flex-col gap-2">
                <span className="text-muted-foreground text-xs">{t("Report language")}</span>
                <Select
                  value={exportDialog.lang}
                  onValueChange={(v) =>
                    dispatch({ type: "exportDialogChanged", patch: { lang: v as ReportLanguageSetting } })
                  }
                >
                  <SelectTrigger className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="follow">{t("Follow report setting")}</SelectItem>
                    {OUTPUT_LANGUAGE_OPTIONS.map((opt) => (
                      <SelectItem key={opt.code} value={opt.code}>
                        {opt.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}
          </div>

          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => dispatch({ type: "exportDialogChanged", patch: { open: false } })}
              disabled={exporting}
            >
              {t("Cancel")}
            </Button>
            <Button
              onClick={doExport}
              disabled={exporting || (exportDialog.scope === "selected" && selectedIds.size === 0)}
            >
              <DownloadIcon /> {exporting ? t("Exporting…") : t("Export")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <BatchPreviewDialog
        open={previewOpen}
        onOpenChange={setPreviewOpen}
        request={previewRequest}
        onCreated={(op) => {
          setWatchOpId(op.id);
          setSelectionScope(null);
          dispatch({ type: "selection/cleared" });
        }}
      />
      <OperationsDrawer open={operationsOpen} onOpenChange={setOperationsOpen} onChanged={refreshAfterMutation} />
      <AiPlanDialog
        open={aiPlanOpen}
        onOpenChange={setAiPlanOpen}
        context={{ page: "findings", company: company ?? undefined }}
        onCreated={(op) => {
          setWatchOpId(op.id);
          setSelectionScope(null);
          dispatch({ type: "selection/cleared" });
        }}
      />
    </div>
  );
}
