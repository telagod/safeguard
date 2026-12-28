"use client";

import * as React from "react";

import { DownloadIcon, ExternalLinkIcon, FileTextIcon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { Markdown } from "@/components/markdown";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { downloadBlob, openAuthorizedBlobInNewTab } from "@/lib/download";

export function ReportTab({ runId, target }: { runId: string; target: string }) {
  const snap = useSnapshot(`run:report:${runId}`, (signal) => api.runReport(runId, signal), 0);
  const [openingRaw, setOpeningRaw] = React.useState(false);

  const reportMd = snap.value?.report_md ?? "";
  const openLeadsMd = snap.value?.open_leads_md ?? "";

  function handleDownload() {
    const combined = openLeadsMd ? `${reportMd}\n\n${openLeadsMd}` : reportMd;
    const safeTarget = target.replace(/[^a-zA-Z0-9._-]+/g, "_");
    downloadBlob(combined, `safeguard-report-${safeTarget || runId}.md`, "text/markdown;charset=utf-8");
    toast.success(t("Report downloaded"));
  }

  async function handleOpenRaw() {
    setOpeningRaw(true);
    try {
      await openAuthorizedBlobInNewTab(api.runReportUrl(runId), "text/markdown; charset=utf-8");
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setOpeningRaw(false);
    }
  }

  if (!snap.value && snap.refreshing) {
    return (
      <div className="grid gap-4">
        <Skeleton className="h-64 rounded-xl" />
        <Skeleton className="h-36 rounded-xl" />
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      {snap.error && (
        <Alert variant="destructive">
          <AlertDescription>{snap.error.message}</AlertDescription>
        </Alert>
      )}

      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="text-base">{t("Assessment report")}</CardTitle>
              <CardDescription>{t("Generated Markdown report of verified findings and remediation.")}</CardDescription>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" size="sm" variant="outline" onClick={() => void snap.refresh(true)}>
                <RefreshCwIcon className={snap.refreshing ? "animate-spin" : undefined} />
                {t("Refresh")}
              </Button>
              <CopyButton text={reportMd} label={t("Copy Markdown")} size="sm" />
              <Button type="button" size="sm" variant="outline" disabled={!reportMd} onClick={handleDownload}>
                <DownloadIcon className="size-3.5" />
                {t("Download .md")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={openingRaw}
                onClick={() => void handleOpenRaw()}
              >
                <ExternalLinkIcon className="size-3.5" />
                {t("Open raw")}
              </Button>
            </div>
          </div>
        </CardHeader>
        <CardContent>
          {!reportMd ? (
            <Empty className="border py-10">
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <FileTextIcon />
                </EmptyMedia>
                <EmptyTitle>{t("No report generated yet")}</EmptyTitle>
                <EmptyDescription>
                  {t("The report populates as findings are verified or once the run finishes.")}
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : (
            <div className="rounded-lg border p-4">
              <Markdown text={reportMd} />
            </div>
          )}
        </CardContent>
      </Card>

      {openLeadsMd && (
        <Card>
          <CardHeader>
            <CardTitle className="text-base">{t("Open leads")}</CardTitle>
            <CardDescription>
              {t("Unverified clues and follow-up suggestions captured during execution.")}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <div className="rounded-lg border p-4">
              <Markdown text={openLeadsMd} />
            </div>
          </CardContent>
        </Card>
      )}
    </div>
  );
}
