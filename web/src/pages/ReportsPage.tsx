import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import {
  Bug,
  ChevronDown,
  Download,
  FilePlus2,
  FileText,
  MessageSquare,
  RefreshCw,
  X,
} from "lucide-react";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "../components/ui/Popover";
import { SegmentedControl } from "../components/ui/SegmentedControl";
import { FindingDetailPane } from "../features/reports/FindingDetailPane";
import { FindingsFilterBar } from "../features/reports/FindingsFilterBar";
import { FindingsInboxList } from "../features/reports/FindingsInboxList";
import {
  FindingPocModal,
  GenerateReportModal,
} from "../features/reports/FindingPocModal";
import { FunnelControlPopover } from "../features/reports/FunnelControlPopover";
import { PlainReportsWorkbench } from "../features/reports/PlainReportsWorkbench";
import { LivenessBucket, ReportsTab } from "../features/reports/reportsMeta";
import {
  useFindingDetailQuery,
  useFindingRetestsQuery,
  useFindingTasksQuery,
  useFindingsListQuery,
  useFunnelStatsQuery,
  usePlainReportsQuery,
} from "../features/reports/useReportsQueries";
import { api, downloadBlob } from "../lib/api";
import { generateReportAsync, retestFindingAsync } from "../lib/asyncJobs";
import {
  FindingAdvancedFilters,
  FindingGroupBy,
  FindingQuickPreset,
  FindingSortKey,
  FindingTimeRange,
  SortDir,
  VALID_GROUP_BY,
  VALID_SORT_KEYS,
  VALID_TIME_RANGES,
  computeFacetCounts,
  encodeCsvList,
  filterClassifiedFindings,
  groupFindings,
  parseCsvList,
  sortFindings,
} from "../lib/findingFilterSort";
import {
  buildFindingSessionTitle,
  classifyFinding,
  FINDING_CATEGORIES,
  FindingCategoryId,
  findingFunnelBucket,
} from "../lib/findingTaxonomy";
import { qk, queryClient } from "../lib/queryClient";
import { useRoute } from "../lib/router";
import {
  ActionReport,
  AgentRecord,
  Finding,
  Task,
  VerificationOutcome,
  VerifiedLootItem,
} from "../types";

const VALID_LIVENESS = new Set<LivenessBucket>([
  "active",
  "live",
  "review",
  "dead",
  "all",
]);
const VALID_CATEGORIES = new Set<FindingCategoryId>(
  FINDING_CATEGORIES.map((c) => c.id)
);
const VALID_SEVERITIES = new Set(["critical", "high", "medium", "low", "info"]);
const VALID_TIERS = new Set(["P0", "P1", "P2", "P3"]);
const VALID_STATUSES = new Set([
  "open",
  "confirmed",
  "fixed",
  "false_positive",
  "ignored",
]);
const VALID_DOMAINS = new Set([
  "ai-llm",
  "web-api",
  "cloud-iam",
  "data-infra",
  "net-iot",
  "general",
]);

export function ReportsPage({
  agents = [],
  onRefreshGlobal,
  onJumpTask,
  onStartFindingConversation,
  notify,
}: {
  agents?: AgentRecord[];
  onRefreshGlobal: () => void;
  onJumpTask?: (taskId: number) => void;
  onStartFindingConversation?: (
    findingIds: number[],
    opts?: { title?: string; agentKey?: string; sourceReportId?: number }
  ) => Promise<void> | void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const { params, setParam, setParams } = useRoute();

  const tab: ReportsTab = params.get("tab") === "plain" ? "plain" : "findings";

  const rawLiveness = params.get("liveness") as LivenessBucket | null;
  const findingLivenessFilter: LivenessBucket =
    rawLiveness && VALID_LIVENESS.has(rawLiveness) ? rawLiveness : "active";

  const rawSort = params.get("sort") as FindingSortKey | null;
  const sortKey: FindingSortKey =
    rawSort && VALID_SORT_KEYS.has(rawSort) ? rawSort : "smart";

  const sortDir: SortDir = params.get("dir") === "asc" ? "asc" : "desc";

  const rawGroup = params.get("group") as FindingGroupBy | null;
  const groupBy: FindingGroupBy =
    rawGroup && VALID_GROUP_BY.has(rawGroup) ? rawGroup : "none";

  const rawTime = params.get("time") as FindingTimeRange | null;
  const timeRange: FindingTimeRange =
    rawTime && VALID_TIME_RANGES.has(rawTime) ? rawTime : "all";

  const severities = useMemo(
    () => parseCsvList(params.get("severity"), VALID_SEVERITIES),
    [params]
  );
  const tiers = useMemo(
    () =>
      parseCsvList(
        params.get("tier")?.toUpperCase() ?? null,
        VALID_TIERS
      ),
    [params]
  );
  const statuses = useMemo(
    () => parseCsvList(params.get("status"), VALID_STATUSES),
    [params]
  );
  const categories = useMemo(
    () => parseCsvList<FindingCategoryId>(params.get("category"), VALID_CATEGORIES),
    [params]
  );
  const domains = useMemo(
    () => parseCsvList(params.get("domain"), VALID_DOMAINS),
    [params]
  );
  const rawTask = params.get("task");
  const parsedTask = rawTask ? Number.parseInt(rawTask, 10) : NaN;
  const taskIdFilter =
    Number.isInteger(parsedTask) && parsedTask > 0 ? parsedTask : null;

  const hasProofOnly = params.get("proof") === "1";
  const hasValuationOnly = params.get("valued") === "1";
  const hideInfo = params.get("hide_info") === "1";
  const hideClosed = params.get("hide_closed") === "1";

  const [findingSearch, setFindingSearch] = useState("");
  const [visibleFindingCap, setVisibleFindingCap] = useState(80);
  const [checkedFindingIds, setCheckedFindingIds] = useState<Set<number>>(
    new Set()
  );
  const [chatAgentKey, setChatAgentKey] = useState("dispatcher");
  const [startingChatBusy, setStartingChatBusy] = useState(false);

  // Plain reports filter state
  const [reportStatusFilter, setReportStatusFilter] = useState("all");
  const [reportRiskFilter, setReportRiskFilter] = useState("all");

  // Selection synced with `?id=`
  const rawUrlId = params.get("id");
  const parsedUrlId = rawUrlId ? Number.parseInt(rawUrlId, 10) : NaN;
  const urlSelectedId =
    Number.isInteger(parsedUrlId) && parsedUrlId > 0 ? parsedUrlId : null;

  const [fallbackFindingId, setFallbackFindingId] = useState<number | null>(null);
  const [fallbackReportId, setFallbackReportId] = useState<number | null>(null);

  // Queries
  const findingsQuery = useFindingsListQuery();
  const findingTasksQuery = useFindingTasksQuery();
  const funnelQuery = useFunnelStatsQuery();
  const reportsQuery = usePlainReportsQuery(reportStatusFilter, reportRiskFilter);

  const findings = findingsQuery.data ?? [];
  const findingTasks = findingTasksQuery.data ?? [];
  const funnelStats = funnelQuery.data ?? null;
  const reports = reportsQuery.data?.items ?? [];
  const counts = reportsQuery.data?.counts ?? {
    total: 0,
    unread: 0,
    read: 0,
    archived: 0,
  };

  const taskTitleMap = useMemo(() => {
    const map = new Map<number, string>();
    for (const t of findingTasks) {
      map.set(t.id, t.title);
    }
    return map;
  }, [findingTasks]);

  const advancedFilters: FindingAdvancedFilters = useMemo(
    () => ({
      liveness: findingLivenessFilter,
      severities,
      tiers,
      statuses,
      categories,
      domains,
      taskId: taskIdFilter,
      timeRange,
      hasProofOnly,
      hasValuationOnly,
      hideInfo,
      hideClosed,
      search: findingSearch,
    }),
    [
      findingLivenessFilter,
      severities,
      tiers,
      statuses,
      categories,
      domains,
      taskIdFilter,
      timeRange,
      hasProofOnly,
      hasValuationOnly,
      hideInfo,
      hideClosed,
      findingSearch,
    ]
  );

  // Stable reference timestamp updated whenever findings reload or filters change
  const nowSec = useMemo(
    () => Math.floor(Date.now() / 1000),
    [findings, advancedFilters, sortKey, sortDir, groupBy]
  );

  const classifiedFindings = useMemo(
    () =>
      findings.map((f) => ({
        finding: f,
        category: classifyFinding(f),
        bucket: findingFunnelBucket(f),
      })),
    [findings]
  );

  const funnelCounts = useMemo(() => {
    let live = 0;
    let review = 0;
    let dead = 0;
    for (const item of classifiedFindings) {
      if (item.bucket === "live") live++;
      else if (item.bucket === "dead") dead++;
      else review++;
    }
    return {
      all: classifiedFindings.length,
      active: live + review,
      live,
      review,
      dead,
    };
  }, [classifiedFindings]);

  const bucketFiltered = useMemo(() => {
    return classifiedFindings.filter((item) => {
      if (findingLivenessFilter === "active") return item.bucket !== "dead";
      if (findingLivenessFilter === "live") return item.bucket === "live";
      if (findingLivenessFilter === "review") return item.bucket === "review";
      if (findingLivenessFilter === "dead") return item.bucket === "dead";
      return true;
    });
  }, [classifiedFindings, findingLivenessFilter]);

  const facetCounts = useMemo(
    () => computeFacetCounts(bucketFiltered),
    [bucketFiltered]
  );

  const filteredFindings = useMemo(() => {
    return filterClassifiedFindings(
      classifiedFindings,
      advancedFilters,
      nowSec
    ).map((item) => item.finding);
  }, [classifiedFindings, advancedFilters, nowSec]);

  const sortedFindings = useMemo(
    () => sortFindings(filteredFindings, sortKey, sortDir, nowSec),
    [filteredFindings, sortKey, sortDir, nowSec]
  );

  const groupedFindings = useMemo(
    () => groupFindings(sortedFindings, groupBy, taskTitleMap, nowSec),
    [sortedFindings, groupBy, taskTitleMap, nowSec]
  );

  const selectedFindingId = useMemo(() => {
    if (
      tab === "findings" &&
      urlSelectedId &&
      findings.some((f) => f.id === urlSelectedId)
    ) {
      return urlSelectedId;
    }
    if (
      fallbackFindingId &&
      sortedFindings.some((f) => f.id === fallbackFindingId)
    ) {
      return fallbackFindingId;
    }
    return sortedFindings[0]?.id ?? findings[0]?.id ?? null;
  }, [tab, urlSelectedId, fallbackFindingId, sortedFindings, findings]);

  const selectedReportId = useMemo(() => {
    if (
      tab === "plain" &&
      urlSelectedId &&
      reports.some((r) => r.id === urlSelectedId)
    ) {
      return urlSelectedId;
    }
    if (
      fallbackReportId &&
      reports.some((r) => r.id === fallbackReportId)
    ) {
      return fallbackReportId;
    }
    return reports[0]?.id ?? null;
  }, [tab, urlSelectedId, fallbackReportId, reports]);

  const findingDetailQuery = useFindingDetailQuery(
    tab === "findings" ? selectedFindingId : null
  );
  const retestsQuery = useFindingRetestsQuery(
    tab === "findings" ? selectedFindingId : null
  );

  const selectedFindingDetail = findingDetailQuery.data ?? null;
  const retests = retestsQuery.data ?? [];

  // Interactive transient UI states
  const [verifyingId, setVerifyingId] = useState<number | null>(null);
  const [retestNote, setRetestNote] = useState("");
  const [retestBusy, setRetestBusy] = useState(false);
  const [deepening, setDeepening] = useState(false);
  const [findingReportMdOverride, setFindingReportMdOverride] = useState<
    Record<number, string>
  >({});
  const [findingReportBusy, setFindingReportBusy] = useState(false);
  const [confirmDeleteFindingId, setConfirmDeleteFindingId] = useState<
    number | null
  >(null);

  const [copiedMd, setCopiedMd] = useState(false);
  const [lootCopiedKey, setLootCopiedKey] = useState<string | null>(null);
  const [refreshReportBusy, setRefreshReportBusy] = useState(false);
  const [retestingLootFid, setRetestingLootFid] = useState<number | null>(null);

  const [exportOpen, setExportOpen] = useState(false);
  const [genOpen, setGenOpen] = useState(false);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [genTaskId, setGenTaskId] = useState("");
  const [genTitle, setGenTitle] = useState("");
  const [retestCandidates, setRetestCandidates] = useState(true);
  const [genBusy, setGenBusy] = useState(false);

  const [pocModalOpen, setPocModalOpen] = useState(false);
  const [pocLang, setPocLang] = useState<"curl" | "python">("curl");
  const [pocScript, setPocScript] = useState("");
  const [pocBusy, setPocBusy] = useState(false);

  useEffect(() => {
    setVisibleFindingCap(80);
  }, [advancedFilters, sortKey, sortDir, groupBy]);

  const handleFiltersChange = useCallback(
    (patch: Partial<FindingAdvancedFilters>) => {
      if (patch.search !== undefined) {
        setFindingSearch(patch.search);
      }
      const urlPatch: Record<string, string | number | null> = {};
      if (patch.liveness !== undefined) {
        urlPatch.liveness = patch.liveness === "active" ? null : patch.liveness;
      }
      if (patch.severities !== undefined) {
        urlPatch.severity = encodeCsvList(patch.severities);
      }
      if (patch.tiers !== undefined) {
        urlPatch.tier = encodeCsvList(patch.tiers);
      }
      if (patch.statuses !== undefined) {
        urlPatch.status = encodeCsvList(patch.statuses);
      }
      if (patch.categories !== undefined) {
        urlPatch.category = encodeCsvList(patch.categories);
      }
      if (patch.domains !== undefined) {
        urlPatch.domain = encodeCsvList(patch.domains);
      }
      if (patch.taskId !== undefined) {
        urlPatch.task = patch.taskId;
      }
      if (patch.timeRange !== undefined) {
        urlPatch.time = patch.timeRange === "all" ? null : patch.timeRange;
      }
      if (patch.hasProofOnly !== undefined) {
        urlPatch.proof = patch.hasProofOnly ? "1" : null;
      }
      if (patch.hasValuationOnly !== undefined) {
        urlPatch.valued = patch.hasValuationOnly ? "1" : null;
      }
      if (patch.hideInfo !== undefined) {
        urlPatch.hide_info = patch.hideInfo ? "1" : null;
      }
      if (patch.hideClosed !== undefined) {
        urlPatch.hide_closed = patch.hideClosed ? "1" : null;
      }
      if (Object.keys(urlPatch).length > 0) {
        setParams(urlPatch, { replace: true });
      }
    },
    [setParams]
  );

  const handleApplyPreset = useCallback(
    (preset: FindingQuickPreset) => {
      setFindingSearch("");
      setParams(
        {
          liveness: preset.liveness === "active" ? null : preset.liveness,
          sort: preset.sort === "smart" ? null : preset.sort,
          dir: preset.dir === "desc" ? null : preset.dir,
          severity: preset.severities ? encodeCsvList(preset.severities) : null,
          tier: preset.tiers ? encodeCsvList(preset.tiers) : null,
          status: preset.statuses ? encodeCsvList(preset.statuses) : null,
          category: null,
          domain: null,
          task: null,
          time:
            preset.timeRange && preset.timeRange !== "all"
              ? preset.timeRange
              : null,
          proof: preset.hasProofOnly ? "1" : null,
          valued: null,
          hide_info: preset.hideInfo ? "1" : null,
          hide_closed: preset.hideClosed ? "1" : null,
        },
        { replace: true }
      );
    },
    [setParams]
  );

  const handleResetAllFilters = useCallback(() => {
    setFindingSearch("");
    setParams(
      {
        liveness: null,
        severity: null,
        tier: null,
        status: null,
        category: null,
        domain: null,
        task: null,
        time: null,
        proof: null,
        valued: null,
        hide_info: null,
        hide_closed: null,
        group: null,
      },
      { replace: true }
    );
  }, [setParams]);

  const enabledAgents = useMemo(
    () => agents.filter((a) => a.enabled),
    [agents]
  );

  const selectedFinding = useMemo(
    () => findings.find((f) => f.id === selectedFindingId) || null,
    [findings, selectedFindingId]
  );

  const selectFinding = useCallback(
    (id: number) => {
      setFallbackFindingId(id);
      setConfirmDeleteFindingId(null);
      setParam("id", id, { replace: true });
    },
    [setParam]
  );

  const selectReport = useCallback(
    (id: number) => {
      setFallbackReportId(id);
      setParam("id", id, { replace: true });
    },
    [setParam]
  );

  const handleRefreshActive = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: qk.findings });
    void queryClient.invalidateQueries({ queryKey: qk.funnelStats });
    void queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
    if (selectedFindingId) {
      void queryClient.invalidateQueries({
        queryKey: qk.findingDetail(selectedFindingId),
      });
      void queryClient.invalidateQueries({
        queryKey: qk.findingRetests(selectedFindingId),
      });
    }
  }, [selectedFindingId]);

  const handleCopySecret = useCallback(
    async (key: string, text: string) => {
      try {
        await navigator.clipboard.writeText(text);
        setLootCopiedKey(key);
        setTimeout(
          () => setLootCopiedKey((prev) => (prev === key ? null : prev)),
          1800
        );
        notify("success", "已复制明文内容");
      } catch {
        notify("error", "剪贴板复制失败");
      }
    },
    [notify]
  );

  const handleStage2Verify = async (fid: number) => {
    setVerifyingId(fid);
    try {
      const res = await api.post<{
        finding: Finding;
        outcome: VerificationOutcome;
      }>(`/findings/${fid}/verify`, {});
      queryClient.setQueryData(qk.findingDetail(fid), res.finding);
      queryClient.setQueryData<Finding[]>(qk.findings, (old = []) =>
        old.map((f) => (f.id === fid ? { ...f, ...res.finding } : f))
      );
      void queryClient.invalidateQueries({ queryKey: qk.funnelStats });
      notify(
        "success",
        `Stage 2 验证完成：${res.outcome.liveness} / ${res.outcome.value_tier}${
          res.outcome.verifier_id ? ` (${res.outcome.verifier_id})` : ""
        }`
      );
    } catch (e) {
      notify("error", e instanceof Error ? e.message : "Stage 2 验证失败");
    } finally {
      setVerifyingId(null);
    }
  };

  const handlePatchFindingStatus = async (
    findingId: number,
    status: string
  ) => {
    try {
      await api.patch(`/findings/${findingId}`, { status });
      notify("success", `漏洞状态已更新为 ${status}`);
      queryClient.setQueryData<Finding | null>(
        qk.findingDetail(findingId),
        (prev) => (prev ? { ...prev, status } : prev)
      );
      void queryClient.invalidateQueries({ queryKey: qk.findings });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新状态失败");
    }
  };

  const handleDeleteFinding = async (findingId: number) => {
    try {
      await api.del(`/findings/${findingId}`);
      setConfirmDeleteFindingId(null);
      notify("success", "已删除漏洞记录");
      void queryClient.invalidateQueries({ queryKey: qk.findings });
      void queryClient.invalidateQueries({ queryKey: qk.funnelStats });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除失败");
    }
  };

  const loadPoc = async (findingId: number, lang: "curl" | "python") => {
    setPocBusy(true);
    try {
      const res = await api.get<{ lang: string; script: string }>(
        `/findings/${findingId}/poc?lang=${lang}`
      );
      setPocScript(res.script || "# 暂无可用 PoC 脚本");
    } catch (err) {
      setPocScript(
        err instanceof Error ? `# 获取失败: ${err.message}` : "# 获取失败"
      );
    } finally {
      setPocBusy(false);
    }
  };

  const handleOpenPoc = (findingId: number) => {
    setPocLang("curl");
    setPocModalOpen(true);
    void loadPoc(findingId, "curl");
  };

  const handleRetestFinding = async (findingId: number) => {
    setRetestBusy(true);
    try {
      await retestFindingAsync(findingId, retestNote.trim());
      setRetestNote("");
      notify("success", "已完成复测并记录结果");
      void queryClient.invalidateQueries({
        queryKey: qk.findingRetests(findingId),
      });
      void queryClient.invalidateQueries({
        queryKey: qk.findingDetail(findingId),
      });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "复测执行失败");
    } finally {
      setRetestBusy(false);
    }
  };

  const handleDeepenFinding = async (finding: Finding) => {
    setDeepening(true);
    try {
      const res = await api.post<{ task_id?: number }>(
        `/findings/${finding.id}/deepen`,
        { note: retestNote.trim() }
      );
      const tid = res?.task_id ?? finding.task_id;
      notify(
        "success",
        tid ? `已派发漏洞 #${finding.id} 至任务 #${tid} 续跑深挖` : "已派发深挖任务"
      );
      onRefreshGlobal();
      if (tid && onJumpTask) onJumpTask(tid);
    } catch (err) {
      notify(
        "error",
        err instanceof Error ? err.message : "在任务中续跑深挖失败"
      );
    } finally {
      setDeepening(false);
    }
  };

  const handleGenerateFindingReport = async (findingId: number) => {
    setFindingReportBusy(true);
    try {
      const res = await api.post<{ report_md: string }>(
        `/findings/${findingId}/report`,
        {}
      );
      const md = res.report_md || "";
      setFindingReportMdOverride((prev) => ({ ...prev, [findingId]: md }));
      queryClient.setQueryData<Finding | null>(
        qk.findingDetail(findingId),
        (prev) => (prev ? { ...prev, report_md: md } : prev)
      );
      notify("success", "已生成单漏洞详细 Markdown 报告");
      void queryClient.invalidateQueries({ queryKey: qk.findings });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "生成详报失败");
    } finally {
      setFindingReportBusy(false);
    }
  };

  const handleExportFindings = async (
    format: "sarif" | "html" | "markdown" | "json"
  ) => {
    setExportOpen(false);
    try {
      const ext =
        format === "markdown"
          ? "md"
          : format === "sarif"
          ? "sarif.json"
          : format;
      await downloadBlob(
        `/findings/export?format=${format}`,
        `safeguard-findings.${ext}`
      );
      notify("success", `已导出 ${format.toUpperCase()} 报告`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "导出失败");
    }
  };

  const handleTriggerFindingChat = async (picked: Finding[]) => {
    if (!onStartFindingConversation || picked.length === 0) return;
    setStartingChatBusy(true);
    try {
      await onStartFindingConversation(
        picked.map((f) => f.id),
        {
          title: buildFindingSessionTitle(picked),
          agentKey: chatAgentKey || "dispatcher",
        }
      );
      setCheckedFindingIds(new Set());
    } finally {
      setStartingChatBusy(false);
    }
  };

  const handleOpenGenerateModal = async () => {
    setGenOpen(true);
    setGenTaskId("");
    setGenTitle("");
    try {
      const res = await api.get<{ items: Task[] }>("/tasks?limit=30");
      setTasks(res.items || []);
    } catch {
      setTasks([]);
    }
  };

  const handleGenerateReport = async (e: FormEvent) => {
    e.preventDefault();
    setGenBusy(true);
    try {
      const payload: {
        task_id?: number;
        title?: string;
        retest_candidates?: boolean;
        max_retests?: number;
      } = { retest_candidates: retestCandidates };
      if (retestCandidates) payload.max_retests = 3;
      if (genTaskId.trim()) payload.task_id = Number(genTaskId);
      if (genTitle.trim()) payload.title = genTitle.trim();
      const created = await generateReportAsync(payload);
      notify("success", `已生成人话简报「${created.title}」`);
      setGenOpen(false);
      await queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
      selectReport(created.id);
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "生成简报失败");
    } finally {
      setGenBusy(false);
    }
  };

  const handleRefreshSelectedReportWithRetest = async (
    report: ActionReport
  ) => {
    setRefreshReportBusy(true);
    try {
      const payload: {
        task_id?: number;
        title?: string;
        retest_candidates: boolean;
        max_retests: number;
      } = { retest_candidates: true, max_retests: 3 };
      if (report.task_id) payload.task_id = report.task_id;
      if (report.title) payload.title = report.title;
      const created = await generateReportAsync(payload);
      await queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
      selectReport(created.id);
      onRefreshGlobal();
      notify("success", `已完成复测并生成最新明文简报「${created.title}」`);
    } catch (err) {
      notify(
        "error",
        err instanceof Error ? err.message : "复测并刷新简报失败"
      );
    } finally {
      setRefreshReportBusy(false);
    }
  };

  const handleRetestLootItem = async (
    item: VerifiedLootItem,
    report: ActionReport
  ) => {
    if (!item.finding_id) {
      notify("error", "该战利品暂无关联漏洞 ID，无法单独复测");
      return;
    }
    setRetestingLootFid(item.finding_id);
    try {
      await retestFindingAsync(
        item.finding_id,
        "从人话简报明文战利品区发起实测复验，确认当前是否可用并输出明文结果"
      );
      const updated = await api.post<ActionReport>(
        `/reports/${report.id}/sync`,
        {}
      );
      await queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
      selectReport(updated.id);
      onRefreshGlobal();
      notify("success", `已完成 #${item.finding_id} 实测复验并同步简报 v${updated.revision ?? 1}`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "实测复验失败");
    } finally {
      setRetestingLootFid(null);
    }
  };

  const handlePatchReportStatus = async (
    report: ActionReport,
    status: "unread" | "read" | "archived"
  ) => {
    try {
      await api.patch(`/reports/${report.id}`, { status });
      await queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
      onRefreshGlobal();
      notify(
        "success",
        status === "read"
          ? "已标记为已读"
          : status === "archived"
          ? "已归档"
          : "已标为未读"
      );
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新简报状态失败");
    }
  };

  const handleDeleteReport = async (id: number) => {
    try {
      await api.del(`/reports/${id}`);
      notify("success", "已删除简报");
      await queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除失败");
    }
  };

  const handleCopyMarkdown = async (md: string) => {
    try {
      await navigator.clipboard.writeText(md);
      setCopiedMd(true);
      setTimeout(() => setCopiedMd(false), 1800);
      notify("success", "已复制完整 Markdown 报告");
    } catch {
      notify("error", "剪贴板复制失败");
    }
  };

  const effectiveReportMd = selectedFinding
    ? findingReportMdOverride[selectedFinding.id] ??
      selectedFindingDetail?.report_md ??
      selectedFinding.report_md ??
      ""
    : "";

  useEffect(() => {
    if (tab !== "plain" || !selectedReportId) return;
    const rpt = reports.find((r) => r.id === selectedReportId);
    if (!rpt || rpt.status !== "unread") return;
    const timer = window.setTimeout(() => {
      void api
        .patch(`/reports/${selectedReportId}`, { status: "read" })
        .then(() => {
          void queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
          onRefreshGlobal();
        })
        .catch(() => {});
    }, 1200);
    return () => window.clearTimeout(timer);
  }, [tab, selectedReportId, reports, onRefreshGlobal]);

  return (
    <div className="flex-1 min-h-0 flex flex-col overflow-hidden bg-surface">
      {/* Bar 1: Compact Flush Header */}
      <header className="h-12 px-4 border-b border-hairline bg-surface flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-2.5 min-w-0">
          <SegmentedControl
            size="sm"
            value={tab}
            onChange={(next) => setParams({ tab: next, id: null })}
            ariaLabel="战果与简报视图切换"
            options={[
              {
                value: "findings",
                label: "战果与漏洞",
                count: findings.length,
                icon: <Bug className="w-3.5 h-3.5" />,
              },
              {
                value: "plain",
                label: "战利品简报",
                count: counts.total,
                icon: <FileText className="w-3.5 h-3.5" />,
              },
            ]}
          />
          {counts.unread > 0 && (
            <span className="hidden sm:inline-flex px-2 py-0.5 text-[11px] font-mono font-semibold rounded-md bg-rose-500/12 text-rose-700 dark:text-rose-300 border border-rose-500/30">
              {counts.unread} 未读
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {tab === "findings" && (
            <>
              <input
                type="search"
                className="sg-input h-8 text-xs py-0 px-2.5 w-40 sm:w-56"
                placeholder="搜索 #ID / 多关键词(空格=且) / 域名..."
                value={findingSearch}
                onChange={(e) => setFindingSearch(e.target.value)}
              />

              <FunnelControlPopover
                funnel={funnelStats}
                onSweepCompleted={handleRefreshActive}
              />

              <Popover open={exportOpen} onOpenChange={setExportOpen}>
                <PopoverTrigger asChild>
                  <button
                    type="button"
                    className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                  >
                    <Download className="w-3.5 h-3.5" />
                    <span className="hidden sm:inline">导出</span>
                    <ChevronDown className="w-3 h-3 text-ink-muted" />
                  </button>
                </PopoverTrigger>
                <PopoverContent className="w-40 p-1 space-y-0.5">
                  {(
                    [
                      { fmt: "sarif", label: "导出 SARIF" },
                      { fmt: "html", label: "导出 HTML" },
                      { fmt: "markdown", label: "导出 Markdown" },
                      { fmt: "json", label: "导出 JSON" },
                    ] as const
                  ).map((item) => (
                    <button
                      key={item.fmt}
                      type="button"
                      onClick={() => void handleExportFindings(item.fmt)}
                      className="w-full px-2.5 py-1.5 rounded-md text-left text-xs text-ink-primary hover:bg-subtle transition-colors"
                    >
                      {item.label}
                    </button>
                  ))}
                </PopoverContent>
              </Popover>
            </>
          )}

          {tab === "plain" && (
            <button
              type="button"
              onClick={() => void handleOpenGenerateModal()}
              className="sg-btn-primary h-8 text-xs px-3 py-0"
            >
              <FilePlus2 className="w-3.5 h-3.5" />
              <span>生成简报</span>
            </button>
          )}

          <button
            type="button"
            onClick={handleRefreshActive}
            className="sg-btn-secondary h-8 w-8 p-0"
            title="刷新数据"
            aria-label="刷新数据"
          >
            <RefreshCw
              className={`w-3.5 h-3.5 ${
                findingsQuery.isFetching || reportsQuery.isFetching
                  ? "animate-spin"
                  : ""
              }`}
            />
          </button>
        </div>
      </header>

      {/* Bar 2: Single-Row Sort + Facet Filter Bar (Findings Tab) */}
      {tab === "findings" && (
        <FindingsFilterBar
          filters={advancedFilters}
          sortKey={sortKey}
          sortDir={sortDir}
          groupBy={groupBy}
          funnelCounts={funnelCounts}
          facetCounts={facetCounts}
          taskTitleMap={taskTitleMap}
          onFiltersChange={handleFiltersChange}
          onSortChange={(nextSort) =>
            setParam("sort", nextSort === "smart" ? null : nextSort, {
              replace: true,
            })
          }
          onSortDirToggle={() =>
            setParam("dir", sortDir === "desc" ? "asc" : null, {
              replace: true,
            })
          }
          onGroupByChange={(nextGroup) =>
            setParam("group", nextGroup === "none" ? null : nextGroup, {
              replace: true,
            })
          }
          onApplyPreset={handleApplyPreset}
          onResetAll={handleResetAllFilters}
        />
      )}

      {/* Split Panes (100% Remaining Height, Zero Nested Window Scroll) */}
      {tab === "findings" ? (
        <>
          <div className="flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-12 lg:divide-x lg:divide-hairline overflow-hidden">
            <FindingsInboxList
              groups={groupedFindings}
              totalFilteredCount={sortedFindings.length}
              totalAllCount={findings.length}
              loading={findingsQuery.isLoading}
              selectedFindingId={selectedFindingId}
              checkedFindingIds={checkedFindingIds}
              visibleCap={visibleFindingCap}
              sortKey={sortKey}
              sortDir={sortDir}
              groupBy={groupBy}
              taskTitleMap={taskTitleMap}
              onSelectFinding={selectFinding}
              onToggleChecked={(fid) =>
                setCheckedFindingIds((prev) => {
                  const next = new Set(prev);
                  if (next.has(fid)) next.delete(fid);
                  else next.add(fid);
                  return next;
                })
              }
              onToggleBatch20={() => {
                const slice = sortedFindings.slice(0, 20);
                const allIn = slice.every((f) => checkedFindingIds.has(f.id));
                if (allIn || checkedFindingIds.size > 0) {
                  setCheckedFindingIds(new Set());
                } else {
                  setCheckedFindingIds(new Set(slice.map((f) => f.id)));
                }
              }}
              onLoadMore={() => setVisibleFindingCap((n) => n + 100)}
              onStartSingleFindingChat={
                onStartFindingConversation
                  ? (f) => void handleTriggerFindingChat([f])
                  : undefined
              }
            />

            <FindingDetailPane
              selectedFinding={selectedFinding}
              selectedFindingDetail={selectedFindingDetail}
              loadingDetail={findingDetailQuery.isFetching}
              retests={retests}
              retestNote={retestNote}
              onRetestNoteChange={setRetestNote}
              verifyingId={verifyingId}
              retestBusy={retestBusy}
              deepening={deepening}
              findingReportMd={effectiveReportMd}
              findingReportBusy={findingReportBusy}
              copiedKey={lootCopiedKey}
              confirmDeleteId={confirmDeleteFindingId}
              onSetConfirmDeleteId={setConfirmDeleteFindingId}
              onStartChat={
                onStartFindingConversation
                  ? (f) => void handleTriggerFindingChat([f])
                  : undefined
              }
              onStage2Verify={(fid) => void handleStage2Verify(fid)}
              onOpenPoc={handleOpenPoc}
              onDeepen={(f) => void handleDeepenFinding(f)}
              onPatchStatus={(fid, st) =>
                void handlePatchFindingStatus(fid, st)
              }
              onDelete={(fid) => void handleDeleteFinding(fid)}
              onCopySecret={(k, t) => void handleCopySecret(k, t)}
              onGenerateReport={(fid) =>
                void handleGenerateFindingReport(fid)
              }
              onRetest={(fid) => void handleRetestFinding(fid)}
            />
          </div>

          {/* Docked Bottom Multi-Select Bar (Never Covers Content) */}
          {onStartFindingConversation && checkedFindingIds.size > 0 && (
            <div className="shrink-0 border-t border-edge bg-elevated px-4 py-2.5 flex items-center justify-between gap-3 flex-wrap">
              <div className="flex items-center gap-2.5 min-w-0">
                <span className="inline-flex items-center justify-center w-6 h-6 rounded-full bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 font-mono text-xs font-bold shrink-0">
                  {checkedFindingIds.size}
                </span>
                <div className="min-w-0">
                  <span className="text-xs font-semibold text-ink-primary">
                    已选定 {checkedFindingIds.size} 条战果
                  </span>
                  <span className="hidden sm:inline text-[11px] text-ink-muted ml-2">
                    将携带完整证据、估值与验活工具开启专项 Agent 对话
                  </span>
                </div>
              </div>

              <div className="flex items-center gap-2 flex-wrap shrink-0">
                {enabledAgents.length > 0 && (
                  <select
                    value={chatAgentKey}
                    onChange={(e) => setChatAgentKey(e.target.value)}
                    aria-label="选择专项对话 Agent"
                    className="sg-input h-8 py-0 px-2 text-xs w-auto"
                  >
                    {enabledAgents.map((ag) => (
                      <option key={ag.key} value={ag.key}>
                        @{ag.name}
                      </option>
                    ))}
                  </select>
                )}
                <button
                  type="button"
                  onClick={() => setCheckedFindingIds(new Set())}
                  className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                >
                  <X className="w-3.5 h-3.5" />
                  <span>清空</span>
                </button>
                <button
                  type="button"
                  disabled={startingChatBusy}
                  onClick={() => {
                    const picked = findings.filter((f) =>
                      checkedFindingIds.has(f.id)
                    );
                    void handleTriggerFindingChat(picked);
                  }}
                  className="sg-btn-primary h-8 text-xs px-3 py-0"
                >
                  <MessageSquare className="w-3.5 h-3.5" />
                  <span>
                    {startingChatBusy
                      ? "创建会话中..."
                      : "针对选中战果开启对话 →"}
                  </span>
                </button>
              </div>
            </div>
          )}
        </>
      ) : (
        <PlainReportsWorkbench
          reports={reports}
          counts={counts}
          loading={reportsQuery.isLoading}
          statusFilter={reportStatusFilter}
          onStatusFilterChange={setReportStatusFilter}
          riskFilter={reportRiskFilter}
          onRiskFilterChange={setReportRiskFilter}
          selectedReportId={selectedReportId}
          onSelectReport={selectReport}
          refreshReportBusy={refreshReportBusy}
          retestingLootFid={retestingLootFid}
          startingChatBusy={startingChatBusy}
          copiedMd={copiedMd}
          lootCopiedKey={lootCopiedKey}
          onRefreshSelectedWithRetest={(r) =>
            void handleRefreshSelectedReportWithRetest(r)
          }
          onRetestLootItem={(it, r) => void handleRetestLootItem(it, r)}
          onPatchStatus={(r, st) => void handlePatchReportStatus(r, st)}
          onDeleteReport={(id) => void handleDeleteReport(id)}
          onCopyMarkdown={(md) => void handleCopyMarkdown(md)}
          onCopySecret={(k, v) => void handleCopySecret(k, v)}
          onJumpFinding={(fid) => setParams({ tab: "findings", id: fid })}
          onJumpTask={onJumpTask}
          onStartChat={
            onStartFindingConversation
              ? (fids, title, sourceReportId) =>
                  void onStartFindingConversation(fids, {
                    title,
                    agentKey: chatAgentKey || "dispatcher",
                    sourceReportId,
                  })
              : undefined
          }
        />
      )}

      <GenerateReportModal
        open={genOpen}
        onClose={() => setGenOpen(false)}
        tasks={tasks}
        genTaskId={genTaskId}
        onGenTaskIdChange={setGenTaskId}
        genTitle={genTitle}
        onGenTitleChange={setGenTitle}
        retestCandidates={retestCandidates}
        onRetestCandidatesChange={setRetestCandidates}
        genBusy={genBusy}
        onSubmit={(e) => void handleGenerateReport(e)}
      />

      <FindingPocModal
        open={pocModalOpen}
        onClose={() => setPocModalOpen(false)}
        findingId={selectedFinding?.id ?? null}
        pocLang={pocLang}
        onLangChange={(lang) => {
          setPocLang(lang);
          if (selectedFinding) void loadPoc(selectedFinding.id, lang);
        }}
        pocScript={pocScript}
        pocBusy={pocBusy}
      />
    </div>
  );
}
