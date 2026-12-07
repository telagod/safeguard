import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import {
  Archive,
  Bug,
  Check,
  CheckCircle2,
  ClipboardCopy,
  Download,
  Eye,
  FilePlus2,
  FileText,
  Play,
  RefreshCw,
  ShieldAlert,
  Sparkles,
  Terminal,
  Trash2,
} from "lucide-react";
import { CodeBlock } from "../components/CodeBlock";
import { Modal } from "../components/Modal";
import { api, getToken } from "../lib/api";
import { formatDateTime, formatTimeAgo, RISK_BADGE } from "../lib/format";
import { ActionReport, Finding, Task } from "../types";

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

interface RetestRow {
  id: number;
  finding_id: number;
  status: string;
  still_vulnerable?: boolean;
  summary: string;
  created_at: number;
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
  onRefreshGlobal,
  notify,
}: {
  onRefreshGlobal: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [tab, setTab] = useState<ReportsTab>("plain");

  // Plain-language reports state
  const [reports, setReports] = useState<ActionReport[]>([]);
  const [counts, setCounts] = useState({ total: 0, unread: 0, read: 0, archived: 0 });
  const [statusFilter, setStatusFilter] = useState<string>("all");
  const [riskFilter, setRiskFilter] = useState<string>("all");
  const [selectedReportId, setSelectedReportId] = useState<number | null>(null);
  const [loadingReports, setLoadingReports] = useState(false);
  const [copiedMd, setCopiedMd] = useState(false);
  const [confirmDeleteReportId, setConfirmDeleteReportId] = useState<number | null>(null);

  // Generate report modal
  const [genOpen, setGenOpen] = useState(false);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [genTaskId, setGenTaskId] = useState<string>("");
  const [genTitle, setGenTitle] = useState<string>("");
  const [genBusy, setGenBusy] = useState(false);

  // Findings & Retest state
  const [findings, setFindings] = useState<Finding[]>([]);
  const [loadingFindings, setLoadingFindings] = useState(false);
  const [findingFilter, setFindingFilter] = useState<string>("all");
  const [findingSearch, setFindingSearch] = useState<string>("");
  const [selectedFindingId, setSelectedFindingId] = useState<number | null>(null);
  const [retests, setRetests] = useState<RetestRow[]>([]);
  const [retestNote, setRetestNote] = useState("");
  const [retestBusy, setRetestBusy] = useState(false);
  const [findingReportMd, setFindingReportMd] = useState<string>("");
  const [findingReportBusy, setFindingReportBusy] = useState(false);
  const [confirmDeleteFindingId, setConfirmDeleteFindingId] = useState<number | null>(null);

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
      const res = await api.get<{ items: Finding[] }>("/findings?limit=500");
      const items = res.items || [];
      setFindings(items);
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

  useEffect(() => {
    loadReports();
  }, [loadReports]);

  useEffect(() => {
    if (tab === "findings") {
      loadFindings();
    }
  }, [tab, loadFindings]);

  const selectedReport = useMemo(
    () => reports.find((r) => r.id === selectedReportId) || null,
    [reports, selectedReportId]
  );

  const filteredFindings = useMemo(() => {
    const kw = findingSearch.trim().toLowerCase();
    return findings.filter((f) => {
      if (findingFilter !== "all" && f.severity !== findingFilter) return false;
      if (!kw) return true;
      return (
        (f.title || "").toLowerCase().includes(kw) ||
        (f.vuln_type || "").toLowerCase().includes(kw) ||
        (f.summary || "").toLowerCase().includes(kw)
      );
    });
  }, [findings, findingFilter, findingSearch]);

  const selectedFinding = useMemo(
    () => findings.find((f) => f.id === selectedFindingId) || null,
    [findings, selectedFindingId]
  );

  useEffect(() => {
    if (!selectedFinding) {
      setRetests([]);
      setFindingReportMd("");
      return;
    }
    setFindingReportMd(selectedFinding.report_md || "");
    api
      .get<{ items: RetestRow[] }>(`/findings/${selectedFinding.id}/retests`)
      .then((res) => setRetests(res.items || []))
      .catch(() => setRetests([]));
  }, [selectedFinding]);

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
      const payload: { task_id?: number; title?: string } = {};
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
      const res = await api.get<{ items: RetestRow[] }>(`/findings/${findingId}/retests`);
      setRetests(res.items || []);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "复测执行失败");
    } finally {
      setRetestBusy(false);
    }
  };

  const handleGenerateFindingReport = async (findingId: number) => {
    setFindingReportBusy(true);
    try {
      const res = await api.post<{ report_md: string }>(`/findings/${findingId}/report`, {});
      setFindingReportMd(res.report_md || "");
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
      const tok = getToken();
      const resp = await fetch(`/api/v1/findings/export?format=${format}`, {
        headers: tok ? { Authorization: `Bearer ${tok}` } : {},
      });
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
      const blob = await resp.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      const ext = format === "markdown" ? "md" : format === "sarif" ? "sarif.json" : format;
      a.href = url;
      a.download = `safeguard-findings.${ext}`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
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
    <div className="space-y-4 min-w-0">
      {/* Header & Tabs */}
      <div className="sg-card p-4 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2 flex-wrap">
            <h1 className="text-lg font-bold text-slate-900 dark:text-slate-100">
              人话简报与验证中心
            </h1>
            {counts.unread > 0 && (
              <span className="px-2 py-0.5 text-xs font-semibold rounded-full bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]">
                {counts.unread} 份未读简报
              </span>
            )}
          </div>
          <p className="text-xs text-slate-500 dark:text-slate-400 mt-1">
            所有任务结果沉淀为“是什么 / 能做什么 / 怎么用 / 下一步”大白话行动报告，同时保留底层漏洞与 PoC 复测。
          </p>
        </div>

        <div className="flex items-center gap-2 flex-wrap">
          <div className="inline-flex rounded-lg border border-slate-200 dark:border-slate-700 p-0.5 bg-slate-100/70 dark:bg-slate-900">
            <button
              type="button"
              onClick={() => setTab("plain")}
              className={`px-3 py-1.5 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors ${
                tab === "plain"
                  ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                  : "text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
              }`}
            >
              <FileText className="w-3.5 h-3.5" />
              <span>人话简报 ({counts.total})</span>
            </button>
            <button
              type="button"
              onClick={() => setTab("findings")}
              className={`px-3 py-1.5 rounded-md text-xs font-medium inline-flex items-center gap-1.5 transition-colors ${
                tab === "findings"
                  ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                  : "text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
              }`}
            >
              <Bug className="w-3.5 h-3.5" />
              <span>漏洞与复测 ({findings.length})</span>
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

      {/* Primary Tab: Plain Action Reports */}
      {tab === "plain" && (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 min-w-0">
          {/* Left Report List */}
          <div className="lg:col-span-5 xl:col-span-4 sg-card p-3 flex flex-col gap-3 min-w-0">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1 flex-wrap">
                {[
                  { key: "all", label: `全部 (${counts.total})` },
                  { key: "unread", label: `未读 (${counts.unread})` },
                  { key: "read", label: `已读 (${counts.read})` },
                  { key: "archived", label: `归档 (${counts.archived})` },
                ].map((s) => (
                  <button
                    key={s.key}
                    type="button"
                    onClick={() => setStatusFilter(s.key)}
                    className={`px-2 py-1 rounded-md text-xs font-medium transition-colors ${
                      statusFilter === s.key
                        ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                        : "text-slate-500 dark:text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
                    }`}
                  >
                    {s.label}
                  </button>
                ))}
              </div>
              <select
                value={riskFilter}
                onChange={(e) => setRiskFilter(e.target.value)}
                className="sg-input py-1 px-2 text-xs w-auto"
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

            <div className="space-y-2 max-h-[68vh] overflow-y-auto pr-1">
              {loadingReports && reports.length === 0 ? (
                <div className="text-xs text-slate-400 py-8 text-center">加载中...</div>
              ) : reports.length === 0 ? (
                <div className="text-center py-10 px-3 border border-dashed border-slate-200 dark:border-slate-800 rounded-xl">
                  <FileText className="w-8 h-8 text-slate-300 dark:text-slate-600 mx-auto mb-2" />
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
                      className={`w-full text-left p-3 rounded-xl border transition-all ${
                        active
                          ? "border-[#1A1917]/75 bg-[#EEEAE0] dark:border-[#E8E2D6]/60 dark:bg-[#24221F]"
                          : "border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700 bg-[#FCFBF8] dark:bg-[#151412]"
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="flex items-center gap-1.5 min-w-0">
                          {r.status === "unread" && (
                            <span className="w-2 h-2 rounded-full bg-[#1A1917] dark:bg-[#F3EFE6] shrink-0" />
                          )}
                          <span className="font-semibold text-sm text-slate-900 dark:text-slate-100 truncate">
                            {r.title}
                          </span>
                        </div>
                        <span className={`px-1.5 py-0.5 text-[11px] rounded border shrink-0 ${risk.cls}`}>
                          {risk.label}
                        </span>
                      </div>

                      <p className="text-xs text-slate-500 dark:text-slate-400 line-clamp-2 mt-1.5">
                        {r.what_is_it}
                      </p>

                      <div className="flex items-center justify-between gap-2 mt-2 text-[11px] text-slate-400">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className={`px-1.5 py-0.5 rounded border ${st.cls}`}>{st.label}</span>
                          <span>资产 {r.asset_count}</span>
                          <span>发现 {r.finding_count}</span>
                        </div>
                        <span className="shrink-0">{formatTimeAgo(r.updated_at)}</span>
                      </div>
                    </button>
                  );
                })
              )}
            </div>
          </div>

          {/* Right Plain-Language Reader */}
          <div className="lg:col-span-7 xl:col-span-8 sg-card p-4 sm:p-6 min-w-0">
            {!selectedReport ? (
              <div className="py-20 text-center text-slate-400 text-sm">
                请在左侧选择一份人话简报查看详情
              </div>
            ) : (
              <div className="space-y-5 min-w-0">
                {/* Report Title + Actions */}
                <div className="flex flex-col sm:flex-row sm:items-start sm:justify-between gap-3 pb-4 border-b border-slate-200 dark:border-slate-800">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2 flex-wrap">
                      <span
                        className={`px-2 py-0.5 text-xs font-medium rounded border ${
                          (RISK_BADGE[selectedReport.risk_level] || RISK_BADGE.info).cls
                        }`}
                      >
                        {(RISK_BADGE[selectedReport.risk_level] || RISK_BADGE.info).label}
                      </span>
                      <span
                        className={`px-2 py-0.5 text-xs rounded border ${
                          (REPORT_STATUS_META[selectedReport.status] || REPORT_STATUS_META.unread).cls
                        }`}
                      >
                        {(REPORT_STATUS_META[selectedReport.status] || REPORT_STATUS_META.unread).label}
                      </span>
                      {selectedReport.task_id ? (
                        <span className="text-xs font-mono text-slate-500 dark:text-slate-400">
                          任务 #{selectedReport.task_id}
                        </span>
                      ) : null}
                      <span className="text-xs text-slate-400">
                        更新于 {formatDateTime(selectedReport.updated_at)}
                      </span>
                    </div>
                    <h2 className="text-lg sm:text-xl font-bold text-slate-900 dark:text-slate-100 mt-2 break-words">
                      {selectedReport.title}
                    </h2>
                    <div className="flex items-center gap-3 text-xs text-slate-500 dark:text-slate-400 mt-1 flex-wrap">
                      <span>涉及资产：{selectedReport.asset_count}</span>
                      <span>相关发现：{selectedReport.finding_count}</span>
                      <span>生成方式：{selectedReport.generated_by || "system"}</span>
                    </div>
                  </div>

                  <div className="flex items-center gap-2 flex-wrap shrink-0">
                    {selectedReport.status !== "read" && (
                      <button
                        type="button"
                        onClick={() => handlePatchReportStatus(selectedReport, "read")}
                        className="sg-btn-secondary text-xs px-2.5 py-1.5"
                      >
                        <CheckCircle2 className="w-3.5 h-3.5 text-emerald-500" />
                        <span>标为已读</span>
                      </button>
                    )}
                    {selectedReport.status !== "archived" && (
                      <button
                        type="button"
                        onClick={() => handlePatchReportStatus(selectedReport, "archived")}
                        className="sg-btn-secondary text-xs px-2.5 py-1.5"
                      >
                        <Archive className="w-3.5 h-3.5" />
                        <span>归档</span>
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => handleCopyMarkdown(selectedReport.markdown)}
                      className="sg-btn-secondary text-xs px-2.5 py-1.5"
                    >
                      {copiedMd ? (
                        <Check className="w-3.5 h-3.5 text-emerald-500" />
                      ) : (
                        <ClipboardCopy className="w-3.5 h-3.5" />
                      )}
                      <span>{copiedMd ? "已复制" : "复制 Markdown"}</span>
                    </button>

                    {confirmDeleteReportId === selectedReport.id ? (
                      <div className="inline-flex items-center gap-1">
                        <button
                          type="button"
                          onClick={() => handleDeleteReport(selectedReport.id)}
                          className="sg-btn-danger text-xs px-2.5 py-1.5"
                        >
                          确认删除
                        </button>
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteReportId(null)}
                          className="sg-btn-secondary text-xs px-2 py-1.5"
                        >
                          取消
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        onClick={() => setConfirmDeleteReportId(selectedReport.id)}
                        className="sg-btn-danger text-xs px-2.5 py-1.5"
                        aria-label="删除简报"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    )}
                  </div>
                </div>

                {/* Section 1: What is it */}
                <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#151412] p-4">
                  <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-slate-900 dark:text-[#F3EFE6] mb-2">
                    <Sparkles className="w-3.5 h-3.5" />
                    <span>1. 这是什么</span>
                  </div>
                  <p className="text-sm text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words">
                    {selectedReport.what_is_it || "暂无说明"}
                  </p>
                </section>

                {/* Section 2: What can it do */}
                <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#151412] p-4">
                  <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-amber-600 dark:text-amber-400 mb-2">
                    <ShieldAlert className="w-3.5 h-3.5" />
                    <span>2. 能做什么 / 实际影响</span>
                  </div>
                  <p className="text-sm text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words">
                    {selectedReport.what_can_it_do || "暂无说明"}
                  </p>
                </section>

                {/* Section 3: How to use */}
                <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#151412] p-4 space-y-3">
                  <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-emerald-600 dark:text-emerald-400">
                    <Terminal className="w-3.5 h-3.5" />
                    <span>3. 怎么用 / 验证步骤</span>
                  </div>
                  {howToSegments.length === 0 ? (
                    <p className="text-sm text-slate-500">暂无具体操作步骤</p>
                  ) : (
                    howToSegments.map((seg, idx) =>
                      seg.kind === "code" ? (
                        <CodeBlock key={idx} code={seg.value} label={seg.lang ? `命令 (${seg.lang})` : "验证命令"} />
                      ) : (
                        <p
                          key={idx}
                          className="text-sm text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words"
                        >
                          {seg.value}
                        </p>
                      )
                    )
                  )}
                </section>

                {/* Section 4: Next Steps */}
                <section className="rounded-xl border border-slate-300 dark:border-slate-700 bg-[#EFECE4]/90 dark:bg-[#22201D] p-4">
                  <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-slate-900 dark:text-[#F3EFE6] mb-2">
                    <Play className="w-3.5 h-3.5" />
                    <span>4. 下一步建议</span>
                  </div>
                  <p className="text-sm text-slate-800 dark:text-slate-200 leading-relaxed whitespace-pre-wrap break-words">
                    {selectedReport.next_steps || "暂无进一步建议"}
                  </p>
                </section>
              </div>
            )}
          </div>
        </div>
      )}

      {/* Secondary Tab: Findings & Retest */}
      {tab === "findings" && (
        <div className="space-y-4 min-w-0">
          <div className="sg-card p-3 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2">
            <div className="flex items-center gap-1.5 flex-wrap">
              {[
                { key: "all", label: `全部 (${findings.length})` },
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
                  className={`px-2.5 py-1 rounded-md text-xs font-medium transition-colors ${
                    findingFilter === s.key
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "text-slate-500 dark:text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
                  }`}
                >
                  {s.label}
                </button>
              ))}
            </div>

            <div className="flex items-center gap-2 flex-wrap">
              <input
                type="search"
                className="sg-input text-xs py-1.5 w-full sm:w-52"
                placeholder="搜索标题 / 类型 / 摘要..."
                value={findingSearch}
                onChange={(e) => setFindingSearch(e.target.value)}
              />
              <button
                type="button"
                onClick={loadFindings}
                className="sg-btn-secondary text-xs px-2.5 py-1.5"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${loadingFindings ? "animate-spin" : ""}`} />
                <span>刷新</span>
              </button>
              {(["sarif", "html", "markdown"] as const).map((fmt) => (
                <button
                  key={fmt}
                  type="button"
                  onClick={() => handleExportFindings(fmt)}
                  className="sg-btn-secondary text-xs px-2.5 py-1.5"
                >
                  <Download className="w-3.5 h-3.5" />
                  <span>导出 {fmt.toUpperCase()}</span>
                </button>
              ))}
            </div>
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 min-w-0">
            {/* Findings List */}
            <div className="lg:col-span-5 sg-card p-3 space-y-2 max-h-[68vh] overflow-y-auto min-w-0">
              {filteredFindings.length === 0 ? (
                <div className="py-12 text-center text-xs text-slate-400">
                  暂无漏洞记录
                </div>
              ) : (
                filteredFindings.map((f) => {
                  const active = f.id === selectedFindingId;
                  const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
                  return (
                    <button
                      key={f.id}
                      type="button"
                      onClick={() => {
                        setSelectedFindingId(f.id);
                        setConfirmDeleteFindingId(null);
                      }}
                      className={`w-full text-left p-3 rounded-xl border transition-all ${
                        active
                          ? "border-[#1A1917]/75 bg-[#EEEAE0] dark:border-[#E8E2D6]/60 dark:bg-[#24221F]"
                          : "border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700 bg-[#FCFBF8] dark:bg-[#151412]"
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <span className="font-semibold text-sm text-slate-900 dark:text-slate-100 line-clamp-2">
                          {f.title}
                        </span>
                        <span className={`px-1.5 py-0.5 text-[11px] rounded border shrink-0 ${sev.cls}`}>
                          {sev.label}
                        </span>
                      </div>
                      <div className="flex items-center justify-between gap-2 mt-2 text-[11px] text-slate-400">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className="font-mono text-slate-500 dark:text-slate-300">
                            {f.vuln_type || "finding"}
                          </span>
                          <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300">
                            {f.status}
                          </span>
                        </div>
                        <span>{formatTimeAgo(f.created_at)}</span>
                      </div>
                    </button>
                  );
                })
              )}
            </div>

            {/* Finding Detail + Retest + PoC */}
            <div className="lg:col-span-7 sg-card p-4 sm:p-5 min-w-0">
              {!selectedFinding ? (
                <div className="py-16 text-center text-sm text-slate-400">
                  在左侧选择一个漏洞查看证据、PoC 与复测记录
                </div>
              ) : (
                <div className="space-y-4 min-w-0">
                  <div className="flex flex-col sm:flex-row sm:items-start sm:justify-between gap-3 pb-3 border-b border-slate-200 dark:border-slate-800">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2 flex-wrap">
                        <span
                          className={`px-2 py-0.5 text-xs rounded border ${
                            (RISK_BADGE[selectedFinding.severity] || RISK_BADGE.info).cls
                          }`}
                        >
                          {(RISK_BADGE[selectedFinding.severity] || RISK_BADGE.info).label}
                        </span>
                        <span className="text-xs font-mono text-slate-500 dark:text-slate-400">
                          #{selectedFinding.id} · {selectedFinding.vuln_type}
                        </span>
                        {selectedFinding.task_id && (
                          <span className="text-xs text-slate-400">任务 #{selectedFinding.task_id}</span>
                        )}
                      </div>
                      <h3 className="text-base font-bold text-slate-900 dark:text-slate-100 mt-1.5 break-words">
                        {selectedFinding.title}
                      </h3>
                    </div>

                    <div className="flex items-center gap-2 flex-wrap shrink-0">
                      <select
                        value={selectedFinding.status}
                        onChange={(e) => handlePatchFindingStatus(selectedFinding.id, e.target.value)}
                        className="sg-input py-1 px-2 text-xs w-auto"
                        aria-label="修改漏洞状态"
                      >
                        <option value="open">待确认 (open)</option>
                        <option value="confirmed">已确认 (confirmed)</option>
                        <option value="fixed">已修复 (fixed)</option>
                        <option value="false_positive">误报 (false_positive)</option>
                      </select>

                      <button
                        type="button"
                        onClick={() => handleOpenPoc(selectedFinding.id)}
                        className="sg-btn-secondary text-xs px-2.5 py-1.5"
                      >
                        <Terminal className="w-3.5 h-3.5" />
                        <span>查看 PoC</span>
                      </button>

                      {confirmDeleteFindingId === selectedFinding.id ? (
                        <div className="inline-flex items-center gap-1">
                          <button
                            type="button"
                            onClick={() => handleDeleteFinding(selectedFinding.id)}
                            className="sg-btn-danger text-xs px-2.5 py-1.5"
                          >
                            确认
                          </button>
                          <button
                            type="button"
                            onClick={() => setConfirmDeleteFindingId(null)}
                            className="sg-btn-secondary text-xs px-2 py-1.5"
                          >
                            取消
                          </button>
                        </div>
                      ) : (
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteFindingId(selectedFinding.id)}
                          className="sg-btn-danger text-xs px-2.5 py-1.5"
                          aria-label="删除漏洞"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      )}
                    </div>
                  </div>

                  <div>
                    <div className="text-xs font-semibold text-slate-500 dark:text-slate-400 mb-1">
                      摘要说明
                    </div>
                    <p className="text-sm text-slate-800 dark:text-slate-200 whitespace-pre-wrap break-words">
                      {selectedFinding.summary || "暂无摘要"}
                    </p>
                  </div>

                  <div>
                    <div className="text-xs font-semibold text-slate-500 dark:text-slate-400 mb-1">
                      原始证据 (Evidence)
                    </div>
                    <CodeBlock
                      label="evidence.json"
                      code={JSON.stringify(selectedFinding.evidence ?? {}, null, 2)}
                    />
                  </div>

                  {/* Retest Box */}
                  <div className="rounded-xl border border-slate-200 dark:border-slate-800 p-3.5 space-y-3 bg-slate-50/70 dark:bg-[#151412]">
                    <div className="flex items-center justify-between gap-2 flex-wrap">
                      <span className="text-xs font-semibold text-slate-700 dark:text-slate-200">
                        漏洞复测与验证 ({retests.length})
                      </span>
                      <button
                        type="button"
                        disabled={retestBusy}
                        onClick={() => handleRetestFinding(selectedFinding.id)}
                        className="sg-btn-primary text-xs px-3 py-1"
                      >
                        <Play className="w-3 h-3" />
                        <span>{retestBusy ? "复测中..." : "立即复测"}</span>
                      </button>
                    </div>
                    <input
                      className="sg-input text-xs py-1.5"
                      placeholder="可选：补充复测环境、新 Cookie 或验证要点..."
                      value={retestNote}
                      onChange={(e) => setRetestNote(e.target.value)}
                    />
                    {retests.length > 0 && (
                      <div className="space-y-2 max-h-40 overflow-y-auto">
                        {retests.map((rt) => (
                          <div
                            key={rt.id}
                            className="p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#1A1917] text-xs"
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className="font-semibold text-slate-900 dark:text-slate-100">
                                {rt.status}
                              </span>
                              <span className="text-slate-400">{formatDateTime(rt.created_at)}</span>
                            </div>
                            <p className="text-slate-600 dark:text-slate-300 mt-1 whitespace-pre-wrap break-words">
                              {rt.summary}
                            </p>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>

                  {/* Single Finding Detail Report */}
                  <div className="rounded-xl border border-slate-200 dark:border-slate-800 p-3.5 space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-semibold text-slate-700 dark:text-slate-200">
                        AI 详细报告 (Markdown)
                      </span>
                      <button
                        type="button"
                        disabled={findingReportBusy}
                        onClick={() => handleGenerateFindingReport(selectedFinding.id)}
                        className="sg-btn-secondary text-xs px-2.5 py-1"
                      >
                        <Eye className="w-3.5 h-3.5" />
                        <span>{findingReportBusy ? "生成中..." : "生成 / 刷新详报"}</span>
                      </button>
                    </div>
                    {findingReportMd ? (
                      <CodeBlock label="finding-report.md" code={findingReportMd} />
                    ) : (
                      <p className="text-xs text-slate-400">
                        尚未生成单漏洞详细 Markdown 报告，可点击右上角即时生成。
                      </p>
                    )}
                  </div>
                </div>
              )}
            </div>
          </div>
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
