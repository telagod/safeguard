"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  ArrowLeftIcon,
  ArrowUpRightIcon,
  FlaskConicalIcon,
  Loader2Icon,
  MessageSquareIcon,
  ShieldAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ThemeToggleButton } from "@/app/(main)/_components/main-content";
import { CopyButton } from "@/components/copy-button";
import { FindingDeepenDialog } from "@/components/finding-deepen-dialog";
import { FindingLootChatsPanel } from "@/components/finding-loot-chats-panel";
import { FindingRetestPanel } from "@/components/finding-retest-panel";
import { FindingTrafficPanel } from "@/components/finding-traffic-panel";
import { FunnelActionReportPanel } from "@/components/funnel-action-report-panel";
import { Markdown } from "@/components/markdown";
import { ScrollToEndArea } from "@/components/scroll-to-bottom-button";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { findingCategoryMeta, vulnClassLabel } from "@/lib/finding-taxonomy-meta";
import { findingReturnHref } from "@/lib/navigation";
import { statusMeta } from "@/lib/status";
import type { Finding, FindingReportState, FindingStatus, Severity } from "@/lib/types";
import { cn } from "@/lib/utils";

import {
  FINDING_REPORT_STATES,
  REPORT_STATE_META,
  ReportStateBadge,
  VerificationBadge,
} from "../_components/findings-table";
import { useFindingWrites } from "../_state/use-finding-writes";
import { FindingLineageView } from "./lineage";

const SEVERITIES: Severity[] = ["critical", "high", "medium", "low"];
const FINDING_STATUSES: FindingStatus[] = [
  "pending",
  "in_progress",
  "confirmed",
  "resolved",
  "fixed",
  "false_positive",
  "ignored",
  "duplicate",
  "risk_accepted",
  "sealed",
];

function fmtTime(ts: string) {
  return new Date(ts).toLocaleString(intlLocale);
}

function verificationSource(source?: string) {
  switch (source) {
    case "report":
      return t("Report");
    case "retest":
      return t("Retest");
    case "verifier":
      return t("Verifier");
    case "assessment":
      return t("Assessment");
    case "legacy":
      return t("Legacy");
    default:
      return source?.trim() ? source : t("Unknown");
  }
}

function verificationClaim(claim?: string) {
  switch (claim) {
    case "quotes_matched":
      return t("Quotes matched");
    case "quotes_unconfirmed":
      return t("Quotes unconfirmed");
    case "reproduced":
      return t("Reproduced");
    case "fixed":
      return t("Fixed");
    case "confirmed":
      return t("Confirmed");
    case "rejected":
      return t("Rejected");
    case "evidence_changed":
      return t("Evidence changed");
    case "verified":
      return t("Verified");
    case "unverified":
      return t("Unverified");
    default:
      return claim?.trim() ? claim : t("Unknown");
  }
}

// FieldRow is one label/value line in the right-hand status panel.
function FieldRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-4 py-2">
      <span className="shrink-0 pt-0.5 text-[11px] text-muted-foreground">{label}</span>
      <div className="flex min-w-0 flex-1 flex-col items-end gap-1 overflow-hidden text-right text-xs">{children}</div>
    </div>
  );
}

function FindingDetailRoute() {
  const searchParams = useSearchParams();
  const id = searchParams.get("id") ?? "";
  const backHref = findingReturnHref(searchParams.get("from_task") ?? searchParams.get("context_task"));
  const contextTaskId = searchParams.get("context_task") ?? "";
  return (
    <FindingDetailInner
      key={JSON.stringify([id, contextTaskId])}
      id={id}
      contextTaskId={contextTaskId}
      backHref={backHref}
    />
  );
}

function FindingDetailInner({ id, contextTaskId, backHref }: { id: string; contextTaskId: string; backHref: string }) {
  const router = useRouter();
  const [finding, setFinding] = React.useState<Finding | null>(null);
  const [loaded, setLoaded] = React.useState(false);
  const { pendingIds, beginWrite } = useFindingWrites();
  const saving = pendingIds.has(id);
  const [deepenOpen, setDeepenOpen] = React.useState(false);
  const [startingChat, setStartingChat] = React.useState(false);
  const [tab, setTab] = useQueryState("tab", "overview", ["overview", "lineage"]);

  const openFindingChat = React.useCallback(async () => {
    const targetId = finding?.finding_id ?? finding?.id;
    if (!targetId || startingChat) return;
    setStartingChat(true);
    try {
      const res = await api.startFindingChat(targetId);
      router.push(`/chat?c=${res.conversation.id}`);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setStartingChat(false);
    }
  }, [finding, router, startingChat]);

  const load = React.useCallback(() => {
    if (!id) {
      setLoaded(true);
      return;
    }
    api
      .getFinding(id, contextTaskId || undefined)
      .then((f) => setFinding(f))
      .catch(() => setFinding(null))
      .finally(() => setLoaded(true));
  }, [contextTaskId, id]);
  React.useEffect(() => {
    load();
  }, [load]);

  const changeSeverity = React.useCallback(
    async (next: Severity) => {
      if (!finding || finding.inherited || next === finding.severity) return;
      const finish = beginWrite([id]);
      if (!finish) return;
      try {
        const updated = await api.setFindingSeverity(id, next);
        setFinding(updated);
        toast.success(t('Severity changed to "{label}"', { label: statusMeta("severity", next).label }));
      } catch (e) {
        toast.error(t("Update failed: {error}", { error: (e as Error).message }));
      } finally {
        finish();
      }
    },
    [beginWrite, finding, id],
  );

  const changeStatus = React.useCallback(
    async (next: FindingStatus) => {
      if (!finding || finding.inherited || next === finding.status) return;
      const finish = beginWrite([id]);
      if (!finish) return;
      try {
        const updated = await api.setFindingStatus(id, next);
        setFinding(updated);
        toast.success(t('Status changed to "{label}"', { label: statusMeta("finding", next).label }));
      } catch (e) {
        toast.error(t("Update failed: {error}", { error: (e as Error).message }));
      } finally {
        finish();
      }
    },
    [beginWrite, finding, id],
  );

  const changeReportState = React.useCallback(
    async (next: FindingReportState) => {
      if (!finding || finding.inherited || next === (finding.report_state ?? "none")) return;
      const finish = beginWrite([id]);
      if (!finish) return;
      try {
        const updated = await api.setFindingReportState(id, next);
        setFinding(updated);
        toast.success(t('Report stage changed to "{label}"', { label: REPORT_STATE_META[next].label }));
      } catch (e) {
        toast.error(t("Update failed: {error}", { error: (e as Error).message }));
      } finally {
        finish();
      }
    },
    [beginWrite, finding, id],
  );

  if (!finding) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-10 text-center">
        <p className="text-muted-foreground">{loaded ? t("Finding {id} not found", { id }) : t("Loading…")}</p>
        {loaded && (
          <Button asChild variant="outline">
            <Link href={backHref}>
              <ArrowLeftIcon /> {t("Back to findings")}
            </Link>
          </Button>
        )}
      </div>
    );
  }

  const title = finding.name || finding.vulnclass || t("Uncategorized");

  return (
    <Tabs
      value={tab}
      onValueChange={setTab}
      data-viewport-lock="true"
      className="flex min-h-0 flex-1 flex-col gap-0 overflow-hidden"
    >
      {/* Sticky header */}
      <header className="sticky top-0 z-20 flex shrink-0 flex-col gap-1 border-border/80 border-b bg-[var(--surface-header)] px-3 pt-2 pb-1 backdrop-blur-md lg:px-4">
        <div className="flex flex-wrap items-center gap-2">
          <SidebarTrigger className="-ml-1 size-7 text-muted-foreground hover:text-foreground" />
          <Button asChild variant="ghost" size="icon-sm" className="size-7 text-muted-foreground hover:text-foreground">
            <Link href={backHref} aria-label={t("Back to findings")}>
              <ArrowLeftIcon className="size-3.5" />
            </Link>
          </Button>
          <ShieldAlertIcon className="size-3.5 shrink-0 text-muted-foreground" />
          <h1 className="min-w-0 max-w-xl truncate font-semibold text-[14px] tracking-tight" title={title}>
            {title}
          </h1>
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
            #{finding.id}
          </code>
          <Separator orientation="vertical" className="mx-0.5 data-[orientation=vertical]:h-3.5" />
          <StatusBadge domain="severity" value={finding.severity} dot />
          <StatusBadge domain="finding" value={finding.status} dot />
          <ReportStateBadge state={finding.report_state} />
          <VerificationBadge finding={finding} />
          {finding.qualification === "sealed" && (
            <Badge variant="outline" className="h-5 text-[11px]" title={finding.qualification_reason || undefined}>
              {t("Sealed")}
            </Badge>
          )}
          {(finding.occurrence_count ?? 1) > 1 && (
            <Badge variant="secondary" className="h-5 font-mono text-[11px]">
              ×{finding.occurrence_count}
            </Badge>
          )}
          {finding.finding_category && (
            <Badge
              variant="outline"
              className={cn("h-5 text-[11px]", findingCategoryMeta(finding.finding_category).badgeClass)}
            >
              {findingCategoryMeta(finding.finding_category).label}
            </Badge>
          )}
          {finding.inherited && finding.source_task_id && (
            <Badge variant="outline" className="h-5 text-[11px]">
              {t("Source task #{id} · read-only", { id: finding.source_task_id })}
            </Badge>
          )}
          <div className="ml-auto flex items-center gap-1.5">
            <Button
              size="sm"
              variant="outline"
              className="h-7 gap-1.5 text-xs"
              disabled={startingChat}
              onClick={openFindingChat}
            >
              {startingChat ? (
                <Loader2Icon className="size-3.5 animate-spin" />
              ) : (
                <MessageSquareIcon className="size-3.5" />
              )}
              {t("Chat")}
            </Button>
            {!finding.inherited && (
              <Button size="sm" variant="default" className="h-7 gap-1.5 text-xs" onClick={() => setDeepenOpen(true)}>
                <FlaskConicalIcon className="size-3.5" />
                {t("Deepen")}
              </Button>
            )}
            <ThemeToggleButton />
          </div>
        </div>
        <TabsList variant="line" className="max-w-full gap-1 overflow-x-auto overflow-y-hidden pb-px">
          <TabsTrigger value="overview" className="px-2.5 pb-1.5 text-[12.5px]">
            {t("Overview")}
          </TabsTrigger>
          <TabsTrigger value="lineage" className="px-2.5 pb-1.5 text-[12.5px]">
            {t("Exploration graph")}
          </TabsTrigger>
        </TabsList>
      </header>

      {/* Tab content */}
      <div className="min-h-0 flex-1 overflow-y-auto p-3 lg:px-4">
        {/* Overview: left (digest + evidence) / right (status panel) */}
        <TabsContent value="overview" className="mt-0">
          <div className="grid gap-3 lg:grid-cols-[minmax(0,1fr)_290px]">
            {/* Left column */}
            <div className="flex min-w-0 flex-col gap-3">
              <Card size="sm">
                <CardHeader className="border-border/60 border-b bg-muted/20 py-2">
                  <CardTitle className="font-semibold text-[12.5px]">{t("Digest")}</CardTitle>
                </CardHeader>
                <CardContent className="py-2.5">
                  <p className="whitespace-pre-wrap text-[13px] leading-relaxed">
                    {finding.summary || t("(no digest)")}
                  </p>
                </CardContent>
              </Card>
              <Card size="sm">
                <CardHeader className="border-border/60 border-b bg-muted/20 py-2">
                  <CardTitle className="font-semibold text-[12.5px]">{t("Evidence / PoC")}</CardTitle>
                </CardHeader>
                <CardContent className="py-2.5">
                  {finding.evidence ? (
                    <ScrollToEndArea
                      contentKey={finding.evidence}
                      viewportClassName="max-h-[42vh] rounded-md border border-border/70 bg-muted/40 px-3 py-2"
                    >
                      <pre className="whitespace-pre-wrap font-mono text-xs leading-relaxed">{finding.evidence}</pre>
                    </ScrollToEndArea>
                  ) : (
                    <p className="text-muted-foreground text-xs">{t("(no evidence)")}</p>
                  )}
                </CardContent>
              </Card>
              <FindingTrafficPanel
                key={`traffic-${id}`}
                findingId={id}
                contextTask={contextTaskId || undefined}
                readOnly={finding.inherited}
                onChanged={load}
              />
              <FindingRetestPanel key={`retest-${id}`} findingId={id} readOnly={finding.inherited} onCompleted={load} />
              <FunnelActionReportPanel finding={finding} onUpdated={setFinding} />
              <FindingLootChatsPanel key={`loot-${id}`} findingId={id} readOnly={finding.inherited} onUpdated={load} />
              {(finding.qualification || (finding.sources && finding.sources.length > 0)) && (
                <Card>
                  <CardHeader>
                    <CardTitle className="text-sm">{t("Validation & Source Aggregation")}</CardTitle>
                  </CardHeader>
                  <CardContent className="space-y-2 text-xs">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge variant={finding.qualification === "qualified" ? "secondary" : "outline"}>
                        {finding.qualification === "qualified"
                          ? t("Qualified")
                          : finding.qualification === "sealed"
                            ? t("Sealed")
                            : t("Unverified")}
                      </Badge>
                      {finding.qualification_reason && (
                        <span className="font-mono text-muted-foreground">{finding.qualification_reason}</span>
                      )}
                      <span className="text-muted-foreground">
                        {t("Occurrences")}: {finding.occurrence_count ?? 1}
                      </span>
                    </div>
                    {finding.qualification_detail && (
                      <div className="grid gap-1 text-muted-foreground sm:grid-cols-2">
                        {typeof finding.qualification_detail.spend_capacity_usd === "number" && (
                          <span>
                            {t("Spend capacity")}: ${Number(finding.qualification_detail.spend_capacity_usd).toFixed(2)}
                          </span>
                        )}
                        <span>
                          {t("Model callable")}:{" "}
                          {finding.qualification_detail.model_callable === true ? t("Yes") : t("No")}
                        </span>
                      </div>
                    )}
                    {finding.sources && finding.sources.length > 0 && (
                      <ul className="space-y-1">
                        {finding.sources.map((src, idx) => (
                          <li key={`${src.key ?? ""}-${idx}`} className="rounded bg-muted/40 px-2 py-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="font-medium">{src.title || src.key || t("Source")}</span>
                              {src.severity && (
                                <Badge variant="outline" className="text-[10px]">
                                  {src.severity}
                                </Badge>
                              )}
                              {(src.seen_count ?? 1) > 1 && (
                                <Badge variant="secondary" className="font-mono text-[10px]">
                                  ×{src.seen_count}
                                </Badge>
                              )}
                            </div>
                            {src.url && (
                              <div className="break-all font-mono text-[11px] text-muted-foreground">{src.url}</div>
                            )}
                            {src.last_seen_at && (
                              <div className="text-[11px] text-muted-foreground">{src.last_seen_at}</div>
                            )}
                          </li>
                        ))}
                      </ul>
                    )}
                  </CardContent>
                </Card>
              )}
              {finding.intel_meta && Object.keys(finding.intel_meta).length > 0 && (
                <Card>
                  <CardHeader>
                    <CardTitle className="text-sm">{t("Deep-Dive Intelligence & Verification")}</CardTitle>
                  </CardHeader>
                  <CardContent className="space-y-2 text-xs">
                    {typeof finding.intel_meta.liveness === "string" && finding.intel_meta.liveness && (
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-muted-foreground">{t("Liveness")}</span>
                        <Badge variant="secondary" className="font-mono text-[11px]">
                          {finding.intel_meta.liveness}
                        </Badge>
                      </div>
                    )}
                    {typeof finding.intel_meta.quota_or_permissions === "string" &&
                      finding.intel_meta.quota_or_permissions && (
                        <div className="space-y-1">
                          <span className="text-muted-foreground">{t("Permission & Quota Scope")}</span>
                          <p className="whitespace-pre-wrap rounded bg-muted/50 p-2">
                            {finding.intel_meta.quota_or_permissions}
                          </p>
                        </div>
                      )}
                    {typeof finding.intel_meta.verify_cmd === "string" && finding.intel_meta.verify_cmd && (
                      <div className="space-y-1">
                        <span className="text-muted-foreground">{t("Reproduction Command")}</span>
                        <div className="flex items-center justify-between gap-2 rounded border bg-muted/40 px-2.5 py-1.5 font-mono text-[11px]">
                          <span className="min-w-0 break-all">{finding.intel_meta.verify_cmd}</span>
                          <CopyButton text={finding.intel_meta.verify_cmd} successMessage={t("Command copied")} />
                        </div>
                      </div>
                    )}
                    {Array.isArray(finding.intel_meta.related_resources) &&
                      finding.intel_meta.related_resources.length > 0 && (
                        <div className="space-y-1">
                          <span className="text-muted-foreground">{t("Related Resources / Lateral Targets")}</span>
                          <div className="flex flex-wrap gap-1">
                            {finding.intel_meta.related_resources.map((res) => (
                              <code key={String(res)} className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px]">
                                {String(res)}
                              </code>
                            ))}
                          </div>
                        </div>
                      )}
                    {typeof finding.intel_meta.supplementary_evidence === "string" &&
                      finding.intel_meta.supplementary_evidence && (
                        <div className="space-y-1">
                          <span className="text-muted-foreground">{t("Supplementary Proof")}</span>
                          <pre className="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted/50 p-2 font-mono text-[11px]">
                            {finding.intel_meta.supplementary_evidence}
                          </pre>
                        </div>
                      )}
                  </CardContent>
                </Card>
              )}
              {finding.counterevidence?.trim() && (
                <Card size="sm">
                  <CardHeader className="border-border/60 border-b bg-muted/20 py-2">
                    <CardTitle className="font-semibold text-[12.5px]">{t("Counterevidence")}</CardTitle>
                  </CardHeader>
                  <CardContent className="py-2.5">
                    <p className="whitespace-pre-wrap text-[13px] leading-relaxed">{finding.counterevidence}</p>
                  </CardContent>
                </Card>
              )}
              {finding.confidence_rationale?.trim() && (
                <Card size="sm">
                  <CardHeader className="border-border/60 border-b bg-muted/20 py-2">
                    <CardTitle className="font-semibold text-[12.5px]">{t("Confidence rationale")}</CardTitle>
                  </CardHeader>
                  <CardContent className="py-2.5">
                    <p className="whitespace-pre-wrap text-[13px] leading-relaxed">{finding.confidence_rationale}</p>
                  </CardContent>
                </Card>
              )}
              {/* Below evidence: detailed report (rendered Markdown) */}
              <Card size="sm">
                <CardHeader className="flex-row items-center justify-between border-border/60 border-b bg-muted/20 py-2">
                  <CardTitle className="font-semibold text-[12.5px]">{t("Detailed report")}</CardTitle>
                  {finding.report && <CopyButton text={finding.report} successMessage={t("Detailed report copied")} />}
                </CardHeader>
                <CardContent className="py-2.5">
                  {finding.report_stale ? (
                    <Alert className="mb-2.5">
                      <AlertDescription>
                        {t("Traffic evidence has changed; the detailed report is pending an update.")}
                      </AlertDescription>
                    </Alert>
                  ) : null}
                  {finding.report ? (
                    <ScrollToEndArea
                      contentKey={finding.report}
                      viewportClassName="max-h-[60vh] rounded-md border border-border/70 bg-muted/20 p-3.5"
                    >
                      <Markdown text={finding.report} />
                    </ScrollToEndArea>
                  ) : (
                    <p className="text-muted-foreground text-xs">{t("No detailed report yet.")}</p>
                  )}
                </CardContent>
              </Card>
            </div>

            {/* Right column: status panel */}
            <Card size="sm" className="h-fit lg:sticky lg:top-0">
              <CardHeader className="border-border/60 border-b bg-muted/20 py-2">
                <CardTitle className="font-semibold text-[12.5px]">{t("Status")}</CardTitle>
              </CardHeader>
              <CardContent className="divide-y divide-border/60 px-3 py-1">
                {/* Weakness ID */}
                <FieldRow label={t("Weakness ID")}>
                  <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-muted-foreground text-xs">
                    #{finding.id}
                  </code>
                </FieldRow>

                {/* Severity */}
                <FieldRow label={t("Severity")}>
                  {finding.inherited ? (
                    <StatusBadge domain="severity" value={finding.severity} dot />
                  ) : (
                    <Select
                      disabled={saving}
                      value={finding.severity}
                      onValueChange={(v) => changeSeverity(v as Severity)}
                    >
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="severity" value={finding.severity} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {SEVERITIES.map((sv) => (
                            <SelectItem key={sv} value={sv}>
                              {statusMeta("severity", sv).label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                {/* Triage status */}
                <FieldRow label={t("Triage status")}>
                  {finding.inherited ? (
                    <StatusBadge domain="finding" value={finding.status} dot />
                  ) : (
                    <Select
                      disabled={saving}
                      value={finding.status}
                      onValueChange={(v) => changeStatus(v as FindingStatus)}
                    >
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="finding" value={finding.status} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {FINDING_STATUSES.map((st) => (
                            <SelectItem key={st} value={st}>
                              {statusMeta("finding", st).label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                <FieldRow label={t("Report stage")}>
                  {finding.inherited ? (
                    <ReportStateBadge state={finding.report_state} />
                  ) : (
                    <Select
                      disabled={saving}
                      value={finding.report_state ?? "none"}
                      onValueChange={(v) => changeReportState(v as FindingReportState)}
                    >
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <ReportStateBadge state={finding.report_state} />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {FINDING_REPORT_STATES.map((st) => (
                            <SelectItem key={st} value={st}>
                              {REPORT_STATE_META[st].label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                {/* Verification: automated outcome; the note explains any state other than verified */}
                {(finding.verification_status ||
                  finding.verification_source ||
                  finding.verification_claim ||
                  finding.verification_evidence_version != null) && (
                  <FieldRow label={t("Verification")}>
                    <VerificationBadge finding={finding} showMissing />
                    <div className="text-muted-foreground text-xs [overflow-wrap:anywhere]">
                      {t("Source")} · {verificationSource(finding.verification_source)} ·{" "}
                      {verificationClaim(finding.verification_claim)}
                      {finding.evidence_version != null && (
                        <p>
                          {t("Evidence version")} · {finding.evidence_version}
                        </p>
                      )}
                      <p>
                        {t("Evidence version at verification")} · {finding.verification_evidence_version ?? "—"}
                      </p>
                    </div>
                    {finding.verification_note?.trim() && (
                      <p className="whitespace-pre-wrap break-words text-muted-foreground text-xs">
                        {finding.verification_note}
                      </p>
                    )}
                  </FieldRow>
                )}

                {/* Category & Weakness type */}
                {finding.finding_category && (
                  <FieldRow label={t("Category")}>
                    <Badge
                      variant="outline"
                      className={cn("text-xs", findingCategoryMeta(finding.finding_category).badgeClass)}
                    >
                      {findingCategoryMeta(finding.finding_category).label}
                    </Badge>
                  </FieldRow>
                )}
                <FieldRow label={t("Weakness type")}>
                  {finding.vulnclass ? (
                    <div className="flex flex-col items-end gap-0.5">
                      <span className="font-medium text-xs">{vulnClassLabel(finding.vulnclass)}</span>
                      <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
                        {finding.vulnclass}
                      </code>
                    </div>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </FieldRow>

                {/* Assets */}
                <FieldRow label={t("Assets")}>
                  {finding.assets && finding.assets.length > 0 ? (
                    <div className="flex flex-wrap justify-end gap-1">
                      {finding.assets.map((a) => (
                        <code
                          key={a.id}
                          className="max-w-[16rem] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs"
                          title={`${a.type} · ${a.label}`}
                        >
                          {a.label}
                        </code>
                      ))}
                    </div>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </FieldRow>

                {/* Task */}
                <FieldRow label={t("Task")}>
                  {finding.task_id ? (
                    <Link
                      href={`/function/tasks/detail?id=${finding.task_id}`}
                      className="inline-flex max-w-full items-center gap-1 text-primary hover:underline"
                      title={finding.task_description}
                    >
                      <span className="truncate">{finding.task_description || `#${finding.task_id}`}</span>
                      <ArrowUpRightIcon className="size-3 shrink-0" />
                    </Link>
                  ) : (
                    <span className="text-muted-foreground">{t("— (task deleted)")}</span>
                  )}
                </FieldRow>

                {/* Found at */}
                <FieldRow label={t("Found at")}>
                  <span className="tabular-nums">{fmtTime(finding.ts)}</span>
                </FieldRow>
              </CardContent>
            </Card>
          </div>
        </TabsContent>

        {/* Exploration graph: the probe chain traced back from the task's initial node to this finding's node */}
        <TabsContent value="lineage" className="mt-0">
          <FindingLineageView findingId={finding.id} />
        </TabsContent>
      </div>

      <FindingDeepenDialog
        open={deepenOpen}
        finding={{
          finding_id: finding.finding_id ?? finding.id,
          task_id: finding.task_id,
          name: finding.name,
          vulnclass: finding.vulnclass,
          finding_category: finding.finding_category,
          severity: finding.severity,
          summary: finding.summary,
        }}
        onOpenChange={setDeepenOpen}
        onSuccess={() => void load()}
      />
    </Tabs>
  );
}

// useSearchParams must sit under a Suspense boundary for static export.
export default function FindingDetailPage() {
  return (
    <React.Suspense fallback={null}>
      <FindingDetailRoute />
    </React.Suspense>
  );
}
