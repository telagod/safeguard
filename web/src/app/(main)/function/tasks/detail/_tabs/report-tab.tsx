"use client";

import * as React from "react";

import { CheckIcon, CopyIcon, FileTextIcon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { Markdown } from "@/components/markdown";
import { ScrollToEndArea } from "@/components/scroll-to-bottom-button";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { OUTPUT_LANGUAGE_OPTIONS, type ReportLanguageSetting } from "@/lib/output-languages";
import { copyText } from "@/lib/utils";

import type { TaskTab } from "../_components/task-navigation";

export function ReportTab({ taskId, onNavigate }: { taskId: string; onNavigate: (tab: TaskTab) => void }) {
  const [reportLang, setReportLang] = React.useState<ReportLanguageSetting>("follow");
  const [version, setVersion] = React.useState(0);
  const [result, setResult] = React.useState<{ key: string; text?: string; failed?: boolean }>();
  const [copied, setCopied] = React.useState(false);
  const key = JSON.stringify([taskId, reportLang, version]);
  const current = result?.key === key ? result : undefined;
  const report = current?.text;
  const refresh = () => setVersion((value) => value + 1);

  React.useEffect(() => {
    let active = true;
    setCopied(false);
    api
      .report(taskId, reportLang)
      .then((text) => {
        if (active) setResult({ key, text });
      })
      .catch(() => {
        if (active) setResult({ key, failed: true });
      });
    return () => {
      active = false;
    };
  }, [key, taskId, reportLang]);

  async function copy() {
    if (!report) return;
    const ok = await copyText(report);
    if (ok) {
      setCopied(true);
      toast.success(t("Markdown copied"));
      setTimeout(() => setCopied(false), 1500);
    } else {
      toast.error(t("Copy failed; please select the text and copy it manually"));
    }
  }

  function renderReportStatus() {
    if (!current) {
      return <p role="status">{t("Loading…")}</p>;
    }
    if (current.failed) {
      return (
        <>
          <p role="alert" className="text-destructive">
            {t("Failed to load the report.")}
          </p>
          <Button size="sm" variant="outline" onClick={refresh}>
            {t("Retry")}
          </Button>
        </>
      );
    }
    return (
      <>
        <p>{t("No report yet")}</p>
        <Button size="sm" variant="outline" onClick={() => onNavigate("overview")}>
          {t("View progress")}
        </Button>
      </>
    );
  }

  return (
    <section className="min-w-0 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
        <h2 className="flex items-center gap-2 text-sm font-medium">
          <FileTextIcon className="size-4 text-muted-foreground" /> {t("Assessment report (Markdown)")}
        </h2>
        <div className="flex flex-wrap items-center gap-2">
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
          {!current?.failed && (
            <Button size="icon-sm" variant="ghost" onClick={refresh} disabled={!current} aria-label={t("Refresh")}>
              <RefreshCwIcon />
            </Button>
          )}
          {report && (
            <Button size="sm" variant="outline" onClick={copy}>
              {copied ? <CheckIcon /> : <CopyIcon />} {t("Copy")}
            </Button>
          )}
        </div>
      </div>
      {report ? (
        <ScrollToEndArea contentKey={report} viewportClassName="max-h-[65dvh] min-w-0">
          <div className="mx-auto max-w-4xl px-1">
            <Markdown text={report} />
          </div>
        </ScrollToEndArea>
      ) : (
        <div className="flex flex-col items-center gap-3 py-12 text-sm text-muted-foreground">
          {renderReportStatus()}
        </div>
      )}
    </section>
  );
}
