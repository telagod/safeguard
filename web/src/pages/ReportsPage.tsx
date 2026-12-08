import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import {
  Archive,
  ArrowRight,
  Bug,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ClipboardCopy,
  Download,
  FilePlus2,
  FileText,
  KeyRound,
  MessageSquare,
  Play,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Terminal,
  Trash2,
  X,
} from "lucide-react";
import { CodeBlock } from "../components/CodeBlock";
import { FunnelStrip } from "../components/FunnelStrip";
import { MarkdownContent } from "../components/MarkdownContent";
import { Modal } from "../components/Modal";
import { SkeletonList } from "../components/ui/Skeleton";
import { api, downloadBlob } from "../lib/api";
import {
  buildFindingSessionTitle,
  classifyFinding,
  distillKeySummary,
  extractKeyCredential,
  extractPrimaryHighlightChip,
  FINDING_CATEGORIES,
  FindingCategoryId,
  findingFunnelBucket,
  formatStageLabel,
  formatValuationDisplay,
  severityDotClass,
} from "../lib/findingTaxonomy";
import { formatDateTime, formatTimeAgo, RISK_BADGE } from "../lib/format";
import {
  ActionReport,
  AgentRecord,
  Finding,
  FindingRetest,
  FunnelStats,
  Task,
  VerificationOutcome,
  VerifiedLootItem,
} from "../types";

const LIVENESS_BADGE: Record<string, { label: string; cls: string }> = {
  live: {
    label: "LIVE 活体",
    cls: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/35",
  },
  exhausted: {
    label: "EXHAUSTED 无额",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30",
  },
  revoked: {
    label: "REVOKED 已吊销",
    cls: "bg-slate-500/10 text-slate-500 dark:text-slate-400 border-slate-500/25",
  },
  unreachable: {
    label: "UNREACHABLE 不可达",
    cls: "bg-slate-500/10 text-slate-500 dark:text-slate-400 border-slate-500/25",
  },
  unverified: {
    label: "待验证",
    cls: "bg-sky-500/10 text-sky-700 dark:text-sky-300 border-sky-500/25",
  },
};

type ReportsTab = "plain" | "findings";

interface ReportsResp {
  items: ActionReport[];
  counts: {
    total: number;
    unread: number;
    read: number;
    archived: number;
  };
}

const LOOT_STATUS_META: Record<string, { label: string; cls: string }> = {
  retest_verified: {
    label: "已复测可用",
    cls: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/35",
  },
  observed_usable: {
    label: "实测可用",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/35",
  },
  invalid: {
    label: "已失效",
    cls: "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/35",
  },
  unverified: {
    label: "待复测",
    cls: "bg-[#EEEAE0] text-[#4E4A42] dark:bg-[#24221F] dark:text-[#C5BEB2] border-slate-300 dark:border-slate-700",
  },
};

const VERDICT_META: Record<string, { label: string; cls: string }> = {
  reproducible: {
    label: "复测可用",
    cls: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/35",
  },
  fixed: {
    label: "已修复",
    cls: "bg-[#EEEAE0] text-[#4E4A42] dark:bg-[#24221F] dark:text-[#C5BEB2] border-slate-300 dark:border-slate-700",
  },
  inconclusive: {
    label: "待确认",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/35",
  },
};

function hasRetestEvidence(ev: unknown): boolean {
  if (ev === undefined || ev === null) return false;
  if (typeof ev === "string") return ev.trim().length > 0;
  if (typeof ev === "object") return Object.keys(ev as Record<string, unknown>).length > 0;
  return true;
}

const REPORT_STATUS_META: Record<string, { label: string; cls: string }> = {
  unread: {
    label: "未读",
    cls: "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] border-[#1A1917] dark:border-[#F3EFE6]",
  },
  read: {
    label: "已读",
    cls: "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300 border-slate-200 dark:border-slate-700",
  },
  archived: {
    label: "已归档",
    cls: "bg-zinc-100 text-zinc-600 dark:bg-zinc-800/80 dark:text-zinc-400 border-zinc-200 dark:border-zinc-700",
  },
};

function parseHowToSegments(text: string): Array<{ kind: "text" | "code"; value: string; lang?: string }> {
  if (!text) return [];
  const parts: Array<{ kind: "text" | "code"; value: string; lang?: string }> = [];
  const regex = /```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g;
  let lastIndex = 0;
  let m: RegExpExecArray | null;
  while ((m = regex.exec(text)) !== null) {
    if (m.index > lastIndex) {
      const pre = text.slice(lastIndex, m.index).trim();
      if (pre) parts.push({ kind: "text", value: pre });
    }
    const code = m[2].trim();
    if (code) parts.push({ kind: "code", value: code, lang: m[1] || undefined });
    lastIndex = regex.lastIndex;
  }
  if (lastIndex < text.length) {
    const rest = text.slice(lastIndex).trim();
    if (rest) parts.push({ kind: "text", value: rest });
  }
  return parts;
}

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
    opts?: { title?: string; agentKey?: string }
  ) => Promise<void> | void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [tab, setTab] = useState<ReportsTab>("findings");

  // Plain-language reports state
  const [reports, setReports] = useState<ActionReport[]>([]);
  const [counts, setCounts] = useState({ total: 0, unread: 0, read: 0, archived: 0 });
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [riskFilter, setRiskFilter] = useState<string>("all");
  const [selectedReportId, setSelectedReportId] = useState<number | null>(null);
  const [loadingReports, setLoadingReports] = useState(false);
  const [copiedMd, setCopiedMd] = useState(false);
  const [confirmDeleteReportId, setConfirmDeleteReportId] = useState<number | null>(null);

  // Plaintext loot & retest refresh state
  const [retestCandidates, setRetestCandidates] = useState(true);
  const [refreshReportBusy, setRefreshReportBusy] = useState(false);
  const [lootCopiedKey, setLootCopiedKey] = useState<string | null>(null);
  const [retestingLootFid, setRetestingLootFid] = useState<number | null>(null);

  // Generate report modal
  const [genOpen, setGenOpen] = useState(false);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [genTaskId, setGenTaskId] = useState<string>("");
  const [genTitle, setGenTitle] = useState<string>("");
  const [genBusy, setGenBusy] = useState(false);

  // Findings & Retest state
  const [findings, setFindings] = useState<Finding[]>([]);
  const [funnelStats, setFunnelStats] = useState<FunnelStats | null>(null);
  const [loadingFindings, setLoadingFindings] = useState(false);
  const [verifyingId, setVerifyingId] = useState<number | null>(null);
  const [findingFilter, setFindingFilter] = useState<string>("all");
  const [findingStatusFilter, setFindingStatusFilter] = useState<string>("all");
  const [findingLivenessFilter, setFindingLivenessFilter] = useState<
    "active" | "live" | "review" | "dead" | "all"
  >("active");
  const [findingCategoryFilter, setFindingCategoryFilter] = useState<
    "all" | FindingCategoryId
  >("all");
  const [findingSearch, setFindingSearch] = useState<string>("");
  const [visibleFindingCap, setVisibleFindingCap] = useState<number>(80);
  const [checkedFindingIds, setCheckedFindingIds] = useState<Set<number>>(new Set());
  const [chatAgentKey, setChatAgentKey] = useState<string>("dispatcher");
  const [startingChatBusy, setStartingChatBusy] = useState<boolean>(false);
  const [selectedFindingId, setSelectedFindingId] = useState<number | null>(null);
  const [selectedFindingDetail, setSelectedFindingDetail] = useState<Finding | null>(null);
  const [loadingFindingDetail, setLoadingFindingDetail] = useState(false);
  const [retests, setRetests] = useState<FindingRetest[]>([]);
  const [retestNote, setRetestNote] = useState("");
  const [retestBusy, setRetestBusy] = useState(false);
  const [deepening, setDeepening] = useState(false);
  const [findingReportMd, setFindingReportMd] = useState<string>("");
  const [findingReportBusy, setFindingReportBusy] = useState(false);
  const [confirmDeleteFindingId, setConfirmDeleteFindingId] = useState<number | null>(null);
  const [evidenceExpanded, setEvidenceExpanded] = useState(false);
  const [retestsExpanded, setRetestsExpanded] = useState(false);
  const [allPermsExpanded, setAllPermsExpanded] = useState(false);

  // PoC Modal
  const [pocModalOpen, setPocModalOpen] = useState(false);
  const [pocLang, setPocLang] = useState<"curl" | "python">("curl");
  const [pocScript, setPocScript] = useState("");
  const [pocBusy, setPocBusy] = useState(false);

  const loadReports = useCallback(async () => {
    setLoadingReports(true);
    try {
      const qs = new URLSearchParams({ limit: "100" });
      if (statusFilter !== "all") qs.set("status", statusFilter);
      if (riskFilter !== "all") qs.set("risk_level", riskFilter);
      const res = await api.get<ReportsResp>(`/reports?${qs.toString()}`);
      setReports(res.items || []);
      if (res.counts) setCounts(res.counts);
      setSelectedReportId((prev) => {
        if (prev && res.items.some((r) => r.id === prev)) return prev;
        return res.items[0]?.id ?? null;
      });
    } catch (e) {
      notify("error", e instanceof Error ? e.message : "加载简报失败");
    } finally {
      setLoadingReports(false);
    }
  }, [statusFilter, riskFilter, notify]);

  const loadFindings = useCallback(async () => {
    setLoadingFindings(true);
    try {
      const [res, fStats] = await Promise.all([
        api.get<{ items: Finding[] }>("/findings?brief=1&limit=1500"),
        api.get<FunnelStats>("/funnel/stats").catch(() => null),
      ]);
      const items = res.items || [];
      setFindings(items);
      if (fStats) setFunnelStats(fStats);
      setSelectedFindingId((prev) => {
        if (prev && items.some((f) => f.id === prev)) return prev;
        return items[0]?.id ?? null;
      });
    } catch (e) {
      notify("error", e instanceof Error ? e.message : "加载漏洞列表失败");
    } finally {
      setLoadingFindings(false);
    }
  }, [notify]);

  const handleStage2Verify = async (fid: number) => {
    setVerifyingId(fid);
    try {
      const res = await api.post<{ finding: Finding; outcome: VerificationOutcome }>(
        `/findings/${fid}/verify`,
        {}
      );
      setSelectedFindingDetail(res.finding);
      setFindings((prev) => prev.map((f) => (f.id === fid ? { ...f, ...res.finding } : f)));
      notify(
        "success",
        `Stage 2 验证完成：${res.outcome.liveness} / ${res.outcome.value_tier}${
          res.outcome.verifier_id ? ` (${res.outcome.verifier_id})` : ""
        }`
      );
      api
        .get<FunnelStats>("/funnel/stats")
        .then((s) => setFunnelStats(s))
        .catch(() => {});
    } catch (e) {
      notify("error", e instanceof Error ? e.message : "Stage 2 验证失败");
    } finally {
      setVerifyingId(null);
    }
  };

  useEffect(() => {
    loadReports();
    loadFindings();
  }, [loadReports, loadFindings]);

  const enabledAgents = useMemo(
    () => agents.filter((a) => a.enabled),
    [agents]
  );

  const selectedReport = useMemo(
    () => reports.find((r) => r.id === selectedReportId) || null,
    [reports, selectedReportId]
  );

  // Pre-classify all findings once for instant faceted counting & filtering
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

  // Findings after funnel bucket filter (used to compute live category facet counts)
  const bucketFiltered = useMemo(() => {
    return classifiedFindings.filter((item) => {
      if (findingLivenessFilter === "active") return item.bucket !== "dead";
      if (findingLivenessFilter === "live") return item.bucket === "live";
      if (findingLivenessFilter === "review") return item.bucket === "review";
      if (findingLivenessFilter === "dead") return item.bucket === "dead";
      return true;
    });
  }, [classifiedFindings, findingLivenessFilter]);

  const categoryCounts = useMemo(() => {
    const map: Record<string, { total: number; live: number }> = {};
    for (const c of FINDING_CATEGORIES) {
      map[c.id] = { total: 0, live: 0 };
    }
    for (const item of bucketFiltered) {
      const slot = map[item.category.id];
      if (slot) {
        slot.total++;
        if (item.bucket === "live") slot.live++;
      }
    }
    return map;
  }, [bucketFiltered]);

  const filteredFindings = useMemo(() => {
    const kw = findingSearch.trim().toLowerCase();
    return bucketFiltered
      .filter((item) => {
        const f = item.finding;
        if (findingCategoryFilter !== "all" && item.category.id !== findingCategoryFilter) {
          return false;
        }
        if (findingFilter !== "all" && f.severity !== findingFilter) return false;
        if (findingStatusFilter !== "all" && f.status !== findingStatusFilter) return false;
        if (!kw) return true;
        return (
          `#${f.id}`.includes(kw) ||
          (f.title || "").toLowerCase().includes(kw) ||
          (f.vuln_type || "").toLowerCase().includes(kw) ||
          (f.summary || "").toLowerCase().includes(kw) ||
          (f.domain || "").toLowerCase().includes(kw) ||
          (f.verifier_id || "").toLowerCase().includes(kw) ||
          item.category.label.toLowerCase().includes(kw)
        );
      })
      .map((item) => item.finding);
  }, [bucketFiltered, findingCategoryFilter, findingFilter, findingStatusFilter, findingSearch]);

  useEffect(() => {
    setVisibleFindingCap(80);
  }, [findingCategoryFilter, findingLivenessFilter, findingFilter, findingStatusFilter, findingSearch]);

  const toggleFindingChecked = (fid: number) => {
    setCheckedFindingIds((prev) => {
      const next = new Set(prev);
      if (next.has(fid)) next.delete(fid);
      else next.add(fid);
      return next;
    });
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

  const handleStartChatWithChecked = async () => {
    const picked = findings.filter((f) => checkedFindingIds.has(f.id));
    await handleTriggerFindingChat(picked);
  };

  const selectedFinding = useMemo(
    () => findings.find((f) => f.id === selectedFindingId) || null,
    [findings, selectedFindingId]
  );

  const activeFinding = selectedFindingDetail ?? selectedFinding;

  useEffect(() => {
    if (!selectedFindingId) {
      setSelectedFindingDetail(null);
      setRetests([]);
      setFindingReportMd("");
      return;
    }
    let cancelled = false;
    setLoadingFindingDetail(true);
    setSelectedFindingDetail(null);
    setFindingReportMd("");
    setEvidenceExpanded(false);
    setRetestsExpanded(false);
    setAllPermsExpanded(false);
    Promise.all([
      api.get<Finding>(`/findings/${selectedFindingId}`).catch(() => null),
      api
        .get<{ items: FindingRetest[] }>(`/findings/${selectedFindingId}/retests`)
        .then((res) => res.items || [])
        .catch(() => [] as FindingRetest[]),
    ])
      .then(([detail, rtItems]) => {
        if (cancelled) return;
        setSelectedFindingDetail(detail);
        setFindingReportMd(detail?.report_md || "");
        setRetests(rtItems);
      })
      .finally(() => {
        if (!cancelled) setLoadingFindingDetail(false);
      });
    return () => {
      cancelled = true;
    };
  }, [selectedFindingId]);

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
      } = {
        retest_candidates: retestCandidates,
      };
      if (retestCandidates) payload.max_retests = 3;
      if (genTaskId.trim()) payload.task_id = Number(genTaskId);
      if (genTitle.trim()) payload.title = genTitle.trim();
      const created = await api.post<ActionReport>("/reports/generate", payload);
      notify("success", `已生成人话简报「${created.title}」`);
      setGenOpen(false);
      await loadReports();
      setSelectedReportId(created.id);
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "生成简报失败");
    } finally {
      setGenBusy(false);
    }
  };

  const handleRefreshSelectedReportWithRetest = async (report: ActionReport) => {
    setRefreshReportBusy(true);
    try {
      const payload: {
        task_id?: number;
        title?: string;
        retest_candidates: boolean;
        max_retests: number;
      } = {
        retest_candidates: true,
        max_retests: 3,
      };
      if (report.task_id) payload.task_id = report.task_id;
      if (report.title) payload.title = report.title;
      const created = await api.post<ActionReport>("/reports/generate", payload);
      await loadReports();
      setSelectedReportId(created.id);
      onRefreshGlobal();
      notify("success", `已完成复测并生成最新明文简报「${created.title}」`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "复测并刷新简报失败");
    } finally {
      setRefreshReportBusy(false);
    }
  };

  const handleCopyPlainSecret = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setLootCopiedKey(key);
      setTimeout(() => setLootCopiedKey((prev) => (prev === key ? null : prev)), 1800);
      notify("success", "已复制明文战利品");
    } catch {
      notify("error", "剪贴板复制失败");
    }
  };

  const handleRetestLootItem = async (item: VerifiedLootItem, report: ActionReport) => {
    if (!item.finding_id) {
      notify("error", "该战利品暂无关联漏洞 ID，无法单独复测");
      return;
    }
    setRetestingLootFid(item.finding_id);
    try {
      await api.post(`/findings/${item.finding_id}/retests`, {
        note: "从人话简报明文战利品区发起实测复验，确认当前是否可用并输出明文结果",
      });
      const updated = await api.post<ActionReport>("/reports/generate", {
        task_id: report.task_id ?? undefined,
        title: report.title || undefined,
        retest_candidates: false,
      });
      await loadReports();
      setSelectedReportId(updated.id);
      onRefreshGlobal();
      notify("success", `已完成 #${item.finding_id} 实测复验并同步明文简报`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "实测复验失败");
    } finally {
      setRetestingLootFid(null);
    }
  };

  const handlePatchReportStatus = async (report: ActionReport, status: "unread" | "read" | "archived") => {
    try {
      await api.patch(`/reports/${report.id}`, { status });
      await loadReports();
      onRefreshGlobal();
      notify(
        "success",
        status === "read" ? "已标记为已读" : status === "archived" ? "已归档" : "已标为未读"
      );
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新简报状态失败");
    }
  };

  const handleDeleteReport = async (id: number) => {
    try {
      await api.del(`/reports/${id}`);
      setConfirmDeleteReportId(null);
      notify("success", "已删除简报");
      await loadReports();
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

  const handlePatchFindingStatus = async (findingId: number, status: string) => {
    try {
      await api.patch(`/findings/${findingId}`, { status });
      notify("success", `漏洞状态已更新为 ${status}`);
      setSelectedFindingDetail((prev) => (prev && prev.id === findingId ? { ...prev, status } : prev));
      await loadFindings();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新状态失败");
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
      setPocScript(err instanceof Error ? `# 获取失败: ${err.message}` : "# 获取失败");
    } finally {
      setPocBusy(false);
    }
  };

  const handleOpenPoc = (findingId: number) => {
    setPocLang("curl");
    setPocModalOpen(true);
    loadPoc(findingId, "curl");
  };

  const handleRetestFinding = async (findingId: number) => {
    setRetestBusy(true);
    try {
      await api.post(`/findings/${findingId}/retests`, { note: retestNote.trim() });
      setRetestNote("");
      notify("success", "已完成复测并记录结果");
      const res = await api.get<{ items: FindingRetest[] }>(`/findings/${findingId}/retests`);
      setRetests(res.items || []);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "复测执行失败");
    } finally {
      setRetestBusy(false);
    }
  };

  const handleDeepenFinding = async (finding: Finding) => {
    setDeepening(true);
    try {
      const res = await api.post<{ task_id?: number }>(`/findings/${finding.id}/deepen`, {
        note: retestNote.trim(),
      });
      const tid = res?.task_id ?? finding.task_id;
      notify("success", tid ? `已派发漏洞 #${finding.id} 至任务 #${tid} 续跑深挖` : "已派发深挖任务");
      onRefreshGlobal();
      if (tid && onJumpTask) {
        onJumpTask(tid);
      }
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "在任务中续跑深挖失败");
    } finally {
      setDeepening(false);
    }
  };

  const handleGenerateFindingReport = async (findingId: number) => {
    setFindingReportBusy(true);
    try {
      const res = await api.post<{ report_md: string }>(`/findings/${findingId}/report`, {});
      const md = res.report_md || "";
      setFindingReportMd(md);
      setSelectedFindingDetail((prev) => (prev && prev.id === findingId ? { ...prev, report_md: md } : prev));
      notify("success", "已生成单漏洞详细 Markdown 报告");
      await loadFindings();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "生成详报失败");
    } finally {
      setFindingReportBusy(false);
    }
  };

  const handleDeleteFinding = async (findingId: number) => {
    try {
      await api.del(`/findings/${findingId}`);
      setConfirmDeleteFindingId(null);
      notify("success", "已删除漏洞记录");
      await loadFindings();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除失败");
    }
  };

  const handleExportFindings = async (format: "sarif" | "html" | "markdown" | "json") => {
    try {
      const ext = format === "markdown" ? "md" : format === "sarif" ? "sarif.json" : format;
      await downloadBlob(`/findings/export?format=${format}`, `safeguard-findings.${ext}`);
      notify("success", `已导出 ${format.toUpperCase()} 报告`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "导出失败");
    }
  };

  const howToSegments = useMemo(
    () => (selectedReport ? parseHowToSegments(selectedReport.how_to_use) : []),
    [selectedReport]
  );

  return (
    <div className="space-y-5 min-w-0">
      {/* Compact Header & Segmented Tabs */}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="min-w-0">
          <div className="sg-kicker">FINDINGS & VERIFIED LOOT</div>
          <div className="flex items-center gap-2.5 flex-wrap mt-0.5">
            <h1 className="text-[20px] sm:text-[22px] font-semibold tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC]">
              战果与漏洞中心
            </h1>
            {counts.unread > 0 && (
              <span className="px-2 py-0.5 text-[11px] font-mono font-semibold rounded-md bg-rose-500/12 text-rose-700 dark:text-rose-300 border border-rose-500/30">
                {counts.unread} 未读
              </span>
            )}
          </div>
        </div>

        <div className="flex items-center gap-2 flex-wrap">
          <div className="inline-flex rounded-lg bg-[var(--bg-subtle)] p-0.5 border border-[var(--border-hairline)]">
            <button
              type="button"
              onClick={() => setTab("findings")}
              className={`px-3 py-1 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors ${
                tab === "findings"
                  ? "bg-[var(--bg-surface)] text-slate-900 dark:text-[#F3F1EC] shadow-sm"
                  : "text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
              }`}
            >
              <Bug className="w-3.5 h-3.5" />
              <span>战果与漏洞分类 ({findings.length})</span>
            </button>
            <button
              type="button"
              onClick={() => setTab("plain")}
              className={`px-3 py-1 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors ${
                tab === "plain"
                  ? "bg-[var(--bg-surface)] text-slate-900 dark:text-[#F3F1EC] shadow-sm"
                  : "text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
              }`}
            >
              <FileText className="w-3.5 h-3.5" />
              <span>战利品简报 ({counts.total})</span>
            </button>
          </div>

          {tab === "plain" && (
            <button
              type="button"
              onClick={handleOpenGenerateModal}
              className="sg-btn-primary text-xs px-3 py-1.5"
            >
              <FilePlus2 className="w-3.5 h-3.5" />
              <span>生成简报</span>
            </button>
          )}
        </div>
      </div>

      {/* Primary Tab: Plain Action Reports (Unified Equal-Height Split Shell) */}
      {tab === "plain" && (
        <div className="sg-card overflow-hidden min-w-0">
          <div className="grid grid-cols-1 lg:grid-cols-12 lg:divide-x lg:divide-[var(--border-hairline)] lg:h-[calc(100vh-220px)] lg:min-h-[580px] min-w-0">
            {/* Left Report List */}
            <div className="lg:col-span-4 flex flex-col min-w-0 lg:h-full overflow-hidden border-b lg:border-b-0 border-[var(--border-hairline)]">
              <div className="h-11 px-3.5 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/35 flex items-center justify-between gap-2 shrink-0">
                <div className="flex items-center gap-1 overflow-x-auto">
                  {[
                    { key: "all", label: `全部 ${counts.total}` },
                    { key: "unread", label: `未读 ${counts.unread}` },
                    { key: "read", label: `已读 ${counts.read}` },
                    { key: "archived", label: `归档 ${counts.archived}` },
                  ].map((s) => (
                    <button
                      key={s.key}
                      type="button"
                      onClick={() => setStatusFilter(s.key)}
                      className={`h-7 px-2 rounded-md text-xs font-medium whitespace-nowrap transition-colors ${
                        statusFilter === s.key
                          ? "bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F]"
                          : "text-slate-500 dark:text-slate-400 hover:bg-[var(--bg-surface)]"
                      }`}
                    >
                      {s.label}
                    </button>
                  ))}
                </div>
                <select
                  value={riskFilter}
                  onChange={(e) => setRiskFilter(e.target.value)}
                  className="sg-input h-7 py-0 px-2 text-xs w-auto shrink-0"
                  aria-label="按风险等级筛选"
                >
                  <option value="all">全部风险</option>
                  <option value="critical">严重</option>
                  <option value="high">高危</option>
                  <option value="medium">中危</option>
                  <option value="low">低危</option>
                  <option value="info">信息</option>
                </select>
              </div>

              <div className="flex-1 overflow-y-auto divide-y divide-[var(--border-hairline)] min-h-0">
                {loadingReports && reports.length === 0 ? (
                  <div className="p-3">
                    <SkeletonList rows={5} />
                  </div>
                ) : reports.length === 0 ? (
                  <div className="text-center py-14 px-4">
                    <FileText className="w-7 h-7 text-slate-300 dark:text-slate-600 mx-auto mb-2" />
                    <p className="text-xs text-slate-500 dark:text-slate-400">
                      暂无符合条件的人话简报。任务完成时会自动生成，也可点击右上角手动生成。
                    </p>
                  </div>
                ) : (
                  reports.map((r) => {
                    const active = r.id === selectedReportId;
                    const risk = RISK_BADGE[r.risk_level] || RISK_BADGE.info;
                    const st = REPORT_STATUS_META[r.status] || REPORT_STATUS_META.unread;
                    return (
                      <button
                        key={r.id}
                        type="button"
                        onClick={() => {
                          setSelectedReportId(r.id);
                          setConfirmDeleteReportId(null);
                        }}
                        className={`w-full text-left px-4 py-3 border-l-[3px] transition-colors ${
                          active
                            ? "border-l-[#141413] dark:border-l-[#F3F1EC] bg-[var(--bg-subtle)]/80"
                            : "border-l-transparent hover:bg-[var(--bg-subtle)]/45"
                        }`}
                      >
                        <div className="flex items-start justify-between gap-2">
                          <div className="flex items-center gap-1.5 min-w-0">
                            {r.status === "unread" && (
                              <span className="w-2 h-2 rounded-full bg-[#141413] dark:bg-[#F3F1EC] shrink-0" />
                            )}
                            <span className="font-semibold text-[13px] text-slate-900 dark:text-slate-100 truncate">
                              {r.title}
                            </span>
                          </div>
                          <span className={`px-1.5 py-0.5 text-[10.5px] rounded border shrink-0 ${risk.cls}`}>
                            {risk.label}
                          </span>
                        </div>

                        <p className="text-xs text-slate-500 dark:text-slate-400 line-clamp-2 mt-1">
                          {r.what_is_it}
                        </p>

                        <div className="flex items-center justify-between gap-2 mt-2 text-[11px] text-slate-400">
                          <div className="flex items-center gap-2 flex-wrap">
                            <span className={`px-1.5 py-0.5 rounded border ${st.cls}`}>{st.label}</span>
                            {Array.isArray(r.loot_items) && r.loot_items.length > 0 && (
                              <span className="px-1.5 py-0.5 rounded border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium">
                                战利品 {r.loot_items.length}
                              </span>
                            )}
                            <span>资产 {r.asset_count}</span>
                            <span>发现 {r.finding_count}</span>
                          </div>
                          <span className="shrink-0 tabular-nums">{formatTimeAgo(r.updated_at)}</span>
                        </div>
                      </button>
                    );
                  })
                )}
              </div>
            </div>

            {/* Right Plain-Language Reader */}
            <div className="lg:col-span-8 flex flex-col min-w-0 lg:h-full overflow-hidden">
              <div className="h-11 px-5 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/35 flex items-center justify-between gap-2 shrink-0 text-xs text-slate-500 dark:text-slate-400">
                {selectedReport ? (
                  <>
                    <div className="flex items-center gap-2 min-w-0 truncate">
                      <span
                        className={`px-1.5 py-0.5 text-[11px] font-medium rounded border whitespace-nowrap ${
                          (RISK_BADGE[selectedReport.risk_level] || RISK_BADGE.info).cls
                        }`}
                      >
                        {(RISK_BADGE[selectedReport.risk_level] || RISK_BADGE.info).label}
                      </span>
                      <span
                        className={`px-1.5 py-0.5 text-[11px] rounded border whitespace-nowrap ${
                          (REPORT_STATUS_META[selectedReport.status] || REPORT_STATUS_META.unread).cls
                        }`}
                      >
                        {(REPORT_STATUS_META[selectedReport.status] || REPORT_STATUS_META.unread).label}
                      </span>
                      {selectedReport.task_id ? (
                        <span className="font-mono whitespace-nowrap">
                          任务 #{selectedReport.task_id}
                        </span>
                      ) : null}
                      <span className="opacity-35">·</span>
                      <span className="whitespace-nowrap">资产 {selectedReport.asset_count}</span>
                      <span className="whitespace-nowrap">发现 {selectedReport.finding_count}</span>
                    </div>
                    <span className="text-[11px] text-slate-400 whitespace-nowrap shrink-0 tabular-nums">
                      更新于 {formatDateTime(selectedReport.updated_at)}
                    </span>
                  </>
                ) : (
                  <span>战利品简报详情</span>
                )}
              </div>

              <div className="flex-1 overflow-y-auto p-5 sm:p-6 min-h-0">
                {!selectedReport ? (
                  <div className="py-20 text-center text-slate-400 text-sm">
                    请在左侧选择一份人话简报查看详情
                  </div>
                ) : (
                  <div className="space-y-5 min-w-0">
                    {/* Report Title + Uniform h-8 Action Bar */}
                    <div className="flex flex-col gap-3 pb-4 border-b border-[var(--border-hairline)]">
                      <h2 className="text-[18px] font-semibold tracking-[-0.015em] text-slate-950 dark:text-[#F8F6F1] leading-snug break-words">
                        {selectedReport.title}
                      </h2>

                      <div className="flex items-center gap-2 flex-wrap">
                        {onStartFindingConversation &&
                          (() => {
                            const reportFindingIds = Array.from(
                              new Set(
                                (selectedReport.loot_items ?? [])
                                  .map((it) => it.finding_id)
                                  .filter((id): id is number => typeof id === "number" && id > 0)
                              )
                            );
                            if (reportFindingIds.length === 0) return null;
                            return (
                              <button
                                type="button"
                                disabled={startingChatBusy}
                                onClick={() =>
                                  void onStartFindingConversation(reportFindingIds, {
                                    title: `简报战果 · ${selectedReport.title.slice(0, 26)}`,
                                    agentKey: chatAgentKey || "dispatcher",
                                  })
                                }
                                className="sg-btn-primary h-8 text-xs px-3 py-0"
                              >
                                <MessageSquare className="w-3.5 h-3.5" />
                                <span>围绕 {reportFindingIds.length} 条战利品开启对话</span>
                              </button>
                            );
                          })()}
                        <button
                          type="button"
                          disabled={refreshReportBusy}
                          onClick={() => handleRefreshSelectedReportWithRetest(selectedReport)}
                          className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                        >
                          <RotateCcw className={`w-3.5 h-3.5 ${refreshReportBusy ? "animate-spin" : ""}`} />
                          <span>{refreshReportBusy ? "复测中..." : "复测并刷新简报"}</span>
                        </button>
                        {selectedReport.task_id && onJumpTask && (
                          <button
                            type="button"
                            onClick={() => onJumpTask(selectedReport.task_id!)}
                            className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                          >
                            <ArrowRight className="w-3.5 h-3.5" />
                            <span>打开任务续跑</span>
                          </button>
                        )}
                        {selectedReport.status !== "read" && (
                          <button
                            type="button"
                            onClick={() => handlePatchReportStatus(selectedReport, "read")}
                            className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                          >
                            <CheckCircle2 className="w-3.5 h-3.5 text-emerald-500" />
                            <span>标为已读</span>
                          </button>
                        )}
                        {selectedReport.status !== "archived" && (
                          <button
                            type="button"
                            onClick={() => handlePatchReportStatus(selectedReport, "archived")}
                            className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                          >
                            <Archive className="w-3.5 h-3.5" />
                            <span>归档</span>
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => handleCopyMarkdown(selectedReport.markdown)}
                          className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                        >
                          {copiedMd ? (
                            <Check className="w-3.5 h-3.5 text-emerald-500" />
                          ) : (
                            <ClipboardCopy className="w-3.5 h-3.5" />
                          )}
                          <span>{copiedMd ? "已复制" : "复制 Markdown"}</span>
                        </button>

                        {confirmDeleteReportId === selectedReport.id ? (
                          <div className="inline-flex items-center gap-1 ml-auto">
                            <button
                              type="button"
                              onClick={() => handleDeleteReport(selectedReport.id)}
                              className="sg-btn-danger h-8 text-xs px-2.5 py-0"
                            >
                              确认删除
                            </button>
                            <button
                              type="button"
                              onClick={() => setConfirmDeleteReportId(null)}
                              className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                            >
                              取消
                            </button>
                          </div>
                        ) : (
                          <button
                            type="button"
                            onClick={() => setConfirmDeleteReportId(selectedReport.id)}
                            className="ml-auto inline-flex items-center justify-center h-8 w-8 rounded-lg border border-[var(--border-hairline)] text-slate-400 hover:text-rose-600 hover:border-rose-500/35 hover:bg-rose-500/10 transition-colors"
                            aria-label="删除简报"
                            title="删除简报"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        )}
                      </div>
                    </div>

                {/* Section 0: Verified Plaintext Loot */}
                <section className="rounded-xl border border-[#D9D2C4] dark:border-[#34302A] bg-[#FAF8F4] dark:bg-[#191815] p-4 space-y-3">
                  <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
                    <div className="flex items-center gap-2 flex-wrap">
                      <ShieldCheck className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
                      <span className="text-xs font-bold uppercase tracking-wider text-slate-900 dark:text-[#F3EFE6]">
                        复测可用战利品（明文直出）
                      </span>
                      <span className="px-2 py-0.5 text-[11px] font-mono rounded-full bg-[#EEEAE0] text-[#1A1917] dark:bg-[#24221F] dark:text-[#F3EFE6] border border-[#D9D2C4] dark:border-[#34302A]">
                        {(selectedReport.loot_items ?? []).length} 项
                      </span>
                    </div>
                    <span className="text-[11px] text-slate-500 dark:text-slate-400">
                      凭据 / Token / 接口载荷默认完整明文直出，不掩码截断
                    </span>
                  </div>

                  {(selectedReport.loot_items ?? []).length === 0 ? (
                    <div className="rounded-lg border border-dashed border-[#D9D2C4] dark:border-[#34302A] bg-[#F6F3EC] dark:bg-[#141311] p-3.5 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                      <p className="text-xs text-slate-600 dark:text-slate-300 leading-relaxed">
                        当前简报暂无结构化明文战利品（可能尚无确认凭据，或为旧版简报）。可点击右侧按钮实测复验 Top 候选漏洞并提取明文战利品。
                      </p>
                      <button
                        type="button"
                        disabled={refreshReportBusy}
                        onClick={() => handleRefreshSelectedReportWithRetest(selectedReport)}
                        className="sg-btn-primary text-xs px-3 py-1.5 shrink-0"
                      >
                        <RotateCcw className={`w-3.5 h-3.5 ${refreshReportBusy ? "animate-spin" : ""}`} />
                        <span>{refreshReportBusy ? "实测复验中..." : "复测候选并生成明文战利品简报"}</span>
                      </button>
                    </div>
                  ) : (
                    <div className="space-y-3">
                      {(selectedReport.loot_items ?? []).map((item, idx) => {
                        const stMeta = LOOT_STATUS_META[item.verify_status] || LOOT_STATUS_META.unverified;
                        const copyKey = `${selectedReport.id}-${item.finding_id ?? idx}-${idx}`;
                        const isCopied = lootCopiedKey === copyKey;
                        const isRetesting =
                          item.finding_id !== null &&
                          item.finding_id !== undefined &&
                          retestingLootFid === item.finding_id;
                        return (
                          <div
                            key={copyKey}
                            className="rounded-xl border border-[#DCD5C7] dark:border-[#302D27] bg-[#FCFBF8] dark:bg-[#141311] p-3.5 space-y-2.5"
                          >
                            <div className="flex flex-col gap-2.5">
                              <div className="min-w-0 space-y-1">
                                <div className="flex items-center gap-1.5 flex-wrap">
                                  <span className={`px-2 py-0.5 text-[11px] font-semibold rounded border whitespace-nowrap ${stMeta.cls}`}>
                                    {stMeta.label}
                                  </span>
                                  {item.kind && (
                                    <span className="px-1.5 py-0.5 text-[11px] font-mono rounded bg-[#EEEAE0] text-[#3B3831] dark:bg-[#24221F] dark:text-[#D5CFC4] whitespace-nowrap">
                                      {item.kind}
                                    </span>
                                  )}
                                  {item.finding_id ? (
                                    <button
                                      type="button"
                                      onClick={() => {
                                        setTab("findings");
                                        setSelectedFindingId(item.finding_id);
                                      }}
                                      className="px-1.5 py-0.5 text-[11px] font-mono rounded border border-[#D9D2C4] dark:border-[#34302A] text-slate-600 dark:text-slate-300 hover:bg-[#EEEAE0] dark:hover:bg-[#24221F] whitespace-nowrap"
                                    >
                                      #{item.finding_id}
                                    </button>
                                  ) : null}
                                  <span className="font-semibold text-sm text-slate-900 dark:text-[#F3EFE6] break-words">
                                    {item.title || "已验证战利品"}
                                  </span>
                                </div>
                                {item.target && (
                                  <div className="text-xs font-mono text-slate-500 dark:text-slate-400 break-all">
                                    目标：{item.target}
                                  </div>
                                )}
                              </div>

                              <div className="flex items-center gap-1.5 flex-wrap">
                                {item.finding_id && onStartFindingConversation ? (
                                  <button
                                    type="button"
                                    disabled={startingChatBusy}
                                    onClick={() =>
                                      void onStartFindingConversation([item.finding_id!], {
                                        title: `战果深挖 · #${item.finding_id} ${(item.title || "战利品").slice(0, 26)}`,
                                        agentKey: chatAgentKey || "dispatcher",
                                      })
                                    }
                                    className="sg-btn-primary text-xs px-2.5 py-1"
                                  >
                                    <MessageSquare className="w-3 h-3" />
                                    <span>围绕此战果对话</span>
                                  </button>
                                ) : null}
                                {item.finding_id ? (
                                  <button
                                    type="button"
                                    disabled={isRetesting}
                                    onClick={() => handleRetestLootItem(item, selectedReport)}
                                    className="sg-btn-secondary text-xs px-2.5 py-1"
                                  >
                                    <RotateCcw className={`w-3 h-3 ${isRetesting ? "animate-spin" : ""}`} />
                                    <span>{isRetesting ? "复验中..." : "立即实测复验"}</span>
                                  </button>
                                ) : null}
                                {selectedReport.task_id && onJumpTask && (
                                  <button
                                    type="button"
                                    onClick={() => onJumpTask(selectedReport.task_id!)}
                                    className="sg-btn-secondary text-xs px-2.5 py-1"
                                  >
                                    <ArrowRight className="w-3 h-3" />
                                    <span>回任务续跑</span>
                                  </button>
                                )}
                              </div>
                            </div>

                            {item.secret_plain && (
                              <div className="space-y-1">
                                <div className="flex items-center justify-between gap-2">
                                  <span className="inline-flex items-center gap-1 text-[11px] font-medium text-slate-600 dark:text-slate-300">
                                    <KeyRound className="w-3 h-3" />
                                    <span>明文凭据 / 核心载荷</span>
                                  </span>
                                  <button
                                    type="button"
                                    onClick={() => handleCopyPlainSecret(copyKey, item.secret_plain)}
                                    className="inline-flex items-center gap-1 px-2 py-0.5 text-[11px] rounded border border-[#D9D2C4] dark:border-[#34302A] bg-[#EEEAE0] dark:bg-[#24221F] text-slate-800 dark:text-[#F3EFE6] hover:opacity-90"
                                  >
                                    {isCopied ? (
                                      <Check className="w-3 h-3 text-emerald-600 dark:text-emerald-400" />
                                    ) : (
                                      <ClipboardCopy className="w-3 h-3" />
                                    )}
                                    <span>{isCopied ? "已复制" : "复制明文"}</span>
                                  </button>
                                </div>
                                <pre className="p-2.5 rounded-lg font-mono text-xs bg-[#161513] text-[#F2EFE9] border border-[#2C2924] whitespace-pre-wrap break-all select-all">
                                  {item.secret_plain}
                                </pre>
                              </div>
                            )}

                            {(item.capability || item.verify_proof) && (
                              <div className="grid grid-cols-1 gap-1.5 text-xs text-slate-700 dark:text-slate-300">
                                {item.capability && (
                                  <div className="break-words">
                                    <span className="font-semibold text-slate-900 dark:text-[#F3EFE6]">权限与能力：</span>
                                    {item.capability}
                                  </div>
                                )}
                                {item.verify_proof && (
                                  <div className="break-words">
                                    <span className="font-semibold text-slate-900 dark:text-[#F3EFE6]">实测证明：</span>
                                    <span className="font-mono text-[11px] whitespace-pre-wrap break-all">
                                      {item.verify_proof}
                                    </span>
                                  </div>
                                )}
                              </div>
                            )}

                            {item.verify_cmd && (
                              <CodeBlock code={item.verify_cmd} label="复测 / 利用命令" />
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}
                </section>

                {/* Section 1: Summary */}
                <section className="pt-4 border-t border-[var(--border-hairline)]">
                  <div className="flex items-center gap-1.5 sg-kicker mb-2">
                    <Sparkles className="w-3.5 h-3.5" />
                    <span>概述</span>
                  </div>
                  <p className="text-[13.5px] text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words">
                    {selectedReport.what_is_it || "暂无说明"}
                  </p>
                </section>

                {/* Section 2: Security Impact */}
                <section className="pt-4 border-t border-[var(--border-hairline)]">
                  <div className="flex items-center gap-1.5 sg-kicker text-amber-600 dark:text-amber-400 mb-2">
                    <ShieldAlert className="w-3.5 h-3.5" />
                    <span>安全影响与利用能力</span>
                  </div>
                  <p className="text-[13.5px] text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words">
                    {selectedReport.what_can_it_do || "暂无说明"}
                  </p>
                </section>

                {/* Section 3: Verification & Usage */}
                <section className="pt-4 border-t border-[var(--border-hairline)] space-y-3">
                  <div className="flex items-center gap-1.5 sg-kicker text-emerald-600 dark:text-emerald-400">
                    <Terminal className="w-3.5 h-3.5" />
                    <span>复现与验证步骤</span>
                  </div>
                  {howToSegments.length === 0 ? (
                    <p className="text-xs text-slate-500">暂无具体操作步骤</p>
                  ) : (
                    howToSegments.map((seg, idx) =>
                      seg.kind === "code" ? (
                        <CodeBlock key={idx} code={seg.value} label={seg.lang ? `命令 (${seg.lang})` : "验证命令"} />
                      ) : (
                        <p
                          key={idx}
                          className="text-[13.5px] text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words"
                        >
                          {seg.value}
                        </p>
                      )
                    )
                  )}
                </section>

                {/* Section 4: Next Steps */}
                <section className="pt-4 border-t border-[var(--border-hairline)]">
                  <div className="flex items-center gap-1.5 sg-kicker mb-2">
                    <Play className="w-3.5 h-3.5" />
                    <span>后续处置建议</span>
                  </div>
                  <p className="text-[13.5px] text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words">
                    {selectedReport.next_steps || "暂无进一步建议"}
                  </p>
                </section>
                  </div>
                )}
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Primary Tab: Fine-Grained Findings & Loot Classification (Single Unified Frame) */}
      {tab === "findings" && (
        <div className="space-y-4 min-w-0 pb-16">
          <FunnelStrip funnel={funnelStats} />

          {/* ONE Unified Workbench Card: Aligned Toolbar + Equal-Height Split Panes */}
          <div className="sg-card overflow-hidden min-w-0">
            {/* Toolbar Row 1: Quality Funnel Bucket Tabs + Search + Export (Uniform h-8) */}
            <div className="px-4 py-2.5 border-b border-[var(--border-hairline)] flex flex-col xl:flex-row xl:items-center xl:justify-between gap-2.5">
              <div className="inline-flex items-center gap-0.5 flex-wrap p-0.5 rounded-lg bg-[var(--bg-subtle)] border border-[var(--border-hairline)]">
                {(
                  [
                    { key: "active", label: "有效战果", count: funnelCounts.active, accent: "" },
                    {
                      key: "live",
                      label: "实测活体 LIVE",
                      count: funnelCounts.live,
                      accent: "text-emerald-700 dark:text-emerald-300",
                    },
                    { key: "review", label: "待复核候选", count: funnelCounts.review, accent: "" },
                    { key: "dead", label: "已过滤死链/无额", count: funnelCounts.dead, accent: "" },
                    { key: "all", label: "全部记录", count: funnelCounts.all, accent: "" },
                  ] as const
                ).map((b) => {
                  const active = findingLivenessFilter === b.key;
                  return (
                    <button
                      key={b.key}
                      type="button"
                      onClick={() => setFindingLivenessFilter(b.key)}
                      className={`h-7 px-2.5 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors whitespace-nowrap ${
                        active
                          ? "bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F] shadow-sm"
                          : `text-slate-600 dark:text-slate-300 hover:bg-[var(--bg-surface)]/70 ${b.accent}`
                      }`}
                    >
                      <span>{b.label}</span>
                      <span
                        className={`font-mono text-[10.5px] tabular-nums ${
                          active ? "opacity-80" : "text-slate-400"
                        }`}
                      >
                        {b.count}
                      </span>
                    </button>
                  );
                })}
              </div>

              <div className="flex items-center gap-1.5 flex-wrap">
                <input
                  type="search"
                  className="sg-input h-8 text-xs py-0 px-2.5 w-full sm:w-52"
                  placeholder="搜索 #ID / 标题 / 分类..."
                  value={findingSearch}
                  onChange={(e) => setFindingSearch(e.target.value)}
                />
                <button
                  type="button"
                  onClick={loadFindings}
                  className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${loadingFindings ? "animate-spin" : ""}`} />
                  <span>刷新</span>
                </button>
                {(["sarif", "html", "markdown"] as const).map((fmt) => (
                  <button
                    key={fmt}
                    type="button"
                    onClick={() => handleExportFindings(fmt)}
                    className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                  >
                    <Download className="w-3.5 h-3.5" />
                    <span>{fmt.toUpperCase()}</span>
                  </button>
                ))}
              </div>
            </div>

            {/* Toolbar Row 2: Fine-Grained 8-Category Facets (Uniform h-7 chips) */}
            <div className="px-4 py-2 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/20 flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => setFindingCategoryFilter("all")}
                className={`h-7 px-2.5 rounded-md border text-xs font-medium inline-flex items-center gap-1.5 transition-colors whitespace-nowrap ${
                  findingCategoryFilter === "all"
                    ? "bg-[#141413] text-[#FAF8F4] border-[#141413] dark:bg-[#F3F1EC] dark:text-[#11100F] dark:border-[#F3F1EC]"
                    : "border-[var(--border-hairline)] bg-[var(--bg-surface)] text-slate-700 dark:text-slate-200 hover:border-[var(--border-strong)]"
                }`}
              >
                <span>全部分类</span>
                <span className="font-mono text-[10.5px] opacity-75 tabular-nums">
                  {bucketFiltered.length}
                </span>
              </button>
              {FINDING_CATEGORIES.map((cat) => {
                const stat = categoryCounts[cat.id] ?? { total: 0, live: 0 };
                const active = findingCategoryFilter === cat.id;
                return (
                  <button
                    key={cat.id}
                    type="button"
                    onClick={() =>
                      setFindingCategoryFilter(active ? "all" : cat.id)
                    }
                    title={cat.description}
                    className={`h-7 px-2.5 rounded-md border text-xs font-medium inline-flex items-center gap-1.5 transition-colors whitespace-nowrap ${
                      active
                        ? "bg-[#141413] text-[#FAF8F4] border-[#141413] dark:bg-[#F3F1EC] dark:text-[#11100F] dark:border-[#F3F1EC]"
                        : stat.total === 0
                        ? "border-[var(--border-hairline)] bg-transparent text-slate-400 dark:text-slate-500"
                        : "border-[var(--border-hairline)] bg-[var(--bg-surface)] text-slate-700 dark:text-slate-200 hover:border-[var(--border-strong)]"
                    }`}
                  >
                    <span>{cat.label}</span>
                    <span className="font-mono text-[10.5px] opacity-75 tabular-nums">
                      {stat.total}
                    </span>
                    {stat.live > 0 && (
                      <span
                        className={`px-1 rounded text-[9.5px] font-mono font-semibold ${
                          active
                            ? "bg-emerald-500/25 text-emerald-300 dark:text-emerald-700"
                            : "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                        }`}
                      >
                        {stat.live} LIVE
                      </span>
                    )}
                  </button>
                );
              })}
              {findingCategoryFilter !== "all" && (
                <button
                  type="button"
                  onClick={() => setFindingCategoryFilter("all")}
                  className="ml-auto text-[11px] text-slate-500 hover:text-slate-900 dark:hover:text-slate-100 underline"
                >
                  重置
                </button>
              )}
            </div>

            {/* Toolbar Row 3: Severity & Disposition (Uniform h-6 chips) */}
            <div className="px-4 py-1.5 border-b border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1 flex-wrap">
                <span className="text-[11px] text-slate-400 mr-1">严重度</span>
                {[
                  { key: "all", label: "全部" },
                  { key: "critical", label: "严重" },
                  { key: "high", label: "高危" },
                  { key: "medium", label: "中危" },
                  { key: "low", label: "低危" },
                  { key: "info", label: "信息" },
                ].map((s) => (
                  <button
                    key={s.key}
                    type="button"
                    onClick={() => setFindingFilter(s.key)}
                    className={`h-6 px-2 rounded-md text-[11.5px] font-medium transition-colors ${
                      findingFilter === s.key
                        ? "bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F]"
                        : "text-slate-500 dark:text-slate-400 hover:bg-[var(--bg-subtle)]"
                    }`}
                  >
                    {s.label}
                  </button>
                ))}
              </div>

              <div className="flex items-center gap-1 flex-wrap">
                <span className="text-[11px] text-slate-400 mr-1">处置</span>
                {[
                  { key: "all", label: "全部" },
                  { key: "open", label: "待确认" },
                  { key: "confirmed", label: "已确认" },
                  { key: "fixed", label: "已修复" },
                  { key: "false_positive", label: "误报" },
                ].map((st) => (
                  <button
                    key={st.key}
                    type="button"
                    onClick={() => setFindingStatusFilter(st.key)}
                    className={`h-6 px-2 rounded-md text-[11.5px] font-medium transition-colors ${
                      findingStatusFilter === st.key
                        ? "bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F]"
                        : "text-slate-500 dark:text-slate-400 hover:bg-[var(--bg-subtle)]"
                    }`}
                  >
                    {st.label}
                  </button>
                ))}
              </div>
            </div>

            {/* Equal-Height Flush Split Panes: Left List (4) | Right Detail (8) */}
            <div className="grid grid-cols-1 lg:grid-cols-12 lg:divide-x lg:divide-[var(--border-hairline)] lg:h-[calc(100vh-300px)] lg:min-h-[580px] min-w-0">
              {/* Left Pane: Flush Findings Inbox */}
              <div className="lg:col-span-4 flex flex-col min-w-0 lg:h-full overflow-hidden border-b lg:border-b-0 border-[var(--border-hairline)]">
                <div className="h-10 px-4 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/35 flex items-center justify-between gap-2 shrink-0 text-[11.5px]">
                  <div className="flex items-center gap-2 text-slate-600 dark:text-slate-300">
                    <span className="font-medium tabular-nums">
                      命中 {filteredFindings.length} 条
                    </span>
                    {checkedFindingIds.size > 0 && (
                      <span className="px-1.5 py-0.5 rounded bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-mono text-[10.5px] font-semibold">
                        已选 {checkedFindingIds.size}
                      </span>
                    )}
                  </div>
                  {filteredFindings.length > 0 && (
                    <button
                      type="button"
                      onClick={() => {
                        const slice = filteredFindings.slice(0, 20);
                        const allIn = slice.every((f) => checkedFindingIds.has(f.id));
                        if (allIn) {
                          setCheckedFindingIds(new Set());
                        } else {
                          setCheckedFindingIds(new Set(slice.map((f) => f.id)));
                        }
                      }}
                      className="text-[11px] text-slate-500 hover:text-slate-900 dark:hover:text-slate-100 hover:underline"
                    >
                      {checkedFindingIds.size > 0 ? "清空勾选" : "勾选前 20 条"}
                    </button>
                  )}
                </div>

                <div className="flex-1 overflow-y-auto divide-y divide-[var(--border-hairline)] min-h-0">
                  {loadingFindings && findings.length === 0 ? (
                    <div className="p-3">
                      <SkeletonList rows={6} />
                    </div>
                  ) : filteredFindings.length === 0 ? (
                    <div className="py-14 text-center text-xs text-slate-400">
                      当前分类下暂无匹配战果或漏洞记录
                    </div>
                  ) : (
                    <>
                      {filteredFindings.slice(0, visibleFindingCap).map((f) => {
                        const active = f.id === selectedFindingId;
                        const checked = checkedFindingIds.has(f.id);
                        const cat = classifyFinding(f);
                        const highlight = extractPrimaryHighlightChip(f);
                        const isLive = f.liveness === "live";
                        return (
                          <div
                            key={f.id}
                            onClick={() => {
                              setSelectedFindingId(f.id);
                              setConfirmDeleteFindingId(null);
                            }}
                            role="button"
                            tabIndex={0}
                            onKeyDown={(e) => {
                              if (e.key === "Enter" || e.key === " ") {
                                e.preventDefault();
                                setSelectedFindingId(f.id);
                                setConfirmDeleteFindingId(null);
                              }
                            }}
                            className={`group relative w-full text-left px-4 py-3 border-l-[3px] transition-colors cursor-pointer ${
                              active
                                ? "border-l-[#141413] dark:border-l-[#F3F1EC] bg-[var(--bg-subtle)]/80"
                                : checked
                                ? "border-l-emerald-500 bg-emerald-500/[0.04]"
                                : "border-l-transparent hover:bg-[var(--bg-subtle)]/45"
                            }`}
                          >
                            <div className="flex items-start gap-2.5">
                              <input
                                type="checkbox"
                                checked={checked}
                                onClick={(e) => e.stopPropagation()}
                                onChange={() => toggleFindingChecked(f.id)}
                                aria-label={`选择战果 #${f.id} 开启对话`}
                                className="mt-1 h-3.5 w-3.5 rounded border-slate-300 dark:border-slate-600 accent-emerald-600 shrink-0 cursor-pointer"
                              />
                              <div className="min-w-0 flex-1 space-y-1.5">
                                <div className="flex items-start justify-between gap-2">
                                  <div className="flex items-start gap-2 min-w-0 flex-1">
                                    <span
                                      className={`mt-1.5 w-2 h-2 rounded-full shrink-0 ${severityDotClass(
                                        f.severity
                                      )}`}
                                      title={(RISK_BADGE[f.severity] || RISK_BADGE.info).label}
                                    />
                                    <span
                                      className={`text-[13px] leading-snug line-clamp-2 ${
                                        active
                                          ? "font-semibold text-slate-950 dark:text-white"
                                          : "font-medium text-slate-800 dark:text-slate-100"
                                      }`}
                                    >
                                      {f.title}
                                    </span>
                                  </div>
                                  <span className="text-[11px] text-slate-400 shrink-0 tabular-nums pt-0.5">
                                    {formatTimeAgo(f.created_at)}
                                  </span>
                                </div>

                                <div className="flex items-center justify-between gap-2 pl-4 text-[11px]">
                                  <div className="flex items-center gap-1.5 min-w-0 text-slate-500 dark:text-slate-400 truncate">
                                    <span className="font-mono text-slate-400 shrink-0">
                                      #{f.id}
                                    </span>
                                    {isLive ? (
                                      <span className="inline-flex items-center gap-1 font-mono font-semibold text-emerald-700 dark:text-emerald-300 shrink-0">
                                        <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                                        {f.value_tier || "P1"} LIVE
                                      </span>
                                    ) : (
                                      <span className="text-slate-400 shrink-0">
                                        {(LIVENESS_BADGE[f.liveness || "unverified"] || LIVENESS_BADGE.unverified).label}
                                      </span>
                                    )}
                                    <span className="opacity-35">·</span>
                                    <span className="truncate">{cat.shortLabel}</span>
                                    {highlight && (
                                      <>
                                        <span className="opacity-35">·</span>
                                        <span className="font-mono text-slate-700 dark:text-slate-200 truncate">
                                          {highlight}
                                        </span>
                                      </>
                                    )}
                                  </div>

                                  {onStartFindingConversation && (
                                    <button
                                      type="button"
                                      onClick={(e) => {
                                        e.stopPropagation();
                                        void handleTriggerFindingChat([f]);
                                      }}
                                      className="opacity-0 group-hover:opacity-100 focus:opacity-100 inline-flex items-center gap-1 h-5 px-2 rounded bg-[#141413] text-[#FAF8F4] dark:bg-[#F3F1EC] dark:text-[#11100F] text-[10.5px] font-medium shrink-0 transition-opacity"
                                      title="围绕该战果立即开启专项对话"
                                    >
                                      <MessageSquare className="w-2.5 h-2.5" />
                                      <span>对话</span>
                                    </button>
                                  )}
                                </div>
                              </div>
                            </div>
                          </div>
                        );
                      })}

                      {filteredFindings.length > visibleFindingCap && (
                        <div className="p-3">
                          <button
                            type="button"
                            onClick={() => setVisibleFindingCap((n) => n + 100)}
                            className="w-full h-8 rounded-lg border border-dashed border-[var(--border-strong)] text-xs text-slate-600 dark:text-slate-300 hover:bg-[var(--bg-subtle)] transition-colors"
                          >
                            加载更多（剩余 {filteredFindings.length - visibleFindingCap} 条）
                          </button>
                        </div>
                      )}
                    </>
                  )}
                </div>
              </div>

              {/* Right Pane: Aligned Key-Facts-Only Single Report Reader */}
              <div className="lg:col-span-8 flex flex-col min-w-0 lg:h-full overflow-hidden">
                {/* Flush Sub-Header Bar: Matches Left Pane Exact h-10 */}
                <div className="h-10 px-5 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/35 flex items-center justify-between gap-2 shrink-0 text-xs">
                  {selectedFinding ? (
                    <>
                      <div className="flex items-center gap-2 min-w-0 truncate text-slate-500 dark:text-slate-400">
                        <span className="inline-flex items-center gap-1.5 font-medium text-slate-800 dark:text-slate-100 whitespace-nowrap">
                          <span
                            className={`w-2 h-2 rounded-full ${severityDotClass(
                              selectedFinding.severity
                            )}`}
                          />
                          {(RISK_BADGE[selectedFinding.severity] || RISK_BADGE.info).label}
                        </span>
                        <span className="opacity-35">·</span>
                        <span className="font-medium text-slate-700 dark:text-slate-200 truncate">
                          {classifyFinding(selectedFinding).label}
                        </span>
                        <span className="opacity-35">·</span>
                        <span className="font-mono whitespace-nowrap">#{selectedFinding.id}</span>
                        {selectedFinding.task_id && (
                          <>
                            <span className="opacity-35">·</span>
                            <span className="font-mono whitespace-nowrap">
                              任务 #{selectedFinding.task_id}
                            </span>
                          </>
                        )}
                      </div>

                      {activeFinding?.liveness === "live" ? (
                        <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-mono text-[11px] font-semibold whitespace-nowrap shrink-0">
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                          {activeFinding.value_tier || "P1"} · LIVE 活体
                        </span>
                      ) : activeFinding ? (
                        <span className="text-[11px] text-slate-400 whitespace-nowrap shrink-0">
                          {(LIVENESS_BADGE[activeFinding.liveness || "unverified"] || LIVENESS_BADGE.unverified).label}
                        </span>
                      ) : null}
                    </>
                  ) : (
                    <span className="text-slate-400">战果详情</span>
                  )}
                </div>

                {/* Independently Scrollable Right Pane Body */}
                <div className="flex-1 overflow-y-auto p-5 sm:p-6 min-h-0">
                  {!selectedFinding ? (
                    <div className="py-20 text-center text-sm text-slate-400">
                      在左侧选择一个战果或漏洞查看核心报告
                    </div>
                  ) : (
                    <div className="space-y-5 min-w-0">
                      {/* Title + Uniform h-8 Action Bar */}
                      <div className="space-y-3 pb-4 border-b border-[var(--border-hairline)]">
                        <h3 className="text-[18px] font-semibold tracking-[-0.015em] text-slate-950 dark:text-[#F8F6F1] leading-snug break-words">
                          {selectedFinding.title}
                        </h3>

                        <div className="flex items-center justify-between gap-2 flex-wrap">
                          <div className="flex items-center gap-1.5 flex-wrap">
                            {onStartFindingConversation && (
                              <button
                                type="button"
                                disabled={startingChatBusy}
                                onClick={() => void handleTriggerFindingChat([selectedFinding])}
                                className="sg-btn-primary h-8 text-xs px-3 py-0"
                                title="携带该战果完整证据、估值与验活工具开启专项 Agent 对话"
                              >
                                <MessageSquare className="w-3.5 h-3.5" />
                                <span>{startingChatBusy ? "创建中..." : "围绕此战果开启对话"}</span>
                              </button>
                            )}

                            <button
                              type="button"
                              disabled={verifyingId === selectedFinding.id}
                              onClick={() => void handleStage2Verify(selectedFinding.id)}
                              className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                              title="执行确定性验活与额度检查（零 LLM 消耗）"
                            >
                              <ShieldCheck className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400" />
                              <span>
                                {verifyingId === selectedFinding.id ? "验活中..." : "验活"}
                              </span>
                            </button>

                            <button
                              type="button"
                              onClick={() => handleOpenPoc(selectedFinding.id)}
                              className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                            >
                              <Terminal className="w-3.5 h-3.5" />
                              <span>PoC</span>
                            </button>

                            <button
                              type="button"
                              disabled={deepening}
                              onClick={() => handleDeepenFinding(selectedFinding)}
                              className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                            >
                              <ArrowRight className="w-3.5 h-3.5" />
                              <span>{deepening ? "派发中..." : "续跑深挖"}</span>
                            </button>
                          </div>

                          <div className="flex items-center gap-1.5 shrink-0">
                            <select
                              value={selectedFinding.status}
                              onChange={(e) => handlePatchFindingStatus(selectedFinding.id, e.target.value)}
                              className="sg-input h-8 py-0 px-2.5 text-xs w-auto"
                              aria-label="修改漏洞状态"
                            >
                              <option value="open">待确认</option>
                              <option value="confirmed">已确认</option>
                              <option value="fixed">已修复</option>
                              <option value="false_positive">误报</option>
                            </select>

                            {confirmDeleteFindingId === selectedFinding.id ? (
                              <div className="inline-flex items-center gap-1">
                                <button
                                  type="button"
                                  onClick={() => handleDeleteFinding(selectedFinding.id)}
                                  className="sg-btn-danger h-8 text-xs px-2.5 py-0"
                                >
                                  确认
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setConfirmDeleteFindingId(null)}
                                  className="sg-btn-secondary h-8 text-xs px-2.5 py-0"
                                >
                                  取消
                                </button>
                              </div>
                            ) : (
                              <button
                                type="button"
                                onClick={() => setConfirmDeleteFindingId(selectedFinding.id)}
                                className="inline-flex items-center justify-center h-8 w-8 rounded-lg border border-[var(--border-hairline)] text-slate-400 hover:text-rose-600 hover:border-rose-500/35 hover:bg-rose-500/10 transition-colors"
                                aria-label="删除漏洞"
                                title="删除记录"
                              >
                                <Trash2 className="w-3.5 h-3.5" />
                              </button>
                            )}
                          </div>
                        </div>
                      </div>

                      {/* Flush Zero-Orphan Key Metrics Grid + Copyable Core Credential + Permissions */}
                      {activeFinding &&
                        (() => {
                          const valDisplay = formatValuationDisplay(activeFinding.valuation);
                          const keyCred = extractKeyCredential(activeFinding);
                          const metricCells: Array<{
                            key: string;
                            label: string;
                            value: string;
                            highlight?: "emerald" | "rose" | "amber";
                          }> = [...valDisplay.scalars.slice(0, 6)];

                          const extras: Array<{
                            key: string;
                            label: string;
                            value: string;
                            highlight?: "emerald" | "rose" | "amber";
                          }> = [
                            {
                              key: "_stage",
                              label: "验证阶段",
                              value: formatStageLabel(activeFinding.stage),
                              highlight:
                                activeFinding.liveness === "live" ? "emerald" : undefined,
                            },
                          ];
                          if (activeFinding.verifier_id) {
                            extras.push({
                              key: "_verifier",
                              label: "验证器",
                              value: activeFinding.verifier_id,
                            });
                          }
                          if (activeFinding.asset_id) {
                            extras.push({
                              key: "_asset",
                              label: "源资产",
                              value: `#${activeFinding.asset_id}`,
                            });
                          }
                          if (activeFinding.proof_traffic_id) {
                            extras.push({
                              key: "_traffic",
                              label: "流量锚点",
                              value: `#${activeFinding.proof_traffic_id}`,
                            });
                          }

                          for (const ex of extras) {
                            if (metricCells.length >= 4 && metricCells.length % 4 === 0) break;
                            metricCells.push(ex);
                          }
                          // Trim to exact complete row (4 or 8, or exact 2/3 if fewer) so there are ZERO orphan cells
                          const displayCells =
                            metricCells.length > 4 && metricCells.length < 8
                              ? metricCells.slice(0, 4)
                              : metricCells.slice(0, 8);
                          const gridColsClass =
                            displayCells.length === 1
                              ? "grid-cols-1"
                              : displayCells.length === 2
                              ? "grid-cols-2"
                              : displayCells.length === 3
                              ? "grid-cols-3"
                              : "grid-cols-2 sm:grid-cols-4";

                          return (
                            <div className="space-y-3">
                              {displayCells.length > 0 && (
                                <div
                                  className={`grid ${gridColsClass} gap-px bg-[var(--border-hairline)] border border-[var(--border-hairline)] rounded-xl overflow-hidden`}
                                >
                                  {displayCells.map((item) => (
                                    <div
                                      key={item.key}
                                      className="bg-[var(--bg-surface)] px-3.5 py-2.5 min-w-0"
                                    >
                                      <div className="text-[11px] text-slate-400">
                                        {item.label}
                                      </div>
                                      <div
                                        className={`mt-0.5 text-[13px] font-semibold font-mono truncate ${
                                          item.highlight === "emerald"
                                            ? "text-emerald-700 dark:text-emerald-300"
                                            : item.highlight === "rose"
                                            ? "text-rose-600 dark:text-rose-400"
                                            : item.highlight === "amber"
                                            ? "text-amber-700 dark:text-amber-300"
                                            : "text-slate-900 dark:text-[#F3F1EC]"
                                        }`}
                                        title={item.value}
                                      >
                                        {item.value}
                                      </div>
                                    </div>
                                  ))}
                                </div>
                              )}

                              {/* 1-Click Copyable Core Credential Strip */}
                              {keyCred && (
                                <div className="flex items-center justify-between gap-3 px-3.5 py-2 rounded-xl border border-emerald-500/30 bg-emerald-500/[0.05]">
                                  <div className="flex items-center gap-2 min-w-0 flex-1">
                                    <KeyRound className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
                                    <span className="text-[11px] font-medium text-emerald-700 dark:text-emerald-300 shrink-0">
                                      {keyCred.label}
                                    </span>
                                    <code className="font-mono text-xs text-slate-900 dark:text-slate-100 select-all truncate">
                                      {keyCred.value}
                                    </code>
                                  </div>
                                  <button
                                    type="button"
                                    onClick={() =>
                                      void handleCopyPlainSecret(
                                        `cred-${selectedFinding.id}`,
                                        keyCred.value
                                      )
                                    }
                                    className="sg-btn-secondary h-7 text-[11px] px-2.5 py-0 shrink-0"
                                  >
                                    {lootCopiedKey === `cred-${selectedFinding.id}` ? (
                                      <Check className="w-3 h-3 text-emerald-500" />
                                    ) : (
                                      <ClipboardCopy className="w-3 h-3" />
                                    )}
                                    <span>
                                      {lootCopiedKey === `cred-${selectedFinding.id}`
                                        ? "已复制"
                                        : "复制凭据"}
                                    </span>
                                  </button>
                                </div>
                              )}

                              {/* Clean Collapsible Permissions / Models */}
                              {valDisplay.lists.map((listItem) => {
                                const cap = allPermsExpanded ? listItem.items.length : 10;
                                const hidden = Math.max(0, listItem.items.length - cap);
                                return (
                                  <div key={listItem.key} className="space-y-1.5">
                                    <div className="flex items-center justify-between text-[11.5px] text-slate-500 dark:text-slate-400">
                                      <span>
                                        {listItem.label}（{listItem.items.length}）
                                      </span>
                                      {listItem.items.length > 10 && (
                                        <button
                                          type="button"
                                          onClick={() => setAllPermsExpanded((v) => !v)}
                                          className="text-[11px] hover:text-slate-900 dark:hover:text-slate-100 hover:underline"
                                        >
                                          {allPermsExpanded
                                            ? "收起"
                                            : `展开全部 ${listItem.items.length} 项`}
                                        </button>
                                      )}
                                    </div>
                                    <div className="flex flex-wrap gap-1.5">
                                      {listItem.items.slice(0, cap).map((tag) => (
                                        <span
                                          key={tag}
                                          className="px-2 py-0.5 rounded-md bg-[var(--bg-subtle)] text-slate-700 dark:text-slate-200 font-mono text-[11px]"
                                        >
                                          {tag}
                                        </span>
                                      ))}
                                      {hidden > 0 && (
                                        <button
                                          type="button"
                                          onClick={() => setAllPermsExpanded(true)}
                                          className="px-2 py-0.5 rounded-md bg-[var(--bg-subtle)] text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 font-mono text-[11px]"
                                        >
                                          +{hidden}
                                        </button>
                                      )}
                                    </div>
                                  </div>
                                );
                              })}
                            </div>
                          );
                        })()}

                      {/* ONE Clean Key-Facts-Only Report (Zero Process Diary) */}
                      <section className="pt-4 border-t border-[var(--border-hairline)] space-y-3">
                        <div className="flex items-center justify-between gap-2 flex-wrap">
                          <div className="flex items-center gap-1.5 sg-kicker">
                            <Sparkles className="w-3.5 h-3.5 text-slate-500 dark:text-slate-400" />
                            <span>{findingReportMd ? "战果精简报告" : "关键结论"}</span>
                          </div>
                          <div className="flex items-center gap-1.5">
                            {findingReportMd && (
                              <button
                                type="button"
                                onClick={() =>
                                  void handleCopyPlainSecret(
                                    `md-${selectedFinding.id}`,
                                    findingReportMd
                                  )
                                }
                                className="sg-btn-secondary h-7 text-[11.5px] px-2.5 py-0"
                              >
                                {lootCopiedKey === `md-${selectedFinding.id}` ? (
                                  <Check className="w-3 h-3 text-emerald-500" />
                                ) : (
                                  <ClipboardCopy className="w-3 h-3" />
                                )}
                                <span>
                                  {lootCopiedKey === `md-${selectedFinding.id}`
                                    ? "已复制"
                                    : "复制报告"}
                                </span>
                              </button>
                            )}
                            <button
                              type="button"
                              disabled={findingReportBusy}
                              onClick={() => handleGenerateFindingReport(selectedFinding.id)}
                              className="sg-btn-secondary h-7 text-[11.5px] px-2.5 py-0"
                            >
                              <Sparkles className="w-3 h-3" />
                              <span>
                                {findingReportBusy
                                  ? "提炼中..."
                                  : findingReportMd
                                  ? "重新提炼"
                                  : "生成精简报告"}
                              </span>
                            </button>
                          </div>
                        </div>

                        {findingReportMd ? (
                          <div className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/25 px-4 py-3.5">
                            <MarkdownContent content={findingReportMd} />
                          </div>
                        ) : (
                          <div className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/25 px-4 py-3.5 space-y-2.5">
                            <p className="text-[13.5px] leading-[1.7] text-slate-800 dark:text-slate-200 whitespace-pre-wrap break-words">
                              {distillKeySummary(selectedFinding.summary) || "暂无关键结论"}
                            </p>
                            <div className="text-[11px] text-slate-400">
                              已自动滤除排查过程日志；点击右上角「生成精简报告」可一键输出标准四段式报告（结论 / 关键战果 / 复现命令 / 处置建议）。
                            </div>
                          </div>
                        )}
                      </section>

                      {/* Quiet Collapsed Technical Appendix (Evidence & Retests) */}
                      <section className="pt-3 border-t border-[var(--border-hairline)] space-y-2.5">
                        {/* Appendix A: Raw Evidence */}
                        <div className="space-y-2">
                          <div className="flex items-center justify-between gap-2">
                            <button
                              type="button"
                              onClick={() => setEvidenceExpanded((v) => !v)}
                              className="inline-flex items-center gap-1.5 text-xs font-medium text-slate-500 dark:text-slate-400 hover:text-slate-950 dark:hover:text-white"
                            >
                              {evidenceExpanded ? (
                                <ChevronDown className="w-3.5 h-3.5" />
                              ) : (
                                <ChevronRight className="w-3.5 h-3.5" />
                              )}
                              <span>原始证据 (evidence.json)</span>
                            </button>
                            {activeFinding?.evidence !== undefined && (
                              <button
                                type="button"
                                onClick={() =>
                                  void handleCopyPlainSecret(
                                    `ev-${selectedFinding.id}`,
                                    JSON.stringify(activeFinding?.evidence ?? {}, null, 2)
                                  )
                                }
                                className="text-[11px] text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 inline-flex items-center gap-1"
                              >
                                <ClipboardCopy className="w-3 h-3" />
                                <span>复制 JSON</span>
                              </button>
                            )}
                          </div>
                          {evidenceExpanded &&
                            (loadingFindingDetail && !selectedFindingDetail ? (
                              <div className="text-xs text-slate-400 py-2">
                                正在加载完整证据...
                              </div>
                            ) : (
                              <CodeBlock
                                label="evidence.json"
                                code={JSON.stringify(activeFinding?.evidence ?? {}, null, 2)}
                              />
                            ))}
                        </div>

                        {/* Appendix B: Retest Records (Collapsed by default, 1-click retest inline) */}
                        <div className="space-y-2 pt-2 border-t border-[var(--border-hairline)]">
                          <div className="flex items-center justify-between gap-2">
                            <button
                              type="button"
                              onClick={() => setRetestsExpanded((v) => !v)}
                              className="inline-flex items-center gap-1.5 text-xs font-medium text-slate-500 dark:text-slate-400 hover:text-slate-950 dark:hover:text-white"
                            >
                              {retestsExpanded ? (
                                <ChevronDown className="w-3.5 h-3.5" />
                              ) : (
                                <ChevronRight className="w-3.5 h-3.5" />
                              )}
                              <span>实测复测记录 ({retests.length})</span>
                            </button>
                            <button
                              type="button"
                              disabled={retestBusy}
                              onClick={() => {
                                setRetestsExpanded(true);
                                void handleRetestFinding(selectedFinding.id);
                              }}
                              className="sg-btn-secondary h-7 text-[11px] px-2.5 py-0"
                            >
                              <Play className="w-3 h-3" />
                              <span>{retestBusy ? "复测中..." : "立即复测"}</span>
                            </button>
                          </div>

                          {retestsExpanded && (
                            <div className="space-y-2.5 pt-1">
                              <input
                                className="sg-input h-8 text-xs py-0 px-2.5"
                                placeholder="可选：补充复测环境、新 Cookie 或验证要点..."
                                value={retestNote}
                                onChange={(e) => setRetestNote(e.target.value)}
                              />
                              {retests.length === 0 ? (
                                <div className="text-xs text-slate-400">暂无历史复测记录</div>
                              ) : (
                                <div className="divide-y divide-[var(--border-hairline)] max-h-72 overflow-y-auto">
                                  {retests.map((rt) => {
                                    const vMeta = rt.verdict ? VERDICT_META[rt.verdict] : undefined;
                                    return (
                                      <div key={rt.id} className="py-2.5 first:pt-1 space-y-1.5 text-xs">
                                        <div className="flex items-center justify-between gap-2 flex-wrap">
                                          <div className="flex items-center gap-2 flex-wrap">
                                            <span className="font-semibold text-slate-900 dark:text-slate-100">
                                              {rt.status}
                                            </span>
                                            {vMeta ? (
                                              <span className={`px-1.5 py-0.5 text-[11px] font-medium rounded border ${vMeta.cls}`}>
                                                {vMeta.label}
                                              </span>
                                            ) : rt.verdict ? (
                                              <span className="px-1.5 py-0.5 text-[11px] font-mono rounded border border-slate-300 dark:border-slate-700 text-slate-600 dark:text-slate-300">
                                                {rt.verdict}
                                              </span>
                                            ) : null}
                                          </div>
                                          <span className="text-slate-400 tabular-nums">
                                            {formatDateTime(rt.created_at)}
                                          </span>
                                        </div>
                                        <p className="text-slate-600 dark:text-slate-300 leading-relaxed whitespace-pre-wrap break-words">
                                          {rt.summary}
                                        </p>
                                        {hasRetestEvidence(rt.evidence) && (
                                          <CodeBlock
                                            label="retest-evidence.json"
                                            code={
                                              typeof rt.evidence === "string"
                                                ? rt.evidence
                                                : JSON.stringify(rt.evidence, null, 2)
                                            }
                                          />
                                        )}
                                      </div>
                                    );
                                  })}
                                </div>
                              )}
                            </div>
                          )}
                        </div>
                      </section>
                    </div>
                  )}
                </div>
              </div>
            </div>
          </div>

          {/* Floating Multi-Select Finding Conversation Bar */}
          {onStartFindingConversation && checkedFindingIds.size > 0 && (
            <div className="fixed bottom-4 left-1/2 -translate-x-1/2 z-30 w-[calc(100%-2rem)] max-w-2xl rounded-2xl border border-[var(--border-strong)] bg-[var(--bg-surface)]/95 backdrop-blur-md shadow-2xl px-4 py-3 flex items-center justify-between gap-3 flex-wrap">
              <div className="flex items-center gap-2 min-w-0">
                <span className="inline-flex items-center justify-center w-6 h-6 rounded-full bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 font-mono text-xs font-bold shrink-0">
                  {checkedFindingIds.size}
                </span>
                <div className="min-w-0">
                  <div className="text-xs font-semibold text-slate-900 dark:text-[#F3F1EC]">
                    已选定 {checkedFindingIds.size} 条战果
                  </div>
                  <div className="text-[11px] text-slate-500 dark:text-slate-400 truncate">
                    将携带完整证据、估值与验活工具开启专项 Agent 对话
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-2 flex-wrap shrink-0">
                {enabledAgents.length > 0 && (
                  <select
                    value={chatAgentKey}
                    onChange={(e) => setChatAgentKey(e.target.value)}
                    aria-label="选择专项对话 Agent"
                    className="sg-input py-1 px-2 text-xs w-auto"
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
                  className="sg-btn-secondary text-xs px-2.5 py-1.5"
                >
                  <X className="w-3.5 h-3.5" />
                  <span>清空</span>
                </button>
                <button
                  type="button"
                  disabled={startingChatBusy}
                  onClick={() => void handleStartChatWithChecked()}
                  className="sg-btn-primary text-xs px-3 py-1.5"
                >
                  <MessageSquare className="w-3.5 h-3.5" />
                  <span>
                    {startingChatBusy ? "创建会话中..." : "针对选中战果开启对话 →"}
                  </span>
                </button>
              </div>
            </div>
          )}
        </div>
      )}

      {/* Generate Plain Report Modal */}
      <Modal
        open={genOpen}
        onClose={() => setGenOpen(false)}
        title="生成人话行动简报"
        subtitle="总结资产或任务成果为“是什么 / 能做什么 / 怎么用 / 下一步”"
        maxWidth="max-w-lg"
      >
        <form onSubmit={handleGenerateReport} className="space-y-4">
          <div>
            <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1.5">
              关联任务（可选，不选则汇总全局高价值资产/发现）
            </label>
            <select
              className="sg-input"
              value={genTaskId}
              onChange={(e) => setGenTaskId(e.target.value)}
            >
              <option value="">全局资产与发现汇总</option>
              {tasks.map((t) => (
                <option key={t.id} value={t.id}>
                  #{t.id} {t.title} ({t.status})
                </option>
              ))}
            </select>
          </div>
          <div>
            <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1.5">
              自定义标题（可选）
            </label>
            <input
              className="sg-input"
              placeholder="留空则自动生成清晰标题"
              value={genTitle}
              onChange={(e) => setGenTitle(e.target.value)}
            />
          </div>
          <label className="flex items-start gap-2.5 p-3 rounded-xl border border-[#DCD5C7] dark:border-[#302D27] bg-[#FAF8F4] dark:bg-[#191815] cursor-pointer">
            <input
              type="checkbox"
              className="mt-0.5 rounded border-slate-400 accent-[#1A1917]"
              checked={retestCandidates}
              onChange={(e) => setRetestCandidates(e.target.checked)}
            />
            <span className="text-xs text-slate-700 dark:text-slate-200 leading-relaxed">
              生成前先实测复验 Top 候选战利品（明文直出可用结果）
            </span>
          </label>
          <div className="flex justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={() => setGenOpen(false)}
              className="sg-btn-secondary"
            >
              取消
            </button>
            <button type="submit" disabled={genBusy} className="sg-btn-primary">
              <Sparkles className="w-4 h-4" />
              <span>{genBusy ? "生成中..." : "立即生成"}</span>
            </button>
          </div>
        </form>
      </Modal>

      {/* PoC Modal */}
      <Modal
        open={pocModalOpen}
        onClose={() => setPocModalOpen(false)}
        title={`复现 PoC · #${selectedFinding?.id ?? ""}`}
        subtitle="支持一键切换 cURL 与 Python 复现脚本"
      >
        <div className="space-y-3">
          <div className="flex items-center gap-2">
            {(["curl", "python"] as const).map((lang) => (
              <button
                key={lang}
                type="button"
                onClick={() => {
                  setPocLang(lang);
                  if (selectedFinding) loadPoc(selectedFinding.id, lang);
                }}
                className={`px-3 py-1.5 rounded-lg text-xs font-medium border transition-colors ${
                  pocLang === lang
                    ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                    : "border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300"
                }`}
              >
                {lang === "curl" ? "cURL 命令" : "Python 脚本"}
              </button>
            ))}
          </div>
          {pocBusy ? (
            <div className="py-8 text-center text-xs text-slate-400">正在生成脚本...</div>
          ) : (
            <CodeBlock label={pocLang === "curl" ? "poc.sh" : "poc.py"} code={pocScript} />
          )}
        </div>
      </Modal>
    </div>
  );
}
