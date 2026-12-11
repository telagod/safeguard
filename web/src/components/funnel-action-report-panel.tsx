"use client";

import * as React from "react";

import { CheckCircle2Icon, DownloadIcon, FileTextIcon, ShieldCheckIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Markdown } from "@/components/markdown";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { OUTPUT_LANGUAGE_OPTIONS, type ReportLanguageSetting } from "@/lib/output-languages";
import type { ActionReport, Finding } from "@/lib/types";

const VERDICT_LABELS = new Map<string, () => string>([
  ["confirmed", () => t("Confirmed")],
  ["rejected", () => t("Rejected")],
  ["inconclusive", () => t("Inconclusive")],
]);

const AUDIENCE_LABELS = new Map<string, () => string>([
  ["blue_team", () => t("Blue Team")],
  ["executive", () => t("Executive")],
]);

function verdictLabel(verdict?: string): string {
  const fn = VERDICT_LABELS.get((verdict ?? "").toLowerCase());
  return fn ? fn() : t("Unverified");
}

function audienceLabel(aud?: string): string {
  const fn = AUDIENCE_LABELS.get((aud ?? "").toLowerCase());
  return fn ? fn() : t("Bug Bounty");
}

export function FunnelActionReportPanel({
  finding,
  onUpdated,
}: {
  finding: Finding;
  onUpdated: (next: Finding) => void;
}) {
  const fid = finding.finding_id ?? finding.id;
  const [verifying, setVerifying] = React.useState(false);
  const [generating, setGenerating] = React.useState(false);
  const [audience, setAudience] = React.useState<"bug_bounty" | "blue_team" | "executive">("bug_bounty");
  const [reportLang, setReportLang] = React.useState<ReportLanguageSetting>("follow");
  const [reports, setReports] = React.useState<ActionReport[]>([]);

  const loadReports = React.useCallback(() => {
    if (!fid) return;
    api
      .actionReports(fid)
      .then(setReports)
      .catch(() => setReports([]));
  }, [fid]);

  React.useEffect(() => {
    loadReports();
  }, [loadReports]);

  async function verifyNow() {
    if (!fid) return;
    setVerifying(true);
    try {
      const res = await api.verifyFinding(fid);
      if (res.finding) onUpdated(res.finding);
      toast.success(
        t("V2 verification finished: {verdict}", {
          verdict: verdictLabel(res.run?.verdict ?? res.finding?.funnel_verdict),
        }),
      );
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setVerifying(false);
    }
  }

  async function generateReport() {
    if (!fid) return;
    setGenerating(true);
    try {
      const created = await api.generateActionReport(fid, audience, reportLang);
      toast.success(t("Action report generated"));
      if (created.synthesis_note) {
        toast.warning(created.synthesis_note);
      }
      loadReports();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setGenerating(false);
    }
  }

  function downloadMD(rep: ActionReport) {
    const blob = new Blob([rep.body_md], { type: "text/markdown;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `action-report-${rep.id}-${rep.audience}.md`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }

  async function removeReport(id: number) {
    try {
      await api.deleteActionReport(id);
      loadReports();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader className="pb-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <ShieldCheckIcon className="size-4" />
                {t("V2 Gated Verification Funnel")}
              </CardTitle>
              <CardDescription>
                {finding.funnel_reason?.trim()
                  ? finding.funnel_reason
                  : t("Run deterministic Gate-1 and Stage-2 liveness checks with POE evidence capture.")}
              </CardDescription>
            </div>
            <Button size="sm" onClick={verifyNow} disabled={verifying}>
              <CheckCircle2Icon className="size-3.5" />
              {verifying ? t("Verifying…") : t("Verify now")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="flex flex-wrap items-center gap-2 text-xs">
          <Badge variant="outline">
            {t("Stage")}: {finding.funnel_stage ?? 0}
          </Badge>
          <Badge variant={finding.funnel_verdict === "confirmed" ? "secondary" : "outline"}>
            {verdictLabel(finding.funnel_verdict)}
          </Badge>
          {finding.value_tier && <Badge variant="secondary">{finding.value_tier}</Badge>}
          {finding.verifier_key && <Badge variant="outline">{finding.verifier_key}</Badge>}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <FileTextIcon className="size-4" />
                {t("POE Action Reports")}
              </CardTitle>
              <CardDescription>
                {t("Build remediation and impact deliverables tailored to your audience.")}
              </CardDescription>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Select value={audience} onValueChange={(v) => setAudience(v as typeof audience)}>
                <SelectTrigger className="h-8 w-36 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="bug_bounty">{t("Bug Bounty")}</SelectItem>
                  <SelectItem value="blue_team">{t("Blue Team")}</SelectItem>
                  <SelectItem value="executive">{t("Executive")}</SelectItem>
                </SelectContent>
              </Select>
              <Select value={reportLang} onValueChange={(v) => setReportLang(v as ReportLanguageSetting)}>
                <SelectTrigger className="h-8 w-40 text-xs" aria-label={t("Report language")}>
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
              <Button size="sm" onClick={generateReport} disabled={generating}>
                {generating ? t("Generating…") : t("Generate Report")}
              </Button>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          {reports.length === 0 ? (
            <p className="text-muted-foreground text-xs">{t("No action reports generated for this finding yet.")}</p>
          ) : (
            reports.map((rep) => (
              <div key={rep.id} className="space-y-2 rounded-md border p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-sm">{rep.title}</span>
                    <Badge variant="outline">{audienceLabel(rep.audience)}</Badge>
                    <Badge variant="secondary">CVSS {rep.cvss_score.toFixed(1)}</Badge>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button size="sm" variant="outline" onClick={() => downloadMD(rep)}>
                      <DownloadIcon className="size-3.5" /> .md
                    </Button>
                    <Button size="icon" variant="ghost" onClick={() => removeReport(rep.id)} aria-label={t("Delete")}>
                      <Trash2Icon className="size-3.5 text-destructive" />
                    </Button>
                  </div>
                </div>
                <div className="max-h-64 overflow-auto rounded bg-muted/30 p-3 text-xs">
                  <Markdown text={rep.body_md} />
                </div>
              </div>
            ))
          )}
        </CardContent>
      </Card>
    </div>
  );
}
