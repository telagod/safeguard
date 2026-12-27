"use client";

import * as React from "react";

import { CheckCircle2Icon, DownloadIcon, FileTextIcon, ShieldCheckIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Markdown } from "@/components/markdown";
import { PlaintextNotice } from "@/components/plaintext-notice";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import { OUTPUT_LANGUAGE_OPTIONS, type ReportLanguageSetting } from "@/lib/output-languages";
import {
  canLocalizeReport,
  initialReportOptions,
  isReportFindingId,
  reportOptions,
  reportScope,
} from "@/lib/report-localization";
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

type PanelProps = {
  finding: Finding;
  onUpdated: (next: Finding) => void;
};

export function FunnelActionReportPanel(props: PanelProps) {
  // Leave no frame in which the previous finding's consent or reports can be reused.
  return <FindingReports key={reportScope(props.finding)} {...props} />;
}

function FindingReports({ finding, onUpdated }: PanelProps) {
  const fid = finding.finding_id ?? finding.id;
  const [verifying, setVerifying] = React.useState(false);
  const [generating, setGenerating] = React.useState(false);
  const [notice, setNotice] = React.useState("");
  const [{ audience, language, localize }, dispatch] = React.useReducer(reportOptions, initialReportOptions);
  const busy = React.useRef(false);
  const active = React.useRef(false);
  const reports = useSnapshot(String(fid), (signal) => api.actionReports(fid, signal), 0);
  const disabled = verifying || generating || !isReportFindingId(fid);

  React.useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);

  async function verifyNow() {
    if (!fid || busy.current) return;
    busy.current = true;
    dispatch({ type: "consume" });
    setVerifying(true);
    try {
      const res = await api.verifyFinding(fid);
      if (!active.current) return;
      if (res.finding && String(res.finding.finding_id ?? res.finding.id) === String(fid)) onUpdated(res.finding);
      toast.success(
        t("V2 verification finished: {verdict}", {
          verdict: verdictLabel(res.run?.verdict ?? res.finding?.funnel_verdict),
        }),
      );
    } catch (e) {
      if (active.current) toast.error((e as Error).message);
    } finally {
      busy.current = false;
      if (active.current) setVerifying(false);
    }
  }

  async function generateReport() {
    if (disabled || busy.current) return;
    busy.current = true;
    // Consume consent on submission, even if the request later fails.
    dispatch({ type: "consume" });
    setGenerating(true);
    setNotice("");
    try {
      const created = await api.generateActionReport(fid, audience, language, localize);
      if (!active.current) return;
      toast.success(t("Action report generated"));
      if (localize) {
        setNotice(
          created.generated_by === "finding-llm"
            ? t("The global model localized this report.")
            : t("Model localization was not confirmed. Plaintext may already have been sent."),
        );
      }
      if (created.synthesis_note) toast.warning(created.synthesis_note);
      void reports.refresh(true);
    } catch (e) {
      if (!active.current) return;
      if (localize) setNotice(t("Model localization was not confirmed. Plaintext may already have been sent."));
      toast.error((e as Error).message);
    } finally {
      busy.current = false;
      if (active.current) setGenerating(false);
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
      if (active.current) void reports.refresh(true);
    } catch (e) {
      if (active.current) toast.error((e as Error).message);
    }
  }

  return (
    <div className="min-w-0 space-y-4 [overflow-wrap:anywhere]">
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
            <Button size="sm" onClick={verifyNow} disabled={disabled}>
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
          {finding.qualification && (
            <Badge variant={finding.qualification === "qualified" ? "secondary" : "outline"}>
              {finding.qualification === "qualified"
                ? t("Qualified")
                : finding.qualification === "sealed"
                  ? t("Sealed")
                  : t("Unverified")}
              {finding.qualification_reason ? ` · ${finding.qualification_reason}` : ""}
            </Badge>
          )}
          {finding.verifier_key && <Badge variant="outline">{finding.verifier_key}</Badge>}
        </CardContent>
      </Card>

      <Card className="min-w-0">
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <FileTextIcon className="size-4 shrink-0" />
            {t("POE Action Reports")}
          </CardTitle>
          <CardDescription>
            {t("Finding #{id}", { id: fid })} · {t("Local templates keep this request off the global model.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="min-w-0 space-y-3">
          <div className="grid min-w-0 gap-3 sm:grid-cols-2">
            <div className="min-w-0 space-y-1">
              <p className="font-medium text-xs">{t("Audience")}</p>
              <Select
                disabled={disabled}
                value={audience}
                onValueChange={(value) => dispatch({ type: "audience", value: value as typeof audience })}
              >
                <SelectTrigger className="w-full min-w-0" aria-label={t("Audience")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="bug_bounty">{t("Bug Bounty")}</SelectItem>
                  <SelectItem value="blue_team">{t("Blue Team")}</SelectItem>
                  <SelectItem value="executive">{t("Executive")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="min-w-0 space-y-1">
              <p className="font-medium text-xs">{t("Report language")}</p>
              <Select
                disabled={disabled}
                value={language}
                onValueChange={(value) => dispatch({ type: "language", value: value as ReportLanguageSetting })}
              >
                <SelectTrigger className="w-full min-w-0" aria-label={t("Report language")}>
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
          </div>
          <LocalizationChoice
            fid={fid}
            language={language}
            localize={localize}
            disabled={disabled}
            generating={generating}
            notice={notice}
            onConsent={(value) => dispatch({ type: "localize", value })}
            onGenerate={generateReport}
          />
          <PlaintextNotice />
          {reports.error && (
            <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive text-xs">
              <span>
                {snapshotLabel(reports)} · {reports.error.message}
              </span>
              <Button size="sm" variant="outline" onClick={() => void reports.refresh()} disabled={reports.refreshing}>
                {t("Retry")}
              </Button>
            </div>
          )}
          {!reports.value && !reports.error && (
            <p role="status" className="text-muted-foreground text-xs">
              {snapshotLabel(reports)}
            </p>
          )}
          {!reports.error && reports.value?.length === 0 && (
            <p className="text-muted-foreground text-xs">{t("No action reports generated for this finding yet.")}</p>
          )}
          {reports.value?.map((rep) => (
            <div key={rep.id} className="min-w-0 space-y-2 rounded-md border p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <span className="font-medium text-sm">{rep.title}</span>
                  <Badge variant="outline">{audienceLabel(rep.audience)}</Badge>
                  <Badge variant="secondary">CVSS {rep.cvss_score.toFixed(1)}</Badge>
                </div>
                <div className="flex items-center gap-1">
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => downloadMD(rep)}
                    aria-label={`${t("Download")} .md · ${rep.title}`}
                  >
                    <DownloadIcon className="size-3.5" /> .md
                  </Button>
                  <Button
                    size="icon"
                    variant="ghost"
                    onClick={() => removeReport(rep.id)}
                    disabled={Boolean(reports.error) || reports.refreshing}
                    aria-label={`${t("Delete")} · ${rep.title}`}
                  >
                    <Trash2Icon className="size-3.5 text-destructive" />
                  </Button>
                </div>
              </div>
              <ReportVersions report={rep} />
              <div className="max-h-64 min-w-0 overflow-auto rounded bg-muted/30 p-3 text-xs">
                <Markdown text={rep.body_md} />
              </div>
            </div>
          ))}
        </CardContent>
      </Card>
    </div>
  );
}

export function ReportVersions({
  report,
}: {
  report: Pick<ActionReport, "revision" | "status" | "updated_at" | "history">;
}) {
  return (
    <div className="space-y-1 text-muted-foreground text-xs">
      <div className="flex flex-wrap items-center gap-2">
        {report.status === "archived" && <Badge variant="outline">{t("Archived")}</Badge>}
        {report.revision && (
          <span>
            {t("Revision")} {report.revision}
          </span>
        )}
        <time dateTime={report.updated_at}>{formatShortDateTime(report.updated_at, { year: true })}</time>
      </div>
      {report.history && report.history.length > 0 && (
        <details>
          <summary className="cursor-pointer">
            {t("Version history")} ({report.history.length})
          </summary>
          <ol className="mt-1 space-y-1 border-l pl-3">
            {report.history.toReversed().map((entry) => (
              <li key={entry.revision} className="flex flex-wrap gap-x-2">
                <span className="font-medium text-foreground">
                  v{entry.revision} · {entry.title}
                </span>
                <time dateTime={entry.updated_at}>{formatShortDateTime(entry.updated_at, { year: true })}</time>
              </li>
            ))}
          </ol>
        </details>
      )}
    </div>
  );
}

export function LocalizationChoice({
  fid,
  language,
  localize,
  disabled,
  generating,
  notice,
  onConsent,
  onGenerate,
}: {
  fid: string;
  language: ReportLanguageSetting;
  localize: boolean;
  disabled: boolean;
  generating: boolean;
  notice: string;
  onConsent: (allow: boolean) => void;
  onGenerate: () => void;
}) {
  const eligible = canLocalizeReport(language);
  const optedIn = eligible && localize;
  const descriptionId = React.useId();
  const consentId = React.useId();
  function generateLabel() {
    if (generating) return t("Generating…");
    if (optedIn) return t("Send and generate once");
    return t("Generate locally");
  }
  return (
    <div className="min-w-0 space-y-2 rounded-md border p-3 text-xs leading-relaxed">
      <div className="flex min-w-0 items-start gap-2">
        <Checkbox
          id={consentId}
          className="mt-0.5"
          aria-describedby={descriptionId}
          disabled={disabled || !eligible}
          checked={optedIn}
          onCheckedChange={(value) => onConsent(value === true)}
        />
        <label htmlFor={consentId} className="min-w-0 font-medium">
          {t("Use the global model once for finding #{id}", { id: fid })}
        </label>
      </div>
      <div id={descriptionId} className="space-y-1">
        {!eligible ? (
          <p>{t("Choose a specific language other than English to enable model localization.")}</p>
        ) : (
          <>
            <p>
              {t(
                "The global model provider receives plaintext for this finding, including its ID, title, class, severity, CVSS score and vector, verdict, verification note, summary and evidence excerpts, impact and remediation drafts, language and audience.",
              )}
            </p>
            <p className="font-medium">
              {t(
                "Drafts may contain the full summary. Credentials and other sensitive values are sent unmasked. Leaving the page cannot recall a request.",
              )}
            </p>
          </>
        )}
      </div>
      <Button
        className="h-auto min-h-9 w-full whitespace-normal py-2 sm:w-auto"
        onClick={onGenerate}
        disabled={disabled}
      >
        {generateLabel()}
      </Button>
      {notice && <p role="status">{notice}</p>}
    </div>
  );
}
