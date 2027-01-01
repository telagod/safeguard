"use client";

import * as React from "react";

import Link from "next/link";

import { ActivityIcon, ChevronDownIcon, ExternalLinkIcon, Loader2Icon, SparklesIcon, Trash2Icon } from "lucide-react";

import { CopyButton } from "@/components/copy-button";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { httpHref } from "@/lib/http-href";
import { formatRelativeTime } from "@/lib/time";
import type { CredentialItem } from "@/lib/types";
import { cn } from "@/lib/utils";

import {
  cleanProviderLabel,
  credBadge,
  friendlyTypeLabel,
  secretPreviewTitle,
  sourceKindLabel,
  statusClassLabel,
  tryFormatJson,
} from "./credential-meta";

interface CredentialRowProps {
  cred: CredentialItem;
  expanded: boolean;
  probing: boolean;
  onToggle: () => void;
  onProbe: (cred: CredentialItem) => void;
  onDelete: (cred: CredentialItem) => void;
  onSelectProvider?: (provider: string) => void;
}

export function CredentialRow({
  cred,
  expanded,
  probing,
  onToggle,
  onProbe,
  onDelete,
  onSelectProvider,
}: CredentialRowProps) {
  const [jsonView, setJsonView] = React.useState<"formatted" | "raw">("formatted");
  const badge = credBadge(cred);
  const provider = cleanProviderLabel(cred.provider);
  const typeLabel = friendlyTypeLabel(cred);
  const safeSourceHref = httpHref(cred.source_url);
  const formattedJson = React.useMemo(() => (expanded ? tryFormatJson(cred.secret) : null), [expanded, cred.secret]);
  const showFormatted = Boolean(formattedJson && jsonView === "formatted");
  const classDesc = statusClassLabel(cred.status_class);

  return (
    <div
      className={cn(
        "bg-card min-w-0 overflow-hidden rounded-lg border transition-colors",
        expanded ? "border-primary/40 shadow-xs" : "hover:border-muted-foreground/30",
      )}
    >
      {/* Collapsed / header bar (~56-64px compact single row; buttons sit outside the toggle button) */}
      <div className="flex min-h-14 min-w-0 items-center gap-2 px-3 py-2">
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={expanded}
          className="flex min-w-0 flex-1 items-center gap-2.5 text-left focus-visible:outline-none"
        >
          {/* Left: status badge + provider + friendly type */}
          <div className="flex shrink-0 flex-wrap items-center gap-1.5 sm:max-w-[44%] md:max-w-none">
            <span className="inline-flex shrink-0 items-center gap-1">
              <Badge variant="outline" className={cn("h-5 px-1.5 text-[11px] font-medium", badge.cls)}>
                {badge.text}
              </Badge>
              {badge.httpSuffix && (
                <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{badge.httpSuffix}</span>
              )}
            </span>
            {provider &&
              (onSelectProvider ? (
                <Badge
                  variant="secondary"
                  role="button"
                  tabIndex={0}
                  title={t("Filter by provider {provider}", { provider })}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectProvider(cred.provider);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      e.stopPropagation();
                      onSelectProvider(cred.provider);
                    }
                  }}
                  className="hover:bg-primary/15 hover:text-primary h-5 cursor-pointer px-1.5 font-mono text-[11px] transition-colors"
                >
                  {provider}
                </Badge>
              ) : (
                <Badge variant="secondary" className="h-5 px-1.5 font-mono text-[11px]">
                  {provider}
                </Badge>
              ))}
            {typeLabel && (
              <Badge variant="outline" className="text-muted-foreground hidden h-5 px-1.5 text-[11px] sm:inline-flex">
                {typeLabel}
              </Badge>
            )}
          </div>

          {/* Middle: optional identity_hint + single-line truncated plaintext secret */}
          <div className="flex min-w-0 flex-1 flex-col justify-center">
            {cred.identity_hint && (
              <span className="truncate font-mono text-xs font-medium" title={cred.identity_hint}>
                {cred.identity_hint}
              </span>
            )}
            <code className="text-muted-foreground truncate font-mono text-xs" title={secretPreviewTitle(cred.secret)}>
              {cred.secret}
            </code>
          </div>
        </button>

        {/* Right: copy full raw secret + probe + delete + expand chevron */}
        <div className="flex shrink-0 items-center gap-1">
          <CopyButton
            text={cred.secret}
            size="xs"
            variant="ghost"
            className="text-muted-foreground hover:text-foreground px-1.5"
            label={<span className="sr-only sm:not-sr-only">{t("Copy")}</span>}
          />
          <Button
            type="button"
            size="xs"
            variant="outline"
            disabled={probing}
            onClick={() => onProbe(cred)}
            className="px-2"
          >
            {probing ? <Loader2Icon className="size-3 animate-spin" /> : <ActivityIcon className="size-3" />}
            <span className="hidden sm:inline">{probing ? t("Probing…") : t("Probe")}</span>
          </Button>
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            className="text-muted-foreground hover:text-destructive"
            aria-label={t("Delete")}
            title={t("Delete")}
            onClick={() => onDelete(cred)}
          >
            <Trash2Icon className="size-3.5" />
          </Button>
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            className="text-muted-foreground"
            aria-label={expanded ? t("Collapse") : t("Expand")}
            title={expanded ? t("Collapse") : t("Expand")}
            onClick={onToggle}
          >
            <ChevronDownIcon className={cn("size-4 transition-transform duration-150", expanded && "rotate-180")} />
          </Button>
        </div>
      </div>

      {/* Expanded in-place detail panel */}
      {expanded && (
        <div className="bg-muted/20 grid gap-3 border-t px-3.5 py-3 text-xs">
          {/* Plaintext secret block */}
          <div className="grid gap-1.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <span className="text-muted-foreground font-medium">{t("Plaintext secret")}</span>
                {typeLabel && (
                  <Badge variant="outline" className="h-4 px-1.5 text-[10px] sm:hidden">
                    {typeLabel}
                  </Badge>
                )}
                {cred.model_callable && (
                  <Badge
                    variant="outline"
                    className="h-4 border-emerald-500/30 bg-emerald-500/10 px-1.5 text-[10px] text-emerald-700 dark:text-emerald-300"
                  >
                    <SparklesIcon className="mr-0.5 size-2.5" />
                    {t("Model callable")}
                  </Badge>
                )}
              </div>
              <div className="flex items-center gap-1.5">
                {formattedJson && (
                  <div className="flex items-center rounded-md border p-0.5">
                    <button
                      type="button"
                      onClick={() => setJsonView("raw")}
                      className={cn(
                        "rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors",
                        jsonView === "raw"
                          ? "bg-primary text-primary-foreground"
                          : "text-muted-foreground hover:text-foreground",
                      )}
                    >
                      {t("Raw")}
                    </button>
                    <button
                      type="button"
                      onClick={() => setJsonView("formatted")}
                      className={cn(
                        "rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors",
                        jsonView === "formatted"
                          ? "bg-primary text-primary-foreground"
                          : "text-muted-foreground hover:text-foreground",
                      )}
                    >
                      {t("Formatted")}
                    </button>
                  </div>
                )}
                <CopyButton text={cred.secret} size="xs" />
              </div>
            </div>
            <pre
              className={cn(
                "bg-background max-h-64 overflow-auto rounded-md border p-2.5 font-mono text-xs select-all",
                showFormatted ? "whitespace-pre" : "break-all whitespace-pre-wrap",
              )}
            >
              {showFormatted ? formattedJson : cred.secret}
            </pre>
          </div>

          {/* Gateway / base_url */}
          {cred.base_url && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-muted-foreground shrink-0 font-medium">{t("Gateway")}:</span>
              <code
                className="bg-background min-w-0 flex-1 truncate rounded border px-2 py-0.5 font-mono"
                title={cred.base_url}
              >
                {cred.base_url}
              </code>
              <CopyButton text={cred.base_url} size="xs" variant="ghost" />
            </div>
          )}

          {/* Probe status detail */}
          {cred.status_detail || classDesc || (cred.http_status ?? 0) > 0 ? (
            <div className="grid gap-1">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-muted-foreground font-medium">{t("Probe detail")}</span>
                {classDesc && (
                  <Badge variant="outline" className={cn("h-4 px-1.5 text-[10px]", badge.cls)}>
                    {classDesc}
                  </Badge>
                )}
                {typeof cred.http_status === "number" && cred.http_status > 0 && (
                  <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
                    HTTP {cred.http_status}
                  </span>
                )}
              </div>
              {cred.status_detail && (
                <pre className="bg-background text-muted-foreground max-h-40 overflow-auto rounded-md border p-2 font-mono text-[11px] break-all whitespace-pre-wrap">
                  {cred.status_detail}
                </pre>
              )}
            </div>
          ) : null}

          {/* Source metadata */}
          <div className="text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1.5 border-t pt-2.5 text-[11px]">
            <Badge variant="outline" className="h-4 px-1.5 text-[10px] font-normal">
              {sourceKindLabel(cred.source_kind)}
            </Badge>
            {cred.source_path && (
              <span className="max-w-md truncate font-mono" title={cred.source_path}>
                {cred.source_path}
              </span>
            )}
            {cred.source_url &&
              (safeSourceHref ? (
                <a
                  href={safeSourceHref}
                  target="_blank"
                  rel="noreferrer"
                  className="text-primary inline-flex max-w-md items-center gap-1 truncate font-mono hover:underline"
                  title={cred.source_url}
                >
                  <span className="truncate">{cred.source_url}</span>
                  <ExternalLinkIcon className="size-3 shrink-0" />
                </a>
              ) : (
                <span className="max-w-md truncate font-mono" title={cred.source_url}>
                  {cred.source_url}
                </span>
              ))}
            {cred.run_id && (
              <Link
                href={`/runs/detail?id=${encodeURIComponent(cred.run_id)}`}
                className="text-primary inline-flex items-center gap-1 font-mono hover:underline"
              >
                {t("Run")} {cred.run_id.slice(0, 8)}
                <ExternalLinkIcon className="size-3" />
              </Link>
            )}
            {cred.last_checked_at && (
              <span>{t("Checked {time}", { time: formatRelativeTime(cred.last_checked_at) })}</span>
            )}
            {cred.spend_known && typeof cred.spend_usd === "number" && (
              <Badge variant="outline" className="h-4 px-1.5 font-mono text-[10px]">
                ${cred.spend_usd.toFixed(2)}
              </Badge>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
