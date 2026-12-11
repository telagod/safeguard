"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArchiveIcon,
  ArrowUpRightIcon,
  CheckIcon,
  FileTextIcon,
  FlaskConicalIcon,
  HistoryIcon,
  KeyRoundIcon,
  Loader2Icon,
  RefreshCwIcon,
  SparklesIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { FindingDeepenDialog, type FindingDeepenTarget } from "@/components/finding-deepen-dialog";
import { Markdown } from "@/components/markdown";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { OUTPUT_LANGUAGE_OPTIONS, type ReportLanguageSetting } from "@/lib/output-languages";
import type { ActionReport, Task } from "@/lib/types";
import { cn } from "@/lib/utils";

function fmtDate(ts?: string) {
  if (!ts) return "";
  return new Date(ts).toLocaleString(intlLocale);
}

function riskBadgeClass(risk?: string): string {
  switch ((risk ?? "").toLowerCase()) {
    case "critical":
      return "border-rose-500/40 bg-rose-500/12 text-rose-600 dark:text-rose-300";
    case "high":
      return "border-orange-500/40 bg-orange-500/12 text-orange-600 dark:text-orange-300";
    case "medium":
      return "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300";
    default:
      return "border-border bg-muted text-muted-foreground";
  }
}

const RISK_LABELS = new Map<string, () => string>([
  ["critical", () => t("Critical")],
  ["high", () => t("High")],
  ["medium", () => t("Medium")],
  ["low", () => t("Low")],
]);

const VERIFY_STATUS_LABELS = new Map<string, () => string>([
  ["retest_verified", () => t("Retest verified")],
  ["limited_usable", () => t("Quota limited")],
  ["observed_usable", () => t("Observed usable")],
  ["unverified", () => t("Unverified")],
]);

function riskLabel(risk?: string): string {
  const fn = RISK_LABELS.get((risk ?? "").toLowerCase());
  return fn ? fn() : (risk ?? "").toUpperCase();
}

function verifyStatusLabel(status?: string): string {
  const fn = VERIFY_STATUS_LABELS.get((status ?? "").toLowerCase());
  return fn ? fn() : (status ?? "");
}

function generatedByLabel(gen?: string): string {
  return gen === "briefing-llm" ? t("AI synthesized") : t("Rule summary");
}

export function BriefingsWorkbench() {
  const [reports, setReports] = React.useState<ActionReport[]>([]);
  const [counts, setCounts] = React.useState({ total: 0, unread: 0, read: 0, archived: 0 });
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [statusFilter, setStatusFilter] = React.useState<string>("all");
  const [taskIdFilter, setTaskIdFilter] = React.useState<string>("all");
  const [audience, setAudience] = React.useState<"bug_bounty" | "blue_team" | "executive">("bug_bounty");
  const [reportLang, setReportLang] = React.useState<ReportLanguageSetting>("follow");
  const [useLLM, setUseLLM] = React.useState(true);
  const [selectedId, setSelectedId] = React.useState<number | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [generating, setGenerating] = React.useState(false);
  const [deepenTarget, setDeepenTarget] = React.useState<FindingDeepenTarget | null>(null);

  const load = React.useCallback(() => {
    setLoading(true);
    api
      .listActionReports({
        status: statusFilter,
        task_id: taskIdFilter !== "all" ? Number(taskIdFilter) : undefined,
        limit: 80,
      })
      .then((res) => {
        setReports(res.reports);
        if (res.counts) setCounts(res.counts);
        setSelectedId((prev) => (prev && res.reports.some((r) => r.id === prev) ? prev : (res.reports[0]?.id ?? null)));
      })
      .catch((e) => toast.error((e as Error).message))
      .finally(() => setLoading(false));
  }, [statusFilter, taskIdFilter]);

  React.useEffect(() => {
    load();
  }, [load]);

  React.useEffect(() => {
    api
      .tasks()
      .then((r) => setTasks(r.tasks ?? []))
      .catch(() => setTasks([]));
  }, []);

  const selected = React.useMemo(() => reports.find((r) => r.id === selectedId) ?? null, [reports, selectedId]);

  async function generateBriefing(explicitTaskId?: number) {
    setGenerating(true);
    try {
      const tid = explicitTaskId ?? (taskIdFilter !== "all" ? Number(taskIdFilter) : undefined);
      const created = await api.generateLivingBriefing({
        task_id: tid,
        audience,
        language: reportLang !== "follow" ? reportLang : undefined,
        use_llm: useLLM,
      });
      toast.success(t("Living briefing v{rev} synced", { rev: created.revision ?? 1 }));
      if (created.synthesis_note) {
        toast.warning(created.synthesis_note);
      }
      setSelectedId(created.id);
      load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setGenerating(false);
    }
  }

  async function setReportStatus(id: number, status: "unread" | "read" | "archived") {
    try {
      await api.setActionReportStatus(id, status);
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function removeReport(id: number) {
    try {
      await api.deleteActionReport(id);
      toast.success(t("Briefing deleted"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 p-4 md:p-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold tracking-tight">
            <FileTextIcon className="size-5 text-primary" />
            {t("Action Briefings")}
          </h1>
          <p className="text-muted-foreground text-sm">
            {t("Living battle briefings with plaintext verified loot, executable PoC commands, and revision history.")}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Select value={taskIdFilter} onValueChange={setTaskIdFilter}>
            <SelectTrigger className="h-8 w-52 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All tasks (global briefing)")}</SelectItem>
              {tasks.map((task) => (
                <SelectItem key={task.id} value={String(task.id)}>
                  #{task.id} · {task.name || task.description}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <Select value={audience} onValueChange={(v) => setAudience(v as "bug_bounty" | "blue_team" | "executive")}>
            <SelectTrigger className="h-8 w-32 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="bug_bounty">{t("Bug Bounty")}</SelectItem>
              <SelectItem value="blue_team">{t("Blue Team")}</SelectItem>
              <SelectItem value="executive">{t("Executive")}</SelectItem>
            </SelectContent>
          </Select>

          <Select value={reportLang} onValueChange={(v) => setReportLang(v as ReportLanguageSetting)}>
            <SelectTrigger className="h-8 w-44 text-xs" aria-label={t("Report language")}>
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

          <label htmlFor="briefing-ai-switch" className="flex items-center gap-1.5 rounded-md border px-2 py-1 text-xs">
            <Switch id="briefing-ai-switch" checked={useLLM} onCheckedChange={setUseLLM} />
            <SparklesIcon className="size-3.5 text-amber-500" />
            <span>{t("AI synthesis")}</span>
          </label>

          <Button size="sm" disabled={generating} onClick={() => void generateBriefing()}>
            {generating ? (
              <Loader2Icon className="mr-1.5 size-3.5 animate-spin" />
            ) : (
              <RefreshCwIcon className="mr-1.5 size-3.5" />
            )}
            {generating ? t("Synthesizing…") : t("Generate / Sync Briefing")}
          </Button>
        </div>
      </div>

      {/* Filter pills */}
      <div className="flex flex-wrap items-center gap-1.5">
        {(
          [
            ["all", t("All"), counts.total],
            ["unread", t("Unread"), counts.unread],
            ["read", t("Read"), counts.read],
            ["archived", t("Archived"), counts.archived],
          ] as const
        ).map(([key, label, count]) => (
          <Button
            key={key}
            size="sm"
            variant={statusFilter === key ? "default" : "outline"}
            className="h-7 gap-1.5 px-2.5 text-xs"
            onClick={() => setStatusFilter(key)}
          >
            <span>{label}</span>
            <span className="font-mono text-[10px] opacity-80">{count}</span>
          </Button>
        ))}
      </div>

      {/* Split Pane */}
      <div className="grid min-h-0 flex-1 gap-4 lg:grid-cols-12">
        {/* Left List */}
        <Card className="flex flex-col overflow-hidden py-0 lg:col-span-4">
          <div className="divide-y overflow-auto">
            {loading && reports.length === 0 ? (
              <div className="text-muted-foreground p-6 text-center text-xs">{t("Loading…")}</div>
            ) : reports.length === 0 ? (
              <div className="text-muted-foreground p-6 text-center text-xs">
                {t("No briefings yet. Click Generate / Sync Briefing above to compile active findings and loot.")}
              </div>
            ) : (
              reports.map((r) => {
                const active = r.id === selected?.id;
                const lootLen = r.loot_items?.length ?? 0;
                return (
                  <button
                    key={r.id}
                    type="button"
                    onClick={() => setSelectedId(r.id)}
                    className={cn(
                      "flex w-full flex-col gap-1.5 px-3.5 py-3 text-left transition-colors",
                      active ? "bg-primary/8 border-l-2 border-l-primary" : "hover:bg-muted/50",
                    )}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-1.5">
                        {r.status === "unread" && <span className="size-2 shrink-0 rounded-full bg-rose-500" />}
                        <span className="truncate text-sm font-medium">{r.title}</span>
                      </div>
                      <Badge variant="outline" className="shrink-0 font-mono text-[10px]">
                        v{r.revision ?? 1}
                      </Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                      <Badge
                        variant="outline"
                        className={cn("px-1.5 py-0 text-[10px]", riskBadgeClass(r.risk_level ?? r.severity))}
                      >
                        {riskLabel(r.risk_level ?? r.severity)}
                      </Badge>
                      <span className="text-muted-foreground">
                        {t("{loot} loot · {findings} findings", { loot: lootLen, findings: r.finding_count ?? 0 })}
                      </span>
                    </div>
                    {r.change_summary && (
                      <p className="text-muted-foreground line-clamp-1 text-[11px]">{r.change_summary}</p>
                    )}
                  </button>
                );
              })
            )}
          </div>
        </Card>

        {/* Right Detail */}
        <div className="flex min-h-0 flex-col gap-3 overflow-auto lg:col-span-8">
          {!selected ? (
            <Card className="p-8 text-center text-sm text-muted-foreground">
              {t("Select a briefing on the left or generate a new one.")}
            </Card>
          ) : (
            <>
              <Card>
                <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2">
                  <div className="space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <CardTitle className="text-base">{selected.title}</CardTitle>
                      <Badge variant="outline" className="font-mono text-[10px]">
                        v{selected.revision ?? 1}
                      </Badge>
                      <Badge
                        variant="outline"
                        className={cn("text-[10px]", riskBadgeClass(selected.risk_level ?? selected.severity))}
                      >
                        {riskLabel(selected.risk_level ?? selected.severity)}
                      </Badge>
                      <Badge variant="secondary" className="text-[10px]">
                        {generatedByLabel(selected.generated_by)}
                      </Badge>
                    </div>
                    <CardDescription className="text-xs">
                      {selected.change_summary || fmtDate(selected.updated_at)}
                    </CardDescription>
                  </div>

                  <div className="flex flex-wrap items-center gap-1.5">
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={generating}
                      onClick={() => void generateBriefing(selected.task_id ?? undefined)}
                    >
                      <RefreshCwIcon className="mr-1 size-3.5" />
                      {t("Refresh v+1")}
                    </Button>
                    {selected.status !== "read" ? (
                      <Button size="sm" variant="outline" onClick={() => void setReportStatus(selected.id, "read")}>
                        <CheckIcon className="mr-1 size-3.5" />
                        {t("Mark read")}
                      </Button>
                    ) : (
                      <Button size="sm" variant="outline" onClick={() => void setReportStatus(selected.id, "unread")}>
                        {t("Mark unread")}
                      </Button>
                    )}
                    {selected.status !== "archived" && (
                      <Button size="sm" variant="outline" onClick={() => void setReportStatus(selected.id, "archived")}>
                        <ArchiveIcon className="mr-1 size-3.5" />
                        {t("Archive")}
                      </Button>
                    )}
                    <CopyButton text={selected.body_md} successMessage={t("Briefing markdown copied")} />
                    <Button
                      size="icon"
                      variant="ghost"
                      className="size-8 text-destructive"
                      onClick={() => void removeReport(selected.id)}
                      aria-label={t("Delete")}
                    >
                      <Trash2Icon className="size-3.5" />
                    </Button>
                  </div>
                </CardHeader>
              </Card>

              {/* Verified Plaintext Loot */}
              {(selected.loot_items?.length ?? 0) > 0 && (
                <Card>
                  <CardHeader>
                    <CardTitle className="flex items-center gap-2 text-sm">
                      <KeyRoundIcon className="size-4 text-emerald-500" />
                      {t("Verified Loot & Plaintext Credentials ({count})", {
                        count: selected.loot_items?.length ?? 0,
                      })}
                    </CardTitle>
                  </CardHeader>
                  <CardContent className="grid gap-3">
                    {selected.loot_items?.map((item, idx) => (
                      <div
                        key={`${item.finding_id ?? "item"}-${idx}`}
                        className="rounded-lg border bg-muted/20 p-3 text-xs"
                      >
                        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-1.5 font-medium">
                            {item.value_tier && (
                              <Badge variant="outline" className="font-mono text-[10px]">
                                {item.value_tier}
                              </Badge>
                            )}
                            <Badge variant="secondary" className="font-mono text-[10px]">
                              {verifyStatusLabel(item.verify_status)}
                            </Badge>
                            <span>{item.title}</span>
                          </div>
                          {item.finding_id && (
                            <div className="flex items-center gap-1">
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                className="h-6 px-2 text-xs"
                                onClick={() =>
                                  setDeepenTarget({
                                    finding_id: String(item.finding_id),
                                    task_id: selected?.task_id ? String(selected.task_id) : undefined,
                                    name: item.title,
                                    vulnclass: item.kind,
                                    severity: selected?.severity,
                                    summary: item.capability,
                                  })
                                }
                              >
                                <FlaskConicalIcon className="mr-1 size-3" />
                                {t("Deepen")}
                              </Button>
                              <Button asChild size="sm" variant="ghost" className="h-6 px-2 text-xs">
                                <Link href={`/function/findings/detail?id=${item.finding_id}`}>
                                  #{item.finding_id}
                                  <ArrowUpRightIcon className="ml-1 size-3" />
                                </Link>
                              </Button>
                            </div>
                          )}
                        </div>
                        {item.target && <div className="text-muted-foreground mb-1 font-mono">{item.target}</div>}
                        {item.capability && <p className="mb-2 leading-relaxed">{item.capability}</p>}
                        {item.verify_proof && <p className="text-muted-foreground mb-2">{item.verify_proof}</p>}
                        {item.quota_note && <p className="text-muted-foreground mb-2">{item.quota_note}</p>}
                        {item.secret_plain && (
                          <div className="mb-2 flex items-center justify-between gap-2 rounded border bg-background px-2.5 py-1.5 font-mono text-[11px]">
                            <span className="min-w-0 break-all">{item.secret_plain}</span>
                            <CopyButton text={item.secret_plain} successMessage={t("Credential copied")} />
                          </div>
                        )}
                        {item.verify_cmd && (
                          <div className="flex items-center justify-between gap-2 rounded border bg-background px-2.5 py-1.5 font-mono text-[11px]">
                            <span className="min-w-0 break-all">{item.verify_cmd}</span>
                            <CopyButton text={item.verify_cmd} successMessage={t("Command copied")} />
                          </div>
                        )}
                      </div>
                    ))}
                  </CardContent>
                </Card>
              )}

              {/* Plain-Language Briefing Blocks */}
              <div className="grid gap-3 md:grid-cols-2">
                <Card>
                  <CardHeader className="pb-2">
                    <CardTitle className="text-sm">{t("What is it")}</CardTitle>
                  </CardHeader>
                  <CardContent className="text-xs leading-relaxed">
                    <Markdown text={selected.what_is_it || "—"} />
                  </CardContent>
                </Card>
                <Card>
                  <CardHeader className="pb-2">
                    <CardTitle className="text-sm">{t("What can it do")}</CardTitle>
                  </CardHeader>
                  <CardContent className="text-xs leading-relaxed">
                    <Markdown text={selected.what_can_it_do || selected.impact_md || "—"} />
                  </CardContent>
                </Card>
              </div>

              {(selected.how_to_use || selected.reproduction_md) && (
                <Card>
                  <CardHeader className="pb-2">
                    <CardTitle className="text-sm">{t("How to verify & use")}</CardTitle>
                  </CardHeader>
                  <CardContent className="text-xs leading-relaxed">
                    <Markdown text={selected.how_to_use || selected.reproduction_md} />
                  </CardContent>
                </Card>
              )}

              <Card>
                <CardHeader className="pb-2">
                  <CardTitle className="text-sm">{t("Next steps")}</CardTitle>
                </CardHeader>
                <CardContent className="text-xs leading-relaxed">
                  <Markdown text={selected.next_steps || selected.remediation_md || "—"} />
                </CardContent>
              </Card>

              {/* Revision History */}
              {(selected.history?.length ?? 0) > 0 && (
                <Card>
                  <CardHeader className="pb-2">
                    <CardTitle className="flex items-center gap-1.5 text-sm">
                      <HistoryIcon className="size-4" />
                      {t("Revision history")}
                    </CardTitle>
                  </CardHeader>
                  <CardContent className="grid gap-1.5 text-xs">
                    {selected.history?.map((h) => (
                      <div
                        key={h.revision}
                        className="flex flex-wrap items-center justify-between gap-2 border-b pb-1.5 last:border-b-0"
                      >
                        <span>
                          <Badge variant="outline" className="mr-2 font-mono text-[10px]">
                            v{h.revision}
                          </Badge>
                          {h.change_summary || h.title}
                        </span>
                        <span className="text-muted-foreground font-mono text-[11px]">{fmtDate(h.updated_at)}</span>
                      </div>
                    ))}
                  </CardContent>
                </Card>
              )}
            </>
          )}
        </div>
      </div>

      <FindingDeepenDialog
        open={deepenTarget !== null}
        finding={deepenTarget}
        onOpenChange={(open) => {
          if (!open) setDeepenTarget(null);
        }}
      />
    </div>
  );
}
